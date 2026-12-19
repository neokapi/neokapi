package source

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/ref/refcache"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pagedLedgerServer serves the pull route as a venue that reads its decision
// ledger from a position does: each page answers the content cursor with the
// next page, and the ledger position with the decisions written after it and
// the position reached. pages maps a content cursor to its page. A request
// without decisions_since is answered with no position, as an older venue
// answers.
type pagedLedgerServer struct {
	*httptest.Server
	mu    sync.Mutex
	asked [][2]string // cursor, decisions_since
}

type ledgerPage struct {
	next      int64
	hasMore   bool
	decisions []venue.UnitDecision
	position  int64
}

func (s *pagedLedgerServer) requests() [][2]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][2]string(nil), s.asked...)
}

func newPagedLedgerServer(t *testing.T, projectID string, pages map[int64]ledgerPage) *pagedLedgerServer {
	t.Helper()
	s := &pagedLedgerServer{}
	mux := http.NewServeMux()
	metaPath := "/api/v1/projects/" + projectID
	mux.HandleFunc(metaPath, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ProjectMetadata{
			ID: projectID, DefaultSourceLanguage: "en", TargetLanguages: []string{"fr"},
		})
	})
	mux.HandleFunc(metaPath+"/sync/main/pull", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		s.mu.Lock()
		s.asked = append(s.asked, [2]string{q.Get("cursor"), q.Get("decisions_since")})
		s.mu.Unlock()
		cursor, _ := strconv.ParseInt(q.Get("cursor"), 10, 64)
		page, ok := pages[cursor]
		if !ok {
			// Nothing past the last page: an empty page at the same cursor,
			// and nothing written since the position asked from.
			since, _ := strconv.ParseInt(q.Get("decisions_since"), 10, 64)
			_ = json.NewEncoder(w).Encode(apiclient.RichPullResponse{Cursor: cursor, DecisionsPosition: since})
			return
		}
		resp := apiclient.RichPullResponse{Cursor: page.next, HasMore: page.hasMore, Decisions: page.decisions}
		if q.Get("decisions_since") != "" {
			resp.DecisionsPosition = page.position
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Server.Close)
	return s
}

func approvedOn(unit, at string) venue.UnitDecision {
	return venue.UnitDecision{
		ItemName: "locales/en.json", Unit: unit, Variant: "fr",
		ReviewState: "approved", DecidedBy: "reviewer@example.test", Updated: at,
	}
}

// TestPull_LedgerPagesAddUp: a venue that answers with a ledger position
// sends each page only the decisions written since the position the page
// asked from. The pages of one pull add up to the ledger, the next page asks
// from the position the last one reached, and the position recorded at the
// end is the one the next pull asks from.
func TestPull_LedgerPagesAddUp(t *testing.T) {
	const projectID = "proj-ledger-pages"
	srv := newPagedLedgerServer(t, projectID, map[int64]ledgerPage{
		0:  {next: 10, hasMore: true, decisions: []venue.UnitDecision{approvedOn("greeting", "2026-09-05T10:00:00Z")}, position: 100},
		10: {next: 20, hasMore: false, decisions: []venue.UnitDecision{approvedOn("farewell", "2026-09-05T11:00:00Z")}, position: 110},
	})

	a := &host.App{}
	defer a.Shutdown()
	proj := decisionsProject(t, srv.Server, projectID)
	conn := decisionsConnector(t, a, proj, srv.Server, projectID)

	res, err := conn.Pull(context.Background(), venueconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, res.DecisionsStaged, "the first page's decision and the second's are both recorded")

	saved := refcache.Load(proj.Layout, config.NormalizeServerURL(srv.Server.URL), projectID)
	assert.Equal(t, int64(110), saved.DecisionPosition("main"))

	// The next pull resumes both positions, and keeps the ledger position.
	_, err = conn.Pull(context.Background(), venueconn.PullOptions{})
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	saved = refcache.Load(proj.Layout, config.NormalizeServerURL(srv.Server.URL), projectID)
	assert.Equal(t, int64(110), saved.DecisionPosition("main"))

	assert.Equal(t, [][2]string{{"0", "0"}, {"10", "100"}, {"20", "110"}}, srv.requests())

	st, err := a.OpenProjectState(t.Context(), proj.Root)
	require.NoError(t, err)
	for _, unit := range []string{"greeting", "farewell"} {
		got, found := st.Get(t.Context(), state.Key{Scope: reconcile.DocumentKeyFor("locales/en.json"), Unit: unit, Variant: model.Variant("fr")})
		require.True(t, found, unit)
		assert.Equal(t, "approved", got.Decision.ReviewState, unit)
	}
}

// TestPull_ALedgerWithoutAPositionIsReadWholeNextTime: a page answered with
// no position carries the whole ledger, as an older venue sends it. The pull
// keeps that page's ledger and records no position, so the next pull asks for
// the whole ledger again rather than resuming from a position the venue never
// gave.
func TestPull_ALedgerWithoutAPositionIsReadWholeNextTime(t *testing.T) {
	const projectID = "proj-ledger-whole"
	srv := newDecisionLedgerServer(t, projectID, []venue.UnitDecision{approvedOn("greeting", "2026-09-05T10:00:00Z")})

	a := &host.App{}
	defer a.Shutdown()
	proj := decisionsProject(t, srv.Server, projectID)
	conn := decisionsConnector(t, a, proj, srv.Server, projectID)
	conn.refs.ConsumeDecisions("main", 77)

	res, err := conn.Pull(context.Background(), venueconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, res.DecisionsStaged)
	require.NoError(t, conn.Close())

	saved := refcache.Load(proj.Layout, config.NormalizeServerURL(srv.Server.URL), projectID)
	assert.Zero(t, saved.DecisionPosition("main"), "a whole ledger with no position leaves none recorded")
}
