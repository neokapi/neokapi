package state

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
)

// Document is one document in one language as a reader holds it: the key the
// reader gives each block, in document order, and each block's reading. For
// the source approvals of a document the readings are of the source alone
// (ReadSource).
type Document struct {
	Units []string
	Read  func(i int) Reading
}

// Names says which record of a document each of its blocks answers to, where
// the blocks took other keys since the records were made. The zero value files
// every record under its own key.
type Names struct {
	// was is the recorded key of each block whose record was made under
	// another key, by the key the block has now.
	was map[string]string
	// now is the reverse, by recorded key, and holds "" for a record that
	// belongs to no block.
	now map[string]string
	// spare lists, by recorded key, the records whose pair fewer blocks hold
	// than records name.
	spare []string
}

// Recorded is the key a block's record is filed under, by the key the block has
// now. It is false for a block that no record belongs to: what is filed under
// its key is about another text.
func (n Names) Recorded(unit string) (string, bool) {
	if was, ok := n.was[unit]; ok {
		return was, true
	}
	_, left := n.now[unit]
	return unit, !left
}

// Now is the key the text of a record has now, by the key it was recorded
// under. It is false for a record that belongs to no block.
func (n Names) Now(recorded string) (string, bool) {
	if now, left := n.now[recorded]; left {
		return now, now != ""
	}
	return recorded, true
}

// Moved reports whether any record belongs elsewhere than under its key.
func (n Names) Moved() bool { return len(n.now) > 0 }

// Follow matches the records a project holds on one document in one language
// with the blocks of a fresh read of it, so that each record stays with the
// text it was made about when the document's blocks take other names
// (reconcile.Follow).
//
// It names the block a record is about and nothing more: the reader grades the
// record against that block (UnitState.Fresh), so following a text never
// approves anything.
//
// Where a text and its translation repeat and one of them was deleted, the
// records say the same of every one that is left. Records that agree answer for
// those. Records that disagree, an approval and a rejection, answer for none,
// because nothing says which of the texts went.
func Follow(records []UnitState, doc Document) Names {
	if len(records) == 0 {
		return Names{}
	}
	first := make(map[string]int, len(doc.Units))
	for i, unit := range doc.Units {
		if _, twice := first[unit]; !twice {
			first[unit] = i
		}
	}
	if !slices.ContainsFunc(records, func(u UnitState) bool {
		i, ok := first[u.Unit]
		return !ok || !u.inPlace(doc.Read(i))
	}) {
		return Names{}
	}

	recs := make([]reconcile.Record, len(records))
	for r, u := range records {
		recs[r] = u.record()
	}
	texts := make([]reconcile.Text, len(doc.Units))
	for i, unit := range doc.Units {
		texts[i] = doc.Read(i).text(unit)
	}
	at := reconcile.Follow(recs, texts)
	n := Names{was: map[string]string{}, now: map[string]string{}, spare: spare(records, recs, texts, at)}
	for r, i := range at {
		was := records[r].Unit
		if i != reconcile.Lost && doc.Units[i] == was {
			continue
		}
		n.now[was] = ""
		if i != reconcile.Lost {
			n.now[was], n.was[doc.Units[i]] = doc.Units[i], was
		}
	}
	return n
}

// spare lists the keys of the records whose pair fewer blocks hold than records
// name. Where those records carry different verdicts it takes them all off
// their blocks (at). A record that names no source, as an earlier release wrote
// for a rejection, stands for every text with its translation.
func spare(records []UnitState, recs []reconcile.Record, texts []reconcile.Text, at []int) []string {
	if !slices.Contains(at, reconcile.Lost) {
		return nil
	}
	holds := map[string][]int{}
	for i, t := range texts {
		for _, form := range slices.Concat(t.Source, t.Targets) {
			holds[form] = append(holds[form], i)
		}
	}
	on := map[int]int{}
	for r, i := range at {
		if i != reconcile.Lost {
			on[i] = r
		}
	}
	var out []string
	for r, i := range slices.Clone(at) {
		if i != reconcile.Lost {
			continue
		}
		rec := recs[r]
		held, differ := false, false
		var rivals []int
		for _, b := range holds[cmp.Or(rec.Source, rec.Target)] {
			if (rec.Source != "" && !slices.Contains(texts[b].Source, rec.Source)) || !slices.Contains(texts[b].Targets, rec.Target) {
				continue
			}
			held = true
			if o, taken := on[b]; taken {
				rivals = append(rivals, o)
				differ = differ || records[o].Decision.ReviewState != records[r].Decision.ReviewState
			}
		}
		if held {
			out = append(out, records[r].Unit)
		}
		for _, o := range rivals {
			if differ && at[o] != reconcile.Lost {
				at[o] = reconcile.Lost
				out = append(out, records[o].Unit)
			}
		}
	}
	return out
}

