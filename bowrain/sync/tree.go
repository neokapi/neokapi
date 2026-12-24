package sync

import (
	"context"
	"sort"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

// LoadTree is the stream's whole content, reduced to hashes: per item, its
// durable block keys, the content hash of each block, and the transfer hash of
// each block, in document order.
//
// One read tells a producer what to send for the whole stream, and it can cache
// the answer, because the answer is exactly what the stream's ref names.
//
// The item's stored id rides along as the key: identity is the venue's to
// assign, and a producer's declaration is compared against these units to
// decide what was renamed.
//
// A block whose source somebody changed on the server is listed twice under
// one key: as the stream stores it, then as its file last pushed it. A file
// that holds either text is recognised as that block and sends nothing for it.
// A block kept after its file dropped it is not listed, because no file is
// expected to hold it.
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
		// An item holding no blocks is not content. Two things mint one: a
		// decision naming a file the venue holds no content for, and a removal
		// that leaves the item row standing to anchor the decisions it holds.
		// Serving either reads to a producer, and to the identity plan, as a
		// file the declaration dropped, and the plan would remove it and the
		// decisions with it. An item whose blocks are all kept after its file
		// dropped them does hold content, so the plan still removes it with
		// its file.
		if len(byItem[item.Name]) == 0 {
			continue
		}
		ti := treeItem(item.Name, byItem[item.Name])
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

// treeItem reduces one item's hash rows to its tree entry: each block as it is
// stored and, where that differs, as its file last pushed it (LoadTree).
func treeItem(itemName string, rows []platstore.BlockHashRow) venue.TreeItem {
	ti := venue.TreeItem{Path: itemName}
	for _, r := range rows {
		if r.Gone {
			continue
		}
		versions := []platstore.BlockVersion{r.Stored()}
		if r.Pushed != nil && r.Pushed.SourceRevision != r.SourceRevision {
			versions = append(versions, *r.Pushed)
		}
		for _, v := range versions {
			// The durable key, matching what a producer computes and what a
			// prune is expressed in.
			ti.Keys = append(ti.Keys, r.Key())
			ti.Content = append(ti.Content, v.ContentHash)
			ti.Context = append(ti.Context, v.ContextHash)
			ti.Record = append(ti.Record, v.RecordHash())
		}
	}
	return ti
}

// TreeRootHash folds a tree to one value, so a producer holding a warm mirror
// can ask whether anything moved without reading the whole thing back. A key
// listed twice folds both of its records, in the order listed.
func TreeRootHash(tree venue.Tree) string {
	itemHashes := make(map[string]string, len(tree))
	for path, ti := range tree {
		byKey := make(map[string]string, len(ti.Keys))
		for i, k := range ti.Keys {
			if i < len(ti.Record) {
				byKey[k] += ti.Record[i]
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
