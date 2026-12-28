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

// clearLatticeEnv clears every environment variable that turns telemetry off
// (the test runner itself often sets CI=true) and isolates the configuration in
// a temporary folder. The configuration has no answer yet.
func clearLatticeEnv(t *testing.T) *config.AppConfig {
	t.Helper()
	t.Setenv(EnvOptOut, "")
	t.Setenv(EnvDoNotTrack, "")
	t.Setenv(EnvCI, "")
	t.Setenv("KAPI_TELEMETRY_ENABLED", "")
	t.Setenv("KAPI_TELEMETRY_CONSENT", "")
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	return loadConfig(t)
}

// loadConfig reads the configuration file as a program does when it starts.
func loadConfig(t *testing.T) *config.AppConfig {
	t.Helper()
	cfg := config.NewAppConfig()
	require.NoError(t, cfg.Load())
	return cfg
}

// answeredYes is clearLatticeEnv for a person who has said yes.
func answeredYes(t *testing.T) *config.AppConfig {
	t.Helper()
	cfg := clearLatticeEnv(t)
	require.NoError(t, SetConsent(cfg, true))
	return cfg
}
