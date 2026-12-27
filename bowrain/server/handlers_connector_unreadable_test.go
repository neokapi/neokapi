package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/crypto"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// A server started with another secrets key loads every connector whose secret
// it can read. The others say that they need their secret again, and work once
// it is given.
func TestConnectorsAfterTheSecretsKeyChanged(t *testing.T) {
	const wsID = "ws-1"
	sites := wordpressSites(t, "blog", "shop")
	s, cs := newConnectorPersistenceServer(t, connectorTestCipher(t))
	add := func(id string) {
		c, rec := connCtx(t, http.MethodPost, fmt.Sprintf(
			`{"type":"wordpress","config":{"id":%q,"name":%q,"url":%q,"username":"ada","password":"hunter2"}}`, id, id, sites[id].url), wsID, "")
		require.NoError(t, s.HandleAddConnector(c))
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}
	add("blog")
	key, err := crypto.NewCipher(base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210")))
	require.NoError(t, err)
	s.ConnectorConfigStore = bstore.NewConnectorConfigStore(cs.DB(), key)
	add("shop")

	s.Services = service.NewServices(cs, s.ConnectorReg, s.FormatRegistry, s.ToolRegistry)
	s.checkConnectorUse()
	s.rehydrateConnectors(t.Context())
	_, err = s.Services.Connector.Connector(t.Context(), wsID, "shop")
	require.NoError(t, err, "the connector whose secret can be read is live")
	_, err = s.Services.Connector.Connector(t.Context(), wsID, "blog")
	require.ErrorIs(t, err, service.ErrConnectorNotFound)

	list := func() map[string][]string {
		c, rec := connCtx(t, http.MethodGet, "", wsID, "")
		require.NoError(t, s.HandleListActiveConnectors(c))
		var infos []connectorInfo
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &infos))
		needs := map[string][]string{}
		for _, info := range infos {
			needs[info.ID] = info.NeedsSecrets
			assert.Empty(t, info.Config["password"])
		}
		return needs
	}
	assert.Equal(t, map[string][]string{"blog": {"password"}, "shop": nil}, list())

	const again = "Fill in 'password' again"
	for _, query := range []string{"ids=blog,shop", "ids=blog,shop&probe=1"} {
		c, rec := connCtx(t, http.MethodGet, "", wsID, "")
		c.Request().URL.RawQuery = query
		require.NoError(t, s.HandleConnectorStatusBatch(c))
		var batch ConnectorStatusBatchResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &batch))
		assert.Empty(t, batch.Unknown)
		require.Len(t, batch.Statuses["blog"].Errors, 1, query)
		assert.Contains(t, batch.Statuses["blog"].Errors[0], again)
		assert.Empty(t, batch.Statuses["shop"].Errors)
	}
	c, rec := connCtx(t, http.MethodGet, "", wsID, "blog")
	require.ErrorIs(t, s.HandleConnectorContent(c), errAccessDenied)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), again)

	update := func(password string) (int, string) {
		c, rec := connCtx(t, http.MethodPut, fmt.Sprintf(
			`{"config":{"name":"Blog","url":%q,"username":"ada","password":%q}}`, sites["blog"].url, password), wsID, "blog")
		if err := s.HandleUpdateConnector(c); err != nil {
			require.ErrorIs(t, err, errAccessDenied)
		}
		return rec.Code, rec.Body.String()
	}
	code, body := update("")
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, again)
	code, body = update("new")
	require.Equal(t, http.StatusOK, code, body)
	assert.NotContains(t, body, "needs_secrets")
	assert.Equal(t, map[string][]string{"blog": nil, "shop": nil}, list())

	c, rec = connCtx(t, http.MethodGet, "", wsID, "blog")
	c.Request().URL.RawQuery = "probe=1"
	require.NoError(t, s.HandleConnectorStatus(c))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"new"}, sites["blog"].passwords, "the site gets the new password")
}

// A webhook is verified with the connector's stored secret. One that does not
// open verifies nothing: the connector takes no webhook until it has a new one.
func TestForgeWebhookWithAnUnreadableSecret(t *testing.T) {
	s, cs := newConnectorPersistenceServer(t, connectorTestCipher(t))
	_, err := s.ConnectorConfigStore.Create(t.Context(), &bstore.ConnectorConfig{
		ID: "repo", WorkspaceID: "ws-1", Type: "forge",
		Config: map[string]string{"repo": "https://github.com/acme/site.git", "token": "tok", "webhook_secret": "hook"},
	})
	require.NoError(t, err)
	require.Len(t, s.forgeWebhookConfigs(t.Context(), "repo"), 1)

	s.ConnectorConfigStore = bstore.NewConnectorConfigStore(cs.DB(), nil)
	assert.Empty(t, s.forgeWebhookConfigs(t.Context(), "repo"))
}
