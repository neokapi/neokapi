package sqlitetest

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/core/model"
)

func TestMain(m *testing.M) {
	code := m.Run()
	Cleanup()
	os.Exit(code)
}

// Each store is a copy: what one test writes, another never reads.
func TestNewStore_EachStoreIsItsOwn(t *testing.T) {
	a := NewStore(t, "a.db")
	b := NewStore(t, "b.db")
	p := &platstore.Project{Name: "one", DefaultSourceLanguage: model.LocaleEnglish}
	require.NoError(t, a.CreateProject(t.Context(), p))

	got, err := a.ListProjects(t.Context())
	require.NoError(t, err)
	assert.Len(t, got, 1)
	got, err = b.ListProjects(t.Context())
	require.NoError(t, err)
	assert.Empty(t, got, "the second store starts from the template, not from the first")
}

// A copy holds the schema a store migrated from nothing holds.
func TestNewStore_MatchesAFreshMigration(t *testing.T) {
	copied := NewStore(t, "copied.db")
	fresh, err := sqlitestore.NewSQLiteStore(t.TempDir() + "/fresh.db")
	require.NoError(t, err)
	t.Cleanup(func() { _ = fresh.Close() })

	schema := func(cs *sqlitestore.SQLiteStore) []string {
		rows, err := cs.DB().QueryContext(t.Context(),
			`SELECT type || ' ' || name || ' ' || COALESCE(sql, '') FROM sqlite_master ORDER BY type, name`)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			out = append(out, s)
		}
		require.NoError(t, rows.Err())
		return out
	}
	ledger := func(cs *sqlitestore.SQLiteStore) []string {
		rows, err := cs.DB().QueryContext(t.Context(),
			`SELECT version || ' ' || description || ' ' || identity FROM schema_migrations ORDER BY version`)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			out = append(out, s)
		}
		require.NoError(t, rows.Err())
		return out
	}
	assert.Equal(t, schema(fresh), schema(copied))
	assert.Equal(t, ledger(fresh), ledger(copied))
	assert.NotEmpty(t, ledger(copied))
}
