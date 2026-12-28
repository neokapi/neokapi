package store

import (
	"context"
	"time"
)

// StreamEstimate is the stored count of what a run of one stream would do. The
// server counts it when somebody asks and nothing stored holds, because the
// count reads every text of the stream.
type StreamEstimate struct {
	ProjectID string
	Stream    string
	// Basis is what the counts were read from, as the server encoded it: the
	// mark of the stream's content (MarkStreamContent) and the rules.
	Basis []byte
	// Counts are the counts as the server encoded them.
	Counts []byte
	// CountedAt is when the count began. It holds what was written before.
	CountedAt time.Time
	// Took is how long the count took.
	Took time.Duration
}

// StreamEstimateStore keeps one estimate for each stream, and finds out whether
// the content it was counted from changed since. The PostgreSQL store
// implements it.
type StreamEstimateStore interface {
	// GetStreamEstimate returns the stream's stored estimate, or nil when it
	// has none.
	GetStreamEstimate(ctx context.Context, projectID, stream string) (*StreamEstimate, error)
	// PutStreamEstimate stores an estimate in place of the stream's older one.
	// It leaves one that was counted later.
	PutStreamEstimate(ctx context.Context, est StreamEstimate) error
	// MarkStreamContent returns a mark of everything the store holds that an
	// estimate of the stream reads: its texts, translations, notes and
	// decisions, the project and its collections, the governance document and
	// the project's context. A reader takes the mark before it reads.
	MarkStreamContent(ctx context.Context, projectID, stream string) (string, error)
	// StreamContentHolds reports whether all of it is as it was when mark was
	// taken. It reads no text.
	StreamContentHolds(ctx context.Context, projectID, stream, mark string) (bool, error)
}

// StreamEstimates finds the estimate store behind a content store, looking
// through any decorator that names what it wraps.
func StreamEstimates(cs ContentStore) (StreamEstimateStore, bool) {
	return Capability[StreamEstimateStore](cs)
}
