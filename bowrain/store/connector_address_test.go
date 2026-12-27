package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bstore "github.com/neokapi/neokapi/bowrain/store"
)

func TestConnectorConfigSecretStaysWithItsServer(t *testing.T) {
	const wsID = "ws-acme"
	forge := map[string]string{"repo": "https://git.example.com/acme/site.git", "forge": "github", "token": "tok", "webhook_secret": "hook"}
	wordpress := map[string]string{"url": "https://blog.example.com", "password": "pw"}
	figma := map[string]string{"file_key": "abc", "token": "tok"}
	hubspot := map[string]string{"api_key": "key"}

	for name, tc := range map[string]struct {
		was      string
		stored   map[string]string
		is       string
		sent     map[string]string
		needed   []string
		expected map[string]string
	}{
		"another path": {
			"forge", forge, "forge", map[string]string{"repo": "https://git.example.com/acme/docs.git", "token": ""}, nil,
			map[string]string{"repo": "https://git.example.com/acme/docs.git", "token": "tok", "webhook_secret": "hook"},
		},
		"another forge on the same host": {
			"forge", forge, "forge", map[string]string{"repo": forge["repo"], "forge": "gitlab"}, nil,
			map[string]string{"repo": forge["repo"], "forge": "gitlab", "token": "tok", "webhook_secret": "hook"},
		},
		"the same server written another way": {
			"wordpress", wordpress, "wordpress", map[string]string{"url": "HTTPS://Blog.Example.com:443/en"}, nil,
			map[string]string{"url": "HTTPS://Blog.Example.com:443/en", "password": "pw"},
		},
		"a connector without an address": {
			"hubspot", hubspot, "hubspot", map[string]string{"name": "Portal", "api_key": ""}, nil,
			map[string]string{"name": "Portal", "api_key": "key"},
		},
		"another host": {
			"wordpress", wordpress, "wordpress", map[string]string{"url": "https://new.example.com", "password": ""}, []string{"password"}, nil,
		},
		"another host, the secret left out": {
			"wordpress", wordpress, "wordpress", map[string]string{"url": "https://new.example.com"}, []string{"password"}, nil,
		},
		"another port": {
			"wordpress", wordpress, "wordpress", map[string]string{"url": "https://blog.example.com:8443"}, []string{"password"}, nil,
		},
		"another scheme": {
			"wordpress", wordpress, "wordpress", map[string]string{"url": "http://blog.example.com"}, []string{"password"}, nil,
		},
		"two secrets": {
			"forge", forge, "forge", map[string]string{"repo": "https://new.example.com/acme/site.git"}, []string{"token", "webhook_secret"}, nil,
		},
		"one of two secrets given": {
			"forge", forge, "forge", map[string]string{"repo": "https://new.example.com/acme/site.git", "token": "new"}, []string{"webhook_secret"}, nil,
		},
		"an address where there was none": {
			"figma", figma, "forge", map[string]string{"repo": "https://new.example.com/acme/site.git"}, []string{"token"}, nil,
		},
		"another type without an address": {
			"forge", forge, "figma", map[string]string{"file_key": "abc"}, []string{"token"}, nil,
		},
		"text that is no address": {
			"wordpress", wordpress, "wordpress", map[string]string{"url": "blog.example.com"}, []string{"password"}, nil,
		},
		"another host with its own secret": {
			"wordpress", wordpress, "wordpress", map[string]string{"url": "https://new.example.com", "password": "new"}, nil,
			map[string]string{"url": "https://new.example.com", "password": "new"},
		},
		"the GitHub App on another host": {
			"forge", forge, "forge", map[string]string{"repo": "https://github.com/acme/site.git", "auth": "app"}, nil,
			map[string]string{"repo": "https://github.com/acme/site.git", "auth": "app"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			store, _ := newTestConnectorStore(t, testCipher(t))
			_, err := store.Upsert(t.Context(), &bstore.ConnectorConfig{ID: "c", WorkspaceID: wsID, Type: tc.was, Config: tc.stored})
			require.NoError(t, err)

			update := &bstore.ConnectorConfig{ID: "c", WorkspaceID: wsID, Type: tc.is, Config: tc.sent}
			resolved, resolveErr := store.Resolve(t.Context(), update)
			_, saveErr := store.Upsert(t.Context(), update)
			got, err := store.Get(t.Context(), wsID, "c")
			require.NoError(t, err)

			if tc.needed != nil {
				for _, err := range []error{resolveErr, saveErr} {
					var refused *bstore.SecretNeededError
					require.ErrorAs(t, err, &refused)
					assert.Equal(t, tc.needed, refused.Fields)
					for _, field := range tc.needed {
						assert.Contains(t, refused.Error(), "'"+field+"'")
					}
				}
				assert.Equal(t, tc.was, got.Type)
				assert.Equal(t, tc.stored, got.Config, "nothing is saved")
				return
			}
			require.NoError(t, resolveErr)
			require.NoError(t, saveErr)
			assert.Equal(t, tc.expected, got.Config)
			assert.Equal(t, tc.expected, resolved, "Resolve is what Upsert saves")
		})
	}
}

