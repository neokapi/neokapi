package forge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"
)

// A file small enough, and valid UTF-8, travels inside the tree request
// itself, so a delivery of many catalogs costs a few tree requests rather
// than one blob request each. Larger or binary files are written as blobs
// first, a few at a time.
const (
	// inlineFileMax is the largest file written inline in a tree request.
	inlineFileMax = 512 << 10
	// treeBatchBytes bounds the inline content of one tree request. A
	// delivery with more is written as a chain of trees, each over the last.
	treeBatchBytes = 2 << 20
	// blobWorkers bounds the blob requests in flight at once. GitHub's
	// secondary rate limits penalise many concurrent writes, so it stays small.
	blobWorkers = 4
)

// treeEntry is one entry of a GitHub tree request. An entry carries either
// Content (GitHub writes the blob) or SHA; a nil SHA without Content removes
// the path.
type treeEntry struct {
	Path    string  `json:"path"`
	Mode    string  `json:"mode"`
	Type    string  `json:"type"`
	SHA     *string `json:"sha,omitempty"`
	Content *string `json:"content,omitempty"`
	// remove marks an entry that must send "sha": null.
	remove bool
}

// MarshalJSON sends "sha": null for a removal, which omitempty would drop.
func (e treeEntry) MarshalJSON() ([]byte, error) {
	if e.remove {
		type removal struct {
			Path string  `json:"path"`
			Mode string  `json:"mode"`
			Type string  `json:"type"`
			SHA  *string `json:"sha"`
		}
		return json.Marshal(removal{Path: e.Path, Mode: e.Mode, Type: e.Type})
	}
	type plain treeEntry
	return json.Marshal(plain(e))
}

func inline(f FileChange) bool {
	return len(f.Content) <= inlineFileMax && utf8.Valid(f.Content)
}

// progress counts the files written and tells the request's Progress.
type progress struct {
	mu      sync.Mutex
	written int
	total   int
	report  func(written, total int)
}

func (p *progress) add(n int) {
	if p.report == nil || n == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.written += n
	p.report(p.written, p.total)
}

// buildTree writes the request's changes as trees over baseTree and answers
// the last tree's SHA. Files that cannot travel inline are written as blobs
// first, blobWorkers at a time; the entries are then sent in batches of at
// most treeBatchBytes of inline content, each tree built over the one before.
func (g *githubClient) buildTree(ctx context.Context, api, baseTree string, req CommitRequest) (string, error) {
	prog := &progress{total: len(req.Files), report: req.Progress}
	entries := make([]treeEntry, len(req.Files))
	weights := make([]int, len(req.Files))

	grp, gctx := errgroup.WithContext(ctx)
	grp.SetLimit(blobWorkers)
	for i, f := range req.Files {
		mode := f.Mode
		if mode == "" {
			mode = "100644"
		}
		entries[i] = treeEntry{Path: f.Path, Mode: mode, Type: "blob"}
		switch {
		case f.Delete:
			entries[i].remove = true
		case inline(f):
			content := string(f.Content)
			entries[i].Content = &content
			weights[i] = len(f.Content)
		default:
			grp.Go(func() error {
				var blob struct {
					SHA string `json:"sha"`
				}
				if err := g.do(gctx, http.MethodPost, api+"/git/blobs", map[string]string{
					"content": base64.StdEncoding.EncodeToString(f.Content), "encoding": "base64",
				}, &blob); err != nil {
					return fmt.Errorf("write %s: %w", f.Path, err)
				}
				entries[i].SHA = &blob.SHA
				prog.add(1)
				return nil
			})
		}
	}
	if err := grp.Wait(); err != nil {
		return "", err
	}

	tree := baseTree
	for start := 0; start < len(entries); {
		end, size := start, 0
		for end < len(entries) && (end == start || size+weights[end] <= treeBatchBytes) {
			size += weights[end]
			end++
		}
		var out struct {
			SHA string `json:"sha"`
		}
		if err := g.do(ctx, http.MethodPost, api+"/git/trees", map[string]any{
			"base_tree": tree, "tree": entries[start:end],
		}, &out); err != nil {
			return "", fmt.Errorf("build the tree: %w", err)
		}
		tree = out.SHA
		written := 0
		for _, e := range entries[start:end] {
			if e.SHA == nil {
				written++ // inline content or a removal; a blob was counted when written
			}
		}
		prog.add(written)
		start = end
	}
	return tree, nil
}
