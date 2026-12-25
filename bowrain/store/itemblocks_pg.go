package store

import (
	"context"
	"errors"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/venue"
)

var _ platstore.ItemBlockReplaceStore = (*PostgresStore)(nil)

// ReplaceItemBlocks makes blocks one item's whole block set. See
// platstore.ReplaceItemBlocks for what it does to each row.
//
// The read of the item's rows, the keys resolved against them, the store and
// the prune share one transaction under the stream's shared write lock. A push
// takes that lock exclusively, so it commits before the read here or waits
// until this commits, and the prune never removes a row the push wrote.
func (s *PostgresStore) ReplaceItemBlocks(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block) (platstore.Replaced, error) {
	none := platstore.Replaced{}
	if itemName == "" {
		return none, errors.New("replace item blocks: no item name")
	}
	stream = storeutil.DefaultStream(stream)
	ctx, lapses := s.collectLapses(ctx)

	tx, err := beginStreamWrite(ctx, s.db, projectID, stream, false)
	if err != nil {
		return none, err
	}
	defer func() { _ = tx.Rollback() }()

	replaced, err := replaceItemBlocksTx(ctx, tx, projectID, stream, itemName, false, blocks)
	if err != nil {
		return none, err
	}
	if err := tx.Commit(); err != nil {
		return none, fmt.Errorf("commit block replacement for item %q: %w", itemName, err)
	}
	s.reportLapses(ctx, lapses)
	return replaced, nil
}

var _ platstore.ItemReplaceStore = (*PostgresStore)(nil)

// ReplaceItem stores item and makes blocks its whole block set. See
// platstore.ReplaceItem.
//
// The item row, the block replacement and the preview share one transaction
// under the stream's shared write lock, as in ReplaceItemBlocks. The preview
// is rendered after the keys are resolved and written by an update of the
// row, so no reader sees the row without its preview.
func (s *PostgresStore) ReplaceItem(ctx context.Context, projectID, stream string, item *platstore.Item, blocks []*model.Block, render func() string) (platstore.Replaced, error) {
	none := platstore.Replaced{}
	if item == nil || item.Name == "" {
		return none, errors.New("replace item: no item name")
	}
	stream = storeutil.DefaultStream(stream)
	ctx, lapses := s.collectLapses(ctx)

	tx, err := beginStreamWrite(ctx, s.db, projectID, stream, false)
	if err != nil {
		return none, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := storeItemTx(ctx, tx, projectID, stream, item); err != nil {
		return none, err
	}
	replaced, err := replaceItemBlocksTx(ctx, tx, projectID, stream, item.Name, item.NamesBlocksByKey, blocks)
	if err != nil {
		return none, err
	}
	if render != nil {
		item.PreviewHTML = render()
		if _, err := tx.ExecContext(ctx,
			`UPDATE items SET preview_html=$1 WHERE project_id=$2 AND stream=$3 AND name=$4`,
			item.PreviewHTML, projectID, stream, item.Name); err != nil {
			return none, fmt.Errorf("store the preview of %q: %w", item.Name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return none, fmt.Errorf("commit item replacement for %q: %w", item.Name, err)
	}
	s.reportLapses(ctx, lapses)
	return replaced, nil
}

// replaceItemBlocksTx resolves blocks' keys against the item's rows, stores
// them and prunes the rows none matched, on the caller's transaction. The
// rows it reads for that say whether a text changed (platstore.TextsChanged).
// keyed is platstore.Item.NamesBlocksByKey.
//
// It stores under the import rules (platstore.ImportGate) the context
// carries, or a fetch's when it carries none.
func replaceItemBlocksTx(ctx context.Context, tx Runner, projectID, stream, itemName string, keyed bool, blocks []*model.Block) (platstore.Replaced, error) {
	none := platstore.Replaced{}
	ctx, gate := platstore.Governed(ctx)
	changed := false
	if len(blocks) > 0 {
		itemID, err := resolveItemIDPg(ctx, tx, projectID, stream, itemName)
		if err != nil {
			return none, err
		}
		priors, err := itemBlockPriorsPg(ctx, tx, projectID, stream, itemName, itemID)
		if err != nil {
			return none, err
		}
		platstore.ResolveItemBlockKeys(itemID, itemName, keyed, blocks, priors)
		rows, err := getBlocksOn(ctx, tx, platstore.BlockQuery{ProjectID: projectID, Stream: stream, ItemName: itemName})
		if err != nil {
			return none, fmt.Errorf("read the stored blocks of %q: %w", itemName, err)
		}
		held := platstore.HeldByUnit(rows)
		changed = platstore.TextsChanged(held, blocks)
		gate.Govern(itemName, blocks, held)
		platstore.KeepRecordedMarks(rows, blocks)
	}
	keep := platstore.ItemBlockKeys(itemName, blocks)
	if len(blocks) > 0 {
		if err := storeBlocksTx(ctx, tx, projectID, stream, itemName, blocks, nil); err != nil {
			return none, fmt.Errorf("store blocks for %q: %w", itemName, err)
		}
		// This server read the blocks, so the stream now holds what its content
		// model reads, and an older kapi would replace them with less.
		if err := raiseContentModel(ctx, tx, projectID, stream, venue.ContentModelEpoch); err != nil {
			return none, err
		}
	}
	n, err := pruneItemBlocksTx(ctx, tx, projectID, stream, itemName, keep)
	if err != nil {
		return none, fmt.Errorf("remove the blocks %q no longer has: %w", itemName, err)
	}
	// A fresh read is the whole file in order, so it places every block, as a
	// push places the blocks it declares.
	if err := setBlockOrderTx(ctx, tx, projectID, stream, itemName, platstore.DocumentOrderKeys(blocks)); err != nil {
		return none, err
	}
	return platstore.Replaced{Removed: n, Changed: changed || n > 0}, nil
}

// itemBlockPriorsPg reads one item's rows as the priors a push resolves
// against, in the order the item's blocks are read.
func itemBlockPriorsPg(ctx context.Context, tx Runner, projectID, stream, itemName, itemID string) ([]reconcile.Prior, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT id, COALESCE(source_id, ''), COALESCE(content_hash, ''), COALESCE(context_hash, ''), position FROM blocks
		 WHERE project_id=$1 AND stream=$2 AND item_name=$3
		 ORDER BY position, id`,
		projectID, stream, itemName)
	if err != nil {
		return nil, fmt.Errorf("load the blocks of %q: %w", itemName, err)
	}
	defer rows.Close()
	var priors []reconcile.Prior
	placed := true
	for rows.Next() {
		var id, sourceID, contentHash, contextHash string
		var position int
		if err := rows.Scan(&id, &sourceID, &contentHash, &contextHash, &position); err != nil {
			return nil, fmt.Errorf("scan a block of %q: %w", itemName, err)
		}
		placed = placed && position > 0
		priors = append(priors, platstore.ItemBlockPrior(itemID, sourceID, id, contentHash, contextHash))
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("the blocks of %q: %w", itemName, err)
	}
	verdicts, err := listVerdicts(ctx, tx, projectID, stream, itemName)
	if err != nil {
		return nil, err
	}
	platstore.PlacePriors(priors, placed, verdicts)
	return priors, nil
}
