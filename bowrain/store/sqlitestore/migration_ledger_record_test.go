package sqlitestore

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/storage"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// TestMigrationLedgerRecord records the SQLite content store's migration list
// for `make migration-ledger`, which runs only this test in each package that
// owns a list. In an ordinary run it checks that the committed ledger lists
// every migration of it.
func TestMigrationLedgerRecord(t *testing.T) {
	corestorage.RecordOrCheckLedger(t, "bowrain", "schema_migrations", storeMigrations, storage.ShippedLedgers())
}
