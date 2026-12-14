package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/store"
)

// TestConvergenceActivity_QuietPeriod: the views of a stream record what they
// did, and the stream is due one summary once it is quiet: no record for the
// quiet window, no running view, no lease held and no unread mark. A stream
// that never goes quiet is due one when its oldest record reaches the cap.
// One taker gets the records.
func TestConvergenceActivity_QuietPeriod(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)
			t0 := time.Now().Add(-10 * time.Minute)
			due := func(quietBefore, capBefore, now time.Time) []store.ActivityCandidate {
				t.Helper()
				c, err := rs.ActivityToSummarize(ctx, quietBefore, capBefore, now, 10)
				require.NoError(t, err)
				return c
			}

			require.NoError(t, rs.RecordActivity(ctx, "proj-1", "main", store.StreamActivity{
				At: t0, Views: 1, Passes: 1, ViaAI: 3, State: store.ConvergenceRunConverged,
				Drafted: map[string][]string{"fr": {"b.json", "a.json"}}, DraftedCount: 2,
				Converged: []string{"a.json"}, ConvergedCount: 1, Deliver: true,
			}))
			require.NoError(t, rs.RecordActivity(ctx, "proj-1", "main", store.StreamActivity{
				At: t0.Add(time.Minute), Views: 1, State: store.ConvergenceRunParked, StallReason: "needs_credits",
				Drafted: map[string][]string{"fr": {"a.json"}, "de": {"c.json"}}, DraftedCount: 2,
				Held: map[string]int{"needs_credits": 2}, Converged: []string{"b.json"}, ConvergedCount: 1,
			}))

			quietBefore, capBefore := t0.Add(2*time.Minute), t0.Add(-time.Hour)
			assert.Empty(t, due(t0, capBefore, t0.Add(2*time.Minute)), "a record inside the quiet window keeps the stream busy")

			// A lease held, a running view, or an unread mark keeps it busy.
			taken, err := rs.TakeStream(ctx, "proj-1", "main", "srv-a", t0.Add(time.Hour), t0)
			require.NoError(t, err)
			require.True(t, taken)
			assert.Empty(t, due(quietBefore, capBefore, t0.Add(2*time.Minute)), "a lease held")
			require.NoError(t, rs.ReleaseStream(ctx, "proj-1", "main", "srv-a"))

			run := &store.ConvergenceRun{ProjectID: "proj-1", Stream: "main", Trigger: "push"}
			require.NoError(t, rs.CreateRun(ctx, run))
			assert.Empty(t, due(quietBefore, capBefore, t0.Add(2*time.Minute)), "a running view")
			run.State = store.ConvergenceRunConverged
			require.NoError(t, rs.UpdateRun(ctx, run))

			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "a.json", Locale: "fr"}}))
			assert.Empty(t, due(quietBefore, capBefore, t0.Add(2*time.Minute)), "an unread mark")
			// The cap summarizes a busy stream.
			assert.Equal(t, []store.ActivityCandidate{{ProjectID: "proj-1", Stream: "main"}},
				due(quietBefore, t0, t0.Add(2*time.Minute)))
			_, _, err = rs.ReadWork(ctx, "proj-1", "main", 100)
			require.NoError(t, err)

			assert.Equal(t, []store.ActivityCandidate{{ProjectID: "proj-1", Stream: "main", Quiet: true}},
				due(quietBefore, capBefore, t0.Add(2*time.Minute)))

			records, err := rs.TakeActivity(ctx, "proj-1", "main", t0.Add(2*time.Minute))
			require.NoError(t, err)
			require.Len(t, records, 2)
			again, err := rs.TakeActivity(ctx, "proj-1", "main", t0.Add(2*time.Minute))
			require.NoError(t, err)
			assert.Empty(t, again, "one taker gets the records")
			assert.Empty(t, due(quietBefore, capBefore, t0.Add(2*time.Minute)))

			sum := store.MergeActivity(records)
			assert.Equal(t, 2, sum.Views)
			assert.Equal(t, t0.Truncate(time.Microsecond).UTC(), sum.Since.Truncate(time.Microsecond).UTC())
			assert.Equal(t, map[string][]string{"fr": {"a.json", "b.json"}, "de": {"c.json"}}, sum.Drafted)
			assert.Equal(t, 4, sum.DraftedCount)
			assert.Equal(t, []string{"a.json", "b.json", "c.json"}, sum.DraftedItems())
			assert.Equal(t, []string{"a.json", "b.json"}, sum.Converged)
			assert.Equal(t, 2, sum.HeldCount())
			assert.True(t, sum.Deliver)
			assert.Equal(t, store.ConvergenceRunParked, sum.State, "the last view's outcome stands")
			assert.Equal(t, "needs_credits", sum.StallReason)
		})
	}
}

// TestConvergenceActivity_Languages: the languages owed are the ones the
// stream's rows name, in any state, and a stream keeps each language's state
// from when it last went quiet.
func TestConvergenceActivity_Languages(t *testing.T) {
	for _, mk := range []func(*testing.T) convergeBackend{sqliteConvergeBackend, pgConvergeBackend} {
		be := mk(t)
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			be.newProject(t, "proj-1")
			rs := store.NewConvergenceRunStore(be.db)

			states, err := rs.StreamLanguages(ctx, "proj-1", "main")
			require.NoError(t, err)
			assert.Empty(t, states, "a stream never quiet has no states")

			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "a.json", Locale: "fr"}}))
			require.NoError(t, rs.HoldWork(ctx, "proj-1", "main", "de", []string{"b.json"}, "needs_credits"))
			owed, all, err := rs.LanguagesOwed(ctx, "proj-1", "main")
			require.NoError(t, err)
			assert.False(t, all)
			assert.Equal(t, map[string]bool{"fr": true, "de": true}, owed)

			require.NoError(t, rs.MarkWork(ctx, "proj-1", "main", []store.WorkMark{{Item: "c.json"}}))
			_, all, err = rs.LanguagesOwed(ctx, "proj-1", "main")
			require.NoError(t, err)
			assert.True(t, all, "a row of every language")

			want := map[string]string{"fr": store.LanguageBehind, "es": store.LanguagePassed}
			require.NoError(t, rs.SetStreamLanguages(ctx, "proj-1", "main", want))
			states, err = rs.StreamLanguages(ctx, "proj-1", "main")
			require.NoError(t, err)
			assert.Equal(t, want, states)
		})
	}
}
