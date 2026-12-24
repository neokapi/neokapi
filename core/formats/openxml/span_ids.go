package openxml

import "strconv"

// spanIDs hands out inline-code ids for one block, and remembers which open a
// close belongs to.
//
// The two halves of a span carry one id, as they do in the other readers: a
// bold span opens as `c1` and closes as `c1`, and an italic inside it is `c2`.
// XLIFF pairs its `<pc id>` the same way, and core/model reads the pairs by id.
// The guard on `kapi apply` accepts an edit when each close has its open, so a
// block whose halves do not pair takes no edit. A text edit that empties a span
// removes the two halves with its id, so an id shared by a link's end and a bold
// span's start would leave the part malformed.
//
// The zero value is ready to use.
type spanIDs struct {
	// next is the number the following freshly-allocated id takes.
	next int
	// open is the ids of spans awaiting their close, innermost last.
	//
	// A stack works because a close is always emitted for the innermost open
	// span: appendClosingRuns walks the formatting flags in reverse of
	// appendOpeningRuns, and a wrapper (a hyperlink, a content control, a
	// tracked insertion) closes the formatting that is open both where it
	// starts and where it ends.
	open []string
}

// placeholder allocates an id for a standalone code, which has no other half.
func (s *spanIDs) placeholder() string {
	s.next++
	return "c" + strconv.Itoa(s.next)
}

// openSpan allocates an id and remembers it for the matching close.
func (s *spanIDs) openSpan() string {
	id := s.placeholder()
	s.open = append(s.open, id)
	return id
}

// closeSpan returns the id of the innermost span still open.
//
// A close with nothing open means the source's markup does not nest, and a
// reader cannot repair that. The close gets a fresh id. The block is then
// unbalanced, so the fidelity guard refuses an edit to it.
func (s *spanIDs) closeSpan() string {
	if len(s.open) == 0 {
		return s.placeholder()
	}
	id := s.open[len(s.open)-1]
	s.open = s.open[:len(s.open)-1]
	return id
}
