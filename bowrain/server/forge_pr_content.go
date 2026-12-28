package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/bowrain/connector"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/forge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/panics"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
)

// Which files of a pull request are content of the project, and how each is
// read.
//
// The blocks of the project come from a push or from the connection's own sync,
// and the two select and read files differently. A push follows the kapi.yaml of
// the checkout, so the report follows the kapi.yaml at the head of the pull
// request: the push after the merge uses that one. When it is not valid, the
// report follows the one of the last push. The connection's sync matches
// its patterns and reads each file with the default reader of its extension, and
// so does the report on a project that never got a push.
//
// Anybody who can open a pull request can write its kapi.yaml. The report uses
// the file to select the content among the changed files, and the reader and the
// settings of each, and for nothing else: project.DecodeManifest opens no file,
// and the registry the files are read with has no format that starts a program
// (newPRFormats). The limits below bound the time both take.

const (
	// prImpactMaxManifests bounds the places a report looks for the project's
	// kapi.yaml in.
	prImpactMaxManifests = 50
	// prManifestMaxPatterns bounds the content paths and excludes of a
	// kapi.yaml, with every alternative of a brace set counted as one.
	prManifestMaxPatterns = 10_000
	// prManifestMaxSettings bounds the settings of one file's reader, in bytes.
	prManifestMaxSettings = 64 << 10
)

// errNoPRReader reports a file of a format the server has no reader for.
var errNoPRReader = errors.New("no reader")

// newPRFormats is the registry a report reads the files of a declared project
// with: the built-in formats, less the media formats, which can start a program
// to read a file, and the format that is one.
func newPRFormats() *registry.FormatRegistry {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	for _, name := range []registry.FormatID{"video", "audio", "image", "exec"} {
		reg.Unregister(name)
	}
	return reg
}

// prContent selects and reads the content among the files of a pull request.
type prContent struct {
	server *Server

	byName         map[string]*platstore.Item
	generatedFrom  map[string]bool // a source file the project builds items from
	dirCollections map[string]map[string]bool
	collectionName func(id string) string
	patterns       []string
	targets        map[string]bool

	// declared is the project a kapi.yaml declares, in the folder dir of the
	// repository, or nil when the report uses no kapi.yaml.
	declared *project.KapiProject
	dir      string
	formats  *registry.FormatRegistry
	// unused is the path of a kapi.yaml at the head the report could not use.
	// declared is the one of the last push then, when lastPush is set.
	unused   string
	lastPush bool
}

// prPlace is what a changed file is to the project.
type prPlace struct {
	item       *platstore.Item // the project's item for it, or nil
	collection string          // the name of its collection
	head       bool            // the file at the head is content
	// needsBuild reports a file the project's own build makes content from.
	needsBuild bool
	// name is the path of the file in the project, and claim the item of the
	// kapi.yaml that claims it. claim is nil when the report uses no kapi.yaml.
	name  string
	claim *project.ContentItem
}

func (s *Server) newPRContent(ctx context.Context, cfg bstore.ConnectorConfig, proj *platstore.Project, head *forge.RepoFiles, files []forge.PullRequestFile) (*prContent, error) {
	items, err := s.ContentStore.ListItems(ctx, proj.ID, "main")
	if err != nil {
		return nil, fmt.Errorf("list items: %w", err)
	}
	c := &prContent{
		server: s, byName: make(map[string]*platstore.Item, len(items)), generatedFrom: map[string]bool{},
		dirCollections: map[string]map[string]bool{}, targets: map[string]bool{}, patterns: forge.DefaultContentPatterns(),
	}
	for _, it := range items {
		c.byName[it.Name] = it
		if src := it.Properties[platstore.ItemPropSourcePath]; src != "" && src != it.Name {
			c.generatedFrom[src] = true
		}
		dir := path.Dir(it.Name)
		if c.dirCollections[dir] == nil {
			c.dirCollections[dir] = map[string]bool{}
		}
		c.dirCollections[dir][it.CollectionID] = true
	}
	if p := strings.TrimSpace(cfg.Config["patterns"]); p != "" {
		c.patterns = strings.Split(p, ",")
	}
	for _, l := range proj.TargetLanguages {
		c.targets[strings.ToLower(string(l))] = true
		c.targets[strings.ToLower(strings.ReplaceAll(string(l), "-", "_"))] = true
	}
	names := map[string]string{"": ""}
	c.collectionName = func(id string) string {
		if n, ok := names[id]; ok {
			return n
		}
		n := id
		if coll, err := s.ContentStore.GetCollection(ctx, proj.ID, id); err == nil && coll != nil && coll.Name != "" {
			n = coll.Name
		}
		names[id] = n
		return n
	}
	if err := c.declare(ctx, cfg, proj, head, files); err != nil {
		return nil, err
	}
	return c, nil
}

