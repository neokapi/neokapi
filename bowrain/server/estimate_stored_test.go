package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// estimateHarness is a server that keeps its estimates, with one project of
// six texts to be translated into French. No run, no worker and no reconciler
// is at work beside the test.
type estimateHarness struct {
	*outageHarness
	ws, p string
	auth  *auth.PostgresAuthStore
}

func newEstimateHarness(t *testing.T) *estimateHarness {
	t.Helper()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	vs, err := voicepg.NewPostgresVoiceStore(db)
	require.NoError(t, err)
	h := &estimateHarness{outageHarness: &outageHarness{t: t, cs: cs, db: db, voice: vs, runs: bstore.NewConvergenceRunStore(db.DB)}, ws: "ws-estimate"}
	h.auth, err = auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	h.s = h.server(nil, nil)
	t.Cleanup(func() { h.s.convergence.Close(context.Background()) })
	h.s.AuthStore = h.auth
	h.s.wsStores = newWorkspaceStores()
	h.s.wsStores.pgDB = h.db
	h.p = h.projectIn("estimate", h.ws)
	// The workspace is written in the voice house. The voice strict allows no
	// text with the word Bravo.
	for name, style := range map[string]coreprofile.StyleRules{"House": {}, "Strict": noBravo} {
		require.NoError(t, vs.InWorkspace(h.ws).CreateProfile(t.Context(), &coreprofile.VoiceProfile{Scope: h.ws, Name: name, Style: style}))
	}
	h.writtenIn("house")
	return h
}

var noBravo = coreprofile.StyleRules{ProhibitedPatterns: []coreprofile.Pattern{{Regex: "Bravo", Description: "Say something else", Fails: true}}}

// writtenIn makes a voice the default of the workspace.
func (h *estimateHarness) writtenIn(voice string) {
	h.t.Helper()
	ws, err := h.auth.GetWorkspace(h.t.Context(), h.ws)
	require.NoError(h.t, err)
	ws.VoiceProfileID = voice
	require.NoError(h.t, h.auth.UpdateWorkspace(h.t.Context(), ws))
}

func (h *estimateHarness) proj() *platstore.Project {
	h.t.Helper()
	proj, err := h.cs.GetProject(h.t.Context(), h.p)
	require.NoError(h.t, err)
	return proj
}

func (h *estimateHarness) estimates() *streamEstimates { return h.s.convergence.estimates }

// current returns the counts of a request that waits for the current ones.
func (h *estimateHarness) current() countedEstimate {
	h.t.Helper()
	got, err := h.estimates().current(h.t.Context(), h.proj(), "")
	require.NoError(h.t, err)
	return got
}

// recount counts the stream as a server that keeps nothing.
func (h *estimateHarness) recount() jobs.ConvergenceEstimate {
	h.t.Helper()
	est, err := h.s.convergence.countEstimate(h.t.Context(), h.proj(), "main")
	require.NoError(h.t, err)
	return est
}

func (h *estimateHarness) terms() terms.Store {
	h.t.Helper()
	tb, err := h.s.workspaceTermsByID(h.t.Context(), h.ws)
	require.NoError(h.t, err)
	return tb
}

func (h *estimateHarness) memory() memory.Store {
	h.t.Helper()
	tm, err := h.s.wsStores.memoryOf(h.t.Context(), h.ws)
	require.NoError(h.t, err)
	return tm
}

// block returns the stored block with the source text.
func (h *estimateHarness) block(item, source string) *model.Block {
	h.t.Helper()
	blocks, err := h.cs.GetBlocks(h.t.Context(), platstore.BlockQuery{ProjectID: h.p, Stream: "main", ItemName: item})
	require.NoError(h.t, err)
	for _, b := range blocks {
		if b.Block.SourceText() == source {
			return b.Block
		}
	}
	require.Fail(h.t, "no such text", "%s in %s", source, item)
	return nil
}

