package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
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

// Claims that start a job take turns (shareLock), and each counts the jobs the
// ones before it started. Without the turns, loops that come free together read
// the same counts, and a backlog's messages, which are the most in the queue,
// take them all.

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

// shareLock is the advisory lock a claim under the share holds from the count of
// the running jobs until it has started its own.
const shareLock = "translation-share"

// runningOf is the SQL count of the AI jobs running for workspace.
func runningOf(workspace string) string {
	return `(SELECT count(*) FROM translation_jobs p
		WHERE p.status = 'processing' AND p.workspace_slug = ` + workspace + ` AND ` + aiJobOf("p") + `)`
}

// waitingWhere is the SQL condition that the translation_jobs row is a
// queued AI job of a workspace other than me, whose name sorts on side ('<'
// or '>'), that it could start now: not held behind a draft job of its scope
// that is running, and admitted by its own share. The two sides are asked
// separately so each is a range of the (status, workspace_slug) index, and
// the backlog of the claiming workspace is never scanned.
func waitingWhere(side string) string {
	return `translation_jobs.status = 'queued'
		  AND translation_jobs.workspace_slug ` + side + ` me.ws
		  AND ` + aiJobOf("translation_jobs") + `
		  AND NOT (` + draftJob + ` AND ` + draftSiblingIn("processing") + `)
		  AND ` + runningOf("translation_jobs.workspace_slug") + ` + 1 <= $2::float8 * (r.total + 1)`
}

// seenWithin is the SQL condition that the translation_jobs row was queued
// or sent again within $3 seconds.
const seenWithin = `GREATEST(translation_jobs.updated_at, translation_jobs.resent_at) >= NOW() - make_interval(secs => $3)`

// waitingBeside is the SQL condition that a job waitingWhere describes exists
// on side, and, when seen, that it was queued or sent again within $3
// seconds.
func waitingBeside(side string, seen bool) string {
	cond := waitingWhere(side)
	if seen {
		cond += ` AND ` + seenWithin
	}
	return `EXISTS (SELECT 1 FROM translation_jobs WHERE ` + cond + `)`
}

// shareCTE names the claimed job's workspace (me) and the AI jobs running
// (r): mine, and the total.
var shareCTE = `
	WITH me AS (
		SELECT workspace_slug AS ws FROM translation_jobs
		WHERE id = $1 AND status = 'queued' AND ` + aiJobOf("translation_jobs") + `
	), r AS (
		SELECT count(*) FILTER (WHERE p.workspace_slug = (SELECT ws FROM me)) AS mine,
		       count(*) AS total
		FROM translation_jobs p
		WHERE p.status = 'processing' AND ` + aiJobOf("p") + `
	)`

// heldByShareSQL answers whether claiming job $1 would take its workspace
// above share $2 of the AI jobs running while another workspace waits, as
// one of the waiting* constants: held by a job seen within $3 seconds, held
// only by jobs not seen in that time, or not held. No row (the job is not a
// queued AI job) is not held. Its second column says whether the job's
// resent_at is older than $4 seconds, so a hold writes it only then.
var heldByShareSQL = shareCTE + `
	SELECT CASE
		WHEN r.mine + 1 <= $2::float8 * (r.total + 1) THEN ` + strconv.Itoa(waitingNone) + `
		WHEN ` + waitingBeside("<", true) + ` OR ` + waitingBeside(">", true) + ` THEN ` + strconv.Itoa(waitingSeen) + `
		WHEN ` + waitingBeside("<", false) + ` OR ` + waitingBeside(">", false) + ` THEN ` + strconv.Itoa(waitingUnseen) + `
		ELSE ` + strconv.Itoa(waitingNone) + ` END,
		(SELECT resent_at IS NULL OR resent_at < NOW() - make_interval(secs => $4)
		 FROM translation_jobs WHERE id = $1)
	FROM me, r`