// An address stored with a user name or a password is shown without them, and
// the connector keeps the stored one when the shown one comes back.
func TestConnectorConfigShowsAnAddressWithoutItsLogin(t *testing.T) {
	const wsID, stored = "ws-acme", "https://ada:s3cret@git.example.com/acme/site.git?ref=main"
	const shown = "https://git.example.com/acme/site.git?ref=main"
	store, _ := newTestConnectorStore(t, testCipher(t))
	saved, err := store.Upsert(t.Context(), &bstore.ConnectorConfig{
		ID: "c", WorkspaceID: wsID, Type: "forge", Config: map[string]string{"repo": stored, "token": "tok"},
	})
	require.NoError(t, err)
	assert.Equal(t, shown, saved.Config["repo"])
	list, err := store.List(t.Context(), wsID)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, shown, list[0].Config["repo"])
	redacted, err := store.Get(t.Context(), wsID, "c", bstore.WithRedactedSecrets())
	require.NoError(t, err)
	assert.Equal(t, shown, redacted.Config["repo"])

	address := func() string {
		got, err := store.Get(t.Context(), wsID, "c")
		require.NoError(t, err)
		assert.Equal(t, "tok", got.Config["token"])
		return got.Config["repo"]
	}
	assert.Equal(t, stored, address(), "the connector itself gets the whole address")

	update := redacted
	update.Name = "Site"
	_, err = store.Upsert(t.Context(), &update)
	require.NoError(t, err)
	assert.Equal(t, stored, address(), "the shown address keeps the stored one")

	update.Config["repo"] = "https://git.example.com/acme/docs.git"
	_, err = store.Upsert(t.Context(), &update)
	require.NoError(t, err)
	assert.Equal(t, "https://git.example.com/acme/docs.git", address(), "another address replaces it")
}

func TestCheckAddressLogin(t *testing.T) {
	for _, tc := range []struct {
		connectorType string
		config        map[string]string
		refusal       string
	}{
		{"forge", map[string]string{"repo": "https://github.com/acme/site.git"}, ""},
		{"forge", map[string]string{"repo": "git@github.com:acme/site.git"}, ""},
		{"forge", map[string]string{"repo": "https://ada:s3cret@github.com/acme/site.git"}, "'repo' contains a user name or a password. Leave them out of the address and fill in 'token'"},
		{"forge", map[string]string{"repo": "https://s3cret@github.com/acme/site.git"}, "'repo' contains a user name or a password. Leave them out of the address and fill in 'token'"},
		{"forge", map[string]string{"repo": "https://s3cret@github.com/acme/site.git", "auth": "app"}, "'repo' contains a user name or a password. Leave them out of the address"},
		{"wordpress", map[string]string{"url": "https://ada:s3cret@blog.example.com"}, "'url' contains a user name or a password. Leave them out of the address and fill in 'username' and 'password'"},
		{"wordpress", map[string]string{"url": "https://blog.example.com", "username": "ada@example.com", "password": "s3cret"}, ""},
	} {
		err := bstore.CheckAddressLogin(tc.connectorType, tc.config)
		if tc.refusal == "" {
			require.NoError(t, err, tc.config)
			continue
		}
		assert.EqualError(t, err, tc.refusal, tc.config)
	}
}
