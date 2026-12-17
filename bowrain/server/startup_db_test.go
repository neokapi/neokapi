package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A server whose configured database it cannot open or migrate refuses to
// start. Started without its stores, it would pass the liveness check and
// replace a working task with one that fails every request; refused, the
// deploy keeps the previous task and the next start tries again.
func TestNewServer_RefusesADatabaseItCannotOpen(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DataDir = t.TempDir()
	// Nothing listens on port 1.
	cfg.DatabaseURL = "postgres://bowrain:bowrain@127.0.0.1:1/none?sslmode=disable&connect_timeout=2"

	srv := shutdownOnCleanup(t, NewServer(cfg))
	err := srv.StartupError()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "open PostgreSQL stores")
	assert.Nil(t, srv.ContentStore)
}
