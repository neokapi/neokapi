//go:build e2e

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/venue/contextremote"
)

// TestContextActorE2E: on the real server, a push carrying a person's
// suggestion recorded under the git identity a checkout gives the person is
// admitted. One recorded under a colleague's display name is admitted too,
// and read as the work of the member who pushed it. A push carrying one
// recorded under another account's id is refused, and the server keeps none
// of it.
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
			Project: key, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: name}, Kind: contextop.KindObserve,
			Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: term, Replacement: "use"}},
		})
		require.NoError(t, err)
	}
	suggest("Ada Lovelace", "utilise")
	suggest("Colleague", "employ")
	_, err = checkout.sync(remote, key).Push(ctx)
	require.NoError(t, err, "a git identity and a display name name no account")

	// The pusher reads both suggestions as their own: the Decide view names
	// the reader's own work with no name, and never the colleague.
	resp = apiRequest(t, http.MethodGet, "/api/v1/"+wsSlug+"/"+projectID+"/rules/main/decide", token, "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var view screentypes.RulesDecideViewDTO
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&view))
	resp.Body.Close()
	require.Len(t, view.Decisions, 2, "%+v", view.Decisions)
	for _, d := range view.Decisions {
		assert.Equal(t, screentypes.ContextActorDTO{Kind: "person"}, d.RecordedBy,
			"%q reads as the pusher's own work, whatever name it records", d.Sentence)
	}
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
