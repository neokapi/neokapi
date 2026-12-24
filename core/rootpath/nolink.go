package rootpath

import (
	"fmt"
	"os"
	"path/filepath"
)

// LinkError says that a path is a symbolic link, or passes through one, where
// no link is followed. Link is the first link on the way, and both are relative
// to the root. The error never names where the link points.
type LinkError struct {
	Path string
	Link string
}

func (e *LinkError) Error() string {
	if e.Link == e.Path {
		return e.Path + " is a symbolic link"
	}
	return fmt.Sprintf("%s: %s is a symbolic link", e.Path, e.Link)
}

// CheckNoLink returns a *LinkError when p, or a directory between root and p,
// is a symbolic link, one that stays inside root included. It answers nil for a
// p that does not exist yet. A link above root is not looked at. The answer can
// be out of date by the time p is used: OpenRegularNoLink and
// atomicfile.ReplaceWithinNoLink refuse a link themselves.
func CheckNoLink(root, p string) error {
	abs, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	if l := firstLink(root, abs); l != "" {
		return &LinkError{Path: relativeTo(root, abs), Link: l}
	}
	return nil
}

// OpenRegularNoLink opens p for reading when it is a regular file inside root
// reached through no symbolic link at all, not even one that stays inside
// root. It suits a directory where a link is something another party put there:
// a cache kapi writes itself, or a checkout.
//
// The last component is opened with O_NOFOLLOW where the platform has it, so
// a link swapped in after the check is refused by the open itself. A regular
// file renamed over the name in the meantime (a concurrent writer replacing
// a content-addressed file with identical bytes) is opened as what it now is.
// On Windows, where os.OpenFile takes no flag that refuses a reparse point, a
// link swapped in for the last component between the check and the open is
// followed; the open still cannot leave root.
func OpenRegularNoLink(root, p string) (*os.File, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return nil, err
	}
	if err := CheckNoLink(root, abs); err != nil {
		return nil, err
	}
	real, err := Contain(root, abs)
	if err != nil {
		return nil, err
	}
	r, rel, err := openRoot(root, real)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	f, err := r.OpenFile(rel, os.O_RDONLY|openNonBlock|openNoFollow, 0)
	if err != nil {
		return nil, explain(root, abs, err)
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s: %w", relativeTo(root, abs), ErrNotRegular)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
