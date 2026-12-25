package jobs

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shareFixture is a job store with jobs queued for workspaces by name.
type shareFixture struct {
	t     *testing.T
	store JobStore
	n     int
}

func newShareFixture(t *testing.T) *shareFixture {
	return &shareFixture{t: t, store: newTestJobStore(t)}
}

// queue adds a queued draft job for workspace and returns its id. Each job
// drafts an item of its own, so no two share a draft scope.
func (f *shareFixture) queue(workspace string) string {
	f.t.Helper()
	f.n++
	job := &TranslationJob{
		ID:            fmt.Sprintf("job-%s-%03d", workspace, f.n),
		WorkspaceSlug: workspace,
		ProjectID:     "proj-" + workspace,
		ItemName:      fmt.Sprintf("item-%03d.json", f.n),
		TargetLocale:  "fr",
		Status:        StatusQueued,
	}
	require.NoError(f.t, f.store.CreateJob(f.t.Context(), job))
	return job.ID
}

// run queues n jobs for workspace and claims them, so they are running.
func (f *shareFixture) run(workspace string, n int) {
	f.t.Helper()
	for range n {
		ok, _, err := f.store.ClaimJob(f.t.Context(), f.queue(workspace))
		require.NoError(f.t, err)
		require.True(f.t, ok)
	}
}

// claim claims id under share.
func (f *shareFixture) claim(id string, share float64) (claimed, held bool) {
	f.t.Helper()
	got, err := f.store.ClaimJobWithinShare(f.t.Context(), id, share)
	require.NoError(f.t, err)
	return got.Claimed, got.Held
}

// A workspace with nobody else waiting is never held, however many of its
// jobs run.
func TestClaimWithinShare_LoneWorkspaceTakesEverything(t *testing.T) {
	f := newShareFixture(t)
	f.run("alpha", 12)
	claimed, held := f.claim(f.queue("alpha"), 0.5)
	assert.True(t, claimed)
	assert.False(t, held)
}

// While another workspace waits, a claim that takes the workspace above its
// share is held and leaves the row exactly as it was, and the waiting
// workspace's claim goes through.
func TestClaimWithinShare_HoldsWhileAnotherWaits(t *testing.T) {
	f := newShareFixture(t)
	ctx := t.Context()
	f.run("alpha", 2)
	alphaNext := f.queue("alpha")
	betaNext := f.queue("beta")

	claimed, held := f.claim(alphaNext, 0.5)
	assert.False(t, claimed)
	assert.True(t, held, "alpha runs every job while beta waits")

	got, err := f.store.GetJob(ctx, alphaNext)
	require.NoError(t, err)
	assert.Equal(t, StatusQueued, got.Status)
	var attempts, deferrals, epoch int
	require.NoError(t, f.store.(*jobStore).db.QueryRowContext(ctx,
		`SELECT attempts, deferrals, claim_epoch FROM translation_jobs WHERE id = $1`, alphaNext).Scan(&attempts, &deferrals, &epoch))
	assert.Zero(t, attempts, "a hold spends no attempt")
	assert.Zero(t, deferrals, "a hold spends no deferral")
	assert.Zero(t, epoch, "a hold takes no lease")

	claimed, held = f.claim(betaNext, 0.5)
	assert.True(t, claimed, "beta is under its share")
	assert.False(t, held)

	// Alpha runs two of three; beta, with another job waiting, would run two
	// of four, which its share admits, so alpha is still held.
	f.queue("beta")
	_, held = f.claim(alphaNext, 0.5)
	assert.True(t, held)
}

// A workspace that is itself at its share does not hold another: holding
// both would leave a loop idle.
func TestClaimWithinShare_WaitingWorkspaceAtItsShareHoldsNobody(t *testing.T) {
	f := newShareFixture(t)
	f.run("alpha", 3)
	f.run("beta", 3)
	f.queue("beta")
	claimed, held := f.claim(f.queue("alpha"), 0.5)
	assert.True(t, claimed, "beta would be above its share too; the loop takes alpha's job")
	assert.False(t, held)
}

// A queued draft job that cannot start because a draft job of its scope is
// running is not waiting for a loop, so it holds nobody.
func TestClaimWithinShare_JobBehindItsScopeIsNotWaiting(t *testing.T) {
	f := newShareFixture(t)
	ctx := t.Context()
	f.run("alpha", 2)
	running := &TranslationJob{ID: "beta-running", WorkspaceSlug: "beta", ProjectID: "p", ItemName: "same.json", TargetLocale: "fr", Status: StatusQueued}
	require.NoError(t, f.store.CreateJob(ctx, running))
	ok, _, err := f.store.ClaimJob(ctx, running.ID)
	require.NoError(t, err)
	require.True(t, ok)
	behind := &TranslationJob{ID: "beta-behind", WorkspaceSlug: "beta", ProjectID: "p", ItemName: "same.json", TargetLocale: "fr", Status: StatusQueued}
	require.NoError(t, f.store.CreateJob(ctx, behind))

	claimed, held := f.claim(f.queue("alpha"), 0.5)
	assert.True(t, claimed)
	assert.False(t, held)
}

