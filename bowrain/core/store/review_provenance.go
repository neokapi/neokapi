package store

import (
	"context"
	"time"

	"github.com/neokapi/neokapi/core/venue"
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
	// VerdictAt is when the record's verdict last changed, by the server's
	// clock, or the zero time for a record written before the server kept it.
	VerdictAt time.Time
	// Verdict is the record's status, review state, revision and basis.
	Verdict venue.UnitDecision
}

// Verdict is a decision record with when its verdict was given, by the server's
// clock. At is the zero time when no time is known. Written is when the record
// was last written, for any reason, or the zero time.
type Verdict struct {
	Decision venue.UnitDecision
	At       time.Time
	Written  time.Time
}

// VerdictChanged reports whether next says something other than old about the
// translation: another status, review state, revision or basis. Only such a
// write moves a record's verdict time (venue.UnitDecision.VerdictAt).
func VerdictChanged(old, next venue.UnitDecision) bool {
	return old.Status != next.Status || old.ReviewState != next.ReviewState ||
		old.Revision != next.Revision || old.Basis != next.Basis
}

// SameWording reports whether two records judge one translation of one
// source: the same revision, and the same basis, unless one of them is a
// rejection that names no basis, which judges the translation alone.
func SameWording(a, b venue.UnitDecision) bool {
	if a.Revision == "" || a.Revision != b.Revision {
		return false
	}
	return a.Basis == b.Basis ||
		(a.Basis == "" && a.ReviewState == venue.ReviewStateRejected) ||
		(b.Basis == "" && b.ReviewState == venue.ReviewStateRejected)
}

// Replaces reports whether the verdict next takes the place of held, of the
// same unit, when the two meet: on a carry onto main, or where a moved file
// lands on a path that kept decisions of its own.
//
// With both times known, the later stands, and of two given at the same time
// the one that does not approve. With either time unknown, a rejection stands
// against an approval of the same wording. Otherwise next replaces held only
// when next was given and held was last written no later than that; with
// neither time to compare, held stands.
func (next Verdict) Replaces(held Verdict) bool {
	if !next.At.IsZero() && !held.At.IsZero() {
		if next.At.Equal(held.At) {
			return next.Decision.ReviewState != venue.ReviewStateApproved &&
				held.Decision.ReviewState == venue.ReviewStateApproved
		}
		return next.At.After(held.At)
	}
	if SameWording(next.Decision, held.Decision) {
		switch {
		case next.Decision.ReviewState == venue.ReviewStateRejected && held.Decision.ReviewState == venue.ReviewStateApproved:
			return true
		case next.Decision.ReviewState == venue.ReviewStateApproved && held.Decision.ReviewState == venue.ReviewStateRejected:
			return false
		}
	}
	return !next.At.IsZero() && !held.Written.IsZero() && !held.Written.After(next.At)
}

// CarriedDecision is a verdict given on another stream, with when its review
// action gave it, by the server's clock.
type CarriedDecision struct {
	Decision   venue.UnitDecision
	ReviewedAt time.Time
}

// DecisionProvenanceStore reads what the server recorded about a stream's
// decisions, and writes a verdict given elsewhere by when it was given.
type DecisionProvenanceStore interface {
	DecisionProvenance(ctx context.Context, projectID, stream string) (map[DecisionKey]DecisionProvenance, error)
	// CarryDecisions records each carried verdict unless the stream's own
	// record of the unit stands against it (Verdict.Replaces), and stamps a
	// carried verdict with the time it was given. It compares and writes as one
	// step. It returns how many records changed, and the units whose own record
	// stands.
	CarryDecisions(ctx context.Context, projectID, stream string, carried []CarriedDecision) (int, []DecisionKey, error)
}
