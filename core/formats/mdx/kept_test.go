package mdx_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/format/spec"
	"github.com/neokapi/neokapi/core/formats/mdx"
	"github.com/neokapi/neokapi/core/model"
)

// keptDoc holds two JSX text children, one beside a tag with no white space
// between them and one beside a space the skeleton holds, and an attribute
// value with white space inside its quotes.
const keptDoc = "<Card>Click<Link to=\"/x\">here</Link> now</Card>\n\n" +
	"<TabItem label=\" A tab label \">\n\nBody prose.\n\n</TabItem>\n"

// writeKept reads doc through the skeleton pair `kapi apply` uses, gives the
// translatable block whose text is from the content to, as an edit of the
// source or, with a locale, as its translation, and writes the document.
func writeKept(t *testing.T, doc, from, to string, locale model.LocaleID) string {
	t.Helper()
	reader, writer := mdx.NewReader(), mdx.NewWriter()
	store, err := format.NewWiredSkeleton(reader, writer)
	require.NoError(t, err)
	require.NotNil(t, store)
	t.Cleanup(func() { _ = store.Close() })
	writer.Locale = locale

	parts, err := spec.ReadParts(reader, []byte(doc))
	require.NoError(t, err)
	given := 0
	for _, p := range parts {
		b, ok := p.Resource.(*model.Block)
		if !ok || !b.Translatable || b.SourceText() != from {
			continue
		}
		if locale.IsEmpty() {
			b.EditSourceRuns([]model.Run{model.TextR(to)})
		} else {
			b.SetTargetRuns(locale, []model.Run{model.TextR(to)})
		}
		given++
	}
	require.Equal(t, 1, given, "exactly one block reads %q", from)
	out, err := spec.WriteParts(writer, parts, []byte(doc))
	require.NoError(t, err)
	return string(out)
}

// jsxBlocks reads doc and returns its jsx-text blocks by source text.
func jsxBlocks(t *testing.T, doc string) map[string]*model.Block {
	t.Helper()
	reader, writer := mdx.NewReader(), mdx.NewWriter()
	store, err := format.NewWiredSkeleton(reader, writer)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	parts, err := spec.ReadParts(reader, []byte(doc))
	require.NoError(t, err)
	out := map[string]*model.Block{}
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && b.Type == "jsx-text" {
			out[b.SourceText()] = b
		}
	}
	return out
}

// A JSX text child holds no white space at its ends, and an attribute value
// holds what its quotes hold (#3880).
func TestKeptRuns_JSXTextChildHoldsNoWhiteSpaceAtItsEnds(t *testing.T) {
	w := mdx.NewWriter()
	blocks := jsxBlocks(t, keptDoc)
	require.Contains(t, blocks, "Click")
	require.Contains(t, blocks, " A tab label ", "an attribute value is read with the white space inside its quotes")

	for _, text := range []string{"Click", "now", " A tab label "} {
		b := blocks[text]
		require.NotNil(t, b, text)
		assert.Equal(t, text, model.RunsText(w.KeptRuns(b, b.SourceRuns())), "content the reader gave is kept whole")
	}
	given := []model.Run{model.TextR(" \tCliquez"), model.TextR(" \r\n")}
	assert.Equal(t, "Cliquez", model.RunsText(w.KeptRuns(blocks["Click"], given)))
	assert.Equal(t, "  x\n", model.RunsText(w.KeptRuns(blocks[" A tab label "], []model.Run{model.TextR("  x\n")})))
	assert.Len(t, given, 2, "KeptRuns never changes runs")
}

// A translation or an edit of a JSX text child is written without white
// space at its ends, so it reads back as it was written and a second write
// gives the same document. The white space the skeleton holds beside a tag
// stays.
func TestWriter_JSXTextChildIsWrittenWithoutWhiteSpaceAtItsEnds(t *testing.T) {
	tests := []struct {
		name, from, to string
		want           string
	}{
		{"space at the end, beside a tag", "Click", "Cliquez ", "<Card>Cliquez<Link to=\"/x\">here</Link> now</Card>"},
		{"line break at the end", "Click", "Cliquez\n", "<Card>Cliquez<Link to=\"/x\">here</Link> now</Card>"},
		{"space at the start, after a space the skeleton holds", "now", " maintenant", "<Card>Click<Link to=\"/x\">here</Link> maintenant</Card>"},
	}
	for _, tc := range tests {
		for _, locale := range []model.LocaleID{"", "fr"} {
			t.Run(tc.name+"/"+string(locale), func(t *testing.T) {
				out := writeKept(t, keptDoc, tc.from, tc.to, locale)
				assert.Contains(t, out, tc.want)
				kept := model.RunsText(mdx.NewWriter().KeptRuns(jsxBlocks(t, keptDoc)[tc.from], []model.Run{model.TextR(tc.to)}))
				assert.Contains(t, jsxBlocks(t, out), kept, "the block reads back as the writer keeps it")
				if locale.IsEmpty() {
					assert.Equal(t, out, writeKept(t, out, kept, tc.to, locale), "a second write gives the same document")
				}
			})
		}
	}
}

// White space inside an attribute value's quotes is the value's own, and is
// written and read back.
func TestWriter_JSXAttributeValueKeepsWhiteSpaceAtItsEnds(t *testing.T) {
	out := writeKept(t, keptDoc, " A tab label ", " Un onglet\n", "")
	assert.Contains(t, out, "label=\" Un onglet\n\"")
	assert.Contains(t, jsxBlocks(t, out), " Un onglet\n")
}

// An unedited document is written as it was read.
func TestWriter_KeptDocumentRoundTripsUnchanged(t *testing.T) {
	reader, writer := mdx.NewReader(), mdx.NewWriter()
	store, err := format.NewWiredSkeleton(reader, writer)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	parts, err := spec.ReadParts(reader, []byte(keptDoc))
	require.NoError(t, err)
	out, err := spec.WriteParts(writer, parts, []byte(keptDoc))
	require.NoError(t, err)
	assert.Equal(t, keptDoc, string(out))
}
