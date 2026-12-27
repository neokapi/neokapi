package telemetry

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/host/config"
)

// These tests carry no build tag, so `go test -tags notelemetry` runs them on
// a build that has no client.

// storedEvent puts an event another build recorded into a throwaway spool and
// returns its path.
func storedEvent(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "kapi", "telemetry")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "ev-00000000000000000001-00000000.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"event":"cli_command_run"}`), 0o600))
	return path
}

// A build with no key cannot send events, so a command it runs leaves the ones
// an installed kapi stored, in a CI environment too.
func TestABuildWithNoKeyKeepsStoredEvents(t *testing.T) {
	for name, ci := range map[string]string{"on a person's machine": "", "with CI set": "true"} {
		t.Run(name, func(t *testing.T) {
			cfg := clearLatticeEnv(t)
			setBuildInfo(t, "", "")
			t.Setenv(EnvCI, ci)
			stored := storedEvent(t)

			<-StartFlush(cfg)
			data, err := os.ReadFile(stored)
			require.NoError(t, err)
			assert.JSONEq(t, `{"event":"cli_command_run"}`, string(data))
		})
	}
}

// A person who turns telemetry off deletes the stored events with the next
// command, whichever build runs it.
func TestAPersonsChoiceDeletesStoredEventsInEveryBuild(t *testing.T) {
	choices := map[string]func(t *testing.T, cfg *config.AppConfig){
		"a no":                      func(_ *testing.T, cfg *config.AppConfig) { cfg.Set(KeyConsent, "no") },
		"an off from an older kapi": func(_ *testing.T, cfg *config.AppConfig) { cfg.Set(keyEnabled, "false") },
		"KAPI_TELEMETRY=0":          func(t *testing.T, _ *config.AppConfig) { t.Setenv(EnvOptOut, "0") },
		"DO_NOT_TRACK=1":            func(t *testing.T, _ *config.AppConfig) { t.Setenv(EnvDoNotTrack, "1") },
	}
	for name, choose := range choices {
		for build, key := range map[string]string{"with a key": "phc_test", "without a key": ""} {
			t.Run(name+" "+build, func(t *testing.T) {
				cfg := clearLatticeEnv(t)
				setBuildInfo(t, key, "")
				stored := storedEvent(t)
				choose(t, cfg)

				<-StartFlush(cfg)
				assert.NoDirExists(t, filepath.Dir(stored))
			})
		}
	}
}

// Every answer deletes the stored events at once, in every build. A no stops
// what was agreed to before, and a yes covers nothing from before it.
func TestAnAnswerDeletesStoredEventsInEveryBuild(t *testing.T) {
	for name, yes := range map[string]bool{"no": false, "a first yes": true} {
		t.Run(name, func(t *testing.T) {
			cfg := clearLatticeEnv(t)
			stored := storedEvent(t)
			require.NoError(t, SetConsent(cfg, yes))
			assert.NoDirExists(t, filepath.Dir(stored))
		})
	}
}
