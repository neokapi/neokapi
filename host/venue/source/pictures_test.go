package source

import (
	"archive/zip"
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
)

// pictureBody is a paragraph with a picture in it, which the relationship r1 names.
const pictureBody = `<w:p><w:r><w:t xml:space="preserve">See </w:t></w:r><w:r><w:drawing><wp:inline xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing">` +
	`<wp:extent cx="952500" cy="476250"/><wp:docPr id="1" name="" descr="The pier"/><a:graphic xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:graphicData>` +
	`<pic:pic xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:blipFill><a:blip xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" r:embed="r1"/></pic:blipFill></pic:pic>` +
	`</a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`

// TestPush_PlacesAreNoAssets: a Word file says where its pictures stand, and a
// push of a project with assets takes the picture itself for one, and its place for
// none.
func TestPush_PlacesAreNoAssets(t *testing.T) {
	var file bytes.Buffer
	zw := zip.NewWriter(&file)
	for _, part := range [][2]string{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
		{"word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + pictureBody + `</w:body></w:document>`},
		{"word/_rels/document.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/pier.png"/></Relationships>`},
		{"word/media/pier.png", "a picture"},
	} {
		w, err := zw.Create(part[0])
		require.NoError(t, err)
		_, err = w.Write([]byte(part[1]))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())

	conn := fileConnector(t, newScopeServer(t, "proj1", []venue.TreeItem{}), []coreproj.Collection{
		{Name: "docs", Content: []coreproj.ContentItem{{Path: "*.docx"}}},
	}, map[string]string{"guide.docx": file.String()})
	blocks, media, err := conn.readBlocksAndMedia(t.Context(), filepath.Join(conn.project.Root, "guide.docx"), "openxml", func(*model.Media) bool { return true })
	require.NoError(t, err)
	assert.NotEmpty(t, blocks)
	require.Len(t, media, 1)
	assert.Equal(t, "a picture", string(media[0].Data))
}
