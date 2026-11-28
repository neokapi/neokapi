package workspace

import (
	"testing"

	"github.com/neokapi/neokapi/core/storage"
)

// TestMigrationLedgerRecord records this package's migration lists for
// `make migration-ledger`, which runs only this test in each package that
// owns a list. In an ordinary run it checks that the committed ledger lists
// every migration of them.
func TestMigrationLedgerRecord(t *testing.T) {
	storage.RecordOrCheckLedger(t, "core", opsMigrationsTable, opsMigrations, storage.CoreShippedLedgers())
	storage.RecordOrCheckLedger(t, "core", importsMigrationsTable, importsMigrations, storage.CoreShippedLedgers())
	storage.RecordOrCheckLedger(t, "core", sessionsMigrationsTable, sessionsMigrations, storage.CoreShippedLedgers())
	storage.RecordOrCheckLedger(t, "core", rulesMigrationsTable, rulesMigrations, storage.CoreShippedLedgers())
	storage.RecordOrCheckLedger(t, "core", registryMigrationsTable, registryMigrations, storage.CoreShippedLedgers())
	storage.RecordOrCheckLedger(t, "core", syncMigrationsTable, syncMigrations, storage.CoreShippedLedgers())
}
