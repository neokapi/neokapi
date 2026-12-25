package state

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"
)

// wording is what the ledger and the views hold on the words and the translation of
// one text, whatever key each is filed under. Equal texts share it.
type wording struct {
	// entries are in the order they were recorded.
	entries []Entry
	// latest is the index of the last entry of each slot, and ids that of each id.
	latest map[slot]int
	ids    map[string]int
	// said has Entry.said of the entries that were asked for it.
	said map[string]string
	// rows is the view of every checkout: the pin of each key it has.
	rows map[string]map[string]pin
}

// slot is where entries on one wording follow each other: a key, or a place beside
// the entries under that key (Entry.Beside).
type slot struct{ unit, beside string }

// at returns the last entry of a slot, a withdrawal included.
func (on *wording) at(f slot) (Entry, bool) {
	i, ok := on.latest[f]
	if !ok {
		return Entry{}, false
	}
	return on.entries[i], true
}

// under returns the entry that answers under a key, a withdrawal included.
func (on *wording) under(unit string) (Entry, bool) { return on.at(slot{unit: unit}) }

// entry returns the entry with an id.
func (on *wording) entry(id string) (Entry, bool) {
	i, ok := on.ids[id]
	if !ok {
		return Entry{}, false
	}
	return on.entries[i], true
}

// slot returns where an entry is filed.
func (e Entry) slot() slot { return slot{e.State.Unit, e.Beside} }

// answering lists the entries that answer in their slot, withdrawals included, in the
// order they were recorded.
func (on *wording) answering() iter.Seq2[slot, *Entry] {
	return func(yield func(slot, *Entry) bool) {
		for i := range on.entries {
			e := &on.entries[i]
			if f := e.slot(); on.latest[f] == i && !yield(f, e) {
				return
			}
		}
	}
}

// inForce lists the ids of the entries that hold decision and answer in their slot,
// other than the one under unit. One that stands beside that comes first: somebody can
// have decided several equal texts in one moment, and then this one is the text's own.
func (on *wording) inForce(unit string, decision UnitState) []string {
	var out []string
	for f, e := range on.answering() {
		if f == (slot{unit: unit}) || e.Revoked || !sameDecision(e.State, decision) {
			continue
		}
		if f.unit == unit {
			out = slices.Insert(out, 0, e.ID)
		} else {
			out = append(out, e.ID)
		}
	}
	return out
}

// says returns what an entry says apart from its key.
func (on *wording) says(e *Entry) string {
	said, ok := on.said[e.ID]
	if !ok {
		said = e.said()
		on.said[e.ID] = said
	}
	return said
}

// pinned returns the entry a pinned row at unit names, with the key the text has
// now. holds is false where that decision has ended in its place, or where a decision
// under the key the text has is in dispute with it. The later entry was made in
// another checkout, and nothing says which of the equal texts it is about. The row
// holds nothing either where the entry was withdrawn, and own is empty where the
// ledger does not have it.
func (on *wording) pinned(unit string, at pin) (own Entry, holds bool) {
	own, ok := on.entry(at.entry)
	if !ok {
		return Entry{}, false
	}
	filed, now := own.slot(), slot{unit: unit}
	holds = !own.Revoked &&
		!on.later(filed, at.entry, func(e *Entry) bool { return e.Revoked || !e.State.sameVerdict(own.State) }) &&
		(filed == now || !on.later(now, at.over, func(e *Entry) bool { return e.contradicts(own.State) }))
	own.State.Unit = unit
	return own, holds
}

// later reports whether is holds for an entry of a slot that was recorded after the one
// with an id, or for any entry of the slot where the ledger does not have that one.
func (on *wording) later(f slot, id string, is func(*Entry) bool) bool {
	after, ok := on.ids[id]
	if !ok {
		after = -1
	}
	for i := after + 1; i < len(on.entries); i++ {
		if e := &on.entries[i]; e.slot() == f && is(e) {
			return true
		}
	}
	return false
}

// contradicts reports whether e, which stands under the key a text has now, leaves
// nothing of the text's decision u, filed elsewhere, if both are about one text: it
// decides otherwise, or it withdraws u. A withdrawal of another decision says nothing
// about u.
func (e Entry) contradicts(u UnitState) bool {
	if e.Revoked {
		return sameDecision(e.State, u)
	}
	return !e.State.sameVerdict(u)
}

// applies returns the record in force at a key in a checkout: the one its view names
// there, or else the one that answers under the key.
func (on *wording) applies(checkout, unit string) (UnitState, bool) {
	if at := on.rows[checkout][unit]; at != (pin{}) {
		own, holds := on.pinned(unit, at)
		return own.State, holds
	}
	e, ok := on.under(unit)
	return e.State, ok && !e.Revoked
}

// wordings reads the ledger once for each wording that one write or one read names.
type wordings struct {
	w    *WorkStore
	read map[Pairing]*wording
	// notes are the notes that every checkout has of the equal texts of a document
	// (NoteEqualTexts).
	notes map[Key][]equalTexts
}

