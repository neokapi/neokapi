package state

import (
	"context"
	"fmt"
)

// A row of a checkout's view points at a pairing, and the latest entry under
// that key and pair answers for it. Two texts with the same words and the same
// translation can use one key in turn, so that entry can be the other one's. A
// pin names the entry the row's own text has.
type pin struct {
	// entry is the id of the text's own entry, filed under a key it had before.
	entry string
	// over is the id of the other text's entry, which answers under the key. It is
	// entry itself where that is filed under the key too.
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

// pinnedUnits lists the records of the pinned rows whose entry still holds.
func (w *WorkStore) pinnedUnits(ctx context.Context, scope string) ([]UnitState, error) {
	rows, err := w.pins(ctx, scope)
	if err != nil {
		return nil, err
	}
	var out []UnitState
	read := w.wordings()
	for _, r := range rows {
		on, err := read.on(ctx, r.pairing)
		if err != nil {
			return nil, err
		}
		if own, holds := on.pinned(r.pairing.Key.Unit, r.pin); holds {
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
	read := w.wordings()
	for _, r := range rows {
		on, err := read.on(ctx, r.pairing)
		if err != nil {
			return nil, err
		}
		own, holds := on.pinned(r.pairing.Key.Unit, r.pin)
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

// sameDecision reports whether two records of one pair of texts are one
// decision, whatever key each is filed under.
func sameDecision(a, b UnitState) bool {
	return a.sameVerdict(b) && a.Decision.By == b.Decision.By && a.Decision.At == b.Decision.At && a.Updated == b.Updated
}