// markResentSQL records that the message of queued job $1 is sent again.
const markResentSQL = `UPDATE translation_jobs SET resent_at = NOW() WHERE id = $1 AND status = 'queued'`

// resendWaiterSQL chooses one queued job that held claim $1 and was not seen
// within $3 seconds, marks it sent again and returns its id. The mark is
// taken under the row's lock and checked again, so of several claims held at
// once only one sends it. No row: no such job, or another claim took it.
var resendWaiterSQL = shareCTE + `
	UPDATE translation_jobs SET resent_at = NOW()
	WHERE id = (
		SELECT translation_jobs.id FROM translation_jobs, me, r
		WHERE ((` + waitingWhere("<") + `) OR (` + waitingWhere(">") + `))
		  AND NOT ` + seenWithin + `
		ORDER BY translation_jobs.created_at, translation_jobs.id
		LIMIT 1
		FOR UPDATE OF translation_jobs SKIP LOCKED
	)
	  AND status = 'queued' AND NOT ` + seenWithin + `
	RETURNING id`

func (s *jobStore) ClaimJobWithinShare(ctx context.Context, id string, share float64) (ShareClaim, error) {
	if share <= 0 || share >= 1 {
		claimed, epoch, err := s.ClaimJob(ctx, id)
		return ShareClaim{Claimed: claimed, Epoch: epoch}, err
	}
	// A held claim starts nothing, so it is answered without waiting its turn:
	// most deliveries of a held backlog end here.
	waiting, mark, err := heldByShare(ctx, s.db, id, share)
	if err != nil {
		return ShareClaim{}, err
	}
	if waiting == waitingNone {
		var claimed bool
		var epoch int64
		claimed, epoch, waiting, mark, err = s.claimInTurn(ctx, id, share)
		if err != nil || waiting == waitingNone {
			return ShareClaim{Claimed: claimed, Epoch: epoch}, err
		}
	}
	held := ShareClaim{Held: true}
	if mark {
		if _, err := s.db.ExecContext(ctx, markResentSQL, id); err != nil {
			return ShareClaim{}, fmt.Errorf("claim job: mark the held job: %w", err)
		}
	}
	if waiting == waitingUnseen {
		err := s.db.QueryRowContext(ctx, resendWaiterSQL, id, share, waitingLiveWindow.Seconds()).Scan(&held.Resend)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ShareClaim{}, fmt.Errorf("claim job: choose a waiting job to send again: %w", err)
		}
	}
	return held, nil
}

// claimInTurn claims job id unless the share holds it, with no other claim
// under the share between the count and the claim. waiting and mark are what
// heldByShare answers.
func (s *jobStore) claimInTurn(ctx context.Context, id string, share float64) (claimed bool, epoch int64, waiting int, mark bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, waitingNone, false, fmt.Errorf("claim job: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, shareLock); err != nil {
		return false, 0, waitingNone, false, fmt.Errorf("claim job: wait for its turn: %w", err)
	}
	if waiting, mark, err = heldByShare(ctx, tx, id, share); err != nil || waiting != waitingNone {
		return false, 0, waiting, mark, err
	}
	if claimed, epoch, err = claimJob(ctx, tx, id); err != nil {
		return false, 0, waitingNone, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, 0, waitingNone, false, fmt.Errorf("claim job: %w", err)
	}
	return claimed, epoch, waitingNone, false, nil
}

// heldByShare answers heldByShareSQL for job id. A job that is no queued AI job
// is not held.
func heldByShare(ctx context.Context, r storage.Runner, id string, share float64) (waiting int, mark bool, err error) {
	err = r.QueryRowContext(ctx, heldByShareSQL, id, share, waitingLiveWindow.Seconds(), resentMarkInterval.Seconds()).Scan(&waiting, &mark)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return waitingNone, false, fmt.Errorf("claim job: read the workspace's share: %w", err)
	}
	return waiting, mark, nil
}
