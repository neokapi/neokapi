package xliff

import (
	"errors"
	"slices"
	"strings"

	"golang.org/x/text/encoding"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/xmlesc"
)

// renderOpts controls optional escaping behaviors during IR rendering.
// Threaded through the emit walkers so OkapiCompatConfig flags can
// influence text emission without leaking into the IR data structures.
type renderOpts struct {
	// EncodableAs, when non-nil, drives encoder-aware entity escaping:
	// runes the encoder cannot represent are emitted as `&#xNNNN;`
	// entities. Used to mirror okapi's XMLEncoder behavior when the
	// source declared a non-UTF-8 encoding (windows-1252, ISO-8859-1).
	// nil = no encoding-aware escaping (UTF-8 sources or flag off).
	EncodableAs *encoding.Encoder
	// StripCREntities post-processes emitted text to drop &#xD; entity
	// sequences (matching okapi's CR-loss behavior).
	StripCREntities bool
	// KeepSpelling writes each element's tags and the unchanged parts of
	// each text node as the reader read them (Spelling, Text.Raw). It is
	// off while an okapi-compat flag asks for Okapi's spelling of every
	// unit, and for bodies that carry no spelling.
	KeepSpelling bool
}

func (o renderOpts) escapeText(s string) string {
	out := xmlEscapeText(s)
	if o.EncodableAs != nil {
		out = escapeUnencodableAsEntities(out, o.EncodableAs)
	}
	if o.StripCREntities {
		out = stripCDataCREntities(out)
	}
	return out
}

// renderNativeWithRuns serializes a NativeContent back to xliff inline
// bytes. Inline-element bytes (bpt/ept/ph/it/g/x/bx/ex/mrk/sub) come
// from the native IR with full attribute fidelity. Text-node bytes
// come from the supplied Runs in order, so tools that mutate text
// (pseudo-translate, AI-translate) propagate while inline-code
// attributes survive.
//
// The runs are the content; the IR is only its shape. Where the two
// disagree on how much text there is, the runs win: a text node the runs
// no longer reach emits nothing, and runs the IR has no node for are
// written where they stand among the codes (see runCursor). Okapi renders
// a `<target>` from its TextFragment alone (XLIFFSkeletonWriter), so this
// is the same decision, with the inline-code fidelity a stored body buys.
//
// Where the two disagree on the codes, the runs are written in their own
// order with each code's bytes from the IR, when lift allows it, and refused
// otherwise (renderInlines).
func renderNativeWithRuns(nc *NativeContent, runs []model.Run) (string, error) {
	return renderNativeWithRunsOpts(nc, runs, renderOpts{}, false)
}

func renderNativeWithRunsOpts(nc *NativeContent, runs []model.Run, opts renderOpts, lift bool) (string, error) {
	if nc == nil {
		return "", nil
	}
	var b strings.Builder
	if err := renderInlines(&b, nc.Inlines, runs, opts, lift); err != nil {
		return "", err
	}
	return b.String(), nil
}

// errCodesDiffer says a unit's content holds other inline codes than the
// body the unit was read with, or the same codes in another order, so its
// text cannot be placed by the codes around it. It is why the writer refuses
// such a unit when the reader did not give every code of the body as a run:
// a code the content lacks may be one the reader never gave, and writing
// from the runs would then leave it out of the file.
var errCodesDiffer = errors.New("its inline codes are not the ones the file holds for it, in the same order, so the text cannot be placed among them")

// renderNativeVerbatimOpts re-emits a captured body exactly as it was read,
// with no run substitution. The caller must have established that the model
// still reads the way the capture does (sourceBodyIsCurrent); otherwise the
// captured bytes are a stale copy of content something has since edited.
func renderNativeVerbatimOpts(nc *NativeContent, opts renderOpts) string {
	if nc == nil {
		return ""
	}
	var b strings.Builder
	emitInlinesOpts(&b, nc.Inlines, nil, true, opts)
	return b.String()
}

