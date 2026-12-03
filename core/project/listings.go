package project

import (
	"bytes"
	"encoding/gob"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neokapi/neokapi/core/rootpath"
)

// KeepContentIndex keeps the directory listings content resolution reads in
// the checkout's state (contentIndexFileName in Layout.CacheDir), so a later
// resolution lists only the directories whose modification time changed. The
// host sets it once at start-up; it is false in the framework, so a library
// caller writes nothing to the data root. KAPI_NO_CONTENT_INDEX=1 switches it
// off for a run.
var KeepContentIndex bool

// dirListingsRead counts the directories a resolution with the content index
// read rather than listed from it, for the tests that prove a run read none.
var dirListingsRead atomic.Int64

// contentIndexFileName is the content index in a checkout's cache directory.
const contentIndexFileName = "content-index.gob"

// contentIndexFormat names the shape of the index. A change to it changes
// the name, so no index of another shape is read.
const contentIndexFormat = "content-index/1"

// contentIndexRacy is how much older than the time a listing was read a
// directory's modification time must be for the time to stand for the
// listing. An entry added within it of the read may share the directory's
// clock tick, so such a directory is listed again.
const contentIndexRacy = 2 * time.Second

// listedDir is one directory's recorded listing: the directory's
// modification time and file number when it was read, the time it was read,
// and its entries in the order ReadDir returns them.
type listedDir struct {
	Mtime    int64
	Ino      uint64
	Recorded int64
	Names    []string
	Types    []fs.FileMode
}

// contentIndexFile is the index as it is stored.
type contentIndexFile struct {
	Format string
	Dirs   map[string]listedDir
}

// dirListings is the content index of one resolution. A directory is listed
// from the index when it is a directory (not a link), its modification time
// and file number are the ones recorded, and the time is older than the
// recording by contentIndexRacy. Any other directory is read, and recorded.
//
// Creating, removing or renaming an entry changes its directory's
// modification time, which is what makes a recorded listing current. The
// walk validates directories from the root down, so a directory swapped for a
// link is found at the parent, whose listing is read again. Nothing the index
// serves is opened: it hands the walk names, and the walk decides each link
// as it does for a directory it reads.
type dirListings struct {
	// root is the project directory the walk lists beneath, and cache the
	// directory the index is kept in.
	root, cache string
	stored      map[string]listedDir
	visited     map[string]listedDir
	dirty       bool
	mu          sync.Mutex
	// open holds a root on each directory on the walk's current path, from
	// the project directory down, so a directory is stated through its
	// parent's root with one call. The walk lists directories depth first, on
	// one goroutine.
	open []openDir
}

// openDir is a root on one directory of the walk's current path.
type openDir struct {
	abs  string
	root *os.Root
}

// lstat states the directory abs without following a link at it, through a
// root on its parent when the parent is on the walk's current path, and
// through the project root otherwise. A directory it states is put on the
// path.
func (l *dirListings) lstat(abs string) (fs.FileInfo, error) {
	parent := filepath.Dir(abs)
	for len(l.open) > 0 && l.open[len(l.open)-1].abs != parent {
		top := l.open[len(l.open)-1]
		_ = top.root.Close()
		l.open = l.open[:len(l.open)-1]
	}
	if len(l.open) == 0 {
		if abs != l.root {
			return rootpath.Stat(l.root, abs)
		}
		r, err := os.OpenRoot(abs)
		if err != nil {
			return nil, err
		}
		st, err := r.Stat(".")
		if err != nil {
			_ = r.Close()
			return nil, err
		}
		l.open = append(l.open, openDir{abs: abs, root: r})
		return st, nil
	}
	base := filepath.Base(abs)
	st, err := l.open[len(l.open)-1].root.Lstat(base)
	if err != nil || !st.IsDir() {
		return st, err
	}
	if r, err := l.open[len(l.open)-1].root.OpenRoot(base); err == nil {
		l.open = append(l.open, openDir{abs: abs, root: r})
	}
	return st, nil
}

// openDirListings loads the content index of the project at projectDir. nil
// when the index is switched off.
func openDirListings(projectDir string) *dirListings {
	if !KeepContentIndex || os.Getenv("KAPI_NO_CONTENT_INDEX") != "" || projectDir == "" {
		return nil
	}
	l := &dirListings{root: projectDir, cache: LayoutAt(projectDir).CacheDir(), visited: map[string]listedDir{}}
	// The index is read and written through a root on the cache directory,
	// which sits in the checkout's state under the data root.
	if cache, err := os.OpenRoot(l.cache); err == nil {
		data, rerr := cache.ReadFile(contentIndexFileName)
		_ = cache.Close()
		var f contentIndexFile
		if rerr == nil && gob.NewDecoder(bytes.NewReader(data)).Decode(&f) == nil && f.Format == contentIndexFormat {
			l.stored = f.Dirs
		}
	}
	return l
}

