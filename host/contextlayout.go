package host

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"

	"github.com/neokapi/neokapi/terms/termtypes"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/memory/kmb"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/ktb"
)

// The `.kapi/` context layout: the terms bundle, the content-memory bundles,
// the voice profiles and the decision record.
//
// A project's context lives in the user's workspace and is read from there.
// These files are what a person authors beside it: `kapi store import` reads
// them into operations, and nothing else opens one. The addresses are here so
// a read path has no way to reach them.

// MetaVoiceBindings is the store-metadata key holding where each voice profile
// in the store is authored: a JSON object of project-relative slash path to
// profile id.
//
// The store keys profiles by id while a layout keys them by path, and this map
// ties the two together so a second import of one file keeps the id the first
// chose. It is written directly on the machine that ran the import, never as an
// operation, so a pull or a transfer file carries the store without it and no
// resolution reads it.
const MetaVoiceBindings = "context.voiceBindings"

// contextSource is one context file in a `.kapi/` layout.
type contextSource struct {
	// path is absolute; rel is the project-relative slash form, which names
	// the file in a report and keys the id its voice profile was stored under
	// (MetaVoiceBindings).
	path string
	rel  string
	kind contextSourceKind
	// profile names the profile a file under `.kapi/profiles/<name>/` belongs
	// to. The word rules it carries hold only where that profile governs.
	profile string
}

type contextSourceKind int

const (
	sourceKindTerms contextSourceKind = iota
	sourceKindMemory
	sourceKindVoice
)

// readContextSource reads one file through the importer its kind calls for,
// returning the number of concepts or entries it carried.
//
// Everything one file carries is written as one batch through the projector,
// so the log holds the file's content as one operation per store it reaches.
//
// cause is the id of the import operation that records the read, when one
// does: each write names it (projector.Origin.Cause).
func (a *App) readContextSource(ctx context.Context, db *projectdb.DB, writer *projector.Projector, root string, src contextSource, cause string) (int, error) {
	batch := writer.With(projector.Origin{By: "import", Source: src.rel, Cause: cause}).Batch()
	n, err := a.readContextSourceInto(ctx, db, batch, root, src)
	if err != nil {
		return 0, err
	}
	if err := batch.Commit(ctx); err != nil {
		return 0, fmt.Errorf("read %s: %w", src.rel, err)
	}
	return n, nil
}

// readContextSourceInto reads one file into a batch of writes.
func (a *App) readContextSourceInto(ctx context.Context, db *projectdb.DB, batch *projector.Batch, root string, src contextSource) (int, error) {
	switch src.kind {
	case sourceKindTerms:
		if batch.Terms() == nil {
			return 0, fmt.Errorf("read terms: %w", projectdb.ErrNoStore)
		}
		tb := scopedTerms(batch.Terms(), src.profile)
		f, err := rootpath.OpenRegular(root, src.path)
		if err != nil {
			return 0, fmt.Errorf("open terms source: %w", err)
		}
		defer f.Close()
		n, err := ImportKTBFile(ctx, tb, f)
		if err != nil {
			return 0, fmt.Errorf("read terms %s: %w", src.rel, err)
		}
		return n, nil
	case sourceKindMemory:
		n, err := a.compileMemoryBundle(ctx, db, memoryWriterOf(batch.Memory()), root, src.path)
		if err != nil {
			return 0, fmt.Errorf("read content memory %s: %w", src.rel, err)
		}
		return n, nil
	case sourceKindVoice:
		var store coreprofile.Store
		if v := batch.Voice(); v != nil {
			store = v
		}
		var tb terms.Terminology
		if t := batch.Terms(); t != nil {
			tb = scopedTerms(t, src.profile)
		}
		words, err := a.compileVoiceSource(ctx, db, store, tb, batch.WroteLast, root, src)
		if err != nil {
			return 0, fmt.Errorf("read voice profile %s: %w", src.rel, err)
		}
		return words, nil
	}
	return 0, fmt.Errorf("read context source %s: unknown kind", src.rel)
}

// storeHolds reports whether this build's store carries the subsystem a source
// reads into.
func storeHolds(db *projectdb.DB, kind contextSourceKind) bool {
	switch kind {
	case sourceKindTerms:
		return db.Terms() != nil
	case sourceKindMemory:
		return db.Memory() != nil
	case sourceKindVoice:
		return db.Voice() != nil
	}
	return false
}