// runCursor hands the model's text runs to the IR's text nodes as they are
// emitted. The text inside a code stays as it is. A nil *runCursor means the
// IR's own text is authoritative and nothing is substituted.
//
// An inline element marks the text it contains or stands beside, so text keeps
// its place among the codes. The runs hold the codes the IR holds, in the
// IR's order (newRunCursor refuses any other). The text runs between two
// codes fill the text nodes between the same two codes, one run per node,
// and a run no node took is written before the next code. A text run added
// before the first one then leaves every code where it was.
type runCursor struct {
	// gaps holds the text runs before each code and after the last.
	// gaps[gap][idx] is the next text run.
	gaps [][]string
	gap  int
	idx  int
	// inCode counts the bpt, ept, ph and it elements the emitter is inside.
	// An element there is part of a code's content and no code of the runs.
	inCode int
}

// newRunCursor returns the cursor that fills the text nodes of inls from
// runs, errCodesDiffer when runs hold other codes than inls, or the same in
// another order, and errNoPluralInUnit when runs hold a plural or a select.
func newRunCursor(runs []model.Run, inls []Inline) (*runCursor, error) {
	gaps, codes, err := splitAtCodes(runs)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(codes, inlineCodes(nil, inls)) {
		return nil, errCodesDiffer
	}
	return &runCursor{gaps: gaps}, nil
}

// pending returns the text runs before the next code.
func (c *runCursor) pending() []string {
	if c.gap >= len(c.gaps) {
		return nil
	}
	return c.gaps[c.gap]
}

// next returns the text for the next IR text node, and false when the runs
// hold no more text before the next code. That is a deletion: a tool that
// drops a text run leaves the IR with a node the content no longer fills.
func (c *runCursor) next() (string, bool) {
	texts := c.pending()
	if c.idx >= len(texts) {
		return "", false
	}
	s := texts[c.idx]
	c.idx++
	return s, true
}

// code is called where the emitter reaches a code that is a run of its own.
// It writes the text runs before that code that no text node took, and moves
// to the text after it.
func (c *runCursor) code(b *strings.Builder, opts renderOpts) {
	if c == nil || c.inCode > 0 {
		return
	}
	c.flushSurplus(b, opts)
	c.gap++
	c.idx = 0
}

// flushSurplus emits the runs before the next code that the IR had no node
// for, so text a tool appended past the end of the captured shape still
// reaches the file.
func (c *runCursor) flushSurplus(b *strings.Builder, opts renderOpts) {
	if c == nil {
		return
	}
	for texts := c.pending(); c.idx < len(texts); c.idx++ {
		b.WriteString(opts.escapeText(texts[c.idx]))
	}
}

// inlineCode names one code of a run sequence for alignment: whether it opens,
// closes or stands alone, and its id.
type inlineCode struct {
	kind model.RunKind
	id   string
}

// splitAtCodes returns the codes of runs in order, and the text runs before
// each code and after the last, so gaps holds one more entry than codes. A
// plural or a select refuses the block (errNoPluralInUnit): a unit holds one
// form of its text.
func splitAtCodes(runs []model.Run) (gaps [][]string, codes []inlineCode, err error) {
	gaps = [][]string{nil}
	code := func(kind model.RunKind, id string) {
		codes = append(codes, inlineCode{kind, id})
		gaps = append(gaps, nil)
	}
	for _, r := range runs {
		switch r.Kind() {
		case model.RunKindText:
			gaps[len(gaps)-1] = append(gaps[len(gaps)-1], r.Text.Text)
		case model.RunKindPh:
			code(model.RunKindPh, r.Ph.ID)
		case model.RunKindPcOpen:
			code(model.RunKindPcOpen, r.PcOpen.ID)
		case model.RunKindPcClose:
			code(model.RunKindPcClose, r.PcClose.ID)
		case model.RunKindSub:
			code(model.RunKindSub, r.Sub.ID)
		case model.RunKindPlural, model.RunKindSelect:
			return nil, nil, errNoPluralInUnit
		}
	}
	return gaps, codes, nil
}

