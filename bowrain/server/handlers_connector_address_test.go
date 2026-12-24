package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/mailer"
	"github.com/neokapi/neokapi/bowrain/safehttp"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// wordpressSite is a local site that records the password of each request. The
// address policy vets it under a public name, and only the connect lands here.
type wordpressSite struct {
	url       string
	passwords []string
}

func wordpressSites(t *testing.T, names ...string) map[string]*wordpressSite {
	t.Helper()
	sites := map[string]*wordpressSite{}
	for _, name := range names {
		site := &wordpressSite{}
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, password, _ := r.BasicAuth()
			site.passwords = append(site.passwords, password)
			_, _ = w.Write([]byte("[]"))
		}))
		t.Cleanup(ts.Close)
		u, err := url.Parse(ts.URL)
		require.NoError(t, err)
		site.url = "http://" + name + ".example.com:" + u.Port()
		sites[name] = site
	}
	t.Cleanup(safehttp.InstallTestNetwork(
		safehttp.WithLookup(func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.7")}, nil
		}),
		safehttp.WithDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:"+port)
		}),
	))
	return sites
}

func TestConnectorSecretIsSentOnlyToItsOwnServer(t *testing.T) {
	sites := wordpressSites(t, "blog", "other")
	s, _ := newConnectorPersistenceServer(t, connectorTestCipher(t))
	const wsID = "ws-1"

	c, rec := connCtx(t, http.MethodPost, fmt.Sprintf(
		`{"type":"wordpress","config":{"id":"blog","url":%q,"username":"ada","password":"hunter2"}}`, sites["blog"].url), wsID, "")
	require.NoError(t, s.HandleAddConnector(c))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	stored, err := s.ConnectorConfigStore.Get(t.Context(), wsID, "blog")
	require.NoError(t, err)

	// A request that names another server gets no secret, on either route.
	moved := fmt.Sprintf(`{"type":"wordpress","config":{"id":"blog","url":%q,"username":"ada","password":""}}`, sites["other"].url)
	c, rec = connCtx(t, http.MethodPut, moved, wsID, "blog")
	require.ErrorIs(t, s.HandleUpdateConnector(c), errAccessDenied)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "Fill in 'password' again")
	c, rec = connCtx(t, http.MethodPost, moved, wsID, "")
	require.ErrorIs(t, s.HandleAddConnector(c), errAccessDenied)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "Fill in 'password' again")

	after, err := s.ConnectorConfigStore.Get(t.Context(), wsID, "blog")
	require.NoError(t, err)
	assert.Equal(t, stored, after, "nothing is saved")

	// The status routes ask the connector as it is saved, whatever address the
	// request holds.
	elsewhere := url.QueryEscape(sites["other"].url)
	c, rec = connCtx(t, http.MethodGet, "", wsID, "blog")
	c.Request().URL.RawQuery = "probe=1&url=" + elsewhere
	require.NoError(t, s.HandleConnectorStatus(c))
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	c, rec = connCtx(t, http.MethodGet, "", wsID, "")
	c.Request().URL.RawQuery = "ids=blog&probe=1&url=" + elsewhere
	require.NoError(t, s.HandleConnectorStatusBatch(c))
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"hunter2", "hunter2"}, sites["blog"].passwords, "the refused requests left the connector working")
	assert.Empty(t, sites["other"].passwords)

	// With a password of its own the connector moves, and takes nothing along.
	c, rec = connCtx(t, http.MethodPut, fmt.Sprintf(
		`{"config":{"url":%q,"username":"ada","password":"new"}}`, sites["other"].url), wsID, "blog")
	require.NoError(t, s.HandleUpdateConnector(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	c, _ = connCtx(t, http.MethodGet, "", wsID, "blog")
	c.Request().URL.RawQuery = "probe=1"
	require.NoError(t, s.HandleConnectorStatus(c))
	assert.Equal(t, []string{"new"}, sites["other"].passwords)
}

// An update that builds no connector leaves the saved one and the live one as
// they were.
func TestConnectorUpdateThatBuildsNothingChangesNothing(t *testing.T) {
	s, _ := newConnectorPersistenceServer(t, connectorTestCipher(t))
	const wsID = "ws-1"
	require.NoError(t, saveAndActivate(t, s, wsID, "blog", "wordpress", map[string]string{
		"id": "blog", "url": "https://blog.example.com", "password": "hunter2",
	}))
	before, err := s.ConnectorConfigStore.Get(t.Context(), wsID, "blog")
	require.NoError(t, err)
	live, err := s.Services.Connector.Connector(t.Context(), wsID, "blog")
	require.NoError(t, err)

	c, rec := connCtx(t, http.MethodPut, `{"config":{"url":"https://10.0.0.5","password":"new"}}`, wsID, "blog")
	require.NoError(t, s.HandleUpdateConnector(c))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	after, err := s.ConnectorConfigStore.Get(t.Context(), wsID, "blog")
	require.NoError(t, err)
	assert.Equal(t, before, after)
	still, err := s.Services.Connector.Connector(t.Context(), wsID, "blog")
	require.NoError(t, err)
	assert.Same(t, live, still)
}

func saveAndActivate(t *testing.T, s *Server, wsID, id, connType string, config map[string]string) error {
	t.Helper()
	if _, err := s.ConnectorConfigStore.Upsert(t.Context(), &bstore.ConnectorConfig{ID: id, WorkspaceID: wsID, Type: connType, Config: config}); err != nil {
		return err
	}
	_, err := s.Services.Connector.AddConnector(wsID, connType, config)
	return err
}

func TestConnectorAddressTakesNoLogin(t *testing.T) {
	s, _ := newConnectorPersistenceServer(t, connectorTestCipher(t))
	const wsID = "ws-1"
	const login = `{"type":"wordpress","config":{"id":"blog","url":"https://ada:s3cret@blog.example.com","username":"ada","password":"hunter2"}}`

	c, rec := connCtx(t, http.MethodPost, login, wsID, "")
	require.NoError(t, s.HandleAddConnector(c))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "fill in 'username' and 'password'")
	assert.NotContains(t, rec.Body.String(), "s3cret")
	_, err := s.ConnectorConfigStore.Get(t.Context(), wsID, "blog")
	require.ErrorIs(t, err, bstore.ErrConnectorConfigNotFound)
	assert.Empty(t, s.Services.Connector.ListActive(wsID))

	// One saved with a login in its address, before addresses were checked.
	const whole = "https://ada:s3cret@blog.example.com"
	require.NoError(t, saveAndActivate(t, s, wsID, "blog", "wordpress", map[string]string{"id": "blog", "url": whole, "password": "hunter2"}))
	c, rec = connCtx(t, http.MethodPut, login, wsID, "blog")
	require.NoError(t, s.HandleUpdateConnector(c))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	c, rec = connCtx(t, http.MethodGet, "", wsID, "")
	require.NoError(t, s.HandleListActiveConnectors(c))
	assert.NotContains(t, rec.Body.String(), "s3cret")
	var list []connectorInfo
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assert.Equal(t, "https://blog.example.com", list[0].Config["url"])

	// What the list shows can be sent back, and the connector keeps its address.
	list[0].Config["name"] = "Blog"
	body, err := json.Marshal(ConnectorAddRequest{Config: list[0].Config})
	require.NoError(t, err)
	c, rec = connCtx(t, http.MethodPut, string(body), wsID, "blog")
	require.NoError(t, s.HandleUpdateConnector(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "s3cret")
	stored, err := s.ConnectorConfigStore.Get(t.Context(), wsID, "blog")
	require.NoError(t, err)
	assert.Equal(t, "Blog", stored.Name)
	assert.Equal(t, whole, stored.Config["url"])
	assert.Equal(t, "hunter2", stored.Config["password"])
}

// Whoever replaces a connector by adding one under its id needs the right to
// manage connectors on the project it is bound to.
func TestAddingUnderAUsedIDNeedsTheRightOnItsProject(t *testing.T) {
	env := newConnectorEnv(t)
	const body = `{"type":"counting","config":{"id":"bound"}}`

	code, _ := env.rest(t, "admin", http.MethodPost, "/connectors", body)
	assert.Equal(t, http.StatusForbidden, code)
	stored, err := env.srv.ConnectorConfigStore.Get(t.Context(), env.wsID, "bound")
	require.NoError(t, err)
	assert.Equal(t, env.feeds, stored.Config["project_id"])
	assert.Equal(t, env.feeds, env.srv.Services.Connector.BoundProject(env.wsID, "bound"))

	code, _ = env.rest(t, "admin", http.MethodPost, "/connectors", `{"type":"counting","config":{"id":"shared"}}`)
	assert.Equal(t, http.StatusCreated, code)
	code, _ = env.rest(t, "owner", http.MethodPost, "/connectors", body)
	assert.Equal(t, http.StatusCreated, code)
}

type failingSender struct{}

func (failingSender) Send(context.Context, string, string, string) error {
	return errors.New("refused")
}

func TestFailedMailLogsNoAddress(t *testing.T) {
	var log bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	m, err := mailer.New(failingSender{})
	require.NoError(t, err)
	s := &Server{Mailer: m, EmailSender: failingSender{}}

	s.sendInviteEmail(t.Context(), &platauth.Invite{ID: "inv-1", Code: "c0de", Email: "ada@example.com", Role: platauth.RoleMember}, "https://app.example.com", "Acme")
	s.sendClaimEmail(t.Context(), "ada@example.com", "proj-1", "claim-t0ken", "https://app.example.com")

	assert.Contains(t, log.String(), "invite=inv-1")
	assert.Contains(t, log.String(), "project=proj-1")
	for _, secret := range []string{"ada@", "c0de", "claim-t0ken"} {
		assert.NotContains(t, log.String(), secret)
	}
}
