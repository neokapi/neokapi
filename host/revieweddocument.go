package host

import (
	"cmp"
	"context"
	"log/slog"
	"path/filepath"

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
	// held lists the texts by their translation, once a write was looked for
	// under another name (write).
	held *heldTexts
	// guessed holds the texts whose translation was chosen by its place alone
	// (Overlaid.Guessed), for a caller that acts on edits.
	guessed map[*model.Block]bool
	// originals counts the blocks by the hash of their original, once a change was
	// looked at that another text can have (withOriginal).
	originals map[string]int
	// firsts holds, by the name of the block, the original that was beside its
	// translation when a run first read it, once a block was asked about
	// (firstSource).
	firsts map[string]string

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
	d.decisions = followBlocks(r.records[reviewDocument{scope, locale}], d.blocks, d.reading, r.loop.before(scope, locale))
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
// (loopWrites.wroteIn).
func (d *reviewedDocument) write(b *model.Block) (history.Row, bool) {
	return d.writeOf(blockKey(b), d.reading(b))
}

// writeOf is write for the block with the name unit, as read finds it.
func (d *reviewedDocument) writeOf(unit string, read state.Reading) (history.Row, bool) {
	return d.index.loop.wroteIn(d.scope, unit, localeEdition(d.locale), read, d.texts)
}

// texts lists the document's texts by the translation each has.
func (d *reviewedDocument) texts() *heldTexts {
	if d.held == nil {
		d.held = textsIn(d.blocks, d.reading)
	}
	return d.held
}

// ofAnotherText reports whether the change r is about another text of the
// document than b: a text named by its place can have taken the name that b has
// now, and another one has the original that was beside the translation at r.
func (d *reviewedDocument) ofAnotherText(b *model.Block, r history.Row) bool {
	if r.ContentHash == "" || hadOriginal(r, d.reading(b)) || !d.index.loop.takesNames(d.scope, blockKey(b)) {
		return false
	}
	return d.withOriginal(r.ContentHash) > 0
}

// withOriginal counts the blocks of the document that have the original with the
// hash.
func (d *reviewedDocument) withOriginal(hash string) int {
	if d.originals == nil {
		d.originals = make(map[string]int, len(d.blocks))
		for _, b := range d.blocks {
			d.originals[d.reading(b).ContentHash]++
		}
	}
	return d.originals[hash]
}

// renamed reports whether the block can have had another name when its
// translation was written: the format names a text by its place, and no other
// text of the document has the translation.
func (d *reviewedDocument) renamed(b *model.Block) bool {
	return d.index.loop.takesNames(d.scope, blockKey(b)) && len(d.texts().byRev[d.reading(b).Revision]) == 1
}

// somebodyWrote reports whether an edit left the block's translation, and
// whether any change on record did (loopWrites.edited). Once a paragraph is added
// above a text, a run writes the translation of that text under its new name. The
// edit is then on record under the earlier name.
func (d *reviewedDocument) somebodyWrote(b *model.Block) (edited, recorded bool) {
	edition, rev := localeEdition(d.locale), d.reading(b).Revision
	edited, recorded = d.index.loop.edited(d.scope, edition, blockKey(b), rev)
	if !edited && recorded && d.renamed(b) {
		edited, _ = d.index.loop.edited(d.scope, edition, "", rev)
	}
	return edited, recorded
}

// written lists the latest flow write of each translation of a document as the
// records state.Follow matches.
func (w *loopWrites) written(doc, locale string) []state.UnitState {
	return w.latest(doc, locale, loopWrite)
}

// translations reads the latest write under each name of a document that names
// its source, whoever made it (state.Document.Written). Two equal texts have one
// each.
func (w *loopWrites) translations(doc, locale string) func() []state.UnitState {
	return func() []state.UnitState {
		if w == nil || w.open() == nil {
			return nil
		}
		// A history that cannot be read counts as one with no changes.
		made, err := w.hist.Translations(w.ctx, doc, localeEdition(locale))
		w.note(err)
		out := make([]state.UnitState, 0, len(made))
		for _, t := range made {
			out = append(out, state.UnitState{
				Scope: doc, Unit: t.Block, Variant: model.Variant(model.LocaleID(locale)),
				Basis: t.Basis, ContentHash: t.ContentHash, Revision: t.Revision,
			})
		}
		return out
	}
}

// localeEdition names the translation into locale as the block history does.
func localeEdition(locale string) string {
	return editionText(model.EditionKey{Locale: model.LocaleID(locale)}.Canonical())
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
		out = append(out, state.UnitState{
			Scope: doc, Unit: row.Block, Variant: model.Variant(model.LocaleID(locale)),
			Basis: row.Basis, ContentHash: row.ContentHash, Revision: row.After,
		})
	}
	return out
}

// followBlocks matches the records of a document with its translatable blocks
// (state.Follow), each as read gives it.
func followBlocks(records []state.UnitState, blocks []*model.Block, read func(*model.Block) state.Reading, before lastFiled) state.Names {
	if len(records) == 0 {
		return state.Names{}
	}
	doc := blocksDocument(blocks, read)
	doc.Written, doc.Equal = before.written, before.equal
	return state.Follow(records, doc)
}

// lastFiled is what the project knows of the texts a document had when its
// records were made: state.Document's Written and Equal. Each is asked only where
// the records leave it open.
type lastFiled struct {
	written, equal func() []state.UnitState
}

// before is what is known of the translations of a document into locale.
func (w *loopWrites) before(doc, locale string) lastFiled {
	if w == nil {
		return lastFiled{}
	}
	return lastFiled{written: w.translations(doc, locale), equal: func() []state.UnitState {
		return w.equalTexts(doc, locale)
	}}
}

