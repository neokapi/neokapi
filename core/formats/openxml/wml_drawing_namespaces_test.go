package openxml

import (
	"encoding/xml"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A Strict document gives a prefix a namespace of its own. The markup of a
// drawing is read with the namespaces of the document it is in.

func TestDrawingWrapperDeclaresEachPrefixOnce(t *testing.T) {
	declared := func(start string) map[string]string {
		uris := map[string]string{}
		tok, err := xml.NewDecoder(strings.NewReader(start)).RawToken()
		require.NoError(t, err)
		for _, a := range tok.(xml.StartElement).Attr {
			assert.NotContains(t, uris, a.Name.Local)
			uris[a.Name.Local] = a.Value
		}
		return uris
	}
	transitional, strict := declared(drawingDecodeWrapperTransitional), declared(drawingDecodeWrapperStrict)
	assert.Equal(t, wmlNamespace, transitional["w"])
	assert.Equal(t, dmlNamespace, transitional["a"])
	assert.Equal(t, wmlStrictNamespace, strict["w"])
	assert.Equal(t, dmlStrictNamespace, strict["a"])
	for uri, prefix := range nsPrefixMap {
		if prefix == "" || prefix == "xml" {
			continue
		}
		if !strings.HasPrefix(uri, strictNamespaceBase) {
			assert.Equal(t, uri, transitional[prefix], prefix)
			assert.Contains(t, strict, prefix)
		} else {
			assert.Equal(t, uri, strict[prefix], prefix)
		}
	}
}

func TestDrawingTextIsReadInBothKindsOfDocument(t *testing.T) {
	const word = `<w:r><w:rPr><w:lang w:val="fr-FR"/></w:rPr><w:t>In a box</w:t></w:r>`
	body := `<w:p><w:r><w:drawing><wp:inline><wp:docPr id="1" name="Shape"/><a:graphic><a:graphicData><a:p><a:r><a:t>On a canvas</a:t></a:r></a:p>` +
		`<w:txbxContent><w:p>` + word + `</w:p></w:txbxContent></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`
	strictHead := strings.NewReplacer(
		wmlNamespace, wmlStrictNamespace,
		dmlNamespace, dmlStrictNamespace,
		"http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing", strictNamespaceBase+"drawingml/wordprocessingDrawing",
		"http://schemas.openxmlformats.org/officeDocument/2006/math", strictNamespaceBase+"officeDocument/math",
	).Replace(replayDocHead)
	for name, head := range map[string]string{"transitional": replayDocHead, "strict": strictHead} {
		t.Run(name, func(t *testing.T) {
			pkg := docxWithDocumentXML(t, head+body+replayDocTail)
			var texts []string
			for _, b := range readBlocksWith(t, pkg, "a.docx", nil) {
				texts = append(texts, model.RunsText(b.SourceRuns()))
			}
			assert.Equal(t, []string{"Shape", "On a canvas", "In a box"}, texts)

			got := string(zipPart(t, translateKeepingCodes(t, pkg, "a.docx"), "word/document.xml"))
			assert.Contains(t, got, `<a:t>[On a canvas]</a:t>`)
			assert.Contains(t, got, "[In a box]")
			// The reader leaves the language out of a Transitional run and
			// keeps it in a Strict one.
			assert.Equal(t, name == "strict", strings.Contains(got, `w:val="fr-FR"`), "%s", got)
		})
	}
}
