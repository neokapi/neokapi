package sync

import (
	"os"
	"testing"

	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
)

// TestMain removes the SQLite template sqlitetest migrates once for this
// binary.
func TestMain(m *testing.M) {
	code := m.Run()
	sqlitetest.Cleanup()
	os.Exit(code)
}
