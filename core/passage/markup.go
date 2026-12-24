package passage

import (
	"path"
	"regexp"
	"strings"
)

// MarkupMarkdown is the markup of text written in Markdown (Unit.Markup).
const MarkupMarkdown = "markdown"

// markdownDocs are the document extensions whose blocks are Markdown.
var markdownDocs = map[string]bool{".md": true, ".mdx": true, ".markdown": true}

// dataDocs are the data formats whose string values often hold Markdown, such
// as a docs dossier's description or a CMS field.
var dataDocs = map[string]bool{".yaml": true, ".yml": true, ".json": true, ".toml": true}

// markdownSyntax matches the Markdown a value in a data file carries: an
// inline code span, strong emphasis, a link, a heading, or a list item.
var markdownSyntax = regexp.MustCompile("`[^`\\n]+`|\\*\\*[^*\\n]+\\*\\*|\\[[^\\]\\n]+\\]\\([^)\\s]+\\)|(?m)^(?:#{1,6} |\\s*(?:[-*+]|\\d+\\.) \\S)")

// MarkupOf names the markup a block's text is written in (Unit.Markup).
// A block of a Markdown document is Markdown, and so is a value in a data file
// whose text uses Markdown's syntax. A plain value in a data file, and every
// other format, reads as plain text.
func MarkupOf(document, text string) string {
	ext := strings.ToLower(path.Ext(document))
	switch {
	case markdownDocs[ext]:
		return MarkupMarkdown
	case dataDocs[ext] && markdownSyntax.MatchString(text):
		return MarkupMarkdown
	}
	return ""
}
