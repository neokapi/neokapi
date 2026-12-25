package host

import (
	"context"
	"slices"

	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
)

// reviewedDocument is what the project recorded about one document in one
// language, beside the document as a reader holds it now: the decisions on its
// translations and the writes a flow made of them.
//
// Many formats give a text no key, and the reader names it by its place. A
// paragraph added above then renames every text below it, so a record found by
// its name alone would be the neighbor's. The view matches the whole document
// with its records at once (state.Follow), and each block answers to the record
// made about its text. It records nothing: what it finds is derived on every
// read, and the ledger keeps each record as it was made.
type reviewedDocument struct {
	index  reviewedIndex
	scope  string
	locale string

	// blocks are the document's translatable blocks in document order, at is
	// each one's place, and readings holds each reading once it was asked for.
	blocks   []*model.Block
	at       map[*model.Block]int
	readings []state.Reading
	read     []bool

	// decisions says which decision each block answers to.
	decisions state.Names
}

// document is the view of the document scope names, in locale, as blocks hold
// it: every block of the document, with its translation overlaid.
func (r reviewedIndex) document(scope string, blocks []*model.Block, locale string) *reviewedDocument {
	d := &reviewedDocument{index: r, scope: scope, locale: locale, at: make(map[*model.Block]int, len(blocks))}
	for _, b := range blocks {
		if b != nil && b.Translatable {
			d.at[b] = len(d.blocks)
			d.blocks = append(d.blocks, b)
		}
	}
	d.readings, d.read = make([]state.Reading, len(d.blocks)), make([]bool, len(d.blocks))
	d.decisions = followBlocks(r.records[reviewDocument{scope, locale}], d.blocks, d.reading, r.loop.translations(scope, locale))
	return d
}

// reading is what the document holds in b, read once per block.
func (d *reviewedDocument) reading(b *model.Block) state.Reading {
	i, ok := d.at[b]
	if !ok {
		return state.ReadTarget(b, model.LocaleID(d.locale), d.index.source)
	}
	if !d.read[i] {
		d.readings[i], d.read[i] = state.ReadTarget(b, model.LocaleID(d.locale), d.index.source), true
	}
	return d.readings[i]
}

// write is the recorded change that left the block's translation
// (loopWrites.wrote).
func (d *reviewedDocument) write(b *model.Block) (history.Row, bool) {
	return d.index.loop.wrote(d.scope, blockKey(b), d.locale, d.reading(b))
}

// written lists the latest flow write of each translation of a document as the
// records state.Follow matches.
func (w *loopWrites) written(doc, locale string) []state.UnitState {
	return w.latest(doc, locale, loopWrite)
}

// translations are the writes of the translations of a document into locale,
// whoever made them.
func (w *loopWrites) translations(doc, locale string) *documentWrites {
	return &documentWrites{loop: w, doc: doc, locale: locale}
}

// documentWrites are the recorded writes of a document's translations into one
// language. They say what a record is about where it doesn't say it itself. A
// nil one knows none.
type documentWrites struct {
	loop        *loopWrites
	doc, locale string
}

// written lists the latest write of each translation that names its source
// (state.Document.Written).
func (d *documentWrites) written() []state.UnitState {
	if d == nil {
		return nil
	}
	return d.loop.latest(d.doc, d.locale, func(history.Row) bool { return true })
}

// held is the translation that was there under a name at a time, and its source
// (state.Document.Held).
func (d *documentWrites) held(unit, at string) (state.UnitState, bool) {
	if d == nil || d.loop == nil || d.loop.open() == nil {
		return state.UnitState{}, false
	}
	rows, err := d.loop.hist.Edition(d.loop.ctx, d.doc, unit, localeEdition(d.locale), 0)
	i := slices.IndexFunc(rows, func(r history.Row) bool { return !state.UpdatedBefore(at, writtenAt(r)) })
	if err != nil || i < 0 || rows[i].After == model.AbsentRevision {
		return state.UnitState{}, false
	}
	return writeOf(rows[i], d.locale), true
}

// localeEdition names the translation into locale as the block history does.
func localeEdition(locale string) string {
	return editionText(model.EditionKey{Locale: model.LocaleID(locale)}.Canonical())
}

// writeOf is a recorded write as the records of a document are matched.
func writeOf(row history.Row, locale string) state.UnitState {
	return state.UnitState{
		Scope: row.Doc, Unit: row.Block, Variant: model.Variant(model.LocaleID(locale)),
		Basis: row.Basis, ContentHash: row.ContentHash, Revision: row.After,
	}
}

// latest lists the last write under each name that names its source and that of
// accepts.
func (w *loopWrites) latest(doc, locale string, of func(history.Row) bool) []state.UnitState {
	if w == nil || w.open() == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []state.UnitState
	seen := map[string]bool{}
	for _, row := range w.madeLocked(doc, localeEdition(locale)).rows {
		if seen[row.Block] || !of(row) {
			continue
		}
		seen[row.Block] = true
		out = append(out, writeOf(row, locale))
	}
	return out
}