func (h *estimateHarness) write(blocks ...*model.Block) {
	h.t.Helper()
	require.NoError(h.t, h.cs.StoreBlocks(h.t.Context(), h.p, "main", blocks))
}

func (h *estimateHarness) exec(query string, args ...any) {
	h.t.Helper()
	_, err := h.db.ExecContext(h.t.Context(), query, args...)
	require.NoError(h.t, err)
}

// govern puts the kapi.yaml of a project with a name in force on main, as a
// push does.
func (h *estimateHarness) govern(name string) {
	h.t.Helper()
	document, digest, err := project.EncodeGovernance(&project.KapiProject{Version: "v1", Name: name})
	require.NoError(h.t, err)
	require.NoError(h.t, h.cs.ApplyPush(h.t.Context(), func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(h.t.Context(), &platstore.ProjectGovernance{
			ProjectID: h.p, Stream: "main", Digest: digest, Document: document, PushedBy: "ada", PushedAt: time.Now(),
		})
	}))
}

func estimateMemory(id, en, fr string) memory.Entry {
	return memory.Entry{
		ID: id, HintSrcLang: "en", CreatedAt: time.Now(), UpdatedAt: time.Now(),
		Variants: map[model.LocaleID][]model.Run{"en": {model.TextR(en)}, "fr": {model.TextR(fr)}},
	}
}

