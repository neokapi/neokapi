package project

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/neokapi/neokapi/core/ignore"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
)

// FileResolver answers for one file at a time what ResolveContent answers for
// it. It matches a path against the items' patterns and reads only the
// directories on the way to the file, so a question about a few files does
// not walk the project. It holds what it read, so it serves one run: a file
// added or removed after it read a directory is not seen.
type FileResolver struct {
	ctx *ProjectContext
	reg *registry.FormatRegistry
	// items are the items ResolveContent expands, in recipe order.
	items []resolvingCandidate
	// walkOnly is set when a pattern makes every answer the walk's: one that
	// will not expand (ResolveContent fails) or one the walk matches by its
	// own segment rules.
	walkOnly bool
	ignore   *ignore.Matcher
	// dirs holds each directory listing read, by absolute path: entry types
	// by name, nil for a directory that could not be read.
	dirs map[string]map[string]fs.FileMode
}

type resolvingCandidate struct {
	item   ContentItem
	ci, ii int
}

// NewFileResolver returns a FileResolver over the project's content as it
// stands now.
func (ctx *ProjectContext) NewFileResolver(reg *registry.FormatRegistry) *FileResolver {
	r := &FileResolver{ctx: ctx, reg: reg, dirs: map[string]map[string]fs.FileMode{}}
	if ctx.Project == nil {
		return r
	}
	// The items ResolveContent expands, with the same items left out.
	for ci, coll := range ctx.Project.Collections {
		for ii, item := range coll.EffectiveItems() {
			if item.Path == "" || strings.Contains(item.Path, "..") || filepath.IsAbs(item.Path) {
				continue
			}
			if !doublestar.ValidatePattern(item.Path) || !walkMatchesAsGlob(item.Path) {
				r.walkOnly = true
			}
			r.items = append(r.items, resolvingCandidate{item: item, ci: ci, ii: ii})
		}
	}
	r.ignore = ignore.ForProjectDir(ctx.ProjectDir)
	return r
}

// Resolve returns the ResolvedFile ResolveContent lists for rel, a
// slash-separated path relative to the project directory, and whether it
// lists one.
//
// exact is false when the answer could differ from ResolveContent's without
// the walk. That is so for a pattern that will not expand or that the walk
// matches by its own segment rules, and for a path that is not clean and
// local. It is so too for a symbolic link on the way to the file or at it,
// which the walk's link rules decide. The caller then resolves the whole
// content and looks the file up there.
func (r *FileResolver) Resolve(rel string) (rf ResolvedFile, found, exact bool) {
	if r.ctx.Project == nil || len(r.ctx.Project.Collections) == 0 {
		return ResolvedFile{}, false, true
	}
	if r.walkOnly {
		return ResolvedFile{}, false, false
	}
	rel = filepath.ToSlash(rel)
	if rel == "" || rel == "." || !filepath.IsLocal(filepath.FromSlash(rel)) || filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel))) != rel {
		return ResolvedFile{}, false, false
	}
	// The walk never lists an ignored file, nor anything under an ignored
	// directory or one an exclude prunes, and never returns an excluded file.
	if r.ignore.MatchPath(rel) || r.ctx.Project.excludes(rel) {
		return ResolvedFile{}, false, true
	}
	var matching []resolvingCandidate
	for _, c := range r.items {
		if MatchGlob(c.item.Path, rel) {
			matching = append(matching, c)
		}
	}
	if len(matching) == 0 {
		return ResolvedFile{}, false, true
	}
	listed, ok := r.listedByWalk(rel)
	if !ok {
		return ResolvedFile{}, false, false
	}
	if !listed {
		return ResolvedFile{}, false, true
	}
	f := &resolvingFile{ctx: r.ctx, reg: r.reg, rel: rel}
	for _, c := range matching {
		if f.claims.decided() {
			break
		}
		f.claims.offer(c.item, c.ci, c.ii, f.noReader)
	}
	return f.resolved(), true, true
}

// walkMatchesAsGlob reports that the walk matches pattern as MatchGlob does:
// every brace-free alternative of it has only named segments, none empty, "."
// or "..", which the walk drops.
func walkMatchesAsGlob(pattern string) bool {
	alts, ok := ExpandBraces(pattern, MaxBraceAlternatives)
	if !ok {
		return false
	}
	for _, alt := range alts {
		for seg := range strings.SplitSeq(alt, "/") {
			if seg == "" || seg == "." || seg == ".." {
				return false
			}
		}
	}
	return true
}

// listedByWalk reports whether a walk of the project reaches rel as a file.
// Each directory on the way must list the next segment by that exact name as
// a directory, and the last as anything but a directory. ok is false when a
// segment is a symbolic link, whose reading the walk decides by its link
// rules.
func (r *FileResolver) listedByWalk(rel string) (listed, ok bool) {
	root := r.ctx.ProjectDir
	segs := strings.Split(rel, "/")
	dir := root
	for i, name := range segs {
		entries := r.list(dir)
		mode, present := entries[name]
		if !present {
			return false, true
		}
		if mode&fs.ModeSymlink != 0 {
			return false, false
		}
		if i == len(segs)-1 {
			return !mode.IsDir(), true
		}
		if !mode.IsDir() {
			return false, true
		}
		dir = dir + string(os.PathSeparator) + name
	}
	return false, true
}

// list reads the directory at dir through the project root, as the walk
// reads it, once.
func (r *FileResolver) list(dir string) map[string]fs.FileMode {
	if entries, read := r.dirs[dir]; read {
		return entries
	}
	var entries map[string]fs.FileMode
	if des, err := rootpath.ReadDir(r.ctx.ProjectDir, dir); err == nil {
		entries = make(map[string]fs.FileMode, len(des))
		for _, e := range des {
			entries[e.Name()] = e.Type()
		}
	}
	r.dirs[dir] = entries
	return entries
}
