package state

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/storage"
)

// place is where the ledger files a decision on a text.
//
// A decision is about a text, and a key only says where it is filed. Two equal
// texts with equal translations have the same words, so a key and the words do not
// say which of them an entry is about, and a paragraph above them gives the first
// one the key the second has in another checkout. A decision is therefore filed
// where its text's own entry is. Where the text has none and its key holds an entry
// that is not known to be its own, the decision is filed beside that entry.
type place struct {
	unit string
	// beside is Entry.Beside of what is filed there, and apart that a new entry
	// stands beside the others under unit and is the first on its text.
	beside string
	apart  bool
	// own is the id of the entry the decision replaces, where that is known to be
	// about the same text.
	own string
	// over is the id of the entry under the key the text has, where that one is not
	// known to be the text's own.
	over string
	// doubted is the id of the entry the decision takes the place of without anything
	// saying that both are about one text. A checkout that has that entry keeps it
	// where agrees says that the verdicts are the same, and else has none.
	doubted string
	agrees  bool
}

// pinned reports whether the view has to name the entry filed there.
func (p place) pinned() bool { return p.over != "" }

// filing is one entry a decision writes, and where.
type filing struct {
	state UnitState
	at    place
	// named are the ids of the entries it replaces besides, which answer only for
	// rows that name them.
	named []string
}

// placeOf returns where a decision of this checkout on the text at u's pairing is
// filed, or with revoked its withdrawal.
func (r *wordings) placeOf(ctx context.Context, u UnitState, revoked bool) (place, error) {
	on, err := r.on(ctx, u.Pairing())
	if err != nil {
		return place{}, err
	}
	there, ok := on.under(u.Unit)
	if !ok || r.w.checkout == "" {
		return place{unit: u.Unit, own: there.ID}, nil
	}
	mine := on.rows[r.w.checkout]
	at, has := mine[u.Unit]
	if at != (pin{}) {
		out := place{unit: u.Unit, apart: true, over: there.ID}
		if _, holds := on.pinned(u.Unit, at); !holds {
			return out, nil
		}
		filed, _ := on.entry(at.entry)
		out.own = filed.ID
		if last, _ := on.at(filed.slot()); last.ID == filed.ID {
			out.unit, out.beside, out.apart = filed.State.Unit, filed.Beside, false
		}
		return out, nil
	}

	another := false
	for unit := range mine {
		if state, applies := on.applies(r.w.checkout, unit); applies && unit != u.Unit && sameDecision(state, there.State) {
			another = true
		}
	}
	switch {
	case has && !another, !revoked && !there.Revoked && sameDecision(there.State, u):
		return place{unit: u.Unit, own: there.ID}, nil
	case !has && another:
		return place{unit: u.Unit, apart: true, over: there.ID}, nil
	}
	if !another {
		if repeats, err := r.repeat(ctx, u.Pairing()); err != nil || !repeats {
			return place{unit: u.Unit, own: there.ID}, err
		}
	}
	return inDoubt(u, revoked, there), nil
}

// inDoubt returns where a decision is filed when nothing says whether there, the
// entry under its text's key, is about that text or about an equal one.
//
// An approval does not take the place of a rejection, and neither does the
// withdrawal of one. A rejection takes the place of an approval, and other checkouts
// then have neither.
func inDoubt(u UnitState, revoked bool, there Entry) place {
	agrees := !revoked && !there.Revoked && there.State.sameVerdict(u)
	if agrees || !there.Revoked && there.State.approves() && (revoked || !u.approves()) {
		return place{unit: u.Unit, doubted: there.ID, agrees: agrees}
	}
	return place{unit: u.Unit, apart: true, over: there.ID}
}

// arrival is what a line of a snapshot does: the entry it adds, if any, and the pin
// of the row it gives this checkout.
type arrival struct {
	at      place
	records bool
	row     pin
	// holds reports whether the text has the line's decision afterwards.
	holds bool
}

