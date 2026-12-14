package server

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const bedrockDailyQuotaMsg = "bedrock: converse: operation error Bedrock Runtime: Converse, " +
	"https response error StatusCode: 429, RequestID: 0f1e, " +
	"ThrottlingException: Too many tokens per day, please wait before trying again."

func TestAIOutageStop(t *testing.T) {
	failed := func(msg string, class resilience.FailureClass) *jobs.TranslationJob {
		return &jobs.TranslationJob{Status: jobs.StatusFailed, Error: msg, ErrorClass: string(class)}
	}
	done := &jobs.TranslationJob{Status: jobs.StatusCompleted}
	queued := &jobs.TranslationJob{Status: jobs.StatusQueued}

	tests := []struct {
		name  string
		jobs  []*jobs.TranslationJob
		pause bool
		cause string
	}{
		{name: "no jobs", jobs: nil},
		{name: "all completed", jobs: []*jobs.TranslationJob{done, done}},
		{name: "an item's own failure keeps going", jobs: []*jobs.TranslationJob{done, failed("store blocks: constraint violation", "")}},
		{name: "a request the service refused keeps going", jobs: []*jobs.TranslationJob{failed("upstream refused", resilience.FailureAIRejected)}},
		{name: "a workspace's own provider keeps going", jobs: []*jobs.TranslationJob{failed("insufficient_quota", resilience.FailureWorkspaceAI)}},
		{
			name:  "the platform's AI service refusing pauses",
			jobs:  []*jobs.TranslationJob{done, failed("translate chunk 0-2: upstream said no", resilience.FailurePlatformAI), queued},
			pause: true, cause: "translate chunk 0-2: upstream said no",
		},
		{
			name: "a server error keeps going",
			jobs: []*jobs.TranslationJob{failed("openai: API error 503: service unavailable", resilience.FailureAIError)},
		},
		{
			name: "text that reads as a quota, recorded as the work's own, keeps going",
			jobs: []*jobs.TranslationJob{failed(bedrockDailyQuotaMsg, "")},
		},
		{
			name: "a tenant's string about rate limits and quota keeps going",
			jobs: []*jobs.TranslationJob{failed(`parse reply: "You exceeded your current quota; rate limit reached"`, resilience.FailureAIError)},
		},
		{
			name: "a quota message on a queued row is ignored",
			jobs: []*jobs.TranslationJob{{Status: jobs.StatusQueued, Error: bedrockDailyQuotaMsg, ErrorClass: string(resilience.FailurePlatformAI)}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stop := aiOutageStop(tt.jobs)
			if !tt.pause {
				assert.Nil(t, stop)
				return
			}
			require.NotNil(t, stop)
			assert.True(t, stop.paused)
			assert.Equal(t, StallAIUnavailable, stop.reason)
			assert.Equal(t, resilience.ReasonAIUnavailable, stop.message, "the run says it in plain terms")
			assert.Equal(t, tt.cause, stop.cause, "the raw failure is kept for the operator")
		})
	}
}

// TestOrchestrator_DrivePausesOnAIOutage asserts a run whose production meets
// the platform's AI outage ends paused after the first pass, says so in plain
// terms, and starts no further pass, where an ordinary park would retry up to
// MaxPasses.
func TestOrchestrator_DrivePausesOnAIOutage(t *testing.T) {
	s, runStore := newOrchestratorHarness(t)
	ctx := context.Background()
	run := &bstore.ConvergenceRun{ProjectID: "proj-1", Trigger: "push", State: bstore.ConvergenceRunRunning}
	require.NoError(t, runStore.CreateRun(ctx, run))

	var produces atomic.Int32
	funcs := convergence.LoopFuncs{
		Derive: func(context.Context) (convergence.PassState, error) {
			return convergence.PassState{
				Pending:    []string{"fr-FR"},
				UnitTotals: map[string]int{"fr-FR": 10},
			}, nil
		},
		Produce: func(context.Context, string, int, *convergence.Emitter) (convergence.PassProduction, error) {
			produces.Add(1)
			return convergence.PassProduction{}, pausedStall("openai: API error 429: insufficient_quota")
		},
	}
	s.convergence.driveWith(ctx, run, funcs)

	got, err := runStore.GetRun(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, bstore.ConvergenceRunPaused, got.State)
	assert.Equal(t, StallAIUnavailable, got.StallReason)
	assert.Equal(t, resilience.ReasonAIUnavailable, got.Error)
	assert.NotContains(t, got.Error, "insufficient_quota")
	assert.NotNil(t, got.FinishedAt, "finished_at records when the run paused")
	assert.Equal(t, 1, got.Passes)
	assert.Equal(t, int32(1), produces.Load(), "no second pass on the outage")

	active, err := runStore.ActiveRun(ctx, "proj-1", "main")
	require.NoError(t, err)
	assert.Nil(t, active, "a paused run holds no project's one-run guard")
}

// TestHoldUnstartedJobs asserts a paused run takes back its push's jobs that
// never started, the queued ones and the ones a stopped batch skipped, and
// leaves running, finished, and unrelated jobs alone. None of them is left
// failed.
func TestHoldUnstartedJobs(t *testing.T) {
	js, err := jobs.NewJobStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	s := &Server{JobStore: js}
	s.convergence = newConvergenceOrchestrator(s)
	ctx := context.Background()

	mk := func(pushID string) *jobs.TranslationJob {
		j := &jobs.TranslationJob{
			ID: id.New(), WorkspaceSlug: "ws", ProjectID: "proj-1",
			ItemName: "en.json", TargetLocale: "fr-FR", PushID: pushID, Status: jobs.StatusQueued,
		}
		require.NoError(t, js.CreateJob(ctx, j))
		return j
	}
	queued := mk("push-1")
	skipped := mk("push-1")
	running := mk("push-1")
	other := mk("push-2")
	ok, _, err := js.ClaimJob(ctx, running.ID)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = js.CancelJob(ctx, skipped.ID, jobs.QuotaSkipPrefix+" (insufficient_quota)")
	require.NoError(t, err)
	require.True(t, ok)

	s.convergence.holdUnstartedJobs(ctx, "push-1")

	for _, gone := range []string{queued.ID, skipped.ID} {
		_, err := js.GetJob(ctx, gone)
		require.Error(t, err, "an unstarted job of the paused run is taken back, not failed")
	}
	row, err := js.GetJob(ctx, running.ID)
	require.NoError(t, err)
	assert.Equal(t, jobs.StatusProcessing, row.Status, "a started job ends on its own")
	row, err = js.GetJob(ctx, other.ID)
	require.NoError(t, err)
	assert.Equal(t, jobs.StatusQueued, row.Status, "another push's job is untouched")
}
