package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bwblockstore "github.com/neokapi/neokapi/bowrain/store/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/pinned"
)

// A pinned collection opens as a review batch: the deck and the pending
// queue narrowed to its blocks, in each language. A pinned term expands to the
// blocks that use it; an item that names no blocks adds nothing and the scope
// says so. Reading a batch writes nothing.
func TestPinnedReview_NarrowsTheDeckToTheCollectionsBlocks(t *testing.T) {
	s, token := newTestServer(t)
	ctx := t.Context()
	p := pinnedProject(t, s)
	_, err := s.ContentStore.(platstore.ContextObjectStore).BindContextKey(ctx, p.ID, "prj_pinnedreviewpinnedreviewpinn")
	require.NoError(t, err)

	require.NoError(t, s.ContentStore.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "app.txt", Format: "txt", ItemType: "file"}))
	var blocks []*model.Block
	for _, pair := range [][2]string{{"Save", "Lagre"}, {"Cancel", "Avbryt"}, {"Delete", "Slett"}} {
		b := &model.Block{ID: pair[0], Translatable: true}
		b.SetSourceText(pair[0])
		b.SetTargetText("nb", pair[1])
		blocks = append(blocks, b)
	}
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, p.ID, "main", "app.txt", blocks))
	stored, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main", ItemName: "app.txt"})
	require.NoError(t, err)
	keys := map[string]string{}
	for _, sb := range stored {
		keys[sb.Block.SourceText()] = bwblockstore.ContentKey(sb)
	}
	require.NotEmpty(t, keys["Save"])

	base := "/api/v1/test/" + p.ID
	rec := memoryReq(t, s, http.MethodPost, base+"/context/pinned", token,
		`{"name":"Buttons","items":[{"ref":"block:`+keys["Save"]+`"},{"ref":"block:`+keys["Delete"]+`"},{"ref":"concept:c-unused"},{"ref":"document:app.txt"}]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var col pinned.Collection
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &col))

	t.Run("the batch counts each language's waiting translations", func(t *testing.T) {
		rec := memoryReq(t, s, http.MethodGet, base+"/context/pinned/"+col.ID+"/review", token, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out pinnedReviewResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.NotNil(t, out.Scope)
		assert.Equal(t, 2, out.Scope.Blocks)
		assert.Equal(t, 2, out.Scope.PinnedBlocks)
		assert.Equal(t, 1, out.Scope.Terms)
		assert.Equal(t, 1, out.Scope.Other)
		assert.Equal(t, pinnedTermBlocks, out.Scope.TermCap)
		assert.NotEmpty(t, out.Scope.Notes, "the document item is reported as adding nothing")
		require.Len(t, out.Languages, 1)
		assert.Equal(t, "nb", out.Languages[0].Locale)
		assert.Equal(t, 2, out.Languages[0].Waiting)
	})

	t.Run("the deck deals the collection's blocks alone", func(t *testing.T) {
		rec := memoryReq(t, s, http.MethodGet, base+"/review-deck/main?locale=nb&pinned="+col.ID, token, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out reviewDeckResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		var texts []string
		for _, c := range out.Cards {
			texts = append(texts, c.SourceText)
		}
		assert.ElementsMatch(t, []string{"Save", "Delete"}, texts)
		require.NotNil(t, out.Pinned)
		assert.Equal(t, col.ID, out.Pinned.Collection)
		assert.Equal(t, 2, out.Counts.Waiting)
	})

	t.Run("the pending queue narrows the same way", func(t *testing.T) {
		rec := memoryReq(t, s, http.MethodGet, base+"/pending-review/main?locales=nb&pinned="+col.ID, token, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out pendingReviewResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		assert.Equal(t, 2, out.Total)
		require.NotNil(t, out.Pinned)
	})

	t.Run("a collection with no blocks deals nothing", func(t *testing.T) {
		rec := memoryReq(t, s, http.MethodPost, base+"/context/pinned", token, `{"name":"Empty","items":[{"ref":"document:app.txt"}]}`)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var empty pinned.Collection
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &empty))
		rec = memoryReq(t, s, http.MethodGet, base+"/review-deck/main?locale=nb&pinned="+empty.ID, token, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out reviewDeckResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		assert.Empty(t, out.Cards)
		assert.Equal(t, 0, out.Counts.Waiting)
	})

	t.Run("an unknown collection is not found", func(t *testing.T) {
		rec := memoryReq(t, s, http.MethodGet, base+"/review-deck/main?locale=nb&pinned=missing", token, "")
		assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
		rec = memoryReq(t, s, http.MethodGet, base+"/context/pinned/missing/review", token, "")
		assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	})

	t.Run("a viewer cannot open a batch", func(t *testing.T) {
		viewer := memberToken(t, s, "vi", platauth.RoleViewer)
		rec := memoryReq(t, s, http.MethodGet, base+"/context/pinned/"+col.ID+"/review", viewer, "")
		assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	})
}
