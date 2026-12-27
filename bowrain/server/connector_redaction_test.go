package server

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	bconn "github.com/neokapi/neokapi/bowrain/connector"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/principal"
	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// Redaction rules added to a connected project stop the next fetch, whoever
// starts it, before it stores anything. What is stored stays, the reason is on
// the connector's status, and a fetch after the rules are removed clears it.
func TestRedactionRulesStopAConnectedProject(t *testing.T) {
	env := newConnectorEnv(t)
	srv, ctx := env.srv, t.Context()
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
	}
	srv.ConnectorReg.Register("folder", venueconn.CategoryCode, func(cfg map[string]string) (platconn.IntegrationConnector, error) {
		return bconn.NewFileConnector(srv.FormatRegistry, cfg)
	})
	cfg := map[string]string{"id": "site", "path": dir, "project_id": env.pid}
	_, err := srv.Services.Connector.AddConnector(env.wsID, "folder", cfg)
	require.NoError(t, err)
	_, err = srv.ConnectorConfigStore.Upsert(ctx, &bstore.ConnectorConfig{ID: "site", WorkspaceID: env.wsID, Type: "folder", Config: cfg})
	require.NoError(t, err)

	fetch := func() (int, map[string]any) {
		return env.rest(t, "owner", http.MethodPost, "/connectors/site/fetch", `{"project_id":"`+env.pid+`"}`)
	}
	stored := func() []string {
		t.Helper()
		blocks, err := srv.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: env.pid, Stream: "main", ItemName: "en.json"})
		require.NoError(t, err)
		var texts []string
		for _, b := range blocks {
			texts = append(texts, b.Block.SourceText())
		}
		return texts
	}
	errorsShown := func() []any {
		t.Helper()
		code, status := env.rest(t, "owner", http.MethodGet, "/connectors/site/status", "")
		require.Equal(t, http.StatusOK, code)
		shown, _ := status["errors"].([]any)
		return shown
	}

	write("en.json", `{"greeting":"Hello"}`)
	code, answer := fetch()
	require.Equal(t, http.StatusOK, code, "%v", answer)
	require.Equal(t, []string{"Hello"}, stored())

	write("kapi.yaml", "defaults: {redaction: {enabled: true, rules: names.yaml}}")
	write("en.json", `{"greeting":"Hello Ada"}`)
	code, answer = fetch()
	require.Equal(t, http.StatusConflict, code)
	why, _ := answer["message"].(string)
	assert.Contains(t, why, "kapi.yaml has redaction rules (defaults.redaction)")
	assert.Contains(t, why, "Anything an earlier sync stored is still on the server.")
	assert.Equal(t, []string{"Hello"}, stored(), "nothing new is stored, and nothing is removed")
	assert.Equal(t, []any{why}, errorsShown())

	_, err = env.grpc.PullContent(env.as(ctx, "owner"), &pb.PullContentRequest{ProjectId: env.pid, ConnectorId: "site"})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "kapi.yaml has redaction rules")

	// The fetch the server starts itself, after a commit or a new connection.
	err = jobs.ForgeIngest(principal.WithContext(ctx, principal.SystemOf(env.pid)),
		jobs.ForgeIngestDeps{Fetcher: srv.Services.Connector, Recorder: srv.ConnectorConfigStore},
		jobs.ForgeIngestParams{WorkspaceID: env.wsID, ConnectorID: "site", ProjectID: env.pid})
	var stopped *bconn.RedactedSourceError
	require.ErrorAs(t, err, &stopped)
	assert.Equal(t, []string{"Hello"}, stored())
	assert.Equal(t, []any{why}, errorsShown())

	write("kapi.yaml", "defaults: {redaction: {enabled: false}}")
	code, answer = fetch()
	require.Equal(t, http.StatusOK, code, "%v", answer)
	assert.Equal(t, []string{"Hello Ada"}, stored())
	assert.Empty(t, errorsShown())
}
