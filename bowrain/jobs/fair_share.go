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
// waiting:
//
//   - The share is a fraction of the AI jobs running across every task, with
//     the claimed job counted. A claim that would take the workspace above it
//     is held while some other workspace has a queued AI job that its own
//     share admits.
//   - A workspace with no one else waiting is never held, so a lone burst
//     still uses every loop.
//   - The share counts the jobs running, not the loops configured, because
//     the number of tasks changes as the service scales and no task knows it.
//     Taken over the jobs running, the share still converges to an equal
//     split between two busy workspaces at the default of one half.
//
// A held claim leaves the row untouched: still queued, with its attempts and
// deferrals as they were. The worker sends the job's message again after
// fairShareHoldDelay and deletes the one it received, so the redelivery is a
// fresh message that counts nothing towards the queue's dead-letter limit.
//
// The share is soft. Two claims on different tasks can read the same counts,
// so a workspace can run one or two jobs above its share until the next of
// its jobs ends.
//
// The share is per workspace and not per provider key, because the loops are
// what every workspace shares. A key's rate limits (airate.Limiter) are drawn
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

// runningOf is the SQL count of the AI jobs running for workspace.
func runningOf(workspace string) string {
	return `(SELECT count(*) FROM translation_jobs p
		WHERE p.status = 'processing' AND p.workspace_slug = ` + workspace + ` AND ` + aiJobOf("p") + `)`
}

// waitingBeside is the SQL condition that a workspace other than me, whose
// name sorts on side ('<' or '>'), has a queued AI job it could start now: not
// held behind a draft job of its scope that is running, and admitted by its
// own share. The two sides are asked separately so each is a range of the
// (status, workspace_slug) index, and the backlog of the claiming workspace
// is never scanned.
func waitingBeside(side string) string {
	return `EXISTS (SELECT 1 FROM translation_jobs
		WHERE translation_jobs.status = 'queued'
		  AND translation_jobs.workspace_slug ` + side + ` me.ws
		  AND ` + aiJobOf("translation_jobs") + `
		  AND NOT (` + draftJob + ` AND ` + draftSiblingIn("processing") + `)
		  AND ` + runningOf("translation_jobs.workspace_slug") + ` + 1 <= $2::float8 * (r.total + 1))`
}

// heldByShareSQL answers whether claiming job $1 would take its workspace
// above share $2 of the AI jobs running while another workspace waits. No
// row (the job is not a queued AI job) is not held.
var heldByShareSQL = `
	WITH me AS (
		SELECT workspace_slug AS ws FROM translation_jobs
		WHERE id = $1 AND status = 'queued' AND ` + aiJobOf("translation_jobs") + `
	), r AS (
		SELECT count(*) FILTER (WHERE p.workspace_slug = (SELECT ws FROM me)) AS mine,
		       count(*) AS total
		FROM translation_jobs p
		WHERE p.status = 'processing' AND ` + aiJobOf("p") + `
	)
	SELECT r.mine + 1 > $2::float8 * (r.total + 1)
	   AND (` + waitingBeside("<") + ` OR ` + waitingBeside(">") + `)
	FROM me, r`
