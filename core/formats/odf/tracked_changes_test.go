package odf_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A spreadsheet with a changed cell and a deleted row, as Calc records them.
const odsTrackedContent = `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" xmlns:dc="http://purl.org/dc/elements/1.1/">
<office:body><office:spreadsheet><table:tracked-changes table:track-changes="true"><table:cell-content-change table:id="ct1"><table:cell-address table:column="1" table:row="0" table:table="0"/><office:change-info><dc:creator>Ada</dc:creator><dc:date>2026-12-29T10:00:00</dc:date><text:p>Wording agreed</text:p></office:change-info><table:previous><table:change-track-table-cell office:value-type="string"><text:p>Old wording</text:p></table:change-track-table-cell></table:previous></table:cell-content-change><table:deletion table:id="ct2" table:type="row" table:position="2" table:table="0"><office:change-info><dc:creator>Ada</dc:creator><dc:date>2026-12-29T10:01:00</dc:date></office:change-info></table:deletion></table:tracked-changes><table:table table:name="Berths"><table:table-row><table:table-cell office:value-type="string"><text:p>New wording</text:p></table:table-cell></table:table-row></table:table></office:spreadsheet></office:body></office:document-content>`

// throughRegistry reads the package, edits its blocks and writes it back in
// the source language.
func throughRegistry(t *testing.T, source []byte, edit func(*model.Block)) ([]string, []byte) {
	t.Helper()
	ctx := t.Context()
	reader, writer, _ := registryPair(t)
	doc := testutil.RawDocFromReader(bytes.NewReader(source), "test.odt", model.LocaleEnglish)
	require.NoError(t, reader.Open(ctx, doc))
	parts := testutil.CollectParts(t, reader.Read(ctx))
	require.NoError(t, reader.Close())

	var texts []string
	for _, b := range testutil.FilterBlocks(parts) {
		texts = append(texts, b.SourceText())
		edit(b)
	}
	var out bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&out))
	writer.(format.OriginalContentSetter).SetOriginalContent(source)
	require.NoError(t, writer.Write(ctx, testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	return texts, out.Bytes()
}

// The text of a tracked deletion is no content of the document, in the body
// and in a page header. An edit of the document leaves it as it was.
func TestTrackedChanges_AreNotContent(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("testdata", "libreoffice-tracked-changes.odt"))
	require.NoError(t, err)

	texts, unedited := throughRegistry(t, source, func(*model.Block) {})
	assert.Equal(t, []string{
		"The harbour office opens at nine.",
		"Bring your ticket to the desk.",
		"Harbour notes",
	}, texts)

	want, _, _ := zipEntries(t, source)
	got, _, _ := zipEntries(t, unedited)
	for name, body := range want {
		assert.Equalf(t, string(body), string(got[name]), "entry %q changed although nothing was edited", name)
	}

	_, edited := throughRegistry(t, source, func(b *model.Block) {
		if b.SourceText() == "Harbour notes" {
			b.SetSourceText("Office notes")
		}
	})
	got, _, _ = zipEntries(t, edited)
	assert.Equal(t, string(want["content.xml"]), string(got["content.xml"]))
	assert.Contains(t, string(got["styles.xml"]), "Office notes")
	assert.Contains(t, string(got["styles.xml"]), `<text:p text:style-name="Header"><text:s/>draft</text:p></text:deletion>`)
}

func TestTrackedChanges_OfASpreadsheetAreNotContent(t *testing.T) {
	source := makeODFZip(mimeODS, odsTrackedContent)
	texts, written := throughRegistry(t, source, func(*model.Block) {})
	assert.Equal(t, []string{"Berths", "New wording"}, texts)
	got, _, _ := zipEntries(t, written)
	assert.Equal(t, odsTrackedContent, string(got["content.xml"]))
}

// An empty record, and one inside a paragraph, leave the text around them.
func TestTrackedChanges_EmptyOrNested(t *testing.T) {
	content := odtBody(`<text:tracked-changes/><text:p>Before</text:p>` +
		`<text:p>In<text:tracked-changes><text:p>gone</text:p></text:tracked-changes>side</text:p><text:p>After</text:p>`)
	texts, written := throughRegistry(t, makeODFZip(mimeODT, content), func(*model.Block) {})
	assert.Equal(t, []string{"Before", "Inside", "After"}, texts)
	got, _, _ := zipEntries(t, written)
	assert.Equal(t, content, string(got["content.xml"]))
}

// A document that ends inside the record keeps what came before it.
func TestTrackedChanges_CutShort(t *testing.T) {
	content := odtBody(`<text:p>Before</text:p><text:tracked-changes><text:p>gone</text:p>`)
	content = content[:strings.Index(content, "gone")+2]
	blocks := testutil.FilterBlocks(readParts(t, makeODFZip(mimeODT, content)))
	require.Len(t, blocks, 1)
	assert.Equal(t, "Before", blocks[0].SourceText())
}
