package host

import (
	"context"
	"slices"
	"sync"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/firstseen"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/state"
)

// The hooks the change service calls, each built here and plugged in at this
// one place. A nil hook is what the service runs without: it checks nothing at
// commit, permits every operation, records nothing, or reads no basis and no
// history. An error stops the service from being built, so a surface never
// edits without a hook it was meant to have. The recorder and the block
// history open the project store when a change set, a read or a history first
// needs it, so a service that only reads leaves a project that has none as it
// was.

// changeCommitCheck is the commit check the service runs over the editions a
// change set changes, before anything is written (App.CommitCheck). cmd names
// the service's project with -p, as every check surface resolves one, and
// carries the --source-lang a caller gave. A service outside a project
// (recipe "") edits documents under a directory of its own, so its check
// holds them to hygiene alone rather than to a project it would discover from
// the working directory.
func (a *App) changeCommitCheck(cmd Command, recipe string) (change.CommitCheck, error) {
	if recipe == "" {
		return &commitCheck{app: a, cmd: cmd, outside: true}, nil
	}
	return a.CommitCheck(cmd), nil
}

// changePolicy decides which operations an actor may send, for the project
// at recipe ("" outside a project): ChangePolicy, whose context policy is the
// one kapi apply's asset entries follow.
func (a *App) changePolicy(_ string) (change.Policy, error) {
	return ChangePolicy{}, nil
}

// changeRecorder records an applied change set for the project whose root
// directory is root (App.EditRecorder). Outside a project (root "") there is
// no log to record into, and nothing is recorded.
//
// The recorder is opened when a change set first needs it: before a commit
// takes its first lock (prepare), so a recorder that cannot be opened stops
// the commit before anything is written, or at the record of a change set
// that wrote no file. Opening it opens the project store, which a read never
// needs.
func (a *App) changeRecorder(ctx context.Context, root string) *lazyRecorder {
	if root == "" {
		return nil
	}
	return &lazyRecorder{open: sync.OnceValues(func() (change.Recorder, error) {
		return a.EditRecorder(context.WithoutCancel(ctx), root)
	})}
}

// lazyRecorder is a project's recorder, opened on first use.
type lazyRecorder struct {
	open func() (change.Recorder, error)
}

var _ change.Recorder = (*lazyRecorder)(nil)

// Record records rec through the project's recorder, opening it first.
func (r *lazyRecorder) Record(ctx context.Context, rec change.Record) (string, error) {
	inner, err := r.open()
	if err != nil {
		return "", err
	}
	return inner.Record(ctx, rec)
}

// before returns prepare followed by opening the recorder, for a home to call
// before it takes its first lock. A nil recorder adds nothing.
func (r *lazyRecorder) before(prepare func() error) func() error {
	if r == nil {
		return prepare
	}
	return func() error {
		if prepare != nil {
			if err := prepare(); err != nil {
				return err
			}
		}
		_, err := r.open()
		return err
	}
}

// changeHistory answers two questions from the block history of the project
// at root: a read's, about the basis a derived edition was made from where
// the most recent recorded change to it left the content it holds now, and a
// history's, about every recorded change to an edition. Outside a project
// there is no history, so a read shows no basis and a history lists nothing.
// The history is read from the project store when one is open or exists; a
// project with no store has recorded no change, and neither question creates
// one. recipe is the manifest the service was opened with.
func (a *App) changeHistory(root, recipe string) *blockHistory {
	if root == "" {
		return nil
	}
	return &blockHistory{app: a, root: root, recipe: recipe}
}

// blockHistory reads the block history, keyed as the recorder keys a change
// (editRecorder): the document's key, the block's key, and the edition's key
// in its text form.
type blockHistory struct {
	app    *App
	root   string
	recipe string

	mu     sync.Mutex
	hist   *history.Store
	ledger *state.WorkStore
	docs   DocumentIndex
}

var (
	_ change.EditionStates    = (*blockHistory)(nil)
	_ change.EditionHistories = (*blockHistory)(nil)
)

