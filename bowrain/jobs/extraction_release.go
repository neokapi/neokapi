package jobs

import (
	"context"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/observe"
)

// A held extraction waits for its workspace's AI usage limit, for its AI
// credits, or for a later round. The project's next push releases it (the
// auto-extract trigger), and a project nobody pushes again would wait for good.
// HeldExtractionReleaser is the other way out: it checks, on a timer, whether
// each workspace that holds extractions may spend again, and queues what it
// held. The limit and the monthly credits start again with the month, and
// nothing reports that. The server also releases a workspace's files at once
// when its credits change (ReleaseWorkspace).

const (
	// defaultHeldReleaseInterval is how often the releaser asks. The limit
	// changes at most a few times a month, and a held extraction has already
	// waited, so a quarter of an hour is soon enough.
	defaultHeldReleaseInterval = 15 * time.Minute
	// heldReleaseBatch bounds what one workspace gets queued per round, so a
	// backlog held while the workspace was over its limit starts at a bounded
	// rate when the limit returns, and the limit is asked again between steps.
	heldReleaseBatch = 20
	// creditsReleaseBatch is the same bound for the files that wait for credits.
	// Each of them reserves its credits, so a batch spends no more than there is.
	creditsReleaseBatch = 100
)

// HeldExtractionBacklog is the optional capability of an ExtractionJobStore
// the releaser drives.
type HeldExtractionBacklog interface {
	// HeldExtractionWorkspaces lists the ids of the workspaces that hold
	// extractions. Projects nobody has claimed have an empty one.
	HeldExtractionWorkspaces(ctx context.Context) ([]string, error)
	// ReleaseHeldExtractionJobsOfWorkspace turns up to limit of the
	// workspace's held extractions that wait for waitsFor, oldest first, into
	// queued jobs that belong to no push, and returns them. The caller
	// enqueues them.
	ReleaseHeldExtractionJobsOfWorkspace(ctx context.Context, workspaceID, waitsFor string, limit int) ([]*ExtractionJob, error)
}

// HeldExtractionReleaser queues held extractions once their workspace is under
// its AI usage limit and has credits again.
type HeldExtractionReleaser struct {
	store     HeldExtractionBacklog
	status    ExtractionJobStore
	quota     QuotaStore
	billing   *billing.UsageHooks
	providers WorkspaceProviderStore
	queue     Queue
	interval  time.Duration
}

// NewHeldExtractionReleaser builds a releaser over store, or returns nil when
// the store keeps no held extractions or there is no limit to ask about. A
// workspace that hooks reports as read-only keeps what it holds, and one
// without credits keeps the files that wait for them, unless providers has an AI
// key of its own. Both can be nil. A zero interval uses the default.
func NewHeldExtractionReleaser(store ExtractionJobStore, quota QuotaStore, hooks *billing.UsageHooks, providers WorkspaceProviderStore, queue Queue, interval time.Duration) *HeldExtractionReleaser {
	backlog, ok := store.(HeldExtractionBacklog)
	if !ok || quota == nil || queue == nil {
		return nil
	}
	if interval <= 0 {
		interval = defaultHeldReleaseInterval
	}
	return &HeldExtractionReleaser{store: backlog, status: store, quota: quota, billing: hooks, providers: providers, queue: queue, interval: interval}
}

// Run asks on every tick until ctx is cancelled, and returns ctx.Err().
func (r *HeldExtractionReleaser) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			// The round logs its own line, a failed one included.
			_ = observe.Contain(ctx, "held-extraction release", func() error {
				_, err := r.ReleaseOnce(ctx)
				return err
			})
		}
	}
}

// heldReleaseRound counts what one round of the releaser did.
type heldReleaseRound struct {
	holding       int // workspaces that held extractions when the round began
	overLimit     int // of those, still over their limit
	readOnly      int // of those, read-only without a subscription
	noCredits     int // of those, without AI credits and without a key of their own
	checkFailed   int // of those, whose limit could not be read
	releasedFrom  int // of those, with at least one file released
	queued        int // files queued
	enqueueFailed int // files released and then marked failed, because the queue refused them
}

