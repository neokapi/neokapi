package store

import (
	"context"
	"time"
)

// StreamEstimate is the stored count of what a run of one stream would do. The
// count reads every text of the stream, so the server stores the result.
type StreamEstimate struct {
	// Counts are the counts, and Basis is what they were counted from beside
	// the content of the store, both as the server encoded them. They are nil
	// before the first count has ended.
	Counts, Basis []byte
	// CountedAt is when the count of Counts began.
	CountedAt time.Time
	// Stale is true when something that an estimate reads in the store changed
	// since CountedAt.
	Stale bool
	// StartedAt is when the count began that has not ended yet, and zero when
	// there is none.
	StartedAt time.Time
}

// StreamEstimateStore keeps one estimate for each stream, with the state of the
// content it was counted from: the texts, translations, notes and decisions of
// the stream, the project and its collections, the governance document and the
// project's context. The PostgreSQL store implements it.
type StreamEstimateStore interface {
	// StreamEstimate returns the stored estimate of the stream, or nil when it
	// has none. It reads no text and writes nothing.
	StreamEstimate(ctx context.Context, projectID, stream string) (*StreamEstimate, error)
	// StartStreamEstimate records that a count of the stream begins now, with
	// the present state of the content and with basis. The caller reads what
	// it counts after that. started is zero when another count of the stream
	// began less than limit ago and has not ended.
	StartStreamEstimate(ctx context.Context, projectID, stream string, basis []byte, limit time.Duration) (started time.Time, err error)
	// FinishStreamEstimate ends the count that began at started and stores its
	// counts. Without counts, the older ones stay. It changes nothing when
	// another count has begun since.
	FinishStreamEstimate(ctx context.Context, projectID, stream string, started time.Time, counts []byte) error
}

// StreamEstimates finds the estimate store behind a content store, looking
// through any decorator with an Unwrap method.
func StreamEstimates(cs ContentStore) (StreamEstimateStore, bool) {
	return Capability[StreamEstimateStore](cs)
}
