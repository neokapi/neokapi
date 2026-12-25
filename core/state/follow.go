package state

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"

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
	// Equal lists the texts that had the words of another one when the records were
	// last filed, decided or not, and the texts beside them (WorkStore.EqualTexts).
	// It is asked where a record may belong to another text than the one with its
	// key, before Written, and is nil or empty where nobody noted them.
	Equal func() []UnitState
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
	// unsettled lists the ones among spare whose text may well be there still.
	unsettled []string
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

// Unsettled lists the keys of the records that answer for no text any more
// because the document has more or fewer texts with their words and translation
// than before, and the records of those disagree.
func (n Names) Unsettled() []string { return n.unsettled }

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
// A text and its translation can repeat, and one of two equal texts can have a
// record while the other has none. The equal texts of the last filing
// (Document.Equal) then stand beside the records, so one nobody decided keeps its
// place too.
//
// Where the document lost or gained one of them, nothing says which record
// belongs to which. Records that agree answer for the texts all the same, for as
// many as there are records. Records that disagree answer for none of them, and an
// equal text that was there and nobody decided disagrees with a verdict.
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
	m := newMatching(records, doc)
	open := m.equalsDiffer()
	moved := false
	for r, u := range records {
		if noted, ok := m.renewed[r]; ok {
			u = noted
		}
		i, ok := first[u.Unit]
		if moved = !ok || !u.inPlace(doc.Read(i)); moved {
			break
		}
	}
	if !open && !moved {
		return Names{}
	}

	var before map[string]string
	if len(m.equal) > 0 {
		before = sourcesBefore(m.unnoted(), m.equal)
	}
	if before != nil {
		m.addEqual()
	} else if open && doc.Written != nil {
		before = sourcesBefore(records, doc.Written())
	}
	all, recs := m.all, m.recs
	at := reconcile.Follow(recs, m.texts(), before)
	n := Names{was: map[string]string{}, now: map[string]string{}}
	n.spare, n.unsettled = spare(all, recs, m.texts(), at)
	recorded := make(map[string]bool, len(records))
	for _, u := range records {
		recorded[u.Unit] = true
	}
	n.unsettled = slices.DeleteFunc(n.unsettled, func(unit string) bool { return !recorded[unit] })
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

// EqualsDiffer reports whether the document holds, or held when its records were
// filed, equal texts with different verdicts or with a verdict on some of them
// only. The names of such texts do not say which one each record is about, so a
// caller that would file the records again has to match them (Follow) even where
// every name holds what it held.
func EqualsDiffer(records []UnitState, doc Document) bool {
	return newMatching(records, doc).equalsDiffer()
}

// HasEquals reports whether the document holds two equal texts, one of them
// decided. They are then worth a note (NoteEqualTexts).
func HasEquals(records []UnitState, doc Document) bool {
	m := newMatching(records, doc)
	return m.decided && slices.ContainsFunc(slices.Collect(maps.Values(m.count())), func(n equals) bool { return n.decided && n.now > 1 })
}

// matching is what Follow knows of the equal texts of a document.
type matching struct {
	// all are the records, and behind them the texts beside them that have none
	// (addEqual). recs says of each what its block held.
	all  []UnitState
	recs []reconcile.Record
	// equal is Document.Equal.
	equal []UnitState
	// renewed has the records whose text had another translation when they were
	// filed (renew), with that one.
	renewed map[int]UnitState
	// decided says that a record has a verdict.
	decided bool
	// texts is what each block of the document holds.
	texts func() []reconcile.Text
}

func newMatching(records []UnitState, doc Document) *matching {
	m := &matching{all: records, recs: make([]reconcile.Record, len(records)), renewed: map[int]UnitState{}}
	for r, u := range records {
		m.recs[r] = u.record()
		m.decided = m.decided || u.Decision.ReviewState != ""
	}
	m.texts = sync.OnceValue(func() []reconcile.Text {
		out := make([]reconcile.Text, len(doc.Units))
		for i, unit := range doc.Units {
			out[i] = doc.Read(i).text(unit)
		}
		return out
	})
	if m.decided && doc.Equal != nil {
		m.equal = doc.Equal()
		m.renew()
	}
	return m
}

