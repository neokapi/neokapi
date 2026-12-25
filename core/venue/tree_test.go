package venue

import (
	"fmt"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func block(id, text string) *model.Block {
	b := &model.Block{ID: id, Translatable: true}
	b.SetSourceText(text)
	return b
}

// A scope decides whether an item the producer did not mention was deleted or
// simply not looked at, so every reading of a pattern is a decision about
// whether content survives.
func TestScopeCovers(t *testing.T) {
	cases := []struct {
		name  string
		scope Scope
		path  string
		want  bool
	}{
		{"a directory names everything under it", Scope{"web/docs"}, "web/docs/a/b.md", true},
		{"a directory does not name its siblings", Scope{"web/docs"}, "web/docsite/a.md", false},
		{"a directory names itself", Scope{"web/docs"}, "web/docs", true},
		{"a glob matches one segment", Scope{"i18n/*.json"}, "i18n/en.json", true},
		{"a glob does not span separators", Scope{"i18n/*.json"}, "i18n/nested/en.json", false},
		{"a double star spans depth", Scope{"src/**/*.tsx"}, "src/a/b/C.tsx", true},
		{"a double star still respects its prefix", Scope{"src/**/*.tsx"}, "lib/a/C.tsx", false},
		{"a double star matches directly beneath", Scope{"src/**/*.tsx"}, "src/C.tsx", true},
		{"a bare double star is everything", Scope{"**"}, "anything/at/all.md", true},
		{"several patterns are an or", Scope{"a", "b"}, "b/c.md", true},
		{"an empty scope covers nothing", Scope{}, "a.md", false},
		{"an empty pattern covers nothing", Scope{""}, "a.md", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.scope.Covers(tc.path))
		})
	}
}

// The tree carries what each item holds now — including an item that holds
// nothing, which is the only way a file whose last string was deleted can be
// cleaned.
func TestTreeFromBlocksDeclaresEveryItemItRead(t *testing.T) {
	tree := TreeFromBlocks(map[string][]*model.Block{
		"a.json": {block("b1", "Hello"), block("b2", "World")},
		"b.json": {},
	})
	require.Len(t, tree, 2)
	assert.Equal(t, []string{"b1", "b2"}, tree["a.json"].Keys)
	assert.Len(t, tree["a.json"].Content, 2)
	assert.Empty(t, tree["b.json"].Keys)

	keys := tree.BlockKeys()
	require.Contains(t, keys, "b.json")
	assert.Empty(t, keys["b.json"], "an item that read to nothing declares an empty set, not no set")
}

// A block that moved from one file to another keeps its key, so the venue holds
// it wherever it is. Two equal texts under one name are two blocks, and the one
// that has the name now is not held as the other was.
func TestTreeHoldsABlockByItsKey(t *testing.T) {
	holds := Tree{
		"a.json": {Path: "a.json", Keys: []string{"k1", "k2", "k2"}, Record: []string{"r1", "r2", "r2-pushed"}},
		"b.json": {Path: "b.json", Keys: []string{"k3", "k4"}, Record: []string{"r3", ""}},
	}.Holds()
	assert.True(t, holds("k1", "r1"))
	assert.True(t, holds("k2", "r2"))
	assert.True(t, holds("k2", "r2-pushed"), "the text the file last had")
	assert.True(t, holds("k3", "r3"))
	assert.False(t, holds("k2", "r1"), "the block took the name an equal one had")
	assert.False(t, holds("k4", ""))
	assert.False(t, holds("k5", "r1"), "a new block the venue has to be sent")
}

// Renaming a file and pushing must leave one document, at the new path, with
// the identity it had — which is what carries its approvals across.
func TestTreeUnitsResolveARename(t *testing.T) {
	prior := Tree{
		"old/name.json": {Path: "old/name.json", ID: "item-42", Content: []string{"c1", "c2", "c3", "c4"}},
	}.Units()

	current := Tree{
		// Same content at a new path, with one string edited: a rename and an
		// edit in the same revision is ordinary.
		"new/name.json": {Path: "new/name.json", Content: []string{"c1", "c2", "c3", "cX"}},
	}.Units()

	got := reconcile.DocumentUnits(current, prior)
	require.Len(t, got, 1)
	assert.Equal(t, "item-42", got[0].Key, "the renamed file keeps the identity its approvals hang from")
	assert.Equal(t, reconcile.Moved, got[0].Kind)
	assert.Equal(t, "new/name.json", got[0].Path)
}

