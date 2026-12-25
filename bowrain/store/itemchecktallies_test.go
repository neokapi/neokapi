package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
)

// A tally is one row per item of a stream: recording it again replaces it,
// another stream and another project hold their own, and an empty stream is
// the main one.
func TestItemCheckTallies_OnePerItem(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	other := createTestProject(t, s)
	at := time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC)

	none, err := s.ListItemCheckTallies(ctx, p.ID, "main")
	require.NoError(t, err)
	assert.Empty(t, none)

	require.NoError(t, s.PutItemCheckTally(ctx, platstore.ItemCheckTally{ProjectID: p.ID, ItemID: "item-b", Findings: 3, Fixable: 1, CheckedAt: at}))
	require.NoError(t, s.PutItemCheckTally(ctx, platstore.ItemCheckTally{ProjectID: p.ID, Stream: "main", ItemID: "item-a", Findings: 0, CheckedAt: at}))
	require.NoError(t, s.PutItemCheckTally(ctx, platstore.ItemCheckTally{ProjectID: p.ID, Stream: "main", ItemID: "item-b", Findings: 1, Fixable: 1, Basis: "rules/texts", CheckedAt: at.Add(time.Hour)}))
	require.NoError(t, s.PutItemCheckTally(ctx, platstore.ItemCheckTally{ProjectID: p.ID, Stream: "draft", ItemID: "item-a", Findings: 7, CheckedAt: at}))

	got, err := s.ListItemCheckTallies(ctx, p.ID, "")
	require.NoError(t, err)
	assert.Equal(t, []platstore.ItemCheckTally{
		{ProjectID: p.ID, Stream: "main", ItemID: "item-a", Findings: 0, CheckedAt: at},
		{ProjectID: p.ID, Stream: "main", ItemID: "item-b", Findings: 1, Fixable: 1, Basis: "rules/texts", CheckedAt: at.Add(time.Hour)},
	}, got, "recording again replaces the tally")

	draft, err := s.ListItemCheckTallies(ctx, p.ID, "draft")
	require.NoError(t, err)
	require.Len(t, draft, 1)
	assert.Equal(t, 7, draft[0].Findings)

	elsewhere, err := s.ListItemCheckTallies(ctx, other.ID, "main")
	require.NoError(t, err)
	assert.Empty(t, elsewhere, "another project holds its own tallies")

	require.Error(t, s.PutItemCheckTally(ctx, platstore.ItemCheckTally{ProjectID: p.ID}), "a tally names its item")

	require.NoError(t, s.DeleteItemCheckTally(ctx, p.ID, "", "item-a"))
	require.NoError(t, s.DeleteItemCheckTally(ctx, p.ID, "main", "no-such-item"), "deleting a tally an item does not hold is no error")
	got, err = s.ListItemCheckTallies(ctx, p.ID, "main")
	require.NoError(t, err)
	require.Len(t, got, 1, "deleting one item's tally leaves the others")
	assert.Equal(t, "item-b", got[0].ItemID)
	draft, err = s.ListItemCheckTallies(ctx, p.ID, "draft")
	require.NoError(t, err)
	assert.Len(t, draft, 1, "another stream's tally of the same item stays")
}

// A tally keeps its rules: each rule's key, subject, message, concept, failing
// mark and count read back as they were recorded, and recording the item
// again replaces them.
func TestItemCheckTallies_KeepTheRules(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	at := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	rules := []platstore.RuleTally{
		{Key: "terms.vocabulary:utilize", Rule: "terms.vocabulary", Subject: "utilize", Message: "Use \"use\"", ConceptID: "c-use", Fails: true, Count: 4},
		{Key: "voice.style", Rule: "voice.style", Message: "Prohibited pattern: exclamation", Count: 1},
	}
	require.NoError(t, s.PutItemCheckTally(ctx, platstore.ItemCheckTally{ProjectID: p.ID, ItemID: "item-a", Findings: 5, Rules: rules, CheckedAt: at}))
	got, err := s.ListItemCheckTallies(ctx, p.ID, "main")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, rules, got[0].Rules)

	require.NoError(t, s.PutItemCheckTally(ctx, platstore.ItemCheckTally{ProjectID: p.ID, ItemID: "item-a", CheckedAt: at}))
	got, err = s.ListItemCheckTallies(ctx, p.ID, "main")
	require.NoError(t, err)
	assert.Empty(t, got[0].Rules, "a clean item holds no rules")
}

// An item's digest names its source texts on the main stream: another text, one
// more and one fewer change it, and a translation or another item does not.
func TestItemSourceDigests_NameTheTexts(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	write := func(stream, item string, texts ...string) {
		t.Helper()
		require.NoError(t, s.StoreItem(ctx, p.ID, stream, &platstore.Item{Name: item, Format: "markdown", ItemType: "file"}))
		var blocks []*model.Block
		for _, text := range texts {
			blocks = append(blocks, model.NewBlock(item+text, text))
		}
		require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, stream, item, blocks))
	}
	digests := func() map[string]string {
		t.Helper()
		got, err := s.ItemSourceDigests(ctx, p.ID)
		require.NoError(t, err)
		return got
	}
	assert.Empty(t, digests())

	write("main", "a.md", "one", "two")
	write("main", "b.md", "one")
	first := digests()
	require.Len(t, first, 2)

	blocks, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main", ItemName: "a.md"})
	require.NoError(t, err)
	blocks[0].SetTargetText("fr", "un")
	require.NoError(t, s.StoreBlocksForItem(ctx, p.ID, "main", "a.md", []*model.Block{blocks[0].Block, blocks[1].Block}))
	assert.Equal(t, first, digests(), "a translation is no other source")

	write("main", "a.md", "one", "two", "three")
	more := digests()
	assert.NotEqual(t, first["a.md"], more["a.md"])
	assert.Equal(t, first["b.md"], more["b.md"])

	write("main", "a.md", "one", "Two")
	fewer := digests()["a.md"]
	assert.NotContains(t, []string{first["a.md"], more["a.md"]}, fewer)
}
