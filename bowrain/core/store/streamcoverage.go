package store

import "context"

// StreamCoverageMarker finds out whether the coverage of a stream is still what
// somebody counted: over its texts, translations, files and decisions, the
// project, its collections and the governance document. The PostgreSQL store
// implements it.
type StreamCoverageMarker interface {
	// MarkStreamCoverage returns the present state of all of it. A retired file
	// and the decisions on it are no part of the coverage, and none of the mark.
	// A caller takes it before it reads what it counts, so a change during the
	// count is found.
	MarkStreamCoverage(ctx context.Context, projectID, stream string) (mark []byte, err error)
	// StreamCoverageHolds reports whether all of it is as it was when mark was
	// taken. It reads no text.
	StreamCoverageHolds(ctx context.Context, projectID, stream string, mark []byte) (bool, error)
}

// StreamCoverageMarks finds the marker behind a content store, looking through
// any decorator with an Unwrap method.
func StreamCoverageMarks(cs ContentStore) (StreamCoverageMarker, bool) {
	return Capability[StreamCoverageMarker](cs)
}