// declare looks for the project's kapi.yaml at the head, for a project whose
// content a push sends. The root of the repository comes first, then the folders
// above the changed files. A kapi.yaml with the id of another project is skipped.
//
// When the first of them is not valid, a later one is used only when it has the
// id of the project. Otherwise the project is the one of the last push, in the
// folder of the kapi.yaml that is not valid.
func (c *prContent) declare(ctx context.Context, cfg bstore.ConnectorConfig, proj *platstore.Project, head *forge.RepoFiles, files []forge.PullRequestFile) error {
	stored, err := platstore.GovernanceProject(ctx, c.server.ContentStore, proj.ID, "main")
	if err != nil {
		slog.WarnContext(ctx, "pull request impact: the settings of the last push cannot be read",
			"project", proj.ID, "error", err)
	} else if stored == nil && !deliveryOnly(cfg) {
		return nil
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Filename)
		if f.PreviousFilename != "" {
			paths = append(paths, f.PreviousFilename)
		}
	}
	use := func(p *project.KapiProject, manifest string) {
		c.declared, c.formats = p, newPRFormats()
		if dir := path.Dir(manifest); dir != "." {
			c.dir = dir
		}
	}
	invalid := ""
	places := connector.ManifestsOf(paths)
	for _, manifest := range places[:min(len(places), prImpactMaxManifests)] {
		at, err := head.Find(ctx, manifest)
		if errors.Is(err, forge.ErrLink) {
			invalid = cmp.Or(invalid, manifest)
			continue
		}
		if err != nil {
			return err
		}
		if !at.Exists() {
			continue
		}
		content, err := head.Read(ctx, at)
		if err != nil {
			return fmt.Errorf("read %s: %w", manifest, err)
		}
		p, err := decodePRManifest(content)
		if err != nil {
			slog.InfoContext(ctx, "pull request impact: the kapi.yaml of the pull request cannot be used",
				"project", proj.ID, "manifest", manifest, "error", err)
			invalid = cmp.Or(invalid, manifest)
			continue
		}
		known := stored != nil && stored.ID != "" && p.ID != ""
		if known && p.ID != stored.ID || !known && invalid != "" {
			continue
		}
		use(p, manifest)
		return nil
	}
	if invalid == "" {
		return nil
	}
	c.unused = invalid
	if stored == nil {
		return nil
	}
	p, err := boundPRManifest(stored)
	if err != nil {
		slog.InfoContext(ctx, "pull request impact: the kapi.yaml of the last push cannot be used",
			"project", proj.ID, "error", err)
		return nil
	}
	use(p, invalid)
	c.lastPush = true
	return nil
}

// decodePRManifest reads the kapi.yaml of a pull request (boundPRManifest).
func decodePRManifest(content []byte) (*project.KapiProject, error) {
	p, err := project.DecodeManifest(content)
	if err != nil {
		return nil, err
	}
	return boundPRManifest(p)
}

