package primpact

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
)

func blk(id, text string) *model.Block {
	b := &model.Block{ID: id, Name: id, Translatable: true}
	b.SetSourceText(text)
	return b
}

func untranslatable(id, text string) *model.Block {
	b := blk(id, text)
	b.Translatable = false
	return b
}

func ids(blocks []*model.Block) []string {
	out := make([]string, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, b.ID)
	}
	return out
}

func TestDiff(t *testing.T) {
	cases := []struct {
		name                 string
		base, head           []*model.Block
		wantNew, wantChanged []string
		wantRemoved          []string
	}{
		{
			name:        "new, changed and removed by id",
			base:        []*model.Block{blk("a", "Hello"), blk("b", "Bye"), blk("c", "Gone")},
			head:        []*model.Block{blk("a", "Hello"), blk("b", "Goodbye"), blk("d", "Fresh text")},
			wantNew:     []string{"d"},
			wantChanged: []string{"b"},
			wantRemoved: []string{"c"},
		},
		{
			name:    "renumbered blocks with the same text are unchanged",
			base:    []*model.Block{blk("p1", "One"), blk("p2", "Two")},
			head:    []*model.Block{blk("p1", "Zero"), blk("p2", "One"), blk("p3", "Two")},
			wantNew: []string{"p1"},
		},
		{
			name:    "a file with no base is all new",
			head:    []*model.Block{blk("a", "One"), blk("b", "Two")},
			wantNew: []string{"a", "b"},
		},
		{
			name:        "a removed file is all removed",
			base:        []*model.Block{blk("a", "One")},
			wantRemoved: []string{"a"},
		},
		{
			name: "untranslatable and empty blocks are not content",
			head: []*model.Block{untranslatable("x", "code"), blk("y", "  ")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Diff(tc.base, tc.head)
			assert.ElementsMatch(t, tc.wantNew, ids(d.New), "new")
			assert.ElementsMatch(t, tc.wantChanged, ids(d.Changed), "changed")
			assert.ElementsMatch(t, tc.wantRemoved, ids(d.Removed), "removed")
		})
	}
}

func TestReport_ConclusionNeverFails(t *testing.T) {
	assert.Equal(t, "success", Report{}.Conclusion())
	flagged := Report{Collections: []CollectionImpact{{Name: "docs", New: 1, Words: 2}}}
	assert.Equal(t, "neutral", flagged.Conclusion())
	assert.Equal(t, "neutral", Report{NotRead: []NotRead{{Path: "a.tsx", Reason: "r"}}}.Conclusion())
}

func TestReport_Comment(t *testing.T) {
	rep := Report{
		HeadSHA:     "0123456789abcdef",
		ProjectName: "Site",
		ProjectURL:  "https://app.example/acme/p/proj1",
		Collections: []CollectionImpact{{Name: "docs", New: 2, Changed: 1, Removed: 1, Words: 9}},
		Languages:   []LanguageImpact{{Locale: "fr", NeedsWork: 3, Covered: 1}},
		NotRead:     []NotRead{{Path: "src/App.tsx", Reason: "the project builds content from this file"}},
	}
	body := rep.Comment()
	assert.True(t, strings.HasPrefix(body, Marker+"\n"), "the marker finds the comment again")
	assert.Contains(t, body, "| docs | 2 | 1 | 1 | 9 |")
	assert.Contains(t, body, "| fr | 3 | 1 |")
	assert.Contains(t, body, "`src/App.tsx`")
	assert.Contains(t, body, "kapi push")
	assert.Contains(t, body, "[Open Site in Bowrain](https://app.example/acme/p/proj1)")
	assert.Contains(t, body, "`0123456`")
	assert.NotContains(t, body, "—", "no em dashes")
	for _, banned := range []string{"locali", "translation memory", "l10n"} {
		assert.NotContains(t, strings.ToLower(body), banned)
	}
	assert.Equal(t, "3 blocks to translate, 1 block removed, 1 file not read", rep.Title())
}

func TestParseCommentMode(t *testing.T) {
	assert.Equal(t, CommentWhenNotGreen, ParseCommentMode(""))
	assert.Equal(t, CommentWhenNotGreen, ParseCommentMode("bogus"))
	assert.Equal(t, CommentAlways, ParseCommentMode("always"))
	assert.Equal(t, CommentNever, ParseCommentMode("never"))
	assert.False(t, ValidCommentMode("bogus"))
}
