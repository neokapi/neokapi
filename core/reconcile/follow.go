package reconcile

import (
	"cmp"
	"iter"
	"maps"
	"slices"
	"strings"
)

// Record is something a project recorded about one block of a document: a
// decision on its translation, or the source a translation was made from. It
// names the block by the key a reader gave it then, and says what the block
// held.
type Record struct {
	// Key is the block's key when the record was made.
	Key string
	// Source names the source text and Target the translation, each in one of
	// the forms a Text lists. Empty means the record says nothing of it.
	Source, Target string
}

// Text is what a block holds in a fresh read: its key, and every form a record
// may name its source and its translation by.
type Text struct {
	Key             string
	Source, Targets []string
	// Unsure says that the block was read without a translation, which another block
	// with the same source can have been given in its place. A record that could
	// belong to it is a guess (Match.Guess).
	Unsure bool
}

// Match says which block a record belongs to.
type Match struct {
	// At is the index of the block, or Lost for a record that belongs to none.
	At int
	// Guess is zero where the document settles the match. Records that share
	// another number name texts the document holds more or fewer of than there
	// are records, or texts whose translation is not known for certain
	// (Text.Unsure). Nothing says which record belongs to which of them.
	Guess int
}

// Lost is where a record is that belongs to no block.
const Lost = -1

// Follow matches the records of one document with the blocks of a fresh read of
// it, and returns for each record the block it belongs to.
//
// Each block goes to one record at most, strongest signal first:
//
//   - A pair of source and translation that one record names and one block
//     holds. The rest is placed between these anchors.
//   - Equal pairs, such as a repeated label, in order between two anchors.
//   - A record whose pair is gone stays with the text that holds half of it, its
//     own block first.
//   - A record that finds neither half stays at its key while those around it do.
//
// before names the source of each text the document is known to have held, by the
// key it had, in a form a Text lists, and is nil where nobody knows. It tells a
// text added to equal ones from one without a record.
func Follow(records []Record, doc []Text, before map[string]string) []Match {
	first := make(map[string]int, len(doc))
	for i, t := range doc {
		if _, twice := first[t.Key]; !twice {
			first[t.Key] = i
		}
	}
	own, order := make([]int, len(records)), make([]int, len(records))
	for r, rec := range records {
		own[r], order[r] = Lost, r
		if i, ok := first[rec.Key]; ok {
			own[r] = i
		}
	}
	// A key the document lost belongs behind the ones it has: a document that
	// got shorter loses the last of the keys that count its blocks.
	slices.SortStableFunc(order, func(a, b int) int {
		switch {
		case own[a] != Lost && own[b] != Lost:
			return cmp.Compare(own[a], own[b])
		case own[a] != own[b]:
			return cmp.Compare(boolRank(own[a] == Lost), boolRank(own[b] == Lost))
		}
		return compareKeys(records[a].Key, records[b].Key)
	})
	f := follow(records, doc, own, order, before)
	out := make([]Match, len(records))
	for r := range out {
		out[r] = Match{At: f.at[r], Guess: f.guess[r]}
	}
	return out
}

// Translation is one block of a translated file.
type Translation struct {
	// Key is the block's key in the file, which can differ from its source's
	// where a key holds words of the document.
	Key string
	// Paired is the index of the source block the file's block pairs with by
	// key or by position, or Lost.
	Paired int
	// Source names the source text that a record says the block was translated
	// from, in one of the forms a Text lists. It is empty where nothing says.
	Source string
}

// Pair matches the blocks of a translated file, in the order it has them, with
// the blocks of its source, and returns for each the index of the source block
// it translates, or Lost.
//
// A translated file keeps the shape its source had when it was written. After a
// paragraph is added to the source, every place below it holds the translation
// of the text above. So where a record names a source that another block
// holds, the match runs over the whole file (Follow). A block with no record
// keeps its place between the blocks that have one.
func Pair(source []Text, file []Translation) []int {
	records := make([]Record, len(file))
	own, order := make([]int, len(file)), make([]int, len(file))
	for i, t := range file {
		records[i] = Record{Key: t.Key, Source: t.Source}
		own[i], order[i] = t.Paired, i
		if t.Paired != Lost {
			records[i].Key = source[t.Paired].Key
		}
		if t.Source == "" {
			records[i].Source = unrecorded
		}
	}
	return follow(records, source, own, order, nil).at
}

