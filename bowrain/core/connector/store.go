package connector

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/core/store"
)

// StoreFetched stores what a connector fetched into a project's stream, one
// item per ContentItem (ItemName). Each item's row is stored and its blocks
// become the item's whole block set (store.ReplaceItem), as an editor upload
// and a push store a file. A block keeps its row, its translations and
// its decisions across fetches and uploads of the same item, and a block the
// fetched content no longer has is removed. A ContentItem with no blocks adds
// no item and empties an item stored from an earlier fetch.
//
// It names the items whose texts the fetch changed (store.Replaced), so a
// fetch of unchanged content names none. Each item stores in its own
// transaction: a failure returns the items changed before it beside the
// error, and the next fetch stores the rest. That fetch finds the earlier
// items unchanged, so the caller acts on the names in both cases.
//
// A fetch stores translations under a fetch's import rules (store.ImportGate),
// as nobody's work. The caller may put a gate on ctx to read what the fetch
// did not take; without one, ReplaceItem applies the same rules.
func StoreFetched(ctx context.Context, s store.ItemWriter, projectID, stream string, items []*ContentItem) (changed []string, err error) {
	for _, item := range items {
		name := ItemName(item)
		if name == "" {
			continue // nothing addressable
		}
		var replaced store.Replaced
		if len(item.Blocks) == 0 {
			replaced, err = store.ReplaceItemBlocks(ctx, s, projectID, stream, name, nil)
		} else {
			replaced, err = store.ReplaceItem(ctx, s, projectID, stream, &store.Item{
				Name:       name,
				Format:     item.Format,
				ItemType:   "file",
				Properties: map[string]string{},

				NamesBlocksByKey: item.NamesBlocksByKey,
			}, item.Blocks, nil)
		}
		if replaced.Changed {
			changed = append(changed, name)
		}
		if err != nil {
			return changed, fmt.Errorf("store fetched item %q: %w", name, err)
		}
	}
	return changed, nil
}

// ItemName is the store item name for a fetched ContentItem: the
// source-relative Path when the connector reports one (file, git, forge),
// else the item's Name, else its ID (a CMS connector addresses content by ID).
// A Path is unique, and delivery derives target paths from it.
func ItemName(item *ContentItem) string {
	if item == nil {
		return ""
	}
	if item.Path != "" {
		return item.Path
	}
	if item.Name != "" {
		return item.Name
	}
	return item.ID
}
