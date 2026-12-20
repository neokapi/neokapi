package sync

import (
	"context"
	"sort"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// LoadTree is the stream's whole content, reduced to hashes: per item, its
// durable block keys, the content hash of each block, and the transfer hash of
// each block, in document order.
//
// It exists so a producer can stop asking. The block-level negotiation it
// replaces ran once per item, sequentially, before any content moved. A few
// hundred files were a few hundred round trips, and a first push, having no
// cache, paid that for every item it held. One read answers the same question
// for the whole stream, and the answer is cacheable because it is exactly what
// the stream's ref names.
//
// The item's stored id rides along as the key: identity is the venue's to
// assign, and a producer's declaration is compared against these units to
// decide what was renamed.
func (d *DiffEngine) LoadTree(ctx context.Context, projectID, stream string, scope venue.Scope) (venue.Tree, error) {
	items, err := d.contentStore.ListItems(ctx, projectID, stream)
	if err != nil {
		return nil, err
	}
	byItem, err := d.blockHashesByItem(ctx, projectID, stream)
	if err != nil {
		return nil, err
	}

	tree := make(venue.Tree, len(items))
	for _, item := range items {
		if item == nil || item.Name == "" {
			continue
		}
		// An empty scope is not a filter. A producer that declares no scope is
		// making no claim about what is missing, and answering it with a subset
		// would have it compute a diff against a tree that is not the venue's.
		if len(scope) > 0 && !scope.Covers(item.Name) {
			continue
		}
		ti := treeItem(item.Name, byItem[item.Name])
		// An item holding no blocks is not content. Two things mint one: a
		// decision naming a file the venue holds no content for, and a removal
		// that leaves the item row standing to anchor the decisions it holds.
		// Serving either reads to a producer, and to the identity plan, as a
		// file the declaration dropped, and the plan would remove it and the
		// decisions with it.
		if len(ti.Keys) == 0 {
			continue
		}
		ti.ID = item.ID
		tree[item.Name] = ti
	}
	return tree, nil
}

// blockHashesByItem reads the stream's hash columns in one query and groups
// them by item, each item's rows in the order the store reads that item. The
// tree and the item hashes need nothing else from a block, so no block is
// decoded and the read costs one query whatever the item count.
func (d *DiffEngine) blockHashesByItem(ctx context.Context, projectID, stream string) (map[string][]platstore.BlockHashRow, error) {
	rows, err := d.contentStore.ListBlockHashes(ctx, projectID, stream)
	if err != nil {
		return nil, err
	}
	byItem := make(map[string][]platstore.BlockHashRow)
	for _, r := range rows {
		byItem[r.ItemName] = append(byItem[r.ItemName], r)
	}
	return byItem, nil
}

// treeItem reduces one item's hash rows to its tree entry.
func treeItem(itemName string, rows []platstore.BlockHashRow) venue.TreeItem {
	ti := venue.TreeItem{Path: itemName}
	for _, r := range rows {
		// The durable key, matching what a producer computes and what a prune
		// is expressed in.
		ti.Keys = append(ti.Keys, r.Key())
		ti.Content = append(ti.Content, r.ContentHash)
		ti.Context = append(ti.Context, r.ContextHash)
		ti.Record = append(ti.Record, model.ComputeRecordHash(r.ContentHash, r.ContextHash, r.SourceRevision, r.Translatable))
	}
	return ti
}

// TreeRootHash folds a tree to one value, so a producer holding a warm mirror
// can ask whether anything moved without reading the whole thing back.
func TreeRootHash(tree venue.Tree) string {
	itemHashes := make(map[string]string, len(tree))
	for path, ti := range tree {
		byKey := make(map[string]string, len(ti.Keys))
		for i, k := range ti.Keys {
			if i < len(ti.Record) {
				byKey[k] = ti.Record[i]
			}
		}
		itemHashes[path] = venue.ComputeItemHash(byKey)
	}
	return venue.ComputeRootHash(itemHashes)
}

// SortedPaths is the tree's paths in a stable order, so a response body is
// byte-identical for identical content and an ETag means what it says.
func SortedPaths(tree venue.Tree) []string {
	paths := make([]string, 0, len(tree))
	for p := range tree {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}