// Translated is a translated file beside its source: for each block of the
// file, in order, its key there, the place of the source block it pairs with by
// key or by position (reconcile.Lost for none), and the revision of the
// translation it holds.
type Translated struct {
	Units    []string
	Paired   []int
	Revision func(i int) string
}

// PairTranslations returns the source block each block of a translated file
// translates, by what the records say each translation was made from
// (reconcile.Pair). records are the project's on one document in one language:
// its decisions, and the writes its block history holds. source is the
// document's own text now (ReadSource).
//
// It returns file.Paired where the records find every text where they left it,
// and for a file they say nothing of.
func PairTranslations(records []UnitState, source Document, file Translated) []int {
	readings := make([]*Reading, len(source.Units))
	read := func(i int) Reading {
		if readings[i] == nil {
			r := source.Read(i)
			readings[i] = &r
		}
		return *readings[i]
	}
	at := make(map[string]int, len(source.Units))
	for i, unit := range source.Units {
		if _, twice := at[unit]; !twice {
			at[unit] = i
		}
	}
	made := make([]UnitState, 0, len(records))
	inPlace := true
	for _, u := range records {
		if u.Revision == "" || (u.Basis == "" && u.ContentHash == "") {
			continue
		}
		made = append(made, u)
		i, named := at[u.Unit]
		inPlace = inPlace && named && madeFrom(u, read(i))
	}
	if inPlace {
		return file.Paired
	}

	texts := make([]reconcile.Text, len(source.Units))
	held := map[string]bool{}
	for i, unit := range source.Units {
		texts[i] = read(i).text(unit)
		for _, form := range texts[i].Source {
			held[form] = true
		}
	}
	// form is the form the record names its source by that some block holds:
	// its revision, else its content hash, since a reader of another version
	// can take another revision of the same text.
	form := func(u UnitState) (string, bool) {
		for _, f := range []string{named(u.Basis, ""), named("", u.ContentHash)} {
			if f != "" && held[f] {
				return f, true
			}
		}
		return named(u.Basis, u.ContentHash), false
	}
	byRevision := map[string][]UnitState{}
	for _, u := range made {
		byRevision[u.Revision] = append(byRevision[u.Revision], u)
	}
	blocks := make([]reconcile.Translation, len(file.Paired))
	moved := false
	for i, place := range file.Paired {
		// The same words can translate several texts. The block the file pairs
		// with by place answers first, then a text the document still holds.
		blocks[i] = reconcile.Translation{Key: file.Units[i], Paired: place}
		found := false
		for _, u := range byRevision[file.Revision(i)] {
			f, holds := form(u)
			if place != reconcile.Lost && slices.Contains(texts[place].Source, f) {
				blocks[i].Source, found = f, false
				break
			}
			if holds && !found {
				blocks[i].Source, found = f, true
			} else if blocks[i].Source == "" {
				blocks[i].Source = f
			}
		}
		moved = moved || found
	}
	if !moved {
		return file.Paired
	}
	return reconcile.Pair(texts, blocks)
}

// madeFrom reports whether a reading holds the source the record names.
func madeFrom(u UnitState, r Reading) bool {
	return r.HoldsBasis(u.Basis) || (u.ContentHash != "" && u.ContentHash == r.ContentHash)
}

// inPlace reports whether a reading holds everything the record names.
func (s UnitState) inPlace(r Reading) bool {
	if !s.Fresh(r) {
		return false
	}
	return s.AIReview == nil || s.Decision.ReviewState != "" || s.AIReview.Fresh(r)
}

// record is what the record says its unit held, for reconcile.Follow: by
// revision where it carries one, by content hash where it does not. A
// pre-review of an undecided translation names the translation it judged.
func (s UnitState) record() reconcile.Record {
	target, targetHash := s.Revision, s.TargetHash
	if target == "" && targetHash == "" && s.AIReview != nil {
		target, targetHash = s.AIReview.Revision, s.AIReview.TargetHash
	}
	return reconcile.Record{
		Key:    s.Unit,
		Source: named(s.Basis, s.ContentHash),
		Target: named(target, targetHash),
	}
}

// text is what the reading holds, by every form a record may name it by.
func (r Reading) text(unit string) reconcile.Text {
	t := reconcile.Text{Key: unit}
	for _, basis := range append([]string{r.Basis}, r.Bases...) {
		if basis != "" && !slices.Contains(t.Source, named(basis, "")) {
			t.Source = append(t.Source, named(basis, ""))
		}
	}
	if r.ContentHash != "" {
		t.Source = append(t.Source, named("", r.ContentHash))
	}
	switch r.Revision {
	case "":
		// A reading of the source alone, which a source approval is about.
		t.Targets = []string{""}
	case model.AbsentRevision:
	default:
		t.Targets = []string{named(r.Revision, "")}
		if r.TargetHash != "" {
			t.Targets = append(t.Targets, named("", r.TargetHash))
		}
	}
	return t
}

