package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/core/model"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// The route answers the comparison in the names the web app and kapi read, a
// part at a time. kapi reads all of it, and the agent tool says where the next
// part begins.
func TestDiffStream_ReachesKapiAndTheAgent(t *testing.T) {
	const texts = 230
	w := newReviewQueueWorkspace(t)
	ctx := t.Context()
	require.NoError(t, w.srv.ContentStore.(platstore.StreamBranchStore).CreateStream(ctx,
		&platstore.Stream{ProjectID: w.alpha, Name: "feature", Parent: "main"}))
	long := make([]*model.Block, texts)
	for i := range long {
		long[i] = pendingFrBlock(fmt.Sprintf("line%03d", i), fmt.Sprintf("Line %d", i), "Ligne")
	}
	require.NoError(t, w.srv.ContentStore.StoreBlocksForItem(ctx, w.alpha, "feature", "new.md", long))
	two := pendingFrBlock("two", "Two", "Deux fois")
	two.SetSourceRuns([]model.Run{
		model.TextR("Terms "),
		model.PhR(model.PlaceholderRun{ID: "1", Type: "code:entity", SubType: "html:entity", Data: "&amp;"}),
		model.TextR(" conditions"),
	})
	require.NoError(t, w.srv.ContentStore.StoreBlocksForItem(ctx, w.alpha, "feature", "zz-review.md", []*model.Block{two}))

	// What the web app reads.
	path := "/api/v1/policy/" + w.alpha + "/streams/feature/diff"
	rec := w.do(t, http.MethodGet, path+"?offset=230", w.owner(), "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"stream_name":"feature","parent_name":"main","added":230,"modified":1,"removed":0,"changes":[{
		"change_type":"modified","place":{"doc":"zz-review.md","block":"two","edition":"fr"},"locale":"fr",
		"source":[{"text":"Terms "},{"ph":{"id":"1","type":"code:entity","subType":"html:entity","data":"&amp;","equiv":""}},{"text":" conditions"}],
		"text":[{"text":"Deux fois"}],"was":[{"text":"Deux"}]}]}`, rec.Body.String())

	// What kapi reads: the first part, or all of it.
	web := httptest.NewServer(w.srv.GetEcho())
	defer web.Close()
	kapi := apiclient.NewWorkspaceClient(web.URL, "policy", w.alpha, w.owner())
	first, err := kapi.DiffStream(ctx, "feature", false)
	require.NoError(t, err)
	assert.Equal(t, texts+1, first.Total())
	assert.Len(t, first.Changes, 200)
	whole, err := kapi.DiffStream(ctx, "feature", true)
	require.NoError(t, err)
	require.Len(t, whole.Changes, texts+1)
	seen := map[string]bool{}
	for _, c := range whole.Changes {
		seen[c.Place.Doc+"/"+c.Place.Block] = true
	}
	assert.Len(t, seen, texts+1, "each text once")

	// What an agent reads: the words a reader sees, with the character for its code.
	ms, err := w.srv.newMCPServer()
	require.NoError(t, err)
	e := echo.New()
	e.Use(observe.RequestIDMiddleware())
	ms.RegisterRoutes(e)
	none := &storeFault{}
	opened, _ := mcpAsk(ctx, t, e, none, w.owner(), "", "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "compare", "version": "1"},
	}, 0)
	type answer struct {
		NextOffset int `json:"next_offset"`
		Changes    []struct{ Doc, Block, Edition, Source, Text, Was string }
	}
	ask := func(offset int) answer {
		got, _ := mcpAsk(ctx, t, e, none, w.owner(), opened.session, "tools/call", map[string]any{
			"name": "diff_streams", "arguments": map[string]any{"project_id": w.alpha, "stream_name": "feature", "offset": offset}}, 0)
		require.False(t, got.failed, got.body)
		var said struct {
			Result struct {
				StructuredContent answer `json:"structuredContent"`
			} `json:"result"`
		}
		_, data, ok := strings.Cut(got.body, "data: ")
		require.True(t, ok, got.body)
		require.NoError(t, json.NewDecoder(strings.NewReader(data)).Decode(&said))
		return said.Result.StructuredContent
	}
	part := ask(0)
	assert.Equal(t, 200, part.NextOffset)
	assert.Len(t, part.Changes, 200)
	last := ask(part.NextOffset)
	assert.Zero(t, last.NextOffset)
	require.Len(t, last.Changes, texts+1-200)
	changed := last.Changes[len(last.Changes)-1]
	assert.Equal(t, "Terms & conditions", changed.Source)
	assert.Equal(t, []string{"zz-review.md", "two", "fr", "Deux", "Deux fois"},
		[]string{changed.Doc, changed.Block, changed.Edition, changed.Was, changed.Text})
}
