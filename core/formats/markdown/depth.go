package markdown

import (
	"bytes"
	"regexp"

	"github.com/neokapi/neokapi/core/safeio"
)

// containerMarkerRE matches the marker that opens a quote or a list item.
var containerMarkerRE = regexp.MustCompile(`^[ \t]*(?:>|(?:[-+*]|\d{1,9}[.)])[ \t])`)

// checkDepth returns an error when a line of content opens more than
// safeio.DefaultMaxDepth quotes and lists. name is the document, for the
// message. Quotes and lists that nest over many lines need an indent on each,
// so a file cannot nest them much deeper than its size allows.
func checkDepth(content []byte, name string) error {
	for line := range bytes.Lines(content) {
		// A marker takes a byte at least. A line of only "-" or only "*" is a
		// thematic break and opens nothing.
		if len(line) <= safeio.DefaultMaxDepth || len(bytes.Trim(line, "- \t\r\n")) == 0 || len(bytes.Trim(line, "* \t\r\n")) == 0 {
			continue
		}
		for n := 0; ; n++ {
			marker := containerMarkerRE.Find(line)
			if marker == nil {
				break
			}
			if n == safeio.DefaultMaxDepth {
				return safeio.TooDeep(safeio.DefaultMaxDepth, name)
			}
			line = line[len(marker):]
		}
	}
	return nil
}
