package store

import (
	"context"
	"time"
)

// An ItemCheckTally is what a project-wide check counted in one item: the
// findings the checks at the source locale report on its blocks, and how
// many of them carry a fix.
type ItemCheckTally struct {
	ProjectID string
	Stream    string
	ItemID    string
	Findings  int
	Fixable   int
	// Rules counts the findings by the rule that raised them, the most
	// findings first, at most RuleTallyLimit rules.
	Rules []RuleTally
	// OverLimit counts the blocks whose source runs past a length limit: a
	// hard limit or the surface's guidance at the item's point. Nil for a
	// tally recorded before the count was kept, which does not say.
	OverLimit *int
	// Basis names the texts and the rules the tally was counted under
	// (jobs.ProjectCheck). An item whose basis is another one now has changed
	// since. Empty for a tally that does not say.
	Basis     string
	CheckedAt time.Time
}

// ItemCheckTallyStore holds the tallies of a project's last project-wide
// check.
type ItemCheckTallyStore interface {
	// PutItemCheckTally records one item's tally, replacing the tally the
	// item held.
	PutItemCheckTally(ctx context.Context, t ItemCheckTally) error
	// ListItemCheckTallies returns every tally a stream of a project holds,
	// ordered by item id.
	ListItemCheckTallies(ctx context.Context, projectID, stream string) ([]ItemCheckTally, error)
	// DeleteItemCheckTally removes one item's tally; an item with none is
	// left as it is.
	DeleteItemCheckTally(ctx context.Context, projectID, stream, itemID string) error
}

// ItemSourceDigester names what the items of a project's main stream say.
type ItemSourceDigester interface {
	// ItemSourceDigests returns, by item name, a digest of the item's
	// translatable blocks and of the facts a check at the source language reads
	// beside their text. It is another one once a block is written with another
	// source, added or removed. An item with no translatable block has none.
	ItemSourceDigests(ctx context.Context, projectID string) (map[string]string, error)
}

// ItemCheckTallies finds the tally store behind a content store, looking
// through any decorator that names what it wraps, as ContextObjects does.
func ItemCheckTallies(cs ContentStore) (ItemCheckTallyStore, bool) {
	return Capability[ItemCheckTallyStore](cs)
}
