package host

import (
	"cmp"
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

// settledWording is wording of a file that a merge leaves as it is. A draft that
// somebody asked for afterwards replaces it (blockstore.TargetOverlay.Replaces).
type settledWording struct {
	// approval is when the wording was approved, and empty for an edit that is
	// not approved.
	approval string
}

// approvalWithoutTime is the approval of a record that has no time.
const approvalWithoutTime = "approved"

// writtenOrApproved finds the texts of a document whose translation into locale
// was edited or approved for the original as it is now
// (reviewedDocument.writtenOrApproved). recipe is the manifest of the project
// at root, ref is the document's path in it, and the result has the texts by
// their key in the change service (change.BlockKey). A project with no store
// has no record of either.
func (a *App) writtenOrApproved(ctx context.Context, root, recipe, ref string, locale model.LocaleID) (map[string]settledWording, error) {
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
	out := map[string]settledWording{}
	for _, b := range blocks {
		if w, ok := doc.writtenOrApproved(b); ok && b.Translatable {
			out[change.BlockKey(b)] = w
		}
	}
	return out, doc.index.loop.readError()
}

// writtenOrApproved reports whether the block's translation is approved for the
// original the block has now, or is an edit made for that original and not
// rejected since. It makes no difference who approved or edited it: a person or
// an agent. The draft of a run is no edit.
func (d *reviewedDocument) writtenOrApproved(b *model.Block) (settledWording, bool) {
	if e, _, applies := d.grade(b); applies {
		return settledWording{approval: cmp.Or(e.at, approvalWithoutTime)}, e.status == model.TargetStatusEstablished
	}
	return settledWording{}, d.edited(b)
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
	// an edit made in the workspace. It can also be of another text with the same
	// original, where a run copied the edit, so the changes on record for this
	// text count as well.
	own := blockKey(b)
	for _, r := range d.index.loop.touching(d.scope, localeEdition(d.locale), read.Revision) {
		if r.After == read.Revision && (r.Block == row.Block || r.Block == own) && editedFor(r, read) {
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
