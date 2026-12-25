package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/venue"
)

// ItemBlockReplacer is the part of a ContentStore that ReplaceItemBlocks reads
// and writes through. ContentStore and the event-emitting decorator satisfy
// it.
type ItemBlockReplacer interface {
	GetItem(ctx context.Context, projectID, stream, itemName string) (*Item, error)
	GetBlocks(ctx context.Context, query BlockQuery) ([]*venue.StoredBlock, error)
	StoreBlocksForItem(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block) error
	PruneItemBlocks(ctx context.Context, projectID, stream, itemName string, keep []string) (int, error)
}

// ItemBlockReplaceStore is the optional capability of replacing an item's
// block set in one transaction, under the stream's shared write lock, so a
// push to the stream lands entirely before the replacement reads the item or
// entirely after it commits. ReplaceItemBlocks uses it when the store has it.
type ItemBlockReplaceStore interface {
	ReplaceItemBlocks(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block) (Replaced, error)
}

// Replaced is what a replacement of an item's block set did to the item.
type Replaced struct {
	// Removed counts the stored blocks the fresh read no longer has.
	Removed int
	// Changed reports that the item's texts to translate are not the ones it
	// held before: the fresh read adds one, changes one, its inline codes
	// included (TextsChanged), or no longer has a block. A read of an
	// unchanged file leaves it false, so the item needs no work.
	Changed bool
}

// ReplaceItemBlocks makes blocks, a fresh read of one item's file, the item's
// whole block set, and reports what that changed. The item row must exist
// before the call when blocks is not empty.
//
// Each block is first given the durable key a push would give it
// (ResolveItemBlockKeys), resolved against the item's stored rows. A block
// that matches a row updates that row in place: the row keeps its id, its
// translations, its annotations, the marks recorded on it (KeepRecordedMarks)
// and the decisions about it. A block that matches nothing adds a row. A row no
// block matched is removed with everything scoped to it. An empty blocks slice
// removes every block of the item.
func ReplaceItemBlocks(ctx context.Context, bs ItemBlockReplacer, projectID, stream, itemName string, blocks []*model.Block) (Replaced, error) {
	if itemName == "" {
		return Replaced{}, errors.New("replace item blocks: no item name")
	}
	if rs, ok := bs.(ItemBlockReplaceStore); ok {
		return rs.ReplaceItemBlocks(ctx, projectID, stream, itemName, blocks)
	}
	return ReplaceItemBlocksInSteps(ctx, bs, projectID, stream, itemName, blocks)
}

// ReplaceItemBlocksInSteps is ReplaceItemBlocks for a store without
// ItemBlockReplaceStore: a read, a store and a prune, each in its own
// transaction. The store runs before the prune, so a failure between the two
// leaves surplus rows for the next read to remove. A write to the item between
// the read and the prune can be removed by the prune.
//
// It stores under the import rules (ImportGate) the context carries, or a
// fetch's when it carries none. A failure after the store has committed
// answers what was stored beside the error.
func ReplaceItemBlocksInSteps(ctx context.Context, bs ItemBlockReplacer, projectID, stream, itemName string, blocks []*model.Block) (Replaced, error) {
	var out Replaced
	if itemName == "" {
		return out, errors.New("replace item blocks: no item name")
	}
	ctx, gate := Governed(ctx)
	changed := false
	if len(blocks) > 0 {
		item, err := bs.GetItem(ctx, projectID, stream, itemName)
		if err != nil {
			return out, fmt.Errorf("read item %q: %w", itemName, err)
		}
		rows, err := bs.GetBlocks(ctx, BlockQuery{ProjectID: projectID, Stream: stream, ItemName: itemName})
		if err != nil {
			return out, fmt.Errorf("read the blocks of %q: %w", itemName, err)
		}
		priors := make([]reconcile.Prior, 0, len(rows))
		for _, sb := range rows {
			if sb == nil || sb.Block == nil {
				continue
			}
			priors = append(priors, ItemBlockPrior(item.ID, sb.SourceID, sb.Block.ID, sb.ContentHash, sb.ContextHash))
		}
		ResolveItemBlockKeys(item.ID, itemName, false, blocks, priors)
		held := HeldByUnit(rows)
		changed = TextsChanged(held, blocks)
		gate.Govern(itemName, blocks, held)
		KeepRecordedMarks(rows, blocks)
	}
	keep := ItemBlockKeys(itemName, blocks)
	if len(blocks) > 0 {
		if err := bs.StoreBlocksForItem(ctx, projectID, stream, itemName, blocks); err != nil {
			return out, fmt.Errorf("store blocks for %q: %w", itemName, err)
		}
	}
	out.Changed = changed
	n, err := bs.PruneItemBlocks(ctx, projectID, stream, itemName, keep)
	if err != nil {
		return out, fmt.Errorf("remove the blocks %q no longer has: %w", itemName, err)
	}
	out.Removed, out.Changed = n, changed || n > 0
	// A fresh read is the whole file in order, so it places every block, as a
	// push places the blocks it declares.
	if orderer, ok := bs.(BlockOrderSetter); ok && len(blocks) > 0 {
		if err := orderer.SetBlockOrder(ctx, projectID, stream, itemName, DocumentOrderKeys(blocks)); err != nil {
			return out, fmt.Errorf("record the order of %q: %w", itemName, err)
		}
	}
	return out, nil
}

