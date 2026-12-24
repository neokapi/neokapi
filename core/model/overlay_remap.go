package model

import (
	"slices"
	"sort"
)

// Overlays anchor to the runs of one edition, which Overlay.Edition names: the
// zero key for the edition the block was read in, the edition's key for any
// other. After a rewrite of those runs the ranges no longer line up. When the
// caller knows what changed (an edit's own ranges, or the region two texts
// differ in), the spans move with the text. Otherwise the edition's overlays
// are dropped. Overlays on other editions are never touched.

// RunEdit describes one edit applied to a run sequence's flattened text (the
// RunsText coordinate space, in rune offsets): the half-open old span
// [Start, End) was replaced by content contributing NewLen runes to the new
// flattening. A deletion, or a replacement by a zero-width inline run as a
// redaction placeholder is, has NewLen == 0; a pure insertion has Start == End.
// Edits are expressed against the pre-edit text and must be sorted ascending and
// non-overlapping.
//
// From and To are set when an edit of the span [From, To) turns out to add text
// at Start and to change nothing else. The text then belongs to the markers over
// all of that span.
type RunEdit struct {
	Start  int
	End    int
	NewLen int

	From, To int
}

// addsTo reports whether e adds text to a marker over [start, end).
func (e RunEdit) addsTo(start, end int) bool {
	return e.Start == e.End && start <= e.From && e.From < e.To && e.To <= end
}

// DiffEdits describes the change from old to new as the one region their
// flattened texts differ in. Equal texts give an empty, non-nil list.
func DiffEdits(old, new []Run) []RunEdit {
	a, b := []rune(RunsText(old)), []rune(RunsText(new))
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	if prefix == len(a) && prefix == len(b) {
		return []RunEdit{}
	}
	return []RunEdit{{Start: prefix, End: len(a) - suffix, NewLen: len(b) - prefix - suffix}}
}

// onEdition reports whether o annotates edition k (the zero key for the
// edition the block was read in), whichever way either spelled the language.
func (o *Overlay) onEdition(k EditionKey) bool {
	return o.Edition.Canonical() == k.Canonical()
}

// RemapOverlays moves the overlay spans on one edition of b from oldRuns onto
// newRuns, given the edits between their texts, and returns how many it
// dropped. The zero key names the edition the block was read in. With no edits
// it still anchors every span to the new runs.
//
//   - A range span follows its text (remapRangeSpan). A span in a plural or
//     select branch is kept while that branch is unchanged.
//   - A quality finding is dropped by an edit in the text it covers.
//   - A segmentation is kept or dropped as a whole (remapPartition).
//   - A block anchor is kept. A run or form anchor is kept while its run or
//     branch exists.
//
// A code has no width in the text, so each boundary keeps its side of the codes
// beside it (boundaries.carry). A span that does not resolve in newRuns is
// dropped, and so is an overlay without spans.
func RemapOverlays(b *Block, edition EditionKey, oldRuns, newRuns []Run, edits []RunEdit) int {
	if b == nil || len(b.Overlays) == 0 {
		return 0
	}
	dropped := 0
	var bs *boundaries
	out := b.Overlays[:0]
	for oi := range b.Overlays {
		o := b.Overlays[oi]
		if !o.onEdition(edition) {
			out = append(out, o)
			continue
		}
		if bs == nil {
			bs = newBoundaries(oldRuns, newRuns)
			bs.edits = newEditIndex(edits)
		}
		if o.Type == OverlaySegmentation {
			spans, ok := remapPartition(o.Spans, bs, edits)
			if !ok {
				dropped += len(o.Spans)
				continue
			}
			o.Spans = spans
		} else {
			kept := make([]Span, 0, len(o.Spans))
			for _, s := range o.Spans {
				ns, ok := remapSpan(s, bs, edits, o.Type == OverlayCheck)
				if !ok {
					dropped++
					continue
				}
				kept = append(kept, ns)
			}
			o.Spans = kept
		}
		if len(o.Spans) == 0 {
			continue // drop the now-empty overlay
		}
		out = append(out, o)
	}
	b.Overlays = out
	return dropped
}

