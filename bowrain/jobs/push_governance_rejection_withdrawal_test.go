package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A producer that read a rejection can send a record of the same wording that
// states no decision, or an approval. Either would take the rejection back,
// which is a reviewer's to do: from anybody else the rejection stands and goes
// back to the producer.
func TestARejectionIsTakenBackOnlyWithReviewPermission(t *testing.T) {
	waiting := func(t *testing.T, p *movedProject) int {
		t.Helper()
		_, n, err := p.deps.ContentStore.ListPendingReview(t.Context(), store.PendingReviewQuery{ProjectID: movedPID, Stream: "main"})
		require.NoError(t, err)
		return n
	}
	for name, tc := range map[string]struct {
		status model.TargetStatus
		kind   string
		reason string
	}{
		"by a record without a decision": {model.TargetStatusTranslated, venue.VerdictDemotion, venue.RefusedRejectionWithdrawal},
		"by an approval":                 {model.TargetStatusEstablished, venue.VerdictApproval, venue.RefusedNoReviewPermission},
	} {
		t.Run(name, func(t *testing.T) {
			p := newMovedProject(t)
			rejected := p.rejectHello(t, beforeMov)
			before := waiting(t, p)
			record := helloRecord(beforeMov, "Bonjour", tc.status, laterAt)
			record.VerdictAt = rejected.VerdictAt
			tp := treePush{actor: "u-translator", send: []string{beforeMov},
				files:     map[string][]*model.Block{beforeMov: {hello("Bonjour", tc.status), bye()}},
				decisions: []venue.UnitDecision{record}}

			report := p.push(t, tp)
			requireOneRefusal(t, report, tc.kind)
			assert.Equal(t, tc.reason, report.Refusals[0].Reason)
			held := p.heldRecord(t, beforeMov)
			assert.Equal(t, venue.ReviewStateRejected, held.ReviewState)
			assert.Equal(t, "u-second", held.DecidedBy)
			assert.Equal(t, rejected.VerdictAt, held.VerdictAt)
			assert.Equal(t, before, waiting(t, p), "it waits for a draft, and no reviewer")
			if tc.kind == venue.VerdictDemotion {
				require.Len(t, report.Units, 1)
				require.NotNil(t, report.Units[0].Held, "the producer gets the rejection back")
				assert.Equal(t, venue.ReviewStateRejected, report.Units[0].Held.ReviewState)
			}

			tp.actor, tp.mayReview = "u-reviewer", true
			assert.Empty(t, p.push(t, tp).Refusals)
			assert.NotEqual(t, venue.ReviewStateRejected, p.heldRecord(t, beforeMov).ReviewState)
		})
	}
}

// A new wording is a new translation: whoever may translate sends it, and the
// rejection of the earlier one does not hold it back.
func TestANewWordingReplacesARejection(t *testing.T) {
	p := newMovedProject(t)
	rejected := p.rejectHello(t, beforeMov)
	record := helloRecord(beforeMov, "Salut", model.TargetStatusTranslated, laterAt)
	record.VerdictAt = rejected.VerdictAt
	report := p.push(t, treePush{actor: "u-translator", send: []string{beforeMov},
		files:     map[string][]*model.Block{beforeMov: {hello("Salut", model.TargetStatusTranslated), bye()}},
		decisions: []venue.UnitDecision{record}})
	assert.Empty(t, report.Refusals)
	assert.Empty(t, p.heldRecord(t, beforeMov).ReviewState)
}
