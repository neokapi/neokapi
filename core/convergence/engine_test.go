package convergence_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/convergence"
)

// A pass that only re-stages drafts held for review writes nothing: its
// pass_done reports no produced units and the held drafts on their own,
// and the run's Produced is zero.
func TestLoopReportsHeldDraftsApartFromProduced(t *testing.T) {
	states := []convergence.PassState{
		// Before the first pass: the delivered tree, nothing held.
		{Pending: []string{"nl"}, Produced: 96},
		// After pass 1: the pass drafted 18 units the gate holds.
		{Pending: []string{"nl"}, Produced: 96, WaitingForReview: 18},
		// Before pass 2.
		{Pending: []string{"nl"}, Produced: 96, WaitingForReview: 18},
		// After pass 2: no change, so the loop stops.
		{Pending: []string{"nl"}, Produced: 96, WaitingForReview: 18},
	}
	derived := 0
	var events []convergence.Event
	res, err := convergence.Loop(context.Background(), convergence.LoopOptions{UntilGate: true, MaxPasses: 5},
		convergence.LoopFuncs{
			Derive: func(context.Context) (convergence.PassState, error) {
				s := states[derived]
				derived++
				return s, nil
			},
			Produce: func(context.Context, string, int, *convergence.Emitter) (convergence.PassProduction, error) {
				return convergence.PassProduction{Done: 38, ViaDraft: 18}, nil
			},
		}, convergence.NewEmitter(func(ev convergence.Event) { events = append(events, ev) }))
	require.NoError(t, err)

	assert.Equal(t, 2, res.Passes, "a pass that drafts for review is progress, the next one is not")
	assert.Zero(t, res.Produced, "a run that wrote nothing reports nothing produced")
	assert.Equal(t, 18, res.Final.WaitingForReview)
	var done []convergence.Event
	for _, ev := range events {
		if ev.Type == convergence.EventPassDone {
			done = append(done, ev)
		}
	}
	require.Len(t, done, 2)
	for _, ev := range done {
		assert.Zero(t, ev.ProducedDelta)
		assert.Equal(t, 18, ev.WaitingForReview)
	}
}

// The run's Produced sums what each pass wrote.
func TestLoopSumsProducedAcrossPasses(t *testing.T) {
	states := []convergence.PassState{
		{Pending: []string{"fr"}, Produced: 0},
		{Pending: []string{"fr"}, Produced: 10},
		{Pending: []string{"fr"}, Produced: 10},
		{Produced: 14},
	}
	derived := 0
	res, err := convergence.Loop(context.Background(), convergence.LoopOptions{UntilGate: true, MaxPasses: 5},
		convergence.LoopFuncs{
			Derive: func(context.Context) (convergence.PassState, error) {
				s := states[derived]
				derived++
				return s, nil
			},
			Produce: func(context.Context, string, int, *convergence.Emitter) (convergence.PassProduction, error) {
				return convergence.PassProduction{}, nil
			},
		}, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Passes)
	assert.Equal(t, 14, res.Produced)
}

// A derivation that fails after a pass ends the run with an error, and the
// result still carries what the earlier passes wrote.
func TestLoopKeepsProducedWhenADerivationFails(t *testing.T) {
	states := []convergence.PassState{
		{Pending: []string{"fr"}, Produced: 0},
		{Pending: []string{"fr"}, Produced: 10},
		{Pending: []string{"fr"}, Produced: 10},
	}
	derived := 0
	res, err := convergence.Loop(context.Background(), convergence.LoopOptions{UntilGate: true, MaxPasses: 5},
		convergence.LoopFuncs{
			Derive: func(context.Context) (convergence.PassState, error) {
				if derived == len(states) {
					return convergence.PassState{}, errors.New("derive failed")
				}
				s := states[derived]
				derived++
				return s, nil
			},
			Produce: func(context.Context, string, int, *convergence.Emitter) (convergence.PassProduction, error) {
				return convergence.PassProduction{}, nil
			},
		}, nil)
	require.Error(t, err)
	assert.Equal(t, 2, res.Passes)
	assert.Equal(t, 10, res.Produced)
}

