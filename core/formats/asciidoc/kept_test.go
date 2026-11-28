package asciidoc_test

import (
	"bytes"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/format/spec"
	"github.com/neokapi/neokapi/core/formats/asciidoc"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// keptDocument holds one block of every kind that takes prose: the document
// title, a section heading, a paragraph with inline markup, an unordered and
// an ordered list item, an admonition, a block title, the alternative text of
// a block image, and the header and body cells of a table.
const keptDocument = "= Document title\n" +
	":author: A. Writer\n" +
	"\n" +
	"== Section heading\n" +
	"\n" +
	"A paragraph with *bold* text.\n" +
	"\n" +
	"* List item one\n" +
	"\n" +
	". Ordered item one\n" +
	"\n" +
	"NOTE: An admonition line.\n" +
	"\n" +
	".Block title\n" +
	"image::sunset.png[Sunset over the bay]\n" +
	"\n" +
	"|===\n" +
	"| Head A | Head B\n" +
	"\n" +
	"| Cell one | Cell two\n" +
	"|===\n"

// keptKinds lists the block types keptDocument holds, in document order.
var keptKinds = []string{
	"title", "heading", "paragraph", "list-item", "list-item", "admonition",
	"block-title", "alt", "table-cell", "table-cell", "table-cell", "table-cell",
}

// readEditable reads doc and returns its translatable blocks.
func readEditable(t *testing.T, doc string) []*model.Block {
	t.Helper()
	var blocks []*model.Block
	for _, b := range readBlocks(t, doc) {
		if b.Translatable {
			blocks = append(blocks, b)
		}
	}
	return blocks
}

// writeGiven reads doc through the skeleton pair `kapi apply` uses, gives
// the translatable block at index at the content before + its runs + after,
// and writes the document. It returns the written document and the runs
// given.
func writeGiven(t *testing.T, doc string, at int, before, after string) (string, []model.Run, error) {
	t.Helper()
	reader, writer := asciidoc.NewReader(), asciidoc.NewWriter()
	store, err := format.NewWiredSkeleton(reader, writer)
	require.NoError(t, err)
	require.NotNil(t, store)
	t.Cleanup(func() { _ = store.Close() })

	parts, err := spec.ReadParts(reader, []byte(doc))
	require.NoError(t, err)
	var given []model.Run
	i := -1
	for _, p := range parts {
		b, ok := p.Resource.(*model.Block)
		if !ok || !b.Translatable {
			continue
		}
		if i++; i != at {
			continue
		}
		given = slices.Clone(b.SourceRuns())
		if before != "" {
			given = append([]model.Run{model.TextR(before)}, given...)
		}
		if after != "" {
			given = append(given, model.TextR(after))
		}
		b.EditSourceRuns(given)
	}
	require.NotNil(t, given, "the document holds no block %d", at)
	out, err := spec.WriteParts(writer, parts, []byte(doc))
	return string(out), given, err
}

// editTexts returns the edit text of each block.
func editTexts(blocks []*model.Block) []string {
	texts := make([]string, len(blocks))
	for i, b := range blocks {
		texts[i] = model.RunsEditText(b.SourceRuns())
	}
	return texts
}

func TestKeptDocument_HoldsEveryProseKind(t *testing.T) {
	var kinds []string
	for _, b := range readEditable(t, keptDocument) {
		kinds = append(kinds, b.Type)
	}
	assert.Equal(t, keptKinds, kinds)
}

// TestEditedBlock_ASpaceAtAnEndReadsBack gives each block a space at its
// start or its end, writes the document and reads it back. The block reads
// back as given, with its inline markup, and every other block as it was.
//
// A line that starts with a space is a literal paragraph, and the white space
// after a marker or around a table cell separates it from the text. So a
// space there is written as the attribute reference {sp}, which AsciiDoc
// replaces with a space.
func TestEditedBlock_ASpaceAtAnEndReadsBack(t *testing.T) {
	before := readEditable(t, keptDocument)
	for _, edge := range []struct{ name, before, after string }{
		{"a space at the start", " ", ""},
		{"two spaces at the start", "  ", ""},
		{"a space at the end", "", " "},
		{"two spaces at the end", "", "  "},
		{"a space at each end", " ", " "},
	} {
		t.Run(edge.name, func(t *testing.T) {
			for at, b := range before {
				out, given, err := writeGiven(t, keptDocument, at, edge.before, edge.after)
				require.NoError(t, err, "block %d (%s)", at, b.Type)
				want := editTexts(before)
				want[at] = model.RunsEditText(given)
				assert.Equal(t, want, editTexts(readEditable(t, out)), "block %d (%s), written as:\n%s", at, b.Type, out)
			}
		})
	}
}

// TestEditedBlock_AnEdgeTheFormatCannotHoldIsLeftOut gives each block a line
// break or a tab at an end. A block ends at its line and starts after its
// marker, and no attribute stands for a tab, so the writer leaves these out
// and writes the rest: the document is written as it was before the edit. An
// image's alternative text keeps a tab, inside the quotes of its attribute,
// and a block other than a table cell keeps one at the end of its line.
func TestEditedBlock_AnEdgeTheFormatCannotHoldIsLeftOut(t *testing.T) {
	before := readEditable(t, keptDocument)
	everyKind := func(string) bool { return true }
	for _, edge := range []struct {
		name, before, after string
		// leftOut reports the kinds of block that do not hold the edge.
		leftOut func(kind string) bool
	}{
		{"a line break at the end", "", "\n", everyKind},
		{"a carriage return and line break at the end", "", "\r\n", everyKind},
		{"two line breaks at the end", "", "\n\n", everyKind},
		{"a line break at the start", "\n", "", everyKind},
		{"a tab at the start", "\t", "", func(kind string) bool { return kind != "alt" }},
		{"a tab at the end", "", "\t", func(kind string) bool { return kind == "table-cell" }},
	} {
		t.Run(edge.name, func(t *testing.T) {
			for at, b := range before {
				out, given, err := writeGiven(t, keptDocument, at, edge.before, edge.after)
				require.NoError(t, err, "block %d (%s)", at, b.Type)
				want := editTexts(before)
				if edge.leftOut(b.Type) {
					assert.Equal(t, keptDocument, out, "block %d (%s)", at, b.Type)
				} else {
					want[at] = model.RunsEditText(given)
				}
				assert.Equal(t, want, editTexts(readEditable(t, out)), "block %d (%s), written as:\n%s", at, b.Type, out)
				assert.Equal(t, want[at], model.RunsEditText(asciidoc.NewWriter().KeptRuns(b, given)),
					"block %d (%s): what the writer declares it keeps", at, b.Type)
			}
		})
	}
}

// TestKeptRuns_KeepsWhatTheReaderGives pins the other half of the
// declaration: content the reader gave is content the format keeps, a
// listing block included.
func TestKeptRuns_KeepsWhatTheReaderGives(t *testing.T) {
	w := asciidoc.NewWriter()
	const more = "{sp}Starts with a space.\n\n----\n\tcode := 1\n\n----\n\n|===\n| {sp}padded{sp} | plain\n|===\n"
	for _, doc := range []string{keptDocument, mustRead(t, "testdata/sample.adoc"), more} {
		blocks := readBlocks(t, doc)
		require.NotEmpty(t, blocks)
		for _, b := range blocks {
			assert.Equal(t, model.RunsEditText(b.SourceRuns()), model.RunsEditText(w.KeptRuns(b, b.SourceRuns())),
				"block %s (%s)", b.ID, b.Type)
		}
	}
	runs := []model.Run{model.TextR("\n Hello \n")}
	assert.Equal(t, "\n Hello \n", model.RunsEditText(w.KeptRuns(nil, runs)), "content of no block the reader read is kept whole")
}

// TestKeptRuns_ASpaceReferenceHeldAsACodeIsKeptAsTheSpace covers content
// stored when the reader gave every {sp} as an inline code. Where the reader
// now gives the space, the writer declares the code is kept as that space,
// and writes the bytes it wrote before.
func TestKeptRuns_ASpaceReferenceHeldAsACodeIsKeptAsTheSpace(t *testing.T) {
	ref := func(id, name string) model.Run {
		return model.Run{Ph: &model.PlaceholderRun{
			ID: id, Type: "code:variable", SubType: "asciidoc:attribute-ref", Data: "{" + name + "}", Equiv: name,
		}}
	}
	w := asciidoc.NewWriter()
	for _, tc := range []struct {
		name, kind string
		runs       []model.Run
		want       string
	}{
		{"at the start of a paragraph", "paragraph", []model.Run{ref("1", "sp"), model.TextR("Bonjour.")}, " Bonjour."},
		{"at the start of a heading", "heading", []model.Run{ref("1", "sp"), model.TextR("Titre")}, " Titre"},
		{"at both ends of a table cell", "table-cell", []model.Run{ref("1", "sp"), model.TextR("Lundi"), ref("2", "sp")}, " Lundi "},
		{"at the end of a paragraph it stays a code", "paragraph", []model.Run{model.TextR("Bonjour."), ref("1", "sp")}, `Bonjour.<x id="1/"/>`},
		{"inside a paragraph it stays a code", "paragraph", []model.Run{model.TextR("Bon"), ref("1", "sp"), model.TextR("jour.")}, `Bon<x id="1/"/>jour.`},
		{"another reference stays a code", "paragraph", []model.Run{ref("1", "name"), model.TextR(" arrive.")}, `<x id="1/"/> arrive.`},
		{"in an image's alternative text it stays a code", "alt", []model.Run{ref("1", "sp"), model.TextR("Vue")}, `<x id="1/"/>Vue`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := model.NewRunsBlock("tu1", nil)
			b.Type = tc.kind
			given := model.RunsEditText(tc.runs)
			kept := w.KeptRuns(b, tc.runs)
			assert.Equal(t, tc.want, model.RunsEditText(kept))
			assert.Equal(t, given, model.RunsEditText(tc.runs), "the runs given are left as they were")
			assert.Equal(t, tc.want, model.RunsEditText(w.KeptRuns(b, kept)), "a second pass changes nothing")
		})
	}

	// A paragraph read from {sp}Hello., given the stored translation, is
	// written as the file of that translation already holds it.
	const doc = "{sp}Hello.\n"
	reader, writer := asciidoc.NewReader(), asciidoc.NewWriter()
	store, err := format.NewWiredSkeleton(reader, writer)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	parts, err := spec.ReadParts(reader, []byte(doc))
	require.NoError(t, err)
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok {
			b.EditSourceRuns([]model.Run{ref("1", "sp"), model.TextR("Bonjour.")})
		}
	}
	out, err := spec.WriteParts(writer, parts, []byte(doc))
	require.NoError(t, err)
	assert.Equal(t, "{sp}Bonjour.\n", string(out))
	assert.Equal(t, []string{" Bonjour."}, editTexts(readEditable(t, string(out))))
}

