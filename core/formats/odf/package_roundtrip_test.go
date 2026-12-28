package odf_test

import (
	"archive/zip"
	"bytes"
	encxml "encoding/xml"
	"errors"
	"io"
	"strconv"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/safeio"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests obtain the reader and writer the way `kapi run` does.
// The registry supplies itself as the resolver for each SubfilterAware
// reader and writer.
func registryPair(t *testing.T) (format.DataFormatReader, format.DataFormatWriter, *format.SkeletonStore) {
	t.Helper()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)

	reader, err := reg.NewReader("odf")
	require.NoError(t, err)
	writer, err := reg.NewWriter("odf")
	require.NoError(t, err)

	skel, err := format.NewWiredSkeleton(reader, writer)
	require.NoError(t, err)
	require.NotNil(t, skel, "odf reader and writer are a skeleton pair")
	t.Cleanup(func() { _ = skel.Close() })

	return reader, writer, skel
}

// zipEntries records entry order and compression alongside the file bytes.
// OpenDocument 1.3 part 3 §3.3 sets requirements for all three.
func zipEntries(t *testing.T, data []byte) (map[string][]byte, []string, map[string]uint16) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err, "output is not a readable ZIP archive")

	entries := make(map[string][]byte, len(zr.File))
	methods := make(map[string]uint16, len(zr.File))
	order := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		body, err := io.ReadAll(rc)
		rc.Close()
		require.NoError(t, err)
		entries[f.Name] = body
		methods[f.Name] = f.Method
		order = append(order, f.Name)
	}
	return entries, order, methods
}

// requireODFPackage asserts the bytes are a well-formed OpenDocument package:
// `mimetype` first and stored uncompressed, a manifest, and XML streams that
// parse and carry the OpenDocument root element the stream is defined to have.
func requireODFPackage(t *testing.T, data []byte, wantMime string) map[string][]byte {
	t.Helper()
	entries, order, methods := zipEntries(t, data)

	require.NotEmpty(t, order)
	assert.Equal(t, "mimetype", order[0], "mimetype must be the first entry")
	assert.Equal(t, zip.Store, methods["mimetype"], "mimetype must be stored uncompressed")
	assert.Equal(t, wantMime, string(entries["mimetype"]))
	assert.Contains(t, entries, "META-INF/manifest.xml")

	roots := map[string]string{
		"content.xml": "document-content",
		"styles.xml":  "document-styles",
		"meta.xml":    "document-meta",
	}
	for name, wantRoot := range roots {
		body, ok := entries[name]
		if !ok {
			continue
		}
		d := encxml.NewDecoder(bytes.NewReader(body))
		var root encxml.Name
		for {
			tok, err := d.Token()
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoErrorf(t, err, "%s does not parse as XML: %q", name, string(body))
			if se, ok := tok.(encxml.StartElement); ok && root.Local == "" {
				root = se.Name
			}
		}
		require.NotEmptyf(t, root.Local, "%s has no elements at all", name)
		assert.Equalf(t, wantRoot, root.Local, "%s root element", name)
		assert.Equalf(t, nsOffice, root.Space, "%s root namespace", name)
	}
	return entries
}

// nsOffice is the OpenDocument office namespace every package stream's root
// element is in (OpenDocument 1.3 part 3 §3.1).
const nsOffice = "urn:oasis:names:tc:opendocument:xmlns:office:1.0"

// odtBody wraps raw markup in an office:document-content shell, for the cases
// simpleODTContent's paragraph list cannot spell.
func odtBody(inner string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content
  xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
  xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
  xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0"
  xmlns:xlink="http://www.w3.org/1999/xlink">
<office:body><office:text>` + inner + `</office:text></office:body></office:document-content>`
}

// masterPageStyles builds a styles.xml with a translatable paragraph
// in a master page, as in a header or footer.
func masterPageStyles(paragraph string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<office:document-styles
  xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
  xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0">
<office:master-styles>
<text:p>` + paragraph + `</text:p>
</office:master-styles>
</office:document-styles>`
}

