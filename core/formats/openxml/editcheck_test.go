package openxml

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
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

	cells := `<w:tbl><w:tr><w:tc><w:tcPr><w:cellIns` + who + `/></w:tcPr>` + kept + `</w:tc><w:tc><w:tcPr><w:cellDel` + who + `/></w:tcPr>` + kept +
		`</w:tc><w:tc><w:tcPr><w:cellMerge` + who + ` w:vMerge="cont" w:vMergeOrig="rest"/></w:tcPr>` + kept + `</w:tc></w:tr></w:tbl>`
	added := `<w:p><w:ins` + who + `><w:r><w:t>Added</w:t></w:r></w:ins></w:p>`
	header := `<w:hdr ` + wmlNS + `>` + added + `</w:hdr>`

	for _, tc := range []struct {
		name    string
		pkg     []byte
		refused bool
	}{
		{"a file LibreOffice saved", saved, true},
		{"in a main part of another name", renameMainPart(t, saved, "document2.xml"), true},
		{"inserted text", docxWithDocumentXML(t, doc(kept+added)), true},
		{"deleted text", docxWithDocumentXML(t, doc(kept+`<w:p><w:del`+who+`><w:r><w:delText>Gone</w:delText></w:r></w:del></w:p>`)), true},
		{"moved text", docxWithDocumentXML(t, doc(kept+`<w:p><w:moveFrom`+who+`><w:r><w:t>Moved</w:t></w:r></w:moveFrom></w:p>`)), true},
		{"changed formatting", docxWithDocumentXML(t, doc(`<w:p><w:r><w:rPr><w:b/><w:rPrChange`+who+`><w:rPr/></w:rPrChange></w:rPr><w:t>Bold</w:t></w:r></w:p>`)), true},
		{"a deleted table row", docxWithDocumentXML(t, doc(kept+`<w:tbl><w:tr><w:trPr><w:del`+who+`/></w:trPr><w:tc>`+kept+`</w:tc></w:tr></w:tbl>`)), true},
		{"custom XML inserted", docxWithDocumentXML(t, doc(`<w:p><w:customXmlInsRangeStart`+who+`/><w:r><w:t>Kept</w:t></w:r><w:customXmlInsRangeEnd w:id="1"/></w:p>`)), true},
		{"in a header", withPart(t, docxWithDocumentXML(t, doc(kept)), "word/header1.xml", header), true},
		{"in a header of another name", withPart(t, withPart(t, docxWithDocumentXML(t, doc(kept)), "word/top.xml", header), "word/_rels/document.xml.rels",
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId9" Type="`+relTypeHeader+`" Target="top.xml"/></Relationships>`), true},
		{"under another prefix", docxWithDocumentXML(t, `<x:document xmlns:x='`+wmlNamespace+`'><x:body><x:p><x:ins x:id="1"><x:r><x:t>Added</x:t></x:r></x:ins></x:p></x:body></x:document>`), true},
		{"none", docxWithDocumentXML(t, doc(kept)), false},
		{"table cells inserted, deleted and merged", docxWithDocumentXML(t, doc(cells)), false},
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

// The tracked change of a table cell sits in the cell's properties, which a
// write keeps, so an edit of a file that holds only those is safe.
func TestTrackedTableCellsStayThroughAnEdit(t *testing.T) {
	const who = ` w:id="1" w:author="a" w:date="2026-01-01T00:00:00Z"`
	for _, mark := range []string{`<w:cellIns` + who + `/>`, `<w:cellDel` + who + `/>`, `<w:cellMerge` + who + ` w:vMerge="cont" w:vMergeOrig="rest"/>`} {
		body := `<w:tbl><w:tr><w:tc><w:tcPr>` + mark + `</w:tcPr><w:p><w:r><w:t>One seller</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`
		out := editSourceInPlace(t, replayDocx(t, body), "a.docx", replaceInSource("seller", "partner"))
		assert.Equal(t, replayDocHead+strings.Replace(body, `<w:t>One seller`, `<w:t xml:space="preserve">One partner`, 1)+replayDocTail,
			string(zipPartBytes(t, out, "word/document.xml")))
	}
}

// A write accepts the tracked changes of a main part whatever the part is
// called. SharePoint names it word/document2.xml.
func TestWriteAcceptsRevisionsInAMainPartOfAnotherName(t *testing.T) {
	const who = ` w:id="1" w:author="a" w:date="2026-01-01T00:00:00Z"`
	pkg := docxWithDocumentXML(t, replayDocHead+
		`<w:p><w:pPr><w:rPr><w:ins`+who+`/></w:rPr></w:pPr><w:ins`+who+`><w:r><w:t>Added</w:t></w:r></w:ins></w:p>`+
		`<w:p><w:pPr><w:pStyle w:val="Normal"/><w:pPrChange`+who+`><w:pPr/></w:pPrChange></w:pPr><w:r><w:t>Kept</w:t></w:r></w:p>`+replayDocTail)
	want := zipPartBytes(t, skeletonRoundtripBytes(t, pkg, "a.docx"), "word/document.xml")
	assert.NotRegexp(t, wmlRevisionMarkupRE, string(want))
	got := zipPartBytes(t, skeletonRoundtripBytes(t, renameMainPart(t, pkg, "document2.xml"), "a.docx"), "word/document2.xml")
	assert.Equal(t, string(want), string(got))
}

// renameMainPart returns pkg with word/document.xml under another name.
func renameMainPart(t *testing.T, pkg []byte, name string) []byte {
	t.Helper()
	return rebuild(t, pkg, func(part string, data []byte) (string, []byte) {
		if part == "[Content_Types].xml" || part == "_rels/.rels" {
			return part, bytes.ReplaceAll(data, []byte("word/document.xml"), []byte("word/"+name))
		}
		return strings.Replace(part, "document.xml", name, 1), data
	})
}

// withPart returns pkg with a part of this content, in place of one it has.
func withPart(t *testing.T, pkg []byte, name, content string) []byte {
	t.Helper()
	return rebuild(t, pkg, func(part string, data []byte) (string, []byte) {
		if part == name {
			return "", nil
		}
		return part, data
	}, [2]string{name, content})
}

// rebuild returns pkg with each part as part gives it, or left out for "", and
// the added parts after them.
func rebuild(t *testing.T, pkg []byte, part func(name string, data []byte) (string, []byte), added ...[2]string) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(pkg), int64(len(pkg)))
	require.NoError(t, err)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		data, err := readZipFile(f)
		require.NoError(t, err)
		if name, data := part(f.Name, data); name != "" {
			writeZipEntry(t, zw, name, string(data))
		}
	}
	for _, a := range added {
		writeZipEntry(t, zw, a[0], a[1])
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}