// arrive returns what reading in u does, a line of a snapshot. shown lists the
// decisions that the other lines and the rows this checkout keeps have on texts with
// u's words and translation.
//
// The latest entry under u's key can be another decision. The ledger can have u's in
// another slot:
//
//   - It is in force there. The row names it. A later rejection under u's key answers
//     over an approval all the same, unless shown has it, which makes it an equal
//     text's, or the row was pinned over it before. Where the text has equal ones and
//     this checkout had no decision on it, the rejection can be about one of them, and
//     neither answers.
//   - A later decision has taken its place there, and it never answered under u's
//     key. A row that names what took its place keeps that. Otherwise the row names
//     u's, so the text has no verdict, and DropLost returns it.
//   - It is in force there for other texts of shown, and it ended on one: somebody made
//     it on several texts in one moment. With a key that the ledger does not have, u can
//     be on the text where it ended. The row names that entry, so the text has no verdict.
//   - A later decision has taken its place under u's own key. That one answers, and
//     u counts as lost. Where the text has equal ones, it can be on one of them, so
//     the row names u's.
//
// The latest entry can also have u's decision, and be another text's: somebody decided
// both in one moment. Where another checkout has a pin over it, the row takes that one
// (pinnedOver).
//
// Otherwise u is new to the ledger. With own, u is on the text this checkout has at u's
// pair, and later than the decision it shows there, so u is filed as one made here.
// Without, the ledger takes u if it is later than the entry under its key, and the
// two are about one text. Where that entry is an equal text's, u is filed beside it.
// Where nothing says whose it is, the rules of a decision made here hold (inDoubt),
// and an approval that is not later than a rejection counts as lost.
func (r *wordings) arrive(ctx context.Context, u UnitState, shown []UnitState, own bool) (arrival, error) {
	on, err := r.on(ctx, u.Pairing())
	if err != nil {
		return arrival{}, err
	}
	there, has := on.under(u.Unit)
	was, held := on.rows[r.w.checkout][u.Unit]
	if was != (pin{}) && was.over == there.ID && slices.Contains(on.inForce(u.Unit, u), was.entry) {
		return arrival{row: was, holds: true}, nil
	}
	plain := arrival{at: place{unit: u.Unit, own: there.ID}, records: true, holds: true}
	if has && !there.Revoked && sameDecision(there.State, u) {
		if at, ok := on.pinnedOver(there, u); ok {
			return arrival{row: at, holds: true}, nil
		}
		plain.records = false
		return plain, nil
	}
	another := has && (was != (pin{}) && was.over == there.ID || anothers(shown, u.Unit, there.State))
	repeats := slices.ContainsFunc(shown, func(s UnitState) bool { return s.Unit != u.Unit })
	if has && !repeats {
		if repeats, err = r.repeat(ctx, u.Pairing()); err != nil {
			return arrival{}, err
		}
	}
	later := !has || Supersedes(u, there.State)
	rejected := has && !there.Revoked && !there.State.approves() && u.approves()
	left := arrival{at: place{unit: u.Unit}}

	if there.Revoked && sameDecision(there.State, u) {
		return left, nil
	}
	if e, ok := on.withdrawnBeside(u); ok {
		return arrival{row: pin{entry: e.ID, over: there.ID}}, nil
	}
	if at, ok := on.pinnedUnder(u); ok {
		return arrival{row: at, holds: true}, nil
	}
	if e, ended := on.replaced(u, there); ended && !has && on.surplus(u, shown) {
		return arrival{row: pin{entry: e.ID}}, nil
	}
	if in := on.inForce(u.Unit, u); len(in) > 0 {
		switch {
		case !has, !repeats && !another && (there.Revoked || rejected && later):
			return plain, nil
		case rejected && !another && !later && repeats && !held:
			return arrival{row: pin{entry: in[0]}}, nil
		case rejected && !another && !later:
			return left, nil
		}
		return arrival{row: pin{entry: in[0], over: there.ID}, holds: true}, nil
	}
	if e, replaced := on.replaced(u, there); replaced {
		if last, _ := on.at(e.slot()); was == (pin{entry: last.ID, over: there.ID}) {
			return arrival{row: was}, nil
		}
		return arrival{row: pin{entry: e.ID, over: there.ID}}, nil
	}
	another = another && !on.twice(there.State, shown)
	earlier, had := on.had(u)
	switch {
	case !has:
		return plain, nil
	case had && (another || repeats):
		return arrival{row: pin{entry: earlier.ID, over: earlier.ID}}, nil
	case had:
		return left, nil
	case own:
		at, err := r.placeOf(ctx, u, false)
		return arrival{at: at, records: true, row: pin{over: at.over}, holds: true}, err
	case !another && !repeats:
		if !later && !there.Revoked {
			return left, nil
		}
		return plain, nil
	}
	id, err := Address(u, u.Decision.By, false)
	if err != nil {
		return arrival{}, err
	}
	beside := arrival{
		at: place{unit: u.Unit, apart: true, over: there.ID}, records: true,
		row: pin{entry: id, over: there.ID}, holds: true,
	}
	switch {
	case another:
	case rejected && !later:
		beside.row.over, beside.holds = "", false
	case later:
		if at := inDoubt(u, false, there); !at.apart {
			return arrival{at: at, records: true, holds: true}, nil
		}
	}
	return beside, nil
}