// followBlocks matches the records of a document with its translatable blocks
// (state.Follow), each as read gives it. writes are the document's, or nil.
func followBlocks(records []state.UnitState, blocks []*model.Block, read func(*model.Block) state.Reading, writes *documentWrites) state.Names {
	if len(records) == 0 {
		return state.Names{}
	}
	var texts []*model.Block
	var units []string
	for _, b := range blocks {
		if b != nil && b.Translatable {
			texts, units = append(texts, b), append(units, blockKey(b))
		}
	}
	return state.Follow(records, state.Document{
		Units: units, Read: func(i int) state.Reading { return read(texts[i]) },
		Written: writes.written, Held: writes.held,
	})
}

// followSources matches the records of a document with its own text alone, for
// a reader that holds no translation of it. writes are the document's, or nil.
func followSources(records []state.UnitState, blocks []*model.Block, source model.LocaleID, writes *documentWrites) state.Names {
	of := make([]state.UnitState, len(records))
	for i, u := range records {
		if u.RejectsUnknown() && !u.BasisKnown() {
			if was, ok := writes.held(u.Unit, u.DecidedAt()); ok {
				u.Basis, u.ContentHash = was.Basis, was.ContentHash
			}
		}
		of[i] = state.UnitState{Unit: u.Unit, Scope: u.Scope, Variant: u.Variant, Basis: u.Basis, ContentHash: u.ContentHash}
	}
	return followBlocks(of, blocks, func(b *model.Block) state.Reading { return state.ReadSource(b, source) }, nil)
}

// DocumentRecords is what the project's ledger holds on one document in one
// language, by the names the document's blocks have now.
type DocumentRecords struct {
	units map[string]state.UnitState
	names state.Names
}

// Of returns the record made about the text of the block named unit. The
// record keeps the name it was made under. Whether it still applies to what
// the block holds is the caller's to ask (state.UnitState.Fresh).
func (r DocumentRecords) Of(unit string) (state.UnitState, bool) {
	was, ok := r.names.Recorded(unit)
	if !ok {
		return state.UnitState{}, false
	}
	u, ok := r.units[was]
	return u, ok
}

// DocumentRecords reads the records of the document scope names in locale,
// which blocks hold with their translation overlaid.
func (a *App) DocumentRecords(ctx context.Context, root, scope string, blocks []*model.Block, locale model.LocaleID) (DocumentRecords, error) {
	st, err := a.OpenProjectState(ctx, root)
	if err != nil {
		return DocumentRecords{}, err
	}
	return a.translationRecords(ctx, st, root, scope, blocks, locale)
}

// translationRecords are the records on the translations into locale of a
// document of the project at root. A rejection that names no translation gets
// the name of the one it was made on once somebody has written another
// (loopWrites.replacedSince).
func (a *App) translationRecords(ctx context.Context, st *state.WorkStore, root, scope string, blocks []*model.Block, locale model.LocaleID) (DocumentRecords, error) {
	loop, source := a.newLoopWrites(ctx, root), model.LocaleID(a.SourceLocale())
	read := func(b *model.Block) state.Reading { return state.ReadTarget(b, locale, source) }
	r, err := documentRecords(ctx, st, scope, model.Variant(locale), blocks, read, loop.translations(scope, string(locale)))
	if err != nil {
		return r, err
	}
	for _, b := range blocks {
		if b == nil || !b.Translatable {
			continue
		}
		u, ok := r.Of(blockKey(b))
		if !ok || !u.RejectsUnknown() {
			continue
		}
		if was, ok := loop.replacedSince(scope, blockKey(b), string(locale), read(b), u.DecidedAt()); ok {
			u.Revision = was
			r.units[u.Unit] = u
		}
	}
	return r, nil
}

// sourceRecords are the records on a document's own text.
func sourceRecords(ctx context.Context, st *state.WorkStore, scope string, blocks []*model.Block, source string) (DocumentRecords, error) {
	return documentRecords(ctx, st, scope, sourceVariant(source), blocks, func(b *model.Block) state.Reading {
		return state.ReadSource(b, model.LocaleID(source))
	}, nil)
}

// documentRecords reads the records of one document in one variant. With no
// blocks, because the document cannot be read, each keeps its name.
func documentRecords(ctx context.Context, st *state.WorkStore, scope string, variant model.EditionKey, blocks []*model.Block, read func(*model.Block) state.Reading, writes *documentWrites) (DocumentRecords, error) {
	held, err := st.Priors(ctx, scope)
	if err != nil {
		return DocumentRecords{}, err
	}
	r := DocumentRecords{units: map[string]state.UnitState{}}
	var records []state.UnitState
	for _, u := range held {
		if u.Variant == variant {
			r.units[u.Unit] = u
			records = append(records, u)
		}
	}
	if blocks != nil {
		r.names = followBlocks(records, blocks, read, writes)
	}
	return r, nil
}

// refile files the records under the names their texts have now
// (state.WorkStore.Refile). Every writer of a record calls it for the document
// first: a record is filed under its block's name, which may still hold the
// record of another text.
func (r DocumentRecords) refile(ctx context.Context, st *state.WorkStore, scope string, variant model.EditionKey) error {
	if !r.names.Moved() {
		return nil
	}
	return st.Refile(ctx, scope, variant, r.names)
}
