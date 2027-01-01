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
	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// estimateHarness is a server that stores its estimates, with one project of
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
	h.s = h.another()
	h.p = h.projectIn("estimate", h.ws)
	// The workspace is written in the voice house. The voice strict allows no
	// text with the word Bravo.
	for name, style := range map[string]coreprofile.StyleRules{"House": {}, "Strict": noBravo} {
		require.NoError(t, vs.InWorkspace(h.ws).CreateProfile(t.Context(), &coreprofile.VoiceProfile{Scope: h.ws, Name: name, Style: style}))
	}
	h.writtenIn("house")
	return h
}

// another returns a server on the stores of the harness.
func (h *estimateHarness) another() *Server {
	s := h.server(nil, nil)
	h.t.Cleanup(func() { s.convergence.Close(context.Background()) })
	s.AuthStore = h.auth
	s.wsStores = newWorkspaceStores()
	s.wsStores.pgDB = h.db
	return s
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

// stored returns the stored counts.
func (h *estimateHarness) stored() countedEstimate {
	h.t.Helper()
	got, err := h.estimates().stored(h.t.Context(), h.proj(), "")
	require.NoError(h.t, err)
	return got
}

// begin starts a count and returns the counts that were stored before.
func (h *estimateHarness) begin() countedEstimate {
	h.t.Helper()
	got, err := h.estimates().begin(h.t.Context(), h.proj(), "")
	require.NoError(h.t, err)
	return got
}

// count starts a count, waits for its end and returns the stored counts.
func (h *estimateHarness) count() countedEstimate {
	h.t.Helper()
	h.begin()
	h.estimates().going.Wait()
	return h.stored()
}

// translate writes one more translation, so a run has one text less to draft.
func (h *estimateHarness) translate(source string) {
	h.t.Helper()
	b := h.block("a.json", source)
	b.SetTargetText("fr", "Une phrase")
	h.write(b)
}

// platformModel sets the model of the platform for a workspace without a
// provider of its own.
func (h *estimateHarness) platformModel(model string) {
	h.s.PlatformConfig = platformconfig.NewInMemoryService(platformconfig.Defaults{AIProvider: "openai", AIDefaultModel: model}, nil)
}

// recount counts the stream, whatever is stored.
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

// estimateChanges are the changes that make the stored counts of a stream stale.
// counts is true for one that changes the numbers of this project.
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
	"a push that retires a file": {true, func(t *testing.T, h *estimateHarness) {
		require.NoError(t, h.cs.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
			_, err := tx.RetireItems(t.Context(), h.p, []string{"b.json"})
			return err
		}))
	}},
	"a translation written in the app": {true, func(_ *testing.T, h *estimateHarness) { h.translate("Alpha sentence number 1") }},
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

