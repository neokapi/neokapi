package connector

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/core/atomicfile"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
)

// FileConnector reads and writes localization content from the filesystem
// using the format registry for format detection and parsing.
type FileConnector struct {
	id             string
	name           string
	basePath       string
	formatRegistry *registry.FormatRegistry
	config         map[string]string
}

// NewFileConnector creates a new FileConnector.
func NewFileConnector(formatReg *registry.FormatRegistry, config map[string]string) (*FileConnector, error) {
	basePath := config["path"]
	if basePath == "" {
		basePath = "."
	}
	id := config["id"]
	if id == "" {
		id = "file-" + filepath.Base(basePath)
	}
	name := config["name"]
	if name == "" {
		name = "File: " + basePath
	}

	return &FileConnector{
		id:             id,
		name:           name,
		basePath:       basePath,
		formatRegistry: formatReg,
		config:         config,
	}, nil
}

func (c *FileConnector) ID() string                   { return c.id }
func (c *FileConnector) Name() string                 { return c.name }
func (c *FileConnector) Category() venueconn.Category { return venueconn.CategoryFile }

// resolve joins a connector-relative path onto the connector root and returns
// the result only if it stays inside that root.
//
// The paths that reach here are content, not configuration: an item's Name and
// Path are whatever the ingest side recorded, and on the delivery side they
// decide which file gets written. A name carrying ".." would otherwise resolve
// to a real location outside the checkout the connector was pointed at, and
// MkdirAll would create the directories to reach it. Containment is checked
// after the join, so the answer accounts for what Join actually produced,
// the same idiom serveSPAFile uses.
func (c *FileConnector) resolve(rel string) (string, error) {
	if rel == "" {
		return "", errors.New("empty connector-relative path")
	}
	// Refused rather than reinterpreted. filepath.Join would absorb the leading
	// separator and quietly turn "/etc/passwd" into "<root>/etc/passwd", which
	// is contained but is not what the caller asked for; a connector-relative
	// path is never absolute, so this is a malformed input, not a location.
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || filepath.VolumeName(rel) != "" {
		return "", fmt.Errorf("path %q is not connector-relative", rel)
	}
	if inGitDir(rel) {
		return "", fmt.Errorf("path %q: %w", rel, errNotContent)
	}

	base, err := filepath.Abs(c.basePath)
	if err != nil {
		return "", fmt.Errorf("resolve connector root: %w", err)
	}
	p := filepath.Join(base, filepath.Clean(rel))
	if p != base && !strings.HasPrefix(p, base+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q resolves outside the connector root", rel)
	}
	return p, nil
}

// errNotContent refuses what git keeps for itself in a checkout.
var errNotContent = errors.New("not content of the repository")

// inGitDir reports whether a path relative to the root names .git or lies
// beneath one, in any case: the name is one directory on some file systems.
func inGitDir(rel string) bool {
	for part := range strings.FieldsFuncSeq(rel, func(r rune) bool { return r == '/' || r == filepath.Separator }) {
		if strings.EqualFold(part, ".git") {
			return true
		}
	}
	return false
}

// contentFile resolves the regular file that path leads to. A link is followed
// to another file of the content. One that leads out of the root is refused,
// and so is one that leads to what git keeps for itself.
func (c *FileConnector) contentFile(path string) (string, error) {
	real, err := rootpath.CheckRegular(c.basePath, path)
	if err != nil {
		return "", err
	}
	base, err := filepath.EvalSymlinks(c.basePath)
	if err != nil {
		return "", err
	}
	if rel, ok := rootpath.Beneath(base, real); !ok || inGitDir(rel) {
		return "", fmt.Errorf("%s: %w", filepath.Base(path), errNotContent)
	}
	return real, nil
}

// openContent opens the file contentFile resolves path to. The open follows no
// link, so one put in place since is refused.
func (c *FileConnector) openContent(path string) (*os.File, error) {
	real, err := c.contentFile(path)
	if err != nil {
		return nil, err
	}
	base, err := filepath.EvalSymlinks(c.basePath)
	if err != nil {
		return nil, err
	}
	return rootpath.OpenRegularNoLink(base, real)
}

// publishFile writes a file and the directories on the way to it, so a first
// delivery to values-fr/ or locales/fr/ finds its place. It writes through no
// link: a target that is one, or a directory on the way that is one, is refused
// with a *rootpath.LinkError, wherever the link leads. The file is replaced by a
// rename, never cut in place, so a target that is a hard link to a file
// elsewhere leaves that file alone.
func (c *FileConnector) publishFile(path string, content []byte) error {
	return atomicfile.ReplaceWithinNoLink(c.basePath, path, content)
}

func (c *FileConnector) Configure(config map[string]string) error {
	maps.Copy(c.config, config)
	if p, ok := config["path"]; ok {
		c.basePath = p
	}
	return nil
}

func (c *FileConnector) Close() error { return nil }