// inlineCodes appends the codes the reader gives for inls (nativeToRuns), in
// the order emitInlinesOpts reaches them, each where the emitter calls
// runCursor.code. The content of a bpt, ept, ph or it gives no code of its
// own.
func inlineCodes(codes []inlineCode, inls []Inline) []inlineCode {
	for i := range inls {
		in := &inls[i]
		switch {
		case in.G != nil:
			id := AttrLookup(in.G.Attrs, "id")
			codes = append(codes, inlineCode{model.RunKindPcOpen, id})
			codes = inlineCodes(codes, in.G.Children)
			codes = append(codes, inlineCode{model.RunKindPcClose, id})
		case in.Mrk != nil:
			mid := AttrLookup(in.Mrk.Attrs, "mid")
			codes = append(codes, inlineCode{model.RunKindPcOpen, mid})
			codes = inlineCodes(codes, in.Mrk.Children)
			codes = append(codes, inlineCode{model.RunKindPcClose, mid})
		case in.X != nil:
			codes = append(codes, inlineCode{xKind(in.X), AttrLookup(in.X.Attrs, "id")})
		case in.Bx != nil:
			codes = append(codes, inlineCode{model.RunKindPcOpen, AttrLookup(in.Bx.Attrs, "id")})
		case in.Ex != nil:
			codes = append(codes, inlineCode{model.RunKindPcClose, AttrLookup(in.Ex.Attrs, "id")})
		case in.Bpt != nil:
			codes = append(codes, inlineCode{model.RunKindPcOpen, AttrLookup(in.Bpt.Attrs, "id")})
		case in.Ept != nil:
			codes = append(codes, inlineCode{model.RunKindPcClose, AttrLookup(in.Ept.Attrs, "id")})
		case in.Ph != nil:
			codes = append(codes, inlineCode{model.RunKindPh, AttrLookup(in.Ph.Attrs, "id")})
		case in.It != nil:
			kind := model.RunKindPh
			switch AttrLookup(in.It.Attrs, "pos") {
			case "open":
				kind = model.RunKindPcOpen
			case "close":
				kind = model.RunKindPcClose
			}
			codes = append(codes, inlineCode{kind, AttrLookup(in.It.Attrs, "id")})
		case in.Sub != nil:
			codes = inlineCodes(codes, in.Sub.Children)
		}
	}
	return codes
}

// sourceBodyIsCurrent reports whether a captured <source> body may still be
// re-emitted verbatim: the block's source must read exactly as it did when the
// capture was taken. See SourceBodyNativeAnnotation.SourceAsRead for why the
// witness is a snapshot rather than something derived from the capture.
//
// The comparison is of edit text, which shows each inline code as a
// placeholder: a source whose words stayed and whose code moved is edited.
func sourceBodyIsCurrent(sa *SourceBodyNativeAnnotation, block *model.Block) bool {
	if sa == nil || sa.SourceAsRead == "" {
		// No witness: either a genuinely empty source (in which case the
		// block's source is empty too and the capture is trivially current)
		// or an annotation that lost its snapshot, which must not be trusted.
		return len(format.AuthoritativeRuns(block)) == 0
	}
	return model.RunsWitnessText(format.AuthoritativeRuns(block)) == sa.SourceAsRead
}

