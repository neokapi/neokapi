package projectdb

import (
	"testing"

	"github.com/neokapi/neokapi/core/storage"
)

// TestMigrationLedgerRecord records this package's migration lists for
// `make migration-ledger`, which runs only this test in each package that
// owns a list. In an ordinary run it checks that the committed ledger lists
// every migration of them.
func TestMigrationLedgerRecord(t *testing.T) {
	storage.RecordOrCheckLedger(t, "core", metaMigrationsTable, metaMigrations, storage.CoreShippedLedgers())
	storage.RecordOrCheckLedger(t, "core", settingsMigrationsTable, settingsMigrations, storage.CoreShippedLedgers())
	storage.RecordOrCheckLedger(t, "core", coordinatesMigrationsTable, coordinatesMigrations, storage.CoreShippedLedgers())
}
