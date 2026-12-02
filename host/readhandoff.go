package host

import (
	"context"
	"sync"

	"github.com/neokapi/neokapi/core/model"
)

// readHandoff carries blocks one step of a run read to a later step that
// would read the same file under the same arguments, so the file is read
// once. `kapi look` reads each file to count its blocks and hands the blocks
// to the check it runs next. A read is taken once: the taker owns the blocks.
type readHandoff struct {
	mu     sync.Mutex
	reads  map[readKey][]*model.Block
	blocks int
}

// readKey is what a read of readBlocksAs is: the root it reads through, the
// path as spelled, the format and its config, and the source language.
type readKey struct {
	root, path, config string
}

// readHandoffLimit bounds the blocks a handoff holds at once. A read past it
// is not held, and the later step reads the file itself.
const readHandoffLimit = 200_000

type readHandoffKey struct{}

// withReadHandoff returns ctx carrying h for readBlocksAs to take reads from.
func withReadHandoff(ctx context.Context, h *readHandoff) context.Context {
	return context.WithValue(ctx, readHandoffKey{}, h)
}

// useReadHandoff puts h on cmd's context for the steps cmd runs next, and
// returns the function that puts the previous context back.
func useReadHandoff(cmd Command, h *readHandoff) (restore func()) {
	prev := CmdContext(cmd)
	cmd.SetContext(withReadHandoff(prev, h))
	return func() { cmd.SetContext(prev) }
}

func newReadKey(root, path, fmtName string, cfg map[string]any, sourceLang string) readKey {
	return readKey{root: root, path: path, config: readBlocksConfigKey(fmtName, cfg, sourceLang)}
}

// put holds the blocks a read under key returned, unless the handoff is full.
func (h *readHandoff) put(key readKey, blocks []*model.Block) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.blocks+len(blocks) > readHandoffLimit {
		return
	}
	if h.reads == nil {
		h.reads = map[readKey][]*model.Block{}
	}
	h.reads[key] = blocks
	h.blocks += len(blocks)
}

// take returns and releases the blocks held under key.
func (h *readHandoff) take(key readKey) ([]*model.Block, bool) {
	if h == nil {
		return nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	blocks, ok := h.reads[key]
	if ok {
		delete(h.reads, key)
		h.blocks -= len(blocks)
	}
	return blocks, ok
}

// handedOffRead takes the read ctx's handoff holds under key.
func handedOffRead(ctx context.Context, key readKey) ([]*model.Block, bool) {
	h, _ := ctx.Value(readHandoffKey{}).(*readHandoff)
	return h.take(key)
}
