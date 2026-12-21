package config

import (
	"testing"

	"github.com/neokapi/neokapi/core/keychain"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
