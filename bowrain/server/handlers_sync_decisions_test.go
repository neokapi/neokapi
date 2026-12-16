package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// pullPage asks the harness's server for one pull page.
func (h *refHarness) pullPage(t *testing.T, query string) apiclient.RichPullResponse {
	t.Helper()
	c, rec := h.ctx(t, http.MethodGet, "/pull?"+query, "")
	require.NoError(t, h.srv.HandleSyncPull(c))
	require.Equal(t, http.StatusOK, rec.Code)
	var out apiclient.RichPullResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// TestSyncPull_AStoreThatReadsNoPartSendsTheWholeLedger: a store that cannot
// read part of its ledger answers a pull that asks from a position with the
// whole ledger and no position, which is how the client knows to ask for the
// whole ledger next time too.
func TestSyncPull_AStoreThatReadsNoPartSendsTheWholeLedger(t *testing.T) {
	h := newRefHarness(t)
	h.decide(t, "u1", "approved")

	page := h.pullPage(t, "cursor=0&decisions_since=12345")
	require.Len(t, page.Decisions, 1)
	assert.Zero(t, page.DecisionsPosition)

	page = h.pullPage(t, "cursor=0")
	require.Len(t, page.Decisions, 1, "a pull that sends no position gets the whole ledger")
	assert.Zero(t, page.DecisionsPosition)
}

// TestSyncPull_SendsTheLedgerWrittenSinceThePosition runs the pull route over
// PostgreSQL behind the event decorator, as a running server holds it. A pull
// that sends no position gets the whole ledger on every page, as before. One
// that sends a position gets what was written since it, and what it holds
// after reconciling equals what a pull of the whole ledger holds. The store's
// tests hold the part read to exactly the records written since.
func TestSyncPull_SendsTheLedgerWrittenSinceThePosition(t *testing.T) {
	cs, err := bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
	require.NoError(t, err)
	ctx := t.Context()
	p := &platstore.Project{Name: "ledger", DefaultSourceLanguage: model.LocaleEnglish, TargetLanguages: []model.LocaleID{model.LocaleFrench}}
	require.NoError(t, cs.CreateProject(ctx, p))
	require.NoError(t, EnsureMainStream(ctx, cs, p.ID))

	srv := shutdownOnCleanup(t, NewServer(DefaultConfig()))
	srv.ContentStore = cs
	srv.Services = service.NewServices(cs, nil, nil, nil)
	wrapContentStoreLikeTheServer(t, srv)
	h := &refHarness{srv: srv, project: p}

	decide := func(unit, review, at string) {
		t.Helper()
		_, err := cs.UpsertUnitDecisions(ctx, p.ID, refTestStream, []venue.UnitDecision{{
			ItemName: "docs/intro.md", Unit: unit, Variant: "fr",
			Status: "translated", ReviewState: review, DecidedBy: "ana", Updated: at,
		}})
		require.NoError(t, err)
	}
	units := func(ds []venue.UnitDecision) []string {
		var out []string
		for _, d := range ds {
			out = append(out, d.Unit)
		}
		return out
	}

	decide("u1", "approved", "2026-12-01T00:00:00Z")
	decide("u2", "approved", "2026-12-01T00:00:00Z")

	legacy := h.pullPage(t, "cursor=0")
	assert.Equal(t, []string{"u1", "u2"}, units(legacy.Decisions))
	assert.Zero(t, legacy.DecisionsPosition, "a pull that asks from no position is answered as before")

	first := h.pullPage(t, "cursor=0&decisions_since=0")
	assert.Equal(t, []string{"u1", "u2"}, units(first.Decisions), "position 0 is the whole ledger")
	require.Positive(t, first.DecisionsPosition)

	decide("u3", "approved", "2026-12-02T00:00:00Z")
	decide("u1", "", "2026-12-02T00:00:00Z")

	next := h.pullPage(t, "cursor=0&decisions_since="+strconv.FormatInt(first.DecisionsPosition, 10))
	assert.Subset(t, units(next.Decisions), []string{"u1", "u3"}, "what was written since the position")
	assert.GreaterOrEqual(t, next.DecisionsPosition, first.DecisionsPosition)

	held := map[string]venue.UnitDecision{}
	for _, d := range append(first.Decisions, next.Decisions...) {
		held[d.Unit] = d
	}
	whole := map[string]venue.UnitDecision{}
	for _, d := range h.pullPage(t, "cursor=0").Decisions {
		whole[d.Unit] = d
	}
	assert.Equal(t, whole, held)
}
