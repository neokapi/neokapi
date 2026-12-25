package host

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
)

// The basis of an undecided translation.
//
// It is the row of the block history that left the edition at the revision it
// holds now (history.Store.Wrote), and it answers only while two things hold:
//
//   - A tool wrote it from a recorded source: a flow, or a pull whose record
//     names the source this checkout held. Other wording is never re-drafted.
//   - The file holds what the flow wrote. Every branch of the checkout shares
//     the history, so that row is not always the latest.
//
// A unit with a recorded decision is graded by the decision's basis instead.

// loopWrites reads the block history of a project for the last write a flow
// made to each edition, one document at a time and once per document.
type loopWrites struct {
	app  *App
	ctx  context.Context
	root string

	once  sync.Once
	hist  *history.Store
	mu    sync.Mutex
	byDoc map[string]map[[2]string]history.Row
	byRev map[revisionOf]history.Row
	// made holds the writes of each document read, by document and edition.
	made map[[2]string]writesOf
}

// revisionOf names an edition of a block in a document at one revision.
type revisionOf struct {
	doc, block, edition, rev string
}

// newLoopWrites is the block history of the project at root. A project with
// no store has recorded nothing, and asking creates none.
func (a *App) newLoopWrites(ctx context.Context, root string) *loopWrites {
	if root == "" {
		return nil
	}
	return &loopWrites{
		app: a, ctx: context.WithoutCancel(ctx), root: root,
		byDoc: map[string]map[[2]string]history.Row{}, byRev: map[revisionOf]history.Row{},
		made: map[[2]string]writesOf{},
	}
}

// open binds the project's block history, when the project has a store.
func (w *loopWrites) open() *history.Store {
	w.once.Do(func() {
		if db := w.app.existingProjectDB(w.ctx, w.root); db != nil {
			w.hist = db.History()
		}
	})
	return w.hist
}

// recorded reports whether the block history holds any change at all.
func (w *loopWrites) recorded() bool {
	if w == nil || w.open() == nil {
		return false
	}
	empty, err := w.hist.Empty(w.ctx)
	return err == nil && !empty
}

