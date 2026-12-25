package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func blockWith(text string, props map[string]string) *Block {
	b := &Block{
		Name:       "greeting",
		Type:       "unit",
		Properties: props,
	}
	b.SetSourceRuns([]Run{{Text: &TextRun{Text: text}}})
	return b
}

// recordHashOf folds a block the way both sides of a transfer fold it: the
// identity's two hashes and the source's revision under one key.
func recordHashOf(b *Block) string {
	id := ComputeIdentity(b)
	return ComputeRecordHash(id.ContentHash, id.ContextHash, RunsRevision(Variant("en"), b.SourceRuns()), ComputeLayoutHash(b), true)
}

// The reason this hash exists: a reader that starts recording something new
// about a block leaves its text alone, so a transfer decision made on the
// content hash reports it unchanged forever. The record hash moves, so the next
// ordinary push carries the block and content already stored acquires the field.
func TestRecordHash_MovesWhenAReaderRecordsSomethingNew(t *testing.T) {
	before := blockWith("Hello", map[string]string{"component": "Header"})
	after := blockWith("Hello", map[string]string{"component": "Header", "hash": "k1_abc"})

	require.Equal(t, ComputeIdentity(before).ContentHash, ComputeIdentity(after).ContentHash,
		"the text did not change, which is exactly why the content hash cannot decide this")
	assert.NotEqual(t, recordHashOf(before), recordHashOf(after))
}

// A derived locator is carried, not identifying. Otherwise inserting a line at
// the top of a file re-uploads everything below it, which is the cost that made
// hashing content alone look attractive in the first place.
func TestRecordHash_IgnoresAdvisoryProperties(t *testing.T) {
	before := blockWith("Hello", map[string]string{"component": "Header", AdvisoryPropertyPrefix + "line": "4"})
	after := blockWith("Hello", map[string]string{"component": "Header", AdvisoryPropertyPrefix + "line": "91"})

	assert.Equal(t, recordHashOf(before), recordHashOf(after))
}

// The other two things a block is stored with. A block renamed or retyped is
// not the block the far side holds, and a push that reports it unchanged leaves
// the server serving a stale name.
func TestRecordHash_CoversNameAndType(t *testing.T) {
	base := blockWith("Hello", nil)

	renamed := blockWith("Hello", nil)
	renamed.Name = "farewell"
	assert.NotEqual(t, recordHashOf(base), recordHashOf(renamed))

	retyped := blockWith("Hello", nil)
	retyped.Type = "heading"
	assert.NotEqual(t, recordHashOf(base), recordHashOf(retyped))
}

// Text still decides, of course.
func TestRecordHash_MovesWithTheText(t *testing.T) {
	assert.NotEqual(t,
		recordHashOf(blockWith("Hello", nil)),
		recordHashOf(blockWith("Goodbye", nil)))
}

// An inline code is content the text hash cannot see: a link whose target
// moved reads as the same text. The revision folded in carries it, so the
// block is transferred and the far side holds the link the source now has.
func TestRecordHash_MovesWithAnInlineCode(t *testing.T) {
	linked := func(href string) *Block {
		b := &Block{Name: "greeting", Type: "unit"}
		b.SetSourceRuns([]Run{
			TextR("Read "),
			{PcOpen: &PcOpenRun{ID: "1", Type: "link", Data: `<a href="` + href + `">`}},
			TextR("the guide"),
			{PcClose: &PcCloseRun{ID: "1", Data: "</a>"}},
		})
		return b
	}
	before, after := linked("/v1/guide"), linked("/v2/guide")

	require.Equal(t, ComputeIdentity(before).ContentHash, ComputeIdentity(after).ContentHash,
		"the text did not change, which is why the content hash cannot decide this")
	assert.NotEqual(t, recordHashOf(before), recordHashOf(after))
}

