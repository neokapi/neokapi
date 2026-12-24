package projection

import (
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// IsMetadata reports whether a block carries a value the format keeps about the
// document rather than a line of it: a drawing's non-visual properties (its
// object name, alt text and title, which the image run carries into the output
// on its own) and a document core property (dc:title, dc:creator, …). Readers
// emit these as "property" blocks so they can be edited and translated; the
// render tree and every generative writer leave them out of the flow. The test
// is on the reader's own discriminators rather than on the Type alone, because
// "property" also covers visible text (a VML textpath string, an
// mc:AlternateContent fallback).
func IsMetadata(b *model.Block) bool {
	if b.Type != "property" {
		return false
	}
	switch b.Properties["element"] {
	case "drawing-name", "drawing-descr", "drawing-title":
		return true
	}
	return isPropertiesPart(b.Properties["partPath"])
}

// isPropertiesPart reports whether a package keeps its document properties in
// the part. Office names it docProps/core.xml, the .NET packaging library gives
// it a name of its own ending in .psmdcp, and OpenDocument names it meta.xml.
func isPropertiesPart(part string) bool {
	return strings.EqualFold(part, "docProps/core.xml") || strings.HasSuffix(part, ".psmdcp") || part == "meta.xml"
}

// IsDocumentProperty reports whether a block holds something recorded about a
// document and not text in it: the title, author and keywords an Office or
// OpenDocument file or an EPUB book carries, or the name an application gave a
// drawing ("Picture 1"). The text a person wrote for a drawing, its alt text,
// is content.
//
// A document of such blocks alone holds no content: a check of it checked
// nothing a reader of the document sees.
func IsDocumentProperty(b *model.Block) bool {
	if strings.HasPrefix(b.Properties["epub.context"], "dc:") {
		return true
	}
	if b.Properties["element"] == "drawing-name" {
		return b.Type == "property"
	}
	return isPropertiesPart(b.Properties["partPath"])
}