// TextsChanged reports whether blocks, a fresh read of an item with its keys
// resolved (ResolveItemBlockKeys), hold a text to translate that held, the
// item's stored blocks by key (HeldByUnit), does not hold as it is: a new
// one, or one whose source differs in its wording or its inline codes. Take it
// before the read is stored.
func TextsChanged(held map[string]*model.Block, blocks []*model.Block) bool {
	for _, b := range blocks {
		if b == nil || !b.Translatable {
			continue
		}
		have := held[convergence.BlockKey(b)]
		if have == nil || !have.Translatable || textRevision(have) != textRevision(b) {
			return true
		}
	}
	return false
}

// textRevision is the revision of b's source runs under no language, so two
// blocks of one item compare whatever language each read declared.
func textRevision(b *model.Block) string {
	return model.RunsRevision(model.Variant(""), b.SourceRuns())
}

// ItemBlockPrior is one stored row of an item as a reconcile prior, in the
// shape the venue's tree serves it to a pushing producer
// (venue.Tree.Priors): keyed by the row's source id, or by its row id for a
// row stored without one, and scoped to the item's id.
func ItemBlockPrior(itemID, sourceID, rowID, contentHash, contextHash string) reconcile.Prior {
	key := sourceID
	if key == "" {
		key = rowID
	}
	return reconcile.Prior{Key: key, Scope: itemID, ContentHash: contentHash, ContextHash: contextHash}
}

// PlacePriors completes the priors of one item, given in the order the item
// reads: the place of each, when placed says that a push or an upload recorded
// the order of all of them, and the verdicts on each. With both, equal texts of
// the item keep their own keys (reconcile.Document.Resolve).
func PlacePriors(priors []reconcile.Prior, placed bool, verdicts []UnitVerdict) {
	decided := DecidedByUnit(verdicts)
	for i := range priors {
		if placed {
			priors[i].Place = i + 1
		}
		priors[i].Decided = decided[priors[i].Key]
	}
}

// DecidedByUnit names what was decided on each unit of one item, in a form that
// is equal for units with the same verdicts (reconcile.Prior.Decided). verdicts
// are in the order a VerdictReader lists them.
func DecidedByUnit(verdicts []UnitVerdict) map[string]string {
	of := map[string][]string{}
	for _, v := range verdicts {
		of[v.Unit] = append(of[v.Unit], v.Variant, v.ReviewState)
	}
	out := make(map[string]string, len(of))
	for unit, said := range of {
		text, _ := json.Marshal(said)
		out[unit] = string(text)
	}
	return out
}

// ResolveItemBlockKeys sets each block's Key to the durable key a push
// resolves for it (host.ResolveIdentity): the key of the prior it matches, or
// a key minted from the item's name when it matches none. Priors match in the
// item's scope, its id. The mint reads the name, so the same file stored in
// two streams, such as a pull request's overlay and main, mints the same keys
// (reconcile.Blocks). A read that sets no key is otherwise keyed by its reader
// names, which never match the rows a push stored. keyed says that the names are
// keys of the file (Item.NamesBlocksByKey).
func ResolveItemBlockKeys(itemID, itemName string, keyed bool, blocks []*model.Block, priors []reconcile.Prior) {
	for _, r := range (reconcile.Document{Path: itemName, Blocks: blocks, Keyed: keyed}).Resolve(itemID, priors) {
		if r.Block != nil {
			r.Block.Key = r.Key
		}
	}
}

// ItemBlockKeys is the key set a push declares for an item that reads to
// blocks (venue.ItemBlockKeys). Take it before the blocks are stored: storing
// rewrites each block's ID to its row id.
func ItemBlockKeys(itemName string, blocks []*model.Block) []string {
	return venue.ItemBlockKeys(map[string][]*model.Block{itemName: blocks})[itemName]
}

