package flow

import (
	"iter"

	"github.com/neokapi/neokapi/core/model"
)

// shownCells yields the parts of a document in their order. Where cells is set,
// each cell that repeats a text of its workbook has that text, in every language
// the tools have left it in. A hidden cell can come before its text, and is held
// back with what follows it until the text has come.
func shownCells(parts iter.Seq[*model.Part], cells bool) iter.Seq[*model.Part] {
	return func(yield func(*model.Part) bool) {
		if !cells {
			for p := range parts {
				if !yield(p) {
					return
				}
			}
			return
		}
		var texts model.CellTexts
		var held []*model.Part
		release := func() bool {
			for _, p := range held {
				if b, ok := p.Resource.(*model.Block); ok && b != nil {
					p = &model.Part{Type: p.Type, Resource: b.Showing(texts.Of(b))}
				}
				if !yield(p) {
					return false
				}
			}
			clear(held)
			held = held[:0]
			return true
		}
		for p := range parts {
			if p == nil {
				continue
			}
			if b, ok := p.Resource.(*model.Block); ok && b != nil {
				texts.Add(b)
				texts.Await(b)
			}
			held = append(held, p)
			if !texts.Awaiting() && !release() {
				return
			}
		}
		release()
	}
}