// remapPartition carries a segmentation layer across a rewrite as one piece.
// Each edit belongs to the segment that contains it: a replacement to the one
// holding both its ends, an insertion to the one it adds to (RunEdit.addsTo),
// the segment it ends or, failing that, the one it starts. That segment's end moves by the edit's length delta and
// every later segment shifts by it, so the edited text stays in the segment it
// was written in. An edit with no owner that overlaps a segment crosses a
// boundary, and then no segment list describes the rewrite; nor does one with
// a span that cannot be carried. Either way it reports false, and the caller
// drops the layer.
func remapPartition(spans []Span, bs *boundaries, edits []RunEdit) ([]Span, bool) {
	type flat struct {
		start, end int
		ok         bool
	}
	pos := make([]flat, len(spans))
	for i, s := range spans {
		if isRangeKind(s.Range.Kind) && len(s.Range.Path) == 0 {
			start, end := s.Range.TextSpan(bs.oldRuns)
			pos[i] = flat{start: start, end: end, ok: true}
		}
	}
	owner := make([]int, len(edits))
	for j, e := range edits {
		owner[j] = slices.IndexFunc(pos, func(p flat) bool { return p.ok && e.addsTo(p.start, p.end) })
		if owner[j] >= 0 {
			continue
		}
		if e.Start == e.End {
			for i, p := range pos {
				if p.ok && p.start < e.Start && e.Start <= p.end {
					owner[j] = i
					break
				}
			}
			if owner[j] < 0 {
				for i, p := range pos {
					if p.ok && p.start == e.Start {
						owner[j] = i
						break
					}
				}
			}
			continue
		}
		for i, p := range pos {
			if !p.ok {
				continue
			}
			if p.start <= e.Start && e.End <= p.end {
				owner[j] = i
				break
			}
			if e.Start < p.end && p.start < e.End {
				return nil, false // the edit crosses a segment boundary
			}
		}
	}

	newLen := runsFlatLen(bs.newRuns)
	out := make([]Span, 0, len(spans))
	for i, s := range spans {
		if !pos[i].ok {
			ns, ok := remapSpan(s, bs, edits, false)
			if !ok {
				return nil, false
			}
			out = append(out, ns)
			continue
		}
		shift, grow := 0, 0
		for j, e := range edits {
			d := e.NewLen - (e.End - e.Start)
			switch {
			case owner[j] == i:
				grow += d
			case e.End <= pos[i].start:
				shift += d
			}
		}
		start, end := pos[i].start+shift, pos[i].end+shift+grow
		if start < 0 || end < start || end > newLen {
			return nil, false
		}
		ns := s
		ns.Range = SpanAnchor(bs.carry(s.Range.Start, start), bs.carry(s.Range.End, end))
		if !ns.Range.Resolves(bs.newRuns) {
			return nil, false
		}
		out = append(out, ns)
	}
	return out, true
}

// isRangeKind reports whether an anchor kind addresses a span of text: the
// range kind, or no kind, which a span made before kinds existed carries.
func isRangeKind(k AnchorKind) bool {
	return k != AnchorBlock && k != AnchorRun && k != AnchorForm
}

