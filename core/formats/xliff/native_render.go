package xliff

import (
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
// written where they stand among the codes (see runCursor). Upstream okapi
// renders a `<target>` from its TextFragment alone
// (XLIFFSkeletonWriter.getSegmentedOutput → XLIFFContent), with no
// stored body to fall back on, so this is the same content decision made
// while keeping the inline-code fidelity a stored body buys.
func renderNativeWithRuns(nc *NativeContent, runs []model.Run) string {
	return renderNativeWithRunsOpts(nc, runs, renderOpts{})
}

func renderNativeWithRunsOpts(nc *NativeContent, runs []model.Run, opts renderOpts) string {
	if nc == nil {
		return ""
	}
	var b strings.Builder
	cur := newRunCursor(runs, nc.Inlines)
	emitInlinesOpts(&b, nc.Inlines, cur, true, opts)
	cur.flushSurplus(&b, opts)
	return b.String()
}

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
// its place among the codes. When the runs hold the codes the IR holds, in the
// IR's order, the cursor is aligned: the text runs between two codes fill the
// text nodes between the same two codes, one run per node, and a run no node
// took is written before the next code. A text run added before the first one
// then leaves every code where it was.
//
// When the codes differ, the text runs fill the text nodes one per node in
// order.
type runCursor struct {
	// gaps holds the text runs before each code and after the last, when the
	// cursor is aligned. gaps[gap][idx] is the next text run.
	gaps    [][]string
	gap     int
	aligned bool
	// inCode counts the bpt, ept, ph and it elements the emitter is inside.
	// An element there is part of a code's content and no code of the runs.
	inCode int
	// texts and idx walk every text run in order, when the cursor is not
	// aligned. idx also walks the current gap of an aligned cursor.
	texts []string
	idx   int
}

// newRunCursor returns the cursor that fills the text nodes of inls from
// runs.
func newRunCursor(runs []model.Run, inls []Inline) *runCursor {
	gaps, codes := splitAtCodes(runs)
	if slices.Equal(codes, inlineCodes(nil, inls)) {
		return &runCursor{gaps: gaps, aligned: true}
	}
	return &runCursor{texts: extractTextRuns(runs)}
}

// pending returns the text runs the cursor is walking: every text run, or on
// an aligned cursor the ones before the next code.
func (c *runCursor) pending() []string {
	if !c.aligned {
		return c.texts
	}
	if c.gap >= len(c.gaps) {
		return nil
	}
	return c.gaps[c.gap]
}

// next returns the text for the next IR text node, and false when the runs are
// spent. That is a deletion: a tool that drops a trailing text run leaves the
// IR with a node the content no longer fills.
// An aligned cursor is spent when the runs hold no more text before the next
// code.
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
// On an aligned cursor it writes the text runs before that code that no text
// node took, and moves to the text after it.
func (c *runCursor) code(b *strings.Builder, opts renderOpts) {
	if c == nil || !c.aligned || c.inCode > 0 {
		return
	}
	c.flushSurplus(b, opts)
	c.gap++
	c.idx = 0
}

// flushSurplus emits the runs the IR had no node for, so text a tool appended
// past the end of the captured shape still reaches the file. On an aligned
// cursor these are the runs left before the next code.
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
// each code and after the last, so gaps holds one more entry than codes. It
// flattens a plural or select as extractTextRuns does.
func splitAtCodes(runs []model.Run) (gaps [][]string, codes []inlineCode) {
	gaps = [][]string{nil}
	code := func(kind model.RunKind, id string) {
		codes = append(codes, inlineCode{kind, id})
		gaps = append(gaps, nil)
	}
	var walk func([]model.Run)
	walk = func(runs []model.Run) {
		for _, r := range runs {
			switch {
			case r.Text != nil:
				gaps[len(gaps)-1] = append(gaps[len(gaps)-1], r.Text.Text)
			case r.Ph != nil:
				code(model.RunKindPh, r.Ph.ID)
			case r.PcOpen != nil:
				code(model.RunKindPcOpen, r.PcOpen.ID)
			case r.PcClose != nil:
				code(model.RunKindPcClose, r.PcClose.ID)
			case r.Plural != nil:
				if form, ok := r.Plural.Forms[model.PluralOther]; ok {
					walk(form)
				}
			case r.Select != nil:
				if form, ok := r.Select.Cases["other"]; ok {
					walk(form)
				}
			}
		}
	}
	walk(runs)
	return gaps, codes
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
			codes = append(codes, inlineCode{model.RunKindPh, AttrLookup(in.X.Attrs, "id")})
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

// extractTextRuns flattens a Run slice into the ordered text payloads.
// Plural and Select runs contribute their "other" branch's text so the
// downconversion stays consistent with model.Segment.Text().
func extractTextRuns(runs []model.Run) []string {
	var out []string
	collectTexts(&out, runs)
	return out
}

func collectTexts(out *[]string, runs []model.Run) {
	for _, r := range runs {
		switch {
		case r.Text != nil:
			*out = append(*out, r.Text.Text)
		case r.Plural != nil:
			if form, ok := r.Plural.Forms[model.PluralOther]; ok {
				collectTexts(out, form)
			}
		case r.Select != nil:
			if form, ok := r.Select.Cases["other"]; ok {
				collectTexts(out, form)
			}
		}
	}
}

// sourceBodyIsCurrent reports whether a captured <source> body may still be
// re-emitted verbatim: the block's source must read exactly as it did when the
// capture was taken. See SourceBodyNativeAnnotation.SourceAsRead for why the
// witness is a snapshot rather than something derived from the capture.
func sourceBodyIsCurrent(sa *SourceBodyNativeAnnotation, block *model.Block) bool {
	if sa == nil || sa.SourceAsRead == "" {
		// No witness: either a genuinely empty source (in which case the
		// block's source is empty too and the capture is trivially current)
		// or an annotation that lost its snapshot, which must not be trusted.
		return model.RunsText(format.AuthoritativeRuns(block)) == ""
	}
	return model.RunsText(format.AuthoritativeRuns(block)) == sa.SourceAsRead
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
				b.WriteString(opts.escapeText(in.Text.Content))
				continue
			}
			if text, ok := cur.next(); ok {
				b.WriteString(opts.escapeText(text))
			}
		case in.G != nil:
			cur.code(b, opts)
			b.WriteString("<g")
			writeAttrs(b, in.G.Attrs)
			b.WriteString(">")
			emitInlinesOpts(b, in.G.Children, cur, translatable, opts)
			cur.code(b, opts)
			b.WriteString("</g>")
		case in.X != nil:
			cur.code(b, opts)
			b.WriteString("<x")
			writeAttrs(b, in.X.Attrs)
			b.WriteString("/>")
		case in.Bx != nil:
			cur.code(b, opts)
			b.WriteString("<bx")
			writeAttrs(b, in.Bx.Attrs)
			b.WriteString("/>")
		case in.Ex != nil:
			cur.code(b, opts)
			b.WriteString("<ex")
			writeAttrs(b, in.Ex.Attrs)
			b.WriteString("/>")
		case in.Bpt != nil:
			cur.code(b, opts)
			b.WriteString("<bpt")
			writeAttrs(b, in.Bpt.Attrs)
			b.WriteString(">")
			emitCodeContent(b, in.Bpt.Inner, cur, opts)
			b.WriteString("</bpt>")
		case in.Ept != nil:
			cur.code(b, opts)
			b.WriteString("<ept")
			writeAttrs(b, in.Ept.Attrs)
			b.WriteString(">")
			emitCodeContent(b, in.Ept.Inner, cur, opts)
			b.WriteString("</ept>")
		case in.Ph != nil:
			cur.code(b, opts)
			b.WriteString("<ph")
			writeAttrs(b, in.Ph.Attrs)
			b.WriteString(">")
			emitCodeContent(b, in.Ph.Inner, cur, opts)
			b.WriteString("</ph>")
		case in.It != nil:
			cur.code(b, opts)
			b.WriteString("<it")
			writeAttrs(b, in.It.Attrs)
			b.WriteString(">")
			emitCodeContent(b, in.It.Inner, cur, opts)
			b.WriteString("</it>")
		case in.Mrk != nil:
			cur.code(b, opts)
			b.WriteString("<mrk")
			writeAttrs(b, in.Mrk.Attrs)
			b.WriteString(">")
			emitInlinesOpts(b, in.Mrk.Children, cur, translatable, opts)
			cur.code(b, opts)
			b.WriteString("</mrk>")
		case in.Sub != nil:
			b.WriteString("<sub")
			writeAttrs(b, in.Sub.Attrs)
			b.WriteString(">")
			// <sub> wraps a translatable sub-flow nested inside an
			// inline code. Even though the parent ph/bpt/it set
			// translatable=false, sub re-enables substitution for its
			// own children.
			emitInlinesOpts(b, in.Sub.Children, cur, true, opts)
			b.WriteString("</sub>")
		}
	}
}