// unrecorded is a source no text has a form equal to.
const unrecorded = "\x00"

func follow(records []Record, doc []Text, own, order []int, before map[string]string) *following {
	f := newFollowing(records, doc, own, order)
	f.before = before
	f.settle()
	return f
}

// settle places every record, strongest signal first (Follow).
func (f *following) settle() {
	f.strays()
	f.anchor()
	f.repeats()
	f.elsewhere()
	f.halves()
	f.rest()
}

// following is the state of one Follow.
type following struct {
	records []Record
	doc     []Text
	// at is the answer so far, and taken marks the blocks a record has.
	at    []int
	taken []bool
	// guess is each record's Match.Guess, and guesses the last number given.
	guess   []int
	guesses int
	// own is the block that has the record's key now, or Lost.
	own []int
	// order lists the records in the order their blocks had in the document,
	// as far as the keys say.
	order []int
	// series is the series of each record's key, and docSeries of each block's.
	// Readers count the blocks of each kind by themselves, so an added
	// paragraph moves the paragraphs behind it and no picture. Only the keys of
	// one series keep the order the document had.
	series, docSeries []string
	// named holds the series with one block and one record: its key counts
	// nothing, and names the text.
	named map[string]bool
	// before is Follow's.
	before map[string]string
	// whole says that the records name every text the document had, so one text
	// more or fewer was added or removed.
	whole bool
	// holds lists the blocks that hold each source, translation and pair a
	// record names, in document order.
	holds map[held]*holders
}

// holders are the blocks that hold one source, translation or pair, in document
// order.
type holders struct {
	at []int
	// next skips the blocks that have a record: the one at place n is behind
	// it, at the first place from next[n] on that has none.
	next []int
}

// from is the first place at n or behind it whose block has no record.
func (h *holders) from(n int, taken []bool) int {
	end := n
	for end < len(h.at) && taken[h.at[end]] {
		end = max(end+1, h.next[end])
	}
	for n < end {
		n, h.next[n] = max(n+1, h.next[n]), end
	}
	return end
}

// once lists the names that appear one time.
func once(names []string) map[string]bool {
	out, seen := map[string]bool{}, map[string]bool{}
	for _, name := range names {
		if seen[name] {
			delete(out, name)
			continue
		}
		seen[name], out[name] = true, true
	}
	return out
}

// held names a source, a translation, or both.
type held struct{ source, target string }

func newFollowing(records []Record, doc []Text, own, order []int) *following {
	f := &following{
		records: records, doc: doc,
		at: make([]int, len(records)), taken: make([]bool, len(doc)), guess: make([]int, len(records)),
		own: own, order: order, series: make([]string, len(records)), docSeries: make([]string, len(doc)),
		holds: make(map[held]*holders, 3*len(records)),
	}
	for r, rec := range records {
		f.at[r], f.series[r] = Lost, seriesOf(rec.Key)
		for _, h := range []held{pairOf(rec), {source: rec.Source}, {target: rec.Target}} {
			if f.holds[h] == nil {
				f.holds[h] = &holders{}
			}
		}
	}
	for i, t := range doc {
		f.docSeries[i] = seriesOf(t.Key)
		for _, s := range t.Source {
			f.note(held{source: s}, i)
			for _, tt := range t.Targets {
				f.note(held{s, tt}, i)
			}
		}
		for _, tt := range t.Targets {
			f.note(held{target: tt}, i)
		}
	}
	for _, h := range f.holds {
		h.next = make([]int, len(h.at))
	}
	f.named = once(f.series)
	inDoc := once(f.docSeries)
	maps.DeleteFunc(f.named, func(series string, _ bool) bool { return !inDoc[series] })
	return f
}

// note files block i under h when a record names h.
func (f *following) note(h held, i int) {
	if h == (held{}) {
		return
	}
	if on := f.holds[h]; on != nil && (len(on.at) == 0 || on.at[len(on.at)-1] != i) {
		on.at = append(on.at, i)
	}
}

// count is how many blocks hold h.
func (f *following) count(h held) int {
	if on := f.holds[h]; on != nil {
		return len(on.at)
	}
	return 0
}

