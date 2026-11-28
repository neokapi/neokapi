package migrations

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/storage"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

// TestMigrationLedgerRecord records every PostgreSQL ledger the registry
// holds for `make migration-ledger`, which runs only this test in each
// package that owns a list. Recording needs no database. In an ordinary run
// it checks that the committed ledger lists every migration of them.
func TestMigrationLedgerRecord(t *testing.T) {
	for _, s := range All() {
		corestorage.RecordOrCheckLedger(t, "bowrain", s.Table, s.Migrations, storage.ShippedLedgers())
	}
}
