package telemetry

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/host/config"
)

// setBuildInfo swaps the ldflags-injected key/endpoint for the duration of a
// test, restoring the previous values afterwards.
func setBuildInfo(t *testing.T, key, ep string) {
	t.Helper()
	prevKey, prevEndpoint := apiKey, endpoint
	Configure(key, ep)
	t.Cleanup(func() { Configure(prevKey, prevEndpoint) })
}

// clearLatticeEnv neutralizes every environment switch in the opt-out
// lattice (the test runner itself often sets CI=true) and isolates the
// config store in a temp dir.
func clearLatticeEnv(t *testing.T) *config.AppConfig {
	t.Helper()
	t.Setenv(EnvOptOut, "")
	t.Setenv(EnvDoNotTrack, "")
	t.Setenv(EnvCI, "")
	t.Setenv("KAPI_TELEMETRY_ENABLED", "")
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cfg := config.NewAppConfig()
	require.NoError(t, cfg.Load())
	return cfg
}
