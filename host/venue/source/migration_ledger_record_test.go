package source

import (
	"testing"

	"github.com/neokapi/neokapi/core/storage"
)

// TestMigrationLedgerRecord records this package's migration list for
// `make migration-ledger`, which runs only this test in each package that
// owns a list. In an ordinary run it checks that the committed ledger lists
// every migration of it.
func TestMigrationLedgerRecord(t *testing.T) {
	storage.RecordOrCheckLedger(t, "core", "kept_tree_migrations", keptTreeMigrations, storage.CoreShippedLedgers())
}