// equalTexts is equalBefore on the project of w.
func (w *loopWrites) equalTexts(doc, locale string) []state.UnitState {
	db := w.app.existingProjectDB(w.ctx, w.root)
	if db == nil {
		return nil
	}
	return equalBefore(w.ctx, db.Work(), doc, model.Variant(model.LocaleID(locale)))()
}

// equalBefore reads the equal texts a document had when its records were last
// filed. A note that cannot be read says nothing, as one that is not there.
func equalBefore(ctx context.Context, st *state.WorkStore, scope string, variant model.EditionKey) func() []state.UnitState {
	return func() []state.UnitState {
		texts, _ := st.EqualTexts(ctx, scope, variant)
		return texts
	}
}

// blocksDocument is the document of the translatable blocks, each as read gives it
// once.
func blocksDocument(blocks []*model.Block, read func(*model.Block) state.Reading) state.Document {
	var texts []*model.Block
	var units []string
	for _, b := range blocks {
		if b != nil && b.Translatable {
			texts, units = append(texts, b), append(units, blockKey(b))
		}
	}
	held := make([]*state.Reading, len(texts))
	return state.Document{Units: units, Read: func(i int) state.Reading {
		if held[i] == nil {
			r := read(texts[i])
			held[i] = &r
		}
		return *held[i]
	}}
}

// followSources matches the records of a document with its own text alone, for
// a reader that holds no translation of it.
func followSources(records []state.UnitState, blocks []*model.Block, source model.LocaleID) state.Names {
	of := make([]state.UnitState, len(records))
	for i, u := range records {
		of[i] = sourceOf(u)
	}
	return followBlocks(of, blocks, func(b *model.Block) state.Reading { return state.ReadSource(b, source) }, lastFiled{})
}

// needsFiling reports whether the records of a document may belong to other texts
// than the ones with their names, as far as the document's own text says. The caller
// then reads the translation, which settles it.
//
// It is false for a document where every text has the name it had, unless the
// document holds equal texts whose verdicts differ (state.EqualsDiffer), or equal
// texts that nobody noted yet (state.WorkStore.NoteEqualTexts).
func needsFiling(ctx context.Context, st *state.WorkStore, scope string, variant model.EditionKey, records []state.UnitState, blocks []*model.Block, source model.LocaleID) (bool, error) {
	of := make([]state.UnitState, len(records))
	for i, u := range records {
		of[i] = sourceOf(u)
		of[i].Decision.ReviewState = u.Decision.ReviewState
	}
	noted, err := st.EqualTexts(ctx, scope, variant)
	if err != nil {
		return false, err
	}
	for i, u := range noted {
		noted[i] = sourceOf(u)
	}
	doc := blocksDocument(blocks, func(b *model.Block) state.Reading { return state.ReadSource(b, source) })
	doc.Equal = func() []state.UnitState { return noted }
	return state.EqualsDiffer(of, doc) || state.Follow(of, doc).Moved() || (len(noted) == 0 && state.HasEquals(of, doc)), nil
}

// sourceOf is what a record says of the source its text was made from.
func sourceOf(u state.UnitState) state.UnitState {
	return state.UnitState{Unit: u.Unit, Scope: u.Scope, Variant: u.Variant, Basis: u.Basis, ContentHash: u.ContentHash}
}

// DocumentRecords is what the project's ledger holds on one document in one
// language, by the names the document's blocks have now.
type DocumentRecords struct {
	units map[string]state.UnitState
	names state.Names
	// doc is the document they were matched with, empty where it was not read.
	doc state.Document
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
	r, err := documentRecords(ctx, st, scope, model.Variant(locale), blocks, read, loop.before(scope, string(locale)))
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
	}, lastFiled{equal: equalBefore(ctx, st, scope, sourceVariant(source))})
}

// documentRecords reads the records of one document in one variant. With no
// blocks, because the document cannot be read, each keeps its name.
func documentRecords(ctx context.Context, st *state.WorkStore, scope string, variant model.EditionKey, blocks []*model.Block, read func(*model.Block) state.Reading, before lastFiled) (DocumentRecords, error) {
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
		r.names = followBlocks(records, blocks, read, before)
		r.doc = blocksDocument(blocks, read)
	}
	return r, nil
}

// refile files the records under the names their texts have now
// (state.WorkStore.Refile). Every writer of a record calls it for the document
// first: a record is filed under its block's name, which may still hold the
// record of another text. A verdict that found an equal text's opposite one
// there is named, by the file at path, because a person has to give it again. So
// is one that nothing assigns to one of several equal texts.
func (r DocumentRecords) refile(ctx context.Context, st *state.WorkStore, path, scope string, variant model.EditionKey) error {
	if len(r.doc.Units) == 0 {
		return nil
	}
	leftOut, err := st.Refile(ctx, scope, variant, r.names)
	if err != nil {
		return err
	}
	if err := st.NoteEqualTexts(ctx, scope, variant, r.doc); err != nil {
		return err
	}
	for _, u := range leftOut {
		warnDropped(ctx, path, u, "another block with the same words and translation has a different one under the same name")
	}
	for _, unit := range r.names.Unsettled() {
		warnDropped(ctx, path, r.units[unit], "the document has more or fewer blocks with the same words and translation than before, and no record shows which of them was decided")
	}
	return nil
}

// warnDropped names a decision that no longer counts, for a person to give again.
func warnDropped(ctx context.Context, path string, u state.UnitState, why string) {
	if u.Decision.ReviewState == "" {
		return
	}
	slog.WarnContext(ctx, "a decision was dropped, because "+why+"; decide it again with `kapi status --review`",
		"file", filepath.ToSlash(path), "language", editionText(u.Variant), "block", u.Unit,
		"decision", u.Decision.ReviewState, "by", cmp.Or(u.Decision.By, "you"), "at", u.DecidedAt())
}
