package reconcile

import (
	"cmp"
	"iter"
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
}

// Lost is the answer Follow gives for a record that belongs to no block.
const Lost = -1

// Follow matches the records of one document with the blocks of a fresh read
// of it, in document order, and returns for each record the index of the block
// it belongs to, or Lost.
//
// The match runs over the whole document, strongest signal first, and gives a
// block to one record at most:
//
//   - A pair of source and translation that one record names and one block
//     holds. These are the anchors the rest is placed between.
//   - Equal pairs, such as a label that repeats, in document order between the
//     same two anchors.
//   - A record whose pair is gone stays with the text that still holds one half
//     of it, its own block first. The reader finds it out of date there.
//   - A record that finds neither half stays at its key while the records
//     around it stay at theirs.
func Follow(records []Record, doc []Text) []int {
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
	return follow(records, doc, own, order)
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
	return follow(records, source, own, order)
}

// unrecorded is a source no text has a form equal to.
const unrecorded = "\x00"

func follow(records []Record, doc []Text, own, order []int) []int {
	f := newFollowing(records, doc, own, order)
	f.anchor()
	f.repeats()
	f.elsewhere()
	f.halves()
	f.rest()
	return f.at
}

// following is the state of one Follow.
type following struct {
	records []Record
	doc     []Text
	// at is the answer so far, and taken marks the blocks a record has.
	at    []int
	taken []bool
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
	// holds lists the blocks that hold each source, translation and pair a
	// record names, in document order.
	holds map[held][]int
}

// held names a source, a translation, or both.
type held struct{ source, target string }

func newFollowing(records []Record, doc []Text, own, order []int) *following {
	f := &following{
		records: records, doc: doc,
		at: make([]int, len(records)), taken: make([]bool, len(doc)),
		own: own, order: order, series: make([]string, len(records)), docSeries: make([]string, len(doc)),
		holds: make(map[held][]int, 3*len(records)),
	}
	for r, rec := range records {
		f.at[r], f.series[r] = Lost, seriesOf(rec.Key)
		for _, h := range []held{pairOf(rec), {source: rec.Source}, {target: rec.Target}} {
			f.holds[h] = nil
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
	return f
}

// note files block i under h when a record names h.
func (f *following) note(h held, i int) {
	if h == (held{}) {
		return
	}
	at, wanted := f.holds[h]
	if wanted && (len(at) == 0 || at[len(at)-1] != i) {
		f.holds[h] = append(at, i)
	}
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
	_, found := slices.BinarySearch(f.holds[h], i)
	return found
}

// free returns the blocks that hold h, lie between lo and hi, and have no
// record yet.
func (f *following) free(h held, lo, hi int) []int {
	var out []int
	for _, i := range f.holds[h] {
		if i > lo && i < hi && !f.taken[i] {
			out = append(out, i)
		}
	}
	return out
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
	named := map[held]int{}
	for _, rec := range f.records {
		named[pairOf(rec)]++
	}
	for r, rec := range f.records {
		p := pairOf(rec)
		if at := f.holds[p]; p != (held{}) && named[p] == 1 && len(at) == 1 && !f.keepsHalf(r) {
			f.give(r, at[0])
		}
	}
}

// window is where a record may go: strictly between the blocks lo and hi, which
// the nearest settled records before and after it have. Those are records of its
// own series where the series has one on that side, else of any series, else
// the ends of the document. moved reports that either of the two left its own
// key.
type window struct {
	lo, hi int
	moved  bool
}

func (w window) has(i int) bool { return i > w.lo && i < w.hi }

// neighbor is the settled record a side of a window ends at.
type neighbor struct {
	at    int
	moved bool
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
				last = neighbor{f.at[r], f.at[r] != f.own[r]}
				bySeries[f.series[r]] = last
			}
		}
	}
	near(slices.All(f.order), -1, func(r int, n neighbor) { out[r].lo, out[r].moved = n.at, n.moved })
	near(slices.Backward(f.order), len(f.doc), func(r int, n neighbor) { out[r].hi, out[r].moved = n.at, out[r].moved || n.moved })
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
			if f.at[r] != Lost || p == (held{}) || len(f.holds[p]) == 0 || f.keepsHalf(r) {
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
			if len(records) != len(blocks) {
				// Nothing says which of them is the odd one, so a record whose
				// own block holds the pair stays.
				records = slices.DeleteFunc(records, func(r int) bool {
					stays := f.own[r] != Lost && slices.Contains(blocks, f.own[r])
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

// elsewhere settles the records whose pair is held outside the anchors around
// them, as for a text moved to another part of the document. A record whose own
// block keeps one half of the pair goes only when the records around it went
// too. Otherwise that text changed in place, and the other block repeats what
// it said.
func (f *following) elsewhere() {
	for _, keepsHalf := range []bool{false, true} {
		in := f.windows()
		for _, r := range f.order {
			p := pairOf(f.records[r])
			if f.at[r] != Lost || p == (held{}) || len(f.holds[p]) == 0 || f.keepsHalf(r) != keepsHalf {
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

// nearest returns the first block without a record that holds h, inside the
// window where there is one.
func (f *following) nearest(h held, w window) (int, bool) {
	if at := f.free(h, w.lo, w.hi); len(at) > 0 {
		return at[0], true
	}
	if at := f.free(h, -1, len(f.doc)); len(at) > 0 {
		return at[0], true
	}
	return 0, false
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
// while the records around it stay at theirs. A record of a source alone says
// which text a translation was made from: when as many blocks are left in a
// window as such records, those texts were rewritten, and each record goes with
// its own in order.
func (f *following) rest() {
	in := f.windows()
	for _, r := range f.order {
		if i := f.own[r]; f.at[r] == Lost && i != Lost && !f.taken[i] && !in[r].moved {
			f.give(r, i)
		}
	}
	in = f.windows()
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
		blocks := f.untaken(g.in, g.series, len(left)+1)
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
// them: those whose keys are of the series, or of any where the document has
// no key of that series.
func (f *following) untaken(w window, series string, most int) []int {
	other := !slices.Contains(f.docSeries, series)
	var out []int
	for i := w.lo + 1; i < w.hi && len(out) < most; i++ {
		if !f.taken[i] && (other || f.docSeries[i] == series) {
			out = append(out, i)
		}
	}
	return out
}

// seriesOf is the series a key counts in: the key without the numbers a reader
// counts equal names by, so p#2 and table/row#5/cell#3/p give p and
// table/row/cell/p.
func seriesOf(key string) string {
	var out strings.Builder
	for {
		i := strings.IndexByte(key, '#')
		if i < 0 {
			break
		}
		out.WriteString(key[:i])
		n := digits(key[i+1:])
		if n == 0 {
			out.WriteByte('#')
		}
		key = key[i+1+n:]
	}
	if out.Len() == 0 {
		return key
	}
	out.WriteString(key)
	return out.String()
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