// pinnedOver returns the pin that a checkout has over there, the latest entry under a
// key, for the same decision u. The text it has under the key is then another than the
// one there is about. The text that u came in with can be either. With the pin it loses
// its decision when either of the two ends.
func (on *wording) pinnedOver(there Entry, u UnitState) (pin, bool) {
	in := on.inForce(u.Unit, u)
	for _, checkout := range slices.Sorted(maps.Keys(on.rows)) {
		if row := on.rows[checkout][u.Unit]; row.over == there.ID && slices.Contains(in, row.entry) {
			return row, true
		}
	}
	return pin{}, false
}

// pinnedUnder returns the pin that a checkout has under u's key for u's decision, where
// that decision holds beside the latest entry there. Equal texts decided in one moment
// have the same decision, and this one is the text's own.
func (on *wording) pinnedUnder(u UnitState) (pin, bool) {
	for _, checkout := range slices.Sorted(maps.Keys(on.rows)) {
		row := on.rows[checkout][u.Unit]
		if row == (pin{}) {
			continue
		}
		if own, holds := on.pinned(u.Unit, row); holds && sameDecision(own.State, u) {
			return row, true
		}
	}
	return pin{}, false
}

// withdrawnBeside returns the entry that withdraws u's decision beside the one that
// answers under u's key.
func (on *wording) withdrawnBeside(u UnitState) (Entry, bool) {
	for f, e := range on.answering() {
		if f.unit == u.Unit && e.Revoked && sameDecision(e.State, u) {
			return *e, true
		}
	}
	return Entry{}, false
}

// surplus reports whether more texts of shown have u's decision than it is in force for
// here. A text under whose key it has ended is not one of them, unless it is in force
// beside the entry there.
func (on *wording) surplus(u UnitState, shown []UnitState) bool {
	in, under := 0, map[string]bool{}
	for f, e := range on.answering() {
		if !e.Revoked && sameDecision(e.State, u) {
			in++
			under[f.unit] = true
		}
	}
	texts := map[string]bool{u.Unit: true}
	for _, s := range shown {
		there, ok := on.under(s.Unit)
		if sameDecision(s, u) && (!ok || under[s.Unit] || !there.contradicts(u)) {
			texts[s.Unit] = true
		}
	}
	return len(texts) > in
}

// twice reports whether decision was made on several texts at once. Another text that
// has it then has its own, and that says nothing about an entry under a third key.
func (on *wording) twice(decision UnitState, shown []UnitState) bool {
	times := 0
	for _, s := range shown {
		if sameDecision(s, decision) {
			times++
		}
	}
	for checkout, units := range on.rows {
		here := 0
		for unit := range units {
			if u, ok := on.applies(checkout, unit); ok && sameDecision(u, decision) {
				here++
			}
		}
		times = max(times, here)
	}
	return times > 1
}

// had returns the entry of u's decision under u's key, if the ledger had it there.
func (on *wording) had(u UnitState) (Entry, bool) {
	i := slices.IndexFunc(on.entries, func(e Entry) bool {
		return !e.Revoked && e.slot() == slot{unit: u.Unit} && sameDecision(e.State, u)
	})
	if i < 0 {
		return Entry{}, false
	}
	return on.entries[i], true
}