// renew gives each record the translation its text had when the records were filed.
// A decision names the translation it is about, and a rejected text has another one
// once it was drafted again.
func (m *matching) renew() {
	if len(m.equal) == 0 {
		return
	}
	noted, sameWords := make(map[string]UnitState, len(m.equal)), m.sameWords()
	for _, u := range m.equal {
		noted[u.Unit] = u
	}
	for r, u := range m.all {
		n, ok := noted[u.Unit]
		if ok && u.Revision != "" && n.Revision != "" && n.Revision != model.AbsentRevision && sameWords(u, n) {
			m.recs[r].Target = named(n.Revision, n.TargetHash)
			if u.Revision != n.Revision {
				u.Revision, u.TargetHash = n.Revision, n.TargetHash
				m.renewed[r] = u
			}
		}
	}
}

// unnoted lists the records with words that the document has and the note of the equal
// texts hasn't. Where the note has other words under the key of one, it is about another
// version of the document (sourcesBefore). A record whose words are gone from the
// document, or are noted, doesn't say that. It can be the record of a text that is gone,
// which keeps its key (Refile), and another text can have the key by the next note.
func (m *matching) unnoted() []UnitState {
	same := sameForm(m.texts())
	has, noted := map[string]bool{}, map[string]bool{}
	for _, t := range m.texts() {
		if len(t.Source) > 0 {
			has[t.Source[0]] = true
		}
	}
	for _, u := range m.equal {
		noted[same(u.record()).Source] = true
	}
	return slices.DeleteFunc(slices.Clone(m.all), func(u UnitState) bool {
		source := same(u.record()).Source
		return !has[source] || noted[source]
	})
}

// sameWords reports whether two states are about the same source. Each of them can name
// it by another of its revisions (Reading.Bases), which the document tells.
func (m *matching) sameWords() func(a, b UnitState) bool {
	same := sameForm(m.texts())
	return func(a, b UnitState) bool {
		source := same(a.record()).Source
		return sameSource(a, b) || source != "" && source == same(b.record()).Source
	}
}

// recorded reports whether a noted text has a record. A record under its key can
// also be about a text that the document has lost since (Refile).
func (m *matching) recorded() func(UnitState) bool {
	at, sameWords := make(map[string]UnitState, len(m.all)), m.sameWords()
	for _, u := range m.all {
		at[u.Unit] = u
	}
	return func(noted UnitState) bool {
		u, ok := at[noted.Unit]
		return ok && (u.Basis == "" && u.ContentHash == "" || sameWords(u, noted))
	}
}

// pairOf is the words and the translation a record names.
func pairOf(r reconcile.Record) reconcile.Record {
	return reconcile.Record{Source: r.Source, Target: r.Target}
}

// equals counts the texts of one pair of words and translation: those the document
// had, as far as the records and the note say, and those it has now.
type equals struct {
	was, now int
	decided  bool
}

// count counts the equal texts of every pair a record names.
func (m *matching) count() map[reconcile.Record]equals {
	same := sameForm(m.texts())
	out, has := map[reconcile.Record]equals{}, m.recorded()
	for r, u := range m.all {
		if m.recs[r].Source == "" {
			continue
		}
		pair := pairOf(same(m.recs[r]))
		n := out[pair]
		n.was, n.decided = n.was+1, n.decided || u.Decision.ReviewState != ""
		out[pair] = n
	}
	for _, u := range m.equal {
		pair := pairOf(same(u.record()))
		if n, ok := out[pair]; ok && !has(u) {
			n.was++
			out[pair] = n
		}
	}
	for _, t := range m.texts() {
		if len(t.Source) == 0 || len(t.Targets) == 0 {
			continue
		}
		pair := reconcile.Record{Source: t.Source[0], Target: t.Targets[0]}
		if n, ok := out[pair]; ok {
			n.now++
			out[pair] = n
		}
	}
	return out
}

