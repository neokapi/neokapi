package admission

import (
	"slices"

	"github.com/neokapi/neokapi/core/projector"
)

// touch is one concept or relation a terms change touches. mayCreate
// reports one the change may bring into being, which then lands in the
// project whose log holds the change; any other must be held somewhere, so
// where the change lands can be read.
type touch struct {
	concept   string
	relation  string
	mayCreate bool
}

// touchedBy enumerates every concept and relation a terms change touches,
// for each field of projector.TermsChange that names one. A terms write
// lands where each of them lands, so a field left out here would let a write
// reach a project nobody judged it in; TestTouchedBy_CoversEveryChangeField
// fails for a field it does not cover.
func touchedBy(c projector.TermsChange) []touch {
	var out []touch
	put := make([]string, 0, len(c.PutConcepts))
	for _, concept := range c.PutConcepts {
		put = append(put, concept.ID)
		out = append(out, touch{concept: concept.ID, mayCreate: true})
	}
	for _, id := range c.DeleteConcepts {
		out = append(out, touch{concept: id})
	}
	for _, r := range c.PutRelations {
		// A put of a held relation can move it off the concepts it joined, so
		// those are touched too. A new relation joins concepts that are held
		// or that the same change puts.
		out = append(out,
			touch{relation: r.ID, mayCreate: true},
			touch{concept: r.SourceID, mayCreate: slices.Contains(put, r.SourceID)},
			touch{concept: r.TargetID, mayCreate: slices.Contains(put, r.TargetID)})
	}
	for _, id := range c.DeleteRelations {
		out = append(out, touch{relation: id})
	}
	return out
}
