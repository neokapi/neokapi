package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/ref/refcache"
	"github.com/neokapi/neokapi/core/registry"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	bconn "github.com/neokapi/neokapi/host/venue/source"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestChangesetURLMatchesTheWebRoute pins the review link the CLI hands out
// against the route the web app actually serves.
//
// It built /<ws>/changesets/<id>, which has never been a route: the app serves
// /<ws>/context/changes/<id>. Every push that proposed governed terminology
// therefore ended by printing a 404: the change-set was real and a reviewer
// was waiting on it, and the only thing pointing at it was wrong, so following
// the link was indistinguishable from nothing having happened.
//
// The assertion reads the route table rather than restating a string, because a
// link that is merely self-consistent is exactly what shipped last time.
func TestChangesetURLMatchesTheWebRoute(t *testing.T) {
	proj := &bproject.Project{
		Recipe: &bproject.Recipe{
			Server: &bproject.ServerSpec{URL: "https://bowrain.cloud/acme/proj123/"},
		},
	}

	got := changesetURL(proj, "cs-42")
	assert.Equal(t, "https://bowrain.cloud/acme/context/changes/cs-42", got)

	// The web app's route table is the authority for that path. Read it: a
	// rename on the frontend must break this test, not the founder's click.
	routes := filepath.Join("..", "..", "packages", "app", "src", "routes", "index.tsx")
	src, err := os.ReadFile(routes)
	require.NoError(t, err,
		"the web route table is the authority for the CLI's review link; if it moved, point this test at it")

	// Reduce to a bool BEFORE asserting. assert.Contains prints its haystack,
	// and the haystack here is the whole route table, 33KB of unrelated TSX
	// inlined as one escaped string, with the sentence explaining the breakage
	// last. A cross-layer test earns its keep only if whoever trips it can see
	// in one line what they broke and why it mattered; buried under forty pages
	// of imports it reads as noise from a package they have never opened.
	assert.True(t, strings.Contains(string(src), `path: "context/changes/$id"`),
		`%s no longer declares path: "context/changes/$id": kapi links /<ws>/context/changes/<id> `+
			`after a push proposes governed terminology, so that link now 404s for everyone it reaches`,
		routes)
	assert.False(t, strings.Contains(string(src), `path: "changesets/$id"`),
		`%s declares path: "changesets/$id": that was the CLI's old broken link; `+
			`if the app now serves it, changesetURL should be pointed back at it deliberately, not by accident`,
		routes)
}

// recordedOp captures one op appended to a change-set during a push.
type recordedOp struct {
	csID    string
	op      string
	payload map[string]any
}

// conceptSyncRecorder records the writes a concept push performs against the
// knowledge-graph surface, so a test can assert ordinary edits went up directly
// while governed edits travelled through a change-set.
type conceptSyncRecorder struct {
	mu         sync.Mutex
	creates    []map[string]any
	changesets []string
	ops        []recordedOp
	submits    []string
}

