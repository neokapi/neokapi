package html

import (
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// findCodes replaces each span the configured code finder patterns match in
// a block's source and targets with a code. A code's data is written as
// markup. The tokenizer path (a skeleton store is set) keeps each character
// reference as a code of its own, so its text holds source bytes and a span
// is markup as it stands. The DOM path decodes character references into its
// text, so there a span's data is escaped as the writer escapes text.
func (r *Reader) findCodes(b *model.Block) {
	if r.cfg == nil {
		return
	}
	patterns := r.cfg.CodeFinderPatterns()
	if len(patterns) == 0 {
		return
	}
	find := func(runs []model.Run) []model.Run {
		held := codeIDs(runs)
		out := format.FindCodes(runs, patterns)
		if r.skeletonStore == nil {
			escapeNewCodes(out, held)
		}
		return out
	}
	b.SetSourceRuns(find(b.SourceRuns()))
	for _, loc := range b.TargetLocales() {
		b.SetTargetRuns(loc, find(b.TargetRuns(loc)))
	}
}

// codeIDs returns the ids of the placeholder runs in runs, at any depth.
func codeIDs(runs []model.Run) map[string]bool {
	ids := map[string]bool{}
	walkRuns(runs, func(r model.Run) {
		if r.Ph != nil {
			ids[r.Ph.ID] = true
		}
	})
	return ids
}

// escapeNewCodes escapes the data of each placeholder run whose id is not in
// held.
func escapeNewCodes(runs []model.Run, held map[string]bool) {
	walkRuns(runs, func(r model.Run) {
		if r.Ph != nil && !held[r.Ph.ID] {
			var b strings.Builder
			writeEscapedHTMLText(&b, r.Ph.Data)
			r.Ph.Data = b.String()
		}
	})
}

// walkRuns calls fn with each run in runs and in the forms of each plural or
// select, at any depth.
func walkRuns(runs []model.Run, fn func(model.Run)) {
	for _, r := range runs {
		fn(r)
		if r.Plural != nil {
			for _, form := range r.Plural.Forms {
				walkRuns(form, fn)
			}
		}
		if r.Select != nil {
			for _, c := range r.Select.Cases {
				walkRuns(c, fn)
			}
		}
	}
}
