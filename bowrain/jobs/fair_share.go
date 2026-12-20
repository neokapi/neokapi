package jobs

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"time"
)

// A workspace's fair share of the translation workers.
//
// Every worker task runs a fixed number of jobs at once (Concurrency), and the
// tasks take jobs from one queue. Without a share, a workspace that queues a
// burst of drafting jobs holds every loop of every task until its burst has
// drained, and a second workspace's jobs wait behind it. The share bounds how
// many AI jobs one workspace may run while another workspace has AI jobs
// waiting.

// How the share is counted:
//
//   - The share is a fraction of the AI jobs running across every task, with
//     the claimed job counted. A claim that would take the workspace above it
//     is held while some other workspace has a queued AI job that its own
//     share admits.
//   - A workspace with no one else waiting is never held, so a lone burst
//     still uses every loop.

// The share counts the jobs running, not the loops configured, because the
// number of tasks changes as the service scales and no task knows it. Taken
// over the jobs running, the share still converges to an equal split between
// two busy workspaces at the default of one half.

// A held claim leaves the row queued, with its attempts and deferrals as they
// were; it records only when the job's message was sent again (resent_at).
// The worker sends the job's message again after fairShareHoldDelay and
// deletes the one it received, so the redelivery is a fresh message that
// counts nothing towards the queue's dead-letter limit.

// A queued job holds another workspace's claim only while its message is
// moving: the job was queued or sent again within waitingLiveWindow. A job
// whose message went missing (an enqueue that failed after the row was
// written) would otherwise hold the other workspace at its share until the
// stale-job sweeper. When a claim is held only by jobs not seen in that
// window, the worker sends one of them again (ShareClaim.Resend), so a
// missing message is replaced within seconds and a waiting job's duplicate
// costs one claim that finds it taken.

// The share is soft. Two claims on different tasks can read the same counts,
// so a workspace can run one or two jobs above its share until the next of
// its jobs ends.

// The share is per workspace and not per provider key, because the loops are
// what every workspace shares. A key's rate limits (AIRateLimiter) are drawn
// only by the jobs on that key, so two workspaces on different keys never
// wait on each other's limits. Two workspaces on the platform key draw its
// budget in proportion to the jobs they run, which the share keeps even.

// WorkspaceShareEnv names the environment variable that sets the share: a
// fraction above 0 and at most 1. 1 turns the share off.
const WorkspaceShareEnv = "BOWRAIN_WORKSPACE_SHARE"

// defaultWorkspaceShare is the share when nothing sets it: one workspace runs
// at most half of the AI jobs while another waits.
const defaultWorkspaceShare = 0.5

// fairShareHoldDelay is how long a held job's message stays hidden before it
// is delivered again. It bounds the queue traffic a held backlog causes (one
// receive per held job per delay) and is short beside a drafting job, so a
// slot the other workspace frees is taken again within seconds by one of the
// many held messages coming back. Jitter spreads a backlog's messages apart.
const fairShareHoldDelay = 15 * time.Second