// emitCodeContent emits the content of a bpt, ept, ph or it. It is native
// code, which the runs hold as the code's data, and its elements are no codes
// of the runs.
func emitCodeContent(b *strings.Builder, inner []Inline, cur *runCursor, opts renderOpts) {
	if cur != nil {
		cur.inCode++
		defer func() { cur.inCode-- }()
	}
	emitInlinesOpts(b, inner, cur, false, opts)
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
func renderBodyWithSegments(nc *NativeContent, segs []segView) string {
	return renderBodyWithSegmentsOpts(nc, segs, renderOpts{}, false)
}

// renderBodyWithSegmentsOpts is the opts-aware variant. unwrapSingleMrk
// strips a single top-level <mrk mtype="seg"> wrapper when there's
// exactly one such mrk in the body, mimicking okapi's behavior of
// dropping single-segment seg-source segmentation on round-trip.
func renderBodyWithSegmentsOpts(nc *NativeContent, segs []segView, opts renderOpts, unwrapSingleMrk bool) string {
	if nc == nil {
		return ""
	}
	mrkCount := 0
	for _, in := range nc.Inlines {
		if in.Mrk != nil {
			if mrkAttrIsSeg(in.Mrk) {
				mrkCount++
			}
		}
	}
	if mrkCount == 0 {
		var runs []model.Run
		if len(segs) > 0 {
			runs = segs[0].Runs
		}
		return renderNativeWithRunsOpts(nc, runs, opts)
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
		cur := newRunCursor(segRuns, children)
		for _, in := range nc.Inlines {
			if in.Mrk != nil && mrkAttrIsSeg(in.Mrk) {
				emitInlinesOpts(&b, in.Mrk.Children, cur, true, opts)
			}
			// drop other inlines (whitespace between mrks, etc.)
		}
		cur.flushSurplus(&b, opts)
		return b.String()
	}
	var b strings.Builder
	mrkIdx := 0
	for _, in := range nc.Inlines {
		if in.Mrk != nil {
			b.WriteString("<mrk")
			writeAttrs(&b, in.Mrk.Attrs)
			b.WriteString(">")
			var segRuns []model.Run
			if mrkIdx < len(segs) {
				segRuns = segs[mrkIdx].Runs
			}
			cur := newRunCursor(segRuns, in.Mrk.Children)
			emitInlinesOpts(&b, in.Mrk.Children, cur, true, opts)
			// Text a tool added past the segment's captured shape belongs inside
			// the segment's own mrk, not after the last one.
			cur.flushSurplus(&b, opts)
			b.WriteString("</mrk>")
			mrkIdx++
			continue
		}
		// Static skeleton content between or around mrks (often just
		// whitespace). It belongs to no segment, so no run governs it and the
		// IR's own bytes are emitted.
		emitInlinesOpts(&b, []Inline{in}, nil, true, opts)
	}
	return b.String()
}

// mrkAttrIsSeg reports whether a Mrk node is an mtype="seg"
// segmentation marker (vs. some other annotation marker like
// mtype="x-…" used for check notes etc.).
func mrkAttrIsSeg(m *Mrk) bool {
	return AttrLookup(m.Attrs, "mtype") == "seg"
}

// irLacksInlinesNeededByRuns reports whether the native IR `nc` has
// fewer inline-code wrappers (bpt/ept/ph/it/x/bx/ex/g) than the segs'
// runs collectively contain. Used by the writer to detect when the
// target body IR (typically near-trivial when the source target was
// `<target></target>` or whitespace) can't carry the inline-code
// structure of pseudo-translated runs that were borrowed from the
// source. When this returns true the writer falls back to source body
// IR for structural emission.
//
// We compare counts rather than shapes. The runs are ordered, but the
// runs' inline-code positions don't necessarily map one-to-one onto IR
// positions, especially when runs have been generated by a tool. A
// strict count mismatch is enough to prove the target IR is unusable.
func irLacksInlinesNeededByRuns(nc *NativeContent, segs []segView) bool {
	if nc == nil {
		return true
	}
	irCodes := countInlineCodes(nc.Inlines)
	runCodes := 0
	for _, s := range segs {
		for _, r := range s.Runs {
			switch {
			case r.Ph != nil, r.PcOpen != nil, r.PcClose != nil:
				runCodes++
			}
		}
	}
	return runCodes > irCodes
}

// countInlineCodes recursively counts the number of model.Run inline-
// code entries the IR inline tree would map to when round-tripped via
// the reader's parseInlineContent. <g> contributes TWO: PcOpen on open
// and PcClose on close. Paired bpt/ept and singleton ph/x each contribute
// one. <mrk> is NOT counted (structural, not an inline code) but its
// children are walked. <sub> children are also walked.
//
// This count is what the writer compares against runs' inline-code
// totals to detect IR-vs-runs mismatch (e.g. target IR is too sparse
// to carry the runs' inline structure).
func countInlineCodes(inls []Inline) int {
	n := 0
	for _, in := range inls {
		switch {
		case in.Bpt != nil:
			n++
			n += countInlineCodes(in.Bpt.Inner)
		case in.Ept != nil:
			n++
			n += countInlineCodes(in.Ept.Inner)
		case in.Ph != nil:
			n++
			n += countInlineCodes(in.Ph.Inner)
		case in.It != nil:
			n++
			n += countInlineCodes(in.It.Inner)
		case in.X != nil, in.Bx != nil, in.Ex != nil:
			n++
		case in.G != nil:
			n += 2 // PcOpen on open, PcClose on close
			n += countInlineCodes(in.G.Children)
		case in.Mrk != nil:
			n += countInlineCodes(in.Mrk.Children)
		case in.Sub != nil:
			n += countInlineCodes(in.Sub.Children)
		}
	}
	return n
}
