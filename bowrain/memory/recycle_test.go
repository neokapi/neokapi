package memory

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	fw "github.com/neokapi/neokapi/memory"
)

// A variant written before the cosmetic key existed gets one when the store
// opens.
func TestCosmeticKeyBackfill(t *testing.T) {
	db := pgtest.NewTestDB(t)
	tm, err := NewPostgresStoreFromDB(db, "ws-backfill")
	require.NoError(t, err)
	require.NoError(t, tm.Add(t.Context(), fw.Entry{
		ID: "e1", HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: "Get started."}}},
			"nb": {{Text: &model.TextRun{Text: "Kom i gang."}}},
		},
	}))
	_, err = db.ExecContext(t.Context(), "UPDATE tm_variants SET cosmetic_key = NULL WHERE workspace_id = 'ws-backfill'")
	require.NoError(t, err)

	_, err = NewPostgresStoreFromDB(db, "ws-backfill")
	require.NoError(t, err)
	var key string
	require.NoError(t, db.QueryRowContext(t.Context(),
		"SELECT cosmetic_key FROM tm_variants WHERE workspace_id = 'ws-backfill' AND locale = 'en'").Scan(&key))
	assert.Equal(t, "get started", key)
}
