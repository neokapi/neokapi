//go:build e2e

package server

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/venue/contextremote"
)

// A checkout that pulls a log of several segments reads them together
// (workspace.RemoteReader) and holds every write the segments carry.
func TestContextPullReadsSegmentsTogetherE2E(t *testing.T) {
	ctx := t.Context()
	token := getTestToken(t)

	wsSlug := fmt.Sprintf("pull-read-e2e-%d", time.Now().UnixMilli())
	resp := apiRequest(t, http.MethodPost, "/api/v1/workspaces", token, fmt.Sprintf(`{"name":"Pull Read E2E","slug":"%s"}`, wsSlug))
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	resp.Body.Close()
	resp = apiRequest(t, http.MethodPost, "/api/v1/"+wsSlug+"/projects", token, `{"name":"Pull Read","default_source_language":"en","target_languages":["fr"]}`)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	projectID := readJSON(t, resp)["id"].(string)

	newRemote := func() workspace.Remote {
		r, err := contextremote.New(contextremote.Options{URL: getServerURL() + "/" + wsSlug + "/" + projectID, Token: token})
		require.NoError(t, err)
		return r
	}
	key := serverProjectKey(t, newRemote())

	first := openMarkersCheckout(t, key)
	const pushes = 6
	for i := range pushes {
		require.NoError(t, first.p.Terms().AddConcept(ctx, termtypes.Concept{
			ID: fmt.Sprintf("c-pull-%d", i), Terms: []termtypes.Term{{Text: fmt.Sprintf("pull%d", i), Locale: "en", Status: model.TermApproved}},
		}))
		_, err := first.sync(newRemote(), key).Push(ctx)
		require.NoError(t, err)
	}
	segments, err := newRemote().List(ctx, workspace.RemoteLogDir)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(segments), pushes, "each push wrote a segment")

	second := openMarkersCheckout(t, key)
	report, err := second.sync(newRemote(), key).Pull(ctx)
	require.NoError(t, err)
	require.Empty(t, report.Error)
	for i := range pushes {
		_, held, err := second.db.Terms().GetConcept(ctx, fmt.Sprintf("c-pull-%d", i))
		require.NoError(t, err)
		assert.True(t, held, "concept %d arrives in the second checkout", i)
	}
}
