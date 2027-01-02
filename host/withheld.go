package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/core/workhome"
)

// Where a translation is while its language is withheld.
//
// A ship gate can withhold a language whose file exists. What a run makes for it
// is in the workspace home until its delivery. The place of each
// translation (fileTranslations.atWorkspace) is:
//
//   - The file, when it has a translation that no record marks as outdated.
//   - The workspace home, when the file has none, or a rejected or outdated one
//     that the one there replaces. A tool's draft replaces somebody's wording
//     only where a person asked for it (draftStamp.Replaces).
//
// Readers join the two places (joinWorkspace). A change goes to the translation's
// place (besideFile).

// fileTranslations is a document with the translations its file into one language
// has, and with the project's records of them.
type fileTranslations struct {
	app      *App
	ctx      context.Context
	file     TranslatedFile
	recorded *reviewedDocument
	blocks   []*model.Block
	// original is the rule for a translation that is the text of the original,
	// read when the first block needs it (missing).
	original *identicalTargets
	err      error
}

// translationsIn reads the project's records of blocks, a document with the
// translations that file has.
func (a *App) translationsIn(ctx context.Context, file TranslatedFile, blocks []*model.Block) (*fileTranslations, error) {
	db, err := a.openExistingProjectDB(ctx, file.Root)
	if err != nil {
		return nil, fmt.Errorf("open the records of the project: %w", err)
	}
	f := &fileTranslations{app: a, ctx: ctx, file: file, blocks: blocks}
	if db == nil {
		return f, nil
	}
	ref, err := sourceRef(file)
	if err != nil {
		return nil, err
	}
	f.recorded, err = a.reviewedDocumentAt(ctx, file.Root, db.Work(), a.keptDocKeysFor(file.Root).key(ctx, ref), ref, blocks, string(file.Locale))
	if err != nil {
		return nil, fmt.Errorf("read the decisions on the %s translation of %s: %w", file.Locale, ref, err)
	}
	return f, nil
}

// sourceRef is the path of the document that file translates, in the project.
func sourceRef(file TranslatedFile) (string, error) {
	ref, err := filepath.Rel(file.Root, file.Source)
	if err != nil {
		return "", fmt.Errorf("find %s in the project: %w", file.Source, err)
	}
	return filepath.ToSlash(ref), nil
}

// missing reports whether the file has no translation of b. A file written from
// the document has the text of the original there (identicalTargets).
func (f *fileTranslations) missing(b *model.Block) bool {
	if !model.RunsHaveContent(b.TargetRuns(f.file.Locale)) {
		return true
	}
	source := model.LocaleID(f.app.SourceLocale())
	if f.recorded == nil || (!coretools.TargetKeepsSource(b.SourceRuns(), b.TargetRuns(f.file.Locale)) && !f.recorded.copiesOriginal(b)) {
		return false
	}
	if f.original == nil && f.err == nil {
		proj, err := project.LoadWithOptions(project.LayoutAt(f.file.Root).RecipePath, project.LoadOptions{SkipRequiresCheck: true})
		if err != nil {
			f.err = err
			return false
		}
		rule := &identicalTargetRule{terms: f.app.newUnitTermRulesIn(f.ctx, proj, f.file.Root), reviewed: f.recorded.index, root: f.file.Root}
		f.original = rule.document(f.file.Source, f.blocks, string(f.file.Locale))
		f.original.recorded = f.recorded
	}
	return f.original != nil && f.original.holdsOriginal(b, source)
}

// atWorkspace reports whether the translation of b is the one the workspace home
// keeps as row, and not the one in the file.
//
// The file's translation gives way when it is rejected or outdated. A person's or
// an agent's wording in the workspace home then takes its place in any case: it
// came later, and where it is outdated too it waits for a person. A tool's draft
// does so when it was made from the present original, and when a run may replace
// the translation of the file (reviewedDocument.owed) or somebody asked for the
// draft in place of it.
func (f *fileTranslations) atWorkspace(b *model.Block, row workhome.Row) bool {
	rev := model.TargetRevision(b, f.file.Locale)
	switch {
	case row.Rev == "" || row.Rev == model.AbsentRevision || row.Rev == rev:
		return false
	case f.missing(b):
		return true
	case f.recorded == nil:
		return false
	case byWriter(row.Origin):
		return f.recorded.outdated(b) || f.recorded.owed(b)
	case row.Basis == "" || !f.recorded.reading(b).HoldsBasis(row.Basis):
		return false
	}
	return f.recorded.owed(b) || (f.recorded.leftForPerson(b) && requestedOver(row.Stamp) == rev)
}