// emitInlinesOpts walks an inline tree and emits XML. Two things decide where a
// text node's bytes come from:
//
//   - `cur`, the model's run cursor. Nil means the IR's own text is
//     authoritative: a verbatim re-emission, or a skeleton fragment (the
//     whitespace between mrks) that no run corresponds to.
//   - `translatable`, which is false inside bpt/ept/ph/it inner content
//     (opaque native code) and true again inside a <sub> sub-flow, whose
//     text is content.
//
// With a cursor and translatable set, the runs are the content: a node the
// cursor cannot fill emits nothing, because the tool that shortened the runs
// deleted that text. Emitting the IR's copy instead is how a trimmed trailing
// space, and a pair of runs a tool collapsed into one, came back into the file.
//
// `opts` carries optional text-emission behaviors threaded down from
// the writer's OkapiCompatConfig (e.g. non-ASCII entity escaping).
func emitInlinesOpts(b *strings.Builder, inls []Inline, cur *runCursor, translatable bool, opts renderOpts) {
	for _, in := range inls {
		switch {
		case in.Text != nil:
			if cur == nil || !translatable {
				b.WriteString(opts.respell(in.Text, in.Text.Content))
				continue
			}
			if text, ok := cur.next(); ok {
				b.WriteString(opts.respell(in.Text, text))
			}
		case in.G != nil:
			cur.code(b, opts)
			var inner strings.Builder
			emitInlinesOpts(&inner, in.G.Children, cur, translatable, opts)
			cur.code(&inner, opts)
			opts.writeElement(b, "g", in.G.Attrs, in.G.Tag, inner.String())
		case in.X != nil:
			cur.code(b, opts)
			opts.writeEmptyElement(b, "x", in.X.Attrs, in.X.Tag)
		case in.Bx != nil:
			cur.code(b, opts)
			opts.writeEmptyElement(b, "bx", in.Bx.Attrs, in.Bx.Tag)
		case in.Ex != nil:
			cur.code(b, opts)
			opts.writeEmptyElement(b, "ex", in.Ex.Attrs, in.Ex.Tag)
		case in.Bpt != nil:
			cur.code(b, opts)
			opts.writeElement(b, "bpt", in.Bpt.Attrs, in.Bpt.Tag, codeContent(in.Bpt.Inner, cur, opts))
		case in.Ept != nil:
			cur.code(b, opts)
			opts.writeElement(b, "ept", in.Ept.Attrs, in.Ept.Tag, codeContent(in.Ept.Inner, cur, opts))
		case in.Ph != nil:
			cur.code(b, opts)
			opts.writeElement(b, "ph", in.Ph.Attrs, in.Ph.Tag, codeContent(in.Ph.Inner, cur, opts))
		case in.It != nil:
			cur.code(b, opts)
			opts.writeElement(b, "it", in.It.Attrs, in.It.Tag, codeContent(in.It.Inner, cur, opts))
		case in.Mrk != nil:
			cur.code(b, opts)
			var inner strings.Builder
			emitInlinesOpts(&inner, in.Mrk.Children, cur, translatable, opts)
			cur.code(&inner, opts)
			opts.writeElement(b, "mrk", in.Mrk.Attrs, in.Mrk.Tag, inner.String())
		case in.Sub != nil:
			// <sub> wraps a translatable sub-flow nested inside an
			// inline code. Even though the parent ph/bpt/it set
			// translatable=false, sub re-enables substitution for its
			// own children.
			var inner strings.Builder
			emitInlinesOpts(&inner, in.Sub.Children, cur, true, opts)
			opts.writeElement(b, "sub", in.Sub.Attrs, in.Sub.Tag, inner.String())
		}
	}
}

// codeContent writes the content of a bpt, ept, ph or it. It is native
// code, which the runs hold as the code's data, and its elements are no codes
// of the runs.
func codeContent(inner []Inline, cur *runCursor, opts renderOpts) string {
	if cur != nil {
		cur.inCode++
		defer func() { cur.inCode-- }()
	}
	var b strings.Builder
	emitInlinesOpts(&b, inner, cur, false, opts)
	return b.String()
}

// writeAttrs emits each attribute as ` ns:local="escaped-value"`,
// preserving the source's namespace prefix and order. The xliff reader
// captures attrs verbatim, so this preserves cms:*, MadCap:*, and other
// custom-namespace attributes that the well-known semantic fields don't
// surface.
func writeAttrs(b *strings.Builder, attrs []Attr) {
	for _, a := range attrs {
		b.WriteString(` `)
		if a.Space != "" {
			b.WriteString(a.Space)
			b.WriteString(`:`)
		}
		b.WriteString(a.Local)
		b.WriteString(`="`)
		b.WriteString(xmlesc.Attr(a.Value))
		b.WriteString(`"`)
	}
}

// renderBodyWithSegments renders a full <source>/<target> body IR
// where top-level <mrk mtype="seg"> wrappers map to the supplied
// segments by position. Inside each mrk, text comes from the matching
// segment's TextRuns; everything else (mrk attributes, between-mrk
// whitespace, top-level inline codes) comes from the native IR
// verbatim.
//
// When the body contains no top-level mrks, this is equivalent to
// renderNativeWithRuns(nc, segs[0].Runs): a flat unsegmented body.
func renderBodyWithSegments(nc *NativeContent, segs []segView) (string, error) {
	return renderBodyWithSegmentsOpts(nc, segs, renderOpts{}, false, false)
}