// Every change of something the counts are made from makes them stale, though
// nobody announces it. They stay as they were counted, and a new count replaces
// them.
func TestStoredEstimate_AChangeMakesTheCountsStale(t *testing.T) {
	for name, tc := range estimateChanges {
		t.Run(name, func(t *testing.T) {
			h := newEstimateHarness(t)
			first := h.count()
			require.Equal(t, 6, first.Totals.ViaAI)
			require.True(t, first.isCurrent())
			require.Equal(t, first, h.stored(), "nothing changed")

			tc.change(t, h)

			older := h.stored()
			assert.True(t, older.stale, "the change was not found")
			older.stale = false
			assert.Equal(t, first, older)

			second := h.count()
			assert.True(t, second.isCurrent())
			assert.True(t, second.at.After(first.at))
			assert.Equal(t, h.recount(), second.ConvergenceEstimate)
			if tc.counts {
				assert.NotEqual(t, first.ConvergenceEstimate, second.ConvergenceEstimate)
			}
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
		"another default model of the platform": func(_ *testing.T, h *estimateHarness) { h.platformModel("another") },
		"another project of the workspace":      func(_ *testing.T, h *estimateHarness) { h.projectIn("another", h.ws) },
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
			h.platformModel("one")
			first := h.count()
			change(t, h)
			assert.True(t, first.isCurrent())
			assert.Equal(t, first, h.stored())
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

// Counts from a table nothing in the basis covers would stay current past a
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

// A request whose counts are current reads no text and no entry of content
// memory, and none of the two ways to read an estimate writes.
func TestStoredEstimate_AReadTakesFewStatementsAndWritesNothing(t *testing.T) {
	h := newEstimateHarness(t)
	first := h.count()
	for name, read := range map[string]func(context.Context, *platstore.Project, string) (countedEstimate, error){
		"stored": h.estimates().stored, "current": h.estimates().current,
	} {
		proj := h.proj()
		var got countedEstimate
		sent := pgtest.Queries(t, h.db, func() {
			var err error
			got, err = read(t.Context(), proj, "main")
			require.NoError(t, err)
		})
		assert.Equal(t, first, got, name)
		for _, statement := range sent {
			assert.NotRegexp(t, `(?i)\b(insert|update|delete)\b`, statement, name)
			if strings.Contains(statement, "blocks") || strings.Contains(statement, "tm_entries") {
				assert.Contains(t, statement, "count(*)", "%s compares the rows and reads none", name)
			}
		}
		assert.Less(t, len(sent), 25, name)
	}
}

// estimateGate holds the counts of a harness until the test lets them go on.
type estimateGate struct {
	*bstore.PostgresStore
	entered chan struct{} // a count is at its long read
	release chan struct{}
	once    sync.Once
}

// EachOriginal is the read of a count that takes the time.
func (g *estimateGate) EachOriginal(ctx context.Context, q platstore.OriginalsQuery, visit func(sb *venue.StoredBlock, at platstore.OriginalState) error) error {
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
	g := &estimateGate{PostgresStore: h.cs, entered: make(chan struct{}, 16), release: make(chan struct{})}
	h.s.ContentStore = g
	h.t.Cleanup(g.open)
	return g
}

// Of all requests to count a stream one starts a count, on whatever server they
// arrive.
func TestStoredEstimate_CountsOnceForAllWhoAsk(t *testing.T) {
	h := newEstimateHarness(t)
	g := h.hold()
	another := h.another()
	another.ContentStore = g
	proj := h.proj()

	var asking sync.WaitGroup
	for _, s := range []*Server{h.s, another, h.s, another, h.s} {
		asking.Go(func() {
			got, err := s.convergence.estimates.begin(t.Context(), proj, "main")
			if assert.NoError(t, err) {
				assert.True(t, got.counting)
				assert.Zero(t, got.at)
			}
		})
	}
	asking.Wait()
	<-g.entered
	g.open()
	h.estimates().going.Wait()
	another.convergence.estimates.going.Wait()
	assert.Empty(t, g.entered, "one count for all")
	assert.Equal(t, 6, h.stored().Totals.ViaAI)

	assert.True(t, h.begin().isCurrent())
	h.estimates().going.Wait()
	assert.Empty(t, g.entered, "current counts are not counted again")
}

// Counts with a change after they began are stale, though the change was before
// their end.
func TestStoredEstimate_AChangeDuringTheCountMakesItStale(t *testing.T) {
	h := newEstimateHarness(t)
	g := h.hold()
	h.begin()
	<-g.entered
	h.translate("Alpha sentence number 1")
	g.open()
	h.estimates().going.Wait()
	assert.True(t, h.stored().stale)
	second := h.count()
	assert.True(t, second.isCurrent())
	assert.Equal(t, 5, second.Totals.ViaAI)
}

// A read that fails leaves something out of the counts, so they are stale from
// the start.
func TestStoredEstimate_CountsWithAFailedReadAreStale(t *testing.T) {
	h := newEstimateHarness(t)
	require.NoError(t, h.memory().Add(t.Context(), estimateMemory("m-1", "Alpha sentence number 1", "Une phrase")))
	h.exec(`ALTER TABLE tm_variants RENAME TO tm_variants_away`)
	first := h.count()
	assert.Equal(t, 6, first.Totals.ViaAI, "the content memory could not be read")
	assert.True(t, first.stale)
	h.exec(`ALTER TABLE tm_variants_away RENAME TO tm_variants`)
	second := h.count()
	assert.Equal(t, 5, second.Totals.ViaAI)
	assert.Equal(t, 1, second.Totals.ViaMemory)
	assert.True(t, second.isCurrent())
}

func (h *estimateHarness) request(method, query string) (int, convergenceEstimateView) {
	h.t.Helper()
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(httptest.NewRequest(method, "/?"+query, nil), rec)
	c.Set("workspace_id", h.ws)
	setCallerPermissions(c, platauth.PermViewContent)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: h.ws}, {Name: "id", Value: h.p}})
	handle := h.s.HandleConvergenceEstimate
	if method == http.MethodPost {
		handle = h.s.HandleCountConvergenceEstimate
	}
	require.NoError(h.t, handle(c))
	var view convergenceEstimateView
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &view), rec.Body.String())
	return rec.Code, view
}

