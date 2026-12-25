package source

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/ref/refcache"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// The client half of the freshness layer: what a pull records, what survives a
// deleted cache, and what a push asserts.

// refServer serves a pull that carries a freshness ref, and records the
// assertion the commit that follows sent.
type refServer struct {
	*httptest.Server
	published    ref.Ref
	commitAssert ref.Ref
	commits      int
	// decisionsSent totals the decision records every commit carried, and
	// writesSent the edition writes.
	decisionsSent int
	writesSent    int
	// writes are the edition writes the last commit carried, and decisions
	// its decision records.
	writes    []venue.EditionWrite
	decisions []venue.UnitDecision
	// statusUnavailable makes the push-status route fail, so the ingest is
	// unconfirmable: a server with no worker, or one too old for the endpoint.
	statusUnavailable bool
	// afterCommit is what the ref answers once a commit has landed. It stands
	// in for the ordinary case where the server's fold and this client's
	// differ: an undeclared collection the server keeps, an approval it holds
	// that this client has not pulled.
	afterCommit *ref.Ref
	// unchanged makes the negotiation report the fast path, so a push commits
	// nothing at all.
	unchanged bool
	// publishesNoRef makes a pull answer carry no ref field, which is what a
	// venue too old to publish one sends. It is not the same as publishing an
	// empty ref, and the two must not be read alike.
	publishesNoRef bool
	// byStream answers for a stream holding something other than the project's
	// published ref, which is how a second stream starts: with none of the
	// decisions the first one holds.
	byStream map[string]ref.Ref
	// treeUnavailable fails the tree route, so a push cannot learn what the
	// venue holds and says so rather than assuming.
	treeUnavailable bool
	// tree is what the venue holds of the project's source. It holds nothing
	// when no test says otherwise.
	tree venue.Tree
	// pulled are the decision records a pull answers with: the venue's
	// ledger, each under the key the venue files its unit by.
	pulled []venue.UnitDecision
	// blocks are the blocks a pull answers with, each with the translations
	// the venue holds.
	blocks []apiclient.SyncBlock
	// remembers makes the venue answer a negotiation as one that kept what it
	// was sent: a push that declares the source tree of the last commit is
	// answered unchanged. roots are the root hashes the negotiations declared,
	// and tookRoot the one the last commit followed.
	remembers bool
	roots     []string
	tookRoot  string
}

// streamRef is what this venue holds on one stream.
func (rs *refServer) streamRef(stream string) ref.Ref {
	if r, ok := rs.byStream[stream]; ok {
		return r
	}
	return rs.published
}