// conceptSyncServer serves the read + write knowledge-graph surface a concept
// pull/push exercises, recording every write into rec. The two seeded concepts
// (c-greeting, c-cta) and the RELATED relation between them are the pull's
// source of truth; writes are recorded but not applied to the read model.
func conceptSyncServer(t *testing.T) (*httptest.Server, *conceptSyncRecorder) {
	t.Helper()
	rec := &conceptSyncRecorder{}

	concepts := []apiclient.ConceptInfo{
		{
			ID:         "c-greeting",
			Domain:     "ui",
			Definition: "A salutation.",
			Terms: []apiclient.TermInfo{
				{Text: "Hi", Locale: "en", Status: "approved"},
				{Text: "Hello", Locale: "en", Status: "approved"},
			},
			CreatedAt: "2026-01-01T10:00:00Z",
			UpdatedAt: "2026-01-02T10:00:00Z",
		},
		{
			ID:         "c-cta",
			Domain:     "ui",
			Definition: "Call to action.",
			Source:     termtypes.TermSourceBrandVocabulary,
			Advisory:   true,
			Terms: []apiclient.TermInfo{
				{Text: "Get started", Locale: "en", Status: "approved", CompetitorTerm: true, Validity: &graph.Validity{Tags: map[string]string{"market": "UK"}}},
			},
			CreatedAt: "2026-01-01T10:00:00Z",
			UpdatedAt: "2026-01-02T10:00:00Z",
		},
	}
	relation := termtypes.ConceptRelation{
		ID:           "r-1",
		SourceID:     "c-greeting",
		TargetID:     "c-cta",
		RelationType: graph.LabelRelated,
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/v1/{ws}/concepts", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ConceptSearchResult{Concepts: concepts, TotalCount: len(concepts)})
	})
	mux.HandleFunc("GET /api/v1/{ws}/concepts/relations", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]termtypes.ConceptRelation{relation})
	})
	mux.HandleFunc("GET /api/v1/{ws}/concepts/{cid}/relations", func(w http.ResponseWriter, r *http.Request) {
		cid := r.PathValue("cid")
		if cid == relation.SourceID || cid == relation.TargetID {
			_ = json.NewEncoder(w).Encode([]termtypes.ConceptRelation{relation})
			return
		}
		_ = json.NewEncoder(w).Encode([]termtypes.ConceptRelation{})
	})

	// Writes: recorded, not applied.
	mux.HandleFunc("POST /api/v1/{ws}/concepts", func(w http.ResponseWriter, r *http.Request) {
		body := decodeBody(r)
		rec.mu.Lock()
		rec.creates = append(rec.creates, body)
		rec.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(apiclient.ConceptInfo{ID: "c-created"})
	})
	mux.HandleFunc("POST /api/v1/{ws}/changesets", func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		id := "cs-1"
		rec.changesets = append(rec.changesets, id)
		rec.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(apiclient.ChangeSet{ID: id, Name: "kapi push", Status: "draft"})
	})
	mux.HandleFunc("POST /api/v1/{ws}/changesets/{id}/ops", func(w http.ResponseWriter, r *http.Request) {
		body := decodeBody(r)
		op := recordedOp{csID: r.PathValue("id")}
		if s, ok := body["op"].(string); ok {
			op.op = s
		}
		if p, ok := body["payload"].(map[string]any); ok {
			op.payload = p
		}
		rec.mu.Lock()
		rec.ops = append(rec.ops, op)
		rec.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(apiclient.ChangeSetOp{Seq: int64(len(rec.ops))})
	})
	mux.HandleFunc("POST /api/v1/{ws}/changesets/{id}/submit", func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.submits = append(rec.submits, r.PathValue("id"))
		rec.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(apiclient.ChangeSet{ID: r.PathValue("id"), Status: "in_review"})
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, rec
}

func decodeBody(r *http.Request) map[string]any {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	return body
}

