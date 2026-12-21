package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// configureServer writes server.url into the server client's per-machine
// configuration, as `kapi config` does for a self-hosted server.
func configureServer(t *testing.T, url string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(ConfigDirEnvVar, dir)
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	if url != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, ConfigApp+".yaml"), []byte("server:\n  url: "+url+"\n"), 0o600))
	}
}

// KAPI_SERVER_TOKEN signs in to KAPI_SERVER_URL, else the per-machine
// server.url, else the hosted server, and the two named servers must agree.
func TestTheServerACITokenSignsInTo(t *testing.T) {
	for _, tc := range []struct {
		name, env, configured string
		want, wantErr         string
	}{
		{name: "neither", want: DefaultServerURL},
		{name: "the environment", env: "https://self.example.com", want: "https://self.example.com"},
		{name: "the per-machine server", configured: "https://self.example.com", want: "https://self.example.com"},
		{name: "a configured project URL is reduced to its server", configured: "https://self.example.com/acme/p1", want: "https://self.example.com"},
		{name: "both, agreeing", env: "https://self.example.com/", configured: "https://Self.example.com", want: "https://self.example.com"},
		{name: "both, disagreeing", env: "https://other.example.com", configured: "https://self.example.com",
			wantErr: "KAPI_SERVER_URL names https://other.example.com but the per-machine server.url is https://self.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configureServer(t, tc.configured)
			t.Setenv(TokenEnvVar, "ci-token")
			t.Setenv(ServerURLEnvVar, tc.env)
			auth, err := LoadAuth()
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				require.ErrorIs(t, err, ErrServerURLConflict)
				_, _, serr := SignInFor(DefaultServerURL)
				require.ErrorIs(t, serr, ErrServerURLConflict, "a token whose server is in doubt goes nowhere")
				assert.NotErrorIs(t, serr, ErrNotSignedIn)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, auth.ServerURL)
		})
	}
}

// A per-machine configuration that exists and cannot be read or parsed
// leaves the CI token's server unknown, so the token signs in nowhere. A
// file that does not exist is not one of these.
func TestACITokenBesideAnUnreadableConfigSignsInNowhere(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write func(t *testing.T, path string)
	}{
		{name: "malformed", write: func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte("server:\n  url: [unclosed\n"), 0o600))
		}},
		{name: "unreadable", write: func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte("server:\n  url: https://self.example.com\n"), 0o600))
			require.NoError(t, os.Chmod(path, 0))
			if _, err := os.ReadFile(path); err == nil {
				t.Skip("the file stays readable to this user")
			}
		}},
	} {
		for _, env := range []string{"", "https://self.example.com"} {
			t.Run(tc.name+"/KAPI_SERVER_URL="+env, func(t *testing.T) {
				configureServer(t, "")
				path := filepath.Join(os.Getenv(ConfigDirEnvVar), ConfigApp+".yaml")
				tc.write(t, path)
				t.Setenv(TokenEnvVar, "ci-token")
				t.Setenv(ServerURLEnvVar, env)

				_, err := LoadAuth()
				require.ErrorIs(t, err, ErrServerURLConflict)
				assert.Contains(t, err.Error(), path)
				for _, server := range []string{DefaultServerURL, "https://self.example.com"} {
					_, _, serr := SignInFor(server)
					require.ErrorIs(t, serr, ErrServerURLConflict, server)
				}
			})
		}
	}
}

// A server.url that is set but is not an http:// or https:// address with a
// host names no server, so the token signs in nowhere rather than to the
// hosted server.
func TestACITokenBesideAMalformedServerURLSignsInNowhere(t *testing.T) {
	for _, tc := range []struct{ name, yaml string }{
		{name: "no scheme", yaml: "server:\n  url: 192.168.1.10:8080\n"},
		{name: "a port that is not a number", yaml: "server:\n  url: https://host:port\n"},
		{name: "not a string", yaml: "server:\n  url:\n    host: self.example.com\n"},
		{name: "another scheme", yaml: "server:\n  url: ftp://self.example.com\n"},
		{name: "empty", yaml: "server:\n  url: \"\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configureServer(t, "")
			path := filepath.Join(os.Getenv(ConfigDirEnvVar), ConfigApp+".yaml")
			require.NoError(t, os.WriteFile(path, []byte(tc.yaml), 0o600))
			t.Setenv(TokenEnvVar, "ci-token")
			t.Setenv(ServerURLEnvVar, "")

			_, err := LoadAuth()
			require.ErrorIs(t, err, ErrServerURLConflict)
			assert.Contains(t, err.Error(), path)
			_, _, serr := SignInFor(DefaultServerURL)
			require.ErrorIs(t, serr, ErrServerURLConflict, "the token does not go to the hosted server")
		})
	}
}

// A token beside a configured self-hosted server is not the hosted server's
// sign-in.
func TestACITokenBesideASelfHostedServerIsNotTheHostedOnes(t *testing.T) {
	configureServer(t, "https://self.example.com")
	t.Setenv(TokenEnvVar, "ci-token")
	t.Setenv(ServerURLEnvVar, "")
	_, _, err := SignInFor(DefaultServerURL)
	require.ErrorIs(t, err, ErrNoSignInForServer)
	auth, server, err := SignInFor("https://self.example.com")
	require.NoError(t, err)
	assert.Equal(t, "https://self.example.com", server)
	assert.Equal(t, "ci-token", auth.AccessToken)
}