// TestSpaceReference_ReadsAsTheSpaceAndWritesItsOwnBytes reads a document
// that spells a space at an end of a block as {sp}. The block reads with the
// space, and the document writes byte for byte with no edit.
func TestSpaceReference_ReadsAsTheSpaceAndWritesItsOwnBytes(t *testing.T) {
	const doc = "= {sp}Title\n\n" +
		"== {sp}Heading\n\n" +
		"{sp}A paragraph with *bold* text.\n\n" +
		"* {sp}Item\n\n" +
		"NOTE: {sp}Admonition.\n\n" +
		".{sp}Block title\n" +
		"Body, where {sp} in the middle stays a reference{sp}\n\n" +
		"|===\n| {sp}Head{sp} | B\n\n| {sp} | \\{sp}\n|===\n"
	want := []string{
		" Title", " Heading", ` A paragraph with <x id="1"/>bold<x id="/1"/> text.`, " Item",
		" Admonition.", " Block title", `Body, where <x id="1/"/> in the middle stays a reference<x id="2/"/>`,
		" Head ", "B", " ", `\<x id="1/"/>`,
	}
	assert.Equal(t, want, editTexts(readEditable(t, doc)))
	assert.Equal(t, doc, skelRoundtrip(t, doc, ""))
	assert.Equal(t, doc, origRoundtrip(t, doc, ""))
}

// TestWriterWithNoSkeleton_WritesASpaceAtTheStartAsAReference writes blocks
// that came from no AsciiDoc document, as a conversion from another format
// does. A paragraph that starts with a space is written with {sp}, so it
// stays a paragraph, and reads back with the space.
func TestWriterWithNoSkeleton_WritesASpaceAtTheStartAsAReference(t *testing.T) {
	ctx := t.Context()
	para := model.NewBlock("tu1", " Starts with a space.")
	para.SetSemanticRole(model.RoleParagraph, 0)
	item := model.NewBlock("tu2", " An item.")
	item.SetSemanticRole(model.RoleListItem, 1)

	var buf bytes.Buffer
	w := asciidoc.NewWriter()
	require.NoError(t, w.SetOutputWriter(&buf))
	require.NoError(t, w.Write(ctx, testutil.PartsToChannel([]*model.Part{
		{Type: model.PartBlock, Resource: para},
		{Type: model.PartBlock, Resource: item},
	})))
	require.NoError(t, w.Close())

	assert.Equal(t, "{sp}Starts with a space.\n* {sp}An item.\n", buf.String())
	assert.Equal(t, []string{" Starts with a space.", " An item."}, editTexts(readEditable(t, buf.String())))
}
