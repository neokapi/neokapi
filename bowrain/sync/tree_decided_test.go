package sync

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// decidedStore answers the reads a tree is made of from rows a test sets.
type decidedStore struct {
	platstore.ContentStore
	rows     []platstore.BlockHashRow
	verdicts map[string][]platstore.UnitVerdict // by stream
}

func (s *decidedStore) ListItems(context.Context, string, string) ([]*platstore.Item, error) {
	return []*platstore.Item{{ID: "i1", Name: "guide.md"}, {ID: "i2", Name: "plain.md"}, {ID: "i3", Name: "open.md"}}, nil
}

func (s *decidedStore) ListBlockHashes(context.Context, string, string) ([]platstore.BlockHashRow, error) {
	return s.rows, nil
}

func (s *decidedStore) ListVerdicts(_ context.Context, _, stream string) ([]platstore.UnitVerdict, error) {
	return s.verdicts[stream], nil
}

// A producer tells equal texts apart by the order of the document and by what was
// decided on each, so the tree says both, and another order or another verdict is
// another tree to a producer that asks whether anything changed.
func TestLoadTree_SaysTheOrderAndTheVerdicts(t *testing.T) {
	row := func(unit string, position int) platstore.BlockHashRow {
		return platstore.BlockHashRow{ItemName: "guide.md", ID: "row-" + unit, SourceID: unit, ContentHash: "same", ContextHash: unit, Position: position}
	}
	verdict := func(unit, variant, state string) platstore.UnitVerdict {
		return platstore.UnitVerdict{ItemName: "guide.md", Unit: unit, Variant: variant, ReviewState: state}
	}
	s := &decidedStore{
		rows: []platstore.BlockHashRow{row("a", 1), row("b", 2), row("c", 3), row("d", 4)},
		verdicts: map[string][]platstore.UnitVerdict{
			"main":    {verdict("a", "fr", "approved"), verdict("a", "nb", "rejected"), verdict("b", "nb", "approved"), verdict("c", "nb", "rejected")},
			"overlay": {verdict("b", "nb", "rejected")},
		},
	}
	d := NewDiffEngine(s, nil)
	load := func(streams ...string) ([]string, bool, string) {
		t.Helper()
		tree, err := d.LoadTree(t.Context(), "p1", "main", nil)
		require.NoError(t, err)
		require.NoError(t, d.MarkDecided(t.Context(), "p1", tree, streams...))
		return tree["guide.md"].Decided, tree["guide.md"].Ordered, TreeTag(tree)
	}

	decided, ordered, tag := load("main")
	assert.True(t, ordered)
	require.Len(t, decided, 4)
	assert.NotEqual(t, decided[1], decided[2], "an approval and a rejection")
	assert.Empty(t, decided[3])

	onOverlay, _, _ := load("main", "overlay")
	assert.Equal(t, decided[2], onOverlay[1], "the overlay's own verdict counts before main's")
	assert.Equal(t, decided[0], onOverlay[0])

	_, _, again := load("main")
	assert.Equal(t, tag, again)
	s.verdicts["main"][2].ReviewState = "rejected"
	_, _, verdictTag := load("main")
	assert.NotEqual(t, tag, verdictTag, "another verdict")
	s.rows[1], s.rows[2] = s.rows[2], s.rows[1]
	_, _, orderTag := load("main")
	assert.NotEqual(t, verdictTag, orderTag, "another order")
	s.rows[3].Position = 0
	_, ordered, unorderedTag := load("main")
	assert.False(t, ordered, "one text without a place")
	assert.NotEqual(t, orderTag, unorderedTag)
}

// The verdicts travel only for texts that the document has more than once, because
// nothing else asks for them. A document without equal texts has no list.
func TestMarkDecided_OnlyEqualTexts(t *testing.T) {
	row := func(item, unit, content string, position int) platstore.BlockHashRow {
		return platstore.BlockHashRow{ItemName: item, ID: item + unit, SourceID: unit, ContentHash: content, ContextHash: unit, Position: position}
	}
	verdict := func(item, unit string) platstore.UnitVerdict {
		return platstore.UnitVerdict{ItemName: item, Unit: unit, Variant: "nb", ReviewState: "approved"}
	}
	edited := row("guide.md", "e", "edited", 5)
	edited.Pushed = &platstore.BlockVersion{SourceRevision: "pushed", ContentHash: "edited"}
	s := &decidedStore{
		rows: []platstore.BlockHashRow{
			row("guide.md", "a", "same", 1), row("guide.md", "b", "alone", 2), row("guide.md", "c", "same", 3), row("guide.md", "d", "same", 4), edited,
			row("plain.md", "a", "same", 1), row("plain.md", "b", "alone", 2),
			row("open.md", "a", "same", 1), row("open.md", "b", "same", 2), row("open.md", "c", "alone", 3),
		},
		verdicts: map[string][]platstore.UnitVerdict{"main": {
			verdict("guide.md", "a"), verdict("guide.md", "b"), verdict("guide.md", "c"), verdict("guide.md", "e"),
			verdict("plain.md", "a"), verdict("plain.md", "b"),
			verdict("open.md", "c"),
		}},
	}
	d := NewDiffEngine(s, nil)
	tree, err := d.LoadTree(t.Context(), "p1", "main", nil)
	require.NoError(t, err)
	require.NoError(t, d.MarkDecided(t.Context(), "p1", tree, "main"))

	guide := tree["guide.md"]
	require.Equal(t, []string{"a", "b", "c", "d", "e", "e"}, guide.Keys, "e has the text it stored and the one its file last had")
	require.Len(t, guide.Decided, len(guide.Keys))
	assert.NotEmpty(t, guide.Decided[0])
	assert.Equal(t, []string{guide.Decided[0], "", guide.Decided[0], "", "", ""}, guide.Decided)
	assert.Nil(t, tree["plain.md"].Decided, "the other document's equal text is none of this one")
	assert.Nil(t, tree["open.md"].Decided, "nobody decided the equal texts")
}
