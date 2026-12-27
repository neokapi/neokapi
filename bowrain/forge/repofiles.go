package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
)

// ErrLink reports a path with a link that leads out of the repository or in a
// circle, or that is too long to follow.
var ErrLink = errors.New("it is not a file of this repository")

const (
	// maxTreeBytes bounds the list of one folder.
	maxTreeBytes = 8 << 20
	// maxLinks bounds the links followed for one path, and maxLinkBytes the text
	// of each.
	maxLinks     = 40
	maxLinkBytes = 4096
	// linkMode is the mode of a symbolic link in a Git tree.
	linkMode = "120000"
)

// RepoFiles reads the files of a repository at one commit, or at the commit a
// branch is at when its first file is looked up. It lists each folder once, and
// is for one goroutine.
//
// It uses the Git trees and blobs. The contents API returns the content of the
// target for a link, and the same status for a branch that does not exist as for
// a file that does not. A commit of a fork's pull request is readable through the
// base repository, so a read needs no access to the fork.
type RepoFiles struct {
	app            *GitHubApp
	installationID int64
	repoPath, ref  string
	folders        map[string]map[string]treeFile // by the folder, "." for the root
}

// treeFile is one name in a folder.
type treeFile struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"` // blob, tree, or commit for a submodule
	SHA  string `json:"sha"`
}

// RepoFile is the place a path of the repository leads to.
type RepoFile struct {
	// Path is the place with every link followed. It equals the path that was
	// looked up unless that is a link or lies below one.
	Path string
	sha  string // of the file, empty when there is none
}

// Files returns the files of a repository at a commit or on a branch.
func (a *GitHubApp) Files(installationID int64, repoPath, ref string) *RepoFiles {
	return &RepoFiles{app: a, installationID: installationID, repoPath: repoPath, ref: ref, folders: map[string]map[string]treeFile{}}
}

// Exists reports whether there is a file at the place.
func (f RepoFile) Exists() bool { return f.sha != "" }

// Find looks a path up and follows its links. The path is relative to the root
// and slash-separated. A place without a file is no error (RepoFile.Exists), and
// a commit or a branch that does not exist is one.
func (r *RepoFiles) Find(ctx context.Context, p string) (RepoFile, error) {
	dir, rest, links := ".", strings.Split(p, "/"), 0
	for len(rest) > 0 {
		name := rest[0]
		rest = rest[1:]
		if name == "" || name == "." {
			continue
		}
		if name == ".." {
			if dir == "." {
				return RepoFile{}, ErrLink
			}
			dir = path.Dir(dir)
			continue
		}
		names, err := r.folder(ctx, dir)
		if err != nil {
			return RepoFile{}, err
		}
		place, f := path.Join(dir, name), names[name]
		switch {
		case f.Mode == linkMode:
			to, err := r.blob(ctx, f.SHA)
			if err != nil {
				return RepoFile{}, err
			}
			if links++; links > maxLinks || len(to) > maxLinkBytes || path.IsAbs(string(to)) {
				return RepoFile{}, ErrLink
			}
			rest = append(strings.Split(string(to), "/"), rest...)
		case f.Type == "tree":
			dir = place
		case f.Type == "blob" && len(rest) == 0:
			return RepoFile{Path: place, sha: f.SHA}, nil
		default:
			return RepoFile{Path: path.Join(place, path.Join(rest...))}, nil
		}
	}
	return RepoFile{Path: dir}, nil
}

// Read returns the content of a file Find returned.
func (r *RepoFiles) Read(ctx context.Context, f RepoFile) ([]byte, error) {
	if !f.Exists() {
		return nil, fmt.Errorf("%s: no such file at %s", f.Path, r.ref)
	}
	return r.blob(ctx, f.sha)
}

func (r *RepoFiles) blob(ctx context.Context, sha string) ([]byte, error) {
	return r.app.installationCall(ctx, r.installationID, http.MethodGet,
		fmt.Sprintf("/repos/%s/git/blobs/%s", r.repoPath, url.PathEscape(sha)), "application/vnd.github.raw+json", nil, maxFileBytes)
}

// folder lists a folder by its place. The folder above it is listed already.
func (r *RepoFiles) folder(ctx context.Context, dir string) (map[string]treeFile, error) {
	if names, ok := r.folders[dir]; ok {
		return names, nil
	}
	id := r.ref
	if dir != "." {
		id = r.folders[path.Dir(dir)][path.Base(dir)].SHA
	}
	raw, err := r.app.installationCall(ctx, r.installationID, http.MethodGet,
		fmt.Sprintf("/repos/%s/git/trees/%s", r.repoPath, url.PathEscape(id)), "", nil, maxTreeBytes)
	if err != nil {
		return nil, fmt.Errorf("list the folder %s at %s: %w", dir, r.ref, err)
	}
	var list struct {
		Tree      []treeFile `json:"tree"`
		Truncated bool       `json:"truncated"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("list the folder %s at %s: %w", dir, r.ref, err)
	}
	if list.Truncated {
		return nil, fmt.Errorf("the folder %s at %s has more files than GitHub lists", dir, r.ref)
	}
	names := make(map[string]treeFile, len(list.Tree))
	for _, f := range list.Tree {
		names[f.Path] = f
	}
	r.folders[dir] = names
	return names, nil
}
