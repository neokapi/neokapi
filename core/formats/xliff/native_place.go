package xliff

import (
	"errors"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// Why the writer refuses to place a unit's inline codes. Each is the reason
// of a format.BlockRefusedError that names the unit.
var (
	// errCodeNotHeld: the content holds a code the stored body has no
	// element for, so the writer has no bytes to write it with.
	errCodeNotHeld = errors.New("it holds an inline code the file does not hold for it")
	// errCodeCopied: the content holds a code twice that the stored body
	// holds once, and its element may not be copied.
	errCodeCopied = errors.New("it holds an inline code twice that the file holds once, and that code cannot be copied")
	// errCodeNesting: a <g> or <mrk> is one element in the file, so the
	// content must begin and end it inside the same element.
	errCodeNesting = errors.New("it begins or ends a paired code that is one element in the file across another, and elements cannot overlap")
)

// errSegmentsDiffer is why the writer refuses content that is not divided
// into the segments the body holds for it: a translation given whole for a
// unit of two segments. The body's <mrk mtype="seg"> elements pair each
// segment with its source segment, and content with no such division would
// be written into the first of them, with the others left empty.
var errSegmentsDiffer = errors.New("it is not divided into the segments the file holds for it, so its words cannot be written to the segments they belong to")

// cannotPlace reports whether err says a body has no place for a unit's
// content, as against a failure to write.
func cannotPlace(err error) bool {
	return errors.Is(err, errCodesDiffer) || errors.Is(err, errCodeNotHeld) ||
		errors.Is(err, errCodeCopied) || errors.Is(err, errCodeNesting) ||
		errors.Is(err, errSegmentsDiffer)
}

// renderInlines writes runs into the shape of inls. Runs that hold the codes
// of inls in order are placed by the codes around them (runCursor). Other
// runs are written from the runs themselves when lift says the reader gave
// every code of inls as a run (writeFromRuns), and refused when it did not:
// a code the reader never gave cannot be told from one an edit removed.
func renderInlines(b *strings.Builder, inls []Inline, runs []model.Run, opts renderOpts, lift bool) error {
	cur, err := newRunCursor(runs, inls)
	if err == nil {
		emitInlinesOpts(b, inls, cur, true, opts)
		cur.flushSurplus(b, opts)
		return nil
	}
	if !lift {
		return err
	}
	var out strings.Builder
	if err := writeFromRuns(&out, inls, runs, opts); err != nil {
		return err
	}
	b.WriteString(out.String())
	return nil
}

// heldCode is one code of a stored body, as a run names it, with the element
// that writes it.
type heldCode struct {
	code inlineCode
	node *Inline
	// end says the code is the end tag of a <g> or <mrk>.
	end  bool
	used bool
}

// heldCodes appends the codes of inls with their elements, in the order and
// under the names inlineCodes gives them.
func heldCodes(held []heldCode, inls []Inline) []heldCode {
	for i := range inls {
		in := &inls[i]
		switch {
		case in.G != nil:
			id := AttrLookup(in.G.Attrs, "id")
			held = append(held, heldCode{code: inlineCode{model.RunKindPcOpen, id}, node: in})
			held = heldCodes(held, in.G.Children)
			held = append(held, heldCode{code: inlineCode{model.RunKindPcClose, id}, node: in, end: true})
		case in.Mrk != nil:
			mid := AttrLookup(in.Mrk.Attrs, "mid")
			held = append(held, heldCode{code: inlineCode{model.RunKindPcOpen, mid}, node: in})
			held = heldCodes(held, in.Mrk.Children)
			held = append(held, heldCode{code: inlineCode{model.RunKindPcClose, mid}, node: in, end: true})
		case in.Sub != nil:
			held = heldCodes(held, in.Sub.Children)
		default:
			if codes := inlineCodes(nil, inls[i:i+1]); len(codes) == 1 {
				held = append(held, heldCode{code: codes[0], node: in})
			}
		}
	}
	return held
}

// takeCode returns the element of held that writes code: the first one no
// run took yet, or one a run took already when its element may be copied.
func takeCode(held []heldCode, code inlineCode) (*heldCode, error) {
	for i := range held {
		if !held[i].used && held[i].code == code {
			held[i].used = true
			return &held[i], nil
		}
	}
	for i := range held {
		if held[i].code == code {
			if !mayCopy(held[i].node) {
				return nil, errCodeCopied
			}
			return &held[i], nil
		}
	}
	return nil, errCodeNotHeld
}

// mayCopy reports whether an element may be written more than once. XLIFF
// 1.2 gives <g>, <x/>, <bx/> and <ex/> a clone attribute for it, with yes as
// its default. The other inline elements have none: their ids are unique in
// a unit.
func mayCopy(in *Inline) bool {
	var attrs []Attr
	switch {
	case in.G != nil:
		attrs = in.G.Attrs
	case in.X != nil:
		attrs = in.X.Attrs
	case in.Bx != nil:
		attrs = in.Bx.Attrs
	case in.Ex != nil:
		attrs = in.Ex.Attrs
	default:
		return false
	}
	return AttrLookup(attrs, "clone") != "no"
}

// subTexts counts the text runs the reader gives after a code for the
// sub-flows inside it (codeDataAndSubs).
func subTexts(in *Inline) int {
	var inner []Inline
	switch {
	case in.Bpt != nil:
		inner = in.Bpt.Inner
	case in.Ept != nil:
		inner = in.Ept.Inner
	case in.Ph != nil:
		inner = in.Ph.Inner
	case in.It != nil:
		inner = in.It.Inner
	}
	_, subs := codeDataAndSubs(inner)
	return len(subs)
}

// bareSub reports whether inls hold a <sub> outside any code. The reader
// gives no run for one, so content cannot be written from its runs there.
func bareSub(inls []Inline) bool {
	for i := range inls {
		switch in := &inls[i]; {
		case in.Sub != nil:
			return true
		case in.G != nil && bareSub(in.G.Children), in.Mrk != nil && bareSub(in.Mrk.Children):
			return true
		}
	}
	return false
}

// writeFromRuns writes runs in their own order, taking each code's bytes
// from the element of inls that holds it. The text between two codes of the
// runs is written between them. A code the runs moved is written where the
// runs have it, and a code they no longer hold is left out.
//
// A <g> or <mrk> is one element, so a run sequence that begins or ends one
// across another cannot be written (errCodeNesting). A code inls do not hold
// has no bytes (errCodeNotHeld), and a code held once is written twice only
// where its element may be copied (errCodeCopied).
func writeFromRuns(b *strings.Builder, inls []Inline, runs []model.Run, opts renderOpts) error {
	if bareSub(inls) {
		return errCodesDiffer
	}
	held := heldCodes(nil, inls)
	gaps, codes := splitAtCodes(runs)
	// open holds the <g> and <mrk> elements begun and not ended, innermost
	// last. taken counts the text runs after a code that its sub-flows took.
	var open []*Inline
	taken := 0
	for i := 0; ; i++ {
		for _, text := range gaps[i][taken:] {
			b.WriteString(opts.escapeText(text))
		}
		taken = 0
		if i == len(codes) {
			break
		}
		hc, err := takeCode(held, codes[i])
		if err != nil {
			return err
		}
		switch in := hc.node; {
		case hc.end:
			if len(open) == 0 || open[len(open)-1] != in {
				return errCodeNesting
			}
			open = open[:len(open)-1]
			if in.G != nil {
				b.WriteString("</g>")
			} else {
				b.WriteString("</mrk>")
			}
		case in.G != nil:
			open = append(open, in)
			b.WriteString("<g")
			writeAttrs(b, in.G.Attrs)
			b.WriteString(">")
		case in.Mrk != nil:
			open = append(open, in)
			b.WriteString("<mrk")
			writeAttrs(b, in.Mrk.Attrs)
			b.WriteString(">")
		default:
			// A code that stands alone, written whole. The text runs after
			// it fill the sub-flows inside it, as the reader gave them.
			subs := gaps[i+1]
			taken = min(subTexts(in), len(subs))
			cur := &runCursor{gaps: [][]string{nil, subs[:taken]}}
			emitInlinesOpts(b, []Inline{*in}, cur, true, opts)
		}
	}
	if len(open) > 0 {
		return errCodeNesting
	}
	return nil
}

// errReadShort is why the writer refuses an edit to a unit the reader gave
// less of than the file holds: text between two segments, codes around
// them. Written from its runs, the unit would lose what no run holds.
var errReadShort = errors.New("the file holds more for it than the content it was read as, so an edit cannot be written without losing that")

// sourceReadsWhole reports whether runs, the source as the reader gave it,
// write the <source> body back as it was read. When they do, the runs hold
// everything the body holds, and an edit can be written from them.
func sourceReadsWhole(nc *NativeContent, runs []model.Run) bool {
	if nc == nil {
		return false
	}
	text, err := renderNativeWithRunsOpts(nc, runs, renderOpts{}, false)
	return err == nil && text == renderNativeVerbatimOpts(nc, renderOpts{})
}

// targetReadsWhole is sourceReadsWhole for a <target> body and the segments
// of the translation as the reader gave them. A target that held no content
// was read as no segments at all, and is whole when its body is its empty
// segment markers and nothing else.
func targetReadsWhole(nc *NativeContent, segs []segView) bool {
	if nc == nil {
		return false
	}
	if len(segs) == 0 {
		mrks := 0
		for _, in := range nc.Inlines {
			if in.Mrk != nil {
				mrks++
			}
		}
		segs = make([]segView, max(mrks, 1))
	}
	text, err := renderBodyWithSegmentsOpts(nc, segs, renderOpts{}, false, false)
	return err == nil && text == renderNativeVerbatimOpts(nc, renderOpts{})
}
