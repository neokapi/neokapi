package host

import (
	"context"
	"slices"

	"github.com/neokapi/neokapi/core/model"
)

// checkCarriedTranslations holds the translations a file carries itself to the
// checks `kapi check SOURCE --target TARGET` runs (checkTranslation), one
// language at a time. An XLIFF document, a PO catalog and a TMX memory hold
// each unit's translation beside its source, so checking such a file checks
// its source (collectFileDiagnostics) and every translation in it.
//
// Only the blocks with a translation in a language are held to that language:
// a unit nobody has translated yet is pending work, never a finding. checked
// names the languages a caller checks from target files of their own
// (ComputeProjectCheck), which are not checked twice. It returns each
// translation it checked, with the findings on it.
func (a *App) checkCarriedTranslations(ctx context.Context, cmd Command, file string, blocks []*model.Block, vocab *checkTerms, opts checkRunOptions, checked map[model.LocaleID]bool) ([]ProjectCheckTarget, error) {
	locales := carriedLocales(blocks, checked)
	if len(locales) == 0 {
		return nil, nil
	}
	if opts.translations != nil {
		opts.translations.Lock()
		defer opts.translations.Unlock()
	}
	// A translation holds no comment layer, so its blocks sit at the source
	// file's own point.
	opts.comments = nil
	var out []ProjectCheckTarget
	for _, loc := range locales {
		var translated []*model.Block
		for _, b := range blocks {
			if b.Translatable && b.HasTarget(loc) {
				translated = append(translated, b)
			}
		}
		termRules, err := vocab.rulesFor(file, string(loc))
		if err != nil {
			return nil, err
		}
		found, err := a.checkTranslation(ctx, cmd, translated, file, loc, nil, termRules, opts)
		if err != nil {
			return nil, err
		}
		out = append(out, ProjectCheckTarget{Locale: string(loc), Path: file, Blocks: translated, Findings: found})
	}
	return out, nil
}

// carriedLocales lists, in a stable order, the languages the translatable
// blocks hold a translation in, leaving out the ones checked names.
func carriedLocales(blocks []*model.Block, checked map[model.LocaleID]bool) []model.LocaleID {
	seen := map[model.LocaleID]bool{}
	var out []model.LocaleID
	for _, b := range blocks {
		if b == nil || !b.Translatable {
			continue
		}
		for _, loc := range b.TargetLocales() {
			if seen[loc] || checked[model.NormalizeLocale(loc)] || !b.HasTarget(loc) {
				continue
			}
			seen[loc] = true
			out = append(out, loc)
		}
	}
	slices.Sort(out)
	return out
}
