package sync

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

// gapStore is a decidedStore that knows which texts have no translation.
type gapStore struct {
	decidedStore
	gaps  []platstore.UntranslatedUnit
	asked []string
}

func (s *gapStore) ListUntranslated(_ context.Context, _, _ string, languages []string) ([]platstore.UntranslatedUnit, error) {
	s.asked = languages
	return s.gaps, nil
}

func lackingTree(items map[string][]string) venue.Tree {
	tree := venue.Tree{}
	for item, keys := range items {
		tree[item] = venue.TreeItem{Path: item, Keys: keys, Content: keys}
	}
	return tree
}

// The tree names the texts with no translation by their place in the document,
// and a producer reads them back by their keys. A corrected text is listed
// twice under one key, once with each wording, and both places are named.
func TestMarkLacking(t *testing.T) {
	s := &gapStore{gaps: []platstore.UntranslatedUnit{
		{ItemName: "guide.md", Unit: "a", Languages: []string{"fr", "nb"}},
		{ItemName: "guide.md", Unit: "b", Languages: []string{"nb"}},
		{ItemName: "guide.md", Unit: "d", Languages: []string{"nb"}},
		{ItemName: "guide.md", Unit: "unlisted", Languages: []string{"nb"}},
		{ItemName: "other.md", Unit: "a", Languages: []string{"nb"}},
	}}
	d := NewDiffEngine(s, nil)
	tree := lackingTree(map[string][]string{"guide.md": {"a", "b", "c", "d", "b"}, "full.md": {"a"}})
	plain := TreeTag(tree)
	said, err := d.MarkLacking(t.Context(), "p1", "main", tree, []string{"nb", "fr"})
	require.NoError(t, err)
	assert.True(t, said)
	assert.Equal(t, []string{"nb", "fr"}, s.asked)
	assert.Equal(t, map[string][]int{"fr": {0, 0}, "nb": {0, 1, 3, 4}}, tree["guide.md"].Lacks)
	assert.Nil(t, tree["full.md"].Lacks)
	assert.NotContains(t, tree, "other.md", "a document the tree leaves out")
	assert.NotEqual(t, plain, TreeTag(tree), "a gap that closes is another tree")

	lacking := tree.Lacking()
	for key, want := range map[string]bool{"a": true, "b": true, "c": false, "d": true} {
		assert.Equal(t, want, lacking("guide.md", key, "nb"), key)
	}
	assert.False(t, lacking("full.md", "a", "nb"))
	assert.True(t, lacking("new.md", "a", "nb"), "the venue has no such document")
}

// A store that keeps no such record says nothing, and no producer takes that for
// a stream with every translation.
func TestMarkLacking_AStoreThatCannotSay(t *testing.T) {
	tree := lackingTree(map[string][]string{"guide.md": {"a"}})
	said, err := NewDiffEngine(&decidedStore{}, nil).MarkLacking(t.Context(), "p1", "main", tree, []string{"nb"})
	require.NoError(t, err)
	assert.False(t, said)
	assert.Nil(t, tree["guide.md"].Lacks)
}

// The answer has a bound. Past it, a document names one stretch that covers all
// of its gaps, so it may name a text too many and never one too few.
func TestMarkLacking_IsBounded(t *testing.T) {
	const perItem = 9000
	s := &gapStore{}
	items := map[string][]string{}
	for _, item := range []string{"a.json", "b.json", "c.json"} {
		for i := range 2 * perItem {
			key := strconv.Itoa(i)
			items[item] = append(items[item], key)
			if i%2 == 1 {
				s.gaps = append(s.gaps, platstore.UntranslatedUnit{ItemName: item, Unit: key, Languages: []string{"nb"}})
			}
		}
	}
	tree := lackingTree(items)
	_, err := NewDiffEngine(s, nil).MarkLacking(t.Context(), "p1", "main", tree, []string{"nb"})
	require.NoError(t, err)
	assert.Len(t, tree["b.json"].Lacks["nb"], 2*perItem)
	assert.Equal(t, []int{1, 2*perItem - 1}, tree["c.json"].Lacks["nb"])
	lacking := tree.Lacking()
	for _, g := range s.gaps {
		require.True(t, lacking(g.ItemName, g.Unit, "nb"))
	}
	assert.False(t, lacking("a.json", "2", "nb"))
	assert.True(t, lacking("c.json", "2", "nb"))
	assert.False(t, lacking("c.json", "0", "nb"))
}