// Pushes and other jobs that call no model on a workspace's behalf neither
// count towards a share nor are held by one.
func TestClaimWithinShare_OnlyAIJobsTakeAShare(t *testing.T) {
	f := newShareFixture(t)
	ctx := t.Context()
	f.run("alpha", 2)
	f.queue("beta")
	push := &TranslationJob{ID: "alpha-push", WorkspaceSlug: "alpha", ProjectID: "p", ItemName: SyncPushItemName, TargetLocale: "", Status: StatusQueued}
	require.NoError(t, f.store.CreateJob(ctx, push))
	claimed, held := f.claim(push.ID, 0.5)
	assert.True(t, claimed, "a push is never held")
	assert.False(t, held)

	// Beta's running push does not count as beta's share either.
	betaPush := &TranslationJob{ID: "beta-push", WorkspaceSlug: "beta", ProjectID: "p", ItemName: SyncPushItemName, Status: StatusQueued}
	require.NoError(t, f.store.CreateJob(ctx, betaPush))
	ok, _, err := f.store.ClaimJob(ctx, betaPush.ID)
	require.NoError(t, err)
	require.True(t, ok)
	_, held = f.claim(f.queue("alpha"), 0.5)
	assert.True(t, held)
}

// Loops that come free together claim at once, and the workspace with the
// longer backlog has most of the messages. Its share still holds: each claim
// counts the jobs the others started.
func TestClaimWithinShare_ClaimsAtOnceKeepTheShare(t *testing.T) {
	const loops = 8
	f := newShareFixture(t)
	ctx := t.Context()
	for round := range 10 {
		f.queue("beta")
		start := make(chan struct{})
		type answer struct {
			got ShareClaim
			err error
		}
		answers := make(chan answer, loops)
		for range loops {
			id := f.queue("alpha")
			go func() {
				<-start
				got, err := f.store.ClaimJobWithinShare(ctx, id, 0.5)
				answers <- answer{got, err}
			}()
		}
		close(start)
		claimed, held := 0, 0
		for range loops {
			a := <-answers
			require.NoError(t, a.err)
			if a.got.Claimed {
				claimed++
			}
			if a.got.Held {
				held++
			}
		}
		assert.Equal(t, 1, claimed, "round %d: beta waits, so alpha starts one job and no more", round)
		assert.Equal(t, loops-1, held, "round %d", round)
		_, err := f.store.(*jobStore).db.ExecContext(ctx, `DELETE FROM translation_jobs`)
		require.NoError(t, err)
	}
}

// A share of 1 holds nothing.
func TestClaimWithinShare_ShareOfOneIsOff(t *testing.T) {
	f := newShareFixture(t)
	f.run("alpha", 4)
	f.queue("beta")
	claimed, held := f.claim(f.queue("alpha"), 1)
	assert.True(t, claimed)
	assert.False(t, held)
}

func TestWorkspaceShareFromEnv(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  float64
		err   bool
	}{
		{"", defaultWorkspaceShare, false},
		{"0.25", 0.25, false},
		{" 1 ", 1, false},
		{"0", 0, true},
		{"1.5", 0, true},
		{"-0.5", 0, true},
		{"half", 0, true},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv(WorkspaceShareEnv, tc.value)
			got, err := WorkspaceShareFromEnv()
			if tc.err {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.InDelta(t, tc.want, got, 1e-9)
		})
	}
}

