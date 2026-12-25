package host

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
)

// RefileDecisions files every decision of the project at projectPath under the
// name its text has now, in the documents where texts took other names since
// they were decided (state.WorkStore.Refile). Each keeps the person, the time
// and what it says.
//
// Every reader finds a decision by its text whether or not it was filed again,
// so nothing depends on this having run. A run that writes calls it, which
// keeps the names in the ledger the ones the documents have: a push names each
// decision by them, and so does the committed record. It creates no store.
func (a *App) RefileDecisions(ctx context.Context, projectPath string) error {
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return err
	}
	return a.refileDecisions(ctx, proj, layout.Root)
}

func (a *App) refileDecisions(ctx context.Context, proj *project.KapiProject, root string) error {
	a.InitRegistries()
	st, err := a.OpenProjectState(withExistingStoresOnly(ctx), root)
	if errors.Is(err, errNoProjectStore) {
		return nil
	}
	if err != nil {
		return err
	}
	all, err := st.All(ctx)
	if err != nil {
		return err
	}
	type edition struct {
		scope   string
		variant model.EditionKey
	}
	records := map[edition][]state.UnitState{}
	for _, u := range all {
		e := edition{u.Scope, u.Variant}
		records[e] = append(records[e], u)
	}
	if len(records) == 0 {
		return nil
	}

	units, err := a.UnitsFromProject(proj, root, "")
	if err != nil {
		return fmt.Errorf("resolve content: %w", err)
	}
	source := ResolveSourceLocale(a.SourceLang, proj.Defaults.SourceLanguage)
	docs := a.documentIndexOrEmpty(ctx, root)
	sources := newSourceBlockCache(a, ctx)
	done := map[edition]bool{}
	for _, u := range units {
		scope := docs.Scope(root, u.SourcePath)
		for _, e := range []edition{{scope, sourceVariant(source)}, {scope, model.Variant(model.LocaleID(u.Locale))}} {
			if len(records[e]) == 0 || done[e] {
				continue
			}
			blocks, berr := sources.forUnit(u)
			if berr != nil {
				break // the run that reads the document reports it
			}
			done[e] = true
			if needs, nerr := needsFiling(ctx, st, scope, e.variant, records[e], blocks, model.LocaleID(source)); nerr != nil {
				return nerr
			} else if !needs {
				continue
			}
			var filed DocumentRecords
			if e.variant == sourceVariant(source) {
				filed, err = sourceRecords(ctx, st, scope, blocks, source)
			} else {
				both, missing, berr := a.bilingualBlocks(ctx, u)
				if berr != nil || missing {
					continue
				}
				filed, err = a.translationRecords(ctx, st, root, scope, both, e.variant.Locale)
			}
			if err != nil {
				return err
			}
			if err := filed.refile(ctx, st, relativeToRoot(root, u.SourcePath), scope, e.variant); err != nil {
				return fmt.Errorf("file the decisions on %s: %w", filepath.ToSlash(relativeToRoot(root, u.SourcePath)), err)
			}
		}
	}
	return nil
}