// replaced returns the entry of u's decision in another slot, where a later one has
// taken its place there. That does not count where the ledger had the decision under
// u's key as well, or where there, which answers under that key, is what took its
// place.
func (on *wording) replaced(u UnitState, there Entry) (Entry, bool) {
	var out Entry
	if _, had := on.had(u); had {
		return out, false
	}
	for _, e := range on.entries {
		if e.Revoked || !sameDecision(e.State, u) {
			continue
		}
		last, _ := on.at(e.slot())
		if (last.Revoked || !last.State.sameVerdict(u)) &&
			(there.ID == "" || last.Revoked != there.Revoked || !sameDecision(last.State, there.State)) {
			out = e
		}
	}
	return out, out.ID != ""
}

// anothers reports whether shown has a decision on a text with another key than unit.
func anothers(shown []UnitState, unit string, decision UnitState) bool {
	return slices.ContainsFunc(shown, func(s UnitState) bool { return s.Unit != unit && sameDecision(s, decision) })
}

// record writes units into the ledger, each where its text's decision is filed
// (placeOf) and under every other name that decision has (underEveryName), and
// points this checkout's view at them. A withdrawal leaves the view to the caller.
//
// An entry that answers already is not written again.
func (w *WorkStore) record(ctx context.Context, r *wordings, units []UnitState, actor func(UnitState) string, origin EntryOrigin, revoked bool) error {
	stamp := w.clock()
	places := make([]place, len(units))
	for i, u := range units {
		var err error
		if places[i], err = r.placeOf(ctx, u, revoked); err != nil {
			return err
		}
	}
	filings, err := r.underEveryName(ctx, units, places, nil, revoked)
	if err != nil {
		return err
	}
	var entries []JournalEntry
	ids := make([]string, len(filings))
	for i, f := range filings {
		e, changes, err := r.entryFor(ctx, f, actor(f.state), origin, revoked)
		if err != nil {
			return err
		}
		if e.Recorded, ids[i] = stamp.UTC(), e.ID; changes {
			entries = append(entries, e)
		}
	}
	return w.write(ctx, entries, func(tx *storage.Tx) error {
		if w.checkout != "" && !revoked {
			for i, u := range units {
				row := viewRow{pairing: u.Pairing()}
				if places[i].pinned() {
					row.pin = pin{entry: ids[i], over: places[i].over}
				}
				if err := putView(ctx, tx, w.checkout, row, false); err != nil {
					return err
				}
			}
		}
		return w.settle(ctx, tx, filings, ids)
	})
}

