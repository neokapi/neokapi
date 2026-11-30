package xliff

import (
	"errors"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// mrkSegType is the run type nativeToRuns gives the opening of a
// <mrk mtype="seg">, and mrkTypePrefix the prefix of every mrk run's type.
const (
	mrkSegType    = "xliff:mrk:seg"
	mrkTypePrefix = "xliff:mrk"
)

// bodyPart is one part of a segmented body as the reader gives it: a
// segment, the content of one <mrk mtype="seg">, or the content between two
// segments, around them, or before the first and after the last. That
// content is read as an ignorable span, as Okapi reads it into a text part
// of the unit's container and the XLIFF 2 reader reads an <ignorable>.
type bodyPart struct {
	Seg  bool
	Mid  string
	Runs []model.Run
}

// splitBody gives the parts of a <seg-source> or <target> body in order,
// and false when the body holds no <mrk mtype="seg"> outside a code. A
// segment marker may stand inside a <g> or another <mrk>: the codes around
// it then belong to the parts before and after it.
func splitBody(nc *NativeContent) ([]bodyPart, bool) {
	runs := nativeToRuns(nc)
	var parts []bodyPart
	var gap []model.Run
	segmented := false
	for i := 0; i < len(runs); i++ {
		r := runs[i]
		if r.PcOpen == nil || r.PcOpen.Type != mrkSegType {
			gap = append(gap, r)
			continue
		}
		segmented = true
		if len(gap) > 0 {
			parts = append(parts, bodyPart{Runs: gap})
			gap = nil
		}
		// The segment holds every run up to the close of its own mrk. A
		// mrk nested in it is content of the segment.
		seg := bodyPart{Seg: true, Mid: r.PcOpen.ID}
		depth := 0
		for i++; i < len(runs); i++ {
			r := runs[i]
			if r.PcOpen != nil && strings.HasPrefix(r.PcOpen.Type, mrkTypePrefix) {
				depth++
			}
			if r.PcClose != nil && r.PcClose.Type == mrkTypePrefix {
				if depth == 0 {
					break
				}
				depth--
			}
			seg.Runs = append(seg.Runs, r)
		}
		parts = append(parts, seg)
	}
	if len(gap) > 0 {
		parts = append(parts, bodyPart{Runs: gap})
	}
	return parts, segmented
}

// segmentMarkers gives the <mrk mtype="seg"> elements of a body in the
// order splitBody gives its segments.
func segmentMarkers(inls []Inline) []*Mrk {
	var out []*Mrk
	for i := range inls {
		in := &inls[i]
		switch {
		case in.Mrk != nil && mrkAttrIsSeg(in.Mrk):
			out = append(out, in.Mrk)
		case in.Mrk != nil:
			out = append(out, segmentMarkers(in.Mrk.Children)...)
		case in.G != nil:
			out = append(out, segmentMarkers(in.G.Children)...)
		}
	}
	return out
}

// segmentedContent is a segmented body as the reader gives it: the runs of
// all its parts in order, one span per part (the mrk's mid for a segment, an
// ignorable span for the content between), and each segment's native IR by
// its mid.
type segmentedContent struct {
	Runs    []model.Run
	Spans   []model.Span
	Natives []*NativeContent // one per segment span, in order
	Mids    []string
}

// readSegmented gives the segmented content of a body, and false when the
// body holds no segment marker.
func readSegmented(nc *NativeContent) (segmentedContent, bool) {
	parts, ok := splitBody(nc)
	if !ok {
		return segmentedContent{}, false
	}
	markers := segmentMarkers(nc.Inlines)
	var out segmentedContent
	segIdx := 0
	for _, p := range parts {
		start := len(out.Runs)
		out.Runs = append(out.Runs, p.Runs...)
		span := model.Span{Range: model.SpanAnchor(model.RunPos{Run: start}, model.RunPos{Run: len(out.Runs)})}
		if p.Seg {
			span.ID = p.Mid
			native := &NativeContent{}
			if segIdx < len(markers) {
				native.Inlines = markers[segIdx].Children
			}
			segIdx++
			out.Natives = append(out.Natives, native)
			out.Mids = append(out.Mids, p.Mid)
		} else {
			span.Props = map[string]string{model.SpanPropIgnorable: "true"}
		}
		out.Spans = append(out.Spans, span)
	}
	return out, true
}

// errBetweenSegmentsEdited says an edit changed the content between a unit's
// segments, which the file holds around its segment markers and which the
// writer keeps as it was read.
var errBetweenSegmentsEdited = errors.New("the content between its segments is not what the file holds there, and only the segments are written")

// hasIgnorable reports whether any view is the content between segments.
func hasIgnorable(segs []segView) bool {
	for _, s := range segs {
		if s.Ignorable {
			return true
		}
	}
	return false
}

// contentSegments gives the views that are segments, leaving out the content
// between them.
func contentSegments(segs []segView) []segView {
	out := make([]segView, 0, len(segs))
	for _, s := range segs {
		if !s.Ignorable {
			out = append(out, s)
		}
	}
	return out
}

// renderSegmentedBody writes segs into a body whose segment markers may stand
// among other content, and inside a <g> or a <mrk>. segs must be divided as
// the body is: a segment for each <mrk mtype="seg"> and an ignorable view for
// the content between, in the same order. The content between is written as
// it was read, so a view of it must hold what the reader gave for it. Each
// segment's runs are written into its own <mrk>, which keeps its attributes.
func renderSegmentedBody(nc *NativeContent, segs []segView, opts renderOpts, lift bool) (string, error) {
	parts, _ := splitBody(nc)
	if len(parts) != len(segs) {
		return "", errSegmentsDiffer
	}
	for i, p := range parts {
		if p.Seg == segs[i].Ignorable {
			return "", errSegmentsDiffer
		}
		if !p.Seg && model.RunsEditText(p.Runs) != model.RunsEditText(segs[i].Runs) {
			return "", errBetweenSegmentsEdited
		}
	}
	content := contentSegments(segs)
	next := 0
	var walk func(b *strings.Builder, inls []Inline) error
	walk = func(b *strings.Builder, inls []Inline) error {
		for _, in := range inls {
			switch {
			case in.Mrk != nil && mrkAttrIsSeg(in.Mrk):
				if next >= len(content) {
					return errSegmentsDiffer
				}
				var inner strings.Builder
				if err := renderInlines(&inner, in.Mrk.Children, content[next].Runs, opts, lift); err != nil {
					return err
				}
				opts.writeElement(b, "mrk", in.Mrk.Attrs, in.Mrk.Tag, inner.String())
				next++
			case in.Mrk != nil && len(segmentMarkers(in.Mrk.Children)) > 0:
				var inner strings.Builder
				if err := walk(&inner, in.Mrk.Children); err != nil {
					return err
				}
				opts.writeElement(b, "mrk", in.Mrk.Attrs, in.Mrk.Tag, inner.String())
			case in.G != nil && len(segmentMarkers(in.G.Children)) > 0:
				var inner strings.Builder
				if err := walk(&inner, in.G.Children); err != nil {
					return err
				}
				opts.writeElement(b, "g", in.G.Attrs, in.G.Tag, inner.String())
			default:
				// Content between segments, as it was read.
				emitInlinesOpts(b, []Inline{in}, nil, true, opts)
			}
		}
		return nil
	}
	var b strings.Builder
	if err := walk(&b, nc.Inlines); err != nil {
		return "", err
	}
	if next != len(content) {
		return "", errSegmentsDiffer
	}
	return b.String(), nil
}

// changedSourceSegments gives the mids of the source segments whose content is
// not what the reader read into them. It gives none when the source spans no
// longer divide the source, which the writer refuses on its own.
func changedSourceSegments(block *model.Block) map[string]bool {
	seg := block.SourceSegmentation()
	if seg == nil {
		return nil
	}
	runs := format.AuthoritativeRuns(block)
	if !model.SpansTile(seg.Spans, runs) {
		return nil
	}
	changed := map[string]bool{}
	for _, span := range seg.Spans {
		if span.Ignorable() {
			continue
		}
		nc := nativeFromBlock(block, segNativeKey(span.ID))
		if nc == nil || model.RunsEditText(span.Range.ExtractRuns(runs)) != model.RunsEditText(nativeToRuns(nc)) {
			changed[span.ID] = true
		}
	}
	return changed
}

// targetNeedsReview reports whether the translation the file holds for loc
// pairs, by mid, with a source segment an edit changed, and is itself as it
// was read: the translation then no longer matches its source. An
// unsegmented translation pairs with every source segment.
func targetNeedsReview(block *model.Block, loc model.LocaleID) bool {
	if loc == "" || sourceAsRead(block) {
		return false
	}
	changed := changedSourceSegments(block)
	if len(changed) == 0 {
		return false
	}
	runs := block.TargetRuns(loc)
	if len(runs) == 0 {
		return false
	}
	seg := block.TargetSegmentation(loc)
	if seg == nil {
		nc := nativeFromBlock(block, targetSegNativeKey(loc, "s1"))
		return nc != nil && model.RunsEditText(runs) == model.RunsEditText(nativeToRuns(nc))
	}
	if !model.SpansTile(seg.Spans, runs) {
		return false
	}
	for _, span := range seg.Spans {
		if span.Ignorable() || !changed[span.ID] {
			continue
		}
		nc := nativeFromBlock(block, targetSegNativeKey(loc, span.ID))
		if nc != nil && model.RunsEditText(span.Range.ExtractRuns(runs)) == model.RunsEditText(nativeToRuns(nc)) {
			return true
		}
	}
	return false
}

// bodyReadsWhole reports whether segs, a body's segments as the reader gave
// them, write the body back as it was read.
func bodyReadsWhole(nc *NativeContent, segs []segView) bool {
	if nc == nil {
		return false
	}
	text, err := renderBodyWithSegmentsOpts(nc, segs, renderOpts{}, false, false)
	return err == nil && text == renderNativeVerbatimOpts(nc, renderOpts{})
}
