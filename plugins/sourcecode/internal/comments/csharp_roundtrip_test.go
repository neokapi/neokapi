package comments_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/comment"
)

// Every C# line comment the plugin locates, a run of `///` documentation
// lines among them, reads into its line layout and renders back to the bytes
// it was read from. The grammar reports a run of `///` lines as one node, so
// this holds the split into lines to the file's own bytes.
func TestCSharpLineCommentsRoundTrip(t *testing.T) {
	p := newProvider(t, "csharp")
	files, err := os.ReadDir(filepath.Join("testdata", "corpus", "csharp"))
	require.NoError(t, err)
	docLines := 0
	for _, e := range files {
		if !strings.HasSuffix(e.Name(), ".cs.txt") {
			continue
		}
		t.Run(e.Name(), func(t *testing.T) {
			src := fixtureBytes(t, "csharp", e.Name())
			f, err := p.Locate(e.Name(), src)
			require.NoError(t, err)
			for _, c := range f.Comments {
				if c.Style != comment.StyleLine {
					continue
				}
				span := src[c.Start:c.End]
				l, err := comment.ParseLineLayout(src, c, p.lang.Markers)
				if err != nil {
					continue // a layout kapi does not keep, refused as such
				}
				lines, err := comment.TextLines(l.Text())
				require.NoError(t, err)
				got, err := l.Render(lines)
				require.NoError(t, err)
				assert.Equal(t, string(span), string(got), "comment at %d..%d", c.Start, c.End)
				if strings.HasPrefix(string(span), "///") && strings.Count(string(span), "\n") > 0 {
					docLines++
				}
			}
		})
	}
	assert.Positive(t, docLines, "the corpus holds a documentation comment of several lines")
}