func newRefServer(t *testing.T, projectID string, published ref.Ref) *refServer {
	t.Helper()
	rs := &refServer{published: published}

	mux := http.NewServeMux()
	base := "/api/v1/projects/" + projectID
	mux.HandleFunc(base, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ProjectMetadata{
			ID: projectID, DefaultSourceLanguage: "en", TargetLanguages: []string{"fr"},
		})
	})
	// Every sync route exists per stream, because what a venue holds is a
	// question about one stream: a second stream starts out holding none of the
	// decisions the first one does.
	for _, stream := range []string{"main", "feature"} {
		sync := base + "/sync/" + stream
		mux.HandleFunc(sync+"/ref", func(w http.ResponseWriter, _ *http.Request) {
			answer := rs.streamRef(stream)
			if rs.commits > 0 && rs.afterCommit != nil {
				answer = *rs.afterCommit
			}
			_ = json.NewEncoder(w).Encode(answer)
		})
		mux.HandleFunc(sync+"/status", func(w http.ResponseWriter, _ *http.Request) {
			if rs.statusUnavailable {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"push_id": "p1", "status": "completed", "total": 1, "completed": 1,
			})
		})
		mux.HandleFunc(sync+"/pull", func(w http.ResponseWriter, _ *http.Request) {
			answer := apiclient.RichPullResponse{Cursor: rs.streamRef(stream).Content, HasMore: false, Decisions: rs.pulled, Blocks: rs.blocks}
			// A venue too old to publish a ref sends no ref field at all, which
			// is why the field is a pointer: silence and an empty ref are
			// different facts. publishesNoRef asks for the silent one.
			if !rs.publishesNoRef {
				current := rs.streamRef(stream)
				answer.Ref = &current
			}
			_ = json.NewEncoder(w).Encode(answer)
		})
		// A venue that holds nothing: every block the scan reads is missing, so
		// the push uploads. The producer diffs against this rather than against
		// its own cache, which is why the route has to exist for a push to
		// behave at all. The ref it carries is what the push reads to tell
		// whether the venue already holds the record it is about to send.
		mux.HandleFunc(sync+"/tree", func(w http.ResponseWriter, _ *http.Request) {
			if rs.treeUnavailable {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			current := rs.streamRef(stream)
			items := []venue.TreeItem{}
			for _, item := range rs.tree {
				items = append(items, item)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ref": current, "root_hash": "", "items": items,
			})
		})
		mux.HandleFunc(sync+"/push/chunks/", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		mux.HandleFunc(sync+"/push/init", func(w http.ResponseWriter, r *http.Request) {
			var declared apiclient.PushInitRequest
			_ = json.NewDecoder(r.Body).Decode(&declared)
			rs.roots = append(rs.roots, declared.RootHash)
			current := rs.streamRef(stream)
			status := "diff_computed"
			if rs.unchanged || (rs.remembers && declared.RootHash != "" && declared.RootHash == rs.tookRoot) {
				status = apiclient.PushUnchanged
			}
			_ = json.NewEncoder(w).Encode(apiclient.PushInitResponse{
				UploadID: "u1", Status: status, ContextChanged: true, Ref: &current,
			})
		})
		mux.HandleFunc(sync+"/push/commit", func(w http.ResponseWriter, r *http.Request) {
			var manifest apiclient.PushCommitRequest
			_ = json.NewDecoder(r.Body).Decode(&manifest)
			rs.commitAssert = manifest.ExpectedRef
			rs.commits++
			if len(rs.roots) > 0 {
				rs.tookRoot = rs.roots[len(rs.roots)-1]
			}
			rs.decisionsSent += len(manifest.Decisions)
			rs.writesSent += len(manifest.Writes)
			rs.writes = manifest.Writes
			rs.decisions = manifest.Decisions
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"push_id": "p1", "status": "queued"})
		})
	}

	rs.Server = httptest.NewServer(mux)
	t.Cleanup(rs.Close)
	return rs
}

// newRefConnector scaffolds a project pointed at srv with a real client.
func newRefConnector(t *testing.T, srv *httptest.Server, projectID string) *Connector {
	t.Helper()
	root := t.TempDir()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)

	recipe := &bproject.Recipe{
		Defaults:    coreproj.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []coreproj.Collection{{Path: "locales/en.json", Format: &coreproj.FormatSpec{Name: "json"}}},
		Server:      &bproject.ServerSpec{URL: srv.URL + "/projects/" + projectID, Stream: "main"},
	}
	proj, err := bproject.InitProject(t.Context(), root, recipe)
	require.NoError(t, err)

	abs := filepath.Join(root, "locales", "en.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
	require.NoError(t, os.WriteFile(abs, []byte(`{"greeting":"Hello"}`), 0o644))

	client := apiclient.NewProjectBearerClient(srv.URL, projectID, "test-token")
	client.SetStream("main")

	return &Connector{
		app:       testApp(t),
		project:   proj,
		client:    client,
		formatReg: reg,
		cache:     bproject.LoadSyncCache(proj.Layout),
		refs:      refcache.Load(proj.Layout, config.NormalizeServerURL(srv.URL), projectID),
		stream:    "main",
		maxBatch:  1000,
	}
}

// testApp is the host App a connector reaches the project's decision ledger
// through. A push reads the ledger, so a connector built by hand for a test
// needs one exactly as one built by NewLocalConnector does.
func testApp(t *testing.T) *host.App {
	t.Helper()
	devenvtest.DataRoot(t)
	a := &host.App{}
	t.Cleanup(a.Shutdown)
	return a
}

func loadRefs(t *testing.T, conn *Connector) *refcache.Cache {
	t.Helper()
	return refcache.Load(conn.project.Layout,
		config.NormalizeServerURL(conn.project.Recipe.Server.ServerURL()),
		conn.project.Recipe.Server.ProjectID())
}

