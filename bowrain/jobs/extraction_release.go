package jobs

import (
	"context"
	"log/slog"
	"time"
)

// A held extraction waits for its workspace's AI usage limit. The project's
// next push releases it (the auto-extract trigger), and a project nobody
// pushes again would wait for good. HeldExtractionReleaser is the other way
// out: it asks, on a timer, whether each workspace that holds extractions may
// spend again, and queues what it held. The limit resets with the month and
// by an operator's change, and neither tells anyone, so the releaser asks.

const (
	// defaultHeldReleaseInterval is how often the releaser asks. The limit
	// changes at most a few times a month, and a held extraction has already
	// waited, so a quarter of an hour is soon enough.
	defaultHeldReleaseInterval = 15 * time.Minute
	// heldReleaseBatch bounds what one workspace gets queued per round, so a
	// large backlog joins the queue in steps and the limit is asked again
	// between them.
	heldReleaseBatch = 200
)

// HeldExtractionBacklog is the optional capability of an ExtractionJobStore
// the releaser drives.
type HeldExtractionBacklog interface {
	// HeldExtractionWorkspaces lists the workspaces that hold extractions.
	HeldExtractionWorkspaces(ctx context.Context) ([]string, error)
	// ReleaseHeldExtractionJobsOfWorkspace turns up to limit of the
	// workspace's held extractions, oldest first, into queued jobs that
	// belong to no push, and returns them. The caller enqueues them.
	ReleaseHeldExtractionJobsOfWorkspace(ctx context.Context, workspaceSlug string, limit int) ([]*ExtractionJob, error)
}

// HeldExtractionReleaser queues held extractions once their workspace is under
// its AI usage limit again.
type HeldExtractionReleaser struct {
	store    HeldExtractionBacklog
	status   ExtractionJobStore
	quota    QuotaStore
	queue    Queue
	interval time.Duration
}

// NewHeldExtractionReleaser builds a releaser over store, or returns nil when
// the store keeps no held extractions or there is no limit to ask about. A
// zero interval uses the default.
func NewHeldExtractionReleaser(store ExtractionJobStore, quota QuotaStore, queue Queue, interval time.Duration) *HeldExtractionReleaser {
	backlog, ok := store.(HeldExtractionBacklog)
	if !ok || quota == nil || queue == nil {
		return nil
	}
	if interval <= 0 {
		interval = defaultHeldReleaseInterval
	}
	return &HeldExtractionReleaser{store: backlog, status: store, quota: quota, queue: queue, interval: interval}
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
			if _, err := r.ReleaseOnce(ctx); err != nil {
				slog.WarnContext(ctx, "extraction jobs: releasing held files failed", "error", err)
			}
		}
	}
}

// ReleaseOnce queues the held extractions of every workspace that is under its
// limit, up to heldReleaseBatch each, and returns how many it queued. A
// workspace still over its limit keeps what it holds. One line per workspace
// says how many were released.
func (r *HeldExtractionReleaser) ReleaseOnce(ctx context.Context) (int, error) {
	workspaces, err := r.store.HeldExtractionWorkspaces(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, slug := range workspaces {
		remaining, err := r.quota.CheckQuota(ctx, slug)
		if err != nil {
			slog.WarnContext(ctx, "extraction jobs: usage-limit check failed; held files stay held",
				"workspace", slug, "error", err)
			continue
		}
		if remaining <= 0 {
			continue
		}
		jobs, err := r.store.ReleaseHeldExtractionJobsOfWorkspace(ctx, slug, heldReleaseBatch)
		if err != nil {
			return total, err
		}
		queued := 0
		for _, job := range jobs {
			if err := r.queue.Enqueue(ctx, job.ID); err != nil {
				slog.WarnContext(ctx, "extraction jobs: could not enqueue a released file", "job_id", job.ID, "error", err)
				_ = r.status.UpdateExtractionJobStatus(ctx, job.ID, ExtractionStatusFailed, "enqueue failed")
				continue
			}
			queued++
		}
		if len(jobs) > 0 {
			slog.InfoContext(ctx, "extraction jobs: released files held while the workspace was over its AI usage limit",
				"workspace", slug, "released", queued)
		}
		total += queued
	}
	return total, nil
}
