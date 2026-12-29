package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/core/venue"
)

// chunkReservation is the tokens one chunk of a translation job set aside
// against its workspace's ceiling. A nil reservation holds nothing.
type chunkReservation struct {
	store QuotaReserver
	id    int64
	// released is set by the first release.
	released bool
}

// release gives the reservation back, once. A failure leaves it to expire.
func (r *chunkReservation) release(ctx context.Context) {
	if r == nil || r.released {
		return
	}
	r.released = true
	if err := r.store.ReleaseQuota(context.WithoutCancel(ctx), r.id); err != nil {
		slog.WarnContext(ctx, "releasing a quota reservation failed; it expires", "error", err)
	}
}

// chunkPromptOverhead is the tokens a chunk's prompts spend beyond its own
// text: the instructions, voice and terms each request carries.
const chunkPromptOverhead = 1_500

// quotaReserveTokens is what a chunk sets aside: above the text it sends and
// gets back, so the usage it records stays inside the reservation. beside is the
// tokens of the blocks its requests show beside those they translate. With a few
// changes in a long file, these are most of a request.
func quotaReserveTokens(chunk []*venue.StoredBlock, beside int) int64 {
	return int64(2*estimateTokens(chunk) + beside + chunkPromptOverhead)
}

// quotaHeldPoll is how often a chunk asks again while other jobs hold what is
// left of the workspace's tokens, and quotaHeldWait how long it asks before it
// counts the quota as spent.
const (
	quotaHeldPoll = 2 * time.Second
	quotaHeldWait = 5 * time.Minute
)

// reserveChunkQuota sets a chunk's tokens aside before they are spent. It
// fails the chunk when the tokens the workspace has spent leave too few. When
// what is left is held by its other running jobs, it waits for them to give
// it back: a hold lasts one chunk, and the usage they record may leave room.
// A quota store that cannot reserve, or a reservation that errs, lets the
// chunk run: the ceiling is an abuse cap, and CheckQuota fails open the same
// way.
func reserveChunkQuota(ctx context.Context, deps *WorkerDeps, job *TranslationJob, tokens int64) (*chunkReservation, error) {
	r, ok := deps.QuotaStore.(QuotaReserver)
	if !ok || deps.QuotaStore == nil {
		return nil, nil
	}
	exceeded := fmt.Errorf("workspace %s AI quota exceeded", job.WorkspaceSlug)
	deadline := time.Now().Add(quotaHeldWait)
	for {
		id, outcome, err := r.ReserveQuota(ctx, job.WorkspaceID, job.ID, tokens)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			slog.WarnContext(ctx, "quota reservation failed; translating without one",
				"workspace", job.WorkspaceSlug, "job_id", job.ID, "error", err)
			return nil, nil
		}
		switch outcome {
		case QuotaReserved:
			return &chunkReservation{store: r, id: id}, nil
		case QuotaExhausted:
			return nil, exceeded
		}
		if time.Now().After(deadline) {
			return nil, exceeded
		}
		t := time.NewTimer(quotaHeldPoll)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}