// TestPull_RecordsTheServersRef: a pull is a client's cheapest contact with the
// server, and it is where a cache that was deleted comes back.
func TestPull_RecordsTheServersRef(t *testing.T) {
	published := ref.Ref{Content: 42, Context: "ctx-1", Terms: "trm-1", Decisions: "dec-1"}
	srv := newRefServer(t, "proj1", published)
	conn := newRefConnector(t, srv.Server, "proj1")

	func() {
		defer conn.Close()
		_, err := conn.Pull(context.Background(), venueconn.PullOptions{})
		require.NoError(t, err)
	}()

	got := loadRefs(t, conn).Ref("main")
	assert.Equal(t, int64(42), got.Content, "the position is what this project consumed")
	assert.Equal(t, "ctx-1", got.Context)
	assert.Equal(t, "trm-1", got.Terms)
	assert.Equal(t, "dec-1", got.Decisions)
}

// TestDeletedRefCacheCostsOneRoundTripNotAWrongResult: the whole justification
// for the file being disposable.
func TestDeletedRefCacheCostsOneRoundTripNotAWrongResult(t *testing.T) {
	published := ref.Ref{Content: 42, Context: "ctx-1", Terms: "trm-1", Decisions: "dec-1"}
	srv := newRefServer(t, "proj1", published)
	conn := newRefConnector(t, srv.Server, "proj1")

	func() {
		defer conn.Close()
		_, err := conn.Pull(context.Background(), venueconn.PullOptions{})
		require.NoError(t, err)
	}()
	before := loadRefs(t, conn).Ref("main")

	require.NoError(t, os.Remove(refcache.PathFor(conn.project.Layout)))
	empty := loadRefs(t, conn).Ref("main")
	require.True(t, empty.IsZero(), "a deleted cache claims nothing")

	// One round trip restores every governance component. The position is this
	// project's own and legitimately starts over, which costs a re-pull of
	// content already on disk, and never a wrong answer.
	fetched, err := conn.client.Ref(context.Background())
	require.NoError(t, err)
	assert.Equal(t, before.Context, fetched.Context)
	assert.Equal(t, before.Terms, fetched.Terms)
	assert.Equal(t, before.Decisions, fetched.Decisions)
}

// TestPull_AServerWithNoRefLeavesTheCachedOneStanding is the rc18/rc21
// compatibility contract on the client side: an answer that says nothing about
// governance must not be recorded as governance being empty.
func TestPull_AServerWithNoRefLeavesTheCachedOneStanding(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 7})
	// Silence, which is what such a venue sends: no ref field at all. A venue
	// that publishes a ref with empty governance is saying its governance is
	// empty, and that answer is recorded rather than merged.
	srv.publishesNoRef = true
	conn := newRefConnector(t, srv.Server, "proj1")
	conn.refs.Observe("main", ref.Ref{Context: "ctx-1", Terms: "trm-1", Decisions: "dec-1"})

	func() {
		defer conn.Close()
		_, err := conn.Pull(context.Background(), venueconn.PullOptions{})
		require.NoError(t, err)
	}()

	got := loadRefs(t, conn).Ref("main")
	assert.Equal(t, "ctx-1", got.Context)
	assert.Equal(t, "trm-1", got.Terms)
	assert.Equal(t, "dec-1", got.Decisions)
	assert.Equal(t, int64(7), got.Content)
}

// TestPush_AssertsTheObservedRef: the compare-and-swap carries what this
// project last observed, not a value fetched at the start of this push: the
// payload was built by diffing against the observed one.
func TestPush_AssertsTheObservedRef(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 99, Context: "ctx-server", Decisions: "dec-server"})
	conn := newRefConnector(t, srv.Server, "proj1")
	conn.refs.Observe("main", ref.Ref{Context: "ctx-observed", Terms: "trm-observed", Decisions: "dec-observed"})

	_, err := conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)

	require.Equal(t, 1, srv.commits)
	assert.Equal(t, "ctx-observed", srv.commitAssert.Context)
	assert.Equal(t, "dec-observed", srv.commitAssert.Decisions)
}

// TestPush_LearnsTheGovernanceItDidNotWrite: a project that pushes before it
// has ever pulled has no cached ref, and the negotiation it already paid for is
// where the components this push does not write come from.
func TestPush_LearnsTheGovernanceItDidNotWrite(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Content: 99, Context: "ctx-server", Terms: "trm-server", Decisions: "dec-server"})
	conn := newRefConnector(t, srv.Server, "proj1")
	require.True(t, conn.refs.Ref("main").IsZero(), "a project that has never pulled claims nothing")

	conn.SetPushContext(apiclient.NewPushContext(nil))

	func() {
		defer conn.Close()
		_, err := conn.Push(context.Background(), venueconn.PushOptions{})
		require.NoError(t, err)
	}()

	assert.Equal(t, "trm-server", loadRefs(t, conn).Ref("main").Terms,
		"governance this push did not write comes from the negotiation")
}

