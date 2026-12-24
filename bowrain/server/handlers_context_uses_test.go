package server

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/rulesview"
)

func TestContextUses_CleansTheWordings(t *testing.T) {
	many := make([]string, usesMaxForms+1)
	for i := range many {
		many[i] = "word " + strconv.Itoa(i)
	}
	got, err := contextUsesRequest{Forms: []string{" Quickcast", "", " ", "Quickcast", "quick cast"}}.wordings()
	require.NoError(t, err)
	assert.Equal(t, []string{"Quickcast", "quick cast"}, got)
	got, err = contextUsesRequest{Forms: append(many[:usesMaxForms:usesMaxForms], many[0], "")}.wordings()
	require.NoError(t, err)
	assert.Len(t, got, usesMaxForms, "a repeat and a blank do not count")
	_, err = contextUsesRequest{Forms: many}.wordings()
	assert.Error(t, err)
}

// A letter that stands in every block is looked for in all of them, and the
// walk holds the ten addresses it answers with and no block.
func TestContextUses_HoldsNoBlock(t *testing.T) {
	s, _ := newTestServer(t)
	ctx := t.Context()
	p := pinnedProject(t, s)
	const docs, perDoc = 30, 50
	for d := range docs {
		// Stored last to first, so the order of the answer is not theirs.
		doc := fmt.Sprintf("page-%02d.md", docs-1-d)
		blocks := make([]*model.Block, perDoc)
		for i := range blocks {
			text := "Any page says that."
			if i%2 == 1 {
				text = "It is a page."
			}
			blocks[i] = model.NewBlock(fmt.Sprintf("%s-%d", doc, i), text)
			blocks[i].Translatable = true
		}
		require.NoError(t, s.ContentStore.StoreBlocksForItem(ctx, p.ID, "main", doc, blocks))
	}
	scope := platstore.BlockQuery{ProjectID: p.ID, Stream: "main", TextAny: []string{"a"}}
	re := rulesview.FormMatcher(scope.TextAny, false)

	all, err := usesOf(ctx, s.ContentStore, scope, re, usesMaxBlocks)
	require.NoError(t, err)
	assert.Equal(t, docs*perDoc, all.read, "the database hands over every block that holds the letter")
	assert.Equal(t, docs*perDoc/2, all.Blocks, "the ones that write it as a word")
	assert.True(t, all.Complete)
	require.Len(t, all.Places, rulesview.MaxPlaces)
	assert.LessOrEqual(t, cap(all.Places), 2*rulesview.MaxPlaces, "never more than the answer shows, and one")
	for _, at := range all.Places {
		assert.Equal(t, "page-00.md", at.Doc, "the first by document")
		assert.Equal(t, "a", at.Words)
	}

	stopped, err := usesOf(ctx, s.ContentStore, scope, re, 200)
	require.NoError(t, err)
	assert.Equal(t, 200, stopped.read)
	assert.False(t, stopped.Complete, "there are at least as many as it found")
	assert.Positive(t, stopped.Blocks)
	assert.Less(t, stopped.Blocks, all.Blocks)

	exact, err := usesOf(ctx, s.ContentStore, scope, re, docs*perDoc)
	require.NoError(t, err)
	assert.True(t, exact.Complete, "a walk that ends at its bound has looked at all of them")
}