// WorkspaceShareFromEnv reads the share. Unset uses the default; a value that
// is not a fraction above 0 and at most 1 is an error, so a typo does not
// silently turn the share off.
func WorkspaceShareFromEnv() (float64, error) {
	s := strings.TrimSpace(os.Getenv(WorkspaceShareEnv))
	if s == "" {
		return defaultWorkspaceShare, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f <= 0 || f > 1 {
		return 0, fmt.Errorf("%s must be a fraction above 0 and at most 1, not %q", WorkspaceShareEnv, s)
	}
	return f, nil
}

// workspaceShare returns the configured share, or the default.
func (d *WorkerDeps) workspaceShare() float64 {
	if d.WorkspaceShare > 0 && d.WorkspaceShare <= 1 {
		return d.WorkspaceShare
	}
	return defaultWorkspaceShare
}

// holdDelay returns how long a held job waits before its next delivery.
func (d *WorkerDeps) holdDelay() time.Duration {
	base := fairShareHoldDelay
	if d.ShareHoldDelay > 0 {
		base = d.ShareHoldDelay
	}
	// ±20% so the messages of a backlog held together come back apart.
	return base + time.Duration((rand.Float64()-0.5)*0.4*float64(base))
}

// waitingLiveWindow is how recently a queued job must have been queued or
// sent again to hold another workspace's claim without being sent again
// itself. It is several hold delays, so a held backlog's messages, which come
// back every fairShareHoldDelay, never fall out of it.
const waitingLiveWindow = 2 * time.Minute

// resentMarkInterval bounds how often a held job's resent_at is written: once
// per interval, not once per hold. It is well inside waitingLiveWindow.
const resentMarkInterval = 30 * time.Second

// ShareClaim is the outcome of ClaimJobWithinShare.
type ShareClaim struct {
	// Claimed is true when this caller took the job; Epoch is its lease.
	Claimed bool
	Epoch   int64
	// Held is true when the workspace's share held the claim. The row is
	// still queued and the caller sends the job again.
	Held bool
	// Resend names a queued job of another workspace that held this claim
	// and was not queued or sent again within waitingLiveWindow. The caller
	// sends its message again, in case it has none. Empty when no such job.
	Resend string
}

// The answers heldByShareSQL gives.
const (
	waitingNone   = 0 // not held
	waitingUnseen = 1 // held only by jobs not seen within waitingLiveWindow
	waitingSeen   = 2 // held by a job seen within waitingLiveWindow
)

// errHeldByShare is what processJobWithDeps returns for a claim the
// workspace's share held. The row is untouched; the loop sends the job again.
var errHeldByShare = errors.New("the job's workspace is at its share of the workers while another workspace waits")

// aiJobOf is the SQL condition that the row named alias is a job that calls
// a model on a workspace's behalf: a draft or a re-draft. Pushes, ingests,
// project checks and the platform's own model sweeps take no share.
func aiJobOf(alias string) string {
	return `(` + alias + `.item_name NOT IN ('` +
		strings.Join([]string{SyncPushItemName, ForgeIngestItemName, ModelSweepItemName, ProjectCheckItemName}, "', '") + `'))`
}

// shareCTE names the claimed job's workspace (me), the AI jobs running (r:
// mine, and the total) and the other workspaces whose own share admits one
// more AI job (admitted). A workspace's share is decided once, from the jobs
// it runs, so the queued rows of a workspace at its share are never read.
//
// queued lists the workspaces with a queued job, one index probe each on the
// (status, workspace_slug) index, so the length of a backlog adds nothing to
// it. A workspace listed there may have no queued AI job; waitingIn decides
// that per row.
var shareCTE = `
	WITH RECURSIVE me AS (
		SELECT workspace_slug AS ws FROM translation_jobs
		WHERE id = $1 AND status = 'queued' AND ` + aiJobOf("translation_jobs") + `
	), r AS (
		SELECT count(*) FILTER (WHERE p.workspace_slug = (SELECT ws FROM me)) AS mine,
		       count(*) AS total
		FROM translation_jobs p
		WHERE p.status = 'processing' AND ` + aiJobOf("p") + `
	), running AS (
		SELECT p.workspace_slug AS ws, count(*) AS n
		FROM translation_jobs p
		WHERE p.status = 'processing' AND ` + aiJobOf("p") + `
		GROUP BY p.workspace_slug
	), queued AS (
		(SELECT workspace_slug AS ws FROM translation_jobs
		 WHERE status = 'queued' ORDER BY workspace_slug LIMIT 1)
		UNION ALL
		SELECT (SELECT t.workspace_slug FROM translation_jobs t
		        WHERE t.status = 'queued' AND t.workspace_slug > queued.ws
		        ORDER BY t.workspace_slug LIMIT 1)
		FROM queued WHERE queued.ws IS NOT NULL
	), admitted AS (
		SELECT queued.ws FROM queued
		CROSS JOIN me CROSS JOIN r
		LEFT JOIN running ON running.ws = queued.ws
		WHERE queued.ws IS NOT NULL AND queued.ws <> me.ws
		  AND COALESCE(running.n, 0) + 1 <= $2::float8 * (r.total + 1)
	)`

// waitingIn is the SQL condition that the translation_jobs row is a queued AI
// job of workspace that it could start now: not held behind a draft job of
// its scope that is running. The check of the running draft job is a probe
// per row, so an EXISTS over these rows stops at the first one.
func waitingIn(workspace string) string {
	return waitingOf(workspace) + `
		  AND NOT (` + draftJob + ` AND ` + draftSiblingIn("processing") + `)`
}

// waitingAll is waitingIn for a query that reads every such row: the check of
// the running draft job is a NOT EXISTS the planner answers with one
// anti-join against the few running jobs.
func waitingAll(workspace string) string {
	return waitingOf(workspace) + `
		  AND NOT EXISTS (SELECT 1 FROM translation_jobs q
		      WHERE ` + draftJob + ` AND ` + draftSiblingWhere("processing") + `)`
}

// waitingOf is the SQL condition that the translation_jobs row is a queued AI
// job of workspace.
func waitingOf(workspace string) string {
	return `translation_jobs.status = 'queued'
		  AND translation_jobs.workspace_slug = ` + workspace + `
		  AND ` + aiJobOf("translation_jobs")
}

// seenWithin is the SQL condition that the translation_jobs row was queued
// or sent again within $3 seconds.
const seenWithin = `GREATEST(translation_jobs.updated_at, translation_jobs.resent_at) >= NOW() - make_interval(secs => $3)`

// waitingAdmitted is the SQL condition that an admitted workspace has a job
// waitingIn describes, and, when seen, that it was queued or sent again
// within $3 seconds.
func waitingAdmitted(seen bool) string {
	cond := waitingIn("admitted.ws")
	if seen {
		cond += ` AND ` + seenWithin
	}
	return `EXISTS (SELECT 1 FROM admitted WHERE EXISTS (SELECT 1 FROM translation_jobs WHERE ` + cond + `))`
}

// heldByShareSQL answers whether claiming job $1 would take its workspace
// above share $2 of the AI jobs running while another workspace waits, as
// one of the waiting* constants: held by a job seen within $3 seconds, held
// only by jobs not seen in that time, or not held. No row (the job is not a
// queued AI job) is not held. Its second column says whether the job's
// resent_at is older than $4 seconds, so a hold writes it only then.
var heldByShareSQL = shareCTE + `
	SELECT CASE
		WHEN r.mine + 1 <= $2::float8 * (r.total + 1) THEN ` + strconv.Itoa(waitingNone) + `
		WHEN ` + waitingAdmitted(true) + ` THEN ` + strconv.Itoa(waitingSeen) + `
		WHEN ` + waitingAdmitted(false) + ` THEN ` + strconv.Itoa(waitingUnseen) + `
		ELSE ` + strconv.Itoa(waitingNone) + ` END,
		(SELECT resent_at IS NULL OR resent_at < NOW() - make_interval(secs => $4)
		 FROM translation_jobs WHERE id = $1)
	FROM me, r`

// markResentSQL records that held job $1's message is sent again.
const markResentSQL = `UPDATE translation_jobs SET resent_at = NOW() WHERE id = $1 AND status = 'queued'`

// resendWaiterSQL chooses one queued job that held claim $1 and was not seen
// within $3 seconds, marks it sent again and returns its id. The mark is
// taken under the row's lock and checked again, so of several claims held at
// once only one sends it. No row: no such job, or another claim took it.
var resendWaiterSQL = shareCTE + `
	UPDATE translation_jobs SET resent_at = NOW()
	WHERE id = (
		SELECT translation_jobs.id FROM admitted
		JOIN translation_jobs ON ` + waitingAll("admitted.ws") + `
		WHERE NOT ` + seenWithin + `
		ORDER BY translation_jobs.created_at, translation_jobs.id
		LIMIT 1
		FOR UPDATE OF translation_jobs SKIP LOCKED
	)
	  AND status = 'queued' AND NOT ` + seenWithin + `
	RETURNING id`