// Fetch reads files from the filesystem, parses them with format readers,
// and returns ContentItems containing the extracted blocks. It returns none of
// them when a kapi.yaml that applies to one of the files has redaction rules
// (RedactedSourceError).
func (c *FileConnector) Fetch(ctx context.Context, opts platconn.FetchOptions) ([]*platconn.ContentItem, error) {
	paths := opts.Paths
	if len(paths) == 0 {
		// Discover all files if no specific paths given.
		items, err := c.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			paths = append(paths, item.Path)
		}
	}

	if err := c.checkRedactionAbove(paths); err != nil {
		return nil, err
	}

	var result []*platconn.ContentItem
	for _, p := range paths {
		abs, err := c.resolve(p)
		if err != nil {
			return nil, fmt.Errorf("fetch %s: %w", p, err)
		}
		item, err := c.fetchFile(ctx, abs)
		if err != nil {
			return nil, fmt.Errorf("fetch %s: %w", p, err)
		}
		if item != nil {
			result = append(result, item)
		}
	}
	// Another fetch of a repository can bring a newer commit into the checkout
	// while this one reads it, with files that newer rules cover.
	if err := c.checkRedactionAbove(paths); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *FileConnector) fetchFile(ctx context.Context, path string) (*platconn.ContentItem, error) {
	// Only a regular file of the content is read: a symbolic link that leads
	// out of it, a device or a FIFO is refused before the format is detected
	// from what the file holds.
	if _, err := c.contentFile(path); err != nil {
		return nil, err
	}
	formatID, err := c.formatRegistry.Detect(path, registry.DetectOptions{})
	if err != nil {
		return nil, fmt.Errorf("detect format for %s: %w", path, err)
	}
	formatName := string(formatID)

	reader, err := c.formatRegistry.NewReader(formatID)
	if err != nil {
		return nil, fmt.Errorf("create reader for %s: %w", formatName, err)
	}
	defer reader.Close()
	// A delivery reads the document again with a skeleton (render), and finds
	// each text by what identifies it here, so this read wires one too: some
	// readers model a document differently with one.
	coreproj.WireReadSkeleton(c.formatRegistry, formatName, reader)

	f, err := c.openContent(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}

	doc := &model.RawDocument{
		URI:      path,
		FormatID: formatName,
		Reader:   f,
		ReaderAt: f,
	}
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		f.Close()
		return nil, fmt.Errorf("open document %s: %w", path, err)
	}

	var blocks []*model.Block
	for pr := range reader.Read(ctx) {
		if pr.Error != nil {
			return nil, fmt.Errorf("read %s: %w", path, pr.Error)
		}
		if pr.Part != nil && pr.Part.Type == model.PartBlock {
			if b, ok := pr.Part.Resource.(*model.Block); ok {
				blocks = append(blocks, b)
			}
		}
	}

	relPath, _ := filepath.Rel(c.basePath, path)
	lastChanged := info.ModTime()

	// No absolute path in the metadata: a content item travels out through the
	// connector-content API, which is gated by workspace membership alone, and
	// the host's directory layout is not part of what a workspace member asked
	// for. The connector-relative path is what a caller can act on anyway.
	return &platconn.ContentItem{
		ID:          relPath,
		Name:        filepath.Base(path),
		Path:        relPath,
		Format:      formatName,
		Blocks:      blocks,
		LastChanged: lastChanged,

		NamesBlocksByKey: c.formatRegistry.NamesBlocksByKey(registry.FormatID(formatName)),
	}, nil
}

// List scans the base directory for files whose extensions match known formats.
// It lists regular files only: the walk reports a symbolic link as the link,
// not as what it points at, and a link, a device or a FIFO is skipped. It
// lists through an os.Root opened on the base directory, so a directory
// swapped for a link during the walk cannot lead it outside.
func (c *FileConnector) List(ctx context.Context) ([]*platconn.ContentItem, error) {
	var items []*platconn.ContentItem

	r, err := os.OpenRoot(c.basePath)
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", c.basePath, err)
	}
	defer r.Close()
	err = fs.WalkDir(r.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if inGitDir(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil //nolint:nilerr // a file gone since the listing is not listed
		}
		path := filepath.Join(c.basePath, filepath.FromSlash(rel))
		formatID, detectErr := c.formatRegistry.Detect(path, registry.DetectOptions{})
		if detectErr != nil {
			return nil // Skip unrecognized files.
		}
		formatName := string(formatID)
		relPath, _ := filepath.Rel(c.basePath, path)
		items = append(items, &platconn.ContentItem{
			ID:          relPath,
			Name:        info.Name(),
			Path:        relPath,
			Format:      formatName,
			LastChanged: info.ModTime(),
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", c.basePath, err)
	}
	return items, nil
}

// Status returns the current sync status.
func (c *FileConnector) Status(ctx context.Context) (*venueconn.SyncStatus, error) {
	items, err := c.List(ctx)
	if err != nil {
		return nil, err
	}
	return &venueconn.SyncStatus{
		ConnectorID: c.id,
		LastSync:    time.Now(),
		ItemCount:   len(items),
	}, nil
}