// ReleaseWorkspace is ReleaseOnce for one workspace, after a change of its credits.
func (r *HeldExtractionReleaser) ReleaseWorkspace(ctx context.Context, workspaceID string) (int, error) {
	round := heldReleaseRound{}
	err := r.releaseWorkspace(ctx, workspaceID, &round)
	return round.queued, err
}

// ReleaseOnce queues the held extractions of every workspace that is under its
// limit, up to heldReleaseBatch each and creditsReleaseBatch of the ones that
// wait for credits, and returns how many it queued. A workspace still over its
// limit keeps what it holds, and so does one whose limit could not be read. One
// without credits keeps the files that wait for them.
//
// A round writes one log line, with counts and no workspace named. A round
// that finds nothing held and does not fail writes none.
func (r *HeldExtractionReleaser) ReleaseOnce(ctx context.Context) (int, error) {
	var round heldReleaseRound
	err := r.release(ctx, &round)
	round.log(ctx, err)
	return round.queued, err
}

func (r *HeldExtractionReleaser) release(ctx context.Context, round *heldReleaseRound) error {
	workspaces, err := r.store.HeldExtractionWorkspaces(ctx)
	if err != nil {
		return err
	}
	round.holding = len(workspaces)
	for _, workspaceID := range workspaces {
		if err := r.releaseWorkspace(ctx, workspaceID, round); err != nil {
			return err
		}
	}
	return nil
}

func (r *HeldExtractionReleaser) releaseWorkspace(ctx context.Context, workspaceID string, round *heldReleaseRound) error {
	if r.billing.ReadOnly(ctx, workspaceID) != nil {
		round.readOnly++
		return nil
	}
	remaining, err := r.quota.CheckQuota(ctx, workspaceID)
	if err != nil {
		round.checkFailed++
		return nil
	}
	if remaining <= 0 {
		round.overLimit++
		return nil
	}
	jobs, err := r.store.ReleaseHeldExtractionJobsOfWorkspace(ctx, workspaceID, "", heldReleaseBatch)
	if err != nil {
		return err
	}
	if r.billing.HasCredits(ctx, workspaceID) || r.hasOwnKey(ctx, workspaceID) {
		waited, err := r.store.ReleaseHeldExtractionJobsOfWorkspace(ctx, workspaceID, WaitsForCredits, creditsReleaseBatch)
		if err != nil {
			return err
		}
		jobs = append(jobs, waited...)
	} else {
		round.noCredits++
	}
	if len(jobs) > 0 {
		round.releasedFrom++
	}
	for _, job := range jobs {
		if err := r.queue.Enqueue(ctx, job.ID); err != nil {
			_ = r.status.UpdateExtractionJobStatus(ctx, job.ID, ExtractionStatusFailed, "enqueue failed")
			round.enqueueFailed++
			continue
		}
		round.queued++
	}
	return nil
}

// hasOwnKey reports whether the workspace has saved an AI key of its own, whose
// calls take no credits.
func (r *HeldExtractionReleaser) hasOwnKey(ctx context.Context, workspaceID string) bool {
	if r.providers == nil {
		return false
	}
	_, err := r.providers.Latest(ctx, workspaceID)
	return err == nil
}

// log writes the round's one line. It is a warning when the round failed,
// when a limit could not be read or when the queue refused a file.
func (round heldReleaseRound) log(ctx context.Context, err error) {
	if err == nil && round.holding == 0 {
		return
	}
	attrs := []any{
		"workspaces_holding", round.holding,
		"workspaces_over_limit", round.overLimit,
		"workspaces_read_only", round.readOnly,
		"workspaces_without_credits", round.noCredits,
		"workspaces_limit_check_failed", round.checkFailed,
		"workspaces_released", round.releasedFrom,
		"files_queued", round.queued,
		"files_enqueue_failed", round.enqueueFailed,
	}
	switch {
	case err != nil:
		slog.WarnContext(ctx, "extraction jobs: a round of releasing held files failed", append(attrs, "error", err)...)
	case round.checkFailed > 0 || round.enqueueFailed > 0:
		slog.WarnContext(ctx, "extraction jobs: a round of releasing held files left some held or failed", attrs...)
	default:
		slog.InfoContext(ctx, "extraction jobs: a round of releasing held files", attrs...)
	}
}
