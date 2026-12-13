package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// presetSources sets each source of the server preset for one test: a managed
// value, the environment, and the config file ("" leaves the file out).
func presetSources(t *testing.T, managed, env, file string) {
	t.Helper()
	prev := managedServerURL
	managedServerURL = func() string { return managed }
	t.Cleanup(func() { managedServerURL = prev })

	t.Setenv("BOWRAIN_SERVER_URL", env)

	dir := t.TempDir()
	t.Setenv("BOWRAIN_DESKTOP_CONFIG_DIR", dir)
	if file != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "config.json"), []byte(file), 0o600))
	}
}

func TestPresetServerURLOrder(t *testing.T) {
	const fileJSON = `{"server_url": "https://from-file.example/"}`
	tests := []struct {
		name, managed, env, file, want string
	}{
		{"managed preference wins over everything", "https://managed.example", "https://env.example", fileJSON, "https://managed.example"},
		{"environment wins over the config file", "", "https://env.example", fileJSON, "https://env.example"},
		{"config file when nothing else names a server", "", "", fileJSON, "https://from-file.example"},
		{"Bowrain Cloud when nothing names a server", "", "", "", DefaultServerURL},
		{"a blank managed value does not count", "   ", "https://env.example", "", "https://env.example"},
		{"a config file without the key does not count", "", "", `{"other": 1}`, DefaultServerURL},
		{"a config file that is not JSON does not count", "", "", `server_url=x`, DefaultServerURL},
		{"the bare service host is the app host", "https://bowrain.cloud", "", "", "https://app.bowrain.cloud"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			presetSources(t, tt.managed, tt.env, tt.file)
			app := newTestApp(t)
			assert.Equal(t, tt.want, app.GetDefaultServerURL())
		})
	}
}
