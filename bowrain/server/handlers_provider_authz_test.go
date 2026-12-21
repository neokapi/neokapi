package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// doWithBody is like do but also returns the response body, for assertions on
// what a workspace-scoped listing does (and does not) contain.
func doWithBody(t *testing.T, s *Server, method, target, token, body string) (int, string) {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.GetEcho().ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

// TestProviderConfigListRequiresManageConnectors proves that listing AI provider
// configurations is gated by the same PermManageConnectors permission as
// save/delete/test: a plain member cannot enumerate provider configs, while a
// caller with manage rights is not blocked by the authorization check.
func TestProviderConfigListRequiresManageConnectors(t *testing.T) {
	s, ownerToken := newTestServer(t)
	memberToken := addWorkspaceMember(t, s, "prov-mem", "prov@example.com", platauth.RoleMember)

	// Member (no manage_connectors) is forbidden from listing.
	assert.Equal(t, http.StatusForbidden,
		do(t, s, http.MethodGet, "/api/v1/test/providers", memberToken, ""),
		"a member must not enumerate provider configs")

	// Owner (manage_connectors) passes the authz check (503 when the provider
	// store is unconfigured in tests is fine; it means authz did not block).
	assert.NotEqual(t, http.StatusForbidden,
		do(t, s, http.MethodGet, "/api/v1/test/providers", ownerToken, ""),
		"an owner with manage_connectors must not be forbidden from listing")
}

// TestProviderConfigWorkspacePartition proves the workspace-scoped provider
// store is partitioned by workspace at the API boundary: one tenant cannot
// enumerate or delete another tenant's provider configs, because every handler
// derives the workspace id from the auth context and passes it to the store.
func TestProviderConfigWorkspacePartition(t *testing.T) {
	s, ownerToken := newTestServer(t) // owns "test-ws" (slug "test")
	attackerToken := addWorkspaceWithOwner(t, s, "attacker-ws", "attacker", "attacker-user", "attacker@example.com")

	// Back the /:ws/providers handlers with a real workspace-scoped provider
	// store (Epic 004). A nil cipher exercises the plaintext pass-through path.
	pgdb := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(pgdb) // baseline migrations create provider_configs
	require.NoError(t, err)
	s.ProviderStore = bstore.NewProviderConfigStore(pgdb.DB, nil)

	ctx := t.Context()

	// test-ws owner creates a provider config.
	require.Equal(t, http.StatusCreated,
		do(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken,
			`{"provider_type":"openai","model":"gpt-4o","name":"test-openai"}`),
		"workspace owner must be able to save a provider config")

	// The config is stamped with, and scoped to, its owning workspace.
	ownerConfigs, err := s.ProviderStore.List(ctx, "test-ws")
	require.NoError(t, err)
	require.Len(t, ownerConfigs, 1, "the owning workspace must have exactly its own config")
	victimID := ownerConfigs[0].ID
	require.NotEmpty(t, victimID, "saved config must have an id")

	// The attacker's own listing must not reveal the other tenant's config.
	code, body := doWithBody(t, s, http.MethodGet, "/api/v1/attacker/providers", attackerToken, "")
	require.Equal(t, http.StatusOK, code)
	assert.NotContains(t, body, victimID, "attacker's provider list must not include another tenant's config")
	assert.NotContains(t, body, "test-openai", "attacker's provider list must not leak another tenant's config name")

	// The attacker cannot delete the other tenant's config by id.
	assert.Equal(t, http.StatusNotFound,
		do(t, s, http.MethodDelete, "/api/v1/attacker/providers/"+victimID, attackerToken, ""),
		"cross-tenant provider delete must be denied (404)")

	// The config survives the cross-tenant delete attempt.
	_, err = s.ProviderStore.Get(ctx, "test-ws", victimID)
	require.NoError(t, err, "victim provider config must survive a cross-tenant delete attempt")

	// The rightful owner still sees and can delete its own config.
	code, body = doWithBody(t, s, http.MethodGet, "/api/v1/test/providers", ownerToken, "")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, victimID, "the owning workspace must see its own config")
	assert.Equal(t, http.StatusNoContent,
		do(t, s, http.MethodDelete, "/api/v1/test/providers/"+victimID, ownerToken, ""),
		"the owning workspace must be able to delete its own config")
}

// Saving or testing a provider config with a type the server has no provider
// for is refused with 400 and stores nothing; a known type saves.
func TestProviderConfigRefusesAnUnknownType(t *testing.T) {
	s, ownerToken := newTestServer(t)
	pgdb := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(pgdb)
	require.NoError(t, err)
	s.ProviderStore = bstore.NewProviderConfigStore(pgdb.DB, nil)

	for _, body := range []string{
		`{"provider_type":"no-such-provider","name":"bad"}`,
		`{"provider_type":"demo","name":"demo"}`,
		`{"provider_type":"claude-code","name":"cli"}`,
		`{"provider_type":"","name":"empty"}`,
		`{"name":"missing"}`,
	} {
		for _, path := range []string{"/api/v1/test/providers", "/api/v1/test/providers/test"} {
			code, resp := doWithBody(t, s, http.MethodPost, path, ownerToken, body)
			assert.Equal(t, http.StatusBadRequest, code, "%s %s: %s", path, body, resp)
			assert.Contains(t, resp, "provider_type", "%s %s", path, body)
		}
	}
	code, resp := doWithBody(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken, `{"provider_type":"no-such-provider","name":"bad"}`)
	require.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, resp, "openai", "the answer names the known types")

	saved, err := s.ProviderStore.List(t.Context(), "test-ws")
	require.NoError(t, err)
	assert.Empty(t, saved, "nothing is stored for a refused type")

	assert.Equal(t, http.StatusCreated,
		do(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken, `{"provider_type":"openai","name":"own"}`))
}

