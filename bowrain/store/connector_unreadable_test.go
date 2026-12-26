package store_test

import (
	"encoding/base64"
	"testing"

	"github.com/neokapi/neokapi/bowrain/crypto"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newKeyCipher(t *testing.T) *crypto.Cipher {
	t.Helper()
	c, err := crypto.NewCipher(base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210")))
	require.NoError(t, err)
	return c
}

// A secret sealed with a key the server no longer has makes one connector need
// its secret again, and leaves the others as they are.
func TestConnectorConfigWithAnUnreadableSecret(t *testing.T) {
	const wsID = "ws-acme"
	old, db := newTestConnectorStore(t, testCipher(t))
	ctx := t.Context()
	add := func(s *bstore.ConnectorConfigStore, id, connType string, config map[string]string) {
		_, err := s.Create(ctx, &bstore.ConnectorConfig{ID: id, WorkspaceID: wsID, Type: connType, Name: id, Config: config})
		require.NoError(t, err)
	}
	add(old, "a-blog", "wordpress", map[string]string{"url": "https://blog.example.com", "username": "ada", "password": "hunter2"})
	add(old, "b-repo", "forge", map[string]string{"repo": "https://git.example.com/acme/site.git", "token": "tok", "webhook_secret": "hook"})
	add(old, "c-app", "forge", map[string]string{"repo": "https://github.com/acme/site.git", "auth": "app", "token": "left over"})
	add(old, "d-open", "wordpress", map[string]string{"url": "https://open.example.com"})

	for name, cipher := range map[string]*crypto.Cipher{"another key": newKeyCipher(t), "no key": nil} {
		t.Run(name, func(t *testing.T) {
			store := bstore.NewConnectorConfigStore(db, cipher)
			all, err := store.ListAll(ctx)
			require.NoError(t, err)
			listed, err := store.List(ctx, wsID)
			require.NoError(t, err)
			for _, configs := range [][]bstore.ConnectorConfig{all, listed} {
				needs := map[string][]string{}
				for _, cfg := range configs {
					needs[cfg.ID] = cfg.UnreadableSecrets
				}
				assert.Equal(t, map[string][]string{
					"a-blog": {"password"},
					"b-repo": {"token", "webhook_secret"},
					"c-app":  nil, // the GitHub App signs in, not the token
					"d-open": nil,
				}, needs)
			}
			assert.Equal(t, map[string]string{"url": "https://blog.example.com", "username": "ada", "password": ""}, all[0].Config)

			_, err = store.Get(ctx, wsID, "a-blog")
			var unreadable *bstore.UnreadableSecretError
			require.ErrorAs(t, err, &unreadable)
			assert.Equal(t, []string{"password"}, unreadable.Fields)
			shown, err := store.Get(ctx, wsID, "a-blog", bstore.WithRedactedSecrets())
			require.NoError(t, err)
			assert.Equal(t, []string{"password"}, shown.UnreadableSecrets)
			_, err = store.Get(ctx, wsID, "c-app")
			require.NoError(t, err)
		})
	}

	store := bstore.NewConnectorConfigStore(db, newKeyCipher(t))
	resolve := func(config map[string]string) (map[string]string, error) {
		return store.Resolve(ctx, &bstore.ConnectorConfig{ID: "b-repo", WorkspaceID: wsID, Type: "forge", Config: config})
	}
	repo := "https://git.example.com/acme/site.git"
	_, err := resolve(map[string]string{"repo": repo, "token": "new", "webhook_secret": ""})
	var unreadable *bstore.UnreadableSecretError
	require.ErrorAs(t, err, &unreadable)
	assert.Equal(t, []string{"webhook_secret"}, unreadable.Fields, "only the one left blank")

	given := map[string]string{"repo": repo, "token": "new", "webhook_secret": "new hook"}
	resolved, err := resolve(given)
	require.NoError(t, err)
	assert.Equal(t, given, resolved)
	sealed, err := newKeyCipher(t).Seal("another")
	require.NoError(t, err)
	resolved, err = resolve(map[string]string{"repo": repo, "token": sealed, "webhook_secret": "new hook"})
	require.NoError(t, err)
	assert.Equal(t, sealed, resolved["token"], "a secret a person gives is never opened")
	saved, err := store.Upsert(ctx, &bstore.ConnectorConfig{ID: "b-repo", WorkspaceID: wsID, Type: "forge", Config: given})
	require.NoError(t, err)
	assert.Empty(t, saved.UnreadableSecrets)
	got, err := store.Get(ctx, wsID, "b-repo")
	require.NoError(t, err)
	assert.Equal(t, given, got.Config)

	// A change that leaves the secret alone keeps the stored one, so the old
	// key still opens it.
	_, err = store.Upsert(ctx, &bstore.ConnectorConfig{
		ID: "a-blog", WorkspaceID: wsID, Type: "wordpress", Name: "Blog",
		Config: map[string]string{"url": "https://blog.example.com", "username": "ada", "password": ""},
	})
	require.NoError(t, err)
	got, err = old.Get(ctx, wsID, "a-blog")
	require.NoError(t, err)
	assert.Equal(t, "hunter2", got.Config["password"])
}

// A secret saved while the server had no key is sealed the next time its
// connector is saved, also when the secret itself is left blank.
func TestConnectorConfigSealsAPlainSecretWhenSaved(t *testing.T) {
	noKey, db := newTestConnectorStore(t, nil)
	config := map[string]string{"url": "https://blog.example.com", "password": "hunter2"}
	_, err := noKey.Create(t.Context(), &bstore.ConnectorConfig{ID: "wp", WorkspaceID: "ws", Type: "wordpress", Config: config})
	require.NoError(t, err)
	stored := func() (config string) {
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT config FROM connector_configs`).Scan(&config))
		return config
	}
	require.Contains(t, stored(), "hunter2")

	store := bstore.NewConnectorConfigStore(db, testCipher(t))
	got, err := store.Get(t.Context(), "ws", "wp")
	require.NoError(t, err, "it works as before")
	assert.Equal(t, config, got.Config)
	_, err = store.Upsert(t.Context(), &bstore.ConnectorConfig{
		ID: "wp", WorkspaceID: "ws", Type: "wordpress", Config: map[string]string{"url": "https://blog.example.com", "password": ""},
	})
	require.NoError(t, err)
	assert.NotContains(t, stored(), "hunter2")
	got, err = store.Get(t.Context(), "ws", "wp")
	require.NoError(t, err)
	assert.Equal(t, config, got.Config)
}
