package formats_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/safeio"
)

// nestedDocument is a document that holds its text n levels deep.
type nestedDocument struct {
	name   string
	format registry.FormatID
	// named is the document, or the part of a package, that the refusal names.
	named string
	at    func(t *testing.T, n int) []byte
}

func nestedText(head, open, text, end, tail string) func(*testing.T, int) []byte {
	return func(_ *testing.T, n int) []byte {
		return []byte(head + strings.Repeat(open, n) + text + strings.Repeat(end, n) + tail)
	}
}

// nestedPart puts the document into part of the package at path.
func nestedPart(path, part, head, open, text, end, tail string) func(*testing.T, int) []byte {
	return func(t *testing.T, n int) []byte {
		t.Helper()
		src, err := zip.OpenReader(path)
		require.NoError(t, err)
		defer src.Close()
		var out bytes.Buffer
		zw := zip.NewWriter(&out)
		found := false
		for _, f := range src.File {
			if f.Name != part {
				require.NoError(t, safeio.CopyEntry(zw, f))
				continue
			}
			found = true
			w, err := zw.CreateHeader(&zip.FileHeader{Name: part, Method: zip.Store})
			require.NoError(t, err)
			_, err = w.Write(nestedText(head, open, text, end, tail)(t, n))
			require.NoError(t, err)
		}
		require.True(t, found, "%s has no %s", path, part)
		require.NoError(t, zw.Close())
		return out.Bytes()
	}
}

const (
	nestedWordHead = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:wps="http://schemas.microsoft.com/office/word/2010/wordprocessingShape" xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math"><w:body>`
	nestedWordRun  = `<w:r><w:t>some words</w:t></w:r>`
	nestedWordTail = `<w:p>` + nestedWordRun + `</w:p></w:body></w:document>`

	nestedSlideHead = `<p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>`
	nestedShape     = `<p:sp><p:nvSpPr><p:cNvPr id="2" name="Box"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:p><a:r><a:t>some words</a:t></a:r></a:p></p:txBody></p:sp>`
)

func nestedDocuments() []nestedDocument {
	word := func(name, open, text, end string) nestedDocument {
		return nestedDocument{name, "openxml", "word/document.xml",
			nestedPart("openxml/testdata/simple.docx", "word/document.xml", nestedWordHead, open, text, end, nestedWordTail)}
	}
	return []nestedDocument{
		word("Word text boxes", `<w:p><w:r><w:drawing><wp:inline><a:graphic><a:graphicData><wps:wsp><wps:txbx><w:txbxContent>`,
			`<w:p>`+nestedWordRun+`</w:p>`, `</w:txbxContent></wps:txbx></wps:wsp></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`),
		word("Word tables", `<w:tbl><w:tr><w:tc>`, `<w:p>`+nestedWordRun+`</w:p>`, `</w:tc></w:tr></w:tbl>`),
		word("Word content controls", `<w:sdt><w:sdtContent>`, `<w:p>`+nestedWordRun+`</w:p>`, `</w:sdtContent></w:sdt>`),
		word("Word smart tags", `<w:p><w:smartTag w:uri="u" w:element="e">`, nestedWordRun, `</w:smartTag></w:p>`),
		word("Word insertions", `<w:p><w:ins w:id="1">`, nestedWordRun, `</w:ins></w:p>`),
		word("Word math", `<w:p><m:oMath><m:d><m:e>`, `<m:r><m:t>x</m:t></m:r>`, `</m:e></m:d></m:oMath></w:p>`),
		{"PowerPoint groups", "openxml", "ppt/slides/slide1.xml", nestedPart("openxml/testdata/test_859.pptx", "ppt/slides/slide1.xml",
			nestedSlideHead, `<p:grpSp><p:nvGrpSpPr><p:cNvPr id="3" name="G"/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>`, nestedShape, `</p:grpSp>`, `</p:spTree></p:cSld></p:sld>`)},
		{"Excel strings", "openxml", "xl/sharedStrings.xml", nestedPart("openxml/testdata/test_859.xlsx", "xl/sharedStrings.xml",
			`<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>some words</t></si>`, `<x>`, ``, `</x>`, `</sst>`)},
		{"Excel worksheet", "openxml", "xl/worksheets/sheet1.xml", nestedPart("openxml/testdata/test_859.xlsx", "xl/worksheets/sheet1.xml",
			`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData/>`, `<x>`, ``, `</x>`, `</worksheet>`)},
		{"OpenDocument spans", "odf", "content.xml", nestedPart("odf/testdata/simple.odt", "content.xml",
			`<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:text><text:p>`,
			`<text:span>`, `some words`, `</text:span>`, `</text:p></office:text></office:body></office:document-content>`)},
		{"EPUB chapter", "epub", "OEBPS/chapter1.xhtml", nestedPart("epub/testdata/minimal.epub", "OEBPS/chapter1.xhtml",
			`<html xmlns="http://www.w3.org/1999/xhtml"><body>`, `<div>`, `<p>some words</p>`, `</div>`, `</body></html>`)},
		{"XML", "xml", "a.file", nestedText(`<d>`, `<a>`, `some words`, `</a>`, `</d>`)},
		{"HTML blocks", "html", "a.file", nestedText(`<html><body>`, `<div>`, `some words`, `</div>`, `</body></html>`)},
		{"HTML spans", "html", "a.file", nestedText(`<html><body><p>`, `<span>`, `some words`, `</span>`, `</p></body></html>`)},
		{"HTML tables", "html", "a.file", nestedText(`<html><body>`, `<table><tbody><tr><td>`, `some words`, `</td></tr></tbody></table>`, `</body></html>`)},
		{"DocLang", "doclang", "a.file", nestedText(`<doclang>`, `<list>`, `<text>some words</text>`, `</list>`, `</doclang>`)},
		{"XLIFF", "xliff", "a.file", nestedText(`<xliff version="1.2"><file source-language="en" target-language="fr" original="t"><body>`,
			`<group id="g">`, `<trans-unit id="1"><source>some words</source></trans-unit>`, `</group>`, `</body></file></xliff>`)},
		{"XLIFF 2", "xliff2", "a.file", nestedText(`<xliff version="2.0" xmlns="urn:oasis:names:tc:xliff:document:2.0" srcLang="en"><file id="f1">`,
			`<group id="g">`, `<unit id="u1"><segment id="s1"><source>some words</source></segment></unit>`, `</group>`, `</file></xliff>`)},
		{"TMX", "tmx", "a.file", nestedText(`<tmx version="1.4"><header srclang="en"/><body><tu><tuv xml:lang="en"><seg>`, `<hi>`, `some words`, `</hi>`, `</seg></tuv></tu></body></tmx>`)},
		{"Qt TS", "ts", "a.file", nestedText(`<TS version="2.1"><context><name>c</name>`, `<x>`, ``, `</x>`, `<message><source>some words</source></message></context></TS>`)},
		{"Android strings", "androidxml", "a.file", nestedText(`<resources><string name="a">`, `<b>`, `some words`, `</b>`, `</string></resources>`)},
		{"RESX", "resx", "a.file", nestedText(`<root>`, `<x>`, ``, `</x>`, `<data name="a" xml:space="preserve"><value>some words</value></data></root>`)},
		{"JSON objects", "json", "a.file", nestedText(``, `{"a":`, `"some words"`, `}`, ``)},
		{"JSON arrays", "json", "a.file", nestedText(`{"a":`, `[`, `{"b":"some words"}`, `]`, `}`)},
		{"design tokens", "designtokens", "a.file", nestedText(``, `{"a":`, `{"$value":"1px","$description":"some words"}`, `}`, ``)},
		{"YAML", "yaml", "a.file", nestedText(`a: `, `[`, `some words`, `]`, "\n")},
		{"Markdown quotes", "markdown", "a.file", nestedText(``, `> `, `some words`, ``, "\n")},
		{"Markdown lists", "markdown", "a.file", nestedText(``, `- 1. `, `some words`, ``, "\n")},
	}
}

