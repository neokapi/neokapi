package store

import (
	"context"
	"time"
)

// A pull request's overlay is deleted when the pull request closes. When it
// merges, a reviewer's decision on a recycled translation is carried onto
// main if main holds the content already. Content the pull request added or
// changed reaches main only with main's next push, after the overlay is
// gone, so such a decision is held as a pending carry. Main takes it once
// it holds the same source with the same translation, through the same gate
// a carry at merge passes, and the record is deleted then. A record nothing
// takes is dropped after PendingCarryExpiry.

// PendingCarryExpiry is how long a pending carry waits for main to hold its
// content before it is dropped.
const PendingCarryExpiry = 14 * 24 * time.Hour

// PendingCarry is one held decision. It carries only what main's record is
// rebuilt from, and what the server recorded about the review action.
type PendingCarry struct {
	ProjectID string
	// Overlay names the overlay the decision was made in, for the log.
	Overlay  string
	ItemName string
	Unit     string
	Variant  string
	// Revision is the revision of the translation the decision blesses.
	Revision string
	// SourceRevision is the revision of the source the overlay held, so a
	// main that holds that source with another translation drops the record
	// rather than waiting for it.
	SourceRevision string
	ReviewState    string
	Status         string
	Note           string
	// ReviewedBy and ReviewedAt are the member whose review action wrote the
	// decision in the overlay, and when, as the server recorded them
	// (DecisionProvenance).
	ReviewedBy string
	ReviewedAt time.Time
	// HeldAt is when the record was held, or last moved with its file, by the
	// database's clock.
	HeldAt time.Time
}

// Key is the decision record the pending carry becomes on main.
func (p PendingCarry) Key() DecisionKey {
	return DecisionKey{Item: p.ItemName, Unit: p.Unit, Variant: p.Variant}
}

// PendingCarryStore keeps pending carries.
//
// A pass over a project's records claims them first (ClaimPendingCarries),
// so two passes, in one server or in two, never judge one record at once.
// It then settles the records main took or refused and releases the rest,
// each only as the row it claimed: a record held again since, by a newer
// review in another overlay, is a new row, and neither call touches it.
type PendingCarryStore interface {
	// HoldPendingCarries stores each record, replacing one held for the same
	// project, item, unit and variant, and stamps it with the time held. A
	// replaced record's claim goes with it.
	HoldPendingCarries(ctx context.Context, carries []PendingCarry) error
	// PendingCarries returns up to limit of a project's records, oldest
	// first, claimed or not.
	PendingCarries(ctx context.Context, projectID string, limit int) ([]PendingCarry, error)
	// ClaimPendingCarries claims up to limit of a project's unclaimed
	// records, oldest first, for lease, and returns them. A claim whose
	// lease ran out, as when a pass stopped midway, counts as unclaimed.
	ClaimPendingCarries(ctx context.Context, projectID string, limit int, lease time.Duration) ([]PendingCarry, error)
	// StandingPendingCarries returns which of the claimed records are still
	// the rows claimed. A record held again since, moved with its file, or
	// dropped for a later one is not.
	StandingPendingCarries(ctx context.Context, carries []PendingCarry) ([]PendingCarry, error)
	// SettlePendingCarries deletes each record that is still the row
	// claimed: the same key, held at the same time.
	SettlePendingCarries(ctx context.Context, carries []PendingCarry) error
	// ReleasePendingCarries ends the claim on each record that is still the
	// row claimed, so the next pass judges it again.
	ReleasePendingCarries(ctx context.Context, carries []PendingCarry) error
	// PendingCarryProjects returns up to limit projects that hold records.
	PendingCarryProjects(ctx context.Context, limit int) ([]string, error)
	// ExpirePendingCarries removes up to limit records held longer than
	// olderThan by the database's clock, oldest first, and returns them.
	ExpirePendingCarries(ctx context.Context, olderThan time.Duration, limit int) ([]PendingCarry, error)
}

// PendingCarries returns the store's PendingCarryStore, looking through the
// decorators that wrap it.
func PendingCarries(cs ContentStore) (PendingCarryStore, bool) {
	for cs != nil {
		if s, ok := cs.(PendingCarryStore); ok {
			return s, true
		}
		inner, ok := cs.(interface{ Unwrap() ContentStore })
		if !ok {
			return nil, false
		}
		cs = inner.Unwrap()
	}
	return nil, false
}
