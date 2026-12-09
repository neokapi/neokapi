package openxml

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

func spanLanguages(b *model.Block) map[string]string {
	out := map[string]string{}
	for _, f := range b.SpanFacts() {
		out[f.Text(b.SourceRuns())] = f.Language
	}
	return out
}

func readSpanBlocks(t *testing.T, data []byte, name string) []*model.Block {
	t.Helper()
	reader := NewReader()
	doc := testutil.RawDocFromReader(bytes.NewReader(data), name, model.LocaleEnglish)
	require.NoError(t, reader.Open(t.Context(), doc))
	defer reader.Close()
	return translatableBlocks(testutil.CollectParts(t, reader.Read(t.Context())))
}

func spanWMLDoc(body string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body + `</w:body></w:document>`)
}

// A run whose w:lang names a language other than the document's becomes a
// language span; runs in the document's language, or a regional form of it,
// record nothing. Adjacent French runs make one span even where formatting
// splits them.
func TestReadDocxRecordsRunLanguageAsSpanFact(t *testing.T) {
	t.Parallel()
	docx := zipBytes(t, [][2]string{
		{"[Content_Types].xml", validContentTypes},
		{"_rels/.rels", validRootRels},
		{"word/document.xml", string(spanWMLDoc(`<w:p>` +
			`<w:r><w:rPr><w:lang w:val="en-US"/></w:rPr><w:t xml:space="preserve">They called it </w:t></w:r>` +
			`<w:r><w:rPr><w:lang w:val="fr-FR"/></w:rPr><w:t xml:space="preserve">joie de </w:t></w:r>` +
			`<w:r><w:rPr><w:i/><w:lang w:val="fr-FR"/></w:rPr><w:t>vivre</w:t></w:r>` +
			`<w:r><w:rPr><w:lang w:val="en-GB"/></w:rPr><w:t xml:space="preserve"> and </w:t></w:r>` +
			`<w:r><w:rPr><w:lang w:val="la"/></w:rPr><w:t>carpe diem</w:t></w:r>` +
			`<w:r><w:t>.</w:t></w:r>` +
			`</w:p><w:p><w:r><w:rPr><w:lang w:val="en-US"/></w:rPr><w:t>All English.</w:t></w:r></w:p>`))},
	})
	blocks := readSpanBlocks(t, docx, "test.docx")
	require.Len(t, blocks, 2)
	assert.Equal(t, map[string]string{"joie de vivre": "fr-FR", "carpe diem": "la"}, spanLanguages(blocks[0]))
	assert.Empty(t, blocks[1].SpanFacts())
}

// Runs that merge into one text run because only their language differs
// keep a span each.
func TestReadDocxKeepsLanguagesAcrossMergedRuns(t *testing.T) {
	t.Parallel()
	docx := zipBytes(t, [][2]string{
		{"[Content_Types].xml", validContentTypes},
		{"_rels/.rels", validRootRels},
		{"word/document.xml", string(spanWMLDoc(`<w:p>` +
			`<w:r><w:t xml:space="preserve">Say </w:t></w:r>` +
			`<w:r><w:rPr><w:lang w:val="de-DE"/></w:rPr><w:t>Zeitgeist</w:t></w:r>` +
			`<w:r><w:t xml:space="preserve"> often.</w:t></w:r>` +
			`</w:p>`))},
	})
	blocks := readSpanBlocks(t, docx, "test.docx")
	require.Len(t, blocks, 1)
	assert.Equal(t, "Say Zeitgeist often.", blocks[0].SourceText())
	assert.Equal(t, map[string]string{"Zeitgeist": "de-DE"}, spanLanguages(blocks[0]))
}

// A PowerPoint run's lang attribute is read the same way.
func TestReadPptxRecordsRunLanguageAsSpanFact(t *testing.T) {
	t.Parallel()
	body := `<p:sp><p:txBody><a:bodyPr/><a:p>` +
		`<a:r><a:rPr lang="en-US"/><a:t>Remember </a:t></a:r>` +
		`<a:r><a:rPr lang="it-IT"/><a:t>sprezzatura</a:t></a:r>` +
		`</a:p></p:txBody></p:sp>`
	pptx := minimalPPTX(t, body)
	data := make([]byte, pptx.Len())
	_, err := pptx.Read(data)
	require.NoError(t, err)
	blocks := readSpanBlocks(t, data, "test.pptx")
	require.Len(t, blocks, 1)
	assert.Equal(t, map[string]string{"sprezzatura": "it-IT"}, spanLanguages(blocks[0]))
}