// A post-pass derivation whose checks demote more units than the pass wrote,
// and which found that work newly owed, is no stall: the next pass drafts it.
// A derivation that finds nothing new after a pass that made no progress
// still ends the run, and MaxPasses bounds it either way.
func TestLoopTakesAnotherPassForNewlyOwedWork(t *testing.T) {
	run := func(t *testing.T, states []convergence.PassState, maxPasses int) convergence.LoopResult {
		t.Helper()
		derived := 0
		res, err := convergence.Loop(context.Background(), convergence.LoopOptions{UntilGate: true, MaxPasses: maxPasses},
			convergence.LoopFuncs{
				Derive: func(context.Context) (convergence.PassState, error) {
					s := states[derived]
					derived++
					return s, nil
				},
				Produce: func(context.Context, string, int, *convergence.Emitter) (convergence.PassProduction, error) {
					return convergence.PassProduction{}, nil
				},
			}, nil)
		require.NoError(t, err)
		return res
	}

	t.Run("drafts what the checks found", func(t *testing.T) {
		res := run(t, []convergence.PassState{
			// Before pass 1: one unit untranslated, so the checks do not run.
			{Pending: []string{"fr"}, Produced: 99},
			// After pass 1: covered, and the checks demote two units.
			{Pending: []string{"fr"}, Produced: 98, FailingChecks: 2, NewlyOwed: 1},
			// Before pass 2.
			{Pending: []string{"fr"}, Produced: 98, FailingChecks: 2},
			// After pass 2: the redrafts pass.
			{Produced: 100},
		}, 5)
		assert.Equal(t, 2, res.Passes)
		assert.Empty(t, res.Final.Pending)
	})

	t.Run("stops when nothing new is found", func(t *testing.T) {
		res := run(t, []convergence.PassState{
			{Pending: []string{"fr"}, Produced: 98, FailingChecks: 2},
			{Pending: []string{"fr"}, Produced: 98, FailingChecks: 2},
		}, 5)
		assert.Equal(t, 1, res.Passes)
		assert.Equal(t, []string{"fr"}, res.Final.Pending)
	})

	t.Run("bounded by MaxPasses", func(t *testing.T) {
		owing := convergence.PassState{Pending: []string{"fr"}, Produced: 98, FailingChecks: 2, NewlyOwed: 1}
		res := run(t, []convergence.PassState{owing, owing, owing, owing, owing, owing}, 2)
		assert.Equal(t, 2, res.Passes)
	})
}

// A loop that goes on with a run numbers its passes after the ones the run
// had, and has as many passes as any other loop.
func TestLoopGoesOnAfterThePassesOfTheRun(t *testing.T) {
	var events []convergence.Event
	produced := 0
	res, err := convergence.Loop(context.Background(), convergence.LoopOptions{UntilGate: true, PassesBefore: 3, MaxPasses: 2},
		convergence.LoopFuncs{
			Derive: func(context.Context) (convergence.PassState, error) {
				produced++ // every pass makes progress, so only the cap ends the loop
				return convergence.PassState{Pending: []string{"fr"}, Produced: produced}, nil
			},
			Produce: func(_ context.Context, _ string, pass int, _ *convergence.Emitter) (convergence.PassProduction, error) {
				return convergence.PassProduction{Done: pass}, nil
			},
		}, convergence.NewEmitter(func(ev convergence.Event) { events = append(events, ev) }))
	require.NoError(t, err)
	assert.Equal(t, 5, res.Passes)
	var started []int
	for _, ev := range events {
		if ev.Type == convergence.EventPassStart {
			started = append(started, ev.Pass)
			assert.Equal(t, 5, ev.MaxPasses)
		}
	}
	assert.Equal(t, []int{4, 5}, started)
}