// estimateChanges are the changes that put the kept counts of a stream out of
// date. counts is true for one that changes the numbers of this project.
var estimateChanges = map[string]struct {
	counts bool
	change func(t *testing.T, h *estimateHarness)
}{
	"a push of a new text": {true, func(t *testing.T, h *estimateHarness) {
		require.NoError(t, h.cs.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
			return tx.StoreBlocksForItem(t.Context(), h.p, "main", "b.json", []*model.Block{model.NewBlock("Bravo.new", "Bravo sentence number 7")})
		}))
	}},
	"a push that removes a text": {true, func(t *testing.T, h *estimateHarness) {
		require.NoError(t, h.cs.DeleteBlock(t.Context(), h.p, "main", h.block("b.json", "Bravo sentence number 1").ID))
	}},
	"a push that removes a file": {true, func(t *testing.T, h *estimateHarness) {
		require.NoError(t, h.cs.DeleteItem(t.Context(), h.p, "main", "b.json"))
	}},
	"a translation written in the app": {true, func(t *testing.T, h *estimateHarness) {
		b := h.block("a.json", "Alpha sentence number 1")
		b.SetTargetText("fr", "Une phrase")
		h.write(b)
	}},
	"an original edited in the app": {true, func(t *testing.T, h *estimateHarness) {
		b := h.block("a.json", "Alpha sentence number 1")
		b.SetSourceText("Alpha the the sentence number 1")
		h.write(b)
	}},
	"a finding on a text": {false, func(t *testing.T, h *estimateHarness) {
		b := h.block("a.json", "Alpha sentence number 1")
		b.SetAnno(check.AnnotationKey, &check.FindingsAnnotation{Source: "import", Findings: []check.Finding{{Category: "style", Fails: true, Message: "Write it out"}}})
		h.write(b)
	}},
	"a decision on a translation": {false, func(t *testing.T, h *estimateHarness) {
		_, err := h.cs.UpsertUnitDecisions(t.Context(), h.p, "main", []venue.UnitDecision{{
			ItemName: "a.json", Unit: "Alpha.1", Variant: "fr", Status: string(model.TargetStatusDraft),
			ReviewState: venue.ReviewStateRejected, DecidedBy: "ada@bowrain.test", Updated: "2026-12-01T10:00:00Z",
		}})
		require.NoError(t, err)
	}},
	"a decision on a term": {true, func(t *testing.T, h *estimateHarness) {
		require.NoError(t, h.terms().AddConcept(t.Context(), forbidsWord("c-bravo", "Bravo", false)))
	}},
	"a new language": {true, func(t *testing.T, h *estimateHarness) {
		p := h.proj()
		p.TargetLanguages = append(p.TargetLanguages, "de")
		require.NoError(t, h.cs.UpdateProject(t.Context(), p))
	}},
	"another gate": {true, func(t *testing.T, h *estimateHarness) {
		p := h.proj()
		p.Properties = map[string]string{platstore.TranslateAfterProperty: string(model.TranslateAfterEstablished)}
		require.NoError(t, h.cs.UpdateProject(t.Context(), p))
	}},
	"an import into content memory": {true, func(t *testing.T, h *estimateHarness) {
		require.NoError(t, h.memory().Add(t.Context(), estimateMemory("m-1", "Alpha sentence number 1", "Une phrase")))
	}},
	"a new rule in the voice": {true, func(t *testing.T, h *estimateHarness) {
		voices := h.voice.InWorkspace(h.ws)
		house, err := voices.GetProfile(t.Context(), "house")
		require.NoError(t, err)
		revisions, err := voices.Revisions(t.Context(), []string{"house"})
		require.NoError(t, err)
		house.Style = noBravo
		require.NoError(t, voices.UpdateProfileAt(t.Context(), house, revisions["house"]))
	}},
	"another voice for the workspace": {true, func(_ *testing.T, h *estimateHarness) { h.writtenIn("strict") }},
	"a changed collection": {false, func(t *testing.T, h *estimateHarness) {
		c, err := h.cs.GetDefaultCollection(t.Context(), h.p)
		require.NoError(t, err)
		c.Context = map[string]string{"product": "app"}
		require.NoError(t, h.cs.UpdateCollection(t.Context(), c))
	}},
	"another governance document": {false, func(_ *testing.T, h *estimateHarness) { h.govern("another") }},
	"a new context file": {false, func(t *testing.T, h *estimateHarness) {
		require.NoError(t, h.cs.PutContextObjects(t.Context(), h.p, platstore.Member("ada"), []platstore.ContextObject{{Name: "log/w1/000000000000000000000001.jsonl", Data: []byte("{}\n")}}))
	}},
	"a file that runs leave to a person": {true, func(_ *testing.T, h *estimateHarness) {
		h.exec(`INSERT INTO convergence_work (project_id, stream, item, locale, state) VALUES ($1, 'main', 'a.json', 'fr', $2)`, h.p, bstore.WorkNeedsPerson)
	}},
	"a new release of the server": {false, func(_ *testing.T, h *estimateHarness) {
		h.exec(`UPDATE stream_estimates SET basis = jsonb_set(basis, '{release}', '"an older one"')`)
	}},
	"another day": {false, func(_ *testing.T, h *estimateHarness) {
		h.exec(`UPDATE stream_estimates SET basis = jsonb_set(basis, '{day}', '"2026-01-01"')`)
	}},
}

// Every change of something the counts are made from is found by the next
// request, though nobody announces it, and the counts are then the ones a new
// count gives. The request after it takes the kept ones again.
func TestStoredEstimate_CountsAgainAfterAChange(t *testing.T) {
	for name, tc := range estimateChanges {
		t.Run(name, func(t *testing.T) {
			h := newEstimateHarness(t)
			first := h.current()
			require.Equal(t, 6, first.Totals.ViaAI)
			require.Equal(t, first, h.current(), "nothing changed: the kept counts answer")

			tc.change(t, h)

			second := h.current()
			assert.True(t, second.at.After(first.at), "the change was not found")
			assert.Equal(t, h.recount(), second.ConvergenceEstimate)
			if tc.counts {
				assert.NotEqual(t, first.ConvergenceEstimate, second.ConvergenceEstimate)
			}
			assert.Equal(t, second, h.current())
		})
	}
}