// boundPRManifest returns the project with its paths in the source language, or
// an error when it is not within the limits on what matching a path against it
// takes.
func boundPRManifest(p *project.KapiProject) (*project.KapiProject, error) {
	p = p.AtSourceLanguage()
	left := prManifestMaxPatterns
	count := func(pattern string) error {
		if !project.ValidPattern(pattern) {
			return fmt.Errorf("the pattern %q cannot be expanded", pattern)
		}
		alternatives, ok := project.ExpandBraces(pattern, left)
		if left -= len(alternatives); !ok || left < 0 {
			return fmt.Errorf("it has more than %d patterns", prManifestMaxPatterns)
		}
		return nil
	}
	for _, pattern := range p.Defaults.Exclude {
		if err := count(pattern); err != nil {
			return nil, err
		}
	}
	for _, it := range p.IterateContent() {
		if err := count(it.Item.Path); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// place reports what a changed file is to the project, and false for one that is
// no content of it.
func (c *prContent) place(f forge.PullRequestFile) (prPlace, bool) {
	if c.declared != nil {
		return c.declaredPlace(f)
	}
	p := f.Filename
	item := c.byName[cmp.Or(f.PreviousFilename, p)]
	if item == nil {
		item = c.byName[p]
	}
	pl := prPlace{item: item, name: p, head: f.Status != "removed"}
	switch {
	case packageManagerFiles[path.Base(p)]:
		return prPlace{}, false
	case item != nil:
		pl.collection = c.collectionName(item.CollectionID)
	case c.generatedFrom[p]:
		pl.needsBuild = true
	default:
		// A file without an item is new content only when it is a content file
		// in a folder that has items.
		ids := c.dirCollections[path.Dir(p)]
		if !pl.head || !forge.MatchesContentPatterns(c.patterns, p) || looksLikeTargetFile(p, c.targets) || len(ids) == 0 {
			return prPlace{}, false
		}
		if len(ids) == 1 {
			for id := range ids {
				pl.collection = c.collectionName(id)
			}
		}
	}
	return pl, true
}

// declaredPlace is place by the kapi.yaml at the head. A file is content when an
// item claims its values. One an item claims at its earlier path alone leaves
// the content, as a deleted one does.
func (c *prContent) declaredPlace(f forge.PullRequestFile) (prPlace, bool) {
	name, in := c.inProject(f.Filename)
	before, wasIn := name, in
	if f.PreviousFilename != "" {
		before, wasIn = c.inProject(f.PreviousFilename)
	}
	if in && c.generatedFrom[name] && c.byName[name] == nil {
		return prPlace{needsBuild: true, name: name}, true
	}
	claim, collection, claimed := c.claim(name, in)
	_, earlier, wasClaimed := c.claim(before, wasIn)
	if !claimed && !wasClaimed {
		return prPlace{}, false
	}
	pl := prPlace{name: name, claim: claim, head: claimed && f.Status != "removed", collection: cmp.Or(collection, earlier)}
	if wasIn {
		pl.item = c.byName[before]
	}
	if pl.item == nil && in {
		pl.item = c.byName[name]
	}
	if pl.item != nil {
		pl.collection = c.collectionName(pl.item.CollectionID)
		return pl, true
	}
	return pl, pl.head && !looksLikeTargetFile(name, c.targets)
}

// inProject returns the path in the project of the file at p in the repository,
// and false for a file outside the project's folder.
func (c *prContent) inProject(p string) (string, bool) {
	if c.dir == "" {
		return p, true
	}
	return strings.CutPrefix(p, c.dir+"/")
}

// claim returns the item of the kapi.yaml that claims the values of the file at
// name, and the name of its collection.
func (c *prContent) claim(name string, in bool) (*project.ContentItem, string, bool) {
	if !in {
		return nil, "", false
	}
	_, err := c.formats.Detect(name, registry.DetectOptions{ExtensionOnly: true})
	item, i, ok := c.declared.ContentItemForPath(name, err != nil)
	if !ok {
		return nil, "", false
	}
	return &item, c.declared.Collections[i].Name, true
}

// read returns the blocks of a file from its bytes. Without a kapi.yaml the file
// is read as the connection's sync reads it. With one it is read as a push reads
// it: with the format its item declares, or the one its name and content show,
// and with the settings of the project and of the item. It returns errNoPRReader
// for a format the server has no reader for.
func (c *prContent) read(ctx context.Context, pl prPlace, raw []byte) ([]*model.Block, error) {
	if pl.claim == nil {
		blocks, err := c.server.readPRFile(ctx, pl.name, raw)
		if err != nil {
			return nil, errors.Join(errNoPRReader, err)
		}
		return blocks, nil
	}
	dir, at, err := prScratchFile(pl.name, raw)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	pc := project.NewProjectContext(c.declared, filepath.Join(dir, project.RecipeFileName))
	format := ""
	if pl.claim.Format != nil {
		format = project.ResolveFormat(pl.claim.Format.Name)
	}
	if format == "" {
		format = pc.DetectFormat(c.formats, at)
		// The item has the name of the format the push read the file with. A
		// name that is not built in is the format of a plugin.
		if pl.item != nil && pl.item.Format != "" && !c.formats.HasReader(registry.FormatID(pl.item.Format)) {
			return nil, errNoPRReader
		}
	}
	if !c.formats.HasReader(registry.FormatID(format)) {
		return nil, errNoPRReader
	}
	settings := pc.FormatConfigFor(format, pl.claim)
	text, err := yaml.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("the settings of %s: %w", format, err)
	}
	if len(text) > prManifestMaxSettings {
		return nil, fmt.Errorf("the settings of %s are larger than %d bytes", format, prManifestMaxSettings)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var blocks []*model.Block
	if caught := panics.Catch(func() {
		blocks, _, err = project.ReadSourceBlocks(ctx, c.formats, dir, format, at, "", "", settings)
	}); caught != nil {
		return nil, caught
	}
	return blocks, err
}

// readPRFile extracts a file's blocks with the reader a forge ingest uses:
// the file connector over a scratch directory with the one file in it.
func (s *Server) readPRFile(ctx context.Context, rel string, raw []byte) ([]*model.Block, error) {
	dir, _, err := prScratchFile(rel, raw)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	fc, err := connector.NewFileConnector(s.FormatRegistry, map[string]string{"path": dir})
	if err != nil {
		return nil, err
	}
	items, err := fc.Fetch(ctx, platconn.FetchOptions{Paths: []string{rel}})
	if err != nil {
		return nil, err
	}
	var blocks []*model.Block
	for _, it := range items {
		blocks = append(blocks, it.Blocks...)
	}
	return blocks, nil
}

// prScratchFile writes a file at its path in a new directory, which the caller
// removes, and returns the directory and the file's place in it.
func prScratchFile(rel string, raw []byte) (dir, at string, err error) {
	if clean := path.Clean("/" + rel)[1:]; clean == "" || clean != rel {
		return "", "", fmt.Errorf("unsafe path %q", rel)
	}
	if dir, err = os.MkdirTemp("", "bowrain-pr-impact-"); err != nil {
		return "", "", err
	}
	at = filepath.Join(dir, filepath.FromSlash(rel))
	if err = os.MkdirAll(filepath.Dir(at), 0o700); err == nil {
		err = os.WriteFile(at, raw, 0o600)
	}
	if err != nil {
		os.RemoveAll(dir)
		return "", "", err
	}
	return dir, at, nil
}

// looksLikeTargetFile reports whether a path names one of the project's
// target languages as a file name or directory, such as locales/fr.json or
// docs/fr/intro.md. The texts of such a file are translations.
func looksLikeTargetFile(p string, targets map[string]bool) bool {
	for seg := range strings.SplitSeq(strings.ToLower(p), "/") {
		stem := strings.TrimSuffix(seg, path.Ext(seg))
		if targets[seg] || targets[stem] {
			return true
		}
	}
	return false
}

// packageManagerFiles are the files a package manager reads or writes. Their
// values are names, versions and commands, so a report that uses no kapi.yaml
// counts none of them as content.
var packageManagerFiles = map[string]bool{
	"package.json": true, "package-lock.json": true, "npm-shrinkwrap.json": true,
	"pnpm-lock.yaml": true, "pnpm-workspace.yaml": true, "yarn.lock": true, ".yarnrc.yml": true,
	"bun.lock": true, "deno.json": true, "deno.lock": true, "jsr.json": true, "bower.json": true, "lerna.json": true,
	"composer.json": true, "composer.lock": true, "packages.lock.json": true, "project.assets.json": true,
	"pubspec.yaml": true, "pubspec.lock": true, "Package.resolved": true, "Podfile.lock": true,
	"Cargo.toml": true, "Cargo.lock": true, "go.mod": true, "go.sum": true, "Gemfile.lock": true,
	"pyproject.toml": true, "Pipfile.lock": true, "poetry.lock": true, "uv.lock": true,
	"environment.yml": true, "conda-lock.yml": true, "gradle.properties": true, "gradle-wrapper.properties": true,
}