// last returns the latest recorded change to the edition of the block in the
// document, whoever made it.
func (w *loopWrites) last(doc, block, edition string) (history.Row, bool) {
	if w == nil || w.open() == nil {
		return history.Row{}, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.latestLocked(doc, block, edition)
}

// at returns the recorded change that left the edition of the block in the
// document at revision rev (history.Store.Wrote), and when none did, the
// latest recorded change to it, whose After then names another revision. The
// latest answers without another read when it left rev itself.
func (w *loopWrites) at(doc, block, edition, rev string) (history.Row, bool) {
	if w == nil || w.open() == nil {
		return history.Row{}, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	latest, ok := w.latestLocked(doc, block, edition)
	if !ok || rev == "" || (latest.After == rev && latest.Origin != history.OriginObserved) {
		return latest, ok
	}
	key := revisionOf{doc: doc, block: block, edition: edition, rev: rev}
	if r, cached := w.byRev[key]; cached {
		return r, true
	}
	r, found, err := w.hist.Wrote(w.ctx, doc, block, edition, rev)
	if err != nil || !found {
		return latest, true
	}
	w.byRev[key] = r
	return r, true
}

// writesOf are the changes that left the translations of a document in one
// language (history.Store.Made), latest first, and by the revision they left.
type writesOf struct {
	rows  []history.Row
	byRev map[string][]history.Row
}

// madeLocked reads the writes of a document in one edition once, with w.mu held.
func (w *loopWrites) madeLocked(doc, edition string) writesOf {
	at := [2]string{doc, edition}
	of, ok := w.made[at]
	if !ok {
		of.byRev = map[string][]history.Row{}
		of.rows, _ = w.hist.Made(w.ctx, doc, edition)
		for _, r := range of.rows {
			of.byRev[r.After] = append(of.byRev[r.After], r)
		}
		w.made[at] = of
	}
	return of
}

// wrote returns the recorded change that left the translation read into locale:
// the one filed under the block's own name, or the one that left the same
// translation in the document under another, made from the source read holds
// where one was. A text takes its translation along when it takes another name.
// Failing both, it is the latest change under the block's name, whose After
// then names another translation.
func (w *loopWrites) wrote(doc, block, locale string, read state.Reading) (history.Row, bool) {
	edition := localeEdition(locale)
	own, ok := w.at(doc, block, edition, read.Revision)
	if read.Revision == "" || read.Revision == model.AbsentRevision ||
		(ok && own.After == read.Revision && own.Origin != history.OriginObserved) || w == nil || w.open() == nil {
		return own, ok
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if row, found := madeOf(w.madeLocked(doc, edition).byRev[read.Revision], read.HoldsBasis); found {
		return row, true
	}
	return own, ok
}

// madeOf picks, among the changes that left one translation, latest first, the
// one made from a source holds reports, else the latest.
func madeOf(rows []history.Row, holds func(basis string) bool) (history.Row, bool) {
	if len(rows) == 0 {
		return history.Row{}, false
	}
	return rows[max(0, slices.IndexFunc(rows, func(r history.Row) bool { return holds(r.Basis) }))], true
}

// writtenAt is the second a change was made in. A decision made here carries no
// finer time (nowRFC3339), so a change in the same second is not known to be
// later than the decision.
func writtenAt(r history.Row) string {
	return r.At.UTC().Truncate(time.Second).Format(time.RFC3339)
}

// replacedSince returns the revision of the translation that was there at a
// time, where somebody has written another since: it follows the changes that
// left the translation read holds back to that time. A translation written
// outside kapi is followed from the last recorded one of the same source. A
// change kapi pull made is no answer on its own, because the venue holds the
// decision too and names what it rejects when a new translation replaces it.
//
// A rejection that names no translation is read by it. It holds the text back
// until somebody writes another translation. It also does where the history
// holds nothing of the text.
func (w *loopWrites) replacedSince(doc, block, locale string, read state.Reading, since string) (string, bool) {
	if w == nil || w.open() == nil {
		return "", false
	}
	rows, err := w.hist.Document(w.ctx, doc)
	if err != nil {
		return "", false
	}
	edition := localeEdition(locale)
	rows = slices.DeleteFunc(rows, func(r history.Row) bool { return r.Edition != edition })
	// A read files what it finds changed under the name the text has by then,
	// where the history before it can be a neighbor's.
	seen := func(r history.Row) bool {
		return r.Origin == history.OriginObserved && r.After == read.Revision && state.UpdatedBefore(since, writtenAt(r))
	}
	row, ok := w.wrote(doc, block, locale, read)
	if !ok || row.After != read.Revision || seen(row) {
		rows = slices.DeleteFunc(rows, seen)
		if row, ok = lastOf(rows, block, read.ContentHash); !ok {
			return "", false
		}
	}
	was, written := row.After, row.After != read.Revision
	for _, r := range rows {
		if r.Block != row.Block || r.Op > row.Op || r.After != was {
			continue
		}
		if !state.UpdatedBefore(since, writtenAt(r)) {
			break
		}
		was, written = cmp.Or(r.Before, model.AbsentRevision), written || r.Origin != history.OriginPull
	}
	if !written {
		return "", false
	}
	return was, true
}

// lastOf is the latest of rows, latest first, that has the source text of the
// content hash: the one under the block's own name, else the one under the only
// other name that text had. Where it had several, nothing says which of them
// the block is.
func lastOf(rows []history.Row, block, hash string) (history.Row, bool) {
	var others []history.Row
	for _, r := range rows {
		switch {
		case hash == "" || r.ContentHash != hash:
		case r.Block == block:
			return r, true
		case !slices.ContainsFunc(others, func(o history.Row) bool { return o.Block == r.Block }):
			others = append(others, r)
		}
	}
	if len(others) != 1 {
		return history.Row{}, false
	}
	return others[0], true
}

// loopWrite reports whether a row records a translation a tool made from a
// recorded source: a flow's draft, or a venue's translation kapi pull brought
// down where the venue's record names the source the checkout held. It is
// re-drafted when that source moves. A pull records no basis for a
// translation the venue made from any other wording (host.WithStatedBases).
func loopWrite(r history.Row) bool {
	return r.Actor == string(change.ActorTool) && r.Basis != ""
}

// latestLocked is last, with w.mu held.
func (w *loopWrites) latestLocked(doc, block, edition string) (history.Row, bool) {
	r, ok := w.rowsLocked(doc)[[2]string{block, edition}]
	return r, ok
}

// rowsLocked is the latest recorded change to every edition of the document's
// blocks, by block and edition, with w.mu held.
func (w *loopWrites) rowsLocked(doc string) map[[2]string]history.Row {
	rows, ok := w.byDoc[doc]
	if !ok {
		rows = map[[2]string]history.Row{}
		latest, err := w.hist.Latest(w.ctx, doc)
		if err == nil {
			for _, r := range latest {
				rows[[2]string{r.Block, r.Edition}] = r
			}
		}
		w.byDoc[doc] = rows
	}
	return rows
}

// targetRevision is the revision of the block's translation in locale, as the
// change service names it (model.TargetRevision).
func targetRevision(b *model.Block, locale model.LocaleID) string {
	return model.TargetRevision(b, locale)
}

// record is the record a flow's write of a translation stands for, read
// from the block history: the source the translation was made from and the
// stamp of the tool that made it, while the translation is the one the flow
// wrote (read, what the unit holds). It reports false for a translation no flow
// wrote, or one somebody rewrote since.
func (w *loopWrites) record(doc, unit string, locale model.LocaleID, read state.Reading) (state.UnitState, bool) {
	row, ok := w.wrote(doc, unit, string(locale), read)
	if read.Revision == "" || !ok || !loopWrite(row) || row.After != read.Revision {
		return state.UnitState{}, false
	}
	return state.UnitState{
		Unit: unit, Variant: model.Variant(locale), Scope: doc,
		Status:               model.TargetStatusTranslated,
		ContentHash:          row.ContentHash,
		Basis:                row.Basis,
		Revision:             row.After,
		Origin:               row.Producer,
		GoverningFingerprint: row.Producer.ContextFingerprint,
	}, true
}