// remapSpan carries one span across a rewrite of the runs it anchors to. A
// range span marked exact is dropped when an edit overlaps it (see
// RemapOverlays).
func remapSpan(s Span, bs *boundaries, edits []RunEdit, exact bool) (Span, bool) {
	oldRuns, newRuns := bs.oldRuns, bs.newRuns
	a := s.Range
	switch a.Kind {
	case AnchorBlock:
		return s, true
	case AnchorRun:
		seq, ok := ResolveRunPath(newRuns, a.Path)
		if !ok {
			return Span{}, false
		}
		for _, r := range seq {
			if r.RunID() == a.RunID && a.RunID != "" {
				return s, true
			}
		}
		return Span{}, false
	case AnchorForm:
		seq, ok := ResolveRunPath(newRuns, a.Path)
		if !ok {
			return Span{}, false
		}
		for _, r := range seq {
			if r.Plural != nil {
				if _, ok := r.Plural.Forms[PluralForm(a.Key)]; ok {
					return s, true
				}
			}
			if r.Select != nil {
				if _, ok := r.Select.Cases[a.Key]; ok {
					return s, true
				}
			}
		}
		return Span{}, false
	}
	if len(a.Path) > 0 {
		before, okBefore := ResolveRunPath(oldRuns, a.Path)
		after, okAfter := ResolveRunPath(newRuns, a.Path)
		if okBefore && okAfter && string(CanonicalRunsJSON(before)) == string(CanonicalRunsJSON(after)) {
			return s, true
		}
		return Span{}, false
	}
	if exact {
		return remapExactSpan(s, bs, edits)
	}
	return remapRangeSpan(s, bs)
}

// remapRangeSpan carries a top-level range span across the edits by moving
// each of its boundaries with the text beside it (editIndex.carry). New text
// belongs to the span when the first character it replaces did, and text that is
// only added when it is added to the span (RunEdit.addsTo). ApplyTextEdits keeps
// a paired code by the same rule, so a marker and a code over the same text stay
// together. The span is dropped when nothing it covered is left.
//
// A span that does not fit the new flattening is dropped rather than clamped:
// the edits then do not describe the rewrite (the position lookup would
// silently pin the span to the end), and a missing span is honest while a
// misplaced one is corrupt.
func remapRangeSpan(s Span, bs *boundaries) (Span, bool) {
	start, end := s.Range.TextSpan(bs.oldRuns)
	ns, ne := bs.edits.carry(start, end)
	switch {
	case start == end:
		// An empty span marks a point: it moves with the text before it, and
		// goes with an edit that replaces the text around it.
		if bs.edits.inside(start) {
			return Span{}, false
		}
		ne = ns
	case ne <= ns:
		return Span{}, false // the edits deleted everything it covered
	}
	if newLen := runsFlatLen(bs.newRuns); ns < 0 || ne > newLen {
		return Span{}, false // the edits do not describe the rewrite
	}
	ns2 := s
	ns2.Range = SpanAnchor(bs.carry(s.Range.Start, ns), bs.carry(s.Range.End, ne))
	if !ns2.Range.Resolves(bs.newRuns) {
		return Span{}, false // an end falls inside a plural or select
	}
	return ns2, true
}

// remapExactSpan carries a span that states something about the exact text it
// covers: it is dropped when an edit overlaps that text, and otherwise shifted
// by the edits before it.
func remapExactSpan(s Span, bs *boundaries, edits []RunEdit) (Span, bool) {
	start, end := s.Range.TextSpan(bs.oldRuns)
	for _, e := range edits {
		if e.Start < end && start < e.End || e.addsTo(start, end) {
			return Span{}, false // the edit is in the text
		}
	}
	return remapRangeSpan(s, bs)
}

// editIndex answers where a boundary moves across a set of edits in
// logarithmic time, so carrying every span of a long block with many edits
// stays linear in the block.
type editIndex struct {
	edits []RunEdit
	// delta[i] is the length change of edits[:i].
	delta []int
}

func newEditIndex(edits []RunEdit) editIndex {
	ix := editIndex{edits: edits, delta: make([]int, len(edits)+1)}
	for i, e := range edits {
		ix.delta[i+1] = ix.delta[i] + e.NewLen - (e.End - e.Start)
	}
	return ix
}