// requestedOver is the revision of the translation that somebody asked to replace
// with the draft that stamp is of, empty for a draft nobody asked for.
func requestedOver(stamp json.RawMessage) string {
	if !bytes.Contains(stamp, []byte(`"replaces"`)) {
		return ""
	}
	var st draftStamp
	if json.Unmarshal(stamp, &st) != nil {
		return ""
	}
	return st.Replaces
}

// approved reports whether somebody approved the translation that the file has of
// b, for the present original.
func (f *fileTranslations) approved(b *model.Block) bool {
	if f.recorded == nil {
		return false
	}
	e, _, applies := f.recorded.grade(b)
	return approvesTarget(e, applies)
}

// readError is the first error of a read that an answer needed.
func (f *fileTranslations) readError() error {
	if f.err != nil {
		return fmt.Errorf("read the terms that keep the text of the original: %w", f.err)
	}
	if f.recorded == nil {
		return nil
	}
	return f.recorded.index.loop.readError()
}

// atWorkspaceOf lists, by block key, the blocks whose translation is the one the
// workspace home keeps (atWorkspace), among rows, which it keeps of the
// language of file.
func (a *App) atWorkspaceOf(ctx context.Context, file TranslatedFile, blocks []*model.Block, rows map[string]workhome.Row) (map[string]bool, error) {
	kept := false
	for _, b := range blocks {
		if _, ok := rows[change.BlockKey(b)]; ok {
			kept = true
			break
		}
	}
	if !kept {
		return nil, nil
	}
	in, err := a.translationsIn(ctx, file, blocks)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, b := range blocks {
		if row, ok := rows[change.BlockKey(b)]; ok && b.Translatable && in.atWorkspace(b, row) {
			out[change.BlockKey(b)] = true
		}
	}
	return out, in.readError()
}

// joinWorkspace puts on blocks, a document with the translations that file has,
// each translation that the workspace home has in their place. It lists those
// blocks (Overlaid.Withheld) and the translations of the file (Overlaid.InFile).
// A file of a run's draft tree has the translations of the run, so nothing
// is joined to it.
func (a *App) joinWorkspace(ctx context.Context, file TranslatedFile, blocks []*model.Block) (withheld map[*model.Block]bool, inFile map[*model.Block]model.Edition, err error) {
	if file.Root == "" || file.Locale == "" || a.inConvergeDraftTree(file.Path) {
		return nil, nil, nil
	}
	h, err := a.keptEditions(file.Root).open(ctx, false)
	if err != nil || h == nil {
		return nil, nil, err
	}
	ref, err := sourceRef(file)
	if err != nil {
		return nil, nil, err
	}
	rows, kept, err := h.Rows(ctx, ref, model.EditionKey{Locale: file.Locale})
	if err != nil {
		return nil, nil, fmt.Errorf("read the %s drafts of %s: %w", file.Locale, ref, err)
	}
	at, err := a.atWorkspaceOf(ctx, file, blocks, rows)
	if err != nil || len(at) == 0 {
		return nil, nil, err
	}
	withheld, inFile = map[*model.Block]bool{}, map[*model.Block]model.Edition{}
	edition := model.EditionKey{Locale: file.Locale}
	for _, b := range blocks {
		if key := change.BlockKey(b); at[key] {
			if was, ok := b.Edition(edition); ok && model.RunsHaveContent(was.Runs) {
				was.Runs = model.CloneRuns(was.Runs)
				inFile[b] = was
			}
			b.SetEdition(edition, kept[key])
			normalizeKeptStatus(b, file.Locale)
			withheld[b] = true
		}
	}
	return withheld, inFile, nil
}

