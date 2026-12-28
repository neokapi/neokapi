package host

import (
	"context"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
)

// A merge from the project store writes the drafts of earlier runs. A draft
// stays in the store after a person has put other wording in the file or
// approved the wording there, so the merge leaves such a text as it is.

// personalTexts finds the texts of a document whose translation into locale a
// person wrote or approved for the original as it is now
// (reviewedDocument.byPerson). ref is the document's path in the project at
// root, and the result has the texts by their key in the change service
// (change.BlockKey). A project with no store has no record of either.
func (a *App) personalTexts(ctx context.Context, root, ref string, locale model.LocaleID) (map[string]bool, error) {
	db := a.existingProjectDB(ctx, root)
	if db == nil {
		return nil, nil
	}
	blocks, ok := a.translatedBlocks(ctx, root, ref, model.EditionKey{Locale: locale})
	if !ok {
		return nil, fmt.Errorf("read the %s translation of %s", locale, ref)
	}
	doc, err := a.reviewedDocumentAt(ctx, root, db.Work(), a.documentIndexOrEmpty(ctx, root).Key(ref), ref, blocks, string(locale))
	if err != nil {
		return nil, fmt.Errorf("read the decisions on the %s translation of %s: %w", locale, ref, err)
	}
	out := map[string]bool{}
	for _, b := range blocks {
		if b.Translatable && doc.byPerson(b) {
			out[change.BlockKey(b)] = true
		}
	}
	return out, nil
}

// byPerson reports whether a person approved the block's translation for the
// original the block has now, or wrote it for that original and has not
// rejected it since. An approval by an AI model is not a person's.
func (d *reviewedDocument) byPerson(b *model.Block) bool {
	if e, _, applies := d.grade(b); applies && !strings.HasPrefix(e.by, state.AIIdentityPrefix) {
		return e.status == model.TargetStatusEstablished
	}
	read := d.reading(b)
	row, ok := d.write(b)
	if !ok || read.Revision == model.AbsentRevision || row.After != read.Revision {
		return false
	}
	// A later write can leave the same wording, as a merge does that delivers
	// what a person wrote in the workspace.
	for _, r := range d.index.loop.touching(d.scope, localeEdition(d.locale), read.Revision) {
		if r.After == read.Revision && r.Block == row.Block && writtenByPersonFor(r, read) {
			return true
		}
	}
	return false
}

// writtenByPersonFor reports whether r is a person's write of a translation for
// the original that read has. An edit made outside kapi counts as a person's.
// Its record names no original, so the original beside it when kapi first read
// the edit is compared.
func writtenByPersonFor(r history.Row, read state.Reading) bool {
	if r.Actor != string(change.ActorPerson) && r.Actor != history.ActorExternal {
		return false
	}
	if r.Basis != "" {
		return read.HoldsBasis(r.Basis)
	}
	return r.ContentHash == "" || r.ContentHash == read.ContentHash
}