// What the counts are not made from leaves them. The price of a run and the
// balance are worked out for each request.
func TestStoredEstimate_StaysAfterAnythingElse(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, h *estimateHarness){
		"another AI provider": func(_ *testing.T, h *estimateHarness) {
			h.saved.Store(&bstore.ProviderConfig{Type: "anthropic", Model: "another"})
		},
		"another project of the workspace": func(_ *testing.T, h *estimateHarness) { h.projectIn("another", h.ws) },
		"a push to a pull request": func(_ *testing.T, h *estimateHarness) {
			h.overlayWith(h.p, "pr-7", "a.json")
		},
		"the memory of another workspace": func(t *testing.T, h *estimateHarness) {
			h.projectIn("another", "ws-other")
			tm, err := h.s.wsStores.memoryOf(t.Context(), "ws-other")
			require.NoError(t, err)
			require.NoError(t, tm.Add(t.Context(), estimateMemory("m-1", "Alpha sentence number 1", "Une phrase")))
		},
		"the same governance document again": func(_ *testing.T, h *estimateHarness) { h.govern("estimate") },
	} {
		t.Run(name, func(t *testing.T) {
			h := newEstimateHarness(t)
			h.govern("estimate")
			first := h.current()
			change(t, h)
			assert.Equal(t, first, h.current())
			assert.Equal(t, h.recount(), first.ConvergenceEstimate)
		})
	}
}

// estimateTables are the tables an estimate reads, each with the part of the
// basis that moves when a row of it does.
var estimateTables = map[string]string{
	"blocks": "content", "translations": "content", "annotations": "content", "unit_decisions": "content",
	"items": "content", "context_objects": "content",
	"projects": "content", "streams": "content", "collections": "content", "project_governance": "content",
	"tm_entries": "memory", "tm_variants": "memory", "tm_entry_entities": "memory", "tm_entry_entity_values": "memory",
	"tm_entry_origins": "memory", "tm_entry_properties": "memory",
	"tb_concepts": "terms", "tb_terms": "terms",
	"voice_profiles": "voices", "voice_profile_renames": "voices",
	"workspaces":       "voice",
	"convergence_work": "left_to_a_person",
}

var readTable = regexp.MustCompile(`(?i)\b(?:from|join)\s+(?:only\s+)?([a-z_][a-z_0-9]*)`)

// A count that reads a table nothing in the basis covers would be kept past a
// change of it. So a new read in the estimate needs an entry here, a part of
// the basis that moves with it, and a change in estimateChanges.
func TestStoredEstimate_BasisCoversEveryTableItReads(t *testing.T) {
	h := newEstimateHarness(t)
	require.NoError(t, h.terms().AddConcept(t.Context(), forbidsWord("c-bravo", "Bravo", false)))
	require.NoError(t, h.memory().Add(t.Context(), estimateMemory("m-1", "Alpha sentence number 1", "Une phrase")))
	h.govern("another")

	sent := pgtest.Queries(t, h.db, func() { h.recount() })
	require.NotEmpty(t, sent)
	read := map[string]string{}
	for _, statement := range sent {
		for _, m := range readTable.FindAllStringSubmatch(statement, -1) {
			read[strings.ToLower(m[1])] = statement
		}
	}
	require.Contains(t, read, "blocks")
	for table, statement := range read {
		if estimateTables[table] == "" && h.isTable(table) {
			assert.Fail(t, "the basis of an estimate does not cover "+table, statement)
		}
	}
}

