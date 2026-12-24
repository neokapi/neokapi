package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/core/keychain"
	hostconfig "github.com/neokapi/neokapi/host/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A test that names no directory must not reach the developer's sign-in: the
// file resolves under the system temporary directory, where this test binary
// keeps its own tree, and it holds no sign-in to load.
func TestAuthFilePathInATestBinaryIsNotTheDevelopersOwn(t *testing.T) {
	t.Setenv(ConfigDirEnvVar, "")
	t.Setenv("KAPI_CONFIG_DIR", "")
	t.Setenv(TokenEnvVar, "")

	path := AuthFilePath()
	assert.True(t, strings.HasPrefix(path, os.TempDir()), "AuthFilePath() = %s", path)
	_, err := LoadAuth()
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// The sign-in lies beside the server settings: beneath KAPI_CONFIG_DIR, unless
// KAPI_SERVER_CONFIG_DIR names another place, and in the user configuration
// directory when neither is set.
func TestTheSignInLiesBesideTheServerSettings(t *testing.T) {
	kapiDir, serverDir := t.TempDir(), t.TempDir()
	settings := func() string { return hostconfig.GlobalConfigFilePath(ConfigApp) }

	t.Setenv("KAPI_CONFIG_DIR", kapiDir)
	t.Setenv(ConfigDirEnvVar, serverDir)
	assert.Equal(t, filepath.Join(serverDir, "auth.json"), AuthFilePath())
	assert.Equal(t, filepath.Join(serverDir, ConfigApp+".yaml"), settings())

	t.Setenv(ConfigDirEnvVar, "")
	assert.Equal(t, filepath.Join(kapiDir, ConfigApp, "auth.json"), AuthFilePath())
	assert.Equal(t, filepath.Join(kapiDir, ConfigApp, ConfigApp+".yaml"), settings())

	t.Setenv("KAPI_CONFIG_DIR", "")
	assert.Equal(t, filepath.Join(dataroot.UserConfigDir(), ConfigApp, "auth.json"), AuthFilePath())
}

// Signing in or out with a configuration of its own leaves the person's own
// sign-in to the same server in place, and an ordinary install finds the
// sign-in it stored before.
func TestAConfigDirHasASignInOfItsOwn(t *testing.T) {
	keychain.Reset()
	const server = "https://bowrain.example.com"
	t.Setenv(TokenEnvVar, "")
	t.Setenv(ServerURLEnvVar, "")
	t.Setenv(ConfigDirEnvVar, "")
	t.Setenv("KAPI_CONFIG_DIR", "")
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(dataroot.UserConfigDir(), ConfigApp)) })
	require.NoError(t, SaveAuth(StoredAuth{ServerURL: server, AccessToken: "own", RefreshToken: "own-refresh"}))

	kapiDir := t.TempDir()
	t.Setenv("KAPI_CONFIG_DIR", kapiDir)
	_, err := LoadAuth()
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, SaveAuth(StoredAuth{ServerURL: server, AccessToken: "isolated", RefreshToken: "isolated-refresh"}))
	auth, err := LoadAuth()
	require.NoError(t, err)
	assert.Equal(t, "isolated", auth.AccessToken)
	require.NoError(t, DeleteAuth(server))
	_, err = LoadAuth()
	require.ErrorIs(t, err, os.ErrNotExist)

	t.Setenv("KAPI_CONFIG_DIR", "")
	auth, err = LoadAuth()
	require.NoError(t, err)
	assert.Equal(t, "own", auth.AccessToken)
	assert.Equal(t, "own-refresh", auth.RefreshToken)
}

func TestLoadAuthFromEnvVar(t *testing.T) {
	keychain.Reset()
	t.Setenv("KAPI_SERVER_TOKEN", "test-token-123")
	t.Setenv("KAPI_SERVER_URL", "https://bowrain.example.com")

	auth, err := LoadAuth()
	require.NoError(t, err)
	assert.Equal(t, "test-token-123", auth.AccessToken)
	assert.Equal(t, "https://bowrain.example.com", auth.ServerURL)
	assert.Empty(t, auth.RefreshToken)
	assert.True(t, auth.Expiry.IsZero())
}

