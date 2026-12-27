package project

import (
	"errors"
	"io/fs"
	"path/filepath"
	"sync"

	"github.com/neokapi/neokapi/core/rootpath"
)

// A drafted recipe is the kapi.yaml a program holds in memory for a folder
// that has none yet. Kapi Desktop opens any folder and writes nothing into it
// until a person changes something, and still answers there as it does for a
// project. While the draft is held, every read of a recipe by its path
// (LoadWithOptions, ResolveRecipePath with an explicit path, OrDraft)
// answers with it as long as no file is at the path. A file that appears there
// is read in its place. Nothing discovers a draft by walking up from a folder,
// and no write goes through it.
var drafts struct {
	mu   sync.RWMutex
	held map[string]*[]byte
}

// HoldDraft holds data as the recipe at path until release is called. A second
// draft at the same path takes the place of the first, whose release then does
// nothing.
func HoldDraft(path string, data []byte) (release func()) {
	key, entry := draftKey(path), &data
	drafts.mu.Lock()
	defer drafts.mu.Unlock()
	if drafts.held == nil {
		drafts.held = map[string]*[]byte{}
	}
	drafts.held[key] = entry
	return func() {
		drafts.mu.Lock()
		defer drafts.mu.Unlock()
		if drafts.held[key] == entry {
			delete(drafts.held, key)
		}
	}
}

// IsDraft reports whether the recipe at path is a held draft and no file.
func IsDraft(path string) bool {
	if _, held := draftAt(path); !held {
		return false
	}
	_, err := rootpath.Stat(filepath.Dir(path), path)
	return errors.Is(err, fs.ErrNotExist)
}

// OrDraft completes a read of the recipe at path: data and err as the read gave
// them, or the draft held for path when the read found no file.
func OrDraft(path string, data []byte, err error) ([]byte, error) {
	if errors.Is(err, fs.ErrNotExist) {
		if draft, held := draftAt(path); held {
			return draft, nil
		}
	}
	return data, err
}

// draftAt is the draft held for path.
func draftAt(path string) ([]byte, bool) {
	drafts.mu.RLock()
	defer drafts.mu.RUnlock()
	if len(drafts.held) == 0 {
		return nil, false
	}
	entry, held := drafts.held[draftKey(path)]
	if !held {
		return nil, false
	}
	return *entry, true
}

// draftKey names a recipe path by its folder with the symbolic links followed,
// so each spelling of one folder finds the same draft.
func draftKey(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	dir := filepath.Dir(path)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return filepath.Join(dir, filepath.Base(path))
}
