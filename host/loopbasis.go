package host

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/firstseen"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/storage"
)

// The basis of an undecided translation.
//
// It is the row of the block history that left the edition at the revision it
// holds now (history.Store.Wrote), and it answers only while two things hold:
//
//   - The row names the source the translation was made from: a flow drafted it,
//     somebody wrote it through kapi, or a pull's record names the source this
//     checkout held. Wording put into the file outside kapi names none. It is
//     outdated once the source is another than the one a read found beside it
//     (reviewedDocument.besideEarlier).
//   - The file holds what the row left. Every branch shares the history, so that
//     row is not always the latest.
//
// A decision has a basis of its own.

// loopWrites reads the block history of a project for the last write made to
// each edition, one document at a time and once per document.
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
	// touched holds every change of a document, oldest first, by its edition and
	// the translations it left and replaced (touching).
	touched map[string]map[[2]string][]history.Row
	// unsourced holds the edits of each document read that name no source, by
	// document and edition, and by the translation they left (editsWithoutSource).
	unsourced map[[2]string]map[string][]history.Row
	// placed lists the documents whose texts are named by their place, once one
	// was asked about (namesByPlace).
	placed map[string]bool
	// first holds the first records of the checkout, pairs those of each document
	// and language that was read, and readings what is known of the last reading of
	// every file (firstseen.go).
	first    *firstseen.Store
	pairs    map[firstseen.Key]map[string][]firstseen.Pair
	readings map[firstseen.Key]firstseen.Reading
	// failed is the first error of a read of the history (readError).
	failed atomic.Pointer[error]
}

// note keeps the first error of a read of the history.
func (w *loopWrites) note(err error) {
	if err != nil {
		w.failed.CompareAndSwap(nil, &err)
	}
}

// readError is the first error of a read of the history, or nil. Such a read
// finds no change, so a caller that cannot go on without the changes looks here.
func (w *loopWrites) readError() error {
	if w == nil {
		return nil
	}
	if err := w.failed.Load(); err != nil {
		return fmt.Errorf("read the project's block history: %w", *err)
	}
	return nil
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
		made: map[[2]string]writesOf{}, touched: map[string]map[[2]string][]history.Row{},
		unsourced: map[[2]string]map[string][]history.Row{},
		pairs:     map[firstseen.Key]map[string][]firstseen.Pair{},
	}
}

// open binds the project's block history, when the project has a store.
func (w *loopWrites) open() *history.Store {
	w.once.Do(func() {
		db, err := w.app.openExistingProjectDB(w.ctx, w.root)
		w.note(err)
		if db != nil {
			w.hist, w.first = db.History(), db.FirstSeen()
		}
	})
	return w.hist
}

// readFrom binds the block history held in raw, the context the workspace
// holds for a project this checkout has no store of.
func (w *loopWrites) readFrom(raw *storage.DB) error {
	hist, err := history.Open(raw)
	if err != nil {
		return fmt.Errorf("open the project's block history: %w", err)
	}
	w.once.Do(func() { w.hist = hist })
	return nil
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
	w.note(err)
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
	// from holds the latest that left a revision, by the revision and the source
	// it was made from.
	from map[[2]string]history.Row
}

// indexWrites indexes rows, latest first.
func indexWrites(rows []history.Row) writesOf {
	of := writesOf{rows: rows, byRev: map[string][]history.Row{}, from: map[[2]string]history.Row{}}
	for _, r := range rows {
		of.byRev[r.After] = append(of.byRev[r.After], r)
		at := [2]string{r.After, r.Basis}
		if _, later := of.from[at]; !later {
			of.from[at] = r
		}
	}
	return of
}

// madeLocked reads the writes of a document in one edition once, with w.mu held.
func (w *loopWrites) madeLocked(doc, edition string) writesOf {
	at := [2]string{doc, edition}
	of, ok := w.made[at]
	if !ok {
		rows, err := w.hist.Made(w.ctx, doc, edition)
		w.note(err)
		of = indexWrites(rows)
		w.made[at] = of
	}
	return of
}

// wrote returns the recorded change that left the translation read into locale:
// the one filed under the block's own name, or the one that left the same
// translation in the document under another, made from the source read holds
// where one was. A text takes its translation along when it takes another name.
// Failing both, it is the latest change under the block's name, whose After
// then names another translation. Another text of the document can have the same
// translation, so a caller that holds the document asks wroteIn.
func (w *loopWrites) wrote(doc, block, locale string, read state.Reading) (history.Row, bool) {
	return w.wroteEdition(doc, block, localeEdition(locale), read)
}

