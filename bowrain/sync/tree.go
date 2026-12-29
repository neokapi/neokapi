package sync

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"sort"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/venue"
)

// TreeReads are the reads a tree is made from. A content store has them, and so
// does one state of it (platstore.StreamTreeReads). The missing translations and
// the verdicts are optional capabilities of either.
type TreeReads interface {
	ListItems(ctx context.Context, projectID, stream string) ([]*platstore.Item, error)
	ListBlockHashes(ctx context.Context, projectID, stream string) ([]platstore.BlockHashRow, error)
}

// TreeReader makes trees from what it reads.
type TreeReader struct{ reads TreeReads }

// NewTreeReader returns a TreeReader over reads.
func NewTreeReader(reads TreeReads) TreeReader { return TreeReader{reads} }

func (d *DiffEngine) trees() TreeReader { return TreeReader{d.contentStore} }

// LoadTree is TreeReader.LoadTree over the engine's store.
func (d *DiffEngine) LoadTree(ctx context.Context, projectID, stream string, scope venue.Scope) (venue.Tree, error) {
	return d.trees().LoadTree(ctx, projectID, stream, scope)
}

// MarkDecided is TreeReader.MarkDecided over the engine's store.
func (d *DiffEngine) MarkDecided(ctx context.Context, projectID string, tree venue.Tree, streams ...string) error {
	return d.trees().MarkDecided(ctx, projectID, tree, streams...)
}

// MarkLacking is TreeReader.MarkLacking over the engine's store.
func (d *DiffEngine) MarkLacking(ctx context.Context, projectID, stream string, tree venue.Tree, languages []string) (bool, error) {
	return d.trees().MarkLacking(ctx, projectID, stream, tree, languages)
}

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
func (r TreeReader) LoadTree(ctx context.Context, projectID, stream string, scope venue.Scope) (venue.Tree, error) {
	items, err := r.reads.ListItems(ctx, projectID, stream)
	if err != nil {
		return nil, err
	}
	byItem, err := blockHashesByItem(ctx, r.reads, projectID, stream)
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
func blockHashesByItem(ctx context.Context, reads TreeReads, projectID, stream string) (map[string][]platstore.BlockHashRow, error) {
	rows, err := reads.ListBlockHashes(ctx, projectID, stream)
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
	ti := venue.TreeItem{Path: itemName, Ordered: true}
	for _, r := range rows {
		if r.Gone {
			continue
		}
		if r.Position == 0 {
			ti.Ordered = false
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

// MarkDecided names the verdicts on the equal texts of each document in a tree
// (venue.TreeItem.Decided) from the ledgers of streams, where a later stream answers
// before an earlier one: an overlay's own verdict before main's beneath it.
func (r TreeReader) MarkDecided(ctx context.Context, projectID string, tree venue.Tree, streams ...string) error {
	type unit struct{ item, unit, variant string }
	verdicts := map[unit]platstore.UnitVerdict{}
	for _, stream := range streams {
		list, err := platstore.ListVerdicts(ctx, r.reads, projectID, stream)
		if err != nil {
			return err
		}
		for _, v := range list {
			verdicts[unit{v.ItemName, v.Unit, v.Variant}] = v
		}
	}
	byItem := map[string][]platstore.UnitVerdict{}
	for _, v := range verdicts {
		byItem[v.ItemName] = append(byItem[v.ItemName], v)
	}
	for name, list := range byItem {
		ti, ok := tree[name]
		if !ok {
			continue
		}
		slices.SortFunc(list, func(a, b platstore.UnitVerdict) int {
			return cmp.Or(cmp.Compare(a.Unit, b.Unit), cmp.Compare(a.Variant, b.Variant))
		})
		ti.Decided = decidedRepeats(ti, platstore.DecidedByUnit(list))
		tree[name] = ti
	}
	return nil
}

// decidedRepeats lists what decided says of each block whose text the document has
// under another key too. It is nil where it says nothing of any of them.
func decidedRepeats(ti venue.TreeItem, decided map[string]string) []string {
	key, repeats := make(map[string]string, len(ti.Keys)), map[string]bool{}
	for i, content := range ti.Content {
		if first, seen := key[content]; seen && first != ti.Keys[i] {
			repeats[content] = true
			continue
		}
		key[content] = ti.Keys[i]
	}
	var out []string
	for i, content := range ti.Content {
		said := decided[ti.Keys[i]]
		if said == "" || !repeats[content] {
			continue
		}
		if out == nil {
			out = make([]string, len(ti.Keys))
		}
		out[i] = said
	}
	return out
}

// maxLackingStretches bounds what a tree says about missing translations. A
// text that differs from both its neighbors takes a stretch of its own.
const maxLackingStretches = 20_000

// MarkLacking names in tree, for each of languages, the texts of stream that
// have no translation (venue.TreeItem.Lacks). It reports false where the store
// cannot say.
//
// Past maxLackingStretches, each further document answers with one stretch
// from its first such text to its last. That can name a text that has a
// translation, so whoever takes a translation in asks again.
func (r TreeReader) MarkLacking(ctx context.Context, projectID, stream string, tree venue.Tree, languages []string) (bool, error) {
	reader, ok := platstore.Capability[platstore.UntranslatedReader](r.reads)
	if !ok {
		return false, nil
	}
	list, err := reader.ListUntranslated(ctx, projectID, stream, languages)
	if err != nil {
		return false, err
	}
	lacks := map[string]map[string][]string{} // item → unit → languages
	for _, u := range list {
		if lacks[u.ItemName] == nil {
			lacks[u.ItemName] = map[string][]string{}
		}
		lacks[u.ItemName][u.Unit] = u.Languages
	}
	said := 0
	for _, path := range SortedPaths(tree) {
		units := lacks[path]
		if len(units) == 0 {
			continue
		}
		ti := tree[path]
		at := map[string][]int{}
		for i, key := range ti.Keys {
			for _, language := range units[key] {
				at[language] = append(at[language], i)
			}
		}
		for _, language := range slices.Sorted(maps.Keys(at)) {
			positions := at[language]
			stretches := venue.Stretches(positions)
			if said += len(stretches) / 2; said > maxLackingStretches {
				stretches = []int{positions[0], positions[len(positions)-1]}
			}
			if ti.Lacks == nil {
				ti.Lacks = map[string][]int{}
			}
			ti.Lacks[language] = stretches
		}
		tree[path] = ti
	}
	return true, nil
}

// TreeTag names everything a tree says: its content (TreeRootHash), the identity
// and the order of each document, what was decided on its texts and which
// translations it lacks.
func TreeTag(tree venue.Tree) string {
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	_ = enc.Encode(TreeRootHash(tree))
	for _, path := range SortedPaths(tree) {
		ti := tree[path]
		_ = enc.Encode([]any{path, ti.ID, ti.Ordered, ti.Keys, ti.Decided, ti.Lacks})
	}
	return hex.EncodeToString(hash.Sum(nil))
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
