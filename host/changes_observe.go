package host

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/state"
)

// editObserver records what a read of a project's document finds changed
// outside kapi (change.Observer). It compares each edition the read shows
// with the changes the block history records for it. An edition whose
// revision no recorded change left was changed by something that recorded
// nothing: a person's editor, a tool that writes files. The read records each
// such edition as one transition of an observed content.edit for the
// document, with the actor history.ActorExternal and the origin observed,
// hash-only.
//
// A revision an earlier recorded change left is explained, whatever was
// recorded after it: the history is shared by every branch of the checkout,
// and a checkout of another branch brings back what was written there. So a
// branch switch records nothing, and "who wrote this" and a translation's
// basis are read from the change that left the revision (history.Store.Wrote).
//
// An edition the history has never recorded is left alone: its first record
// is whatever change kapi applies or observes after a change it recorded.
type editObserver struct {
	hist *blockHistory
	rec  change.Recorder
}

var _ change.Observer = (*editObserver)(nil)

// Observe implements change.Observer: it reads the latest recorded change to
// each edition of the document, once per read, and nothing when the project
// has no store or the document no recorded change.
func (o *editObserver) Observe(ctx context.Context, doc change.DocInfo) change.Observation {
	if r := o.read(ctx, doc); r != nil {
		return r
	}
	return nil
}

// read is Observe for the editions named, or for every edition when none is.
func (o *editObserver) read(ctx context.Context, doc change.DocInfo, editions ...string) *observedRead {
	hist := o.hist.open(ctx)
	if hist == nil {
		return nil
	}
	key := doc.Doc
	if !reconcile.IsDocumentKey(key) {
		key = o.hist.docs.Key(key)
	}
	rows, err := hist.Latest(ctx, key, editions...)
	if err != nil || len(rows) == 0 {
		return nil
	}
	latest := make(map[[2]string]history.Row, len(rows))
	for _, r := range rows {
		latest[[2]string{r.Block, r.Edition}] = r
	}
	return &observedRead{o: o, hist: hist, key: key, doc: doc, latest: latest}
}

// observedRead is one read the observer follows.
type observedRead struct {
	o      *editObserver
	hist   *history.Store
	key    string
	doc    change.DocInfo
	latest map[[2]string]history.Row
	found  []observedChange
	seen   map[[2]string]bool
	// now holds the revision of each edition the read showed.
	now map[[2]string]string
	// made holds, by edition and by the revision each left, the changes that
	// made the document's translations, once a change needed them.
	made map[string]map[string][]history.Row
	// writes holds the edits that name no source, once a change needed them.
	writes *loopWrites
}

// observedChange is an edition whose revision the latest recorded change to
// it did not leave.
type observedChange struct {
	at history.Reach
	t  change.Transition
}

// Saw compares each edition of b with the latest recorded change to it, and
// keeps the ones that change did not leave for Done to look up.
func (r *observedRead) Saw(b *model.Block, editions []model.EditionKey) {
	block := change.BlockKey(b)
	auth := b.EditionKeyOf(b.Authoritative(model.AuthorityPolicy{}))
	for _, k := range editions {
		k = b.EditionKeyOf(k)
		text, err := k.MarshalText()
		if err != nil || len(text) == 0 {
			continue
		}
		at := [2]string{block, string(text)}
		rev := model.EditionRevision(b, k)
		if r.now == nil {
			r.now = map[[2]string]string{}
		}
		r.now[at] = rev
		row, ok := r.latest[at]
		if !ok || r.seen[at] {
			continue
		}
		if row.After == rev {
			continue
		}
		if r.seen == nil {
			r.seen = map[[2]string]bool{}
		}
		r.seen[at] = true
		role := change.RoleDerived
		if k == auth {
			role = change.RoleAuthoritative
		}
		ch := change.EditionChange{
			Ref:       change.Ref{Doc: r.doc.Doc, Block: block, Edition: k},
			Role:      role,
			Key:       b.Key,
			BeforeRev: row.After,
			AfterRev:  rev,
			Block:     b,
		}
		r.found = append(r.found, observedChange{
			at: history.Reach{Block: block, Edition: string(text), Rev: rev},
			t:  change.Transition{EditionChange: ch},
		})
	}
}

