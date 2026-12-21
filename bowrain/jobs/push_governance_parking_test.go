package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue"
)

// Parking a unit and assigning it are a reviewer's to change. A record from a
// pusher who may not review the language, or from a token, leaves both as the
// ledger holds them, whatever else the record states.
func TestPushParkingAndAssigneeAreAReviewersToChange(t *testing.T) {
	cases := []struct {
		name string
		// first is what a reviewer records; then is what the other pusher sends.
		first, then sentVerdict
	}{
		{
			name: "a basis-only record",
			first: sentVerdict{status: "translated", pusher: "u-reviewer",
				parked: true, assignee: "ana"},
			then: sentVerdict{status: "translated", pusher: "u-other", noReview: true,
				parked: false, assignee: "mallory"},
		},
		{
			name: "a rejection naming another basis",
			first: sentVerdict{state: venue.ReviewStateRejected, status: "translated", pusher: "u-reviewer",
				reason: "tone", parked: true, assignee: "ana"},
			then: sentVerdict{state: venue.ReviewStateRejected, status: "translated", pusher: "u-other", noReview: true,
				reason: "tone", basis: srcRevision("Hello earlier"), parked: false, assignee: "mallory"},
		},
		{
			name: "a token's basis-only record",
			first: sentVerdict{status: "translated", pusher: "u-reviewer",
				parked: true, assignee: "ana"},
			then: sentVerdict{status: "translated", pusher: "u-tool", token: true,
				parked: false, assignee: "mallory"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newRecorderFixture(t)
			f.send(t, c.first)
			before := f.ledger(t)
			require.True(t, before.Parked, "the reviewer parked it")
			require.Equal(t, "ana", before.Assignee)

			f.send(t, c.then)

			after := f.ledger(t)
			assert.True(t, after.Parked, "the parking stays the ledger's")
			assert.Equal(t, "ana", after.Assignee, "the assignee stays the ledger's")
		})
	}
}

// A record for a unit the ledger holds nothing for, from a pusher who may not
// review the language, parks nothing and assigns nobody.
func TestPushParkingWithNoLedgerRecordNeedsAReviewer(t *testing.T) {
	f := newRecorderFixture(t)
	f.send(t, sentVerdict{status: "translated", pusher: "u-other", noReview: true,
		parked: true, assignee: "mallory"})

	got := f.ledger(t)
	assert.False(t, got.Parked)
	assert.Empty(t, got.Assignee)
}
