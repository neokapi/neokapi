package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A token for a real server keeps the bridge from starting, also when it names
// no server and kapi would send it to the default one. A token for a server on
// this machine, as a recording against the local stack has, does not.
func TestRemoteTokenRefusal(t *testing.T) {
	for _, tc := range []struct {
		name, token, server string
		refused             bool
	}{
		{name: "no token"},
		{name: "no token, a remote server", server: "https://bowrain.example.com"},
		{name: "a remote server", token: "t", server: "https://bowrain.example.com", refused: true},
		{name: "the default server", token: "t", refused: true},
		{name: "a name that starts like this machine", token: "t", server: "http://localhost.example.com:8080", refused: true},
		{name: "localhost", token: "t", server: "http://localhost:8080"},
		{name: "the loopback address", token: "t", server: "http://127.0.0.1:8080"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
			t.Setenv("KAPI_SERVER_CONFIG_DIR", t.TempDir())
			t.Setenv("KAPI_SERVER_TOKEN", tc.token)
			t.Setenv("KAPI_SERVER_URL", tc.server)
			err := remoteTokenRefusal()
			if !tc.refused {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "KAPI_SERVER_TOKEN")
		})
	}
}