// A burst from one workspace uses every loop while it is alone. A second
// workspace's jobs, queued behind the burst, start at once and finish while
// most of the burst still waits, and no job of either is failed or spends an
// attempt or a deferral on being held.
func TestWorker_SecondWorkspaceIsNotStarvedByABurst(t *testing.T) {
	const (
		burst  = 30
		second = 4
	)
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	f.deps.Platform = &PlatformProviderConfig{Provider: "pseudo-ai", BaseURL: "latency=fast&seed=11"}
	f.deps.Concurrency = 4
	f.deps.ShareHoldDelay = 100 * time.Millisecond
	for _, ws := range []string{"ws-alpha", "ws-beta"} {
		require.NoError(t, f.billing.GrantCredits(ctx, ws, 50_000_000, billing.SourcePlan))
	}
	q := NewChannelQueue(burst + second + 8)
	f.deps.Queue = q
	queue := func(ws string, i int) {
		item := fmt.Sprintf("%s-%02d.json", ws, i)
		f.seedChunkedItem(t, item, 6)
		job := f.chunkedJob(fmt.Sprintf("job-burst-%s-%02d", ws, i), ws, item)
		job.WorkspaceSlug = ws
		require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
		require.NoError(t, q.Enqueue(ctx, job.ID))
	}
	counts := func(ws string) map[JobStatus]int {
		rows, err := f.db.QueryContext(ctx,
			`SELECT status, count(*) FROM translation_jobs WHERE workspace_slug = $1 GROUP BY status`, ws)
		require.NoError(t, err)
		defer rows.Close()
		out := map[JobStatus]int{}
		for rows.Next() {
			var s JobStatus
			var n int
			require.NoError(t, rows.Scan(&s, &n))
			out[s] = n
		}
		require.NoError(t, rows.Err())
		return out
	}
	waitFor := func(what string, cond func() bool) {
		deadline := time.Now().Add(90 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting until %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	for i := range burst {
		queue("ws-alpha", i)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- RunWorkerWithDeps(runCtx, f.deps) }()

	waitFor("alpha runs on every loop", func() bool { return counts("ws-alpha")[StatusProcessing] == 4 })

	for i := range second {
		queue("ws-beta", i)
	}
	waitFor("beta's jobs finish", func() bool { return counts("ws-beta")[StatusCompleted] == second })
	alphaLeft := counts("ws-alpha")[StatusQueued]
	t.Logf("alpha jobs still queued when beta finished: %d of %d", alphaLeft, burst)
	waitFor("alpha runs on every loop again", func() bool { return counts("ws-alpha")[StatusProcessing] == 4 })
	waitFor("alpha's burst finishes", func() bool { return counts("ws-alpha")[StatusCompleted] == burst })
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	// Queued first-come first-served, beta's jobs would start only after
	// every message of alpha's had been taken, leaving none of alpha's queued.
	assert.GreaterOrEqual(t, alphaLeft, burst/3,
		"beta finished while most of alpha's burst still waited")

	var failed, attempts, deferrals int
	require.NoError(t, f.db.QueryRowContext(ctx,
		`SELECT count(*) FILTER (WHERE status <> 'completed'), COALESCE(sum(attempts), 0), COALESCE(sum(deferrals), 0)
		 FROM translation_jobs WHERE id LIKE 'job-burst-%'`).Scan(&failed, &attempts, &deferrals))
	assert.Zero(t, failed, "every job completes")
	assert.Zero(t, attempts, "a hold spends no attempt")
	assert.Zero(t, deferrals, "a hold spends no deferral")
}

// age makes id look queued, and never sent again, ago.
func (f *shareFixture) age(id string, ago time.Duration) {
	f.t.Helper()
	_, err := f.store.(*jobStore).db.ExecContext(f.t.Context(),
		`UPDATE translation_jobs SET updated_at = NOW() - make_interval(secs => $2), resent_at = NULL WHERE id = $1`,
		id, ago.Seconds())
	require.NoError(f.t, err)
}

// resentAt reads id's resent_at; zero when it is NULL.
func (f *shareFixture) resentAt(id string) time.Time {
	f.t.Helper()
	var at *time.Time
	require.NoError(f.t, f.store.(*jobStore).db.QueryRowContext(f.t.Context(),
		`SELECT resent_at FROM translation_jobs WHERE id = $1`, id).Scan(&at))
	if at == nil {
		return time.Time{}
	}
	return *at
}

// A waiting job that has not been seen for a while may have no message. The
// claim it holds names it to be sent again, once: after that it is seen.
func TestClaimWithinShare_UnseenWaiterIsSentAgain(t *testing.T) {
	f := newShareFixture(t)
	ctx := t.Context()
	f.run("alpha", 2)
	alphaNext := f.queue("alpha")
	beta := f.queue("beta")
	f.age(beta, 10*time.Minute)

	got, err := f.store.ClaimJobWithinShare(ctx, alphaNext, 0.5)
	require.NoError(t, err)
	assert.True(t, got.Held, "beta still waits, so alpha is held")
	assert.Equal(t, beta, got.Resend, "beta has not been seen for longer than the window")
	assert.False(t, f.resentAt(beta).IsZero())

	got, err = f.store.ClaimJobWithinShare(ctx, alphaNext, 0.5)
	require.NoError(t, err)
	assert.True(t, got.Held)
	assert.Empty(t, got.Resend, "beta was just sent again")
}

// A waiting job seen within the window is not sent again.
func TestClaimWithinShare_SeenWaiterIsNotSentAgain(t *testing.T) {
	f := newShareFixture(t)
	f.run("alpha", 2)
	f.queue("beta")
	got, err := f.store.ClaimJobWithinShare(t.Context(), f.queue("alpha"), 0.5)
	require.NoError(t, err)
	assert.True(t, got.Held)
	assert.Empty(t, got.Resend)
}

// A held job records that its message is sent again, so a held backlog stays
// seen however long ago it was queued: it holds the other workspace's claims
// in turn, and the stale-job sweeper does not send it again.
func TestClaimWithinShare_HeldJobStaysSeen(t *testing.T) {
	f := newShareFixture(t)
	ctx := t.Context()
	f.run("alpha", 2)
	alphaNext := f.queue("alpha")
	f.age(alphaNext, 30*time.Minute)
	f.queue("beta")

	_, held := f.claim(alphaNext, 0.5)
	require.True(t, held)
	assert.False(t, f.resentAt(alphaNext).IsZero(), "the hold is recorded")

	// Beta now runs three to alpha's two: alpha's held job, queued long ago,
	// holds beta's next claim as a seen waiter, and nothing is sent again.
	f.run("beta", 3)
	got, err := f.store.ClaimJobWithinShare(ctx, f.queue("beta"), 0.5)
	require.NoError(t, err)
	assert.True(t, got.Held)
	assert.Empty(t, got.Resend)

	requeued, _, err := f.store.SweepStaleProcessing(ctx, 15*time.Minute, 5)
	require.NoError(t, err)
	assert.NotContains(t, requeued, alphaNext, "a held job's message is moving; the sweeper leaves it")
}

// A queued job queued and never sent again before the cutoff is swept, as a
// job whose enqueue failed must be.
func TestSweepStaleProcessing_SendsAnUnseenQueuedJobAgain(t *testing.T) {
	f := newShareFixture(t)
	stranded := f.queue("alpha")
	f.age(stranded, 30*time.Minute)
	fresh := f.queue("alpha")

	requeued, _, err := f.store.SweepStaleProcessing(t.Context(), 15*time.Minute, 5)
	require.NoError(t, err)
	assert.Contains(t, requeued, stranded)
	assert.NotContains(t, requeued, fresh)
}

// A burst runs while another workspace's job sits queued with no message at
// all. The burst's claims send that job again, so every job completes. Without
// that the job would wait for the stale-job sweeper, which this test does not
// run, and hold the burst at half the loops meanwhile.
func TestWorker_AJobWithNoMessageDoesNotHoldABurst(t *testing.T) {
	const burst = 16
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	f.deps.Platform = &PlatformProviderConfig{Provider: "pseudo-ai", BaseURL: "latency=fast&seed=11"}
	f.deps.Concurrency = 4
	f.deps.ShareHoldDelay = 100 * time.Millisecond
	for _, ws := range []string{"ws-alpha", "ws-beta"} {
		require.NoError(t, f.billing.GrantCredits(ctx, ws, 50_000_000, billing.SourcePlan))
	}
	q := NewChannelQueue(burst + 8)
	f.deps.Queue = q
	create := func(ws string, i int) string {
		item := fmt.Sprintf("%s-%02d.json", ws, i)
		f.seedChunkedItem(t, item, 6)
		job := f.chunkedJob(fmt.Sprintf("job-nomsg-%s-%02d", ws, i), ws, item)
		job.WorkspaceSlug = ws
		require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
		return job.ID
	}
	status := func(id string) JobStatus {
		got, err := f.deps.JobStore.GetJob(ctx, id)
		require.NoError(t, err)
		return got.Status
	}
	notDone := func() int {
		var n int
		require.NoError(t, f.db.QueryRowContext(ctx,
			`SELECT count(*) FROM translation_jobs WHERE id LIKE 'job-nomsg-%' AND status <> 'completed'`).Scan(&n))
		return n
	}

	// Beta's job was written but its message never sent, long ago.
	stranded := create("ws-beta", 0)
	_, err := f.db.ExecContext(ctx,
		`UPDATE translation_jobs SET updated_at = NOW() - interval '10 minutes' WHERE id = $1`, stranded)
	require.NoError(t, err)
	for i := range burst {
		require.NoError(t, q.Enqueue(ctx, create("ws-alpha", i)))
	}

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- RunWorkerWithDeps(runCtx, f.deps) }()
	deadline := time.Now().Add(90 * time.Second)
	for notDone() > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out with %d jobs not completed; beta's job is %s", notDone(), status(stranded))
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
}
