package memory_test

import (
	"context"
	"testing"

	pgmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/require"
)

func TestImportSessionFailures(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		store, err := memory.NewSQLiteStore(":memory:")
		require.NoError(t, err)
		t.Cleanup(func() { _ = store.Close() })
		checkImportSessionFailures(t, store)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		store, err := pgmemory.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "workspace"))
		require.NoError(t, err)
		checkImportSessionFailures(t, store)
	})
}

func checkImportSessionFailures(t *testing.T, store memory.Store) {
	t.Helper()

	t.Run("lookup distinguishes cancellation from absence", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, found, err := store.GetImportSession(ctx, "missing")
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, found)
		_, found, err = store.FindImportSessionByHash(ctx, "missing")
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, found)
		_, found, err = store.GetImportSession(t.Context(), "missing")
		require.NoError(t, err)
		require.False(t, found)
	})

	t.Run("failed deletion preserves origin", func(t *testing.T) {
		ctx := t.Context()
		e := memory.Entry{
			ID: "entry", Origins: []memory.Origin{{Source: "import", SessionID: "missing"}},
			Variants: map[model.LocaleID][]model.Run{"en": {{Text: &model.TextRun{Text: "Hello"}}}},
		}
		require.NoError(t, store.Add(ctx, e))
		require.Error(t, store.DeleteImportSession(ctx, "missing"))
		got, found, err := store.GetEntry(ctx, e.ID)
		require.NoError(t, err)
		require.True(t, found)
		require.Len(t, got.Origins, 1)
		require.Equal(t, "missing", got.Origins[0].SessionID)
	})
}