// wroteEdition is wrote for the edition with the key edition.
func (w *loopWrites) wroteEdition(doc, block, edition string, read state.Reading) (history.Row, bool) {
	own, ok := w.at(doc, block, edition, read.Revision)
	left := ok && own.After == read.Revision && own.Origin != history.OriginObserved
	if read.Revision == "" || read.Revision == model.AbsentRevision || w == nil || w.open() == nil ||
		(left && (own.Basis == "" || read.HoldsBasis(own.Basis))) {
		return own, ok
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	// Where the text's name was another text's, whose translation read the same,
	// the write from the source it has says more than the one under its name.
	if row, found := w.madeLocked(doc, edition).made(read); found && (!left || read.HoldsBasis(row.Basis)) {
		return row, true
	}
	return own, ok
}

// madeIn is every translation of a document into locale that a write naming its
// source left (madeLocked).
func (w *loopWrites) madeIn(doc, locale string) writesOf {
	if w == nil || w.open() == nil {
		return writesOf{}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.madeLocked(doc, localeEdition(locale))
}

// editsWithoutSource lists the edits that left the translation rev in a document
// and name no source, latest first. The edits of the document are read once.
func (w *loopWrites) editsWithoutSource(doc, edition, rev string) []history.Row {
	w.mu.Lock()
	defer w.mu.Unlock()
	at := [2]string{doc, edition}
	of, ok := w.unsourced[at]
	if !ok {
		rows, err := w.hist.Unsourced(w.ctx, doc, edition)
		w.note(err)
		of = map[string][]history.Row{}
		for _, r := range rows {
			if editWithoutSource(r) {
				of[r.After] = append(of[r.After], r)
			}
		}
		w.unsourced[at] = of
	}
	return of[rev]
}

// made is the change that left the translation read names, from the source it
// holds where one was, else the latest.
func (of writesOf) made(read state.Reading) (history.Row, bool) {
	for _, basis := range slices.Concat([]string{read.Basis}, read.Bases) {
		if r, ok := of.from[[2]string{read.Revision, basis}]; ok {
			return r, true
		}
	}
	if rows := of.byRev[read.Revision]; len(rows) > 0 {
		return rows[0], true
	}
	return history.Row{}, false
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
		w.note(err)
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

// madeFromSource reports whether a row names the source its translation was
// made from. The translation is outdated when that source moves, whoever wrote
// it. A run drafts it again where no edit made it, and leaves an edit for a
// person (reviewedDocument.leftForPerson). An edit made outside kapi names no source, and
// neither does a pull of a translation the venue made from another wording
// (host.WithStatedBases).
func madeFromSource(r history.Row) bool { return r.Basis != "" }

// editWithoutSource reports whether a row is an edit that names no source: one
// that a read found in a file, or a change to a part of such wording through
// kapi. The source may have changed before the read as well. The hash of the row
// is of the source that was beside the translation then.
func editWithoutSource(r history.Row) bool {
	return isEdit(r) && !madeFromSource(r) && r.ContentHash != "" && r.After != model.AbsentRevision
}

// loopWrite reports whether a tool made such a translation: a flow's draft, or
// a venue's translation kapi pull brought down. The staleness gate holds these
// alone to the governing context in force.
func loopWrite(r history.Row) bool {
	return r.Actor == string(change.ActorTool) && madeFromSource(r)
}

// unmadeByFlow reports whether a flow wrote the text of a row and none of its
// steps left a stamp there. A step that makes or recycles a translation leaves
// one, so a text without it is what the written file held for the block: the
// original, where the run had no translation.
func unmadeByFlow(r history.Row) bool {
	return flowWrote(r.Origin) && r.Producer == (model.Origin{})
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
		w.note(err)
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

// record is the record a write of a translation stands for, read from the
// block history: the source the translation was made from, the context that
// governed it and, for a tool's, its stamp, while the translation is the one
// the write left (read, what the unit holds). It reports false for a
// translation whose source no write names, or one somebody rewrote since.
func (w *loopWrites) record(doc, unit string, locale model.LocaleID, read state.Reading, texts func() *heldTexts) (state.UnitState, bool) {
	row, ok := w.wroteIn(doc, unit, localeEdition(string(locale)), read, texts)
	if read.Revision == "" || !ok || !madeFromSource(row) || row.After != read.Revision {
		return state.UnitState{}, false
	}
	var by model.Origin
	if loopWrite(row) {
		by = row.Producer
	}
	return state.UnitState{
		Unit: unit, Variant: model.Variant(locale), Scope: doc,
		Status:               model.TargetStatusTranslated,
		ContentHash:          row.ContentHash,
		Basis:                row.Basis,
		Revision:             row.After,
		Origin:               by,
		GoverningFingerprint: row.Producer.ContextFingerprint,
	}, true
}
