package memory

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	fw "github.com/neokapi/neokapi/memory"
)

// A variant written before the cosmetic key existed, or under an older key
// version, gets a current key in the
// background after the store opens. Opening does not wait for it.
func TestCosmeticKeyBackfill(t *testing.T) {
	db := pgtest.NewTestDB(t)
	tm, err := NewPostgresStoreFromDB(db, storekeytest.Key(t, "ws-backfill"))
	require.NoError(t, err)
	<-tm.cosmeticFilled
	for i, text := range []string{"Get started.", "Save {{name}}"} {
		require.NoError(t, tm.Add(t.Context(), fw.Entry{
			ID: fmt.Sprintf("e%d", i), HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{
				"en": {{Text: &model.TextRun{Text: text}}},
				"nb": {{Text: &model.TextRun{Text: "nb " + text}}},
			},
		}))
	}
	// One row written before the column, one under an older key version.
	_, err = db.ExecContext(t.Context(), "UPDATE tm_variants SET cosmetic_key = CASE entry_id WHEN 'e0' THEN 'get started' END WHERE workspace_id = 'ws-backfill'")
	require.NoError(t, err)

	release := make(chan struct{})
	hold := func() { <-release }
	beforeCosmeticBackfill.Store(&hold)
	t.Cleanup(func() { beforeCosmeticBackfill.Store(nil) })

	reopened, err := NewPostgresStoreFromDB(db, storekeytest.Key(t, "ws-backfill"))
	require.NoError(t, err, "the store opens while the backfill is held")
	keys := func() []sql.NullString {
		rows, err := db.QueryContext(t.Context(),
			"SELECT cosmetic_key FROM tm_variants WHERE workspace_id = 'ws-backfill' AND locale = 'en' ORDER BY entry_id")
		require.NoError(t, err)
		defer rows.Close()
		var out []sql.NullString
		for rows.Next() {
			var k sql.NullString
			require.NoError(t, rows.Scan(&k))
			out = append(out, k)
		}
		require.NoError(t, rows.Err())
		return out
	}
	for _, k := range keys() {
		assert.NotContains(t, k.String, cosmeticKeyVersion, "nothing is filled before the backfill runs")
	}

	close(release)
	<-reopened.cosmeticFilled
	assert.Equal(t, []sql.NullString{{String: "1:get started", Valid: true}, {String: "1:save {{name}}", Valid: true}}, keys())
}

// An automatic-fill lookup (fw.ReuseOptions) on the store answers from the
// exact tiers and the indexed cosmetic key. It finds an exact and a cosmetic
// match and leaves a near miss, and it finds the cosmetic match among more
// trigram-similar near misses than a fuzzy candidate query returns.
func TestReuseLookupAnswersFromCosmeticKey(t *testing.T) {
	tm, err := NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws-reuse"))
	require.NoError(t, err)
	ctx := t.Context()
	add := func(id, en, nb string) {
		t.Helper()
		require.NoError(t, tm.Add(ctx, fw.Entry{
			ID:          id,
			HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{
				"en": {{Text: &model.TextRun{Text: en}}},
				"nb": {{Text: &model.TextRun{Text: nb}}},
			},
		}))
	}
	add("exact", "Save changes", "Lagre endringer")
	add("z-cosmetic", "Get started.", "Kom i gang")
	add("near", "Get started now", "Kom i gang nå")
	for i := range 250 {
		add(fmt.Sprintf("crowd-%03d", i), fmt.Sprintf("Get started %d", i), "Kom i gang")
	}

	answer := func(text string) []string {
		t.Helper()
		matches, err := tm.Lookup(ctx, model.NewBlock("b", text), "en", "nb", fw.ReuseOptions(""))
		require.NoError(t, err)
		var ids []string
		for _, m := range matches {
			ids = append(ids, m.Entry.ID)
		}
		return ids
	}
	assert.Equal(t, []string{"exact"}, answer("Save changes"))
	assert.Equal(t, []string{"z-cosmetic"}, answer("get started"))
	assert.Empty(t, answer("Save all changes"), "a changed word is not reused")
}