// A round trip without edits must preserve every stream byte for byte.
// XML parsers can lose the spelling of empty tags and entities or fold
// CRLF to LF (XML 1.0 §2.11). ODF extraction also expands spaces and tabs.
func TestRegistryPair_UntranslatedPackageIsByteExact(t *testing.T) {
	ctx := t.Context()

	tests := []struct {
		name    string
		content string
		styles  string
	}{
		{
			name:    "paragraphs",
			content: simpleODTContent("Hello, World!", "Second paragraph"),
			styles:  masterPageStyles("Help"),
		},
		{
			name: "empty elements keep their self-closing form",
			content: odtBody(
				`<office:scripts/><text:p>Body</text:p><text:p text:style-name="P1"/>`),
			styles: masterPageStyles("Header"),
		},
		{
			name: "attribute entities and quoting are the document's own",
			content: odtBody(
				`<text:p text:style-name='Quoted &apos;name&apos;'>` +
					`Ampersand &amp; less-than &lt; apostrophe &apos; here</text:p>`),
			styles: masterPageStyles("Head &amp; foot"),
		},
		{
			name: "resolved space and tab markup comes back as markup",
			content: odtBody(
				`<text:p>Spaces [ <text:s text:c="4"/>] and a tab [<text:tab/>] here</text:p>`),
			styles: masterPageStyles("Help"),
		},
		{
			name: "a paragraph of tabs and spaces keeps its markup",
			content: odtBody(
				`<text:p><text:tab/></text:p><text:p> <text:s text:c="4"/><!-- note --></text:p><text:p>Body</text:p>`),
			styles: masterPageStyles(`<text:tab/><text:tab/>`),
		},
		{
			name: "a malformed space count keeps its original markup",
			content: odtBody(
				`<text:p>A<text:s text:c="3x"/>B<text:s text:c="0"/>C</text:p>`),
			styles: masterPageStyles("Help"),
		},
		{
			name:    "a CRLF inside extracted text stays a CRLF",
			content: odtBody("<text:p>First line\r\n\tsecond line</text:p>"),
			styles:  masterPageStyles("Help"),
		},
		{
			name: "inline markup inside a paragraph is the document's own",
			content: odtBody(
				`<text:p>Plain <text:span text:style-name='T1'>bold &amp; bright</text:span>` +
					` and <text:a xlink:href="a.html?x=1&amp;y=2">a link</text:a>.</text:p>`),
			styles: masterPageStyles("Help"),
		},
		{
			name: "a translatable attribute leaves the rest of its tag alone",
			content: odtBody(
				`<text:list-style style:name='L1'>` +
					`<text:list-level-style-number text:level="1" style:num-prefix="Before &gt;" style:num-suffix="&lt; After"/>` +
					`</text:list-style><text:p>Body</text:p>`),
			styles: masterPageStyles("Help"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := makeODFZipWithStyles(mimeODT, tt.content, tt.styles)
			reader, writer, _ := registryPair(t)

			doc := testutil.RawDocFromReader(bytes.NewReader(source), "test.odt", model.LocaleEnglish)
			require.NoError(t, reader.Open(ctx, doc))
			parts := testutil.CollectParts(t, reader.Read(ctx))
			require.NoError(t, reader.Close())

			var buf bytes.Buffer
			require.NoError(t, writer.SetOutputWriter(&buf))
			writer.(format.OriginalContentSetter).SetOriginalContent(source)
			require.NoError(t, writer.Write(ctx, testutil.PartsToChannel(parts)))
			require.NoError(t, writer.Close())

			got := requireODFPackage(t, buf.Bytes(), mimeODT)
			want, _, _ := zipEntries(t, source)
			for name, wantBody := range want {
				assert.Equalf(t, string(wantBody), string(got[name]),
					"entry %q changed although nothing was translated", name)
			}
		})
	}
}

