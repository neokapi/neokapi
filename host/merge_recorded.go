package host

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
)

// A merge from the project store writes the drafts of earlier runs. A draft
// stays in the store after somebody has put other wording in the file or
// approved the wording there, so the merge leaves such a text as it is.

// writtenOrApproved finds the texts of a document whose translation into locale
// was edited or approved for the original as it is now
// (reviewedDocument.writtenOrApproved). recipe is the manifest of the project
// at root, ref is the document's path in it, and the result has the texts by
// their key in the change service (change.BlockKey). A project with no store
// has no record of either.
func (a *App) writtenOrApproved(ctx context.Context, root, recipe, ref string, locale model.LocaleID) (map[string]bool, error) {
	db, err := a.openExistingProjectDB(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("open the records of the project: %w", err)
	}
	if db == nil {
		return nil, nil
	}
	blocks, ok, err := a.translatedBlocks(ctx, root, recipe, ref, model.EditionKey{Locale: locale})
	if err != nil {
		return nil, fmt.Errorf("read the %s translation of %s: %w", locale, ref, err)
	}
	if !ok {
		return nil, nil
	}
	doc, err := a.reviewedDocumentAt(ctx, root, db.Work(), a.documentIndexOrEmpty(ctx, root).Key(ref), ref, blocks, string(locale))
	if err != nil {
		return nil, fmt.Errorf("read the decisions on the %s translation of %s: %w", locale, ref, err)
	}
	out := map[string]bool{}
	for _, b := range blocks {
		if b.Translatable && doc.writtenOrApproved(b) {
			out[change.BlockKey(b)] = true
		}
	}
	return out, doc.index.loop.readError()
}

// writtenOrApproved reports whether the block's translation is approved for the
// original the block has now, or is an edit made for that original and not
// rejected since. It makes no difference who approved or edited it: a person or
// an agent. The draft of a run is no edit.
func (d *reviewedDocument) writtenOrApproved(b *model.Block) bool {
	if e, _, applies := d.grade(b); applies {
		return e.status == model.TargetStatusEstablished
	}
	return d.edited(b)
}

// edited reports whether the block's translation is an edit made for the
// original the block has now.
func (d *reviewedDocument) edited(b *model.Block) bool {
	read := d.reading(b)
	row, ok := d.write(b)
	if !ok || read.Revision == model.AbsentRevision {
		return false
	}
	if row.After != read.Revision {
		return true // made outside kapi, and not read since
	}
	// A later write can leave the same wording, as a merge does that delivers
	// an edit made in the workspace.
	for _, r := range d.index.loop.touching(d.scope, localeEdition(d.locale), read.Revision) {
		if r.After == read.Revision && r.Block == row.Block && editedFor(r, read) {
			return true
		}
	}
	return false
}

// editedFor reports whether r is an edit of a translation for the original that
// read has. The record of an edit made outside kapi has no original, so the
// original beside it when kapi first read the edit is compared.
func editedFor(r history.Row, read state.Reading) bool {
	if !isEdit(r) {
		return false
	}
	if r.Basis != "" {
		return read.HoldsBasis(r.Basis)
	}
	return r.ContentHash == "" || r.ContentHash == read.ContentHash
}
