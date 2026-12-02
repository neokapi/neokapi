package host

import (
	"os"
	"path/filepath"
	"sync"
)

// dirRootsOpen bounds the directory roots a run of the check cache holds open
// at once. Files are checked in the order the project resolves them, which
// keeps a directory's files together, so a small window serves most lookups.
const dirRootsOpen = 64

// dirRoots opens a root on each directory of the project the check cache
// stats a file in, through the project's root, and keeps the most recent ones
// open. A stat through the project root opens every directory on the way to
// the file; a stat through the directory's root is one call. Both refuse a
// link that leads out of the project.
type dirRoots struct {
	fsroot *os.Root

	mu    sync.Mutex
	open  map[string]*dirRoot
	order []string
}

// dirRoot is one directory's root, or why it could not be opened. refs counts
// the stats using it; a root evicted from the window closes when the last one
// ends.
type dirRoot struct {
	root    *os.Root
	err     error
	refs    int
	evicted bool
}

func newDirRoots(fsroot *os.Root) *dirRoots {
	return &dirRoots{fsroot: fsroot, open: map[string]*dirRoot{}}
}

// lstat is fsroot.Lstat(native) for native, a path beneath the project
// directory.
func (d *dirRoots) lstat(native string) (os.FileInfo, error) {
	dir, base := filepath.Split(native)
	if dir == "" {
		return d.fsroot.Lstat(native)
	}
	r := d.acquire(filepath.Clean(dir))
	defer d.release(r)
	if r.err != nil {
		return nil, r.err
	}
	return r.root.Lstat(base)
}

// acquire returns dir's root, opening it when the window does not hold it.
func (d *dirRoots) acquire(dir string) *dirRoot {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r, ok := d.open[dir]; ok {
		r.refs++
		return r
	}
	root, err := d.fsroot.OpenRoot(dir)
	r := &dirRoot{root: root, err: err, refs: 1}
	d.open[dir] = r
	d.order = append(d.order, dir)
	for len(d.order) > dirRootsOpen {
		oldest := d.order[0]
		d.order = d.order[1:]
		old := d.open[oldest]
		delete(d.open, oldest)
		old.evicted = true
		if old.refs == 0 {
			old.close()
		}
	}
	return r
}

// release ends one stat's use of r.
func (d *dirRoots) release(r *dirRoot) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r.refs--
	if r.evicted && r.refs == 0 {
		r.close()
	}
}

// closeAll closes every root the window holds. No stat runs after it.
func (d *dirRoots) closeAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range d.open {
		r.close()
	}
	d.open, d.order = map[string]*dirRoot{}, nil
}

func (r *dirRoot) close() {
	if r.root != nil {
		_ = r.root.Close()
	}
}