// A config saved again with its own id and a new name is renamed in place,
// keeping its id and key. A rename onto the name of another of the
// workspace's configs is 409, and an id another workspace holds is 404; both
// leave every config as it was.
func TestProviderConfigRenameByID(t *testing.T) {
	s, ownerToken := newTestServer(t)
	otherToken := addWorkspaceWithOwner(t, s, "other-ws", "other", "other-user", "other@example.com")
	pgdb := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(pgdb)
	require.NoError(t, err)
	s.ProviderStore = bstore.NewProviderConfigStore(pgdb.DB, nil)
	ctx := t.Context()

	code, resp := doWithBody(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken,
		`{"id":"cfg-a","provider_type":"openai","model":"gpt-4o","name":"first","api_key":"sk-a"}`)
	require.Equal(t, http.StatusCreated, code, resp)
	code, resp = doWithBody(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken,
		`{"id":"cfg-b","provider_type":"openai","name":"second"}`)
	require.Equal(t, http.StatusCreated, code, resp)

	code, resp = doWithBody(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken,
		`{"id":"cfg-a","provider_type":"openai","model":"gpt-4o","name":"renamed"}`)
	require.Equal(t, http.StatusCreated, code, resp)
	got, err := s.ProviderStore.Get(ctx, "test-ws", "cfg-a")
	require.NoError(t, err)
	assert.Equal(t, "renamed", got.Name)
	assert.Equal(t, "sk-a", got.APIKey, "a rename keeps the key")
	list, err := s.ProviderStore.List(ctx, "test-ws")
	require.NoError(t, err)
	assert.Len(t, list, 2, "a rename creates no config")

	code, resp = doWithBody(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken,
		`{"id":"cfg-a","provider_type":"openai","name":"second"}`)
	assert.Equal(t, http.StatusConflict, code, resp)

	code, resp = doWithBody(t, s, http.MethodPost, "/api/v1/other/providers", otherToken,
		`{"id":"cfg-a","provider_type":"anthropic","name":"taken over"}`)
	assert.Equal(t, http.StatusNotFound, code, resp)

	got, err = s.ProviderStore.Get(ctx, "test-ws", "cfg-a")
	require.NoError(t, err)
	assert.Equal(t, "renamed", got.Name)
	assert.Equal(t, "openai", got.Type)
	others, err := s.ProviderStore.List(ctx, "other-ws")
	require.NoError(t, err)
	assert.Empty(t, others)
}

// Saving a config with a new base URL and no key is 400 and changes nothing,
// and the new address is never contacted; the same save with the key is
// accepted, and a rename alone keeps the key.
func TestProviderConfigNewAddressNeedsTheKeyAgain(t *testing.T) {
	s, ownerToken := newTestServer(t)
	pgdb := pgtest.NewTestDB(t)
	_, err := bstore.NewPostgresStoreFromDB(pgdb)
	require.NoError(t, err)
	s.ProviderStore = bstore.NewProviderConfigStore(pgdb.DB, nil)
	ctx := t.Context()
	var hits atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1) }))
	t.Cleanup(elsewhere.Close)

	code, resp := doWithBody(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken,
		`{"id":"cfg-k","provider_type":"openai","name":"prod","base_url":"https://api.example.com","api_key":"sk-a"}`)
	require.Equal(t, http.StatusCreated, code, resp)

	code, resp = doWithBody(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken,
		`{"id":"cfg-k","provider_type":"openai","name":"prod","base_url":"`+elsewhere.URL+`"}`)
	assert.Equal(t, http.StatusBadRequest, code, resp)
	assert.Contains(t, resp, "API key")
	got, err := s.ProviderStore.Get(ctx, "test-ws", "cfg-k")
	require.NoError(t, err)
	assert.Equal(t, "https://api.example.com", got.BaseURL)
	assert.Equal(t, "sk-a", got.APIKey)
	assert.Zero(t, hits.Load(), "the new address is never contacted")

	code, resp = doWithBody(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken,
		`{"id":"cfg-k","provider_type":"openai","name":"renamed","base_url":"https://api.example.com"}`)
	require.Equal(t, http.StatusCreated, code, resp)
	got, err = s.ProviderStore.Get(ctx, "test-ws", "cfg-k")
	require.NoError(t, err)
	assert.Equal(t, "sk-a", got.APIKey, "a rename keeps the key")

	code, resp = doWithBody(t, s, http.MethodPost, "/api/v1/test/providers", ownerToken,
		`{"id":"cfg-k","provider_type":"openai","name":"renamed","base_url":"`+elsewhere.URL+`","api_key":"sk-new"}`)
	require.Equal(t, http.StatusCreated, code, resp)
	got, err = s.ProviderStore.Get(ctx, "test-ws", "cfg-k")
	require.NoError(t, err)
	assert.Equal(t, elsewhere.URL, got.BaseURL)
	assert.Equal(t, "sk-new", got.APIKey)
}