// renderBodyWithSegmentsOpts is the opts-aware variant. unwrapSingleMrk
// strips a single top-level <mrk mtype="seg"> wrapper when there's
// exactly one such mrk in the body, mimicking okapi's behavior of
// dropping single-segment seg-source segmentation on round-trip.
//
// lift says the reader gave every code of the body as a run, so content with
// other codes is written from its runs (renderInlines).
func renderBodyWithSegmentsOpts(nc *NativeContent, segs []segView, opts renderOpts, unwrapSingleMrk, lift bool) (string, error) {
	if nc == nil {
		return "", nil
	}
	if hasIgnorable(segs) {
		// The segments come with the content between them, as the reader
		// gives a segmented body.
		if _, segmented := splitBody(nc); !segmented && len(contentSegments(segs)) == 1 {
			// A body with no segment marker holds the whole content.
			var runs []model.Run
			for _, s := range segs {
				runs = append(runs, s.Runs...)
			}
			return renderNativeWithRunsOpts(nc, runs, opts, lift)
		}
		return renderSegmentedBody(nc, segs, opts, lift)
	}
	// mrkCount counts the segment markers of the body, and mrks every
	// top-level <mrk>: each takes one segment below.
	mrkCount, mrks := 0, 0
	for _, in := range nc.Inlines {
		if in.Mrk != nil {
			mrks++
			if mrkAttrIsSeg(in.Mrk) {
				mrkCount++
			}
		}
	}
	// The content is written segment by segment, so it must come divided as
	// the body is: one segment for a body with no segment marker, and one
	// per <mrk> otherwise. Content divided otherwise would have segments
	// left out of the file, or left empty in it.
	if want := max(mrks, 1); mrkCount == 0 && len(segs) > 1 || mrkCount > 0 && len(segs) != want {
		return "", errSegmentsDiffer
	}
	if mrkCount > 0 && mrks < len(nc.Inlines) {
		// The body holds content between or around its segments, which the
		// reader gives as ignorable spans. Segments that come without them
		// would read back with content they do not hold.
		return "", errSegmentsDiffer
	}
	if mrkCount == 0 {
		var runs []model.Run
		if len(segs) > 0 {
			runs = segs[0].Runs
		}
		return renderNativeWithRunsOpts(nc, runs, opts, lift)
	}
	if unwrapSingleMrk && mrkCount == 1 {
		// Walk the IR but render the single mrk's children inline
		// without the wrapper. Between-mrk content (whitespace usually)
		// is suppressed: okapi's unwrap collapses to just the inner
		// segment text.
		var b strings.Builder
		var segRuns []model.Run
		if len(segs) > 0 {
			segRuns = segs[0].Runs
		}
		var children []Inline
		for _, in := range nc.Inlines {
			if in.Mrk != nil && mrkAttrIsSeg(in.Mrk) {
				children = in.Mrk.Children
			}
		}
		// The mrk's children are written; the other inlines (whitespace
		// between mrks, etc.) are dropped.
		if err := renderInlines(&b, children, segRuns, opts, lift); err != nil {
			return "", err
		}
		return b.String(), nil
	}
	var b strings.Builder
	mrkIdx := 0
	for _, in := range nc.Inlines {
		if in.Mrk != nil {
			var segRuns []model.Run
			if mrkIdx < len(segs) {
				segRuns = segs[mrkIdx].Runs
			}
			// Text a tool added past the segment's captured shape belongs inside
			// the segment's own mrk, not after the last one.
			var inner strings.Builder
			if err := renderInlines(&inner, in.Mrk.Children, segRuns, opts, lift); err != nil {
				return "", err
			}
			opts.writeElement(&b, "mrk", in.Mrk.Attrs, in.Mrk.Tag, inner.String())
			mrkIdx++
			continue
		}
		// Static skeleton content between or around mrks (often just
		// whitespace). It belongs to no segment, so no run governs it and the
		// IR's own bytes are emitted.
		emitInlinesOpts(&b, []Inline{in}, nil, true, opts)
	}
	return b.String(), nil
}

// mrkAttrIsSeg reports whether a Mrk node is an mtype="seg"
// segmentation marker (vs. some other annotation marker like
// mtype="x-…" used for check notes etc.).
func mrkAttrIsSeg(m *Mrk) bool {
	return AttrLookup(m.Attrs, "mtype") == "seg"
}

// xKind is the run kind an <x> reads as: a sub-block reference when its xid
// names the unit holding a sub-flow, else a placeholder.
func xKind(x *X) model.RunKind {
	if AttrLookup(x.Attrs, "xid") != "" {
		return model.RunKindSub
	}
	return model.RunKindPh
}
