package functionrunner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/neokapi/neokapi/core/function"
)

// moduleStore keeps module bytes by digest, and the code wazero compiled
// them to, in a directory. The in-memory cache holds a few compiled modules;
// this store lets the runner rebuild an evicted one without fetching or
// compiling it again.
type moduleStore struct {
	modules  string // <dir>/modules/<hex digest>.wasm
	compiled *function.CompilationCache
}

func openModuleStore(dir string) (*moduleStore, error) {
	modules := filepath.Join(dir, "modules")
	if err := os.MkdirAll(modules, 0o700); err != nil {
		return nil, err
	}
	compiledDir := filepath.Join(dir, "compiled")
	if err := os.MkdirAll(compiledDir, 0o700); err != nil {
		return nil, err
	}
	cc, err := function.NewCompilationCache(compiledDir)
	if err != nil {
		return nil, err
	}
	return &moduleStore{modules: modules, compiled: cc}, nil
}

func (s *moduleStore) path(digest string) string {
	return filepath.Join(s.modules, strings.TrimPrefix(digest, "sha256:")+".wasm")
}

// read returns the stored bytes for digest, or nil. Bytes that no longer
// hash to digest are removed and not returned.
func (s *moduleStore) read(digest string) []byte {
	b, err := os.ReadFile(s.path(digest))
	if err != nil {
		return nil
	}
	if Digest(b) != digest {
		_ = os.Remove(s.path(digest))
		return nil
	}
	return b
}

// write stores wasm under digest, through a temporary file and a rename, so
// a reader never sees part of a module.
func (s *moduleStore) write(digest string, wasm []byte) error {
	f, err := os.CreateTemp(s.modules, "incoming-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(wasm)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write module: %w", errors.Join(werr, cerr))
	}
	if err := os.Rename(tmp, s.path(digest)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *moduleStore) close(ctx context.Context) { _ = s.compiled.Close(ctx) }
