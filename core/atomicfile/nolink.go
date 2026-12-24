package atomicfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/neokapi/neokapi/core/rootpath"
)

// ReplaceWithinNoLink writes data to the file at path beneath root, and makes
// the directories it needs. It follows no symbolic link below root, not even
// one that stays inside it: a path that is a link, or passes through one, is
// refused with a *rootpath.LinkError. It suits a tree whose links another party
// made, such as a checkout, where the name of a file does not say which file a
// write lands on.
//
// It steps down one directory at a time, each opened inside the one before and
// compared with what the name held, and stages and renames the file in the last
// one. So a link put in place while it runs is refused or replaced, and never
// followed.
func ReplaceWithinNoLink(root, p string, data []byte) error {
	abs, err := filepath.Abs(p)
	if err != nil {
		return &Error{Op: "replace", Path: p, Err: err}
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return &Error{Op: "replace", Path: p, Err: err}
	}
	rel, ok := rootpath.Beneath(absRoot, abs)
	if !ok || rel == "." {
		return &rootpath.EscapeError{Path: filepath.Base(p)}
	}
	names := strings.Split(filepath.ToSlash(rel), "/")

	dir, err := os.OpenRoot(absRoot)
	if err != nil {
		return &Error{Op: "replace", Path: p, Err: err}
	}
	defer func() { _ = dir.Close() }()
	for i, name := range names[:len(names)-1] {
		next, err := stepInto(dir, name)
		if errors.Is(err, errIsLink) {
			return &rootpath.LinkError{Path: path.Join(names...), Link: path.Join(names[:i+1]...)}
		}
		if err != nil {
			return &Error{Op: "open the directory of", Path: p, Err: err}
		}
		_ = dir.Close()
		dir = next
	}

	base := names[len(names)-1]
	if info, err := dir.Lstat(base); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return &rootpath.LinkError{Path: path.Join(names...), Link: path.Join(names...)}
	}
	staged, err := stageWithin(dir, base, nil, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
	if err != nil {
		return err
	}
	return staged.Commit()
}

var errIsLink = errors.New("a symbolic link")

// stepInto opens the directory name inside dir, and makes it when it is not
// there.
func stepInto(dir *os.Root, name string) (*os.Root, error) {
	if err := dir.Mkdir(name, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := dir.Lstat(name)
	switch {
	case err != nil:
		return nil, err
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, errIsLink
	case !info.IsDir():
		return nil, fmt.Errorf("%s is not a directory", name)
	}
	next, err := dir.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	// The open follows a link put there since. What it opened is then another
	// directory than the one the name held.
	if opened, err := next.Stat("."); err != nil || !os.SameFile(info, opened) {
		_ = next.Close()
		return nil, errIsLink
	}
	return next, nil
}