// pairOf is what the record says its block held. A record that names no source
// has no pair to be found by: a translation alone does not tell a text.
func pairOf(r Record) held {
	if r.Source == "" {
		return held{}
	}
	return held{r.Source, r.Target}
}

func (f *following) give(r, i int) {
	f.at[r] = i
	f.taken[i] = true
}

// is reports whether block i holds h.
func (f *following) is(i int, h held) bool {
	if f.holds[h] == nil {
		return false
	}
	_, found := slices.BinarySearch(f.holds[h].at, i)
	return found
}

// guessed marks what is said of records as one guess.
func (f *following) guessed(records []int) {
	f.guesses++
	for _, r := range records {
		f.guess[r] = f.guesses
	}
}

// unsure reports whether what one of the blocks holds is not known for certain.
func (f *following) unsure(blocks []int) bool {
	return slices.ContainsFunc(blocks, func(i int) bool { return f.doc[i].Unsure })
}

// free returns the blocks that hold h, lie between lo and hi, and have no
// record yet.
func (f *following) free(h held, lo, hi int) []int {
	on := f.holds[h]
	if on == nil {
		return nil
	}
	var out []int
	n, _ := slices.BinarySearch(on.at, lo+1)
	for n = on.from(n, f.taken); n < len(on.at) && on.at[n] < hi; n = on.from(n+1, f.taken) {
		out = append(out, on.at[n])
	}
	return out
}

// first returns the first of the blocks free returns.
func (f *following) first(h held, lo, hi int) (int, bool) {
	on := f.holds[h]
	if on == nil {
		return 0, false
	}
	n, _ := slices.BinarySearch(on.at, lo+1)
	if n = on.from(n, f.taken); n < len(on.at) && on.at[n] < hi {
		return on.at[n], true
	}
	return 0, false
}

// keepsHalf reports whether the block at the record's own key has no record,
// lost the pair, and still holds one half of it. Then either that text changed
// in place, or the document moved and a neighbor shares the half.
func (f *following) keepsHalf(r int) bool {
	i, rec := f.own[r], f.records[r]
	if i == Lost || f.taken[i] || f.is(i, pairOf(rec)) {
		return false
	}
	return (rec.Source != "" && f.is(i, held{source: rec.Source})) || (rec.Target != "" && f.is(i, held{target: rec.Target}))
}

// anchor settles every pair one record names and one block holds.
func (f *following) anchor() {
	for r, i := range f.single() {
		if f.at[r] == Lost && !f.taken[i] && !f.keepsHalf(r) {
			f.give(r, i)
		}
	}
}

// single lists the records of a pair that no other record names and one block holds,
// each with that block, in the order of the records.
func (f *following) single() iter.Seq2[int, int] {
	named := map[held]int{}
	for _, rec := range f.records {
		named[pairOf(rec)]++
	}
	return func(yield func(int, int) bool) {
		for r, rec := range f.records {
			if p := pairOf(rec); p != (held{}) && named[p] == 1 && f.count(p) == 1 && !yield(r, f.holds[p].at[0]) {
				return
			}
		}
	}
}

// strays finds the pairs that more records name than blocks hold between two texts
// that occur once, where one record's own block keeps half of the pair and another
// one's holds a different text. That half can then belong to either of them, because
// the texts have moved.
func (f *following) strays() {
	type place struct {
		pair   held
		lo, hi int
	}
	groups := map[place][]int{}
	at := slices.Clone(f.at)
	for r, i := range f.single() {
		f.at[r] = i
	}
	in := f.windows()
	f.at = at
	for r, rec := range f.records {
		if p := pairOf(rec); f.at[r] == Lost && rec.Source != "" && rec.Target != "" && f.count(p) > 0 {
			g := place{p, in[r].lo, in[r].hi}
			groups[g] = append(groups[g], r)
		}
	}
	for g, records := range groups {
		if !slices.ContainsFunc(records, f.keepsHalf) || !slices.ContainsFunc(records, func(r int) bool {
			return f.own[r] == Lost || !f.is(f.own[r], held{source: g.pair.source})
		}) {
			continue
		}
		if free := len(f.free(g.pair, g.lo, g.hi)); free > 0 && free < len(records) {
			f.guessed(records)
		}
	}
}