func (w *WorkStore) wordings() *wordings {
	return &wordings{w: w, read: map[Pairing]*wording{}, notes: map[Key][]equalTexts{}}
}

// words returns p without its key's unit, which equal texts share.
func words(p Pairing) Pairing {
	p.Key.Unit = ""
	return p
}

// on reads what the ledger and the views hold on the words and the translation of p.
func (r *wordings) on(ctx context.Context, p Pairing) (*wording, error) {
	if on, ok := r.read[words(p)]; ok {
		return on, nil
	}
	on := &wording{latest: map[slot]int{}, ids: map[string]int{}, said: map[string]string{}, rows: map[string]map[string]pin{}}
	variant, _ := p.Key.Variant.MarshalText()
	pair := []any{p.Key.Scope, p.Basis, p.ContentHash, string(variant), p.TargetHash, p.Revision}
	rows, err := r.w.db.QueryContext(ctx, `
SELECT id, unit, actor, recorded_at, revoked, beside, payload FROM unit_decision
 WHERE scope = ? AND basis = ? AND content_hash = ? AND variant = ? AND target_hash = ? AND revision = ?
 ORDER BY recorded_at, rowid`, pair...)
	if err != nil {
		return nil, fmt.Errorf("state: read the entries on a text: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e Entry
		var unit, stamp, payload string
		if err := rows.Scan(&e.ID, &unit, &e.Actor, &stamp, &e.Revoked, &e.Beside, &payload); err != nil {
			return nil, fmt.Errorf("state: scan an entry on a text: %w", err)
		}
		e.Recorded, _ = time.Parse(entryTimeLayout, stamp)
		if err := json.Unmarshal([]byte(payload), &e.State); err != nil {
			return nil, &UnreadableError{Scope: p.Key.Scope, Unit: strings.Clone(unit), Err: err}
		}
		e.State.Unit = strings.Clone(unit)
		on.latest[e.slot()], on.ids[e.ID] = len(on.entries), len(on.entries)
		on.entries = append(on.entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("state: read the entries on a text: %w", err)
	}
	views, err := r.w.db.QueryContext(ctx, `
SELECT checkout, unit, entry, over_entry FROM unit_view
 WHERE scope = ? AND basis = ? AND content_hash = ? AND variant = ? AND target_hash = ? AND revision = ?`, pair...)
	if err != nil {
		return nil, fmt.Errorf("state: read the views on a text: %w", err)
	}
	defer views.Close()
	for views.Next() {
		var checkout, unit string
		var at pin
		if err := views.Scan(&checkout, &unit, &at.entry, &at.over); err != nil {
			return nil, fmt.Errorf("state: scan a view on a text: %w", err)
		}
		if on.rows[checkout] == nil {
			on.rows[checkout] = map[string]pin{}
		}
		on.rows[checkout][unit] = at
	}
	if err := views.Err(); err != nil {
		return nil, fmt.Errorf("state: read the views on a text: %w", err)
	}
	r.read[words(p)] = on
	return on, nil
}

// repeat reports whether a checkout of the project is known to hold more than one
// text with the words and the translation of p, one of them at p's key.
func (r *wordings) repeat(ctx context.Context, p Pairing) (bool, error) {
	on, err := r.on(ctx, p)
	if err != nil {
		return false, err
	}
	for _, units := range on.rows {
		if len(units) > 1 {
			return true, nil
		}
	}
	document := Key{Scope: p.Key.Scope, Variant: p.Key.Variant}
	groups, ok := r.notes[document]
	if !ok {
		if groups, err = r.w.equalTextsOfAll(ctx, document); err != nil {
			return false, err
		}
		r.notes[document] = groups
	}
	return slices.ContainsFunc(groups, func(g equalTexts) bool {
		return (g.Revision != "" || g.TargetHash != "") &&
			sameSource(UnitState{Basis: g.Basis, ContentHash: g.ContentHash}, UnitState{Basis: p.Basis, ContentHash: p.ContentHash}) &&
			slices.Contains(g.Units, p.Key.Unit)
	}), nil
}

// equalTextsOfAll reads the notes that the checkouts of the project have of the equal
// texts of one document.
func (w *WorkStore) equalTextsOfAll(ctx context.Context, document Key) ([]equalTexts, error) {
	rows, err := w.db.QueryContext(ctx, `SELECT id FROM checkout`)
	if err != nil {
		return nil, fmt.Errorf("state: read the checkouts: %w", err)
	}
	checkouts, err := scanTexts(rows)
	if err != nil {
		return nil, err
	}
	out := []equalTexts{}
	for _, checkout := range checkouts {
		groups, err := w.equalTextsOf(ctx, checkout, document.Scope, document.Variant)
		if err != nil {
			return nil, err
		}
		out = append(out, groups...)
	}
	return out, nil
}
