package markdown

import (
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// runBuilder accumulates a []model.Run while walking the Markdown
// AST. It coalesces adjacent TextRuns so consecutive text nodes
// produce a single text run.
type runBuilder struct {
	runs           []model.Run
	hasInlineCodes bool
	// inlineBreakPrefix is set when the paragraph's continuation prefix
	// travels inside the runs after every newline rather than through
	// BlockPropLinePrefix, so a hard break bakes the prefix after its
	// newline the way a soft break does. See hardBreakLinePrefix.
	inlineBreakPrefix bool
}

// newRunBuilder returns a fresh runBuilder.
func newRunBuilder() *runBuilder {
	return &runBuilder{}
}

// AppendText adds plain text. If the previous run is a TextRun, the new
// text is appended to it rather than emitting a second adjacent TextRun.
func (b *runBuilder) AddText(text string) {
	b.addText(text, false)
}

// AddDNTText appends text that reads as prose but is not: the contents of a
// code span, a <kbd>, a <samp>. It coalesces only with adjacent text of the
// same kind, so a command never merges into the sentence around it and lose
// its marking.
func (b *runBuilder) AddDNTText(text string) {
	b.addText(text, true)
}

func (b *runBuilder) addText(text string, noTranslate bool) {
	if text == "" {
		return
	}
	if n := len(b.runs); n > 0 && b.runs[n-1].Text != nil && b.runs[n-1].Text.NoTranslate == noTranslate {
		b.runs[n-1].Text.Text += text
		return
	}
	b.runs = append(b.runs, model.Run{Text: &model.TextRun{Text: text, NoTranslate: noTranslate}})
}

// AddPh emits a self-closing placeholder run with the given metadata
// and editing constraints.
func (b *runBuilder) AddPh(id, semType, subType, data, disp, equiv string, deletable, cloneable, reorderable bool) {
	b.hasInlineCodes = true
	b.runs = append(b.runs, model.Run{Ph: &model.PlaceholderRun{
		ID:      id,
		Type:    semType,
		SubType: subType,
		Data:    data,
		Disp:    disp,
		Equiv:   equiv,
		Constraints: &model.RunConstraints{
			Deletable:   deletable,
			Cloneable:   cloneable,
			Reorderable: reorderable,
		},
	}})
}

// AddPcOpen emits the opening half of a paired code.
func (b *runBuilder) AddPcOpen(id, semType, subType, data, disp, equiv string, deletable, cloneable, reorderable bool) {
	b.hasInlineCodes = true
	b.runs = append(b.runs, model.Run{PcOpen: &model.PcOpenRun{
		ID:      id,
		Type:    semType,
		SubType: subType,
		Data:    data,
		Disp:    disp,
		Equiv:   equiv,
		Constraints: &model.RunConstraints{
			Deletable:   deletable,
			Cloneable:   cloneable,
			Reorderable: reorderable,
		},
	}})
}

// AddPcClose emits the closing half of a paired code. PcCloseRun has
// no Disp or Constraints fields — the closing half inherits behaviour
// from the opening.
func (b *runBuilder) AddPcClose(id, semType, subType, data, equiv string) {
	b.hasInlineCodes = true
	b.runs = append(b.runs, model.Run{PcClose: &model.PcCloseRun{
		ID:      id,
		Type:    semType,
		SubType: subType,
		Data:    data,
		Equiv:   equiv,
	}})
}

// SetLastAttrs attaches format-neutral attributes (href/src/alt/title) to the
// most recently appended PcOpen or Ph run, so a writer for a different format
// can re-synthesize a link/image natively on the cross-format path. No-op when
// attrs is empty or the last run is neither a PcOpen nor a Ph.
func (b *runBuilder) SetLastAttrs(attrs map[string]string) {
	if len(attrs) == 0 || len(b.runs) == 0 {
		return
	}
	last := &b.runs[len(b.runs)-1]
	switch {
	case last.PcOpen != nil:
		last.PcOpen.Attrs = attrs
	case last.Ph != nil:
		last.Ph.Attrs = attrs
	}
}

// HasInlineCodes reports whether any non-text run (placeholder, paired
// code open/close) has been accumulated. Used by the reader to decide
// whether to emit a runs-backed segment.
func (b *runBuilder) HasInlineCodes() bool {
	return b.hasInlineCodes
}

// Runs returns the accumulated run slice. Always returns a non-nil
// slice, even when empty, so callers can distinguish "empty content"
// from "no content at all" via a nil check on the returned value.
func (b *runBuilder) Runs() []model.Run {
	if b.runs == nil {
		return []model.Run{}
	}
	return b.runs
}

// markupOnly reports whether runs are markup and whitespace alone: standalone
// placeholders that carry no content, with at most whitespace text between
// them. A paragraph that is one autolink has nothing to translate; it is
// skeleton, the way an empty table cell is, and emits no block (#2429). A
// placeholder with an equivalent is content spelled as markup, an entity
// above all, and keeps its block, as does a paired code: an image with no alt
// text is structure a target can still fill.
func markupOnly(runs []model.Run) bool {
	sawPlaceholder := false
	for _, r := range runs {
		switch r.Kind() {
		case model.RunKindText:
			if strings.TrimSpace(r.Text.Text) != "" {
				return false
			}
		case model.RunKindPh:
			if r.Ph.Equiv != "" {
				return false
			}
			sawPlaceholder = true
		case model.RunKindPcOpen, model.RunKindPcClose, model.RunKindSub, model.RunKindPlural, model.RunKindSelect:
			return false // a paired code, a sub-block or a form is content a target can fill
		}
	}
	return sawPlaceholder
}
