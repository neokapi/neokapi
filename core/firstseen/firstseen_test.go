package firstseen_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/firstseen"
	"github.com/neokapi/neokapi/core/storage"
)

func open(t testing.TB, path string) (*firstseen.Store, *storage.DB) {
	t.Helper()
	db, err := storage.OpenWith(path, storage.ProjectOptions())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	s, err := firstseen.Open(db)
	require.NoError(t, err)
	return s, db
}

func TestPut_ReplacesThePairsOfAFile(t *testing.T) {
	s, _ := open(t, filepath.Join(t.TempDir(), "store.db"))
	ctx := t.Context()
	nb, de := firstseen.Key{Doc: "d1", Edition: "nb"}, firstseen.Key{Doc: "d1", Edition: "de"}
	first := []firstseen.Pair{{Block: "a", Source: "s1", Translation: "t1"}, {Block: "b", Source: "s2", Translation: "t2"}}
	require.NoError(t, s.Put(ctx, []firstseen.File{
		{Doc: "d1", Edition: "nb", Digest: "one", Pairs: first},
		{Doc: "d1", Edition: "de", Digest: "one", Changed: 1, Pairs: first[:1]},
	}))
	got, err := s.Pairs(ctx, nb)
	require.NoError(t, err)
	assert.Equal(t, first, got)

	require.NoError(t, s.Put(ctx, []firstseen.File{{Doc: "d1", Edition: "nb", Digest: "two"}}))
	got, err = s.Pairs(ctx, nb)
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = s.Pairs(ctx, de)
	require.NoError(t, err)
	assert.Equal(t, first[:1], got, "the other language keeps its own")

	readings, err := s.Readings(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[firstseen.Key]firstseen.Reading{
		nb: {Digest: "two"},
		de: {Digest: "one", Changed: 1, Holds: true},
	}, readings)
}

func TestStamp_KeepsThePairs(t *testing.T) {
	s, _ := open(t, filepath.Join(t.TempDir(), "store.db"))
	ctx := t.Context()
	key := firstseen.Key{Doc: "d1", Edition: "nb"}
	pairs := []firstseen.Pair{{Block: "a", Source: "s1", Translation: "t1"}}
	require.NoError(t, s.Put(ctx, []firstseen.File{{Doc: key.Doc, Edition: key.Edition, Digest: "one", Changed: 1, Pairs: pairs}}))
	other := firstseen.Key{Doc: "d2", Edition: "nb"}
	require.NoError(t, s.Stamp(ctx, map[firstseen.Key]string{key: "two", other: "new"}))
	got, err := s.Pairs(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, pairs, got)
	readings, err := s.Readings(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[firstseen.Key]firstseen.Reading{key: {Digest: "two", Changed: 1, Holds: true}, other: {Digest: "new"}}, readings)
}

func TestPairs_OfAnUnknownFile(t *testing.T) {
	s, _ := open(t, filepath.Join(t.TempDir(), "store.db"))
	got, err := s.Pairs(t.Context(), firstseen.Key{Doc: "d1", Edition: "nb"})
	require.NoError(t, err)
	assert.Empty(t, got)
}

// BenchmarkPut stores the first records of a project with 44,000 finished
// translations in 200 files, and reports the size of the store.
func BenchmarkPut(b *testing.B) {
	const files, blocks = 200, 220
	in := make([]firstseen.File, files)
	for f := range in {
		in[f] = firstseen.File{Doc: fmt.Sprintf("d-%016x", f), Edition: "nb", Digest: fmt.Sprintf("%064x", f)}
		for i := range blocks {
			in[f].Pairs = append(in[f].Pairs, firstseen.Pair{
				Block: fmt.Sprintf("section.%d.title", i), Source: fmt.Sprintf("%016x", f*blocks+i), Translation: fmt.Sprintf("r:%064x", f*blocks+i),
			})
		}
	}
	path := filepath.Join(b.TempDir(), "store.db")
	s, db := open(b, path)
	empty := size(b, db, path)
	for b.Loop() {
		require.NoError(b, s.Put(b.Context(), in))
	}
	b.ReportMetric(float64(size(b, db, path)-empty)/1e6, "MB")
}

func size(b *testing.B, db *storage.DB, path string) int64 {
	b.Helper()
	_, err := db.ExecContext(b.Context(), "PRAGMA wal_checkpoint(TRUNCATE)")
	require.NoError(b, err)
	info, err := os.Stat(path)
	require.NoError(b, err)
	return info.Size()
}