// open opens the history once the project has a store. A service built
// before the project had one, as a long-lived surface's is, finds the store a
// later change created.
func (h *blockHistory) open(ctx context.Context) *history.Store {
	hist, _ := h.openOrError(ctx)
	return hist
}

// openOrError is open with the error of a store that is there and cannot be
// read. A project with no store has no error.
func (h *blockHistory) openOrError(ctx context.Context) (*history.Store, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hist == nil {
		db, err := h.app.openExistingProjectDB(ctx, h.root)
		if err != nil || db == nil {
			return nil, err
		}
		docs, err := h.app.DocumentIndex(ctx, h.root)
		if err != nil {
			return nil, err
		}
		h.hist, h.ledger, h.docs = db.History(), db.Work(), docs
	}
	return h.hist, nil
}

// key names edition k of b in doc as the recorder recorded it.
func (h *blockHistory) key(doc change.DocInfo, b *model.Block, k model.EditionKey) (docKey, edition string, ok bool) {
	edition = editionText(b.EditionKeyOf(k))
	return h.docKey(doc), edition, edition != ""
}

// docKey is doc's key as the recorder records it.
func (h *blockHistory) docKey(doc change.DocInfo) string {
	if reconcile.IsDocumentKey(doc.Doc) {
		return doc.Doc
	}
	return h.docs.Key(doc.Doc)
}

// Document returns where the derived editions of doc stand, from the most
// recent recorded change to each, for one read of it that shows at most
// shows blocks (zero for every block). A project with no store, or a history
// that cannot be read, vouches for no basis.
func (h *blockHistory) Document(ctx context.Context, doc change.DocInfo, shows int) change.DocumentStates {
	return &documentStates{ctx: ctx, h: h, doc: doc, source: model.LocaleID(h.app.SourceLocale()), byBlock: isShortRead(shows)}
}

// isShortRead reports whether a read that shows at most shows blocks (zero
// for every block) looks up each block's editions one at a time.
func isShortRead(shows int) bool { return shows > 0 && shows <= shortRead }

// shortRead is the most blocks a read may show and still look up each
// block's editions one at a time. A seek of the history costs about the same
// whatever the document's history holds, so a short read (a review pane, an
// agent naming a block, a page) costs what it shows. A longer read reads the
// most recent change to every block of the editions it shows in one pass over
// the document's history, which costs what the document's history holds. Either
// makes one such pass for a language when a block holds a translation its own
// history does not explain, or calls outdated (documentStates.elsewhere).
const shortRead = change.DefaultReadLimit

// editionHeads reads the most recent recorded change to an edition, of one
// block or of every block of a document, and the change that left an edition
// at a revision (history.Store).
type editionHeads interface {
	LastWrite(ctx context.Context, doc, block, edition string) (history.Row, bool, error)
	Latest(ctx context.Context, doc string, editions ...string) ([]history.Row, error)
	Wrote(ctx context.Context, doc, block, edition, rev string) (history.Row, bool, error)
	Made(ctx context.Context, doc, edition string) ([]history.Row, error)
}

// documentStates answers for the editions of one document during one read,
// from the most recent recorded change to each.
type documentStates struct {
	ctx context.Context
	h   *blockHistory
	doc change.DocInfo
	// source is the project's source language.
	source model.LocaleID

	// byBlock says the read is short enough to look up each block.
	byBlock bool

	mu     sync.Mutex
	hist   editionHeads
	docKey string
	// read holds the editions read whole: block to most recent change.
	read map[string]map[string]history.Row
	// made holds the changes that left each revision of an edition, under any
	// block, once a translation needed them.
	made map[string]writesOf
	// loop and texts, by edition, say whose write a translation is, once one was
	// found under another name (loopWrites.wroteIn).
	loop  *loopWrites
	texts map[string]*heldTexts

	// decided names the blocks the ledger holds entries for, by the content
	// of the two halves each entry names, once a block needed it.
	decided map[decidedPair][]string
	// beside has the sources that the ledger's entries name, by the language and
	// the translation (decidedPair with no source). It is filled with decided.
	beside map[decidedPair][]string

	// reviewed is the document with its records, by edition, once an approval
	// needed it.
	reviewed map[string]*reviewedDocument
}