// window is where a record may go: strictly between the blocks lo and hi, which
// the nearest settled records before and after it have. Those are records of its
// own series where the series has one on that side, else of any series, else
// the ends of the document.
//
// moved reports that either of the two left its own key. by is how many blocks
// both went, or zero where they did not go together.
type window struct {
	lo, hi int
	moved  bool
	by     int
}

func (w window) has(i int) bool { return i > w.lo && i < w.hi }

// neighbor is the settled record a side of a window ends at.
type neighbor struct {
	at    int
	moved bool
	by    int
}

// windows gives every record its window as the records settled so far draw it.
func (f *following) windows() []window {
	out := make([]window, len(f.records))
	near := func(order iter.Seq2[int, int], end int, set func(r int, n neighbor)) {
		last := neighbor{at: end}
		bySeries := map[string]neighbor{}
		for _, r := range order {
			n, ok := bySeries[f.series[r]]
			if !ok {
				n = last
			}
			set(r, n)
			if f.at[r] != Lost {
				last = neighbor{at: f.at[r], moved: f.at[r] != f.own[r]}
				if f.own[r] != Lost {
					last.by = f.at[r] - f.own[r]
				}
				bySeries[f.series[r]] = last
			}
		}
	}
	near(slices.All(f.order), -1, func(r int, n neighbor) { out[r] = window{lo: n.at, moved: n.moved, by: n.by} })
	near(slices.Backward(f.order), len(f.doc), func(r int, n neighbor) {
		w := &out[r]
		w.hi, w.moved = n.at, w.moved || n.moved
		switch {
		case n.at == len(f.doc): // no record behind it
		case w.lo == -1:
			w.by = n.by
		case w.by != n.by:
			w.by = 0
		}
	})
	return out
}

// repeats settles the pairs that several records name or several blocks hold,
// between the anchors around them: first the records and blocks of one series,
// where there are as many of both, then the rest.
func (f *following) repeats() {
	type place struct {
		pair   held
		lo, hi int
		series string
	}
	for _, apart := range []bool{true, false} {
		groups := map[place][]int{}
		var places []place
		in := f.windows()
		for _, r := range f.order {
			p := pairOf(f.records[r])
			if f.at[r] != Lost || p == (held{}) || f.count(p) == 0 || f.keepsHalf(r) {
				continue
			}
			g := place{pair: p, lo: in[r].lo, hi: in[r].hi}
			if apart {
				g.series = f.series[r]
			}
			if groups[g] == nil {
				places = append(places, g)
			}
			groups[g] = append(groups[g], r)
		}
		for _, g := range places {
			records, blocks := groups[g], f.free(g.pair, g.lo, g.hi)
			if apart {
				blocks = slices.DeleteFunc(blocks, func(i int) bool { return f.docSeries[i] != g.series })
				if len(records) != len(blocks) {
					continue
				}
			}
			if f.unsure(blocks) {
				f.guessed(records)
			}
			if len(records) != len(blocks) {
				records = f.settled(records, blocks, in)
				blocks = f.free(g.pair, g.lo, g.hi)
			}
			if len(records) != len(blocks) {
				// Nothing says which of them is the odd one, so a record whose
				// own block holds the pair stays.
				if len(blocks) > 0 {
					f.guessed(records)
				}
				records = slices.DeleteFunc(records, func(r int) bool {
					_, stays := slices.BinarySearch(blocks, f.own[r])
					if stays {
						f.give(r, f.own[r])
					}
					return stays
				})
				blocks = f.free(g.pair, g.lo, g.hi)
			}
			for n := range min(len(records), len(blocks)) {
				f.give(records[n], blocks[n])
			}
		}
	}
}

