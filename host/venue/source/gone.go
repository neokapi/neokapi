package source

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// mainStream is the stream whose pushes retire items. The venue decides that;
// a push to another stream reports no file as gone.
const mainStream = "main"

// absence is what a push says about the files the venue holds and this
// checkout does not have.
type absence struct {
	// scope is what the push is authoritative over: the recipe's patterns,
	// with what the push cannot answer for excluded.
	scope venue.Scope
	// gone names the files the scope covers and the source no longer has.
	gone []string
	// kept names the files a pattern covers that are missing here and not
	// declared gone: their pattern matched no file, or git still tracks them.
	kept []string
	// fresh names the declared files the venue holds no item for. A renamed
	// file is not one: its item is at its old path, and moved reports that
	// there is one.
	fresh map[string]bool
	moved bool
}

// absences settles what the push declares about missing files. asked is the
// recipe's scope, and local the tree the scan read.
//
// Three things make a missing file no deletion: no file matched its pattern at
// all, which a deletion and a catalog this checkout never generated share; git
// still tracks it, which a sparse or partial checkout does; and a venue tree
// that could not be fetched, where there is nothing to compare with.
func (c *Connector) absences(ctx context.Context, asked venue.Scope, local venue.Tree, serverTree *apiclient.TreeResponse) absence {
	a := absence{scope: asked.Enumerated(local)}
	if serverTree == nil {
		a.scope = nil
		return a
	}
	held := serverTree.Tree()
	a.fresh, a.moved = arrivals(held, local)
	if !c.preview && c.stream != mainStream {
		return a
	}
	a.gone = venue.Gone(held, local, a.scope)
	if len(a.gone) > 0 {
		tracked, err := gitTracked(ctx, c.project.Root, a.gone)
		if err != nil {
			// A checkout git cannot list says nothing about what it lacks.
			slog.Warn("could not list the files git tracks; this push removes no file from the server", "error", err)
			tracked = a.gone
		}
		if len(tracked) > 0 {
			a.scope = excludePaths(a.scope, tracked)
			a.gone = venue.Gone(held, local, a.scope)
		}
	}
	removed := make(map[string]bool, len(a.gone))
	for _, p := range a.gone {
		removed[p] = true
	}
	for _, p := range venue.Gone(held, local, asked) {
		if !removed[p] {
			a.kept = append(a.kept, p)
		}
	}
	return a
}

// arrivals names the declared files the venue has no item for, and reports
// whether another file moved since the venue last saw it. The blocks of a new
// file travel even when the venue holds the same text in another file.
func arrivals(held, local venue.Tree) (fresh map[string]bool, moved bool) {
	fresh = map[string]bool{}
	for _, u := range reconcile.DocumentUnits(local.Units(), held.Units()) {
		switch {
		case u.Kind == reconcile.Moved:
			moved = true
		case u.Kind == reconcile.New && len(local[u.Path].Keys) > 0:
			fresh[u.Path] = true
		}
	}
	return fresh, moved
}

// gitTracked returns those of paths, relative to root, that the git index
// still holds, or that lie in a submodule that is not checked out. Outside a
// git checkout nothing is tracked.
func gitTracked(ctx context.Context, root string, paths []string) ([]string, error) {
	if !inGitCheckout(root) {
		return nil, nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "-s", "-z")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	files := map[string]bool{}
	var submodules []string
	for entry := range strings.SplitSeq(string(out), "\x00") {
		meta, path, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		if strings.HasPrefix(meta, "160000 ") {
			if !holdsGit(filepath.Join(root, filepath.FromSlash(path))) {
				submodules = append(submodules, path+"/")
			}
			continue
		}
		files[path] = true
	}
	var tracked []string
	for _, p := range paths {
		held := files[p]
		for _, dir := range submodules {
			held = held || strings.HasPrefix(p, dir)
		}
		if held {
			tracked = append(tracked, p)
		}
	}
	return tracked, nil
}

// holdsGit reports whether dir has a .git entry. One that leads out of dir or
// cannot be read is an entry.
func holdsGit(dir string) bool {
	_, err := rootpath.Stat(dir, filepath.Join(dir, ".git"))
	var escape *rootpath.EscapeError
	return errors.As(err, &escape) || !errors.Is(err, fs.ErrNotExist)
}

// inGitCheckout reports whether root or a directory above it holds a .git
// entry: a directory, or the file a worktree or a submodule has.
func inGitCheckout(root string) bool {
	dir, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	for {
		if holdsGit(dir) {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}