// equalsDiffer reports whether equal texts have different verdicts, or a verdict
// on some of them only, now or when the records were filed.
func (m *matching) equalsDiffer() bool {
	if !m.decided {
		return false
	}
	if verdictsDisagree(m.all) {
		return true
	}
	records := map[reconcile.Record]int{}
	same := sameForm(m.texts())
	for _, rec := range m.recs {
		records[pairOf(same(rec))]++
	}
	for pair, n := range m.count() {
		if n.decided && max(n.was, n.now) > records[pair] {
			return true
		}
	}
	return false
}

// sameForm writes the source and the translation of a record in the first form
// a text that holds them lists, so records of equal content compare as equal
// whichever form each of them names it by.
func sameForm(texts []reconcile.Text) func(reconcile.Record) reconcile.Record {
	source, target := map[string]string{}, map[string]string{}
	for _, t := range texts {
		for _, s := range t.Source {
			source[s] = t.Source[0]
		}
		for _, s := range t.Targets {
			target[s] = t.Targets[0]
		}
	}
	return func(r reconcile.Record) reconcile.Record {
		r.Source, r.Target = cmp.Or(source[r.Source], r.Source), cmp.Or(target[r.Target], r.Target)
		return r
	}
}

// addEqual puts the texts that were equal to one with a record beside the records.
// A text next to them that occurs once stands there too, so a match knows where
// each group of equal texts is. So does a text that had the translation of a decision
// when the text decided had another one already (renew): it can have the key of that
// text by now, and the decision isn't on it.
//
// A text with the words and no translation yet is one more of them where their
// verdicts differ: which of the equal texts a translated file leaves out is a guess
// of the reader that pairs it. Where there are more of those than the note knows of,
// beside texts that have the translation, the match is told so (reconcile.Text.Unsure).
func (m *matching) addEqual() {
	texts := m.texts()
	same := sameForm(texts)
	groups, has := map[reconcile.Record][]int{}, m.recorded()
	m.all, m.recs = slices.Clone(m.all), slices.Clone(m.recs)
	for r, rec := range m.recs {
		m.recs[r] = same(rec)
		groups[pairOf(m.recs[r])] = append(groups[pairOf(m.recs[r])], r)
	}
	former := make(map[reconcile.Record]bool, len(m.renewed))
	for r := range m.renewed {
		former[pairOf(same(m.all[r].record()))] = true
	}
	add := func(rec reconcile.Record) {
		m.all, m.recs = append(m.all, UnitState{Unit: rec.Key}), append(m.recs, rec)
	}
	times := map[string]int{}
	for _, t := range texts {
		if len(t.Source) > 0 {
			times[t.Source[0]]++
		}
	}
	var untranslated []reconcile.Record
	for _, u := range m.equal {
		rec := same(u.record())
		switch {
		case has(u) || rec.Source == "":
		case rec.Target == named(model.AbsentRevision, ""):
			untranslated = append(untranslated, rec)
		case len(groups[pairOf(rec)]) > 0:
			groups[pairOf(rec)] = append(groups[pairOf(rec)], len(m.recs))
			add(rec)
		case former[pairOf(rec)], rec.Target == "" && times[rec.Source] == 1:
			add(rec)
		}
	}
	differ := map[string][]string{}
	for pair, group := range groups {
		if pair.Source != "" && pair.Target != "" && verdictsDiffer(m.all, group) {
			differ[pair.Source] = append(differ[pair.Source], pair.Target)
		}
	}
	if len(differ) == 0 {
		return
	}
	for _, rec := range untranslated {
		if targets := differ[rec.Source]; len(targets) > 0 {
			rec.Target = slices.Min(targets)
			add(rec)
		}
	}
	left, without, translated := map[string]int{}, map[string]int{}, map[string]int{}
	for _, rec := range untranslated {
		left[rec.Source]++
	}
	for _, t := range texts {
		switch {
		case len(t.Source) == 0:
		case len(t.Targets) == 0:
			without[t.Source[0]]++
		case slices.Contains(differ[t.Source[0]], t.Targets[0]):
			translated[t.Source[0]]++
		}
	}
	texts = slices.Clone(texts)
	for i, t := range texts {
		if len(t.Targets) > 0 || len(t.Source) == 0 {
			continue
		}
		words := t.Source[0]
		texts[i].Targets = differ[words]
		texts[i].Unsure = translated[words] > 0 && without[words] > left[words]
	}
	m.texts = func() []reconcile.Text { return texts }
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

// sourcesBefore names the source of each text in written, by the key it had, for
// reconcile.Follow. It is nil where a record holds another source under a key than
// was written there: the records then have the names of another shape of the
// document than the writes do.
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
// verdicts. One nobody decided differs from one somebody did.
func verdictsDiffer(records []UnitState, group []int) bool {
	return slices.ContainsFunc(group, func(r int) bool {
		return records[r].Decision.ReviewState != records[group[0]].Decision.ReviewState
	})
}

// spare takes the records off their blocks whose match is a guess and whose
// verdicts differ (at), and lists the records that say nothing any more: those,
// and the ones left over where the document holds fewer of a text than there
// are records. A record counts there by the translation it names and by the one its
// text had since (renew). One whose text was written anew is left over too where
// another text has the words and the translation it names: it would pass to that one
// once nothing says any more that the two were different texts. unsettled lists the
// first kind alone.
func spare(records []UnitState, recs []reconcile.Record, texts []reconcile.Text, at []reconcile.Match) (out, unsettled []string) {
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
				at[r].At = reconcile.Lost
				if !off[r] {
					off[r], unsettled = true, append(unsettled, records[r].Unit)
				}
			}
		}
	}
	var held map[reconcile.Record]bool
	for r, m := range at {
		if m.At != reconcile.Lost && (recs[r].Source == "" || slices.Contains(texts[m.At].Source, recs[r].Source)) {
			continue
		}
		if held == nil {
			held = pairsHeld(texts)
		}
		if off[r] || held[pairOf(recs[r])] || held[pairOf(records[r].record())] {
			at[r].At, out = reconcile.Lost, append(out, records[r].Unit)
		}
	}
	return out, unsettled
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
	out.leftOver(certain, len(source.Units))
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