// decidedPair is a source text and a translation of it into one language, by
// their hashes.
type decidedPair struct {
	variant             string
	contentHash, target string
}

// EditionState returns the basis named by the recorded change that left
// edition k of b at the revision it holds now (history.Store.Wrote), which a
// checkout of another branch can bring back after later changes. The most
// recent recorded change answers without another read when it left that
// revision itself and was not an edit made outside kapi. An edition whose
// revision no recorded change left, or one an edit made outside kapi left,
// has no basis this history can vouch for, and is stale where its source changed
// after the edit (outdatedEdit). A translation the document held under
// another name has the basis it had there, unless another text of the document
// has that write (loopWrites.wroteIn).
func (d *documentStates) EditionState(b *model.Block, k model.EditionKey) (change.EditionState, bool) {
	edition := editionText(b.EditionKeyOf(k))
	if edition == "" {
		return change.EditionState{}, false
	}
	rev := model.EditionRevision(b, k)
	row, found := d.last(b, edition)
	if found && (row.After != rev || row.Origin == history.OriginObserved) {
		row, found = d.wrote(b, edition, rev)
	}
	left := found && row.Origin != history.OriginObserved
	if !left || (row.Basis != "" && !state.ReadSource(b, d.source).HoldsBasis(row.Basis)) {
		// The write under the block's name may be of a text that had the name
		// before it.
		if other, ok := d.elsewhere(b, b.EditionKeyOf(k), edition, rev, left); ok || !left {
			row, found = other, ok
		}
	}
	if !found || row.Basis == "" {
		stale := d.outdatedEdit(b, k, edition, rev)
		return change.EditionState{Stale: stale}, stale
	}
	return change.EditionState{Basis: row.Basis}, true
}

// outdatedEdit reports whether a translation with no basis on record is outdated,
// as `kapi status` grades it (Outdated). The document is read with its records
// only where the history has an edit that left the translation beside another
// source, or where the ledger or a first record has such a pair.
func (d *documentStates) outdatedEdit(b *model.Block, k model.EditionKey, edition, rev string) bool {
	if ed, _ := b.Edition(k); d.h == nil || !model.RunsHaveContent(ed.Runs) {
		return false
	}
	read := state.ReadTarget(b, k.Locale, d.source)
	other := func(hash string) bool { return hash != "" && hash != read.ContentHash }
	d.mu.Lock()
	if d.loop == nil && d.hist != nil {
		d.loop, d.texts = d.h.app.newLoopWrites(d.ctx, d.h.root), map[string]*heldTexts{}
	}
	loop, doc := d.loop, d.docKey
	d.mu.Unlock()
	if loop == nil || loop.open() == nil {
		return false
	}
	edits, first := loop.editsWithoutSource(doc, edition, rev), loop.firstPairs(doc, edition)[rev]
	if !slices.ContainsFunc(edits, func(r history.Row) bool { return other(r.ContentHash) }) &&
		!slices.ContainsFunc(first, func(p firstseen.Pair) bool { return other(p.Source) }) {
		d.decidedAs(state.Key{Scope: doc, Variant: model.Variant(k.Locale)}, read)
		if !slices.ContainsFunc(d.beside[decidedPair{variant: edition, target: read.TargetHash}], other) {
			return false
		}
	}
	outdated, err := d.Outdated(b, k)
	return err == nil && outdated
}

