package host

import (
	"context"
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rootpath"
)

// FileTranslations reads the translations a project's files hold beside its
// source documents, for a caller that sends them elsewhere. It covers the
// formats that keep each language in a file of its own. A file that holds the
// source too gives its translations with its blocks.
type FileTranslations struct {
	app    *App
	source model.LocaleID
	// units are the translated files that exist, by source document.
	units    map[string][]recordUnit
	reviewed reviewedIndex
}

// FileTranslation is one translation a file holds.
type FileTranslation struct {
	// Unit is the key the project's records name the text by.
	Unit    string
	Locale  model.LocaleID
	Edition model.Edition
	// Path is the file, relative to the project's root.
	Path string
}

// FileTranslationsLeft names the files with translations that were left out.
type FileTranslationsLeft struct {
	// Unpaired are the files with a translation that only its place pairs
	// with a text (Overlaid.Guessed).
	Unpaired []string
	// Unreadable are the files that could not be read back.
	Unreadable []string
}

// FileTranslations finds the translated files of the project whose recipe is
// at recipe, at the places a run writes them to.
func (a *App) FileTranslations(ctx context.Context, proj *project.KapiProject, recipe, root string) (*FileTranslations, error) {
	a.InitRegistries()
	units, err := recordUnits(ctx, a, proj, project.NewProjectContext(proj, recipe), root)
	if err != nil {
		return nil, err
	}
	f := &FileTranslations{
		app: a, source: model.LocaleID(ResolveSourceLocale("", proj.Defaults.SourceLanguage)),
		units: map[string][]recordUnit{},
	}
	for _, u := range units {
		if samePath(u.sourcePath, u.targetPath) {
			continue
		}
		if _, err := rootpath.CheckRegular(root, u.targetPath); err != nil {
			continue // no translation yet, or a file that isn't the project's
		}
		f.units[u.sourceRel] = append(f.units[u.sourceRel], u)
	}
	if len(f.units) == 0 {
		return f, nil
	}
	if f.reviewed, err = a.loadReviewedCorrections(ctx, proj, root); err != nil {
		return nil, fmt.Errorf("read the project's decisions: %w", err)
	}
	f.reviewed.source = f.source
	return f, nil
}

// Languages are the languages doc has a translated file in.
func (f *FileTranslations) Languages(doc string) []model.LocaleID {
	var out []model.LocaleID
	for _, u := range f.units[doc] {
		out = append(out, u.locale)
	}
	return out
}

// Read returns the translations doc's files hold of the units asked for in each
// language. It leaves out what nobody translated: a text the file holds in the
// source language, unless a person approved it so. It leaves out a wording a
// reviewer rejected, which waits for another one. It adds the files it could not
// use to left.
func (f *FileTranslations) Read(ctx context.Context, doc string, asked map[model.LocaleID]map[string]bool, left *FileTranslationsLeft) ([]FileTranslation, error) {
	var out []FileTranslation
	var texts []*model.Block
	for _, u := range f.units[doc] {
		if len(asked[u.locale]) == 0 {
			continue
		}
		if texts == nil {
			var err error
			if texts, err = f.app.recordSource(ctx, u, f.source, ""); err != nil {
				return nil, err
			}
		}
		over, err := f.app.pairRecordTarget(ctx, u, f.source, texts)
		if err != nil {
			left.Unreadable = append(left.Unreadable, u.targetRel)
			continue
		}
		recorded := f.reviewed.document(u.scope, texts, string(u.locale))
		for _, b := range texts {
			unit := blockKey(b)
			if !asked[u.locale][unit] {
				continue
			}
			e, _, applies := recorded.grade(b)
			if applies && e.status == model.TargetStatusDraft && e.blessesTarget(recorded.reading(b)) {
				continue
			}
			if _, _, keep := recordRuns(b, u.locale, approvesTarget(e, applies)); !keep {
				continue
			}
			if over.Guessed[b] {
				if !slices.Contains(left.Unpaired, u.targetRel) {
					left.Unpaired = append(left.Unpaired, u.targetRel)
				}
				continue
			}
			edition, _ := b.TargetEdition(u.locale)
			out = append(out, FileTranslation{Unit: unit, Locale: u.locale, Edition: edition, Path: u.targetRel})
		}
	}
	return out, nil
}