// readNested reads doc and returns the number of blocks and the error.
func readNested(t *testing.T, reg *registry.FormatRegistry, d nestedDocument, doc []byte, wired bool) (int, error) {
	t.Helper()
	reader, err := reg.NewReader(d.format)
	require.NoError(t, err)
	defer reader.Close()
	if wired {
		store, err := format.NewSkeletonStore()
		require.NoError(t, err)
		defer store.Close()
		if e, ok := reader.(format.SkeletonStoreEmitter); ok {
			e.SetSkeletonStore(store)
		}
	}
	err = format.OpenDocument(t.Context(), reader, &model.RawDocument{
		URI: "a.file", SourceLocale: "en", TargetLocale: "fr", Reader: io.NopCloser(bytes.NewReader(doc)),
	})
	blocks := 0
	if err != nil {
		return blocks, err
	}
	for p := range reader.Read(t.Context()) {
		err = errors.Join(err, p.Error)
		if p.Part != nil && p.Part.Type == model.PartBlock {
			blocks++
		}
	}
	return blocks, err
}

// TestReadRefusesDeepNesting holds each reader to the one limit on how deep a
// document is nested, with and without the skeleton a write-back needs. The
// refusal names the file, or the part of a package, and the limit.
func TestReadRefusesDeepNesting(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	for _, d := range nestedDocuments() {
		for _, wired := range []bool{true, false} {
			t.Run(d.name+map[bool]string{true: "/for a write-back", false: "/read only"}[wired], func(t *testing.T) {
				blocks, err := readNested(t, reg, d, d.at(t, 40), wired)
				require.NoError(t, err, "a document 40 levels deep is read")
				assert.Positive(t, blocks)

				_, err = readNested(t, reg, d, d.at(t, 5000), wired)
				require.ErrorIs(t, err, safeio.ErrTooDeep)
				limit, ok := errors.AsType[*safeio.LimitError](err)
				require.True(t, ok)
				assert.Equal(t, d.named, limit.Name)
				assert.ErrorContains(t, err, "the content of "+d.named+" is nested deeper than the limit of 512 levels")
			})
		}
	}
}

// TestReadTagsThatNeedNoEnd reads files with many tags that the reader closes by
// itself, as HTML does.
func TestReadTagsThatNeedNoEnd(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	many := strings.Repeat("<br>", 600)
	for _, d := range []nestedDocument{
		{name: "TMX", format: "tmx", at: func(*testing.T, int) []byte {
			return []byte(`<tmx version="1.4"><header srclang="en"/><body><tu><tuv xml:lang="en"><seg>some ` + many + `words</seg></tuv></tu></body></tmx>`)
		}},
		{name: "Qt TS", format: "ts", at: func(*testing.T, int) []byte {
			return []byte(`<TS version="2.1"><context><name>c</name><message><source>some ` + many + `words</source></message></context></TS>`)
		}},
	} {
		for _, wired := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, write back %v", d.name, wired), func(t *testing.T) {
				blocks, err := readNested(t, reg, d, d.at(t, 0), wired)
				require.NoError(t, err)
				assert.Equal(t, 1, blocks)
			})
		}
	}
}
