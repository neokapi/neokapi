package passage

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMarkupOf(t *testing.T) {
	for _, tc := range []struct {
		doc, text, want string
	}{
		{"docs/guide.md", "Plain words", MarkupMarkdown},
		{"docs/page.MDX", "Plain words", MarkupMarkdown},
		{"checks/a.yaml", "Under `style.comments` in the profile.", MarkupMarkdown},
		{"checks/a.yml", "A **strong** claim", MarkupMarkdown},
		{"i18n/en.json", "See [the guide](https://example.com).", MarkupMarkdown},
		{"checks/a.yaml", "- `comment.length`: a comment", MarkupMarkdown},
		{"checks/a.yaml", "A plain value, with no markup.", ""},
		{"checks/a.yaml", "Costs $5 * 2 - 1", ""},
		{"src/App.tsx", "Under `style.comments`", ""},
		{"", "Under `x`", ""},
	} {
		assert.Equal(t, tc.want, MarkupOf(tc.doc, tc.text), "%s: %q", tc.doc, tc.text)
	}
}