// The app reads the stored counts, sends a POST when there are none or they are
// stale, and reads again while the server counts.
func TestStoredEstimate_TheAppNeverWaitsForACount(t *testing.T) {
	h := newEstimateHarness(t)
	g := h.hold()

	code, view := h.request(http.MethodGet, "wait=false")
	assert.Equal(t, http.StatusOK, code)
	assert.Zero(t, view.CountedAt)
	assert.False(t, view.Counting || view.Stale)
	assert.Nil(t, view.Credits)
	assert.Empty(t, g.entered, "a GET counts nothing")

	code, view = h.request(http.MethodPost, "")
	assert.Equal(t, http.StatusAccepted, code)
	assert.True(t, view.Counting)
	assert.Zero(t, view.CountedAt)
	_, view = h.request(http.MethodGet, "wait=false")
	assert.True(t, view.Counting)
	g.open()
	h.estimates().going.Wait()
	_, first := h.request(http.MethodGet, "wait=false")
	assert.Equal(t, 6, first.Totals.ViaAI)
	assert.False(t, first.Counting || first.Stale)
	assert.NotZero(t, first.CountedAt)
	code, view = h.request(http.MethodPost, "stream=main")
	assert.Equal(t, http.StatusOK, code, "the counts are current")
	assert.Equal(t, first, view)

	g = h.hold()
	h.translate("Alpha sentence number 1")
	_, older := h.request(http.MethodGet, "wait=false")
	assert.True(t, older.Stale)
	assert.False(t, older.Counting)
	code, older = h.request(http.MethodPost, "")
	assert.Equal(t, http.StatusAccepted, code)
	assert.True(t, older.Stale && older.Counting)
	assert.Equal(t, 6, older.Totals.ViaAI)
	assert.Equal(t, first.CountedAt, older.CountedAt)
	g.open()
	h.estimates().going.Wait()
	_, second := h.request(http.MethodGet, "wait=false")
	assert.False(t, second.Counting || second.Stale)
	assert.Equal(t, 5, second.Totals.ViaAI)
}

// Whether credits are for sale is read for each request and is not stored with the
// counts, because payment can open or close after them.
func TestStoredEstimate_PurchasableFollowsTheServer(t *testing.T) {
	h := newEstimateHarness(t)
	h.s.BillingStore = balanceBillingStore{mockBillingStore: &mockBillingStore{}, balance: 1}
	sells, empty := stripetest.New(), stripetest.New()
	t.Cleanup(sells.Close)
	t.Cleanup(empty.Close)
	addPrices(sells)
	h.s.StripeClient = billing.NewStripeClient("sk_test_1", billing.WithStripeAPI(sells.URL))
	stored := h.count()
	purchasable := func() bool {
		_, view := h.request(http.MethodGet, "wait=false")
		require.True(t, stored.at.Equal(view.CountedAt), "the counts are the stored ones")
		require.NotNil(t, view.Credits)
		return view.Credits.Purchasable
	}
	assert.False(t, purchasable(), "payment is closed")
	h.s.PlatformConfig = openedPayment()
	assert.True(t, purchasable())
	h.s.StripeClient = billing.NewStripeClient("sk_test_1", billing.WithStripeAPI(empty.URL))
	assert.False(t, purchasable(), "the account has no price for credits")
}

// A client that knows only the GET, such as an older kapi up after a push, gets
// current counts and waits for them. The request stores nothing.
func TestStoredEstimate_APlainRequestHasCurrentCounts(t *testing.T) {
	h := newEstimateHarness(t)
	_, first := h.request(http.MethodGet, "")
	assert.Equal(t, 6, first.Totals.ViaAI)
	assert.NotZero(t, first.CountedAt)
	kept, err := h.cs.StreamEstimate(t.Context(), h.p, "main")
	require.NoError(t, err)
	assert.Nil(t, kept)

	stored := h.count()
	h.translate("Alpha sentence number 1")
	_, second := h.request(http.MethodGet, "")
	assert.Equal(t, 5, second.Totals.ViaAI)
	assert.False(t, second.Stale || second.Counting)
	older := h.stored()
	assert.True(t, older.stale)
	assert.Equal(t, stored.at, older.at)
}

// failingOriginals fails every count.
type failingOriginals struct{ platstore.ContentStore }

func (f failingOriginals) Unwrap() platstore.ContentStore { return f.ContentStore }

func (failingOriginals) EachOriginal(context.Context, platstore.OriginalsQuery, func(*venue.StoredBlock, platstore.OriginalState) error) error {
	return assert.AnError
}

// A count that fails leaves the older counts, and the next request to count
// starts another one.
func TestStoredEstimate_AFailedCountLeavesTheOlderOnes(t *testing.T) {
	h := newEstimateHarness(t)
	h.s.ContentStore = failingOriginals{h.cs}
	assert.Equal(t, countedEstimate{}, h.count())
	h.s.ContentStore = h.cs
	first := h.count()
	assert.Equal(t, 6, first.Totals.ViaAI)

	h.translate("Alpha sentence number 1")
	h.s.ContentStore = failingOriginals{h.cs}
	first.stale = true
	assert.Equal(t, first, h.count())
	h.s.ContentStore = h.cs
	assert.Equal(t, 5, h.count().Totals.ViaAI)
}