// Approves looks the edition up in the decision ledger, by the content of both
// halves: the record that answers is one of this translation for this source.
// A block takes another name when a text is added above it, so an approval of
// the same pair under any name in the document answers.
func (d *documentStates) Approves(b *model.Block, k model.EditionKey) bool {
	if k.Canonical() != model.Variant(k.Locale).Canonical() || d.h.open(d.ctx) == nil {
		return false
	}
	read := state.ReadTarget(b, k.Locale, d.source)
	key := state.Key{Scope: d.h.docKey(d.doc), Unit: change.BlockKey(b), Variant: model.Variant(k.Locale)}
	if u, found := d.h.ledger.Lookup(d.ctx, key, read); found {
		return u.Status == model.TargetStatusEstablished
	}
	for _, key.Unit = range d.decidedAs(key, read) {
		if u, found := d.h.ledger.Lookup(d.ctx, key, read); found && u.Status == model.TargetStatusEstablished {
			return true
		}
	}
	return false
}

// Outdated grades the translation as `kapi status` does (reviewedDocument), so
// an approval is refused for the texts that status counts as outdated. A
// project with no store, and a document that the project does not translate,
// have no records.
func (d *documentStates) Outdated(b *model.Block, k model.EditionKey) (bool, error) {
	if k.Canonical() != model.Variant(k.Locale).Canonical() {
		return false, nil
	}
	if hist, err := d.h.openOrError(d.ctx); err != nil || hist == nil {
		return false, err
	}
	doc, err := d.reviewedIn(k)
	if err != nil || doc == nil {
		return false, err
	}
	outdated := doc.outdated(b)
	return outdated, doc.index.loop.readError()
}

// Replaced reports whether a run made a translation that the file does not
// have (App.newerDraft).
func (d *documentStates) Replaced(b *model.Block, k model.EditionKey) (bool, error) {
	return d.h.app.newerDraft(d.ctx, d.h.root, d.doc.Doc, b, k.Locale)
}

// reviewedIn is the document with its records in edition k, or nil for a
// document that the project does not translate into it. The document is read
// once, and again after an error.
func (d *documentStates) reviewedIn(k model.EditionKey) (*reviewedDocument, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	edition := editionText(k)
	if doc, ok := d.reviewed[edition]; ok {
		return doc, nil
	}
	blocks, translated, err := d.h.app.translatedBlocks(d.ctx, d.h.root, d.h.recipe, d.doc.Doc, k)
	if err != nil {
		return nil, err
	}
	var doc *reviewedDocument
	if translated {
		if doc, err = d.h.app.reviewedDocumentAt(d.ctx, d.h.root, d.h.ledger, d.h.docKey(d.doc), d.doc.Doc, blocks, string(k.Locale)); err != nil {
			return nil, err
		}
	}
	if d.reviewed == nil {
		d.reviewed = map[string]*reviewedDocument{}
	}
	d.reviewed[edition] = doc
	return doc, nil
}

// decidedAs lists the names under which the ledger holds an entry about the
// two texts read names, in k's document and language.
func (d *documentStates) decidedAs(k state.Key, read state.Reading) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.decided == nil {
		d.decided, d.beside = map[decidedPair][]string{}, map[decidedPair][]string{}
		// A ledger that cannot be read answers under no other name.
		entries, _ := d.h.ledger.EntriesInScope(d.ctx, k.Scope)
		for _, e := range entries {
			p := decidedPair{editionText(e.State.Variant), e.State.ContentHash, e.State.TargetHash}
			of := decidedPair{variant: p.variant, target: p.target}
			d.beside[of] = append(d.beside[of], p.contentHash)
			if !slices.Contains(d.decided[p], e.State.Unit) {
				d.decided[p] = append(d.decided[p], e.State.Unit)
			}
		}
	}
	return d.decided[decidedPair{editionText(k.Variant), read.ContentHash, read.TargetHash}]
}

