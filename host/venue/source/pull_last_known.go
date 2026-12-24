package source

import (
	"cmp"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// Last known. A build pulls whatever translations the server holds when it
// builds. When the server cannot be reached, it uses the translations the
// last pull that reached it brought, rather than none: a target language that
// lags must never fail a build, and an outage is not a reason for a language
// to fall back to its source wholesale.
//
// Every pull that reaches the server records what it brought into the last
// known file, merged over what earlier pulls brought, so the file holds the
// server's translations as of the last pull. A pull that cannot reach the
// server writes them from the file instead, through the same gate a live pull
// writes through, and moves neither the checkout's position nor anything else
// it holds about the server. With no file it writes nothing, and the files
// keep their source.

// lastKnownVersion is the version of the last known file's shape.
const lastKnownVersion = 2

// lastKnownOwner is whose translations a last known file holds: one stream
// of one project on one server. A file is read and written only for its
// owner. A file of another branch, or copied from another project, is never
// served as this one's fallback, and never merged with what this one pulls.
type lastKnownOwner struct {
	Server  string `json:"server"`
	Project string `json:"project"`
	Stream  string `json:"stream"`
	// At is the release tag a pull at a tag read, and empty for the live
	// stream. The translations of a tag are not the stream's, nor another
	// tag's.
	At string `json:"at,omitempty"`
}

// lastKnownOwnerOf is the owner of what c pulls, live or at the release tag
// at.
func (c *Connector) lastKnownOwnerOf(at string) lastKnownOwner {
	return lastKnownOwner{Server: c.refs.ServerURL, Project: c.refs.ProjectID, Stream: heldStream(c.stream), At: at}
}

// lastKnownFile is what the last known file holds.
type lastKnownFile struct {
	Version int `json:"version"`
	// Owner is the server, project and stream the translations were pulled
	// from.
	Owner lastKnownOwner `json:"owner"`
	// Saved is when a pull last recorded into the file.
	Saved time.Time `json:"saved"`
	// Blocks are the blocks the server sent with translations, each with
	// every translation a pull brought for it.
	Blocks []apiclient.SyncBlock `json:"blocks"`
}

// lastKnownPath is where the last known translations of stream are kept: the
// path the pull was given, or a file in the checkout's sync state.
func (c *Connector) lastKnownPath(given, at string) string {
	if given != "" {
		return given
	}
	// One file per stream, so two branches of one checkout keep their own,
	// and one per release tag of a stream. The names are escaped, so a branch
	// name with a slash is one file name.
	name := url.PathEscape(heldStream(c.stream))
	if at != "" {
		name += "@" + url.PathEscape(at)
	}
	return filepath.Join(c.project.Layout.SyncDir(), "last-known", name+".json.gz")
}

// readLastKnown reads the last known file at path for owner. A missing
// file, or one another owner wrote, is no translations and no error.
func readLastKnown(path string, owner lastKnownOwner) (*lastKnownFile, error) {
	lk, err := readLastKnownFile(path)
	if err != nil || lk == nil {
		return nil, err
	}
	if lk.Owner != owner {
		slog.Warn("the last known translations belong to another project or stream; not used",
			"path", path, "file_server", lk.Owner.Server, "file_project", lk.Owner.Project, "file_stream", lk.Owner.Stream,
			"server", owner.Server, "project", owner.Project, "stream", owner.Stream)
		return nil, nil
	}
	return lk, nil
}

// readLastKnownFile reads the last known file at path, whoever wrote it.
func readLastKnownFile(path string) (*lastKnownFile, error) {
	dir, err := os.OpenRoot(filepath.Dir(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	f, err := dir.Open(filepath.Base(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("read the last known translations at %s: %w", path, err)
	}
	defer zr.Close()
	var lk lastKnownFile
	if err := json.NewDecoder(zr).Decode(&lk); err != nil {
		return nil, fmt.Errorf("read the last known translations at %s: %w", path, err)
	}
	if lk.Version != lastKnownVersion {
		return nil, fmt.Errorf("the last known translations at %s are version %d; this kapi reads version %d", path, lk.Version, lastKnownVersion)
	}
	return &lk, nil
}

// lastKnownKey identifies a block across pulls: its item and its match key.
type lastKnownKey struct{ item, match string }

func lastKnownKeyOf(b apiclient.SyncBlock) lastKnownKey {
	return lastKnownKey{item: b.ItemName, match: syncMatchKey(b)}
}

// recordLastKnown merges the blocks a pull brought into the last known file
// at path. A block's translations replace the ones the file holds for the same
// language, and the file keeps its other languages. It writes the file whole,
// through a temporary file renamed over it, so a pull that stops halfway
// leaves the earlier one.
//
// A file of another owner, or one this kapi cannot read, is replaced by what
// this pull brought: nothing of it is merged.
func recordLastKnown(path string, owner lastKnownOwner, pulled []apiclient.SyncBlock, now time.Time) error {
	lk, err := readLastKnown(path, owner)
	if err != nil || lk == nil {
		lk = &lastKnownFile{}
	}
	byKey := make(map[lastKnownKey]int, len(lk.Blocks))
	for i, b := range lk.Blocks {
		byKey[lastKnownKeyOf(b)] = i
	}
	for _, b := range pulled {
		if len(b.Targets) == 0 {
			continue
		}
		k := lastKnownKeyOf(b)
		i, ok := byKey[k]
		if !ok {
			byKey[k] = len(lk.Blocks)
			lk.Blocks = append(lk.Blocks, b)
			continue
		}
		merged := lk.Blocks[i].Targets
		b.Targets = cloneTargets(b.Targets)
		for loc, segs := range merged {
			if _, newer := b.Targets[loc]; !newer {
				b.Targets[loc] = segs
			}
		}
		lk.Blocks[i] = b
	}
	// Each key stands for one block now, and at its index.
	order := slices.SortedFunc(maps.Keys(byKey), func(a, b lastKnownKey) int {
		return cmp.Or(cmp.Compare(a.item, b.item), cmp.Compare(a.match, b.match))
	})
	sorted := make([]apiclient.SyncBlock, len(order))
	for i, k := range order {
		sorted[i] = lk.Blocks[byKey[k]]
	}
	lk.Blocks = sorted
	lk.Version, lk.Owner, lk.Saved = lastKnownVersion, owner, now.UTC()

	dir, err := openDirRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	// The pull holds the checkout's sync lock, so one temporary name serves.
	name := filepath.Base(path)
	tmpName := "." + name + ".tmp"
	tmp, err := dir.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Remove(tmpName) }()
	zw := gzip.NewWriter(tmp)
	if err := json.NewEncoder(zw).Encode(lk); err != nil {
		tmp.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return dir.Rename(tmpName, name)
}

// openDirRoot opens dir as a root, making it first when it does not exist.
// It is made from the deepest directory on its path that exists, and through
// a root opened there, so no link inside the part it makes is followed.
func openDirRoot(dir string) (*os.Root, error) {
	base, rel := filepath.Clean(dir), ""
	for {
		r, err := os.OpenRoot(base)
		if err == nil {
			if rel == "" {
				return r, nil
			}
			defer r.Close()
			if err := r.MkdirAll(rel, 0o755); err != nil {
				return nil, err
			}
			return r.OpenRoot(rel)
		}
		parent := filepath.Dir(base)
		if !errors.Is(err, fs.ErrNotExist) || parent == base {
			return nil, err
		}
		rel = filepath.Join(filepath.Base(base), rel)
		base = parent
	}
}

func cloneTargets(t map[string][]apiclient.SyncSegment) map[string][]apiclient.SyncSegment {
	out := make(map[string][]apiclient.SyncSegment, len(t))
	maps.Copy(out, t)
	return out
}

// unreachable reports whether err is the server not answering: a request
// that never got a response, or a response of the server failing (5xx). A
// refusal (an expired token, a project that does not exist) is an answer, and
// a pull reports it rather than falling back.
func unreachable(err error) bool {
	if status, ok := errors.AsType[*apiclient.StatusError](err); ok {
		return status.StatusCode >= 500
	}
	var netErr net.Error
	var urlErr *url.Error
	return errors.As(err, &netErr) || errors.As(err, &urlErr)
}
