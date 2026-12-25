package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/storage"
)

// A row of a checkout's view points at a pairing, and the latest entry under
// that key and pair answers for it. Two texts with the same words and the same
// translation can use one key in turn, so that entry can be the other one's. A
// pin names the entry the row's own text has.
type pin struct {
	// entry is the id of the text's own entry, filed under a key it had before.
	entry string
	// over is the id of the other text's entry, which answers under the key.
	over string
}

// viewRow is one row of a checkout's view.
type viewRow struct {
	pairing Pairing
	pin     pin
}

// pins reads the pinned rows of this checkout's view, those of the document
// scope names or, where it is empty, all of them.
func (w *WorkStore) pins(ctx context.Context, scope string) ([]viewRow, error) {
	document, args := "", []any{w.checkout}
	if scope != "" {
		document, args = "AND scope = ? ", append(args, scope)
	}
	rows, err := w.db.QueryContext(ctx, `
SELECT scope, unit, variant, content_hash, target_hash, basis, revision, entry, over_entry FROM unit_view
 WHERE checkout = ? `+document+`AND entry <> ''
 ORDER BY scope, unit, variant`, args...)
	if err != nil {
		return nil, fmt.Errorf("state: read pinned decisions: %w", err)
	}
	defer rows.Close()
	var out []viewRow
	for rows.Next() {
		var r viewRow
		var variant string
		p := &r.pairing
		if err := rows.Scan(&p.Key.Scope, &p.Key.Unit, &variant, &p.ContentHash, &p.TargetHash, &p.Basis, &p.Revision, &r.pin.entry, &r.pin.over); err != nil {
			return nil, fmt.Errorf("state: scan pinned decision: %w", err)
		}
		if err := p.Key.Variant.UnmarshalText([]byte(variant)); err != nil {
			return nil, fmt.Errorf("state: parse variant %q: %w", variant, err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// pinAt returns the pin of this checkout's view at a pairing, if it has one.
func (w *WorkStore) pinAt(ctx context.Context, p Pairing) (pin, bool, error) {
	variant, _ := p.Key.Variant.MarshalText()
	var at pin
	err := w.db.QueryRowContext(ctx, `
SELECT entry, over_entry FROM unit_view
 WHERE checkout = ? AND scope = ? AND unit = ? AND variant = ?
   AND content_hash = ? AND target_hash = ? AND basis = ? AND revision = ? AND entry <> ''`,
		w.checkout, p.Key.Scope, p.Key.Unit, string(variant), p.ContentHash, p.TargetHash, p.Basis, p.Revision).Scan(&at.entry, &at.over)
	if errors.Is(err, sql.ErrNoRows) {
		return pin{}, false, nil
	}
	if err != nil {
		return pin{}, false, fmt.Errorf("state: read a pinned decision: %w", err)
	}
	return at, true, nil
}

// pinned returns the entry a pinned row names, with the key the text has now.
// holds is false where a later entry with another verdict stands under the key
// the entry is filed by or under the key the text has. That entry was made in
// another checkout, and nothing says which of the equal texts it is about. The
// row holds nothing either, and own is empty, where the ledger does not have the
// entry.
func (w *WorkStore) pinned(ctx context.Context, r viewRow) (own Entry, holds bool, err error) {
	own, ok, err := w.entry(ctx, r.pin.entry)
	if err != nil || !ok {
		return Entry{}, false, err
	}
	holds = true
	filed := own.State.Pairing()
	own.State.Unit = r.pairing.Key.Unit
	for _, at := range []struct {
		pairing Pairing
		known   string
	}{{filed, r.pin.entry}, {r.pairing, r.pin.over}} {
		id, err := w.answering(ctx, at.pairing)
		if err != nil {
			return Entry{}, false, err
		}
		if id == at.known {
			continue
		}
		later, ok, err := w.entry(ctx, id)
		if err != nil {
			return Entry{}, false, err
		}
		if !ok || later.Revoked || !later.State.sameVerdict(own.State) {
			holds = false
		}
	}
	return own, holds, nil
}

// pinnedUnits lists the records of the pinned rows whose entry still holds.
func (w *WorkStore) pinnedUnits(ctx context.Context, scope string) ([]UnitState, error) {
	rows, err := w.pins(ctx, scope)
	if err != nil {
		return nil, err
	}
	var out []UnitState
	for _, r := range rows {
		own, holds, err := w.pinned(ctx, r)
		if err != nil {
			return nil, err
		}
		if holds {
			out = append(out, own.State)
		}
	}
	return out, nil
}

// LostDecision is a decision that a checkout had and that no longer counts there.
type LostDecision struct {
	// State is the record, with the key its text has. It holds the texts alone,
	// and no decision, when the ledger has the entry no longer.
	State UnitState
	// Missing reports that the ledger does not have the entry.
	Missing bool
}

// DropLost takes the decisions out of this checkout's view that no longer hold: a
// later one contradicts them, made in another checkout under a key that equal
// texts share, or their entry is not in the ledger. It returns them, for a caller
// to name. The ledger keeps what it has.
func (w *WorkStore) DropLost(ctx context.Context) ([]LostDecision, error) {
	rows, err := w.pins(ctx, "")
	if err != nil {
		return nil, err
	}
	var out []LostDecision
	for _, r := range rows {
		own, holds, err := w.pinned(ctx, r)
		if err != nil {
			return nil, err
		}
		if holds {
			continue
		}
		if err := w.dropView(ctx, r.pairing.Key); err != nil {
			return nil, err
		}
		if own.ID == "" {
			p := r.pairing
			own.State = UnitState{
				Scope: p.Key.Scope, Unit: p.Key.Unit, Variant: p.Key.Variant,
				ContentHash: p.ContentHash, TargetHash: p.TargetHash, Basis: p.Basis, Revision: p.Revision,
			}
		}
		out = append(out, LostDecision{State: own.State, Missing: own.ID == ""})
	}
	return out, nil
}

// entry reads one entry by its id.
func (w *WorkStore) entry(ctx context.Context, id string) (Entry, bool, error) {
	e := Entry{ID: id}
	var payload string
	err := w.db.QueryRowContext(ctx, `SELECT actor, revoked, payload FROM unit_decision WHERE id = ?`, id).Scan(&e.Actor, &e.Revoked, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, false, nil
	}
	if err != nil {
		return Entry{}, false, fmt.Errorf("state: read entry: %w", err)
	}
	if err := json.Unmarshal([]byte(payload), &e.State); err != nil {
		return Entry{}, false, fmt.Errorf("state: parse entry: %w", err)
	}
	return e, true, nil
}

// wording is what the ledger holds on one text's words and translation, under every
// key. An import reads it once for all the lines that share it.
type wording struct {
	// entries are in the order they were recorded.
	entries []Entry
	// latest is the index of the last entry under each key.
	latest map[string]int
}

// wordingOf reads the entries on the words and the translation of p.
func (w *WorkStore) wordingOf(ctx context.Context, p Pairing) (wording, error) {
	on := wording{latest: map[string]int{}}
	variant, _ := p.Key.Variant.MarshalText()
	rows, err := w.db.QueryContext(ctx, `
SELECT id, unit, revoked, payload FROM unit_decision
 WHERE scope = ? AND variant = ? AND content_hash = ? AND target_hash = ? AND basis = ? AND revision = ?
 ORDER BY recorded_at, rowid`,
		p.Key.Scope, string(variant), p.ContentHash, p.TargetHash, p.Basis, p.Revision)
	if err != nil {
		return on, fmt.Errorf("state: read the entries on a text: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e Entry
		var unit, payload string
		if err := rows.Scan(&e.ID, &unit, &e.Revoked, &payload); err != nil {
			return on, fmt.Errorf("state: scan an entry on a text: %w", err)
		}
		if err := json.Unmarshal([]byte(payload), &e.State); err != nil {
			return on, fmt.Errorf("state: parse entry: %w", err)
		}
		e.State.Unit = strings.Clone(unit)
		on.latest[e.State.Unit] = len(on.entries)
		on.entries = append(on.entries, e)
	}
	return on, rows.Err()
}

// under returns the latest entry under a key.
func (on wording) under(unit string) (Entry, bool) {
	i, ok := on.latest[unit]
	if !ok {
		return Entry{}, false
	}
	return on.entries[i], true
}

// names lists the keys other than unit under which decision is in force.
func (on wording) names(unit string, decision UnitState) []string {
	var out []string
	for name, i := range on.latest {
		if e := on.entries[i]; name != unit && !e.Revoked && sameDecision(e.State, decision) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// admits reports whether the ledger takes u, a record read in, under its key: it is
// later than the decision in force there, and nobody has withdrawn it there.
func (on wording) admits(u UnitState) bool {
	e, ok := on.under(u.Unit)
	switch {
	case !ok:
		return true
	case e.Revoked:
		return !sameDecision(e.State, u)
	}
	return Supersedes(u, e.State)
}

// has reports whether u's decision is the one that answers for its text after an
// import that adds nothing for it, where the row has the pin at.
func (on wording) has(u UnitState, at pin) bool {
	if at != (pin{}) {
		return len(on.names(u.Unit, u)) > 0
	}
	e, ok := on.under(u.Unit)
	return ok && !e.Revoked && sameDecision(e.State, u)
}

// pinFor returns the pin of u, a record read in from a snapshot. shown lists the
// decisions that the snapshot and this checkout's own rows have on texts with u's
// words and translation, and was is the pin the row has.
//
// The latest entry under u's key can be another decision, while the ledger has u's
// under another key:
//
//   - It is in force there. The pin names it. A rejection under u's key answers
//     over an approval all the same, unless shown has it, which makes it an equal
//     text's, or the row was pinned over it before.
//   - A later decision has taken its place there, and it never was under u's key.
//     The pin names it, so the text has no verdict, and DropLost returns it.
func (on wording) pinFor(u UnitState, shown []UnitState, was pin) pin {
	answers, has := on.under(u.Unit)
	if has && !answers.Revoked && sameDecision(answers.State, u) {
		return pin{}
	}
	if in := on.names(u.Unit, u); len(in) > 0 {
		if has && was.over == answers.ID {
			for _, name := range in {
				if on.entries[on.latest[name]].ID == was.entry {
					return was
				}
			}
		}
		if !has || answers.Revoked || u.approves() && !answers.State.approves() && !anothers(shown, u.Unit, answers.State) {
			return pin{}
		}
		return pin{entry: on.entries[on.latest[in[0]]].ID, over: answers.ID}
	}
	var out pin
	for _, e := range on.entries {
		if e.Revoked || !sameDecision(e.State, u) {
			continue
		}
		if e.State.Unit == u.Unit {
			return pin{}
		}
		later, _ := on.under(e.State.Unit)
		if (later.Revoked || !later.State.sameVerdict(u)) &&
			(!has || later.Revoked != answers.Revoked || !sameDecision(later.State, answers.State)) {
			out = pin{entry: e.ID, over: answers.ID}
		}
	}
	return out
}

// anothers reports whether shown has a decision on a text with another key than unit.
func anothers(shown []UnitState, unit string, decision UnitState) bool {
	return slices.ContainsFunc(shown, func(s UnitState) bool { return s.Unit != unit && sameDecision(s, decision) })
}

// sameDecision reports whether two records of one pair of texts are one
// decision, whatever key each is filed under.
func sameDecision(a, b UnitState) bool {
	return a.sameVerdict(b) && a.Decision.By == b.Decision.By && a.Decision.At == b.Decision.At && a.Updated == b.Updated
}

// filedOver notes, after a write in this checkout, the entry that answers now
// under the key of a pinned row. The write is known to be about the other text,
// so the pin keeps holding.
func filedOver(ctx context.Context, tx *storage.Tx, checkout string, u UnitState, actor string, revoked bool) error {
	id, err := Address(u, actor, revoked)
	if err != nil {
		return err
	}
	variant, _ := u.Variant.MarshalText()
	if _, err := tx.ExecContext(ctx, `
UPDATE unit_view SET over_entry = ?
 WHERE checkout = ? AND scope = ? AND unit = ? AND variant = ?
   AND content_hash = ? AND target_hash = ? AND basis = ? AND revision = ? AND entry <> ''`,
		id, checkout, u.Scope, u.Unit, string(variant), u.ContentHash, u.TargetHash, u.Basis, u.Revision); err != nil {
		return fmt.Errorf("state: note the entry over a pinned decision: %w", err)
	}
	return nil
}