// besideFile is the rule of the change service for an edition that is in its file
// and in the workspace home (filehome.EditionFile.Apart).
func (a *App) besideFile(file TranslatedFile) func(context.Context, []filehome.TwoPlaces) ([]bool, error) {
	return func(ctx context.Context, blocks []filehome.TwoPlaces) ([]bool, error) {
		at := make([]bool, len(blocks))
		h, err := a.keptEditions(file.Root).open(ctx, false)
		if err != nil || h == nil {
			return at, err
		}
		ref, err := sourceRef(file)
		if err != nil {
			return nil, err
		}
		rows, _, err := h.Rows(ctx, ref, model.EditionKey{Locale: file.Locale})
		if err != nil {
			return nil, fmt.Errorf("read the %s drafts of %s: %w", file.Locale, ref, err)
		}
		translated := make([]*model.Block, len(blocks))
		for i, b := range blocks {
			translated[i] = b.Block.CopyEditionSet()
			translated[i].RemoveEdition(model.Variant(file.Locale))
			if b.File != nil {
				translated[i].SetTargetRuns(file.Locale, b.File.Runs)
			}
			if b.Kept == nil {
				delete(rows, change.BlockKey(b.Block))
			}
		}
		withheld, err := a.atWorkspaceOf(ctx, file, translated, rows)
		if err != nil {
			return nil, err
		}
		for i, b := range blocks {
			at[i] = withheld[change.BlockKey(b.Block)]
		}
		return at, nil
	}
}

// draftsBeside is the part of drafts, which a run made of doc, that the workspace
// home h keeps beside the file of the translation: those whose place it is when
// the run is over (fileTranslations.atWorkspace). With held it is only those of
// the blocks that the workspace home keeps already.
//
// Each draft replaces what the run read of the block. That can be the translation
// in the file, and then the draft replaces nothing in the workspace home, or an
// earlier draft there that the file had the place of.
func (a *App) draftsBeside(ctx context.Context, h *workhome.Home, root string, doc *flowDoc, drafts []workhome.Produced, held bool) ([]workhome.Produced, error) {
	blocks, file, _, err := a.translationInFile(ctx, root, project.LayoutAt(root).RecipePath, doc.ref, doc.edition)
	if errors.Is(err, errTargetUnreadable) {
		return nil, nil // nothing shows which translations the file has
	}
	if err != nil {
		return nil, err
	}
	in, err := a.translationsIn(ctx, file, blocks)
	if err != nil {
		return nil, err
	}
	rows, _, err := h.Rows(ctx, doc.ref, doc.edition)
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]*model.Block, len(blocks))
	for _, b := range blocks {
		byKey[change.BlockKey(b)] = b
	}
	var out []workhome.Produced
	for _, d := range drafts {
		row, kept := rows[d.Block]
		b := byKey[d.Block]
		if b == nil || !b.Translatable || (held && !kept) {
			continue
		}
		if !in.atWorkspace(b, workhome.Row{Rev: model.RunsRevision(doc.edition, d.Edition.Runs), Origin: d.Edition.Origin, Basis: d.Basis, Stamp: d.Stamp}) {
			continue
		}
		switch {
		case !kept:
			d.Before = model.AbsentRevision
		case !doc.before[d.Block].kept && !byWriter(row.Origin):
			d.Before = row.Rev
		}
		out = append(out, d)
	}
	return out, in.readError()
}

// keptForFile is the part of held, what the workspace home keeps of an edition of
// the document ref, that a delivery writes to the file: the translations whose
// place is the workspace home, and the wording of a person or an agent. A draft of
// a tool is left out where the file has a current translation. The document is in
// the project at root with the manifest recipe.
func (a *App) keptForFile(ctx context.Context, root, recipe, ref string, edition model.EditionKey, held *workhome.Held) (*workhome.Held, error) {
	if held == nil {
		return nil, nil
	}
	blocks, file, _, err := a.translationInFile(ctx, root, recipe, ref, edition)
	if errors.Is(err, errTargetUnreadable) || (err == nil && len(blocks) == 0) {
		return held, nil
	}
	if err != nil {
		return nil, err
	}
	at, err := a.atWorkspaceOf(ctx, file, blocks, held.Rows)
	if err != nil {
		return nil, err
	}
	out := &workhome.Held{Token: held.Token, Rows: map[string]workhome.Row{}, Blocks: map[string]model.Edition{}}
	for key, row := range held.Rows {
		if at[key] || byWriter(row.Origin) {
			out.Rows[key], out.Blocks[key] = row, held.Blocks[key]
		}
	}
	return out, nil
}
