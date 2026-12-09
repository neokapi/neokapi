package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A push commit that carries content needs manage_files, whoever sends it. A
// token scoped to translate may push context alone, which admission judges,
// and is refused a commit that carries anything else beside it.
func TestPushCommit_ContentNeedsManageFiles(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	path := "/api/v1/projects/" + f.A + "/sync/main/push/commit"
	// The commit route allows a few requests a minute, so the cases are few:
	// a member of the head that is content, and a part that is.
	for name, body := range map[string]map[string]any{
		"items":     {"items": []map[string]any{{"name": "a.json"}}},
		"decisions": {"decisions": []map[string]any{{"id": "d1"}}},
	} {
		t.Run(name, func(t *testing.T) {
			status, raw := env.send(t, pNarrowed, f, http.MethodPost, path, body)
			assert.Equal(t, http.StatusForbidden, status, string(raw))
		})
	}
	// A viewer writes nothing, context alone included.
	status, raw := env.send(t, pViewer, f, http.MethodPost, path, map[string]any{"terms": map[string]any{}})
	assert.Equal(t, http.StatusForbidden, status, string(raw))
}

// The MCP endpoint authenticates an API token as the REST routes do: one it
// does not hold, or whose scopes cannot be read, opens no session.
func TestMCP_RefusesAnUnusableAPIToken(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	assert.Nil(t, env.mcpSession(t, pMalformed), "a token whose scopes cannot be read opens no MCP session")
	unknown := principalKind("unknown-token")
	env.bearer[unknown] = "bwt_not-a-token"
	assert.Nil(t, env.mcpSession(t, unknown), "a token the server does not hold opens no MCP session")
	require.NotNil(t, env.mcpSession(t, pNarrowed), "a token the server holds opens a session")
}
