package sdk

import (
	"sort"

	contentv1 "github.com/neokapi/neokapi/core/proto/content/v1"
)

// ─────────────────────────────────────────────────────────────────────────
// Reading blocks
// ─────────────────────────────────────────────────────────────────────────

// SourceRuns returns the block's source as one run sequence, the sequence a
// finding's position on the source refers to.
func SourceRuns(b *contentv1.ContentBlock) []*contentv1.RunMessage {
	return joinSegments(b.GetSource())
}

// TargetRuns returns the block's runs for one target locale, and whether the
// block has that target.
func TargetRuns(b *contentv1.ContentBlock, locale string) ([]*contentv1.RunMessage, bool) {
	for _, t := range b.GetTargets() {
		if t.GetLocale() == locale {
			return joinSegments(t.GetSegments()), true
		}
	}
	return nil, false
}

func joinSegments(segs []*contentv1.SegmentMessage) []*contentv1.RunMessage {
	var runs []*contentv1.RunMessage
	for _, s := range segs {
		runs = append(runs, s.GetRuns()...)
	}
	return runs
}

// TextRun is one text run found by TextRuns, with the position that
// addresses it.
type TextRun struct {
	// Path walks to the run sequence holding the run; empty for top-level runs.
	Path []*contentv1.RunPathStepMessage
	// Index is the run's index in that sequence.
	Index int
	// Text is the run's text.
	Text string
	// NoTranslate marks text that reads as prose but is not, such as the
	// contents of a code span.
	NoTranslate bool
}

// TextRuns returns every text run in runs, descending into each plural form
// and select case in sorted key order. Placeholders and paired codes carry no
// text and are not returned; a check that cares about them reads the runs
// directly.
func TextRuns(runs []*contentv1.RunMessage) []TextRun {
	var out []TextRun
	collectText(runs, nil, &out)
	return out
}

func collectText(runs []*contentv1.RunMessage, path []*contentv1.RunPathStepMessage, out *[]TextRun) {
	for i, r := range runs {
		switch k := r.GetKind().(type) {
		case *contentv1.RunMessage_Text:
			*out = append(*out, TextRun{Path: path, Index: i, Text: k.Text.GetText(), NoTranslate: k.Text.GetNoTranslate()})
		case *contentv1.RunMessage_Plural:
			for _, form := range sortedKeys(k.Plural.GetForms()) {
				step := &contentv1.RunPathStepMessage{Step: &contentv1.RunPathStepMessage_PluralForm{PluralForm: form}}
				collectText(k.Plural.GetForms()[form].GetRuns(), extend(path, i, step), out)
			}
		case *contentv1.RunMessage_Select:
			for _, c := range sortedKeys(k.Select.GetCases()) {
				step := &contentv1.RunPathStepMessage{Step: &contentv1.RunPathStepMessage_SelectValue{SelectValue: c}}
				collectText(k.Select.GetCases()[c].GetRuns(), extend(path, i, step), out)
			}
		}
	}
}

func extend(path []*contentv1.RunPathStepMessage, index int, branch *contentv1.RunPathStepMessage) []*contentv1.RunPathStepMessage {
	next := make([]*contentv1.RunPathStepMessage, 0, len(path)+2)
	next = append(next, path...)
	next = append(next, &contentv1.RunPathStepMessage{Step: &contentv1.RunPathStepMessage_Index{Index: int32(index)}}, branch)
	return next
}

func sortedKeys(m map[string]*contentv1.RunList) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Range returns the anchor for the runes [start, end) of a text run.
func (t TextRun) Range(start, end int) *contentv1.AnchorMessage {
	return &contentv1.AnchorMessage{
		Kind:  "range",
		Path:  t.Path,
		Start: &contentv1.RunPosMessage{Run: int32(t.Index), Offset: int32(start)},
		End:   &contentv1.RunPosMessage{Run: int32(t.Index), Offset: int32(end)},
	}
}
