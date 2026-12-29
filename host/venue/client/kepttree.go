package client

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/atomicfile"
)

// keptTreeLimit is how many answers a checkout keeps: a push, a preview and a
// pull each ask for a tree of their own.
const keptTreeLimit = 4

// keptTrees is a directory with the last answer to each request for a tree. A
// file has the tag of the answer and a digest of the body in its first line, and
// then the body as the server sent it, so a kapi that knows more fields finds
// them there. Nothing in it is needed: a request without a kept answer gets the
// whole tree.
type keptTrees struct {
	dir string
	// refresh is set when each request asks for the whole tree.
	refresh bool
}

// keptTree is one answer.
type keptTree struct {
	tag  string
	body []byte
}

// KeepTrees has the client keep the trees it fetches in dir and ask for a tree
// again only if it changed (TreeResponse.Tag).
func (c *Client) KeepTrees(dir string) {
	if filepath.IsAbs(dir) {
		c.trees = &keptTrees{dir: dir}
	}
}

// RefreshTrees has the client fetch each tree whole from now on, whatever it
// kept. It keeps what it fetches.
func (c *Client) RefreshTrees() {
	if c.trees != nil {
		c.trees.refresh = true
	}
}

// path is the file of a request: of the server, workspace, project, stream and
// reading that endpoint has, and of the scope and languages asked for.
func (k *keptTrees) path(endpoint string, scope, languages []string) string {
	request, _ := json.Marshal([]any{endpoint, append([]string{}, scope...), append([]string{}, languages...)})
	sum := sha256.Sum256(request)
	return filepath.Join(k.dir, hex.EncodeToString(sum[:16])+".json")
}

// load returns the answer kept at path. A file that is missing or damaged is no
// answer.
func (k *keptTrees) load(path string) keptTree {
	if k == nil || k.refresh {
		return keptTree{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return keptTree{}
	}
	first, body, _ := bytes.Cut(data, []byte("\n"))
	tag, digest, ok := strings.Cut(string(first), " ")
	if !ok || digest != bodyDigest(body) {
		return keptTree{}
	}
	return keptTree{tag: tag, body: body}
}

// save keeps an answer at path and removes the oldest ones over keptTreeLimit.
// An answer without a tag, from a server that sends none, is not kept.
func (k *keptTrees) save(path string, t keptTree) {
	if k == nil || t.tag == "" || strings.ContainsAny(t.tag, " \r\n") {
		return
	}
	if err := k.write(path, t); err != nil {
		slog.Debug("the tree is not kept, so the next push fetches all of it", "error", err)
		return
	}
	entries, err := os.ReadDir(k.dir)
	if err != nil {
		return
	}
	type file struct {
		path string
		used time.Time
	}
	var files []file
	for _, e := range entries {
		if info, err := e.Info(); err == nil && filepath.Ext(e.Name()) == ".json" {
			files = append(files, file{filepath.Join(k.dir, e.Name()), info.ModTime()})
		}
	}
	slices.SortFunc(files, func(a, b file) int {
		return cmp.Or(b.used.Compare(a.used), strings.Compare(a.path, b.path))
	})
	for _, f := range files[min(keptTreeLimit, len(files)):] {
		_ = os.Remove(f.path)
	}
}

func (k *keptTrees) write(path string, t keptTree) error {
	if err := os.MkdirAll(k.dir, 0o700); err != nil {
		return err
	}
	staged, err := atomicfile.StageWithinMode(k.dir, path, 0o600, func(w io.Writer) error {
		if _, err := io.WriteString(w, t.tag+" "+bodyDigest(t.body)+"\n"); err != nil {
			return err
		}
		_, err := w.Write(t.body)
		return err
	})
	if err != nil {
		return err
	}
	return staged.Commit()
}

// used marks the answer at path as used now, so it is not the oldest one.
func (k *keptTrees) used(path string) {
	now := time.Now()
	_ = os.Chtimes(path, now, now)
}

func bodyDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}