// settled gives the records of one pair their own block where the document says
// that it is theirs, and returns the rest. blocks are the ones that hold the pair
// in their window. A key that names its text says it. So does a key that counts
// where nothing around it moved, every record of the pair is where it was, and
// no text was added to them (Follow's before).
func (f *following) settled(records, blocks []int, in []window) []int {
	if f.whole {
		return records
	}
	holds := func(r int) bool {
		_, ok := slices.BinarySearch(blocks, f.own[r])
		return ok
	}
	new := func(i int) bool {
		was, ok := f.before[f.doc[i].Key]
		return !ok || !slices.Contains(f.doc[i].Source, was)
	}
	calm := !slices.ContainsFunc(records, func(r int) bool { return !holds(r) }) &&
		(!slices.ContainsFunc(blocks, new) || slices.ContainsFunc(records, func(r int) bool { return new(f.own[r]) }))
	return slices.DeleteFunc(records, func(r int) bool {
		if !holds(r) || !(f.named[f.series[r]] || calm && !in[r].moved) {
			return false
		}
		f.give(r, f.own[r])
		return true
	})
}

// elsewhere settles the records whose pair is held outside the anchors around
// them, as for a text moved to another part of the document. A record whose own
// block keeps one half of the pair goes only when the records around it went
// too. Otherwise that text changed in place, and the other block repeats what
// it said.
func (f *following) elsewhere() {
	f.shared()
	for _, keepsHalf := range []bool{false, true} {
		in := f.windows()
		for _, r := range f.order {
			p := pairOf(f.records[r])
			if f.at[r] != Lost || p == (held{}) || f.count(p) == 0 || f.keepsHalf(r) != keepsHalf {
				continue
			}
			if keepsHalf && !in[r].moved {
				continue
			}
			if i, ok := f.nearest(p, in[r]); ok {
				f.give(r, i)
			}
		}
	}
}

// shared finds the pairs whose records leave their part of the document while
// the blocks left to them are more or fewer, or while another record of the pair
// is a guess. Every guess about such a pair is then one.
func (f *following) shared() {
	left, guessed := map[held][]int{}, map[held]bool{}
	for r, rec := range f.records {
		p := pairOf(rec)
		guessed[p] = guessed[p] || f.guess[r] != 0
		if f.at[r] == Lost && f.count(p) > 0 {
			left[p] = append(left[p], r)
		}
	}
	for p, records := range left {
		on := f.holds[p]
		free := 0
		for n := on.from(0, f.taken); n < len(on.at) && free <= len(records); n = on.from(n+1, f.taken) {
			free++
		}
		if free == 0 || free == len(records) && !guessed[p] && !f.unsure(on.at) {
			delete(left, p)
		}
	}
	if len(left) == 0 {
		return
	}
	for r, rec := range f.records {
		if p := pairOf(rec); f.at[r] != Lost && f.guess[r] != 0 && left[p] != nil {
			left[p] = append(left[p], r)
		}
	}
	for _, records := range left {
		f.guessed(records)
	}
}

// nearest returns the first block without a record that holds h, inside the
// window where there is one.
func (f *following) nearest(h held, w window) (int, bool) {
	if i, ok := f.first(h, w.lo, w.hi); ok {
		return i, true
	}
	return f.first(h, -1, len(f.doc))
}

// halves settles the records whose pair no block holds with the block that
// holds one half: the record's own, else one that holds the source. A
// translation alone names a text only where the document moved around the
// record, and its window holds as many such blocks as records that name the
// translation. They then go together in order.
func (f *following) halves() {
	for _, r := range f.order {
		if f.at[r] == Lost && f.keepsHalf(r) {
			f.give(r, f.own[r])
		}
	}
	in := f.windows()
	for _, r := range f.order {
		rec := f.records[r]
		if f.at[r] != Lost || rec.Target == "" || rec.Source == "" {
			continue
		}
		if i, ok := f.nearest(held{source: rec.Source}, in[r]); ok {
			f.give(r, i)
		}
	}
	in = f.windows()
	type place struct {
		target string
		in     window
	}
	groups := map[place][]int{}
	var places []place
	for _, r := range f.order {
		if f.at[r] != Lost || f.records[r].Target == "" || !in[r].moved {
			continue
		}
		g := place{f.records[r].Target, in[r]}
		if groups[g] == nil {
			places = append(places, g)
		}
		groups[g] = append(groups[g], r)
	}
	for _, g := range places {
		if at := f.free(held{target: g.target}, g.in.lo, g.in.hi); len(at) == len(groups[g]) {
			for n, r := range groups[g] {
				f.give(r, at[n])
			}
		}
	}
}

