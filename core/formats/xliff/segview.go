package xliff

import (
	"errors"
	"strconv"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// segView is the writer's lightweight view of one xliff segment:
// the segment's span id, its runs, and the xliff-native IR the reader
// captured for it. The Run content model has no structural segment
// type, so the writer reconstitutes these views from a Block's runs +
// segmentation overlay + per-span native annotations. This keeps the
// byte-faithful emission logic (renderBodyWithSegments, wrapSegments-
// AsMrk, concatSegments, …) working over a stable per-segment shape.
type segView struct {
	ID     string
	Runs   []model.Run
	Native *NativeContent
	// Spanned is true when ID is the id of a span of the block's
	// segmentation overlay (a <mrk mtype="seg"> mid as read), and false
	// for the one view of unsegmented content, whose ID is the default.
	Spanned bool
	// Ignorable is true for the view of an ignorable span: content between
	// segments, which no <mrk mtype="seg"> holds.
	Ignorable bool
}

// Text returns the plain text of the segment's runs (TextRun content
// only), matching the old model.Segment.Text() behaviour.
func (s segView) Text() string { return model.RunsText(s.Runs) }

// segNativeKey is the block-annotation key under which the reader
// stores a source segment's xliff-native IR. spanID is the segment's
// span id ("s1" when the block is unsegmented, otherwise the mrk mid).
func segNativeKey(spanID string) string { return "xliff:native:" + spanID }

// targetSegNativeKey is the block-annotation key for a target segment's
// xliff-native IR for a given locale.
func targetSegNativeKey(loc model.LocaleID, spanID string) string {
	return "xliff:native@" + string(loc) + ":" + spanID
}

// nativeFromBlock returns the *NativeContent stored under key on the
// block, or nil if absent / wrong type.
func nativeFromBlock(block *model.Block, key string) *NativeContent {
	if block == nil {
		return nil
	}
	a, ok := block.Anno(key)
	if !ok {
		return nil
	}
	if na, ok := a.(*SegmentNativeAnnotation); ok && na != nil {
		return na.Content
	}
	return nil
}

// errSegmentsStale is why the writer refuses content whose segmentation no
// longer describes it: an edit changed the runs and left the spans where the
// reader put them. The runs alone do not say where one <mrk mtype="seg"> ends
// and the next begins, and written by the old spans the content would lose the
// words that fall outside them.
var errSegmentsStale = errors.New("its segments no longer divide its content, so where each of the file's segments begins cannot be told from it")

// sourceSegViews reconstructs the source segment views of a block. When
// the block carries a source segmentation overlay each span becomes one
// view (id = span id, runs = the span's runs); otherwise the whole
// source is one view with id "s1". Per-span native IR is looked up via
// segNativeKey. It returns errSegmentsStale when the overlay's spans no
// longer divide the source (segmentViews).
func sourceSegViews(block *model.Block) ([]segView, error) {
	if block == nil {
		return nil, nil
	}
	source := format.AuthoritativeRuns(block)
	seg := block.SourceSegmentation()
	if seg == nil {
		if len(source) == 0 {
			return nil, nil
		}
		return []segView{{
			ID:     "s1",
			Runs:   source,
			Native: nativeFromBlock(block, segNativeKey("s1")),
		}}, nil
	}
	return segmentViews(seg.Spans, source, func(id string) *NativeContent {
		return nativeFromBlock(block, segNativeKey(id))
	})
}

// targetSegViews reconstructs the target segment views of a block for a
// locale. Mirrors sourceSegViews but reads the target runs and a
// target-side segmentation overlay; per-span native IR is looked up via
// targetSegNativeKey.
func targetSegViews(block *model.Block, loc model.LocaleID) ([]segView, error) {
	if block == nil {
		return nil, nil
	}
	runs := block.TargetRuns(loc)
	if runs == nil {
		return nil, nil
	}
	seg := block.TargetSegmentation(loc)
	if seg == nil {
		return []segView{{
			ID:     "s1",
			Runs:   runs,
			Native: nativeFromBlock(block, targetSegNativeKey(loc, "s1")),
		}}, nil
	}
	return segmentViews(seg.Spans, runs, func(id string) *NativeContent {
		return nativeFromBlock(block, targetSegNativeKey(loc, id))
	})
}

// segmentViews gives one view per span, holding the runs the span covers.
// The spans must divide the runs (model.SpansTile), so every run lands in
// exactly one segment. Spans that do not were left behind by an edit that
// changed the runs: a run added after the last span, or a span past the end
// of runs that lost one. A single span stands for the whole content, which
// has no boundary to place. Any other stale division is errSegmentsStale.
func segmentViews(spans []model.Span, runs []model.Run, native func(id string) *NativeContent) ([]segView, error) {
	if len(spans) == 0 {
		return nil, nil
	}
	if !model.SpansTile(spans, runs) {
		if len(spans) > 1 {
			return nil, errSegmentsStale
		}
		id := spans[0].ID
		return []segView{{ID: id, Runs: runs, Native: native(id), Spanned: true, Ignorable: spans[0].Ignorable()}}, nil
	}
	out := make([]segView, len(spans))
	for i, span := range spans {
		out[i] = segView{
			ID:        span.ID,
			Runs:      span.Range.ExtractRuns(runs),
			Native:    native(span.ID),
			Spanned:   true,
			Ignorable: span.Ignorable(),
		}
	}
	return out, nil
}

// anyTargetLocale returns a locale that has a committed target on the
// block, or empty if none. Used by the writer to fall back to any
// existing target's segments when the writer locale has none.
func anyTargetLocale(block *model.Block) model.LocaleID {
	for _, loc := range block.TargetLocales() {
		if len(block.TargetRuns(loc)) > 0 {
			return loc
		}
	}
	return ""
}

// blockIsSegmented reports whether the block carries seg-source-style
// segmentation: a source segmentation overlay with more than one span,
// or a single span whose id looks like a mrk mid (not the default
// "s1"). When true the writer mirrors the segmentation onto <target>.
func blockIsSegmented(block *model.Block) bool {
	seg := block.SourceSegmentation()
	if seg == nil {
		return false
	}
	if len(seg.Spans) > 1 {
		return true
	}
	if len(seg.Spans) == 1 {
		id := seg.Spans[0].ID
		if id != "" && id != "s1" {
			return true
		}
	}
	return false
}

// midForSegView derives the mrk mid for the i-th segment view. A target
// <mrk> pairs with the source segment at its place, so it takes that
// segment's mid when the source is segmented (base, from the source's
// overlay, whose ids are the <seg-source> mids). Otherwise it uses the
// segment's own id unless that is empty or the default "s1", and falls back
// to the index.
func midForSegView(s, base segView, i int) string {
	if base.Spanned && base.ID != "" {
		return base.ID
	}
	mid := s.ID
	if mid == "" || mid == "s1" {
		mid = strconv.Itoa(i)
	}
	return mid
}