// newProjectTerms opens a throwaway project's store and returns its terms
// schema, the shape a concept pull and push now work against. One handle for
// the whole test: the store carries every subsystem, so a second opener would be
// a second connection pool on one file.
func newProjectTerms(t *testing.T) *terms.SQLiteStore {
	t.Helper()
	root := t.TempDir()
	db, err := projectdb.Open(t.Context(), coreproj.Layout{
		Root: root, StateDir: filepath.Join(root, coreproj.StateDirName),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db.Terms()
}

// pullInto runs a concept pull into a fresh project's terms and returns the
// store and the recorded baseline.
func pullInto(t *testing.T, srv *httptest.Server) (*terms.SQLiteStore, *bproject.ConceptBaseline) {
	t.Helper()
	client := apiclient.NewWorkspaceClient(srv.URL, "acme", "proj1", "tok")
	tb := newProjectTerms(t)
	res, baseline, err := PullConcepts(context.Background(), client, tb, nil, false)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.NotNil(t, baseline)
	return tb, baseline
}

// editConcept applies mutate to the named concept and upserts it, simulating a
// local edit between pull and push.
func editConcept(t *testing.T, tb terms.Store, conceptID string, mutate func(*termtypes.Concept)) {
	t.Helper()
	c, ok, err := tb.GetConcept(context.Background(), conceptID)
	require.NoError(t, err)
	require.True(t, ok)
	mutate(&c)
	require.NoError(t, tb.AddConcept(context.Background(), c))
}

func TestPullConceptsWritesTermsAndBaseline(t *testing.T) {
	srv, _ := conceptSyncServer(t)
	client := apiclient.NewWorkspaceClient(srv.URL, "acme", "proj1", "tok")
	tb := newProjectTerms(t)

	res, baseline, err := PullConcepts(context.Background(), client, tb, nil, false)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Concepts)
	assert.Equal(t, 3, res.Terms)
	assert.Equal(t, 1, res.Relations)

	// The baseline carries the pulled concepts + relation for a later push diff.
	require.NotNil(t, baseline)
	assert.Len(t, baseline.Concepts, 2)
	require.Contains(t, baseline.Concepts, "c-greeting")
	assert.Len(t, baseline.Relations, 1)

	// The concepts + relation are queryable in the project's terms for offline
	// gating.
	concepts, err := tb.Concepts(context.Background())
	require.NoError(t, err)
	assert.Len(t, concepts, 2)
	stored, ok, err := tb.GetConcept(t.Context(), "c-cta")
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, stored.Advisory)
	assert.Equal(t, termtypes.TermSourceBrandVocabulary, stored.Source)
	require.Len(t, stored.Terms, 1)
	assert.True(t, stored.Terms[0].CompetitorTerm)
	assert.Equal(t, &graph.Validity{Tags: map[string]string{"market": "UK"}}, stored.Terms[0].Validity)
	rels, err := tb.RelationsOf(context.Background(), "c-greeting", nil)
	require.NoError(t, err)
	require.Len(t, rels, 1)
	assert.Equal(t, graph.LabelRelated, rels[0].RelationType)
}

func TestPullConceptsDryRunWritesNothing(t *testing.T) {
	srv, _ := conceptSyncServer(t)
	client := apiclient.NewWorkspaceClient(srv.URL, "acme", "proj1", "tok")
	tb := newProjectTerms(t)

	res, baseline, err := PullConcepts(context.Background(), client, tb, nil, true)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Concepts)
	require.NotNil(t, baseline)

	// Dry-run must write no concept. The old assertion was that the terms FILE
	// stayed absent, which the merged store cannot answer: every subsystem's
	// schema exists from the store's first open, so emptiness is the only
	// evidence that nothing was written.
	concepts, err := tb.Concepts(context.Background())
	require.NoError(t, err)
	assert.Empty(t, concepts, "dry-run pull must not write into the terms store")
}

// updateFor finds the direct edit of one concept in a plan.
func updateFor(edits *apiclient.TermsEdits, conceptID string) *apiclient.ConceptEdit {
	for i := range edits.Updates {
		if edits.Updates[i].ConceptID == conceptID {
			return &edits.Updates[i]
		}
	}
	return nil
}

func TestPlanConceptsOrdinaryEditAppliesDirectly(t *testing.T) {
	srv, rec := conceptSyncServer(t)
	tb, baseline := pullInto(t, srv)

	// Ordinary edit: change a definition.
	editConcept(t, tb, "c-cta", func(c *termtypes.Concept) {
		c.Definition = "Primary call to action."
	})

	client := apiclient.NewWorkspaceClient(srv.URL, "acme", "proj1", "tok")
	edits, err := PlanConcepts(context.Background(), client, tb, baseline, "")
	require.NoError(t, err)
	require.NotNil(t, edits)

	concepts, _ := edits.Applied()
	assert.Equal(t, 1, concepts)
	assert.Zero(t, edits.Proposed())
	assert.Nil(t, edits.Proposal, "an ordinary edit opens no change-set")

	u := updateFor(edits, "c-cta")
	require.NotNil(t, u, "the edit travels as a direct update")
	assert.Equal(t, "Primary call to action.", u.Concept.Definition)
	assert.Nil(t, updateFor(edits, "c-greeting"))

	// Planning writes nothing: the push carries the edits, and the server
	// applies them in the push's transaction.
	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Empty(t, rec.creates)
	assert.Empty(t, rec.changesets)
}