// named keeps the two forms a record names content by apart: a revision, and
// the content hash of a record made before revisions.
func named(revision, hash string) string {
	switch {
	case revision != "":
		return "rev:" + revision
	case hash != "":
		return "hash:" + hash
	}
	return ""
}

// Refile files the records this checkout holds on one document in one language
// under the keys their texts have now. A caller that records into a document
// whose blocks took other keys calls it first, because a new record is filed
// under its block's key, which may still hold a neighbor's.
//
// The ledger is append-only, so the entries about a text are written again
// under its new key as they were made: the same decision, by the same person,
// at the same time. The entries under the old key stay in the ledger, because a
// checkout on another branch may have the text under that key.
//
// A record whose text the document no longer holds stays at its key until
// another text's record needs the key. A spare one leaves this checkout's view,
// so that what is decided next about the texts it names is the only answer.
func (w *WorkStore) Refile(ctx context.Context, scope string, variant model.EditionKey, names Names) error {
	if len(names.was) == 0 && len(names.spare) == 0 {
		return nil
	}
	held, err := w.Priors(ctx, scope)
	if err != nil {
		return err
	}
	records := map[string]UnitState{}
	for _, u := range held {
		if u.Variant == variant {
			records[u.Unit] = u
		}
	}
	history, err := w.EntriesInScope(ctx, scope)
	if err != nil {
		return err
	}
	// The history is latest first. It is written oldest first, so the entry
	// that answers for a text answers for it under its new key.
	slices.Reverse(history)
	byUnit := map[string][]Entry{}
	at := map[string]time.Time{}
	for _, e := range history {
		if e.State.Variant == variant {
			byUnit[e.State.Unit] = append(byUnit[e.State.Unit], e)
			at[e.ID] = e.Recorded
		}
	}

	var entries []JournalEntry
	var moved []UnitState
	var left []Key
	for _, now := range slices.Sorted(maps.Keys(names.was)) {
		was := names.was[now]
		record, ok := records[was]
		if !ok {
			continue
		}
		for _, e := range byUnit[was] {
			if !sameSource(e.State, record) {
				continue
			}
			u := e.State
			u.Unit = now
			id, err := Address(u, e.Actor, e.Revoked)
			if err != nil {
				return err
			}
			recorded, holds := at[id]
			if holds && !recorded.Before(e.Recorded) {
				continue
			}
			entries = append(entries, JournalEntry{
				ID: id, State: u, Actor: e.Actor, Origin: e.Origin, Revoked: e.Revoked,
				Recorded: e.Recorded, Reassert: holds, Held: holds,
			})
		}
		if err := w.moveRepeatedDrafts(ctx, record, now); err != nil {
			return err
		}
		left = append(left, record.Key())
		record.Unit = now
		moved = append(moved, record)
	}
	for _, unit := range names.spare {
		if record, ok := records[unit]; ok {
			left = append(left, record.Key())
		}
	}
	if len(entries) > 0 {
		if w.journal != nil {
			err = w.journal.RecordEntries(ctx, entries)
		} else {
			err = ApplyEntries(ctx, w.db, entries)
		}
		if err != nil {
			return fmt.Errorf("state: file decisions under their texts' names: %w", err)
		}
	}
	return w.moveViews(ctx, left, moved)
}

// moveRepeatedDrafts carries the count of drafts that repeated rejected
// wording (NoteRepeatedDraft) to the key the unit's text has now.
func (w *WorkStore) moveRepeatedDrafts(ctx context.Context, u UnitState, now string) error {
	to := u.Key()
	to.Unit = now
	for _, basis := range []string{u.Basis, u.ContentHash} {
		if basis == "" {
			continue
		}
		n, err := w.RepeatedDrafts(ctx, u.Key(), basis)
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		if _, err := w.db.ExecContext(ctx, `
INSERT INTO state_meta (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, metaRepeatedDrafts(to, basis), strconv.Itoa(n)); err != nil {
			return fmt.Errorf("state: carry repeated drafts of %s: %w", u.Unit, err)
		}
	}
	return nil
}

// sameSource reports whether two records of one unit are about one source text.
func sameSource(a, b UnitState) bool {
	if a.Basis != "" && b.Basis != "" {
		return a.Basis == b.Basis
	}
	return a.ContentHash == b.ContentHash
}

// moveViews takes the units in left out of this checkout's view and points it
// at the pairings of moved, in one transaction.
func (w *WorkStore) moveViews(ctx context.Context, left []Key, moved []UnitState) error {
	if w.checkout == "" || len(left) == 0 {
		return nil
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: move view rows: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, k := range left {
		variant, _ := k.Variant.MarshalText()
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM unit_view WHERE checkout = ? AND scope = ? AND unit = ? AND variant = ?`,
			w.checkout, k.Scope, k.Unit, string(variant)); err != nil {
			return fmt.Errorf("state: move view rows: %w", err)
		}
	}
	for _, u := range moved {
		if err := putView(ctx, tx, w.checkout, u.Pairing(), false); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: move view rows: %w", err)
	}
	return nil
}