// rest places the records that find nothing they name. One stays at its key
// while the records around it stay at theirs, and one that names nothing at all
// goes as far as they went. A record of a source alone says which text a
// translation was made from: when as many blocks are left in a window as such
// records, those texts were rewritten, and each record goes with its own in
// order.
func (f *following) rest() {
	in := f.windows()
	for _, r := range f.order {
		i := f.own[r]
		if f.at[r] != Lost || i == Lost {
			continue
		}
		if in[r].moved {
			rec := f.records[r]
			if i += in[r].by; in[r].by == 0 || rec.Source != "" || rec.Target != "" || !in[r].has(i) {
				continue
			}
		}
		if !f.taken[i] {
			f.give(r, i)
		}
	}
	in = f.windows()
	series := map[string]bool{}
	for _, name := range f.docSeries {
		series[name] = true
	}
	type place struct {
		series string
		in     window
	}
	groups := map[place][]int{}
	var places []place
	for _, r := range f.order {
		if f.at[r] != Lost || f.records[r].Source == "" || f.records[r].Target != "" {
			continue
		}
		g := place{f.series[r], in[r]}
		if groups[g] == nil {
			places = append(places, g)
		}
		groups[g] = append(groups[g], r)
	}
	for _, g := range places {
		left := groups[g]
		blocks := f.untaken(g.in, g.series, !series[g.series], len(left)+1)
		if len(blocks) == len(left) {
			for n, r := range left {
				f.give(r, blocks[n])
			}
			continue
		}
		for _, r := range left {
			if i := f.own[r]; i != Lost && !f.taken[i] && g.in.has(i) {
				f.give(r, i)
			}
		}
	}
}

// untaken lists the blocks in w that have no record, at most the first most of
// them: those whose keys are of the series, or every one when other is set.
func (f *following) untaken(w window, series string, other bool, most int) []int {
	var out []int
	for i := w.lo + 1; i < w.hi && len(out) < most; i++ {
		if !f.taken[i] && (other || f.docSeries[i] == series) {
			out = append(out, i)
		}
	}
	return out
}

// seriesOf is the series a key counts in: the key without the numbers a reader
// counts by. Those are the ones behind a #, so p#2 and table/row#5/cell#3/p
// give p and table/row/cell/p, and the ones in the name of the block itself, as
// in para7, sheet/B12 or steps[3].title. The level of a heading counts nothing.
func seriesOf(key string) string {
	var out strings.Builder
	name := strings.LastIndexByte(key, '/') + 1
	for i := 0; i < len(key); i++ {
		if key[i] == '#' {
			if n := digits(key[i+1:]); n > 0 {
				i += n
				continue
			}
		}
		if n := digits(key[i:]); n > 0 && i >= name && !headingLevel(key[name:], i-name) {
			i += n - 1
			continue
		}
		out.WriteByte(key[i])
	}
	return out.String()
}

// InList reports whether a key holds the number of an item in a list, as
// steps[3].title does.
func InList(key string) bool {
	for {
		_, rest, ok := strings.Cut(key, "[")
		if !ok {
			return false
		}
		item, _, closed := strings.Cut(rest, "]")
		if closed && item != "" && strings.Trim(item, "0123456789") == "" {
			return true
		}
		key = rest
	}
}

// headingLevel reports whether the number at i is the level in the name of a
// heading, such as h2 or h2#3.
func headingLevel(name string, i int) bool {
	return i == 1 && name[0] == 'h' && name[1] >= '1' && name[1] <= '6' && (len(name) == 2 || name[2] == '#')
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// compareKeys orders keys as a reader counts them: p#9 before p#10.
func compareKeys(a, b string) int {
	for a != "" && b != "" {
		da, db := digits(a), digits(b)
		if da > 0 && db > 0 {
			na, nb := strings.TrimLeft(a[:da], "0"), strings.TrimLeft(b[:db], "0")
			if c := cmp.Or(cmp.Compare(len(na), len(nb)), cmp.Compare(na, nb)); c != 0 {
				return c
			}
			a, b = a[da:], b[db:]
			continue
		}
		if a[0] != b[0] {
			return cmp.Compare(a[0], b[0])
		}
		a, b = a[1:], b[1:]
	}
	return cmp.Compare(len(a), len(b))
}

// digits is the length of the number s starts with.
func digits(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}