// TestPush_RecordsTheServersGovernanceNotItsOwnFold is the lock-out guard.
//
// The server keeps a collection the recipe no longer declares, and keeps it
// recipe-owned, so the fold it publishes and the fold this client makes over
// what the recipe declares differ, permanently. If the push cached its own fold
// and then asserted it, every later governance push would be refused for a
// collection nobody moved, on a project that could never recover.
func TestPush_RecordsTheServersGovernanceNotItsOwnFold(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{})
	srv.afterCommit = &ref.Ref{Content: 5, Context: "ctx-with-leftover", Decisions: "dec-server"}

	conn := newRefConnector(t, srv.Server, "proj1")
	conn.refs.Consume("main", 31)
	pushCtx := apiclient.NewPushContext(nil)
	conn.SetPushContext(pushCtx)

	func() {
		defer conn.Close()
		_, err := conn.Push(context.Background(), venueconn.PushOptions{})
		require.NoError(t, err)
	}()

	got := loadRefs(t, conn).Ref("main")
	assert.Equal(t, "ctx-with-leftover", got.Context, "the cached component is the server's, read back")
	assert.NotEqual(t, pushCtx.Hash, got.Context, "and not this client's own fold")
	assert.Equal(t, "dec-server", got.Decisions)
	assert.Equal(t, int64(31), got.Content,
		"a queued commit carries no position, and no position is never a rewind")

	// The next push asserts what the server answered, so it is accepted.
	require.NoError(t, conn.Close())
	_, err := conn.Push(context.Background(), venueconn.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, "ctx-with-leftover", srv.commitAssert.Context)
}

// TestPush_ThatCommittedNothingKeepsWhatTheNegotiationReported: the fast path
// wrote nothing, so there is nothing to be unsure about: the negotiation's
// answer still describes the server, and clearing components over a push that
// never happened would send the next one back for no reason.
func TestPush_ThatCommittedNothingKeepsWhatTheNegotiationReported(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Context: "ctx-server", Terms: "trm-server", Decisions: "dec-server"})
	srv.unchanged = true

	conn := newRefConnector(t, srv.Server, "proj1")
	conn.SetPushContext(apiclient.NewPushContext(nil))

	func() {
		defer conn.Close()
		_, err := conn.Push(context.Background(), venueconn.PushOptions{})
		require.NoError(t, err)
	}()

	require.Zero(t, srv.commits, "the fast path commits nothing")
	got := loadRefs(t, conn).Ref("main")
	assert.Equal(t, "ctx-server", got.Context)
	assert.Equal(t, "trm-server", got.Terms)
	assert.Equal(t, "dec-server", got.Decisions)
}

// TestPush_ClaimsNothingWhenTheIngestIsUnconfirmed: a write the server has not
// confirmed leaves the components it carried empty rather than guessed. Empty
// asserts nothing and reads as worth sending again, so the next push re-sends an
// idempotent write instead of asserting a value that may never have landed.
func TestPush_ClaimsNothingWhenTheIngestIsUnconfirmed(t *testing.T) {
	srv := newRefServer(t, "proj1", ref.Ref{Context: "ctx-server", Terms: "trm-server", Decisions: "dec-server"})
	srv.statusUnavailable = true

	conn := newRefConnector(t, srv.Server, "proj1")
	conn.ingestWait = ingestWait{apply: time.Minute, first: time.Millisecond}
	conn.ObserveTermsRef("trm-pulled")
	conn.SetPushContext(apiclient.NewPushContext(nil))

	func() {
		defer conn.Close()
		_, err := conn.Push(context.Background(), venueconn.PushOptions{})
		require.NoError(t, err)
	}()

	got := loadRefs(t, conn).Ref("main")
	assert.Empty(t, got.Context, "an unconfirmed write claims nothing about what it carried")
	assert.Empty(t, got.Decisions)
	assert.Equal(t, "trm-pulled", got.Terms,
		"terminology is not the push path's to refresh, so what a concept pull observed stands")
	assert.True(t, conn.PushContextChanged(), "and the context is worth sending again")
}
