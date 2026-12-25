package sqlitestore

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
)

// A block is indexed by the document it was read from, the unit key a decision
// names it by and its source revisions, beside its payload.
func TestBlocksAreIndexedByUnit(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	ctx := t.Context()

	keyed := placed("k1", "app/en.json", 0, "")
	keyed.ID = "tu1"
	plain := placed("p1", "docs/a.md", 1, "paragraph")
	plain.ID = "tu2"

	sess, err := store.Begin(ctx)
	require.NoError(t, err)
	ip, ok := sess.(blockstore.IndexedPutter)
	require.True(t, ok, "the block cache takes the facts a block is indexed by")
	require.NoError(t, ip.PutIndexedBlock("App", keyed, blockstore.BlockIndex{
		Unit: "alerts.acknowledge", SourceRevisions: []string{"r-filed", "r-bare"}, SourceHash: "h1",
	}))
	require.NoError(t, sess.PutBlock("Docs", plain))
	require.NoError(t, sess.Commit())

	var units []blockstore.UnitBlock
	require.NoError(t, store.(blockstore.UnitLister).BlockUnits(ctx, func(u blockstore.UnitBlock) error {
		units = append(units, u)
		return nil
	}))
	assert.Equal(t, []blockstore.UnitBlock{
		{Document: "app/en.json", Unit: "alerts.acknowledge", Hash: "k1", ID: "tu1"},
		{Document: "docs/a.md", Unit: "tu2", Hash: "p1", ID: "tu2"},
	}, units, "a block written without its facts is indexed by its id")

	listed, _, err := store.(blockstore.Catalog).ListBlocks(ctx, blockstore.ListQuery{Hashes: []string{"k1"}, Limit: 1})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, "alerts.acknowledge", listed[0].UnitOf(), "a catalog page carries the unit key")

	var revs [4]string
	var hash string
	require.NoError(t, store.(*cacheStore).db.QueryRowContext(ctx,
		`SELECT source_rev_1, source_rev_2, source_rev_3, source_rev_4, source_hash FROM blocks WHERE hash = 'k1'`).
		Scan(&revs[0], &revs[1], &revs[2], &revs[3], &hash))
	assert.Equal(t, [4]string{"r-filed", "r-bare", "", ""}, revs)
	assert.Equal(t, "h1", hash)
}

// A row extracted before the cache had the columns keeps them empty until the
// next extraction. Every read that uses them falls back to the payload, so the
// row reads as it did before.
func TestRowsFromBeforeTheUnitColumnsReadAsBefore(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	ctx := t.Context()

	old := placed("o1", "docs/old.md", 1, "paragraph")
	old.ID = "tu7"
	sess, err := store.Begin(ctx)
	require.NoError(t, err)
	require.NoError(t, sess.PutBlock("Docs", old))
	require.NoError(t, sess.Commit())
	// What migration 4 leaves on a row written by an earlier binary.
	_, err = store.(*cacheStore).db.ExecContext(ctx, `UPDATE blocks SET document = '', unit = ''`)
	require.NoError(t, err)

	var units []blockstore.UnitBlock
	require.NoError(t, store.(blockstore.UnitLister).BlockUnits(ctx, func(u blockstore.UnitBlock) error {
		units = append(units, u)
		return nil
	}))
	assert.Equal(t, []blockstore.UnitBlock{{Document: "docs/old.md", Unit: "tu7", Hash: "o1", ID: "tu7"}}, units)

	cat := store.(blockstore.Catalog)
	listed, total, err := cat.ListBlocks(ctx, blockstore.ListQuery{Document: "docs/old.md", Limit: 5})
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	require.Len(t, listed, 1)
	assert.Equal(t, "tu7", listed[0].UnitOf())
	counts, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByDocument})
	require.NoError(t, err)
	assert.Equal(t, []blockstore.BlockCount{{Collection: "Docs", Document: "docs/old.md", Blocks: 1, Translatable: 1}}, counts)
}

// The blocks that say the same are found by the hash of their source text, in
// the order of their documents.
func TestBlocksWithSource(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	ctx := t.Context()

	sess, err := store.Begin(ctx)
	require.NoError(t, err)
	ip, ok := sess.(blockstore.IndexedPutter)
	require.True(t, ok)
	for _, b := range []struct{ key, file, hash string }{
		{"k1", "docs/b.md", "same"}, {"k2", "docs/a.md", "same"}, {"k3", "docs/a.md", "other"}, {"k4", "docs/c.md", "third"},
	} {
		require.NoError(t, ip.PutIndexedBlock("Docs", placed(b.key, b.file, 1, "paragraph"), blockstore.BlockIndex{Unit: "unit-" + b.key, SourceHash: b.hash}))
	}
	require.NoError(t, sess.PutBlock("Docs", placed("k5", "docs/a.md", 2, "paragraph")))
	require.NoError(t, sess.Commit())

	finder, ok := store.(blockstore.SourceFinder)
	require.True(t, ok)
	find := func(hashes ...string) []string {
		found := []string{}
		require.NoError(t, finder.BlocksWithSource(ctx, hashes, func(b blockstore.Listed) error {
			found = append(found, b.Block.Properties.File+" "+b.UnitOf())
			return nil
		}))
		return found
	}
	assert.Equal(t, []string{"docs/a.md unit-k2", "docs/b.md unit-k1"}, find("same"))
	assert.Equal(t, []string{"docs/a.md unit-k2", "docs/b.md unit-k1", "docs/c.md unit-k4"}, find("third", "same", "nothing"))
	assert.Empty(t, find("nothing"))
	assert.Empty(t, find())

	stop := errors.New("enough")
	require.ErrorIs(t, finder.BlocksWithSource(ctx, []string{"same"}, func(blockstore.Listed) error { return stop }), stop)
}
