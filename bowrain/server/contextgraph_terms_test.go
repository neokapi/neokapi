package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	blockwire "github.com/neokapi/neokapi/bowrain/store/blockstore"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
)

// blockTerms asks the route the block page reads for one block's uses_term
// shelf.
func (h *cgHarness) blockTerms(t *testing.T, projectID, key string) contextnav.Shelf {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/?node=block:"+key, nil)
	rec := httptest.NewRecorder()
	c := h.srv.GetEcho().NewContext(req, rec)
	setCallerPermissions(c, platauth.PermViewContent)
	c.Set("workspace_id", cgWorkspace)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: cgWorkspace}, {Name: "id", Value: projectID}})
	require.NoError(t, h.srv.HandleContextNeighbours(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var ans contextnav.NeighboursAnswer
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ans))
	for _, s := range ans.Shelves {
		if s.Relation == "uses_term" {
			return s
		}
	}
	t.Fatalf("no uses_term shelf on block %s", key)
	return contextnav.Shelf{}
}

// A term added after the last push is listed on the block pages that use it.
//
// The graph's uses_term edges are computed from the blocks and the terms
// together, and a push rebuilt them. A workspace whose terms were empty at the
// push (as after the terms rows were rebuilt from the projects' logs) and were
// written afterwards kept edges computed against no terms, and every block
// page said it held no term. A terms change now rebuilds the workspace's
// graphs; until then, a page over an empty terms store says so.
func TestContextNeighbours_ABlockPageListsTermsAddedAfterThePush(t *testing.T) {
	h := newContextGraphHarness(t)
	ctx := t.Context()
	h.srv.startTermsGraphRefresh(h.graph, 10*time.Millisecond)

	proj := h.seedProject(t, ctx, "dogfood", "docs", "Run kapi up to converge.")
	h.srv.rebuildContextGraph(h.graph, platev.Event{
		Type: platev.EventPushCompleted, ProjectID: proj.ID,
		Data: map[string]string{"stream": cgStream, "workspace_slug": cgWorkspace},
	})
	rows, err := h.srv.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: cgStream, ItemName: "docs.json"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	key := blockwire.ContentKey(rows[0])

	before := h.blockTerms(t, proj.ID, key)
	assert.Empty(t, before.Items)
	assert.Equal(t, contextnav.EmptyNoTerms, before.Empty,
		"a page over an empty terms store says the store is empty, not that nothing matched")

	req := httptest.NewRequest(http.MethodPost, "/concepts", strings.NewReader(
		`{"domain":"product","terms":[{"text":"kapi","locale":"en","status":"approved"}]}`))
	req.Header.Set("Content-Type", echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := h.srv.GetEcho().NewContext(req, rec)
	setCallerPermissions(c, platauth.PermManageTerms)
	c.Set("workspace_id", cgWorkspace)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: cgWorkspace}})
	require.NoError(t, h.srv.HandleCreateConcept(c))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	require.Eventually(t, func() bool {
		return len(h.blockTerms(t, proj.ID, key).Items) == 1
	}, 10*time.Second, 20*time.Millisecond, "the terms change rebuilt the graph without a push")
	after := h.blockTerms(t, proj.ID, key)
	assert.Equal(t, "kapi", after.Items[0].Ref.Label)
	assert.Empty(t, after.Empty)

	// A block that uses no term, in a store that holds one, is a plain miss.
	b := &model.Block{ID: "outro", Translatable: true}
	b.SetSourceText("Nothing to see here.")
	require.NoError(t, h.srv.ContentStore.StoreBlocksForItem(ctx, proj.ID, cgStream, "docs.json", []*model.Block{rows[0].Block, b}))
	rows, err = h.srv.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: cgStream, ItemName: "docs.json"})
	require.NoError(t, err)
	for _, sb := range rows {
		if sb.SourceID != "outro" {
			continue
		}
		miss := h.blockTerms(t, proj.ID, blockwire.ContentKey(sb))
		assert.Empty(t, miss.Items)
		assert.Empty(t, miss.Empty, "the store holds a term; this block uses none")
	}
}