// An absent property map and an empty one are the same block. The store returns
// nil for a block with no properties while a reader may hand over an empty map,
// so a hash that told them apart would re-upload every propertyless block on
// every push, forever.
func TestRecordHash_NilAndEmptyPropertiesAgree(t *testing.T) {
	assert.Equal(t,
		recordHashOf(blockWith("Hello", nil)),
		recordHashOf(blockWith("Hello", map[string]string{})))
}

// Pinned like the content hash it folds. Changing the fold re-uploads every
// project's whole corpus once, which is survivable but must be deliberate.
func TestRecordHash_GoldenPin(t *testing.T) {
	assert.Equal(t,
		"10b3c6424feb2692b2aef87b0eb7dd3aa5425a64c0973aa1530ab3b6cb5aef76",
		ComputeRecordHash(
			"64ec88ca00b268e5ba1a35678a1b5316d212f4f366b2477232534a8aeca37f3c",
			"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			"r:0123456789abcdef", "", true))
}

// A block that is not translatable folds one more part. Pinned so the hash a
// client and a venue fold for it stays one value.
func TestRecordHash_GoldenPinNotTranslatable(t *testing.T) {
	assert.Equal(t,
		"493fc8134e3ce010ebc0d5cc2f4cb4839e8a43f4005f680c271f5635dc871d0c",
		ComputeRecordHash(
			"64ec88ca00b268e5ba1a35678a1b5316d212f4f366b2477232534a8aeca37f3c",
			"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			"r:0123456789abcdef", "", false))
}

// Where a document puts a text and how it shows it change the transfer and
// nothing a text is known by. Each part of the layout counts on its own.
func TestRecordHash_CoversTheLayout(t *testing.T) {
	plain := blockWith("one two", nil)
	red := Color{Value: "#c00000"}
	cell := func(c CellPosition, size ...TableSize) func(*Block) {
		return func(b *Block) {
			b.SetStructure(&StructureAnnotation{Role: RoleTableCell, Cell: &c, TablesAfter: size})
		}
	}
	at := CellPosition{Table: "t", Row: 1, Column: 1}
	seen := map[string]string{recordHashOf(plain): "plain"}
	for name, set := range map[string]func(*Block){
		"cell":             cell(at),
		"another row":      cell(CellPosition{Table: "t", Row: 2, Column: 1}),
		"more columns":     cell(CellPosition{Table: "t", Row: 1, Column: 1, Columns: 4}),
		"a coloured blank": cell(CellPosition{Table: "t", Row: 1, Column: 1, Blanks: []BlankFill{{Row: 1, Column: 2, Background: red}}}),
		"a table after":    cell(at, TableSize{Rows: 1, Columns: 2}),
		"a red word":       func(b *Block) { b.MarkAppearance(AppearanceAnnotation{}, []Look{{End: 3, Color: red}}) },
		"another red word": func(b *Block) { b.MarkAppearance(AppearanceAnnotation{}, []Look{{End: 4}, {End: 7, Color: red}}) },
		"centred":          func(b *Block) { b.MarkAppearance(AppearanceAnnotation{Align: AlignCenter}, nil) },
	} {
		b := blockWith("one two", nil)
		set(b)
		assert.Equal(t, ComputeIdentity(plain), ComputeIdentity(b), name)
		hash := recordHashOf(b)
		assert.Empty(t, seen[hash], "%s has the hash of %s", name, seen[hash])
		seen[hash] = name
	}
}

// A block in no table that looks like the document's default folds nothing, so
// a venue that was filled before the layout counted asks for none of them.
func TestLayoutHash_EmptyForMostBlocks(t *testing.T) {
	b := blockWith("Hello", map[string]string{"level": "2"})
	b.SetStructure(&StructureAnnotation{Role: RoleHeading, Level: 2})
	assert.Empty(t, ComputeLayoutHash(b))
	b.SetAnno(AnnoAppearance, &AppearanceAnnotation{Color: Color{Value: "red"}, Align: "left"})
	assert.Empty(t, ComputeLayoutHash(b), "what is no name and no colour is never drawn")
}
