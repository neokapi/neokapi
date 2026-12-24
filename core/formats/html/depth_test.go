package html_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
)

// TestReadElementsWithNoEndTag reads pages that hold more elements than may be
// nested, with the end tags HTML lets an author leave out. The elements follow
// one another, so the pages are read.
func TestReadElementsWithNoEndTag(t *testing.T) {
	const n = 600
	for name, page := range map[string]string{
		"paragraphs":   strings.Repeat("<p>word", n),
		"list items":   "<ul>" + strings.Repeat("<li>word", n) + "</ul>",
		"table cells":  "<table>" + strings.Repeat("<tr><td>word", n) + "</table>",
		"line breaks":  "<p>" + strings.Repeat("word<br>", n),
		"descriptions": "<dl>" + strings.Repeat("<dt>word<dd>word", n/2) + "</dl>",
	} {
		for mode, skeleton := range map[string]bool{"for a write-back": true, "read only": false} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				parts, _ := lossRead(t, page, skeleton)
				var texts strings.Builder
				for _, p := range parts {
					if b, ok := p.Resource.(*model.Block); ok {
						texts.WriteString(b.SourceText())
					}
				}
				assert.Equal(t, n, strings.Count(texts.String(), "word"))
			})
		}
	}
}