// readDir lists the directory abs, from the index when its listing there is
// current, and otherwise with read, recording what read returns.
func (l *dirListings) readDir(abs string, read func(string) ([]os.DirEntry, error)) ([]os.DirEntry, error) {
	recorded := time.Now().UnixNano()
	st, serr := l.lstat(abs)
	isDir := serr == nil && st.IsDir()
	var mtime int64
	var ino uint64
	if isDir {
		mtime, ino = st.ModTime().UnixNano(), FileNumber(st)
		if d, ok := l.stored[abs]; ok && d.Mtime == mtime && d.Ino == ino && d.Mtime < d.Recorded-int64(contentIndexRacy) {
			l.mu.Lock()
			l.visited[abs] = d
			l.mu.Unlock()
			return d.entries(abs), nil
		}
	}
	dirListingsRead.Add(1)
	entries, err := read(abs)
	if err != nil || !isDir {
		return entries, err
	}
	d := listedDir{Mtime: mtime, Ino: ino, Recorded: recorded, Names: make([]string, len(entries)), Types: make([]fs.FileMode, len(entries))}
	for i, e := range entries {
		d.Names[i], d.Types[i] = e.Name(), e.Type()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	prior, had := l.stored[abs]
	switch {
	case !had || prior.Mtime != d.Mtime || prior.Ino != d.Ino ||
		!slices.Equal(prior.Names, d.Names) || !slices.Equal(prior.Types, d.Types):
		l.dirty = true
	case d.Mtime < d.Recorded-int64(contentIndexRacy):
		// The same listing, read again because it was recorded too soon after
		// the directory changed. Recorded now, it is trusted next time.
		l.dirty = true
	default:
		// Still too recent to trust: keep the recording, so a run that
		// changes nothing writes nothing.
		d = prior
	}
	l.visited[abs] = d
	return entries, nil
}

// close writes the index when this resolution changed it: a listing read
// that differs from the recorded one, a recorded listing that can now be
// trusted, or a recorded directory the walk no longer reaches. A failure to
// write leaves the next resolution to read those directories again.
func (l *dirListings) close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, d := range l.open {
		_ = d.root.Close()
	}
	l.open = nil
	if !l.dirty {
		for abs := range l.stored {
			if _, ok := l.visited[abs]; !ok {
				l.dirty = true
				break
			}
		}
	}
	if !l.dirty {
		return
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(contentIndexFile{Format: contentIndexFormat, Dirs: l.visited}); err != nil {
		return
	}
	// The index joins a cache directory another part of kapi made; a
	// resolution creates no directory, so a run that only looks (`kapi run
	// --explain`) leaves a checkout with no state as it found it.
	cache, err := os.OpenRoot(l.cache)
	if err != nil {
		return
	}
	defer cache.Close()
	tmp := contentIndexFileName + "." + strconv.Itoa(os.Getpid()) + "." + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := cache.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		_ = cache.Remove(tmp)
		return
	}
	if err := cache.Rename(tmp, contentIndexFileName); err != nil {
		_ = cache.Remove(tmp)
	}
}

// entries is the recorded listing as directory entries of the directory abs.
func (d listedDir) entries(abs string) []os.DirEntry {
	out := make([]os.DirEntry, len(d.Names))
	for i, name := range d.Names {
		out[i] = listedEntry{name: name, typ: d.Types[i]}
	}
	return out
}

// listedEntry is a directory entry the content index recorded: its name and
// type, which are what the walk reads of an entry.
type listedEntry struct {
	name string
	typ  fs.FileMode
}

// errNotRecorded is what Info returns for an entry the index listed: the
// index records an entry's name and type, and nothing else about it.
var errNotRecorded = errors.New("the content index records an entry's name and type only")

func (e listedEntry) Name() string               { return e.name }
func (e listedEntry) IsDir() bool                { return e.typ.IsDir() }
func (e listedEntry) Type() fs.FileMode          { return e.typ }
func (e listedEntry) Info() (fs.FileInfo, error) { return nil, errNotRecorded }
