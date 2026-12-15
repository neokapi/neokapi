package store

import (
	"context"
	"time"
)

// A decision's record names its decider in DecidedBy, which a push may set
// to anything its client chooses. Whether a person decided it through an
// authenticated review action is recorded beside the record by the server
// alone: the review routes write the decision with the reviewer's user id
// in the context (WithReviewer), and the store keeps that id and the time
// of the write. Every other write of the record clears both.

type reviewerKey struct{}

// WithReviewer marks the decisions written with ctx as decided by the given
// workspace member through an authenticated review action.
func WithReviewer(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, reviewerKey{}, userID)
}

// ReviewerOf returns the member WithReviewer named, or "".
func ReviewerOf(ctx context.Context) string {
	id, _ := ctx.Value(reviewerKey{}).(string)
	return id
}

// DecisionKey names one decision record of a stream.
type DecisionKey struct {
	Item, Unit, Variant string
}

// DecisionProvenance is what the server recorded about a decision record.
type DecisionProvenance struct {
	// ReviewedBy is the user id of the member whose review action wrote the
	// record, or "" when anything else wrote it last.
	ReviewedBy string
	// ReviewedAt is when that review action wrote it, by the server's clock.
	ReviewedAt time.Time
	// UpdatedAt is when the record was last written, by the server's clock.
	UpdatedAt time.Time
}

// DecisionProvenanceStore reads what the server recorded about a stream's
// decisions.
type DecisionProvenanceStore interface {
	DecisionProvenance(ctx context.Context, projectID, stream string) (map[DecisionKey]DecisionProvenance, error)
}
