package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
)

func patchWorkspace(t *testing.T, srv *Server, token, slug, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/"+slug, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.GetEcho().ServeHTTP(rec, req)
	return rec
}

func TestWorkspaceKeepsItsAddress(t *testing.T) {
	for _, kind := range []platauth.WorkspaceType{platauth.WorkspaceTypePersonal, platauth.WorkspaceTypeTeam} {
		t.Run(string(kind), func(t *testing.T) {
			srv, token := newTestServerWithWorkspace(t, kind)

			rec := patchWorkspace(t, srv, token, "test", `{"name":"Fernwell","slug":"fernwell"}`)
			assert.Equal(t, http.StatusConflict, rec.Code)
			assert.Contains(t, rec.Body.String(), "The address of a workspace cannot be changed at the moment.")
			w, err := srv.AuthStore.GetWorkspaceBySlug(t.Context(), "test")
			require.NoError(t, err)
			assert.Equal(t, "Test", w.Name, "a refused change changes nothing")

			rec = patchWorkspace(t, srv, token, "test", `{"name":"Fernwell","slug":"test"}`)
			assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			w, err = srv.AuthStore.GetWorkspaceBySlug(t.Context(), "test")
			require.NoError(t, err)
			assert.Equal(t, "Fernwell", w.Name)
		})
	}
}

// A new workspace gets an address that no stored row names.
func TestNewWorkspaceGetsAnUnusedAddress(t *testing.T) {
	srv, token := newTestServer(t)
	srv.wsStores.pgDB = pgtest.NewTestDB(t)
	srv.Services.Auth = srv.newAuthService(srv.AuthStore, srv.Config.JWTSecret)

	addresses := map[string]string{
		"activities":             "workspace_id",
		"ai_quotas":              "workspace_slug",
		"ai_usage":               "workspace_slug",
		"context_scan_jobs":      "workspace_slug",
		"memory_entry_decisions": "workspace_id",
		"tb_concepts":            "workspace_id",
		"tb_imports":             "workspace_id",
		"tm_entries":             "workspace_id",
		"tm_import_sessions":     "workspace_id",
		"translation_jobs":       "workspace_slug",
	}
	require.Equal(t, len(addresses), strings.Count(rowsUnderAddress, "EXISTS"), "a table of the query is missing here")
	for table, column := range addresses {
		t.Run(table, func(t *testing.T) {
			slug := strings.ReplaceAll(table, "_", "-")
			fileRow(t, srv.wsStores.pgDB, table, column, slug)

			code, body := postJSON(t, srv.GetEcho(), token, "/api/v1/workspaces", fmt.Sprintf(`{"name":"New","slug":%q}`, slug))
			assert.Equal(t, http.StatusBadRequest, code)
			assert.Contains(t, body["error"], "not available")

			ok, reason, err := srv.Services.Auth.IsSlugAvailable(t.Context(), slug)
			require.NoError(t, err)
			assert.False(t, ok)
			assert.Equal(t, "reserved", reason)

			offered, err := srv.Services.Auth.FindAvailableSlug(t.Context(), slug)
			require.NoError(t, err)
			assert.Equal(t, slug+"-2", offered)
		})
	}

	code, _ := postJSON(t, srv.GetEcho(), token, "/api/v1/workspaces", `{"name":"Harbour","slug":"harbour"}`)
	assert.Equal(t, http.StatusCreated, code)
}

// fileRow adds a row to table with slug in column, and any value in the other
// columns that need one.
func fileRow(t *testing.T, db *storage.PgDB, table, column, slug string) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(),
		`SELECT column_name, data_type FROM information_schema.columns
		 WHERE table_schema = current_schema() AND table_name = $1
		   AND is_nullable = 'NO' AND column_default IS NULL AND is_identity = 'NO' AND column_name <> $2`, table, column)
	require.NoError(t, err)
	defer rows.Close()
	columns, values := []string{column}, []string{"$1"}
	for rows.Next() {
		var name, kind string
		require.NoError(t, rows.Scan(&name, &kind))
		value, ok := map[string]string{
			"text": "'x'", "integer": "1", "bigint": "1", "boolean": "false",
			"jsonb": "'{}'", "timestamp with time zone": "now()",
		}[kind]
		require.True(t, ok, "no value for %s.%s of type %s", table, name, kind)
		columns, values = append(columns, name), append(values, value)
	}
	require.NoError(t, rows.Err())
	_, err = db.ExecContext(t.Context(), fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		table, strings.Join(columns, ", "), strings.Join(values, ", ")), slug)
	require.NoError(t, err)
}