// isTable reports whether name is a table, and not a name inside a statement.
func (h *estimateHarness) isTable(name string) bool {
	h.t.Helper()
	var is bool
	require.NoError(h.t, h.db.QueryRowContext(h.t.Context(), `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&is))
	return is
}

// A request whose counts hold reads no text and no entry of content memory.
func TestStoredEstimate_AnswersWithoutReadingAText(t *testing.T) {
	h := newEstimateHarness(t)
	first := h.current()
	proj := h.proj()
	var got countedEstimate
	sent := pgtest.Queries(t, h.db, func() {
		var err error
		got, err = h.estimates().current(t.Context(), proj, "main")
		require.NoError(t, err)
	})
	assert.Equal(t, first, got)
	for _, statement := range sent {
		if strings.Contains(statement, "blocks") || strings.Contains(statement, "tm_entries") {
			assert.Contains(t, statement, "count(*)", "it compares the rows and reads none")
		}
	}
	assert.Less(t, len(sent), 25)
}

// estimateGate holds the counts of a harness until the test lets them go on.
type estimateGate struct {
	*bstore.PostgresStore
	asked   chan struct{} // a request has read what is kept
	entered chan struct{} // a count is at its long read
	release chan struct{}
	once    sync.Once
}

func (g *estimateGate) GetStreamEstimate(ctx context.Context, projectID, stream string) (*platstore.StreamEstimate, error) {
	defer func() { g.asked <- struct{}{} }()
	return g.PostgresStore.GetStreamEstimate(ctx, projectID, stream)
}

// EachOriginal is the read of a count that takes the time.
func (g *estimateGate) EachOriginal(ctx context.Context, q platstore.OriginalsQuery, visit func(sb *venue.StoredBlock, open bool) error) error {
	g.entered <- struct{}{}
	select {
	case <-g.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return g.PostgresStore.EachOriginal(ctx, q, visit)
}

func (g *estimateGate) open() { g.once.Do(func() { close(g.release) }) }

// hold makes each count of the harness wait at its long read.
func (h *estimateHarness) hold() *estimateGate {
	g := &estimateGate{PostgresStore: h.cs, asked: make(chan struct{}, 64), entered: make(chan struct{}, 16), release: make(chan struct{})}
	h.s.ContentStore = g
	h.estimates().soon = 10 * time.Millisecond
	h.t.Cleanup(g.open)
	return g
}

// Requests that come while the server counts take the result of that count. A
// request that goes away leaves it to the others.
func TestStoredEstimate_CountsOnceForAllWhoAsk(t *testing.T) {
	h := newEstimateHarness(t)
	g := h.hold()
	proj := h.proj()

	leaves, leave := context.WithCancel(t.Context())
	left := make(chan error, 1)
	go func() {
		_, err := h.estimates().current(leaves, proj, "main")
		left <- err
	}()
	<-g.entered
	results := make(chan countedEstimate, 5)
	for range cap(results) {
		go func() {
			got, err := h.estimates().current(t.Context(), proj, "main")
			assert.NoError(t, err)
			results <- got
		}()
	}
	leave()
	require.ErrorIs(t, <-left, context.Canceled)
	got, err := h.estimates().latest(t.Context(), proj, "main")
	require.NoError(t, err)
	assert.True(t, got.counting)
	assert.Zero(t, got.at)

	g.open()
	first := <-results
	assert.Equal(t, 6, first.Totals.ViaAI)
	for range cap(results) - 1 {
		assert.Equal(t, first, <-results)
	}
	assert.Empty(t, g.entered, "one count for all")
}

// A person who changes something and then asks for the current counts gets
// them, though a count that began before the change was still going on.
func TestStoredEstimate_CurrentIncludesAChangeDuringACount(t *testing.T) {
	h := newEstimateHarness(t)
	g := h.hold()
	before := h.proj()
	go func() { _, _ = h.estimates().current(context.Background(), before, "main") }()
	<-g.asked
	<-g.entered
	b := h.block("a.json", "Alpha sentence number 1")
	b.SetTargetText("fr", "Une phrase")
	h.write(b)
	got := make(chan countedEstimate, 1)
	proj := h.proj()
	go func() {
		c, err := h.estimates().current(t.Context(), proj, "main")
		assert.NoError(t, err)
		got <- c
	}()
	<-g.asked // and joins the count that is going on
	g.open()
	assert.Equal(t, 5, (<-got).Totals.ViaAI)
	assert.Len(t, g.entered, 1, "the joined count was before the change, so there is one more")
}

// A read that fails leaves something out of the counts. The request that
// started the count gets them, and the next one counts again.
func TestStoredEstimate_CountsWithAFailedReadAreNotTakenAgain(t *testing.T) {
	h := newEstimateHarness(t)
	require.NoError(t, h.memory().Add(t.Context(), estimateMemory("m-1", "Alpha sentence number 1", "Une phrase")))
	h.exec(`ALTER TABLE tm_variants RENAME TO tm_variants_away`)
	first := h.current()
	assert.Equal(t, 6, first.Totals.ViaAI, "the content memory could not be read")
	h.exec(`ALTER TABLE tm_variants_away RENAME TO tm_variants`)
	second := h.current()
	assert.Equal(t, 5, second.Totals.ViaAI)
	assert.Equal(t, 1, second.Totals.ViaMemory)
}

func (h *estimateHarness) request(query string) (int, convergenceEstimateView) {
	h.t.Helper()
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/?"+query, nil), rec)
	c.Set("workspace_id", h.ws)
	setCallerPermissions(c, platauth.PermViewContent)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: h.ws}, {Name: "id", Value: h.p}})
	require.NoError(h.t, h.s.HandleConvergenceEstimate(c))
	var view convergenceEstimateView
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &view), rec.Body.String())
	return rec.Code, view
}

// A request of the app does not wait. First there are no counts yet, then it
// gets them, and after a change the older ones with a mark until the server has
// counted again.
func TestStoredEstimate_AnswersAtOnceWithTheCountsItHas(t *testing.T) {
	h := newEstimateHarness(t)
	h.estimates().rest = 0
	h.exec(`SELECT 1`)
	g := h.hold()

	code, view := h.request("wait=false")
	assert.Equal(t, http.StatusAccepted, code)
	assert.True(t, view.Counting)
	assert.Zero(t, view.CountedAt)
	assert.Nil(t, view.Credits)
	g.open()
	code, first := h.request("")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, 6, first.Totals.ViaAI)
	assert.False(t, first.Counting || first.Outdated)
	assert.NotZero(t, first.CountedAt)

	h.exec(`UPDATE stream_estimates SET counted_at = counted_at - interval '1 hour'`)
	g = h.hold()
	b := h.block("a.json", "Alpha sentence number 1")
	b.SetTargetText("fr", "Une phrase")
	h.write(b)
	code, older := h.request("wait=false")
	assert.Equal(t, http.StatusOK, code)
	assert.True(t, older.Counting)
	assert.Equal(t, 6, older.Totals.ViaAI)
	assert.True(t, older.CountedAt.Equal(first.CountedAt.Add(-time.Hour)))
	g.open()
	h.estimates().soon = time.Minute
	code, second := h.request("wait=false")
	assert.Equal(t, http.StatusOK, code)
	assert.False(t, second.Counting || second.Outdated)
	assert.Equal(t, 5, second.Totals.ViaAI)
}

// A stream that keeps changing is not counted all the time for a page that is
// open: for a while after a count the older counts are marked as outdated.
func TestStoredEstimate_RestsAfterACount(t *testing.T) {
	h := newEstimateHarness(t)
	h.estimates().rest = time.Hour
	first := h.current()
	b := h.block("a.json", "Alpha sentence number 1")
	b.SetTargetText("fr", "Une phrase")
	h.write(b)

	_, view := h.request("wait=false")
	assert.True(t, view.Outdated)
	assert.False(t, view.Counting)
	assert.Equal(t, 6, view.Totals.ViaAI)
	assert.Empty(t, h.estimates().counts)

	h.exec(`UPDATE stream_estimates SET counted_at = counted_at - interval '2 hours'`)
	h.estimates().soon = time.Minute
	_, view = h.request("wait=false")
	assert.False(t, view.Counting || view.Outdated)
	assert.Equal(t, 5, view.Totals.ViaAI)
	assert.True(t, view.CountedAt.After(first.at))
}

// failingOriginals fails every count.
type failingOriginals struct{ platstore.ContentStore }

func (f failingOriginals) Unwrap() platstore.ContentStore { return f.ContentStore }

func (failingOriginals) EachOriginal(context.Context, platstore.OriginalsQuery, func(*venue.StoredBlock, bool) error) error {
	return assert.AnError
}

// A count that fails is not started again for each request that comes. The page
// keeps the older counts, and has an error when there are none.
func TestStoredEstimate_AFailedCountRests(t *testing.T) {
	h := newEstimateHarness(t)
	h.estimates().soon = time.Minute
	h.s.ContentStore = failingOriginals{h.cs}
	_, err := h.estimates().latest(t.Context(), h.proj(), "main")
	require.ErrorIs(t, err, assert.AnError)

	h.s.ContentStore = h.cs
	_, err = h.estimates().latest(t.Context(), h.proj(), "main")
	require.ErrorIs(t, err, assert.AnError, "it rests")
	assert.Equal(t, 6, h.current().Totals.ViaAI, "a request that waits counts")

	b := h.block("a.json", "Alpha sentence number 1")
	b.SetTargetText("fr", "Une phrase")
	h.write(b)
	got, err := h.estimates().latest(t.Context(), h.proj(), "main")
	require.NoError(t, err)
	assert.True(t, got.outdated)
	assert.Equal(t, 6, got.Totals.ViaAI)

	h.estimates().rest = 0
	h.exec(`UPDATE stream_estimates SET counted_at = counted_at - interval '1 hour'`)
	got, err = h.estimates().latest(t.Context(), h.proj(), "main")
	require.NoError(t, err)
	assert.Equal(t, 5, got.Totals.ViaAI)
}

// A server that stops ends its counts.
func TestStoredEstimate_CloseEndsTheCounts(t *testing.T) {
	h := newEstimateHarness(t)
	g := h.hold()
	proj := h.proj()
	failed := make(chan error, 1)
	go func() {
		_, err := h.estimates().current(context.Background(), proj, "main")
		failed <- err
	}()
	<-g.entered
	h.estimates().close(t.Context())
	require.ErrorIs(t, <-failed, errServerStopping)
	assert.Empty(t, h.estimates().counts)
}

// A server whose stores have no mark of their state keeps nothing and
// counts for each request.
func TestStoredEstimate_CountsEachTimeWithoutAMark(t *testing.T) {
	h := newEstimateHarness(t)
	h.s.wsStores.pgDB = nil
	h.s.wsStores.termsFactory = func() terms.Store { return &testTermStore{terms.NewInMemoryStore()} }
	first := h.current()
	assert.Equal(t, 6, first.Totals.ViaAI)
	assert.True(t, h.current().at.After(first.at))
	kept, err := h.cs.GetStreamEstimate(t.Context(), h.p, "main")
	require.NoError(t, err)
	assert.Nil(t, kept)
}

// The tables of estimateTables and the changes above are two lists of the same
// thing, so a part of the basis without a change that moves it is a gap.
func TestStoredEstimate_EveryPartOfTheBasisIsCompared(t *testing.T) {
	h := newEstimateHarness(t)
	h.current()
	var parts []string
	rows, err := h.db.QueryContext(t.Context(), `SELECT jsonb_object_keys(basis) FROM stream_estimates`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var part string
		require.NoError(t, rows.Scan(&part))
		parts = append(parts, part)
	}
	require.NoError(t, rows.Err())
	slices.Sort(parts)
	assert.Equal(t, []string{"content", "day", "left_to_a_person", "memory", "release", "terms", "voice", "voices"}, parts)
	for _, part := range parts {
		h.exec(`UPDATE stream_estimates SET basis = jsonb_set(basis, ARRAY[$1], '"other"')`, part)
		before := time.Now()
		assert.True(t, h.current().at.After(before), "%s is not compared", part)
	}
}
