package commands

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/agentrules"
	"github.com/neokapi/neokapi/core/venue/connector"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// contextAnswer is a server that answers every context object route with one
// status and body.
func contextAnswer(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestReadProjectContext: what a project's context read reports, and which
// answers stop a push before it sends anything.
func TestReadProjectContext(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   connector.ContextExchange
		// notRead is in NotRead, and a push stops.
		notRead string
	}{
		{name: "a server with nothing shared yet", status: http.StatusOK, body: `{"names":[]}`},
		{name: "a server without the routes", status: http.StatusNotFound, body: `{"message":"Not Found"}`,
			want: connector.ContextExchange{Skipped: noServerContext}},
		{name: "a server that is failing", status: http.StatusBadGateway, body: `bad gateway`, notRead: "502"},
		{name: "a project the server does not hold", status: http.StatusNotFound, body: `{"error":"project not found","code":"no_project"}`, notRead: "holds no project"},
		{name: "a member who may not read it", status: http.StatusForbidden, body: `{"error":"insufficient project permissions"}`, notRead: "may not"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("KAPI_SERVER_TOKEN", "tok")
			returnLegApp(t)
			url := contextAnswer(t, tt.status, tt.body)
			t.Setenv("KAPI_SERVER_URL", url)
			proj, _ := newReturnLegProject(t, url)

			got, err := readProjectContext(t.Context(), proj)
			require.NotNil(t, got)
			_, sendErr := readContextToSend(t.Context(), proj)
			if tt.notRead == "" {
				require.NoError(t, err)
				require.NoError(t, sendErr)
				assert.Equal(t, tt.want, *got)
				return
			}
			require.Error(t, err)
			assert.Contains(t, got.NotRead, tt.notRead)
			assert.NotContains(t, got.NotRead, "context sync", "the next pull reads the context again")
			require.ErrorAs(t, sendErr, new(*ContextReadError))
			assert.Contains(t, sendErr.Error(), "nothing was sent")
		})
	}
}

// TestReadProjectContext_NoWorkspace: a project in no workspace shares no
// context, so nothing is asked of the server and a push goes on.
func TestReadProjectContext_NoWorkspace(t *testing.T) {
	t.Setenv("KAPI_SERVER_TOKEN", "tok")
	returnLegApp(t)
	proj, _ := newReturnLegProject(t, "http://127.0.0.1:1")
	cache := bproject.LoadSyncCache(proj.Layout)
	cache.ClaimToken = "claim"
	require.NoError(t, cache.Save(proj.Layout))

	got, err := readContextToSend(t.Context(), proj)
	require.NoError(t, err)
	assert.Equal(t, connector.ContextExchange{Skipped: noWorkspaceContext}, *got)
}

// TestSendProjectContext_AFailureIsReported: context that could not be sent
// is named in its own field and is no error.
func TestSendProjectContext_AFailureIsReported(t *testing.T) {
	t.Setenv("KAPI_SERVER_TOKEN", "tok")
	returnLegApp(t)
	url := contextAnswer(t, http.StatusBadGateway, "bad gateway")
	t.Setenv("KAPI_SERVER_URL", url)
	proj, _ := newReturnLegProject(t, url)

	report := &connector.ContextExchange{}
	sendProjectContext(t.Context(), proj, report)
	assert.Zero(t, report.Sent)
	assert.Contains(t, report.SendError, "HTTP 502")
}

func TestJoinExchanges(t *testing.T) {
	opening := &connector.ContextExchange{Read: 2, Sent: 3, Conflicts: []connector.ContextConflict{{Concept: "a", Kept: connector.KeptYours}}}
	closing := &connector.ContextExchange{Read: 1, SendError: "offline"}
	assert.Equal(t, &connector.ContextExchange{Read: 3, Sent: 3, SendError: "offline", Conflicts: opening.Conflicts}, joinExchanges(opening, closing))
	assert.Equal(t, opening, joinExchanges(opening, nil))
	assert.Nil(t, joinExchanges(nil, nil))
	assert.Equal(t, 2, opening.Read, "neither report is changed")
}

// TestRefreshRulesFiles_NamesWhatItWrites: the refresh after a pull writes
// nothing when the context did not change, names a file a person edited when
// it replaces it, and leaves every file alone when the context was not read.
func TestRefreshRulesFiles_NamesWhatItWrites(t *testing.T) {
	first, _, _ := twoTermsCheckouts(t)
	first.use()
	_, err := first.app.WriteRulesFiles(t.Context(), first.proj.Layout.RecipePath)
	require.NoError(t, err)
	rules := filepath.Join(first.proj.Root, filepath.FromSlash(agentrules.RootFile))
	written, err := os.ReadFile(rules)
	require.NoError(t, err)
	before, err := os.Stat(rules)
	require.NoError(t, err)

	again := &connector.ContextExchange{}
	refreshRulesFiles(t.Context(), first.proj, again)
	assert.Equal(t, connector.ContextExchange{}, *again, "the rules did not change, so nothing is written")
	after, err := os.Stat(rules)
	require.NoError(t, err)
	assert.Equal(t, before.ModTime(), after.ModTime())

	edited := append([]byte("My own line.\n"), written...)
	require.NoError(t, os.WriteFile(rules, edited, 0o644))
	offline := &connector.ContextExchange{NotRead: "offline"}
	refreshRulesFiles(t.Context(), first.proj, offline)
	assert.Empty(t, offline.RulesFiles)
	kept, err := os.ReadFile(rules)
	require.NoError(t, err)
	assert.Equal(t, edited, kept, "a pull that read no context leaves the file")

	replaced := &connector.ContextExchange{}
	refreshRulesFiles(t.Context(), first.proj, replaced)
	require.Len(t, replaced.RulesFiles, 1)
	assert.Equal(t, agentrules.RootFile, replaced.RulesFiles[0].Path)
	restored, err := os.ReadFile(rules)
	require.NoError(t, err)
	assert.Equal(t, written, restored)
}

// TestPushThatFailsAfterTheReadNamesTheConflict: the change another member
// made later is already in this checkout when the push fails, and no later
// read reports it, so the failure does.
func TestPushThatFailsAfterTheReadNamesTheConflict(t *testing.T) {
	refused := errors.New("rate limit exceeded")
	exchange := &connector.ContextExchange{Read: 2, Conflicts: []connector.ContextConflict{{Concept: "basket", Kept: connector.KeptTheirs}}}
	err := withConflicts(refused, exchange)
	require.ErrorIs(t, err, refused)
	assert.Contains(t, err.Error(), `both changed the term "basket". Their change is later`)

	assert.Equal(t, refused, withConflicts(refused, &connector.ContextExchange{Read: 2}))
	assert.Equal(t, refused, withConflicts(refused, nil))
	require.NoError(t, withConflicts(nil, exchange))
}
