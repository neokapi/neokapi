package forge

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// APIError is a GitHub API answer outside 2xx.
type APIError struct {
	Method  string
	URL     string
	Status  string
	Code    int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("github %s %s: %s: %s", e.Method, e.URL, e.Status, e.Message)
}

// FileChange is one file of a commit: its new content, or its removal.
type FileChange struct {
	Path    string
	Content []byte
	// Mode is the git file mode, "100644" or "100755"; empty means 100644.
	Mode   string
	Delete bool
}

// CommitRequest commits a set of file changes on top of a commit of the
// tracked branch and points a head branch at the result.
type CommitRequest struct {
	Repo Repo
	// BaseSHA is the commit the changes were made against. It must be on the
	// tracked branch, so a pull request from the head branch merges the
	// changes into whatever the branch holds now, as a three-way merge.
	BaseSHA       string
	TrackedBranch string
	HeadBranch    string
	Message       string
	Files         []FileChange
}

// FileCommitter commits files through the forge's API, with no clone.
type FileCommitter interface {
	// CommitFiles answers the new commit, or "" when the files leave the base
	// tree as it was, in which case no branch is touched.
	CommitFiles(ctx context.Context, req CommitRequest) (string, error)
}

// ErrBaseNotOnBranch refuses a base commit the tracked branch does not hold.
var ErrBaseNotOnBranch = errors.New("the base commit is not on the tracked branch")

// CommitFiles writes the changes as blobs, builds a tree over the base
// commit's tree, commits it with the base as its one parent, and force-moves
// the head branch to it.
func (g *githubClient) CommitFiles(ctx context.Context, req CommitRequest) (string, error) {
	api := g.api(req.Repo.Host) + "/repos/" + req.Repo.Path

	var cmp struct {
		Status string `json:"status"`
	}
	if err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/compare/%s...%s", api,
		url.PathEscape(req.TrackedBranch), url.PathEscape(req.BaseSHA)), nil, &cmp); err != nil {
		if apiErr, ok := errors.AsType[*APIError](err); ok && apiErr.Code == http.StatusNotFound {
			return "", ErrBaseNotOnBranch
		}
		return "", fmt.Errorf("compare the base with %s: %w", req.TrackedBranch, err)
	}
	if cmp.Status != "behind" && cmp.Status != "identical" {
		return "", ErrBaseNotOnBranch
	}

	var base struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := g.do(ctx, http.MethodGet, api+"/git/commits/"+url.PathEscape(req.BaseSHA), nil, &base); err != nil {
		return "", fmt.Errorf("read the base commit: %w", err)
	}

	type entry struct {
		Path string  `json:"path"`
		Mode string  `json:"mode"`
		Type string  `json:"type"`
		SHA  *string `json:"sha"` // null removes the path
	}
	tree := make([]entry, 0, len(req.Files))
	for _, f := range req.Files {
		mode := f.Mode
		if mode == "" {
			mode = "100644"
		}
		if f.Delete {
			tree = append(tree, entry{Path: f.Path, Mode: mode, Type: "blob"})
			continue
		}
		var blob struct {
			SHA string `json:"sha"`
		}
		if err := g.do(ctx, http.MethodPost, api+"/git/blobs", map[string]string{
			"content": base64.StdEncoding.EncodeToString(f.Content), "encoding": "base64",
		}, &blob); err != nil {
			return "", fmt.Errorf("write %s: %w", f.Path, err)
		}
		tree = append(tree, entry{Path: f.Path, Mode: mode, Type: "blob", SHA: &blob.SHA})
	}
	var newTree struct {
		SHA string `json:"sha"`
	}
	if err := g.do(ctx, http.MethodPost, api+"/git/trees", map[string]any{
		"base_tree": base.Tree.SHA, "tree": tree,
	}, &newTree); err != nil {
		return "", fmt.Errorf("build the tree: %w", err)
	}
	if newTree.SHA == base.Tree.SHA {
		return "", nil
	}

	var commit struct {
		SHA string `json:"sha"`
	}
	if err := g.do(ctx, http.MethodPost, api+"/git/commits", map[string]any{
		"message": req.Message, "tree": newTree.SHA, "parents": []string{req.BaseSHA},
	}, &commit); err != nil {
		return "", fmt.Errorf("commit: %w", err)
	}

	ref := "heads/" + req.HeadBranch
	err := g.do(ctx, http.MethodPatch, api+"/git/refs/"+ref, map[string]any{"sha": commit.SHA, "force": true}, nil)
	if apiErr, ok := errors.AsType[*APIError](err); ok && apiErr.Code == http.StatusUnprocessableEntity {
		// The branch does not exist yet.
		err = g.do(ctx, http.MethodPost, api+"/git/refs", map[string]string{"ref": "refs/" + ref, "sha": commit.SHA}, nil)
	}
	if err != nil {
		return "", fmt.Errorf("move %s: %w", req.HeadBranch, err)
	}
	return commit.SHA, nil
}
