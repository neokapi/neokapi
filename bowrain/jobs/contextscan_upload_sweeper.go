package jobs

import (
	"context"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/observe"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// Brand-scan upload envelopes carry customer brand material (up to 40 MiB per
// scan request), so they must not accumulate in blob storage indefinitely.
// They are retained for a grace window past the job's terminal state — long
// enough that Regenerate (which reuses the original upload keys) keeps
// working across a review session — and then deleted by the sweeper below.
const (
	defaultContextScanUploadRetention     = 7 * 24 * time.Hour
	defaultContextScanUploadSweepInterval = time.Hour
	contextScanUploadSweepBatch           = 100
)

// ContextScanUploadSweepStore is the store surface the upload sweeper drives.
// The PostgreSQL ContextScanJobStore satisfies it.
type ContextScanUploadSweepStore interface {
	ExpiredContextScanUploads(ctx context.Context, olderThan time.Duration, limit int) ([]string, error)
	DeleteContextScanUploads(ctx context.Context, id string, files corestorage.BlobStore) (deleted int, err error)
}

// ContextScanUploadSweeper periodically deletes the uploaded source envelopes
// of brand-scan jobs that have been terminal (completed or failed) for longer
// than the retention window. The scan itself only downloads them, and completion
// does not clean up, because Regenerate must be able to reuse the keys. An
// envelope is stored under its content, so one that another scan or a picture
// uses stays until that use ends.
//
// Envelopes uploaded for a scan that is never started have no job row and are
// therefore outside this sweep; that residue is bounded by the endpoint's
// per-request caps and the per-IP throttle.
type ContextScanUploadSweeper struct {
	store     ContextScanUploadSweepStore
	blobs     corestorage.BlobStore
	retention time.Duration
	interval  time.Duration
}

// NewContextScanUploadSweeper builds an upload sweeper. Zero retention/interval
// use the package defaults.
func NewContextScanUploadSweeper(store ContextScanUploadSweepStore, blobs corestorage.BlobStore, retention, interval time.Duration) *ContextScanUploadSweeper {
	if retention <= 0 {
		retention = defaultContextScanUploadRetention
	}
	if interval <= 0 {
		interval = defaultContextScanUploadSweepInterval
	}
	return &ContextScanUploadSweeper{store: store, blobs: blobs, retention: retention, interval: interval}
}

// Run drives the sweep loop until ctx is cancelled, fitting the worker's
// errgroup. It returns ctx.Err() on cancellation, which the worker treats as
// a clean shutdown.
func (s *ContextScanUploadSweeper) Run(ctx context.Context) error {
	slog.InfoContext(ctx, "brand-scan upload sweeper started",
		"retention", s.retention, "interval", s.interval)
	defer slog.InfoContext(ctx, "brand-scan upload sweeper stopped")

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			var jobsCleaned, blobsDeleted int
			err := observe.Contain(ctx, "brand-scan upload sweep", func() (err error) {
				jobsCleaned, blobsDeleted, err = s.sweepOnce(ctx)
				return err
			})
			if err != nil {
				slog.WarnContext(ctx, "brand-scan upload sweep error", "error", err)
			} else if jobsCleaned > 0 || blobsDeleted > 0 {
				slog.InfoContext(ctx, "brand-scan upload sweep deleted expired uploads",
					"jobs", jobsCleaned, "blobs", blobsDeleted)
			}
		}
	}
}

// sweepOnce deletes the upload envelopes of one batch of expired jobs. A job
// whose envelopes can't all be deleted keeps its keys for the next sweep.
func (s *ContextScanUploadSweeper) sweepOnce(ctx context.Context) (jobsCleaned, blobsDeleted int, err error) {
	expired, err := s.store.ExpiredContextScanUploads(ctx, s.retention, contextScanUploadSweepBatch)
	if err != nil {
		return 0, 0, err
	}
	for _, id := range expired {
		deleted, err := s.store.DeleteContextScanUploads(ctx, id, s.blobs)
		if err != nil {
			slog.WarnContext(ctx, "brand-scan upload delete failed; leaving the job for the next sweep",
				"job_id", id, "error", err)
			continue
		}
		jobsCleaned++
		blobsDeleted += deleted
	}
	return jobsCleaned, blobsDeleted, nil
}
