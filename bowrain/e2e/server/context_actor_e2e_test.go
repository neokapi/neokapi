//go:build e2e

package server

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/venue/contextremote"
)

// TestContextActorE2E: on the real server, a push carrying a person's
// suggestion recorded under the git identity a checkout gives the person is
// admitted. A push carrying one recorded under another account's id is
// refused, and the server keeps none of it.
func TestContextActorE2E(t *testing.T) {
	ctx := t.Context()
	token := getTestToken(t)
	stamp := time.Now().UnixMilli()
	other := tokenFor(t, fmt.Sprintf("colleague-%d@example.com", stamp), "Colleague")
	resp := apiRequest(t, http.MethodGet, "/api/v1/auth/me", other, "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	otherID, _ := readJSON(t, resp)["id"].(string)
	require.NotEmpty(t, otherID)

	wsSlug := fmt.Sprintf("actor-e2e-%d", stamp)
	resp = apiRequest(t, http.MethodPost, "/api/v1/workspaces", token, fmt.Sprintf(`{"name":"Actor E2E","slug":"%s"}`, wsSlug))
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	resp.Body.Close()
	resp = apiRequest(t, http.MethodPost, "/api/v1/"+wsSlug+"/projects", token, `{"name":"Actor","default_source_language":"en","target_languages":["fr"]}`)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	projectID := readJSON(t, resp)["id"].(string)
	remote, err := contextremote.New(contextremote.Options{URL: getServerURL() + "/" + wsSlug + "/" + projectID, Token: token})
	require.NoError(t, err)
	key := serverProjectKey(t, remote)

	checkout := openMarkersCheckout(t, key)
	suggest := func(name, term string) {
		t.Helper()
		_, err := contextop.NewLedger(checkout.ws, nil).Append(ctx, contextop.Record{
			Project: key, Actor: contextop.Actor{Kind: contextop.ActorPerson, Name: name}, Kind: contextop.KindObserve,
			Subject: contextop.Subject{Kind: contextop.SubjectTerm, Term: &profile.TermRule{Term: term, Replacement: "use"}},
		})
		require.NoError(t, err)
	}
	suggest("Ada Lovelace", "utilise")
	_, err = checkout.sync(remote, key).Push(ctx)
	require.NoError(t, err, "a git identity names no account")
	before, err := remote.List(ctx, workspace.RemoteLogDir)
	require.NoError(t, err)

	suggest(otherID, "leverage")
	_, err = checkout.sync(remote, key).Push(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 403")
	assert.Contains(t, err.Error(), "recorded as another account's work")
	t.Logf("server refused: %v", err)
	after, err := remote.List(ctx, workspace.RemoteLogDir)
	require.NoError(t, err)
	assert.Equal(t, before, after, "the refused push stored nothing")
}
