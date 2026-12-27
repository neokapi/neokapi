package connector

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rootpath"
)

// RedactedSourceError stops a connector at a project whose kapi.yaml turns a
// redaction rule on. The server stores the text it reads and applies no rule to
// it, so it reads none of the project. The rule is the one a push stops at
// (project.KapiProject.RefuseRedactedPush). A redaction setting that cannot be
// read stops the connector too.
type RedactedSourceError struct {
	// Manifest is the path of the kapi.yaml in the repository.
	Manifest string
	// At is the key of the first setting that is on, empty when Unread is set.
	At string
	// Unread is why the setting cannot be read.
	Unread error
}

func (e *RedactedSourceError) Error() string {
	const kept = "Anything an earlier sync stored is still on the server."
	if e.Unread != nil {
		why := strings.TrimSuffix(strings.Join(strings.Fields(e.Unread.Error()), " "), ".")
		return fmt.Sprintf("Nothing new was stored. Bowrain cannot read the redaction setting in %s: %s. Correct the file in the repository. %s",
			e.Manifest, why, kept)
	}
	return fmt.Sprintf("Nothing new was stored. %s has redaction rules (%s), and Bowrain stores text without applying them. "+
		"If Bowrain may store the text, remove the rules. If not, remove the connector and use kapi without the server for this project. %s",
		e.Manifest, e.At, kept)
}

func (e *RedactedSourceError) Unwrap() error { return e.Unread }

// CheckManifest checks the content of the kapi.yaml at manifest, a path in a
// repository. It returns a *RedactedSourceError when the server may not read the
// project's text (project.CheckManifestRedaction).
func CheckManifest(manifest string, content []byte) error {
	if len(content) > maxManifestBytes {
		return &RedactedSourceError{Manifest: manifest, Unread: errors.New("the file is too large")}
	}
	err := coreproj.CheckManifestRedaction(content)
	if err == nil {
		return nil
	}
	if on, ok := errors.AsType[*coreproj.RedactedPushError](err); ok {
		return &RedactedSourceError{Manifest: manifest, At: on.At}
	}
	if unread, ok := errors.AsType[*coreproj.RedactionUnreadError](err); ok {
		err = unread.Err
	}
	return &RedactedSourceError{Manifest: manifest, Unread: err}
}

// ManifestsOf lists the places of a kapi.yaml that applies to the files at
// paths: the folder of each file and every folder above it, up to the root,
// whose own comes first. Paths are relative to the root and slash-separated.
func ManifestsOf(paths []string) []string {
	seen := map[string]bool{".": true}
	for _, p := range paths {
		for dir := path.Dir(path.Clean(p)); !seen[dir]; dir = path.Dir(dir) {
			seen[dir] = true
		}
	}
	out := make([]string, 0, len(seen))
	for dir := range seen {
		out = append(out, path.Join(dir, coreproj.RecipeFileName))
	}
	slices.SortFunc(out, func(a, b string) int {
		return cmp.Or(cmp.Compare(strings.Count(a, "/"), strings.Count(b, "/")), cmp.Compare(a, b))
	})
	return out
}

// maxManifestBytes bounds a kapi.yaml the server reads.
const maxManifestBytes = coreproj.MaxManifestBytes

// manifestsAbove is ManifestsOf for the files at paths, by the path each is
// named by and by the one its links lead to.
func (c *FileConnector) manifestsAbove(paths []string) ([]string, error) {
	base, err := filepath.EvalSymlinks(c.basePath)
	if err != nil {
		return nil, fmt.Errorf("resolve connector root: %w", err)
	}
	var files []string
	for _, p := range paths {
		abs, err := c.resolve(p)
		if err != nil {
			return nil, fmt.Errorf("fetch %s: %w", p, err)
		}
		// A file that cannot be resolved is refused when it is read.
		real, err := c.contentFile(abs)
		if err != nil {
			continue
		}
		files = append(files, filepath.ToSlash(filepath.Clean(p)))
		if rel, ok := rootpath.Beneath(base, real); ok {
			files = append(files, filepath.ToSlash(rel))
		}
	}
	return ManifestsOf(files), nil
}

// checkRedactionAbove is checkRedaction for the manifests that apply to the
// files at paths.
func (c *FileConnector) checkRedactionAbove(paths []string) error {
	manifests, err := c.manifestsAbove(paths)
	if err != nil {
		return err
	}
	return c.checkRedaction(manifests)
}

// checkRedaction returns a refusal made of a *RedactedSourceError when one of
// the manifests stops the connector.
func (c *FileConnector) checkRedaction(manifests []string) error {
	for _, manifest := range manifests {
		content, found, err := c.readManifest(manifest)
		switch {
		case err != nil:
			err = &RedactedSourceError{Manifest: manifest, Unread: err}
		case found:
			err = CheckManifest(manifest, content)
		}
		if err != nil {
			return refusal.From(err)
		}
	}
	return nil
}

// readManifest reads the kapi.yaml at manifest, and reports whether there is
// one. It reads no more of a larger file than CheckManifest needs to reject it.
// Its errors are shown to a person and have no path of the server.
func (c *FileConnector) readManifest(manifest string) (content []byte, found bool, err error) {
	at := filepath.Join(c.basePath, filepath.FromSlash(manifest))
	info, err := rootpath.Stat(c.basePath, at)
	if _, out := errors.AsType[*rootpath.EscapeError](err); out {
		return nil, false, errors.New("it is not a file of this repository")
	}
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.IsDir() {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errors.New("the file cannot be opened")
	}
	f, err := c.openContent(at)
	if err != nil {
		return nil, false, errors.New("it is not a file of this repository")
	}
	defer f.Close()
	content, err = io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return nil, false, errors.New("the file cannot be opened")
	}
	return content, true, nil
}
