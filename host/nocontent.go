package host

import (
	"context"
	"sync"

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

// noContentFile describes a file read under ctx that holds no content block.
// The report names it by display. properties says that it holds document
// properties.
func noContentFile(ctx context.Context, path, display string, properties bool) check.NoContentFile {
	return check.NoContentFile{Path: display, Empty: emptyReadsFrom(ctx).has(path), Properties: properties}
}

// emptyReads are the files one operation read and found no byte in. The read
// notes the file while it has the content in hand, so a report says what was
// read, whatever becomes of the file afterwards. An empty file is never served
// from a cache: neither the document cache nor the check cache records it.
type emptyReads struct {
	mu    sync.Mutex
	paths map[string]bool
}

type emptyReadsKey struct{}

// observeEmptyReads returns ctx carrying a fresh record: the start of one
// operation.
func observeEmptyReads(ctx context.Context) context.Context {
	return context.WithValue(ctx, emptyReadsKey{}, &emptyReads{paths: map[string]bool{}})
}

// emptyReadsFrom returns the record ctx carries, or nil, which records nothing.
func emptyReadsFrom(ctx context.Context) *emptyReads {
	r, _ := ctx.Value(emptyReadsKey{}).(*emptyReads)
	return r
}

// read notes that the operation read path and found content in it.
func (r *emptyReads) read(path string, content []byte) {
	if r == nil || len(content) > 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.paths[path] = true
}

func (r *emptyReads) has(path string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.paths[path]
}