// A server that stops ends its counts and starts none, so another server can
// count the stream at once.
func TestStoredEstimate_AStoppingServerLeavesNoCountOpen(t *testing.T) {
	h := newEstimateHarness(t)
	g := h.hold()
	h.begin()
	<-g.entered
	assert.True(t, h.stored().counting)
	h.estimates().close(t.Context())
	assert.False(t, h.stored().counting)
	assert.False(t, h.begin().counting)
	assert.False(t, h.stored().counting)

	h.s.convergence = newConvergenceOrchestrator(h.s)
	g.open()
	assert.Equal(t, 6, h.count().Totals.ViaAI)
}

// A server that is gone in the middle of a count holds the stream until the
// count has taken too long.
func TestStoredEstimate_ACountThatNeverEndsIsReplaced(t *testing.T) {
	h := newEstimateHarness(t)
	started, err := h.cs.StartStreamEstimate(t.Context(), h.p, "main", []byte(`{}`), time.Hour)
	require.NoError(t, err)
	require.NotZero(t, started)
	assert.True(t, h.count().counting)
	h.exec(`UPDATE stream_estimates SET started_at = started_at - interval '1 hour'`)
	assert.False(t, h.stored().counting)
	assert.Equal(t, 6, h.count().Totals.ViaAI)
}

// A first import and the end of a run start a count, so a page has current
// numbers. A stream of a pull request is counted when somebody looked at its
// numbers before.
func TestStoredEstimate_CountsAfterAFirstImportAndARun(t *testing.T) {
	t.Run("first import", func(t *testing.T) {
		h := newEstimateHarness(t)
		require.NoError(t, h.s.startOnPushRun(platev.Event{ProjectID: h.p, Data: map[string]string{jobs.DataFirstImport: "true"}}, "on-push"))
		h.estimates().going.Wait()
		assert.Equal(t, 6, h.stored().Totals.ViaAI)
	})
	t.Run("run", func(t *testing.T) {
		h := newEstimateHarness(t)
		release := h.holdStream(h.p, "main")
		h.s.convergence.driveWith(context.Background(), h.start(h.s, h.p), convergence.LoopFuncs{
			Derive: func(context.Context) (convergence.PassState, error) { return convergence.PassState{}, nil },
		})
		release()
		h.estimates().going.Wait()
		assert.Equal(t, 6, h.stored().Totals.ViaAI)
	})
	t.Run("pull request", func(t *testing.T) {
		h := newEstimateHarness(t)
		h.overlayWith(h.p, "pr-7", "a.json")
		h.estimates().refresh(h.p, "pr-7")
		h.estimates().going.Wait()
		kept, err := h.cs.StreamEstimate(t.Context(), h.p, "pr-7")
		require.NoError(t, err)
		assert.Nil(t, kept)

		_, err = h.estimates().begin(t.Context(), h.proj(), "pr-7")
		require.NoError(t, err)
		h.estimates().going.Wait()
		first, err := h.cs.StreamEstimate(t.Context(), h.p, "pr-7")
		require.NoError(t, err)
		h.exec(`UPDATE items SET format = 'yaml' WHERE project_id = $1 AND stream = 'pr-7'`, h.p)
		h.estimates().refresh(h.p, "pr-7")
		h.estimates().going.Wait()
		second, err := h.cs.StreamEstimate(t.Context(), h.p, "pr-7")
		require.NoError(t, err)
		assert.True(t, second.CountedAt.After(first.CountedAt))
	})
}

// A server whose stores have no mark of their state stores nothing and counts
// for each request.
func TestStoredEstimate_CountsEachTimeWithoutAMark(t *testing.T) {
	h := newEstimateHarness(t)
	h.s.wsStores.pgDB = nil
	h.s.wsStores.termsFactory = func() terms.Store { return &testTermStore{terms.NewInMemoryStore()} }
	first := h.stored()
	assert.Equal(t, 6, first.Totals.ViaAI)
	assert.True(t, h.begin().isCurrent())
	assert.True(t, h.stored().at.After(first.at))
	kept, err := h.cs.StreamEstimate(t.Context(), h.p, "main")
	require.NoError(t, err)
	assert.Nil(t, kept)
}

// The tables of estimateTables and the changes above are two lists of the same
// thing, so a part of the basis without a change that moves it is a gap. The
// state of the content is compared in the store.
func TestStoredEstimate_EveryPartOfTheBasisIsCompared(t *testing.T) {
	h := newEstimateHarness(t)
	h.count()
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
	assert.Equal(t, []string{"day", "left_to_a_person", "memory", "release", "terms", "voice", "voices"}, parts)
	for _, part := range parts {
		require.True(t, h.stored().isCurrent())
		h.exec(`UPDATE stream_estimates SET basis = jsonb_set(basis, ARRAY[$1], '"other"')`, part)
		assert.True(t, h.stored().stale, "%s is not compared", part)
		h.count()
	}
}