// carry maps the span [start, end) of the old text to the new text.
//
// An edit before a boundary shifts it. Text inserted at a boundary goes outside
// the span, unless it is added to the span (RunEdit.addsTo). A boundary strictly
// inside an edit stays at the same offset into the edit's text when the edit
// keeps its length (a case conversion), and otherwise moves behind the
// replacement, which stands where the first replaced character stood. An edit
// starting at a start, or ending at an end, lies inside the span.
func (ix editIndex) carry(start, end int) (int, int) {
	inside := func(e RunEdit) bool { return e.addsTo(start, end) }
	return ix.boundary(start, inside), ix.boundary(end, func(e RunEdit) bool { return !inside(e) })
}

// boundary maps the offset p of the old text to the new text. stays reports
// whether p stays in front of the text an insertion adds at p.
func (ix editIndex) boundary(p int, stays func(RunEdit) bool) int {
	edits := ix.edits
	i := sort.Search(len(edits), func(i int) bool { return edits[i].End >= p })
	d := ix.delta[i]
	for ; i < len(edits) && edits[i].End == p; i++ {
		if edits[i].Start == p && stays(edits[i]) {
			break
		}
		d += edits[i].NewLen - (edits[i].End - edits[i].Start)
	}
	if i < len(edits) && edits[i].Start < p && p < edits[i].End {
		e := edits[i]
		if e.NewLen != e.End-e.Start {
			return e.Start + d + e.NewLen
		}
	}
	return p + d
}

// inside reports whether p lies strictly inside an edit that changes the
// length of its text.
func (ix editIndex) inside(p int) bool {
	edits := ix.edits
	i := sort.Search(len(edits), func(i int) bool { return edits[i].End > p })
	return i < len(edits) && edits[i].Start < p && edits[i].NewLen != edits[i].End-edits[i].Start
}

// boundaries carries range boundaries from a run sequence to its rewrite. The
// edits say where a boundary's text offset moves; the inline codes, which have
// no width there, are paired across the rewrite so a boundary also keeps its
// side of every code beside it.
type boundaries struct {
	oldRuns, newRuns []Run
	// newCode holds, for each run of oldRuns, the index in newRuns of the code
	// it became, or -1 for a text run or a code the rewrite removed.
	newCode []int
	// edits says where a boundary's text offset moves.
	edits editIndex
}

// newBoundaries pairs the codes of oldRuns with those of newRuns in order:
// each old code takes the first equal code after the previous pairing, so a
// code the rewrite removed is skipped and one it added stays unpaired.
func newBoundaries(oldRuns, newRuns []Run) *boundaries {
	keys := make([]string, len(newRuns))
	for j, r := range newRuns {
		if isWidthlessCode(r) {
			keys[j] = codeIdentity(r)
		}
	}
	bs := &boundaries{oldRuns: oldRuns, newRuns: newRuns, newCode: make([]int, len(oldRuns))}
	next := 0
	for i, r := range oldRuns {
		bs.newCode[i] = -1
		if !isWidthlessCode(r) {
			continue
		}
		k := codeIdentity(r)
		for j := next; j < len(newRuns); j++ {
			if keys[j] == k {
				bs.newCode[i], next = j, j+1
				break
			}
		}
	}
	return bs
}

// carry places the boundary at p in the old runs at text offset flat of the
// new runs. Where codes sit at that offset, the boundary goes after each one
// that came from a code before p; otherwise it takes the first position at the
// offset, so codes nothing places lead the span that follows.
func (bs *boundaries) carry(p RunPos, flat int) RunPos {
	r, off := runPosition(bs.newRuns, flat)
	if off > 0 {
		return RunPos{Run: r, Offset: off}
	}
	end := r
	for end < len(bs.newRuns) && runFlatLen(bs.newRuns[end]) == 0 {
		end++
	}
	at := r
	for i := 0; i < p.Run && i < len(bs.newCode); i++ {
		if j := bs.newCode[i]; j >= at && j < end {
			at = j + 1
		}
	}
	return RunPos{Run: at}
}

// isWidthlessCode reports whether a run is a code the text flattening gives no
// width: a placeholder, either half of a paired code, a subblock reference, or
// a plural or select whose branch is empty.
func isWidthlessCode(r Run) bool {
	return r.Text == nil && runFlatLen(r) == 0
}