// MadeHere turns what somebody else holds of a document's translations into
// records of the translated file (Records): made lists each text they hold and
// its translation, and hash is the content hash of the translation in a block of
// the file (TargetHash).
//
// A text of theirs the document doesn't hold says nothing here, and neither does
// a translation the file doesn't hold. Two readers can give the codes of one
// translation other names. A translation with the same words therefore counts
// too, where all of theirs with those words are of one text.
func MadeHere(made []UnitState, source Document, file Translated, hash func(i int) string) []UnitState {
	if len(made) == 0 {
		return nil
	}
	held := map[string]bool{}
	for i, unit := range source.Units {
		for _, form := range source.Read(i).text(unit).Source {
			held[form] = true
		}
	}
	// original is what names a text of the document. A record made of it names no
	// key: which text has a key now says nothing of the file.
	type original struct{ basis, contentHash string }
	byRevision, byWords := map[string][]original{}, map[string][]original{}
	for _, u := range made {
		var from original
		switch {
		case u.Basis != "" && held[named(u.Basis, "")]:
			from.basis = u.Basis
		case u.ContentHash != "" && held[named("", u.ContentHash)]:
			from.contentHash = u.ContentHash
		default:
			continue
		}
		if u.Revision != "" {
			byRevision[u.Revision] = append(byRevision[u.Revision], from)
		}
		if u.TargetHash != "" && !slices.Contains(byWords[u.TargetHash], from) {
			byWords[u.TargetHash] = append(byWords[u.TargetHash], from)
		}
	}
	var out []UnitState
	for i := range file.Units {
		revision := file.Revision(i)
		from := byRevision[revision]
		if len(from) == 0 {
			if from = byWords[hash(i)]; len(from) != 1 {
				continue
			}
		}
		for _, of := range from {
			out = append(out, UnitState{Basis: of.basis, ContentHash: of.contentHash, Revision: revision})
		}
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

// leftOver settles the guesses of a file that holds a known translation of every
// text of the source, which has texts of them. A block nothing is recorded of
// translates none of those, so its text is gone from the source.
func (p *Paired) leftOver(known []bool, texts int) {
	translated := make([]bool, texts)
	for i, place := range p.At {
		if known[i] {
			translated[place] = true
		}
	}
	if texts == 0 || slices.Contains(translated, false) {
		return
	}
	for i := range p.Guess {
		if p.Guess[i] {
			p.At[i], p.Guess[i], p.Outdated = reconcile.Lost, false, true
		}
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
// The entry that answers for a text is written again under its new key, with its
// person and its time, and so is each rejection in force of another translation
// of the same source, for the next draft. The old key keeps its entries: a
// checkout on another branch may have the text there.
//
// Where another entry on the same pair answers under the new key already, it can be
// about an equal text, and nothing is written over it. The view names the entry that
// the moved text has instead (pin), when the verdicts agree or when this checkout
// has the equal text too, so the entry is known to be that one's. Otherwise nothing
// says whose it is. The text then has no decision, and Refile returns its record,
// with the key the text has now.
//
// A record whose text is gone stays at its key until another record needs it. A
// spare one leaves this checkout's view.
func (w *WorkStore) Refile(ctx context.Context, scope string, variant model.EditionKey, names Names) ([]UnitState, error) {
	if len(names.was) == 0 && len(names.spare) == 0 {
		return nil, nil
	}
	held, err := w.Priors(ctx, scope)
	if err != nil {
		return nil, err
	}
	held = slices.DeleteFunc(held, func(u UnitState) bool { return u.Variant != variant })
	records := map[string]UnitState{}
	for _, u := range held {
		records[u.Unit] = u
	}
	ledger, err := w.EntriesInScope(ctx, scope)
	if err != nil {
		return nil, err
	}
	ledger = slices.DeleteFunc(ledger, func(e Entry) bool { return e.State.Variant != variant })
	answering, byID := map[Pairing]Entry{}, map[string]Entry{}
	for _, e := range ledger {
		byID[e.ID] = e
		if _, later := answering[e.State.Pairing()]; !later && e.Beside == "" {
			answering[e.State.Pairing()] = e
		}
	}
	texts := NewTextHistory(held, ledger)
	pins, err := w.pins(ctx, scope)
	if err != nil {
		return nil, err
	}
	for _, r := range pins {
		if e, ok := byID[r.pin.entry]; ok && r.pairing.Key.Variant == variant {
			texts.has(r.pairing.Key.Unit, e)
			if last := answering[r.pairing]; last.Revoked && e.slot() == last.slot() {
				texts.has(r.pairing.Key.Unit, last)
			}
		}
	}

	var entries []JournalEntry
	var moved []viewRow
	var leftOut []UnitState
	var left []Key
	for _, now := range slices.Sorted(maps.Keys(names.was)) {
		was := names.was[now]
		record, ok := records[was]
		if !ok {
			continue
		}
		for _, e := range texts.InForce(was) {
			rejects := e.State.Decision.ReviewState == "rejected" && sameSource(e.State, record)
			if e.State.Pairing() != record.Pairing() && !rejects {
				continue
			}
			u := e.State
			u.Unit = now
			if _, taken := answering[u.Pairing()]; taken {
				continue
			}
			id, err := Address(u, e.Actor, e.Revoked)
			if err != nil {
				return nil, err
			}
			entries = append(entries, JournalEntry{
				ID: id, State: u, Actor: e.Actor, Origin: e.Origin, Recorded: e.Recorded,
			})
		}
		if err := w.moveRepeatedDrafts(ctx, record, now); err != nil {
			return nil, err
		}
		left = append(left, record.Key())
		record.Unit = now
		row := viewRow{pairing: record.Pairing()}
		if there, taken := answering[row.pairing]; taken {
			mine, known := texts.own[was]
			switch {
			case known && !texts.anothers(there, was) && !there.Revoked && there.said() == mine.said():
				// Another checkout has filed the same decision there.
			case known && (texts.anothers(there, was) || !there.contradicts(record)):
				row.pin = pin{entry: mine.ID, over: there.ID}
			case there.Revoked || !there.State.sameVerdict(record):
				left, leftOut = append(left, record.Key()), append(leftOut, record)
				continue
			}
		}
		moved = append(moved, row)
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
			return nil, fmt.Errorf("state: file decisions under their texts' names: %w", err)
		}
	}
	return leftOut, w.moveViews(ctx, left, moved)
}

// TextHistory is the ledger on one document in one language, read by the text
// each entry is about. A text leaves its entries under every key it had
// (Refile), so an entry under a key can be about a text that has another key
// now.
type TextHistory struct {
	byUnit map[string][]Entry
	// own is the entry of each record, by the record's key. It is filed under that
	// key, or under one the text had before (pin).
	own map[string]Entry
	// holds names the keys of the records whose own entry each id is.
	holds map[string][]string
	// answers names the keys of the records that each entry answers for, by what
	// the entry says apart from its key.
	answers map[string][]string
}

// NewTextHistory reads entries, latest first, beside the records a checkout
// holds on the same document.
func NewTextHistory(records []UnitState, entries []Entry) TextHistory {
	h := TextHistory{byUnit: map[string][]Entry{}, own: map[string]Entry{}, holds: map[string][]string{}, answers: map[string][]string{}}
	for _, e := range entries {
		if e.Beside == "" {
			h.byUnit[e.State.Unit] = append(h.byUnit[e.State.Unit], e)
		}
	}
	for _, u := range records {
		says := func(e Entry) bool { return !e.Revoked && e.said() == Entry{State: u, Actor: e.Actor}.said() }
		i := slices.IndexFunc(h.byUnit[u.Unit], func(e Entry) bool { return e.State.Pairing() == u.Pairing() })
		if i < 0 {
			continue
		}
		e := h.byUnit[u.Unit][i]
		if !says(e) {
			if at := slices.IndexFunc(entries, func(e Entry) bool {
				p := e.State.Pairing()
				p.Key.Unit = u.Unit
				return p == u.Pairing() && says(e)
			}); at >= 0 {
				e = entries[at]
				under := e
				under.State.Unit = u.Unit
				h.byUnit[u.Unit] = slices.Insert(h.byUnit[u.Unit], 0, under)
			}
		}
		h.has(u.Unit, e)
		said := e.said()
		h.answers[said] = append(h.answers[said], u.Unit)
	}
	return h
}

// has notes that e is the own entry of the record under the key unit.
func (h TextHistory) has(unit string, e Entry) {
	was := h.own[unit].ID
	h.holds[was] = slices.DeleteFunc(h.holds[was], func(u string) bool { return u == unit })
	h.own[unit] = e
	h.holds[e.ID] = append(h.holds[e.ID], unit)
}

// anothers reports whether e is known to answer for another record and not for
// the one unit has.
func (h TextHistory) anothers(e Entry, unit string) bool {
	if by := h.holds[e.ID]; len(by) > 0 {
		return !slices.Contains(by, unit)
	}
	of := h.answers[e.said()]
	return len(of) > 0 && !slices.Contains(of, unit)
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
		if e.Revoked || h.anothers(e, unit) {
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
func (w *WorkStore) moveViews(ctx context.Context, left []Key, moved []viewRow) error {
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
	for _, r := range moved {
		if err := putView(ctx, tx, w.checkout, r, false); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: move view rows: %w", err)
	}
	return nil
}