func TestPlanConceptsGovernedEditProposesChangeSet(t *testing.T) {
	srv, rec := conceptSyncServer(t)
	tb, baseline := pullInto(t, srv)

	// Governed edit: ban a term (approved → forbidden).
	editConcept(t, tb, "c-greeting", func(c *termtypes.Concept) {
		for i := range c.Terms {
			if c.Terms[i].Text == "Hi" {
				c.Terms[i].Status = model.TermForbidden
			}
		}
	})

	client := apiclient.NewWorkspaceClient(srv.URL, "acme", "proj1", "tok")
	edits, err := PlanConcepts(context.Background(), client, tb, baseline, "terms-ref-1")
	require.NoError(t, err)
	require.NotNil(t, edits)

	// The governed transition goes into the proposal, not a direct write.
	assert.Nil(t, updateFor(edits, "c-greeting"), "a governed edit must not be direct-written")
	require.NotNil(t, edits.Proposal)
	assert.Equal(t, conceptPushOrigin, edits.Proposal.Origin)
	assert.Equal(t, "terms-ref-1", edits.Proposal.ExpectedTermsRef,
		"the proposal asserts the terminology it was computed against")
	require.Len(t, edits.Proposal.Ops, 1)

	op := edits.Proposal.Ops[0]
	assert.Equal(t, "term.status", op.Op)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(op.Payload, &payload))
	assert.Equal(t, "c-greeting", payload["concept_id"])
	assert.Equal(t, "Hi", payload["text"])
	assert.Equal(t, "approved", payload["from"])
	assert.Equal(t, "forbidden", payload["to"])

	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Empty(t, rec.changesets, "planning opens no change-set")
	assert.Empty(t, rec.ops)
	assert.Empty(t, rec.submits)
}

func TestPlanConceptsUnchangedIsNil(t *testing.T) {
	srv, _ := conceptSyncServer(t)
	tb, baseline := pullInto(t, srv)

	client := apiclient.NewWorkspaceClient(srv.URL, "acme", "proj1", "tok")
	edits, err := PlanConcepts(context.Background(), client, tb, baseline, "")
	require.NoError(t, err)
	assert.Nil(t, edits, "no local edit plans nothing")
}

func TestPlanConceptsNewConceptCreatesDirectly(t *testing.T) {
	srv, _ := conceptSyncServer(t)
	tb, baseline := pullInto(t, srv)

	// A brand-new local concept with only proposed terms → ordinary create.
	require.NoError(t, tb.AddConcept(context.Background(), termtypes.Concept{
		ID:         "c-new",
		Domain:     "ui",
		Definition: "A freshly minted concept.",
		Terms:      []termtypes.Term{{Text: "Widget", Locale: "en", Status: model.TermProposed}},
	}))

	client := apiclient.NewWorkspaceClient(srv.URL, "acme", "proj1", "tok")
	edits, err := PlanConcepts(context.Background(), client, tb, baseline, "")
	require.NoError(t, err)
	require.NotNil(t, edits)
	require.Len(t, edits.Creates, 1)
	assert.Equal(t, "A freshly minted concept.", edits.Creates[0].Definition)
	assert.Nil(t, edits.Proposal)
}