// DocumentOrderKeys is the durable key of each of blocks in the order they
// are given, each once: a fresh read's keys in the order its file reads, as
// SetBlockOrder takes them. ItemBlockKeys gives the same keys as a sorted set.
func DocumentOrderKeys(blocks []*model.Block) []string {
	keys := make([]string, 0, len(blocks))
	seen := make(map[string]bool, len(blocks))
	for _, b := range blocks {
		if b == nil {
			continue
		}
		if key := convergence.BlockKey(b); key != "" && !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	return keys
}

// BlockOrderSetter is the optional capability of recording an item's
// document order (BlockStore.SetBlockOrder). ReplaceItemBlocksInSteps uses it
// when the store has it.
type BlockOrderSetter interface {
	SetBlockOrder(ctx context.Context, projectID, stream, itemName string, keys []string) error
}

// ItemWriter is the part of a ContentStore that ReplaceItem and StoreReadItem
// write through.
type ItemWriter interface {
	ItemBlockReplacer
	StoreItem(ctx context.Context, projectID, stream string, item *Item) error
}

// ItemReplaceStore is the optional capability of storing an item row and
// replacing its block set in one transaction, under the stream's shared write
// lock, with one item write. ReplaceItem uses it when the store has it.
type ItemReplaceStore interface {
	ReplaceItem(ctx context.Context, projectID, stream string, item *Item, blocks []*model.Block, render func() string) (Replaced, error)
}

// ReplaceItem stores item and makes blocks, a fresh read of the item's file,
// its whole block set (ReplaceItemBlocks), and reports what that changed. A
// non-nil render is called once the blocks' keys are resolved, and its result
// is stored as the item's preview and set on item.PreviewHTML. A preview
// rendered then marks each block by the key its row is stored under as source
// id.
func ReplaceItem(ctx context.Context, w ItemWriter, projectID, stream string, item *Item, blocks []*model.Block, render func() string) (Replaced, error) {
	if item == nil || item.Name == "" {
		return Replaced{}, errors.New("replace item: no item name")
	}
	if rs, ok := w.(ItemReplaceStore); ok {
		return rs.ReplaceItem(ctx, projectID, stream, item, blocks, render)
	}
	return ReplaceItemInSteps(ctx, w, projectID, stream, item, blocks, render)
}

// ReplaceItemInSteps is ReplaceItem for a store without ItemReplaceStore. It
// writes the item row, replaces the blocks, and writes the row again with the
// preview when render is not nil, each in its own transaction. A failure after
// the blocks are stored answers what was stored beside the error.
func ReplaceItemInSteps(ctx context.Context, w ItemWriter, projectID, stream string, item *Item, blocks []*model.Block, render func() string) (Replaced, error) {
	if item == nil || item.Name == "" {
		return Replaced{}, errors.New("replace item: no item name")
	}
	// The item row comes first: ReplaceItemBlocks scopes the keys it
	// resolves to the item's id.
	if err := w.StoreItem(ctx, projectID, stream, item); err != nil {
		return Replaced{}, fmt.Errorf("store item %q: %w", item.Name, err)
	}
	out, err := ReplaceItemBlocks(ctx, w, projectID, stream, item.Name, blocks)
	if err != nil {
		return out, err
	}
	if render == nil {
		return out, nil
	}
	item.PreviewHTML = render()
	if err := w.StoreItem(ctx, projectID, stream, item); err != nil {
		return out, fmt.Errorf("store the preview of %q: %w", item.Name, err)
	}
	return out, nil
}

// StoreReadItem stores item with read, a parse of the item's file, as its
// whole block set and its preview, and reports what that changed
// (ReplaceItem).
func StoreReadItem(ctx context.Context, w ItemWriter, projectID, stream string, item *Item, read *editor.ParseResult) (Replaced, error) {
	return ReplaceItem(ctx, w, projectID, stream, item, read.Blocks, read.PreviewHTML)
}

// BlockListPreview is the preview of an item that has no stored preview and
// no block index: a listing of its stored translatable blocks
// (editor.BuildGenericPreview). Each block is marked by its source id, the
// key a surface names it by, or by its row id when it has none.
func BlockListPreview(blocks []*venue.StoredBlock) string {
	parts := make([]*model.Part, 0, len(blocks))
	for _, sb := range blocks {
		if sb == nil || sb.Block == nil || !sb.Block.Translatable {
			continue
		}
		b := sb.Block
		if sb.SourceID != "" {
			marked := *b
			marked.ID = sb.SourceID
			b = &marked
		}
		parts = append(parts, &model.Part{Type: model.PartBlock, Resource: b})
	}
	return editor.BuildGenericPreview(parts)
}
