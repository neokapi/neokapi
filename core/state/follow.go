package state

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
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
	// Written lists the source of each text kapi wrote a translation of, decided
	// or not, by the key it had then. It is asked where records disagree about
	// equal texts, and is nil where nothing keeps it.
	Written func() []UnitState
	// Held returns the source and the translation a key held at a time. It is
	// asked for a rejection that names neither, and is nil where nothing keeps
	// them.
	Held func(unit, at string) (UnitState, bool)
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
// A text and its translation can repeat. Where the document lost or gained one
// of them, nothing says which record belongs to which. Records that agree answer
// for the texts all the same. Records that disagree, an approval and a rejection,
// answer for none of them.
func Follow(records []UnitState, doc Document) Names {
	if len(records) == 0 {
		return Names{}
	}
	records = findable(records, doc.Held)
	first := make(map[string]int, len(doc.Units))
	for i, unit := range doc.Units {
		if _, twice := first[unit]; !twice {
			first[unit] = i
		}
	}
	torn := verdictsDisagree(records)
	if !torn && !slices.ContainsFunc(records, func(u UnitState) bool {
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
	var before map[string]string
	if torn && doc.Written != nil {
		before = sourcesBefore(records, doc.Written())
	}
	at := reconcile.Follow(recs, texts, before)
	n := Names{was: map[string]string{}, now: map[string]string{}}
	n.spare = spare(records, recs, texts, at)
	for r, u := range records {
		if at[r].At != reconcile.Lost && doc.Units[at[r].At] == u.Unit {
			continue
		}
		n.now[u.Unit] = ""
		if at[r].At != reconcile.Lost {
			n.now[u.Unit], n.was[doc.Units[at[r].At]] = doc.Units[at[r].At], u.Unit
		}
	}
	return n
}

// findable gives each rejection that names neither its source nor its
// translation the two its key held when it was made (Document.Held). It holds a
// text back, and has to be found by that text when another takes its key.
func findable(records []UnitState, held func(unit, at string) (UnitState, bool)) []UnitState {
	unnamed := func(u UnitState) bool { return u.RejectsUnknown() && !u.BasisKnown() }
	if held == nil || !slices.ContainsFunc(records, unnamed) {
		return records
	}
	records = slices.Clone(records)
	for i, u := range records {
		if !unnamed(u) {
			continue
		}
		if was, ok := held(u.Unit, u.DecidedAt()); ok {
			records[i].Basis, records[i].ContentHash, records[i].Revision = was.Basis, was.ContentHash, was.Revision
		}
	}
	return records
}

// verdictsDisagree reports whether two records of equal texts with equal
// translations carry different verdicts.
func verdictsDisagree(records []UnitState) bool {
	verdicts := map[reconcile.Record]string{}
	for _, u := range records {
		rec, verdict := u.record(), u.Decision.ReviewState
		if rec.Source == "" || verdict == "" {
			continue
		}
		rec.Key = ""
		if other, ok := verdicts[rec]; ok && other != verdict {
			return true
		}
		verdicts[rec] = verdict
	}
	return false
}

// sourcesBefore names the source of each text kapi wrote a translation of, by
// the key it had, for reconcile.Follow. It is nil where a record holds another
// source under a key than was written there: the records then have the names of
// another shape of the document than the writes do.
func sourcesBefore(records, written []UnitState) map[string]string {
	before := make(map[string]string, len(written))
	made := make(map[string]UnitState, len(written))
	for _, u := range written {
		before[u.Unit], made[u.Unit] = u.record().Source, u
	}
	if slices.ContainsFunc(records, func(u UnitState) bool {
		w, ok := made[u.Unit]
		return ok && u.record().Source != "" && !sameSource(u, w)
	}) {
		return nil
	}
	return before
}

// verdictsDiffer reports whether two of the records at group carry different
// verdicts. One nobody decided carries none.
func verdictsDiffer(records []UnitState, group []int) bool {
	verdict := ""
	for _, r := range group {
		v := records[r].Decision.ReviewState
		if v != "" && verdict != "" && v != verdict {
			return true
		}
		verdict = cmp.Or(verdict, v)
	}
	return false
}

// spare takes the records off their blocks whose match is a guess and whose
// verdicts differ (at), and lists the records that say nothing any more: those,
// and the ones left over where the document holds fewer of a text than there
// are records.
func spare(records []UnitState, recs []reconcile.Record, texts []reconcile.Text, at []reconcile.Match) []string {
	groups := map[int][]int{}
	for r, m := range at {
		if m.Guess != 0 {
			groups[m.Guess] = append(groups[m.Guess], r)
		}
	}
	guesses := slices.Collect(maps.Values(groups))
	guesses = append(guesses, sourceless(recs, texts)...)

	off := map[int]bool{}
	for _, group := range guesses {
		if verdictsDiffer(records, group) {
			for _, r := range group {
				at[r].At, off[r] = reconcile.Lost, true
			}
		}
	}
	var held map[reconcile.Record]bool
	var out []string
	for r, m := range at {
		if m.At != reconcile.Lost {
			continue
		}
		if held == nil {
			held = pairsHeld(texts)
		}
		if off[r] || held[reconcile.Record{Source: recs[r].Source, Target: recs[r].Target}] {
			out = append(out, records[r].Unit)
		}
	}
	return out
}

// sourceless groups each record that names no source with every record of its
// translation, where the document holds fewer of those than records.
func sourceless(recs []reconcile.Record, texts []reconcile.Text) [][]int {
	byTarget := map[string][]int{}
	for _, rec := range recs {
		if rec.Source == "" && rec.Target != "" {
			byTarget[rec.Target] = nil
		}
	}
	if len(byTarget) == 0 {
		return nil
	}
	for r, rec := range recs {
		if group, ok := byTarget[rec.Target]; ok {
			byTarget[rec.Target] = append(group, r)
		}
	}
	held := map[string]int{}
	for _, t := range texts {
		for _, target := range t.Targets {
			held[target]++
		}
	}
	var out [][]int
	for target, group := range byTarget {
		if held[target] < len(group) {
			out = append(out, group)
		}
	}
	return out
}

// pairsHeld lists the pairs texts hold, by every form a record can name them
// by, and by the translation alone.
func pairsHeld(texts []reconcile.Text) map[reconcile.Record]bool {
	held := map[reconcile.Record]bool{}
	for _, t := range texts {
		for _, target := range t.Targets {
			if target != "" {
				held[reconcile.Record{Target: target}] = true
			}
			for _, source := range t.Source {
				held[reconcile.Record{Source: source, Target: target}] = true
			}
		}
	}
	return held
}

// Translated is a translated file beside its source: for each block of the
// file, in order, its key there, the place of the source block it pairs with by
// key or by position (reconcile.Lost for none), and the revision of the
// translation it holds.
type Translated struct {
	Units    []string
	Paired   []int
	Revision func(i int) string
	// Source reads the source text the file itself holds beside a translation,
	// and is nil for a file that holds translations alone.
	Source func(i int) Reading
	// Keyed says that the format names each text by a key of its own, as a JSON
	// catalog does, rather than by its place. Two texts with one key belong
	// together there, whatever else changed. The items of a list have a number in
	// their key, and are paired as the texts of any other format.
	Keyed bool
}

// Paired says which texts of a source the blocks of a translated file
// translate.
type Paired struct {
	// At is, for each block of the file, the index of the source block, or
	// reconcile.Lost for a translation of a text the source no longer holds.
	At []int
	// Guess marks the blocks of which nothing is recorded, between two others for
	// which more is known where the source holds more or fewer texts than the
	// file. The name alone gives such a block its pair, or none. The pair is good
	// enough to show, and says nothing for certain.
	Guess []bool
	// Outdated reports that the source changed its shape since the file was
	// written: it lost or renamed a text the file still translates, or has two
	// of its texts in another order.
	Outdated bool
}

// Records is what a project recorded of the translations of one document into
// one language. PairTranslations reads it where the pairs depend on it.
type Records struct {
	// Latest lists the decisions, and the latest write under each key.
	Latest func() []UnitState
	// Earlier lists the writes before those too, under no key. A text whose key
	// changed is recorded under the key it had, where the next write hides it.
	Earlier func() []UnitState
}

// once reads each list of the records at most once.
func (r Records) once() Records {
	return Records{Latest: sync.OnceValue(r.Latest), Earlier: sync.OnceValue(r.Earlier)}
}

// PairTranslations pairs the blocks of a translated file with its source by
// what is known of the text each translation was made from (reconcile.Pair).
// The file says it where it holds its source text. Else the records do. source
// is the document's own text now (ReadSource).
//
// A block keeps the place file.Paired gives it where every text is where it was,
// and where nothing is known of it.
func PairTranslations(records Records, source Document, file Translated) Paired {
	if file.Keyed && (slices.ContainsFunc(source.Units, reconcile.InList) || slices.ContainsFunc(file.Units, reconcile.InList)) {
		return pairApart(records.once(), source, file)
	}
	asked := file.Source == nil && !(file.Keyed && !slices.Contains(file.Paired, reconcile.Lost))
	var known []UnitState
	if asked {
		known = naming(records.Latest())
	}
	readings := make([]*Reading, len(source.Units))
	read := func(i int) Reading {
		if readings[i] == nil {
			r := source.Read(i)
			readings[i] = &r
		}
		return *readings[i]
	}
	out := Paired{At: slices.Clone(file.Paired), Guess: make([]bool, len(file.Paired))}
	if !file.Keyed && file.Source == nil && len(source.Units) == len(file.Units) && whereMade(known, source.Units, read) {
		return out
	}
	if asked {
		known = append(known, naming(records.Earlier())...)
	}
	made := sourcesOf(known)
	if file.Keyed {
		out.byKey(made, source, read, file)
		return out
	}

	texts := make([]reconcile.Text, len(source.Units))
	held := map[string]bool{}
	for i, unit := range source.Units {
		texts[i] = read(i).text(unit)
		for _, form := range texts[i].Source {
			held[form] = true
		}
	}
	blocks := make([]reconcile.Translation, len(file.Paired))
	moved := false
	for i, place := range file.Paired {
		var here []string
		if place != reconcile.Lost {
			here = texts[place].Source
		}
		from, elsewhere := madeOf(file.sources(i, made), here, func(f string) bool { return held[f] })
		blocks[i] = reconcile.Translation{Key: file.Units[i], Paired: place, Source: from}
		moved = moved || elsewhere
	}
	if moved {
		out.At = reconcile.Pair(texts, blocks)
	}
	certain := make([]bool, len(blocks))
	for i, place := range out.At {
		if place == reconcile.Lost {
			continue
		}
		certain[i] = slices.Contains(texts[place].Source, blocks[i].Source)
		if !certain[i] && file.Source != nil && file.Units[i] != source.Units[place] {
			// Neither its key nor the source it holds is this block's.
			out.At[i] = reconcile.Lost
		}
	}
	out.guess(certain, len(source.Units), func(i int) bool { return blocks[i].Source != "" })
	last := -1
	for i, place := range out.At {
		switch {
		case out.Guess[i]:
		case place == reconcile.Lost:
			out.Outdated = out.Outdated || blocks[i].Source != ""
		default:
			out.Outdated = out.Outdated || place < last
			last = place
		}
	}
	return out
}

// pairApart pairs a file whose format names its texts by key and that has lists.
// The items of a list are counted, so they pair as the texts of a page do, and
// every other text by its key.
func pairApart(records Records, source Document, file Translated) Paired {
	out := Paired{At: make([]int, len(file.Units)), Guess: make([]bool, len(file.Units))}
	for _, items := range []bool{true, false} {
		texts, blocks := places(source.Units, items), places(file.Units, items)
		at := make(map[int]int, len(texts))
		for i, t := range texts {
			at[t] = i
		}
		part := Translated{
			Units:    make([]string, len(blocks)),
			Paired:   make([]int, len(blocks)),
			Revision: func(i int) string { return file.Revision(blocks[i]) },
			Keyed:    !items,
		}
		if file.Source != nil {
			part.Source = func(i int) Reading { return file.Source(blocks[i]) }
		}
		for i, b := range blocks {
			part.Units[i], part.Paired[i] = file.Units[b], reconcile.Lost
			if place, ok := at[file.Paired[b]]; ok {
				part.Paired[i] = place
			}
		}
		doc := Document{Units: make([]string, len(texts)), Read: func(i int) Reading { return source.Read(texts[i]) }}
		for i, t := range texts {
			doc.Units[i] = source.Units[t]
		}
		paired := PairTranslations(records, doc, part)
		for i, b := range blocks {
			out.At[b], out.Guess[b] = reconcile.Lost, paired.Guess[i]
			if paired.At[i] != reconcile.Lost {
				out.At[b] = texts[paired.At[i]]
			}
		}
		out.Outdated = out.Outdated || paired.Outdated
	}
	return out
}

// naming lists the records that name a translation and the source it was made
// from.
func naming(records []UnitState) []UnitState {
	return slices.DeleteFunc(slices.Clone(records), func(u UnitState) bool {
		return u.Revision == "" || (u.Basis == "" && u.ContentHash == "")
	})
}

// places lists the keys that are of an item in a list, or the ones that are not.
func places(units []string, items bool) []int {
	var out []int
	for i, unit := range units {
		if reconcile.InList(unit) == items {
			out = append(out, i)
		}
	}
	return out
}

// guess marks the pairs that are guesses. The blocks whose source is known cut
// both files into parts. In a part with as many blocks as texts each block is at
// its place. In another nothing says which block or text is the odd one, so the
// blocks nothing is recorded of are guesses. texts is the number of texts in the
// source.
func (p *Paired) guess(known []bool, texts int, recorded func(i int) bool) {
	from, place := -1, -1
	for i := 0; i <= len(known); i++ {
		next := texts
		if i < len(known) {
			if !known[i] {
				continue
			}
			next = p.At[i]
		}
		if i-from != next-place {
			for n := from + 1; n < i; n++ {
				p.Guess[n] = !recorded(n)
			}
		}
		from, place = i, next
	}
}

// whereMade reports whether every record names the text that has its key now.
func whereMade(records []UnitState, units []string, read func(int) Reading) bool {
	at := make(map[string]int, len(units))
	for i, unit := range units {
		if _, twice := at[unit]; !twice {
			at[unit] = i
		}
	}
	for _, u := range records {
		if i, ok := at[u.Unit]; !ok || !madeFrom(u, read(i)) {
			return false
		}
	}
	return true
}

// byKey completes the pairs of a file whose format names each text by a key.
// Two texts with one key stay together. A key the source no longer has was
// removed or renamed, and its translation goes to the text it was made from
// where that is under a key the file lacks.
func (p *Paired) byKey(made map[string][][]string, source Document, read func(int) Reading, file Translated) {
	if !slices.Contains(p.At, reconcile.Lost) {
		return
	}
	paired := make([]bool, len(source.Units))
	for _, place := range p.At {
		if place != reconcile.Lost {
			paired[place] = true
		}
	}
	free := map[string][]int{}
	for i, unit := range source.Units {
		if !paired[i] {
			for _, form := range read(i).text(unit).Source {
				free[form] = append(free[form], i)
			}
		}
	}
	for i, place := range p.At {
		if place != reconcile.Lost {
			continue
		}
		from, _ := madeOf(file.sources(i, made), nil, func(f string) bool { return len(free[f]) > 0 })
		p.Outdated = p.Outdated || from != ""
		if n := slices.IndexFunc(free[from], func(at int) bool { return !paired[at] }); n >= 0 {
			p.At[i] = free[from][n]
			paired[p.At[i]] = true
			free[from] = free[from][n+1:]
		}
	}
}

// sources lists the texts block i can have been made from, each in every form
// that names it. The same words can translate several texts.
func (f Translated) sources(i int, made map[string][][]string) [][]string {
	if f.Source != nil {
		return [][]string{f.Source(i).text("").Source}
	}
	return made[f.Revision(i)]
}

// sourcesOf lists, for each translation by its revision, the texts the records
// say it was made from, each once and in every form that names it.
func sourcesOf(records []UnitState) map[string][][]string {
	type pair struct{ revision, basis, contentHash string }
	out, seen := map[string][][]string{}, map[pair]bool{}
	for _, u := range records {
		if p := (pair{u.Revision, u.Basis, u.ContentHash}); !seen[p] {
			seen[p] = true
			out[u.Revision] = append(out[u.Revision], []string{named(u.Basis, ""), named("", u.ContentHash)})
		}
	}
	return out
}

// madeOf picks the source a translation was made from among those it can have,
// each in every form that names it, and reports whether that is a text that is
// elsewhere. The text at its place answers first, then one the document still
// holds.
func madeOf(sources [][]string, here []string, held func(string) bool) (form string, elsewhere bool) {
	for _, forms := range sources {
		if n := slices.IndexFunc(forms, func(f string) bool { return f != "" && slices.Contains(here, f) }); n >= 0 {
			return forms[n], false
		}
	}
	for _, forms := range sources {
		if n := slices.IndexFunc(forms, held); n >= 0 {
			return forms[n], true
		}
	}
	for _, forms := range sources {
		if n := slices.IndexFunc(forms, func(f string) bool { return f != "" }); n >= 0 {
			return forms[n], false
		}
	}
	return "", false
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
// under the keys their texts have now. A caller calls it before it records into a
// document whose blocks took other keys, where a new record's key may still hold
// a neighbor's.
//
// The entry that answers for a text is written again under its new key as it was
// made: the same decision, by the same person, at the same time. So is each
// rejection in force of another translation of the same source, which the next
// draft is told about. The old key keeps its entries, because a checkout on
// another branch may have the text there.
//
// A record whose text is gone stays at its key until another record needs it. A
// spare one leaves this checkout's view, so that the next decision about the
// texts it names is the only answer.
func (w *WorkStore) Refile(ctx context.Context, scope string, variant model.EditionKey, names Names) error {
	if len(names.was) == 0 && len(names.spare) == 0 {
		return nil
	}
	held, err := w.Priors(ctx, scope)
	if err != nil {
		return err
	}
	held = slices.DeleteFunc(held, func(u UnitState) bool { return u.Variant != variant })
	records := map[string]UnitState{}
	for _, u := range held {
		records[u.Unit] = u
	}
	ledger, err := w.EntriesInScope(ctx, scope)
	if err != nil {
		return err
	}
	ledger = slices.DeleteFunc(ledger, func(e Entry) bool { return e.State.Variant != variant })
	at := map[string]time.Time{}
	for _, e := range ledger {
		at[e.ID] = e.Recorded
	}
	texts := NewTextHistory(held, ledger)

	var entries []JournalEntry
	var moved []UnitState
	var left []Key
	for _, now := range slices.Sorted(maps.Keys(names.was)) {
		was := names.was[now]
		record, ok := records[was]
		if !ok {
			continue
		}
		// The history is latest first. It is written oldest first, so the entry
		// that answers for a text answers for it under its new key.
		inForce := texts.InForce(was)
		slices.Reverse(inForce)
		for _, e := range inForce {
			rejects := e.State.Decision.ReviewState == "rejected" && sameSource(e.State, record)
			if e.State.Pairing() != record.Pairing() && !rejects {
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

// TextHistory is the ledger on one document in one language, read by the text
// each entry is about. A text leaves its entries under every key it had
// (Refile), so an entry under a key can be about a text that has another key
// now.
type TextHistory struct {
	byUnit map[string][]Entry
	// answers names the keys of the records that each entry answers for, by what
	// the entry says apart from its key.
	answers map[string][]string
}

// NewTextHistory reads entries, latest first, beside the records a checkout
// holds on the same document.
func NewTextHistory(records []UnitState, entries []Entry) TextHistory {
	h := TextHistory{byUnit: map[string][]Entry{}, answers: map[string][]string{}}
	for _, e := range entries {
		h.byUnit[e.State.Unit] = append(h.byUnit[e.State.Unit], e)
	}
	for _, u := range records {
		i := slices.IndexFunc(h.byUnit[u.Unit], func(e Entry) bool { return e.State.Pairing() == u.Pairing() })
		if i >= 0 {
			said := h.byUnit[u.Unit][i].said()
			h.answers[said] = append(h.answers[said], u.Unit)
		}
	}
	return h
}

// said is an entry's content address without the key it is filed under.
func (e Entry) said() string {
	u := e.State
	u.Unit = ""
	id, _ := Address(u, e.Actor, e.Revoked)
	return id
}

// InForce lists the entries in force under the key unit, latest first: the
// latest on each pair, unless it withdraws a decision. It leaves out an entry
// that answers for another record and not for the one unit has.
func (h TextHistory) InForce(unit string) []Entry {
	var out []Entry
	seen := map[Pairing]bool{}
	for _, e := range h.byUnit[unit] {
		if seen[e.State.Pairing()] {
			continue
		}
		seen[e.State.Pairing()] = true
		of := h.answers[e.said()]
		if e.Revoked || (len(of) > 0 && !slices.Contains(of, unit)) {
			continue
		}
		out = append(out, e)
	}
	return out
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
// A record that names no source says nothing of it.
func sameSource(a, b UnitState) bool {
	if a.Basis != "" && b.Basis != "" {
		return a.Basis == b.Basis
	}
	return a.ContentHash != "" && a.ContentHash == b.ContentHash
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
