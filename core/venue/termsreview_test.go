package venue

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWriteTermsReview(t *testing.T) {
	var b strings.Builder
	WriteTermsReview(&b, nil, nil)
	assert.Empty(t, b.String())

	WriteTermsReview(&b,
		[]WaitingTerm{{ConceptID: "c-1", Term: "dock", Change: "term.status", ChangesetID: "cs1"}, {ConceptID: "c-2", Change: "concept.delete", ChangesetID: "cs1"}, {Term: "GitHub", Change: "context.keep"}},
		[]WaitingTerm{{Term: "berth", Change: "term.status", ChangesetID: "cs0"}})
	assert.Equal(t, `Not in force until reviewed:
  status change: dock (change-set cs1)
  concept removal: c-2 (change-set cs1)
  rule decision: GitHub (in the project's context review)
Declined by a reviewer and not proposed again; undo the change, or make a different one:
  status change: berth (change-set cs0)
`, b.String())

	b.Reset()
	WriteTermsReview(&b, make([]WaitingTerm, termsReviewShown+3), nil)
	assert.Contains(t, b.String(), "and 3 more")
}
