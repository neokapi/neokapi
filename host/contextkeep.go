package host

import (
	"path/filepath"
	"sync"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
)

// keptProject is a project whose context files say `translate` for some
// content, with the map from each target file to its source, so a read of a
// translation finds the facts stated for the source it translates.
type keptProject struct {
	proj *project.KapiProject
	root string

	once    sync.Once
	sources map[string]string // absolute target path → source, project-relative
}

// newKeptProject returns the keptProject for proj at root, nil when no
// context file of proj says `translate`, so a project without one pays
// nothing.
func newKeptProject(proj *project.KapiProject, root string) *keptProject {
	if proj == nil || root == "" || !setsTranslate(proj) {
		return nil
	}
	return &keptProject{proj: proj, root: root}
}

// setsTranslate reports whether any context file of proj says `translate`.
func setsTranslate(proj *project.KapiProject) bool {
	for _, cf := range proj.ContextFiles {
		if cf.Translate != nil {
			return true
		}
		for _, e := range cf.Blocks {
			if e.Translate != nil {
				return true
			}
		}
	}
	return false
}

// sourceRel returns the project-relative path whose context files describe
// the file at path: its source when path is a target file the recipe
// writes, else path itself.
func (k *keptProject) sourceRel(path string) (string, bool) {
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(k.root, abs)
	}
	abs = filepath.Clean(abs)
	k.once.Do(func() {
		k.sources = map[string]string{}
		pctx := project.NewProjectContext(k.proj, filepath.Join(k.root, "x.kapi"))
		resolved, err := pctx.ResolveContent(registry.NewFormatRegistry())
		if err != nil {
			return
		}
		for _, rf := range resolved {
			if rf.Item == nil || rf.Item.Target == "" {
				continue
			}
			for _, loc := range rf.Item.ResolvedTargetLanguages(nil, k.proj.Defaults) {
				t := expandTargetTemplate(rf.Item.Path, rf.Item.Base, rf.Item.Target, rf.Relative, string(loc), k.root, k.proj.Defaults.LocaleFormat)
				if t == "" {
					continue
				}
				if ta, err := filepath.Abs(t); err == nil {
					k.sources[filepath.Clean(ta)] = filepath.ToSlash(rf.Relative)
				}
			}
		}
	})
	if src, ok := k.sources[abs]; ok {
		return src, true
	}
	return projectRelPath(k.root, abs)
}

// keep marks b not translatable when the context files say `translate:
// false` for it (project.KeepAsWritten).
func (k *keptProject) keep(path string, b *model.Block) {
	if rel, ok := k.sourceRel(path); ok {
		k.proj.KeepAsWritten(rel, b)
	}
}

// translates reports whether the context files leave b, read from path, to
// be translated.
func (k *keptProject) translates(path string, b *model.Block) bool {
	rel, ok := k.sourceRel(path)
	return !ok || k.proj.Translates(rel, constraint.BlockOf(b))
}

// thenBlockHook runs first, then second, on each block; either may be nil.
func thenBlockHook(first, second func(string, *model.Block)) func(string, *model.Block) {
	switch {
	case first == nil:
		return second
	case second == nil:
		return first
	}
	return func(p string, b *model.Block) {
		first(p, b)
		second(p, b)
	}
}

// keepAsWrittenHook is the flow read hook (flow.FileRunnerConfig's
// SeedBlockState) that marks the blocks the context files keep as written,
// nil when none does.
func keepAsWrittenHook(proj *project.KapiProject, root string) func(string, *model.Block) {
	if k := newKeptProject(proj, root); k != nil {
		return k.keep
	}
	return nil
}

// keepAsWrittenIn is keepAsWrittenHook for the project at root, nil outside
// a project.
func (a *App) keepAsWrittenIn(root string) func(string, *model.Block) {
	if k := a.keptProject(root); k != nil {
		return k.keep
	}
	return nil
}

// keepAsWritten marks, in blocks read from path, the blocks the context files
// of the project at root keep as written. The read paths that measure a file
// (status, coverage, check, convergence) read through here, so they count
// such a block the way a flow's translate step treats it: as text that is not
// owed a translation.
func (a *App) keepAsWritten(root, path string, blocks []*model.Block) {
	if root == "" || len(blocks) == 0 {
		return
	}
	k := a.keptProject(root)
	if k == nil {
		return
	}
	for _, b := range blocks {
		k.keep(path, b)
	}
}

// keptProject returns the keptProject of the recipe at root: the run's own
// project when it is at root, else the recipe loaded once per command
// (keptRecipes). nil when the recipe does not load or says no `translate`.
func (a *App) keptProject(root string) *keptProject {
	if root == "" {
		return nil
	}
	if v, ok := a.keptRecipes.Load(root); ok {
		k, _ := v.(*keptProject)
		return k
	}
	var proj *project.KapiProject
	if pc := a.ProjectContext; pc != nil && pc.Project != nil && filepath.Clean(pc.ProjectDir) == filepath.Clean(root) {
		proj = pc.Project
	} else if p, err := project.Load(filepath.Join(root, project.RecipeFileName)); err == nil {
		proj = p
	}
	k := newKeptProject(proj, root)
	a.keptRecipes.Store(root, k)
	return k
}
