package projection

import (
	"maps"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A "property" block that carries a drawing's non-visual property or a document
// core property is metadata, not a line of the document, and stays out of the
// render tree; a "property" block holding visible text (a VML textpath string)
// and a caption the document itself holds both render.
func TestProjectStream_LeavesMetadataBlocksOut(t *testing.T) {
	name := model.NewBlock("n", "Picture 1")
	name.Type = "property"
	name.Properties["element"] = "drawing-name"
	alt := model.NewBlock("a", "A bar chart of payouts")
	alt.Type = "property"
	alt.Translatable = false
	alt.Properties["element"] = "drawing-descr"
	alt.SetSemanticRole(model.RoleCaption, 0)
	creator := model.NewBlock("d", "KapiMart Partner Team")
	creator.Type = "property"
	creator.Properties["partPath"] = "docProps/core.xml"
	creator.Properties["element"] = "creator"
	textpath := model.NewBlock("v", "WordArt banner")
	textpath.Type = "property"
	caption := model.NewBlock("c", "Figure 1. Payouts by quarter.")
	caption.SetSemanticRole(model.RoleCaption, 0)

	root := ProjectStream([]*model.Part{
		blockPart(name), blockPart(alt), blockPart(creator), blockPart(textpath), blockPart(caption),
	})
	require.Len(t, root.Children, 2)
	assert.Equal(t, "WordArt banner", root.Children[0].Text())
	assert.Equal(t, model.RoleCaption, root.Children[1].Role)
	assert.Equal(t, "Figure 1. Payouts by quarter.", root.Children[1].Text())

	assert.True(t, IsMetadata(name))
	assert.True(t, IsMetadata(alt))
	assert.True(t, IsMetadata(creator))
	creator.Properties["partPath"] = "package/services/metadata/core-properties/0f8a.psmdcp"
	assert.True(t, IsMetadata(creator), "the name the .NET packaging library gives the part")
	assert.False(t, IsMetadata(textpath))
	assert.False(t, IsMetadata(caption))
}

// Document properties are the values a document carries about itself. A name an
// application gave a drawing is one of them, and the alt text a person wrote for
// it is content.
func TestIsDocumentProperty(t *testing.T) {
	block := func(typ string, props map[string]string) *model.Block {
		b := model.NewBlock("b", "Quarterly review")
		b.Type = typ
		maps.Copy(b.Properties, props)
		return b
	}
	for name, tt := range map[string]struct {
		block *model.Block
		want  bool
	}{
		"an Office title":                {block("property", map[string]string{"partPath": "docProps/core.xml", "element": "title"}), true},
		"the same part, spelled its way": {block("property", map[string]string{"partPath": "docProps/Core.xml", "element": "title"}), true},
		"a title the .NET library wrote": {block("property", map[string]string{"partPath": "package/services/metadata/core-properties/0f.psmdcp", "element": "title"}), true},
		"an OpenDocument title":          {block("", map[string]string{"partPath": "meta.xml", "element": "title"}), true},
		"an EPUB creator":                {block("", map[string]string{"epub.context": "dc:creator"}), true},
		"the name of a drawing":          {block("property", map[string]string{"partPath": "word/document.xml", "element": "drawing-name"}), true},
		"the alt text of a drawing":      {block("property", map[string]string{"partPath": "word/document.xml", "element": "drawing-descr"}), false},
		"a paragraph":                    {block("paragraph", map[string]string{"partPath": "word/document.xml"}), false},
		"an EPUB chapter label":          {block("", map[string]string{"epub.context": "nav-label"}), false},
		"a line of a text file":          {block("", nil), false},
	} {
		assert.Equal(t, tt.want, IsDocumentProperty(tt.block), name)
	}
}