// write records entries and changes the views, in one transaction or, with a
// journal, the entries first.
func (w *WorkStore) write(ctx context.Context, entries []JournalEntry, views func(*storage.Tx) error) error {
	if w.journal != nil && len(entries) > 0 {
		if err := w.journal.RecordEntries(ctx, entries); err != nil {
			return fmt.Errorf("state: record decisions: %w", err)
		}
		entries = nil
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: record decisions: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, e := range entries {
		if err := insertEntry(ctx, tx, e); err != nil {
			return err
		}
	}
	if err := views(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: record decisions: %w", err)
	}
	return nil
}

// settle makes the views follow filings, the entries with ids: a decision that
// replaces an entry on its own text, or one that is in doubt. The last decision on a
// text in a batch is the one that answers.
func (w *WorkStore) settle(ctx context.Context, tx *storage.Tx, filings []filing, ids []string) error {
	for i, f := range slices.Backward(filings) {
		for _, was := range append([]string{f.at.own}, f.named...) {
			if err := replaceEntry(ctx, tx, was, ids[i]); err != nil {
				return err
			}
		}
		if err := w.doubt(ctx, tx, f, ids[i]); err != nil {
			return err
		}
	}
	return nil
}

// replaceEntry moves what the views say of one entry to the entry that takes its
// place. The two are known to be about one text, so that holds in every checkout.
func replaceEntry(ctx context.Context, tx *storage.Tx, was, now string) error {
	if was == "" || was == now {
		return nil
	}
	for _, column := range []string{"entry", "over_entry"} {
		if _, err := tx.ExecContext(ctx, `UPDATE unit_view SET `+column+` = ? WHERE `+column+` = ? AND `+column+` <> ''`, now, was); err != nil {
			return fmt.Errorf("state: follow a decision that was replaced: %w", err)
		}
	}
	return nil
}

// doubt pins the rows of the other checkouts under f's key to the entry they had,
// where nothing says that f, filed as now, is about the same text. They keep it if f
// says the same. If the two differ, neither answers, and DropLost names the one they
// had.
func (w *WorkStore) doubt(ctx context.Context, tx *storage.Tx, f filing, now string) error {
	if f.at.doubted == "" || f.at.doubted == now {
		return nil
	}
	p := f.state.Pairing()
	variant, _ := p.Key.Variant.MarshalText()
	if _, err := tx.ExecContext(ctx, `
UPDATE unit_view SET entry = ?, over_entry = ?
 WHERE checkout <> ? AND entry = '' AND scope = ? AND unit = ? AND variant = ?
   AND content_hash = ? AND target_hash = ? AND basis = ? AND revision = ?`,
		f.at.doubted, f.at.doubted, w.checkout, p.Key.Scope, p.Key.Unit, string(variant), p.ContentHash, p.TargetHash, p.Basis, p.Revision); err != nil {
		return fmt.Errorf("state: leave a decision in doubt: %w", err)
	}
	// The texts this checkout has beside the doubted entry are other ones.
	if _, err := tx.ExecContext(ctx, `
UPDATE unit_view SET over_entry = ?
 WHERE over_entry = ? AND entry <> over_entry
   AND entry IN (SELECT entry FROM unit_view WHERE checkout = ? AND over_entry = ?)`,
		now, f.at.doubted, w.checkout, f.at.doubted); err != nil {
		return fmt.Errorf("state: leave a decision in doubt: %w", err)
	}
	return nil
}

// underEveryName returns units, each where places files it, and after them the same
// records under every other key the decision they replace is filed by. Refile leaves
// a decision at the key its text had, where a checkout of another branch, or one
// that has not read the document since, still finds it. What replaces the decision
// has to reach it there too, or a withdrawn approval would answer again as soon as
// something reads the old key.
//
// Two equal texts decided in one moment look like one decision under two keys,
// so no copy decides for a text of its own:
//
//   - A record this checkout holds itself is another text's, and so is one that
//     units decides (otherNames, own). For a snapshot, lines has all of these.
//   - An approval replaces an approval there and never a rejection or a
//     withdrawal. Where two of units would leave a copy at one key, a rejection
//     goes before an approval. An approval of a snapshot has no copies.
//   - Where the decision they replace is in doubt (place.doubted), so is each of
//     the others that says the same.
//
// Under a key that has a later decision, only the pin of a row still reads the one
// they replace. No copy goes there, and the pin follows (filing.named).
func (r *wordings) underEveryName(ctx context.Context, units []UnitState, places []place, lines map[Pairing]bool, revoked bool) ([]filing, error) {
	out, own := make([]filing, len(units)), make(map[Pairing]bool, len(units))
	for i, u := range units {
		u.Unit = places[i].unit
		out[i] = filing{state: u, at: places[i]}
		if places[i].beside == "" && !places[i].apart {
			own[u.Pairing()] = true
		}
	}
	copies := map[Pairing]int{}
	for n, u := range units {
		on, err := r.on(ctx, u.Pairing())
		if err != nil {
			return nil, err
		}
		replaced, applied := on.applies(r.w.checkout, u.Unit)
		switch {
		case places[n].agrees, lines != nil && u.approves(),
			places[n].doubted == "" && u.approves() && (!applied || !replaced.approves()):
			continue
		}
		names, pinned := on.otherNames(u.Unit, places[n], r.w.checkout, revoked)
		for _, e := range pinned {
			if u.Unit = e.State.Unit; !own[u.Pairing()] && !lines[u.Pairing()] {
				out[n].named = append(out[n].named, e.ID)
			}
		}
		for _, name := range names {
			u.Unit = name.unit
			i, copied := copies[u.Pairing()]
			switch {
			case own[u.Pairing()], lines[u.Pairing()]:
			case !copied:
				copies[u.Pairing()] = len(out)
				out = append(out, filing{state: u, at: name})
			case !u.approves():
				out[i] = filing{state: u, at: name}
			}
		}
	}
	return out, nil
}

// otherNames lists the other keys under which the decision that at replaces answers
// too: decided the same way by the same person at the same time. A key that
// checkout's view gives to another text than the one under unit is not one of them.
// Where at replaces the text's own decision, neither is a key that any checkout has
// that decision under, beside the replaced one, because these are two texts decided in
// one moment. Neither is a key that has a later decision, and pinned lists the entries
// there that say the same, for the rows that name them.
func (on *wording) otherNames(unit string, at place, checkout string, revoked bool) (out []place, pinned []*Entry) {
	replaced, ok := on.entry(cmp.Or(at.own, at.doubted))
	if !ok {
		return nil, nil
	}
	others := map[string]bool{}
	for name, row := range on.rows[checkout] {
		if name == unit || row == (pin{}) {
			continue
		}
		others[row.entry] = true
		if at.doubted != "" && !revoked {
			others[row.over] = true
		}
	}
	for o := range on.rows {
		if at.own == "" {
			break
		}
		if has := on.named(o); slices.Contains(has, at.own) {
			for _, id := range has {
				others[id] = true
			}
		}
	}
	for i := range on.entries {
		e := &on.entries[i]
		f := e.slot()
		if row, has := on.rows[checkout][f.unit]; f.unit == unit || f.unit == at.unit || has && row == (pin{}) {
			continue
		}
		if others[e.ID] || on.says(e) != on.says(&replaced) {
			continue
		}
		switch {
		case f.beside != "" || on.latest[f] != i:
			if at.own != "" {
				pinned = append(pinned, e)
			}
		case at.doubted != "":
			out = append(out, place{unit: f.unit, doubted: e.ID})
		default:
			out = append(out, place{unit: f.unit, own: e.ID})
		}
	}
	return out, pinned
}

// named lists the ids of the entries that the rows of a checkout name, in no order.
func (on *wording) named(checkout string) []string {
	out := make([]string, 0, len(on.rows[checkout]))
	for unit, row := range on.rows[checkout] {
		if row == (pin{}) {
			e, _ := on.under(unit)
			row.entry = e.ID
		}
		out = append(out, row.entry)
	}
	return out
}

// entryFor renders a write of this checkout as the journal entry that records it,
// without its moment, and reports whether the write changes the ledger at all.
func (r *wordings) entryFor(ctx context.Context, f filing, actor string, origin EntryOrigin, revoked bool) (JournalEntry, bool, error) {
	id, err := Address(f.state, actor, revoked)
	if err != nil {
		return JournalEntry{}, false, err
	}
	on, err := r.on(ctx, f.state.Pairing())
	if err != nil {
		return JournalEntry{}, false, err
	}
	e := JournalEntry{ID: id, State: f.state, Actor: actor, Origin: origin, Revoked: revoked, Reassert: true, Beside: f.at.beside}
	if f.at.apart {
		e.Beside = id
	}
	_, e.Held = on.entry(id)
	// Re-asserting what already answers changes nothing.
	answers, _ := on.at(slot{f.state.Unit, e.Beside})
	return e, answers.ID != id, nil
}

// equalTextsOf reads the note a checkout has of the equal texts of a document
// (NoteEqualTexts).
func (w *WorkStore) equalTextsOf(ctx context.Context, checkout, scope string, variant model.EditionKey) ([]equalTexts, error) {
	value, _, err := w.readMeta(ctx, metaEqualTexts(checkout, scope, variant))
	if err != nil || value == "" {
		return nil, err
	}
	var groups []equalTexts
	if err := json.Unmarshal([]byte(value), &groups); err != nil {
		return nil, fmt.Errorf("state: read equal texts: %w", err)
	}
	return groups, nil
}

// scanTexts reads rows of one text column.
func scanTexts(rows *sql.Rows) ([]string, error) {
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, fmt.Errorf("state: scan a name: %w", err)
		}
		out = append(out, strings.Clone(s))
	}
	return out, errors.Join(rows.Err())
}