// A translation changes only the text inside the original element.
func TestRegistryPair_TranslatedPackageStaysAPackage(t *testing.T) {
	ctx := t.Context()
	source := makeODFZipWithStyles(mimeODT,
		simpleODTContent("File", "Edit"),
		masterPageStyles("Help"))

	reader, writer, _ := registryPair(t)

	doc := testutil.RawDocFromReader(bytes.NewReader(source), "test.odt", model.LocaleEnglish)
	require.NoError(t, reader.Open(ctx, doc))
	parts := testutil.CollectParts(t, reader.Read(ctx))
	require.NoError(t, reader.Close())

	const target = model.LocaleID("nb-NO")
	translations := map[string]string{"File": "Fil", "Edit": "Rediger", "Help": "Hjelp"}
	translated := 0
	for _, p := range parts {
		if p.Type != model.PartBlock {
			continue
		}
		b, ok := p.Resource.(*model.Block)
		if !ok {
			continue
		}
		if tr, ok := translations[b.SourceText()]; ok {
			b.SetTargetText(target, tr)
			translated++
		}
	}
	require.Equal(t, len(translations), translated,
		"every paragraph of content.xml and styles.xml should be extracted exactly once")

	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))
	writer.SetLocale(target)
	writer.(format.OriginalContentSetter).SetOriginalContent(source)
	require.NoError(t, writer.Write(ctx, testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())

	entries := requireODFPackage(t, buf.Bytes(), mimeODT)
	assert.Contains(t, string(entries["content.xml"]), "<text:p>Fil</text:p>")
	assert.Contains(t, string(entries["content.xml"]), "<text:p>Rediger</text:p>")
	assert.Contains(t, string(entries["styles.xml"]), "<text:p>Hjelp</text:p>")
	assert.NotContains(t, string(entries["content.xml"]), ">File<")

	// The output is a document the reader reads back as the same document.
	reader2, _, _ := registryPair(t)
	doc2 := testutil.RawDocFromReader(bytes.NewReader(buf.Bytes()), "test.odt", model.LocaleEnglish)
	require.NoError(t, reader2.Open(ctx, doc2))
	blocks := testutil.CollectBlocks(t, reader2.Read(ctx))
	require.NoError(t, reader2.Close())
	texts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		texts = append(texts, b.SourceText())
	}
	assert.Equal(t, []string{"Fil", "Rediger", "Hjelp"}, texts)
}

// Extraction follows ODF's own rules whether or not a resolver is present: the
// paragraphs of content.xml and styles.xml, and nothing else the package
// happens to spell as XML text.
func TestRegistryPair_ExtractionFollowsODFRules(t *testing.T) {
	ctx := t.Context()
	source := makeODFZipWithStyles(mimeODT,
		simpleODTContent("Hello", "World"),
		masterPageStyles("Header text"))

	read := func(r format.DataFormatReader) []string {
		t.Helper()
		doc := testutil.RawDocFromReader(bytes.NewReader(source), "test.odt", model.LocaleEnglish)
		require.NoError(t, r.Open(ctx, doc))
		blocks := testutil.CollectBlocks(t, r.Read(ctx))
		require.NoError(t, r.Close())
		out := make([]string, 0, len(blocks))
		for _, b := range blocks {
			out = append(out, b.SourceText())
		}
		return out
	}

	fromRegistry, _, _ := registryPair(t)
	want := []string{"Hello", "World", "Header text"}
	assert.Equal(t, want, read(fromRegistry))

	// Style names, page-layout names and the rest of the package's XML text are
	// not translatable content, so nothing but the paragraphs is extracted.
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	direct, err := reg.NewReader("odf")
	require.NoError(t, err)
	assert.Equal(t, want, read(direct))
}

func TestReadSpaceCounts(t *testing.T) {
	for _, tc := range []struct {
		count string
		want  string
	}{
		{"3", "a   b"},
		{" 2 ", "a  b"},
		{"3x", "a b"},
		{"0", "a b"},
		{"-2", "a b"},
		{"bad", "a b"},
		{strconv.FormatInt(safeio.DefaultMaxEntrySize+1, 10), "a b"},
		{"9999999999999999999999", "a b"},
	} {
		t.Run(tc.count, func(t *testing.T) {
			body := odtBody(`<text:p>a<text:s text:c="` + tc.count + `"/>b</text:p><text:p>next<text:s style:c="2"/>line</text:p>`)
			blocks := testutil.FilterBlocks(readParts(t, makeODFZip(mimeODT, body)))
			require.Len(t, blocks, 2)
			assert.Equal(t, tc.want, blocks[0].SourceText())
			assert.Equal(t, "next line", blocks[1].SourceText())
		})
	}
}
