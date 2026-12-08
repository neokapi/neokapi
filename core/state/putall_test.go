package state_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/state"
)

// batchJournal records how the ledger's writes reach it.
type batchJournal struct {
	countingJournal
	calls []int
}

func (j *batchJournal) RecordEntries(ctx context.Context, entries []state.JournalEntry) error {
	j.calls = append(j.calls, len(entries))
	return j.countingJournal.RecordEntries(ctx, entries)
}

// A batch of decisions reaches the journal as one write, so a thousand
// approvals cost one projector commit rather than a thousand (#4154), and each
// answers for its unit afterwards.
func TestPutAllRecordsABatchInOneJournalWrite(t *testing.T) {
	ctx := t.Context()
	p := newSharedProject(t)
	j := &batchJournal{}
	j.db = p.db
	w, err := state.OpenWorkFromDB(ctx, p.db, p.root+"/one/.kapi/state")
	require.NoError(t, err)
	w.SetJournal(j)

	const n = 300
	units := make([]state.UnitState, 0, n)
	for i := range n {
		units = append(units, unit(fmt.Sprintf("u%03d", i), "d-intro", fmt.Sprintf("Text %d", i)))
	}
	require.NoError(t, w.PutAll(ctx, units))
	assert.Equal(t, []int{n}, j.calls, "one journal write carries the whole batch")
	for i := range n {
		got, ok := w.Get(ctx, nbKey("d-intro", fmt.Sprintf("u%03d", i)))
		require.True(t, ok)
		assert.Equal(t, "approved", got.Decision.ReviewState)
	}

	// Recording the same batch again changes nothing.
	require.NoError(t, w.PutAll(ctx, units))
	assert.Equal(t, []int{n}, j.calls, "a batch the ledger already holds writes nothing")
}

// Two decisions on one unit in a batch answer in the order given, with and
// without a journal.
func TestPutAllKeepsTheOrderOfOneUnitsDecisions(t *testing.T) {
	ctx := t.Context()
	approve := unit("u1", "d-intro", "Alpha")
	reject := approve
	reject.Decision.ReviewState = "rejected"

	direct, _ := openWork(t)
	p := newSharedProject(t)
	journaled := p.checkout("one")
	for name, w := range map[string]*state.WorkStore{"direct": direct, "journaled": journaled} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, w.PutAll(ctx, []state.UnitState{approve, reject}))
			got, ok := w.Get(ctx, nbKey("d-intro", "u1"))
			require.True(t, ok)
			assert.Equal(t, "rejected", got.Decision.ReviewState)
		})
	}
}

// A unit that decides nothing refuses the whole batch.
func TestPutAllRefusesTheBatchForOneEmptyDecision(t *testing.T) {
	ctx := t.Context()
	w, _ := openWork(t)
	empty := unit("u2", "d-intro", "Bravo")
	empty.Decision = state.Decision{}
	empty.Status = ""
	err := w.PutAll(ctx, []state.UnitState{unit("u1", "d-intro", "Alpha"), empty})
	require.ErrorIs(t, err, state.ErrDecidesNothing)
	_, ok := w.Get(ctx, nbKey("d-intro", "u1"))
	assert.False(t, ok, "nothing in the batch is written")
}
