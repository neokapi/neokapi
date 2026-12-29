package host

import (
	"cmp"
	"context"
	"fmt"
	"slices"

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
// a merge leaves as it is (reviewedDocument.writtenOrApproved). recipe is the
// manifest of the project at root, ref is the document's path in it, and the
// result has the texts by their key in the change service (change.BlockKey). A
// project with no store has no record of either.
func (a *App) writtenOrApproved(ctx context.Context, root, recipe, ref string, locale model.LocaleID) (map[string]settledWording, error) {
	blocks, over, _, err := a.translatedDocument(ctx, root, recipe, ref, model.EditionKey{Locale: locale})
	if err != nil {
		return nil, fmt.Errorf("read the %s translation of %s: %w", locale, ref, err)
	}
	return a.settledAmong(ctx, root, ref, locale, blocks, over)
}

// settledInFile is writtenOrApproved for the translations that the file has, and
// none of those in the workspace home.
func (a *App) settledInFile(ctx context.Context, root, recipe, ref string, locale model.LocaleID) (map[string]settledWording, error) {
	blocks, _, over, err := a.translationInFile(ctx, root, recipe, ref, model.EditionKey{Locale: locale})
	if err != nil {
		return nil, fmt.Errorf("read the %s translation of %s: %w", locale, ref, err)
	}
	return a.settledAmong(ctx, root, ref, locale, blocks, over)
}

// settledAmong finds the settled texts among blocks, the document ref with its
// translations into locale.
func (a *App) settledAmong(ctx context.Context, root, ref string, locale model.LocaleID, blocks []*model.Block, over Overlaid) (map[string]settledWording, error) {
	db, err := a.openExistingProjectDB(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("open the records of the project: %w", err)
	}
	if db == nil || len(blocks) == 0 {
		return nil, nil
	}
	doc, err := a.reviewedDocumentAt(ctx, root, db.Work(), a.documentIndexOrEmpty(ctx, root).Key(ref), ref, blocks, string(locale))
	if err != nil {
		return nil, fmt.Errorf("read the decisions on the %s translation of %s: %w", locale, ref, err)
	}
	doc.guessed = over.Guessed
	out := map[string]settledWording{}
	for _, b := range blocks {
		if w, ok := doc.writtenOrApproved(b); ok && b.Translatable {
			out[change.BlockKey(b)] = w
		}
	}
	return out, doc.index.loop.readError()
}

// writtenOrApproved reports whether the block's translation is approved for the
// original the block has now, or is an edit that nobody rejected since. It makes
// no difference who approved or edited it, a person or an agent, and which
// original an edit was made for. The draft of a run is no edit.
func (d *reviewedDocument) writtenOrApproved(b *model.Block) (settledWording, bool) {
	if e, _, applies := d.grade(b); applies {
		return settledWording{approval: cmp.Or(e.at, approvalWithoutTime)}, e.status == model.TargetStatusEstablished
	}
	return settledWording{}, d.leftForPerson(b) || d.edited(b)
}

// edited reports whether the block's translation is an edit that a run and a
// merge leave in the file. An outdated edit is one too (leftForPerson).
//
// An edit made outside kapi has no original on record. Where the original
// changed since the change before the edit, nothing on record shows which of the
// two came first. The edit counts all the same, because a draft in its place
// would lose what somebody wrote. It does not count where the edit can be of
// another text (guessed, ofAnotherText). After a rejection of this wording for an
// earlier original, it counts once somebody put it back.
//
// A file can have a copy of the original where a translation is missing. A copy
// of an earlier original does not count. Once a change translated the copy, `git
// checkout` or another checkout of the project can bring it back. The translation
// is then missing again, and nobody edited the text.
func (d *reviewedDocument) edited(b *model.Block) bool {
	read := d.reading(b)
	row, ok := d.write(b)
	if !ok || read.Revision == model.AbsentRevision {
		return false
	}
	other, basis, _ := d.grade(b)
	rejected := other.decided && other.status == model.TargetStatusDraft && basis == basisStale && other.blessesTarget(read)
	copied := state.SourceHash(b.TargetText(model.LocaleID(d.locale)))
	own, edition := blockKey(b), localeEdition(d.locale)
	// translation reports whether the wording is a translation of this text: it
	// is no copy of the original beside it at the change r, and that original can
	// have been the one of this text.
	translation := func(r history.Row) bool {
		return hadOriginal(r, read) || (r.ContentHash != copied && !d.guessed[b] && !d.ofAnotherText(b, r))
	}
	// after reports whether an edit that came after the change r counts.
	after := func(r history.Row) bool {
		return translation(r) && (!rejected || state.UpdatedBefore(other.at, writtenAt(r)))
	}

	changes, renamed := d.index.loop.touching(d.scope, edition, read.Revision), d.renamed(b)
	ofText := func(r history.Row) bool { return r.Block == row.Block || r.Block == own || renamed }
	// The changes are oldest first.
	translated := slices.IndexFunc(changes, func(r history.Row) bool {
		return ofText(r) && r.Before == read.Revision && r.After != read.Revision && r.ContentHash == copied
	})
	// Somebody put the wording there outside kapi, after the latest change.
	last, found := d.index.loop.last(d.scope, own, edition)
	outside := found && last.After != read.Revision && after(last) && translated < 0
	// A later write can leave the same wording, as a merge does that delivers
	// an edit made in the workspace. It can also be of another text with the same
	// original, where a run copied the edit, so the changes on record for this
	// text count as well.
	recorded := false
	for i, r := range changes {
		if r.After != read.Revision || !ofText(r) {
			continue
		}
		recorded = true
		if !isEdit(r) {
			continue
		}
		if outside || (r.Basis != "" && read.HoldsBasis(r.Basis)) {
			return true
		}
		if translated >= 0 && translated < i {
			continue
		}
		if before, ok := d.replacedBy(r); ok && r.Basis == "" && translation(r) && after(before) {
			return true
		}
	}
	return !recorded && outside
}

// replacedBy is the change that left the translation that r replaced.
func (d *reviewedDocument) replacedBy(r history.Row) (history.Row, bool) {
	// The changes are oldest first.
	for _, before := range slices.Backward(d.index.loop.touching(d.scope, r.Edition, r.Before)) {
		if before.After == r.Before && before.Block == r.Block && before.Op < r.Op {
			return before, true
		}
	}
	return history.Row{}, false
}

// hadOriginal reports whether the original of read was beside the translation at
// the change r.
func hadOriginal(r history.Row, read state.Reading) bool {
	return (r.Basis != "" && read.HoldsBasis(r.Basis)) || (r.ContentHash != "" && r.ContentHash == read.ContentHash)
}