// codeIdentity names a code for pairing across a rewrite: its kind and id, or,
// for a run that carries no id, its canonical JSON.
func codeIdentity(r Run) string {
	if id := r.RunID(); id != "" {
		return string(r.Kind()) + ":" + id
	}
	return string(CanonicalRunsJSON([]Run{r}))
}

// DropOverlays removes every overlay on one edition of b (the zero key names
// the edition the block was read in): the opaque rewrite path (AD-006), where a whole
// replacement with no derivable mapping cannot rebase run-anchored spans.
// Overlays on other editions are untouched. It returns the number of overlays
// dropped.
func DropOverlays(b *Block, edition EditionKey) int {
	if b == nil || len(b.Overlays) == 0 {
		return 0
	}
	dropped := 0
	out := b.Overlays[:0]
	for _, o := range b.Overlays {
		if o.onEdition(edition) {
			dropped++
			continue
		}
		out = append(out, o)
	}
	b.Overlays = out
	return dropped
}

// OverlaysInBounds reports whether every span of every overlay on one edition
// (the zero key names the edition the block was read in) anchors to a valid position in
// runs, the edition's content. It is the backstop after a rewrite: the rewrite
// must drop or rebase (RemapOverlays) the edition's overlays so no span
// dangles. When a span is out of bounds it returns that overlay's type and
// false.
func (b *Block) OverlaysInBounds(edition EditionKey, runs []Run) (OverlayType, bool) {
	for i := range b.Overlays {
		o := &b.Overlays[i]
		if !o.onEdition(edition) {
			continue
		}
		for _, s := range o.Spans {
			if !s.Range.Resolves(runs) {
				return o.Type, false
			}
		}
	}
	return "", true
}

// Resolves reports whether the anchor addresses something that exists in runs.
// A block anchor always does. The path of any other anchor has to resolve, to a
// sequence that holds the run or the branch it names, or that has its positions
// in bounds (InBounds).
func (a Anchor) Resolves(runs []Run) bool {
	seq, ok := ResolveRunPath(runs, a.Path)
	if !ok {
		return false
	}
	switch a.Kind {
	case AnchorBlock:
		return true
	case AnchorRun:
		for _, r := range seq {
			if a.RunID != "" && r.RunID() == a.RunID {
				return true
			}
		}
		return false
	case AnchorForm:
		for _, r := range seq {
			if r.Plural != nil {
				if _, ok := r.Plural.Forms[PluralForm(a.Key)]; ok {
					return true
				}
			}
			if r.Select != nil {
				if _, ok := r.Select.Cases[a.Key]; ok {
					return true
				}
			}
		}
		return false
	}
	return a.InBounds(seq)
}

// ResolveRunPath returns the run sequence path addresses inside runs. An empty
// path is runs itself. An index step picks a run of the current sequence, which
// must be a plural or a select; the step after it names the form or case whose
// sequence the walk continues in. A path that ends on an index, indexes past a
// sequence, or names a branch the run does not have resolves to nothing.
func ResolveRunPath(runs []Run, path RunPath) ([]Run, bool) {
	seq := runs
	var at *Run
	for _, step := range path {
		switch step.Kind {
		case StepIndex:
			if at != nil || step.Index < 0 || step.Index >= len(seq) {
				return nil, false
			}
			at = &seq[step.Index]
		case StepPlural:
			if at == nil || at.Plural == nil {
				return nil, false
			}
			form, ok := at.Plural.Forms[step.PluralForm]
			if !ok {
				return nil, false
			}
			seq, at = form, nil
		case StepSelect:
			if at == nil || at.Select == nil {
				return nil, false
			}
			c, ok := at.Select.Cases[step.SelectValue]
			if !ok {
				return nil, false
			}
			seq, at = c, nil
		default:
			return nil, false
		}
	}
	if at != nil {
		return nil, false
	}
	return seq, true
}