// A file that merely changed is not a rename, and a genuinely new file is not
// an inheritance.
func TestTreeUnitsSeparateEditsFromArrivals(t *testing.T) {
	prior := Tree{
		"a.json": {Path: "a.json", ID: "item-a", Content: []string{"c1", "c2"}},
	}.Units()

	current := Tree{
		"a.json": {Path: "a.json", Content: []string{"c1", "cZ"}},
		"b.json": {Path: "b.json", Content: []string{"q1", "q2"}},
	}.Units()

	got := reconcile.DocumentUnits(current, prior)
	require.Len(t, got, 2)
	byPath := map[string]reconcile.DocResult{}
	for _, r := range got {
		byPath[r.Path] = r
	}
	assert.Equal(t, "item-a", byPath["a.json"].Key)
	assert.Equal(t, reconcile.Edited, byPath["a.json"].Kind)
	assert.Equal(t, reconcile.New, byPath["b.json"].Kind)
	assert.NotEqual(t, "item-a", byPath["b.json"].Key, "a new file must not inherit another's identity")
}

// A pattern counts towards removal only when the push read a file under it.
func TestScopeEnumerated(t *testing.T) {
	declared := Tree{"app/a.json": {Path: "app/a.json"}}
	cases := []struct {
		name  string
		scope Scope
		path  string
		want  bool
	}{
		{"a pattern with a file covers its other paths", Scope{"app/*.json"}, "app/gone.json", true},
		{"a pattern with no file covers nothing", Scope{"app/*.json", "i18n/*.json"}, "i18n/en.json", false},
		{"a directory with no file covers nothing", Scope{"app", "i18n"}, "i18n/en.json", false},
		{"an empty pattern wins over a broad one that matched", Scope{"**/*.json", "i18n/*.json"}, "i18n/en.json", false},
		{"and in either order", Scope{"i18n/*.json", "**/*.json"}, "i18n/en.json", false},
		{"the broad pattern still covers the rest", Scope{"**/*.json", "i18n/*.json"}, "app/gone.json", true},
		{"an exclusion stays an exclusion", Scope{"app/*.json", "!app/b.json"}, "app/b.json", false},
		{"an empty scope covers nothing", nil, "app/gone.json", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.scope.Enumerated(declared)
			assert.Equal(t, tc.want, got.Covers(tc.path))
			assert.Equal(t, got, got.Enumerated(declared), "applying it twice changes nothing")
		})
	}
}

// An item is gone when the scope covers it and the source neither has it nor
// moved it.
func TestGone(t *testing.T) {
	held := Tree{}
	for path, key := range map[string]string{"app/a.json": "a", "app/b.json": "b", "app/c.json": "c", "other.txt": "o"} {
		held[path] = TreeItem{Path: path, ID: "item-" + key, Keys: []string{key + "1", key + "2"}, Content: []string{"sha-" + key + "1", "sha-" + key + "2"}}
	}
	declared := Tree{
		"app/a.json":     {Path: "app/a.json", Keys: held["app/a.json"].Keys, Content: held["app/a.json"].Content},
		"app/moved.json": {Path: "app/moved.json", Keys: held["app/b.json"].Keys, Content: held["app/b.json"].Content},
	}
	assert.Equal(t, []string{"app/c.json"}, Gone(held, declared, Scope{"app/*.json"}))
	assert.Empty(t, Gone(held, declared, Scope{"app/*.json", "!app/c.json"}))
	assert.Empty(t, Gone(held, declared, nil))
}

// An item is outside the recipe when no pattern mentions it, an exclusion
// included. The count is whole and the list is bounded.
func TestOutsideOf(t *testing.T) {
	held := Tree{"app/a.json": {}, "app/skip.json": {}, "upload.docx": {}}
	got := OutsideOf(held, Tree{"app/a.json": {}}, Scope{"app/a.json", "!app/skip.json"})
	assert.Equal(t, &PushOutside{Count: 1, Items: []string{"upload.docx"}}, got)
	assert.Nil(t, OutsideOf(held, Tree{"upload.docx": {}}, Scope{"app/*.json"}))

	many := Tree{}
	for i := range outsideNamed + 5 {
		many[fmt.Sprintf("u%02d.docx", i)] = TreeItem{}
	}
	got = OutsideOf(many, nil, nil)
	assert.Equal(t, outsideNamed+5, got.Count)
	assert.Len(t, got.Items, outsideNamed)
	assert.Equal(t, "u00.docx", got.Items[0])
}