// moved reports whether a translation changed because its block has another name
// now, which nobody edited: a text added above it renames every block below. The
// translation the block shows was written in this document under another name,
// or the one it no longer shows was made from another text.
func (r *observedRead) moved(ctx context.Context, f observedChange) bool {
	if f.t.Role != change.RoleDerived {
		return false
	}
	made, ok := r.made[f.at.Edition]
	if !ok {
		made = map[string][]history.Row{}
		rows, _ := r.hist.Made(ctx, r.key, f.at.Edition)
		for _, row := range rows {
			made[row.After] = append(made[row.After], row)
		}
		if r.made == nil {
			r.made = map[string]map[string][]history.Row{}
		}
		r.made[f.at.Edition] = made
	}
	if f.at.Rev != model.AbsentRevision {
		return len(made[f.at.Rev]) > 0 || r.movedEdit(ctx, f.at)
	}
	source := state.ReadSource(f.t.Block, model.LocaleID(r.o.hist.app.SourceLocale()))
	before := made[f.t.BeforeRev]
	return len(before) > 0 && !slices.ContainsFunc(before, func(row history.Row) bool { return source.HoldsBasis(row.Basis) })
}

// movedEdit reports whether an edit on record left the translation at another
// name, where the text had that name and has another now. A new record here
// would have the source the text has now, which can be another than the one the
// edit was made for. Only a text named by its place in the document takes
// another name, and where the read shows the translation at the other name as
// well, two texts have it.
func (r *observedRead) movedEdit(ctx context.Context, at history.Reach) bool {
	if r.writes == nil {
		r.writes = r.o.hist.app.newLoopWrites(ctx, r.o.hist.root)
	}
	if r.writes == nil || r.writes.open() == nil {
		return false
	}
	left := func(e history.Row) bool {
		return e.Block != at.Block && r.now[[2]string{e.Block, at.Edition}] != at.Rev
	}
	return slices.ContainsFunc(r.writes.editsWithoutSource(r.key, at.Edition, at.Rev), left) &&
		(reconcile.InList(at.Block) || r.writes.namesByPlace(r.key))
}

// Done records, as one observed edit of the document, the editions whose
// revision no recorded change left. It asks the history when the read ends
// rather than when it started, so a writer that recorded its own change while
// the read ran (kapi up committing a file the desktop is reading) explains
// that change. A record that fails leaves the read as it was: the next read
// finds the same transitions and records them.
func (r *observedRead) Done(ctx context.Context) {
	if err := r.record(ctx); err != nil {
		slog.Debug("record an edit made outside kapi", "doc", r.doc.Doc, "error", err)
	}
}

// govern puts the governing context in force now on each edit of a translation.
// Nothing checked the edit against it. A later draft of the text gets the edit
// as its earlier version only while the same context is in force. Without a
// context that can be resolved, an edit is recorded with none.
func (r *observedRead) govern(ctx context.Context, edits []change.Transition) {
	if reconcile.IsDocumentKey(r.doc.Doc) || !slices.ContainsFunc(edits, writesTranslation) {
		return
	}
	app, root, recipe := r.o.hist.app, r.o.hist.root, r.o.hist.recipe
	unresolved := func(err error) {
		slog.Debug("resolve the governing context of an edit made outside kapi", "doc", r.doc.Doc, "error", err)
	}
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		unresolved(err)
		return
	}
	contexts, err := app.projectContextFingerprints(ctx, recipe, proj, root)
	if err != nil {
		unresolved(err)
		return
	}
	defer contexts.close()
	point := app.unitGovernancePoint(root, VerifyUnit{SourcePath: filepath.Join(root, filepath.FromSlash(r.doc.Doc))})
	for i, t := range edits {
		if !writesTranslation(t) || t.Block == nil {
			continue
		}
		governing, err := contexts.forBlock(ctx, point, string(t.Ref.Edition.Locale), t.Block)
		if err != nil {
			unresolved(err)
			return
		}
		edits[i].Governing = governing.fingerprint
	}
}

// record is Done with the error of a record that failed.
func (r *observedRead) record(ctx context.Context) error {
	if len(r.found) == 0 {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	asks := make([]history.Reach, len(r.found))
	for i, f := range r.found {
		asks[i] = f.at
	}
	reached, err := r.hist.Reached(ctx, r.key, asks)
	if err != nil {
		return fmt.Errorf("read the changes that the edit may repeat: %w", err)
	}
	var transitions []change.Transition
	for _, f := range r.found {
		if _, explained := reached[f.at]; !explained && !r.moved(ctx, f) {
			transitions = append(transitions, f.t)
		}
	}
	if len(transitions) == 0 {
		return nil
	}
	r.govern(ctx, transitions)
	_, err = r.o.rec.Record(ctx, change.Record{
		Actor:       change.Actor{Kind: change.ActorKind(history.ActorExternal)},
		Origin:      history.OriginObserved,
		Docs:        []change.DocResult{{Doc: r.doc.Doc, Home: "file"}},
		Transitions: transitions,
	})
	return err
}
