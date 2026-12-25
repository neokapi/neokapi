package host

import (
	"context"
	"sync/atomic"

	"github.com/neokapi/neokapi/core/model"
)

// The Overview (`kapi explain`) lists each file with the blocks a read of it
// holds. It takes the count from the check it runs over the project, which
// reads every file, or replays the file's entry in the check cache, under the
// same arguments the Overview reads it with. A file the check did not read
// that way is read by the Overview itself.

// overviewReads counts the files the Overview read itself in this process,
// for the tests that prove a warm Overview reads none.
var overviewReads atomic.Int64

// readKey is what a read of readBlocksAs is: the root it reads through, the
// path as spelled, the format and its config, and the source language.
type readKey struct {
	root, path, config string
}

func newReadKey(root, path, fmtName string, cfg map[string]any, sourceLang string) readKey {
	return readKey{root: root, path: path, config: readBlocksConfigKey(fmtName, cfg, sourceLang, "")}
}

// overviewRead is a read of one file as the Overview counts it: the read's
// arguments, and the blocks of it that hold content (lookBlocks). A check
// cache entry records it with the file's findings.
type overviewRead struct {
	Root   string `json:"root"`
	Path   string `json:"path"`
	Config string `json:"config"`
	Blocks int    `json:"blocks"`
}

// newOverviewRead counts blocks, read under key.
func newOverviewRead(key readKey, blocks []*model.Block) *overviewRead {
	return &overviewRead{Root: key.root, Path: key.path, Config: key.config, Blocks: countLookBlocks(blocks)}
}

// blocksUnder returns the count when r is a read under key.
func (r *overviewRead) blocksUnder(key readKey) (int, bool) {
	if r == nil || (readKey{root: r.Root, path: r.Path, config: r.Config}) != key {
		return 0, false
	}
	return r.Blocks, true
}

// overviewTally takes each file's read from the check the Overview runs, in
// the order of the check's files. onFile returns the blocks it counted for
// the file, and blocks sums them.
type overviewTally struct {
	onFile func(file string, read *overviewRead) int
	blocks int
}

// file hands one file's read to the Overview; read is nil for a file the
// check did not read through readBlocksAs.
func (t *overviewTally) file(file string, read *overviewRead) {
	if t != nil {
		t.blocks += t.onFile(file, read)
	}
}

// readFor reads file for the Overview, in a check worker, when the check
// reached it other than through readBlocksAs: a file whose comments alone the
// project declares, or one the check cache replayed from an entry that holds
// no read. The read is the one the check's reader makes, and it records no
// plugin in the check's evaluation record, which the check's own reads fill.
// nil for a file no format claims, which the Overview does not read, for a
// read that fails, and outside the Overview.
func (t *overviewTally) readFor(ctx context.Context, a *App, file string, opts checkRunOptions) *overviewRead {
	if t == nil {
		return nil
	}
	name, cfg := opts.formats.forFile(a, file)
	if name == "" && a.NoReaderFor(file) {
		return nil
	}
	overviewReads.Add(1)
	root, lang := a.projectRoot(), opts.source(a)
	blocks, err := a.readBlocksAs(withPluginLedger(ctx, nil), root, file, name, cfg, lang)
	if err != nil {
		return nil
	}
	return newOverviewRead(newReadKey(root, file, name, cfg, lang), blocks)
}

type overviewTallyKey struct{}

// withOverviewTally returns ctx carrying t for the check run under it.
func withOverviewTally(ctx context.Context, t *overviewTally) context.Context {
	return context.WithValue(ctx, overviewTallyKey{}, t)
}

// useOverviewTally puts t on cmd's context for the check cmd runs next, and
// returns the function that puts the previous context back.
func useOverviewTally(cmd Command, t *overviewTally) (restore func()) {
	prev := CmdContext(cmd)
	cmd.SetContext(withOverviewTally(prev, t))
	return func() { cmd.SetContext(prev) }
}

// overviewTallyFrom returns the tally ctx carries, or nil.
func overviewTallyFrom(ctx context.Context) *overviewTally {
	t, _ := ctx.Value(overviewTallyKey{}).(*overviewTally)
	return t
}