// TestConceptPull_BaselineSurvivesConnectorCloseThenPushReadsIt is the
// end-to-end regression for the pull-ordering bug: when a concept pull is folded
// into a project pull, the baseline it records must survive the sync connector's
// single deferred Close() and be readable by a later push. The bug was that the
// concept pull wrote the baseline to disk independently and the deferred
// conn.Close() then re-saved the connector's own cache (which never carried the
// baseline), erasing it, so every subsequent push found a nil baseline and was
// permanently inert. This test drives the real conceptPull → SetConceptBaseline
// → conn.Close() → conceptPush sequence against an httptest workspace server.
func TestConceptPull_BaselineSurvivesConnectorCloseThenPushReadsIt(t *testing.T) {
	t.Setenv("KAPI_SERVER_TOKEN", "tok")

	// The App is what reaches the project's store, and it is what closes it:
	// terminology now lives in `.kapi/work/store.db`, so pull, push and the connector
	// all go through the one handle this App memoizes for the root.
	prev := app
	app = &cli.App{}
	t.Cleanup(func() {
		app.Shutdown()
		app = prev
	})

	srv, _ := conceptSyncServer(t)
	t.Setenv("KAPI_SERVER_URL", srv.URL)

	root := t.TempDir()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)

	recipe := &bproject.Recipe{
		Defaults: coreproj.Defaults{SourceLanguage: "en"},
		Server: &bproject.ServerSpec{
			URL:    srv.URL + "/acme/proj1",
			Stream: "main",
		},
	}
	proj, err := bproject.InitProject(t.Context(), root, recipe)
	require.NoError(t, err)

	// Simulate a prior block pull that advanced + saved the stream position, so
	// the connector loads real block-sync state it will flush on its deferred
	// Close().
	seedRefs := refcache.Load(proj.Layout, config.NormalizeServerURL(srv.URL), "proj1")
	seedRefs.Consume("main", 7)
	require.NoError(t, seedRefs.Save(proj.Layout))

	conn, err := bconn.NewSourceConnector(t.Context(), app, proj, reg)
	require.NoError(t, err)

	// Reproduce runPull's exact ordering: the block pull saved the cursor (seeded
	// above), then the folded concept pull records its baseline on the connector,
	// and the single deferred conn.Close() flushes both together.
	func() {
		defer conn.Close()
		res, baseline, cerr := conceptPull(context.Background(), proj, false)
		require.NoError(t, cerr)
		require.NotNil(t, res)
		require.NotNil(t, baseline)
		assert.Equal(t, 2, res.Concepts)
		conn.SetConceptBaseline(baseline)
	}()

	// The baseline written by conceptPull must survive the connector's deferred
	// Close() and coexist with the block-sync cursor.
	reloaded := bproject.LoadSyncCache(proj.Layout)
	assert.Equal(t, int64(7),
		refcache.Load(proj.Layout, config.NormalizeServerURL(srv.URL), "proj1").Ref("main").Content,
		"the block-sync position must persist through the deferred conn.Close()")
	require.NotNil(t, reloaded.ConceptBaseline,
		"concept baseline must survive the deferred conn.Close(), not be erased by it")
	assert.Len(t, reloaded.ConceptBaseline.Concepts, 2)

	// A later push reads that persisted baseline: an ordinary local edit applies
	// directly, proving the baseline round-tripped to disk and is usable, i.e.
	// concept push is not inert after a pull.
	editConcept(t, termsCheckout{app: app, proj: proj}.terms(t), "c-cta", func(c *termtypes.Concept) {
		c.Definition = "Primary call to action."
	})

	edits, _, perr := conceptEdits(context.Background(), proj)
	require.NoError(t, perr)
	require.NotNil(t, edits)
	u := updateFor(edits, "c-cta")
	require.NotNil(t, u)
	assert.Equal(t, "Primary call to action.", u.Concept.Definition)
	assert.Nil(t, edits.Proposal)
}

// A project with no terminology of its own has nothing to push. That is the one
// condition that legitimately skips, and it is a row question the caller asks
// (HasTerms) rather than a stat of a terms file.
func TestPlanConceptsWithoutTermsSkips(t *testing.T) {
	srv, _ := conceptSyncServer(t)
	client := apiclient.NewWorkspaceClient(srv.URL, "acme", "proj1", "tok")

	edits, err := PlanConcepts(context.Background(), client, nil, nil, "")
	require.NoError(t, err)
	assert.Nil(t, edits, "a push carries no terminology when the project has none")
}

