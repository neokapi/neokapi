package host

import (
	"context"
	"os"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
)

// contentBlockCount counts the blocks a verdict may rest on: every block but
// the document's own properties (projection.IsDocumentProperty), which are
// checked and say nothing about whether kapi read the document.
func contentBlockCount(blocks []*model.Block) int {
	n := 0
	for _, b := range blocks {
		if !projection.IsDocumentProperty(b) {
			n++
		}
	}
	return n
}

// readsCommentsAlone reports whether a check reads file for its comments and
// nothing else: the recipe declares it so (declared), or no reader parses it
// and its language's comment provider does. Such a file with no comment was
// read whole, so a report does not name it as one with no content.
func (a *App) readsCommentsAlone(ctx context.Context, file, format string, declared bool) bool {
	if declared {
		return true
	}
	_, ok := a.commentLayerFor(ctx, file, format)
	return ok
}

// noContentFile describes a file that was read and holds no content block. The
// report names it by display. properties says that it holds document
// properties.
func noContentFile(path, display string, properties bool) check.NoContentFile {
	info, err := os.Stat(path)
	return check.NoContentFile{Path: display, Empty: err == nil && info.Size() == 0, Properties: properties}
}
