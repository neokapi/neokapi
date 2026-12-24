package openxml

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The writer accepts every tracked change of a Word file it writes back, so it
// refuses to edit a file that holds one, wherever in the document that is.
func TestCheckEdit(t *testing.T) {
	const kept = `<w:p><w:r><w:t>Kept</w:t></w:r></w:p>`
	const who = ` w:id="1" w:author="a" w:date="2026-01-01T00:00:00Z"`
	doc := func(body string) string { return replayDocHead + body + replayDocTail }
	saved, err := os.ReadFile(filepath.Join("testdata", "tracked-changes.docx"))
	require.NoError(t, err)
	sheet, err := os.ReadFile(filepath.Join("testdata", "EksempelFiltrering.xlsx"))
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		pkg     []byte
		refused bool
	}{
		{"a file LibreOffice saved", saved, true},
		{"inserted text", docxWithDocumentXML(t, doc(kept+`<w:p><w:ins`+who+`><w:r><w:t>Added</w:t></w:r></w:ins></w:p>`)), true},
		{"deleted text", docxWithDocumentXML(t, doc(kept+`<w:p><w:del`+who+`><w:r><w:delText>Gone</w:delText></w:r></w:del></w:p>`)), true},
		{"moved text", docxWithDocumentXML(t, doc(kept+`<w:p><w:moveFrom`+who+`><w:r><w:t>Moved</w:t></w:r></w:moveFrom></w:p>`)), true},
		{"changed formatting", docxWithDocumentXML(t, doc(`<w:p><w:r><w:rPr><w:b/><w:rPrChange`+who+`><w:rPr/></w:rPrChange></w:rPr><w:t>Bold</w:t></w:r></w:p>`)), true},
		{"a deleted table row", docxWithDocumentXML(t, doc(kept+`<w:tbl><w:tr><w:trPr><w:del`+who+`/></w:trPr><w:tc>`+kept+`</w:tc></w:tr></w:tbl>`)), true},
		{"in a header", withPart(t, docxWithDocumentXML(t, doc(kept)), "word/header1.xml",
			`<w:hdr `+wmlNS+`><w:p><w:ins`+who+`><w:r><w:t>Added</w:t></w:r></w:ins></w:p></w:hdr>`), true},
		{"under another prefix", docxWithDocumentXML(t, `<x:document xmlns:x="`+wmlNamespace+`"><x:body><x:p><x:ins x:id="1"><x:r><x:t>Added</x:t></x:r></x:ins></x:p></x:body></x:document>`), true},
		{"none", docxWithDocumentXML(t, doc(kept)), false},
		{"an element of that name from another namespace", docxWithDocumentXML(t, doc(kept+`<x:ins xmlns:x="urn:other"/>`)), false},
		{"tracking switched on and no change yet", withPart(t, docxWithDocumentXML(t, doc(kept)), "word/settings.xml",
			`<w:settings `+wmlNS+`><w:trackRevisions/></w:settings>`), false},
		{"a workbook", sheet, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := NewWriter()
			w.SetOriginalContent(tc.pkg)
			err := format.CheckEdit(w)
			if !tc.refused {
				require.NoError(t, err)
				return
			}
			var refused *format.EditRefusedError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, CapabilityTrackedChanges, refused.Capability)
			assert.Contains(t, refused.Reason, "tracked changes")
		})
	}
}

// withPart returns pkg with one more part.
func withPart(t *testing.T, pkg []byte, name, content string) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(pkg), int64(len(pkg)))
	require.NoError(t, err)
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		require.NoError(t, zw.Copy(f))
	}
	writeZipEntry(t, zw, name, content)
	require.NoError(t, zw.Close())
	return out.Bytes()
}