// TestPullConceptsAgainRecordsNothing: a pull of terminology the project
// already holds, relations included, adds no operation to the project's log,
// so there is nothing for the next push to send.
func TestPullConceptsAgainRecordsNothing(t *testing.T) {
	t.Setenv("KAPI_SERVER_TOKEN", "tok")
	returnLegApp(t)
	srv, _ := conceptSyncServer(t)
	c := termsCheckout{app: app}
	c.proj, _ = newReturnLegProject(t, srv.URL)

	res, baseline, err := conceptPull(t.Context(), c.proj, false)
	require.NoError(t, err)
	require.Equal(t, 1, res.Relations)
	cache := bproject.LoadSyncCache(c.proj.Layout)
	cache.ConceptBaseline = baseline
	require.NoError(t, cache.Save(c.proj.Layout))
	held := c.newestOp(t)

	_, _, err = conceptPull(t.Context(), c.proj, false)
	require.NoError(t, err)
	assert.Equal(t, held, c.newestOp(t))
}

// A pull reads the relations with one request, however many concepts the
// workspace has. A server from before that route is asked about each concept,
// and the pull gets the same relations.
func TestFetchServerConcepts_ReadsTheRelationsWithOneRequest(t *testing.T) {
	const count = 30
	var concepts []apiclient.ConceptInfo
	var relations []termtypes.ConceptRelation
	name := func(i int) string { return fmt.Sprintf("c-%02d", i) }
	for i := range count {
		concepts = append(concepts, apiclient.ConceptInfo{
			ID: name(i), Terms: []apiclient.TermInfo{{Text: name(i), Locale: "en", Status: "approved"}},
			CreatedAt: "2026-01-01T10:00:00Z", UpdatedAt: "2026-01-02T10:00:00Z",
		})
		if i > 0 {
			relations = append(relations, termtypes.ConceptRelation{
				ID: fmt.Sprintf("r-%02d", i), SourceID: name(i - 1), TargetID: name(i), RelationType: graph.LabelRelated,
			})
		}
	}
	// One relation leads to a concept the workspace did not list.
	relations = append(relations, termtypes.ConceptRelation{ID: "r-99", SourceID: name(0), TargetID: "c-hidden", RelationType: graph.LabelRelated})

	fetch := func(oldServer bool) (kept []termtypes.ConceptRelation, all, each int32) {
		var askedAll, askedEach atomic.Int32
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v1/{ws}/concepts", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(apiclient.ConceptSearchResult{Concepts: concepts, TotalCount: count})
		})
		mux.HandleFunc("GET /api/v1/{ws}/concepts/relations", func(w http.ResponseWriter, r *http.Request) {
			askedAll.Add(1)
			if oldServer {
				http.NotFound(w, r)
				return
			}
			backwards := slices.Clone(relations)
			slices.Reverse(backwards)
			_ = json.NewEncoder(w).Encode(backwards)
		})
		mux.HandleFunc("GET /api/v1/{ws}/concepts/{cid}/relations", func(w http.ResponseWriter, r *http.Request) {
			askedEach.Add(1)
			touching := slices.DeleteFunc(slices.Clone(relations), func(rel termtypes.ConceptRelation) bool {
				return rel.SourceID != r.PathValue("cid") && rel.TargetID != r.PathValue("cid")
			})
			_ = json.NewEncoder(w).Encode(touching)
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()
		_, kept, err := fetchServerConcepts(t.Context(), apiclient.NewWorkspaceClient(srv.URL, "acme", "p1", "token"))
		require.NoError(t, err)
		return kept, askedAll.Load(), askedEach.Load()
	}

	got, all, each := fetch(false)
	assert.Equal(t, relations[:count-1], got)
	assert.EqualValues(t, 1, all)
	assert.Zero(t, each)

	fromOld, _, each := fetch(true)
	assert.Equal(t, got, fromOld)
	assert.EqualValues(t, count, each)
}