// last returns the most recent recorded change to edition of b.
func (d *documentStates) last(b *model.Block, edition string) (history.Row, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hist == nil {
		hist := d.h.open(d.ctx)
		if hist == nil {
			return history.Row{}, false
		}
		d.hist, d.docKey = hist, d.h.docKey(d.doc)
	}
	block := change.BlockKey(b)
	if d.byBlock {
		row, found, err := d.hist.LastWrite(d.ctx, d.docKey, block, edition)
		return row, err == nil && found
	}
	if rows, ok := d.read[edition]; ok {
		row, found := rows[block]
		return row, found
	}
	// A read asks about every derived edition of each block it shows, so the
	// editions b holds are read with the one asked about, in one query.
	want := []string{edition}
	for _, k := range b.EditionKeys() {
		if b.IsSourceEdition(k) {
			continue
		}
		e := editionText(b.EditionKeyOf(k))
		if _, read := d.read[e]; e != "" && !read && !slices.Contains(want, e) {
			want = append(want, e)
		}
	}
	rows, err := d.hist.Latest(d.ctx, d.docKey, want...)
	if d.read == nil {
		d.read = map[string]map[string]history.Row{}
	}
	for _, e := range want {
		d.read[e] = map[string]history.Row{}
	}
	if err == nil {
		for _, r := range rows {
			d.read[r.Edition][r.Block] = r
		}
	}
	row, found := d.read[edition][block]
	return row, found
}

// wrote returns the recorded change that left edition of b at revision rev,
// a recorded write before an observed one (history.Store.Wrote).
func (d *documentStates) wrote(b *model.Block, edition, rev string) (history.Row, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hist == nil {
		return history.Row{}, false
	}
	row, found, err := d.hist.Wrote(d.ctx, d.docKey, change.BlockKey(b), edition, rev)
	return row, err == nil && found
}

// elsewhere returns the recorded change that left a translation at revision rev
// in the document, whatever its block was named then (loopWrites.wroteIn). With
// left, a change under the block's own name left it so, and only one made from
// the source the block has now says more.
func (d *documentStates) elsewhere(b *model.Block, k model.EditionKey, edition, rev string, left bool) (history.Row, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hist == nil {
		return history.Row{}, false
	}
	made, ok := d.made[edition]
	if !ok {
		rows, _ := d.hist.Made(d.ctx, d.docKey, edition)
		made = indexWrites(rows)
		if d.made == nil {
			d.made = map[string]writesOf{}
		}
		d.made[edition] = made
	}
	read := state.ReadSource(b, d.source)
	read.Revision = rev
	row, found := made.made(read)
	if current := found && read.HoldsBasis(row.Basis); current || left || !found {
		return row, current
	}
	if d.loop == nil {
		d.loop, d.texts = d.h.app.newLoopWrites(d.ctx, d.h.root), map[string]*heldTexts{}
	}
	return d.loop.wroteIn(d.docKey, change.BlockKey(b), edition, read, func() *heldTexts {
		held, ok := d.texts[edition]
		if !ok {
			held = d.h.app.documentTexts(d.ctx, d.h.root, d.doc.Doc, k, nil)
			d.texts[edition] = held
		}
		return held
	})
}

// EditionHistory returns the recorded changes to edition k of b, most recent
// first and at most limit of them: who made each, through which surface, when,
// and the revisions around it.
func (h *blockHistory) EditionHistory(ctx context.Context, doc change.DocInfo, b *model.Block, k model.EditionKey, limit int) ([]change.HistoryEntry, error) {
	hist := h.open(ctx)
	if hist == nil {
		return nil, nil
	}
	docKey, edition, ok := h.key(doc, b, k)
	if !ok {
		return nil, nil
	}
	rows, err := hist.Edition(ctx, docKey, change.BlockKey(b), edition, limit)
	if err != nil {
		return nil, err
	}
	out := make([]change.HistoryEntry, 0, len(rows))
	for _, r := range rows {
		e := change.HistoryEntry{Record: r.Op, Before: r.Before, After: r.After, Basis: r.Basis, Origin: r.Origin, At: r.At}
		// An edit made outside kapi has no author anybody knows.
		if r.Actor != "" && r.Actor != history.ActorExternal {
			e.Actor = &change.Actor{Kind: change.ActorKind(r.Actor), Name: r.ActorName, Session: r.Session}
		}
		out = append(out, e)
	}
	return out, nil
}
