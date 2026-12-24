package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/apps/bowrain/backend"
)

// Either token for a real server keeps the bridge from starting, also when no
// server is named and the app would connect to its default one. A token for a
// server on this machine, as a recording against the local stack has, does not.
func TestRemoteTokenRefusal(t *testing.T) {
	for _, variable := range []string{"KAPI_SERVER_TOKEN", "BOWRAIN_TOKEN"} {
		for _, tc := range []struct {
			name, token, server string
			refused             bool
		}{
			{name: "no token"},
			{name: "no token, a remote server", server: "https://bowrain.example.com"},
			{name: "a remote server", token: "t", server: "https://bowrain.example.com", refused: true},
			{name: "the default server", token: "t", refused: true},
			{name: "localhost", token: "t", server: "http://localhost:8080"},
			{name: "the loopback address", token: "t", server: "http://127.0.0.1:8080"},
		} {
			t.Run(variable+"/"+tc.name, func(t *testing.T) {
				t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
				t.Setenv("KAPI_SERVER_CONFIG_DIR", t.TempDir())
				t.Setenv("BOWRAIN_DESKTOP_CONFIG_DIR", t.TempDir())
				t.Setenv("KAPI_SERVER_TOKEN", "")
				t.Setenv("BOWRAIN_TOKEN", "")
				t.Setenv(variable, tc.token)
				t.Setenv("KAPI_SERVER_URL", tc.server)
				err := remoteTokenRefusal(backend.NewApp())
				if !tc.refused {
					require.NoError(t, err)
					return
				}
				require.Error(t, err)
				assert.Contains(t, err.Error(), variable)
			})
		}
	}
}
