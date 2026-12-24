package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/resilience"
)

// oneBody decodes the response as JSON values and requires exactly one.
func oneBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(rec.Body.Bytes()))
	var first map[string]any
	require.NoError(t, dec.Decode(&first), rec.Body.String())
	var more any
	require.ErrorIs(t, dec.Decode(&more), io.EOF, "a second body followed the refusal: %s", rec.Body.String())
	return first
}

// A Free workspace is refused a forge connector at every route that makes or
// changes one. The refusal is the whole response, and nothing is created or
// changed behind it.
func TestPlanGate_StopsEveryConnectorRoute(t *testing.T) {
	cases := []struct {
		name string
		call func(t *testing.T, s *Server) (*httptest.ResponseRecorder, error)
	}{
		{"add a connector", func(t *testing.T, s *Server) (*httptest.ResponseRecorder, error) {
			r := httptest.NewRequest(http.MethodPost, "/connectors", bytes.NewReader([]byte(
				`{"type":"forge","config":{"name":"docs","repo":"https://github.com/acme/docs.git","token":"tok","project_id":"proj1"}}`)))
			r.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(r, rec)
			c.Set("workspace_id", "ws1")
			c.Set("workspace_role", platauth.RoleOwner)
			setCallerPermissions(c, platauth.PermManageConnectors)
			c.Set("workspace_plan", string(billing.PlanFree))
			return rec, s.HandleAddConnector(c)
		}},
		{"update a connector", func(t *testing.T, s *Server) (*httptest.ResponseRecorder, error) {
			r := httptest.NewRequest(http.MethodPut, "/connectors/conn1", bytes.NewReader([]byte(
				`{"type":"forge","config":{"id":"conn1","name":"renamed","repo":"https://github.com/acme/site.git","branch":"main","project_id":"proj1"}}`)))
			r.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(r, rec)
			c.Set("workspace_id", "ws1")
			c.Set("workspace_role", platauth.RoleOwner)
			setCallerPermissions(c, platauth.PermViewContent|platauth.PermManageConnectors|platauth.PermManageProject)
			c.Set("workspace_plan", string(billing.PlanFree))
			c.SetPathValues(echo.PathValues{{Name: "id", Value: "conn1"}})
			return rec, s.HandleUpdateConnector(c)
		}},
		{"bind a repository of the GitHub App", func(t *testing.T, s *Server) (*httptest.ResponseRecorder, error) {
			c, rec := setupCtx(t, http.MethodPost, `{"repository": "acme/docs", "project_id": "proj1"}`)
			c.Set("workspace_plan", string(billing.PlanFree))
			return rec, s.HandleBindInstallationRepo(c)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := setupServerWithApp(t)
			before, err := s.ConnectorConfigStore.List(t.Context(), "ws1")
			require.NoError(t, err)

			rec, err := tc.call(t, s)
			require.ErrorIs(t, err, billing.ErrFeatureNotInPlan, "the handler must stop at the gate")
			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.Equal(t, "upgrade_required", oneBody(t, rec)["error"])

			after, err := s.ConnectorConfigStore.List(t.Context(), "ws1")
			require.NoError(t, err)
			assert.Equal(t, before, after, "a refused request creates and changes no connector")
			assert.Len(t, s.Services.Connector.ListActive("ws1"), 1, "no live connector is added")
		})
	}
}

// Each helper that writes its own refusal returns a non-nil error, so a
// caller's `if err != nil { return err }` stops at it, and the refusal is the
// only body.
func TestGuards_StopTheirCaller(t *testing.T) {
	newCtx := func(body string) (*echo.Context, *httptest.ResponseRecorder) {
		r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(body)))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(r, rec)
		c.Set("workspace_id", "ws1")
		return c, rec
	}
	many := `{"ids":[` + `"a"` + string(bytes.Repeat([]byte(`,"a"`), maxBulkDeleteIDs)) + `]}`
	cases := []struct {
		name   string
		body   string
		guard  func(c *echo.Context) error
		status int
		want   error
	}{
		{"plan gate", "", func(c *echo.Context) error {
			c.Set("workspace_plan", string(billing.PlanFree))
			return billing.RequireFeature(c, billing.FeatureConnectorsGit)
		}, http.StatusForbidden, billing.ErrFeatureNotInPlan},
		{"bulk delete, unreadable body", "{", func(c *echo.Context) error {
			_, err := bulkDeleteRequest(c)
			return err
		}, http.StatusBadRequest, errAnswered},
		{"bulk delete, no ids", `{"ids":[]}`, func(c *echo.Context) error {
			_, err := bulkDeleteRequest(c)
			return err
		}, http.StatusBadRequest, errAnswered},
		{"bulk delete, too many ids", many, func(c *echo.Context) error {
			_, err := bulkDeleteRequest(c)
			return err
		}, http.StatusBadRequest, errAnswered},
		{"scan's first project, no store", "", func(c *echo.Context) error {
			_, err := (&Server{}).firstProjectForScan(c, "ws1", "u1", "en")
			return err
		}, http.StatusServiceUnavailable, errAnswered},
		{"a dependency's circuit is open", "", func(c *echo.Context) error {
			return serverErr(c, errors.Join(errors.New("read voice profiles"), openCircuit()))
		}, http.StatusServiceUnavailable, errAnswered},
		{"a dependency's circuit is open, with a status", "", func(c *echo.Context) error {
			return serverErrStatus(c, http.StatusBadGateway, openCircuit())
		}, http.StatusServiceUnavailable, errAnswered},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newCtx(tc.body)
			err := tc.guard(c)
			require.ErrorIs(t, err, tc.want)
			assert.Equal(t, tc.status, rec.Code)
			oneBody(t, rec)
		})
	}
}

// openCircuit is the error a circuit-broken dependency answers with.
func openCircuit() error {
	return &resilience.UnavailableError{Dependency: "identity", Kind: resilience.KindIdentity, RetryAfter: 5 * time.Second}
}