// committedContextSources lists the context files a `.kapi/` layout holds, in a
// stable order (terms, then memory bundles by path, then voice profiles by
// path) so two passes over one tree do the same work in the same sequence. A
// conventional place with no file in it is left out rather than reported.
//
// Each kind is listed where the layout keeps it: the terms bundle and the voice
// profile at the top of the layout, the content-memory bundles under
// `memory/`, and a profile's own terms and voice under `profiles/<name>/`. A
// recipe names none of these files: it binds a voice and terms by name, and the
// layout is found by where it sits.
//
// The layout's files are repository content, so each is found through the
// layout's root: a file or directory that is a link out of it is refused.
func committedContextSources(layout project.Layout) ([]contextSource, error) {
	export := layout.Export()
	var out []contextSource
	seen := map[string]bool{}

	add := func(path string, kind contextSourceKind, profile string) error {
		abs := resolveUnder(layout.Root, path)
		if seen[abs] {
			return nil
		}
		info, err := statIn(layout.Root, abs)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("stat context source %s: %w", relSlash(layout.Root, abs), err)
		}
		if info.IsDir() {
			return nil
		}
		seen[abs] = true
		out = append(out, contextSource{path: abs, rel: relSlash(layout.Root, abs), kind: kind, profile: profile})
		return nil
	}

	if err := add(filepath.Join(layout.StateDir, ktb.ConventionalName), sourceKindTerms, ""); err != nil {
		return nil, err
	}
	for _, name := range profileDirNames(layout.Root, export) {
		if err := add(filepath.Join(export.ProfileDir(name), ktb.ConventionalName), sourceKindTerms, name); err != nil {
			return nil, err
		}
	}

	memoryPaths, err := bundlePathsIn(layout.Root, export.MemoryDir())
	if err != nil {
		return nil, err
	}
	for _, p := range memoryPaths {
		if err := add(p, sourceKindMemory, ""); err != nil {
			return nil, err
		}
	}

	if err := add(filepath.Join(layout.StateDir, VoiceConventionalName), sourceKindVoice, ""); err != nil {
		return nil, err
	}
	for _, name := range profileDirNames(layout.Root, export) {
		if err := add(filepath.Join(export.ProfileDir(name), VoiceConventionalName), sourceKindVoice, name); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// bundlePathsIn lists the content-memory bundles in dir, through root, sorted.
// A missing directory holds no bundles, which is not an error.
func bundlePathsIn(root, dir string) ([]string, error) {
	entries, err := readDirIn(root, dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read content-memory bundles: %w", err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !kmb.IsBundlePath(e.Name()) {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	sort.Strings(out)
	return out, nil
}

// profileDirNames lists the per-profile directories a layout holds, through
// root, in name order. A layout with none yields none, and a link is no
// profile directory.
func profileDirNames(root string, export project.ExportLayout) []string {
	entries, err := readDirIn(root, export.ProfilesDir())
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

// recordShardsIn lists the decision-record shards in dir, sorted. A missing
// directory holds none, which is not an error. dir is a layout's
// UnitStateDir, <root>/.kapi/state, and is listed through that root.
func recordShardsIn(dir string) []string {
	entries, err := readDirIn(filepath.Dir(filepath.Dir(dir)), dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != state.CommittedExt {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	sort.Strings(out)
	return out
}

// relSlash renders path relative to root in slash form, falling back to the
// base name when the two share no prefix (a bound source outside the project).
func relSlash(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.Base(path)
	}
	return filepath.ToSlash(rel)
}

// projectStoreExists reports whether the project already has a store. It asks
// rather than opens, because opening creates one, and a dry run depends on
// that distinction. path is the recipe or the directory holding it: LayoutFor
// resolves either, so a caller with a project root asks the same question.
func projectStoreExists(path string) bool {
	layout, err := project.LayoutFor(path)
	if err != nil {
		return false
	}
	held, _ := storage.Exists(layout.StorePath())
	return held
}

// profileTerms scopes every concept written through it to one profile, so the
// word rules a profile's own voice or terms file carries hold only where that
// profile governs.
type profileTerms struct {
	terms.Terminology
	profile string
}

func (p profileTerms) AddConcept(ctx context.Context, c termtypes.Concept) error {
	c.ScopeToProfile(p.profile)
	return p.Terminology.AddConcept(ctx, c)
}

// scopedTerms is tb, scoping what is written through it to profile when one is
// named.
func scopedTerms(tb terms.Terminology, profile string) terms.Terminology {
	if profile == "" {
		return tb
	}
	return profileTerms{Terminology: tb, profile: profile}
}
