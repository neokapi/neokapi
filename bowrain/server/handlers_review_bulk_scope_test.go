package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/pinned"
)

// The bulk pass takes the item, the collection and the pinned collection the
// person reviewed under, as the review queue does, and approves nothing
// outside them: every other passing translation stays pending.
func TestApprovePassing_HonoursTheItemCollectionAndPinnedScopes(t *testing.T) {
	s, token := newTestServer(t)
	ctx := t.Context()
	p := pinnedProject(t, s)
	_, err := s.ContentStore.(platstore.ContextObjectStore).BindContextKey(ctx, p.ID, "prj_bulkscopebulkscopebulkscopeb")
	require.NoError(t, err)
	docs := &platstore.Collection{ID: "c-docs", ProjectID: p.ID, Name: "Docs"}
	require.NoError(t, s.ContentStore.CreateCollection(ctx, docs))

	draft := func(id, src, tgt string) *model.Block {
		b := model.NewBlock(id, src)
		b.Translatable = true
		b.SetTargetText("nb", tgt)
		b.StampTargetProvenance("nb", model.TargetStatusDraft, model.Origin{Kind: model.OriginAI})
		return b
	}
	require.NoError(t, s.ContentStore.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "guide.md", Format: "md", ItemType: "file", CollectionID: docs.ID}))
	require.NoError(t, s.ContentStore.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "app.txt", Format: "txt", ItemType: "file"}))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, p.ID, "main", "guide.md",
		[]*model.Block{draft("g1", "Open the guide", "Åpne veiledningen"), draft("g2", "Read on", "Les videre")}))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, p.ID, "main", "app.txt",
		[]*model.Block{draft("a1", "Save", "Lagre"), draft("a2", "Cancel", "Avbryt"), draft("a3", "Delete", "Slett")}))
	require.NoError(t, s.ContentStore.StoreItem(ctx, p.ID, "main", &platstore.Item{Name: "notes.txt", Format: "txt", ItemType: "file"}))
	require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, p.ID, "main", "notes.txt",
		[]*model.Block{draft("n1", "A note", "Et notat")}))

	byText := map[string]*model.Block{}
	keys := map[string]string{}
	stored, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main"})
	require.NoError(t, err)
	for _, sb := range stored {
		byText[sb.Block.SourceText()] = sb.Block
		keys[sb.Block.SourceText()] = sb.ContentHash
	}
	require.NotEmpty(t, keys["Save"])
	approved := func(text string) bool {
		t.Helper()
		sb, err := s.ContentStore.GetBlock(ctx, p.ID, "main", byText[text].ID)
		require.NoError(t, err)
		ed, _ := sb.Block.TargetEdition("nb")
		return model.TargetStatus(ed.Status) == model.TargetStatusEstablished
	}

	base := "/api/v1/test/" + p.ID
	approve := func(body string) ApprovePassingResponse {
		t.Helper()
		rec := memoryReq(t, s, http.MethodPost, base+"/review/approve-passing", token, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out ApprovePassingResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}

	rec := memoryReq(t, s, http.MethodPost, base+"/context/pinned", token,
		`{"name":"Buttons","items":[{"ref":"block:`+keys["Save"]+`"}]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var col pinned.Collection
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &col))

	rec = memoryReq(t, s, http.MethodPost, base+"/review/approve-passing", token, `{"pinned":"missing"}`)
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	for _, text := range []string{"Open the guide", "Read on", "Save", "Cancel", "Delete", "A note"} {
		assert.False(t, approved(text), "a refused pass approves nothing: %s", text)
	}

	// A dry run counts what each scope would approve, and approves nothing.
	for body, want := range map[string]int{
		`{"dry_run":true}`: 6, `{"dry_run":true,"collection":"c-docs"}`: 2, `{"dry_run":true,"pinned":"` + col.ID + `"}`: 1,
	} {
		res := approve(body)
		assert.Equal(t, want, res.Approved, body)
		assert.Equal(t, 6-want, res.RemainingPending, body)
		assert.False(t, res.ReviewCompleted, body)
	}
	for text := range byText {
		assert.False(t, approved(text), "a dry run approved %s", text)
	}

	// Under the pinned collection, its one block goes and nothing else.
	res := approve(`{"pinned":"` + col.ID + `"}`)
	assert.Equal(t, 1, res.Approved, "%+v", res)
	assert.Equal(t, 5, res.RemainingPending, "the passing translations outside the pin stay pending")
	assert.True(t, approved("Save"))
	for _, text := range []string{"Open the guide", "Read on", "Cancel", "Delete", "A note"} {
		assert.False(t, approved(text), text)
	}

	// Under the Docs collection, its item's blocks go and the others stay.
	res = approve(`{"collection":"c-docs"}`)
	assert.Equal(t, 2, res.Approved, "%+v", res)
	assert.Equal(t, 3, res.RemainingPending)
	assert.True(t, approved("Open the guide"))
	assert.True(t, approved("Read on"))
	for _, text := range []string{"Cancel", "Delete", "A note"} {
		assert.False(t, approved(text), text)
	}

	// Under one item, its blocks go and the other item's stay, though both
	// sit in no collection.
	res = approve(`{"item":"app.txt"}`)
	assert.Equal(t, 2, res.Approved, "%+v", res)
	assert.Equal(t, 1, res.RemainingPending)
	assert.True(t, approved("Cancel"))
	assert.True(t, approved("Delete"))
	assert.False(t, approved("A note"))

	// The ungrouped bucket is a scope of its own: the items in no collection.
	res = approve(`{"collection":""}`)
	assert.Equal(t, 1, res.Approved, "%+v", res)
	assert.Equal(t, 0, res.RemainingPending)
	assert.True(t, approved("A note"))
}
