package store

import (
	"context"

	"github.com/neokapi/neokapi/core/passage"
)

// ItemNarrower is the optional capability that reads part of one item: the
// blocks a passage.Only keeps, and how many of the item's blocks stand how. A
// store without it reads the item whole.
type ItemNarrower interface {
	NarrowItem(ctx context.Context, q ItemNarrowing) (NarrowedItem, error)
}

// ItemNarrowing asks for part of an item.
type ItemNarrowing struct {
	ProjectID string
	Stream    string // empty is "main"
	ItemName  string
	// Locale names the translation shown, as BlockQuery.TargetLocale does.
	// Empty is the item's own text, which stands nowhere.
	Locale string
	Only   passage.Only
	// Gate is what a verdict of the item's checks was judged under, for it to
	// hold (ShipGateQuery.GateFor). Empty is none.
	Gate string
	// Block is the id of the block to read around, and empty to read from the
	// start of the item. Before and After are the most ids to name on either
	// side of it, of the blocks Only keeps.
	Block         string
	Before, After int
}

// NarrowedItem is what ItemNarrower answers, from one reading of the item.
type NarrowedItem struct {
	// Counts are over the item's blocks that say Only.Text.
	Counts passage.Counts
	// Before and After are ids in the order the item reads. Block is in
	// neither.
	Before, After []string
}
