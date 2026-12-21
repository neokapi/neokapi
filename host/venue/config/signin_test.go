package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SignInFor yields the sign-in only for the server it names, compared after
// normalisation, and only over TLS unless the server is this machine.
func TestSignInFor(t *testing.T) {
	for _, tc := range []struct {
		name, signedIn, asked string
		wantServer            string
		wantErr               string
		noSignIn              bool
	}{
		{name: "the same server", signedIn: "https://bowrain.example.com", asked: "https://Bowrain.example.com:443/",
			wantServer: "https://bowrain.example.com"},
		{name: "this machine over http", signedIn: "http://localhost:8080", asked: "http://localhost:8080",
			wantServer: "http://localhost:8080"},
		{name: "another server", signedIn: "https://bowrain.example.com", asked: "https://other.example.com", noSignIn: true},
		{name: "a CI token with no server, asked for another", signedIn: "", asked: "https://bowrain.example.com", noSignIn: true},
		{name: "a CI token with no server, asked for the hosted one", signedIn: "", asked: "https://app.bowrain.cloud",
			wantServer: "https://app.bowrain.cloud"},
		{name: "plain http off this machine", signedIn: "http://bowrain.example.com", asked: "http://bowrain.example.com",
			wantErr: "unencrypted"},
		{name: "not a URL", signedIn: "https://bowrain.example.com", asked: "bowrain.example.com", wantErr: "not a server URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
			t.Setenv(TokenEnvVar, "test-token")
			t.Setenv(ServerURLEnvVar, tc.signedIn)
			auth, server, err := SignInFor(tc.asked)
			switch {
			case tc.noSignIn:
				require.ErrorIs(t, err, ErrNoSignInForServer)
				assert.Nil(t, auth)
			case tc.wantErr != "":
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.Nil(t, auth)
			default:
				require.NoError(t, err)
				assert.Equal(t, tc.wantServer, server)
				assert.Equal(t, "test-token", auth.AccessToken)
			}
		})
	}
}
