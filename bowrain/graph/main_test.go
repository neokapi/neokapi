package graph

import (
	"os"
	"testing"

	"github.com/neokapi/neokapi/bowrain/migrations"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/dataroot"
)

// The migrations run once for this binary, not once per test. Every
// database-backed test here starts from a fully migrated schema; the stores it
// constructs call their own Migrate, find it current, and return. See
// bowrain/testutil/pgtest.UseTemplate.
func TestMain(m *testing.M) {
	pgtest.UseTemplate(func(db *storage.PgDB) error { return migrations.Apply(db, nil) })
	code := m.Run()
	// A test that writes a recipe resolves this binary's own data root,
	// which goes with the binary.
	dataroot.RemoveTestDir()
	os.Exit(code)
}