// A CI token with no KAPI_SERVER_URL signs in to the hosted server.
func TestLoadAuthFromEnvVarWithoutServerURL(t *testing.T) {
	keychain.Reset()
	t.Setenv("KAPI_SERVER_TOKEN", "test-token-123")
	t.Setenv("KAPI_SERVER_URL", "")

	auth, err := LoadAuth()
	require.NoError(t, err)
	assert.Equal(t, "test-token-123", auth.AccessToken)
	assert.Equal(t, DefaultServerURL, auth.ServerURL)
}

func TestLoadAuthEnvVarTakesPrecedence(t *testing.T) {
	keychain.Reset()
	dir := t.TempDir()
	t.Setenv("KAPI_SERVER_CONFIG_DIR", dir)
	t.Setenv("KAPI_SERVER_TOKEN", "env-token")
	t.Setenv("KAPI_SERVER_URL", "https://env-server.example.com")

	require.NoError(t, SaveAuth(StoredAuth{
		ServerURL:   "https://disk-server.example.com",
		AccessToken: "disk-token",
	}))

	auth, err := LoadAuth()
	require.NoError(t, err)
	assert.Equal(t, "env-token", auth.AccessToken)
	assert.Equal(t, "https://env-server.example.com", auth.ServerURL)
}

func TestLoadAuthFromKeychain(t *testing.T) {
	keychain.Reset()
	dir := t.TempDir()
	t.Setenv("KAPI_SERVER_CONFIG_DIR", dir)

	require.NoError(t, SaveAuth(StoredAuth{
		ServerURL:    "https://bowrain.example.com",
		AccessToken:  "keychain-access",
		RefreshToken: "keychain-refresh",
	}))

	auth, err := LoadAuth()
	require.NoError(t, err)
	assert.Equal(t, "https://bowrain.example.com", auth.ServerURL)
	assert.Equal(t, "keychain-access", auth.AccessToken)
	assert.Equal(t, "keychain-refresh", auth.RefreshToken)
}

func TestLoadAuthNoMetadataFile(t *testing.T) {
	keychain.Reset()
	dir := t.TempDir()
	t.Setenv("KAPI_SERVER_CONFIG_DIR", dir)

	_, err := LoadAuth()
	assert.Error(t, err)
}

func TestStoredSignInReadsNoKeychain(t *testing.T) {
	keychain.Reset()
	dir := t.TempDir()
	t.Setenv("KAPI_SERVER_CONFIG_DIR", dir)
	t.Setenv("KAPI_SERVER_TOKEN", "")

	_, _, ok := StoredSignIn()
	assert.False(t, ok, "nothing stored")

	require.NoError(t, SaveAuth(StoredAuth{
		ServerURL:   "https://bowrain.example.com/",
		AccessToken: "a",
		User:        StoredUser{Name: "Mira Holt", Email: "mira@example.com"},
	}))
	// A keychain that answers nothing leaves the metadata readable.
	require.NoError(t, keychain.Delete(keyringService, keyringAccessKey("https://bowrain.example.com/")))
	server, user, ok := StoredSignIn()
	require.True(t, ok)
	assert.Equal(t, "https://bowrain.example.com", server)
	assert.Equal(t, "Mira Holt", user.Name)

	t.Setenv("KAPI_SERVER_TOKEN", "env-token")
	t.Setenv("KAPI_SERVER_URL", "https://env.example.com")
	server, user, ok = StoredSignIn()
	require.True(t, ok)
	assert.Equal(t, "https://env.example.com", server)
	assert.Empty(t, user.Name)
}

func TestDeleteAuthClearsKeychainAndFile(t *testing.T) {
	keychain.Reset()
	dir := t.TempDir()
	t.Setenv("KAPI_SERVER_CONFIG_DIR", dir)

	require.NoError(t, SaveAuth(StoredAuth{
		ServerURL:    "https://bowrain.example.com",
		AccessToken:  "a",
		RefreshToken: "r",
	}))

	require.NoError(t, DeleteAuth("https://bowrain.example.com"))

	_, err := LoadAuth()
	require.Error(t, err, "auth metadata should be gone")

	_, err = keychain.Get(keyringService, keyringAccessKey("https://bowrain.example.com"))
	assert.ErrorIs(t, err, keychain.ErrNotFound)
}
