package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// A stream narrowed to one project opens only for a project of the
// workspace whose content the caller can view.
func TestWorkspaceEvents_OpenForAProjectTheCallerCanView(t *testing.T) {
	srv, ownerJWT, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()
	require.NotNil(t, srv.changeRelay, "the server runs the change relay")

	other := &platauth.Workspace{Name: "Other", Slug: "other-ws"}
	require.NoError(t, srv.AuthStore.CreateWorkspace(ctx, other))
	elsewhere := mustCreateProject(t, srv, "Elsewhere", other.ID).ID

	withheld := mustCreateProject(t, srv, "Withheld", wsID).ID
	owner, err := srv.AuthStore.GetUserByEmail(ctx, "pm-admin@example.com")
	require.NoError(t, err)
	require.NoError(t, srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: wsID, ProjectID: withheld, SubjectType: platauth.DenySubjectUser, SubjectID: owner.ID,
		DeniedPerms: platauth.PermViewContent, Reason: "withheld on this project",
	}, nil))

	// open requests the stream and reports its status and whether it began
	// streaming, then disconnects.
	open := func(t *testing.T, project string) (int, bool) {
		t.Helper()
		reqCtx, cancel := context.WithCancel(ctx)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/"+wsSlug+"/events?project="+project, nil).WithContext(reqCtx)
		req.Header.Set("Authorization", "Bearer "+ownerJWT)
		rec := newSyncRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.GetEcho().ServeHTTP(rec, req)
		}()
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
			// Still open: a stream. Disconnect and wait for it to end.
		}
		cancel()
		<-done
		return rec.statusCode(), strings.Contains(rec.body(), ": connected")
	}

	for _, tc := range []struct {
		name, project string
		want          int
	}{
		{"a project of another workspace", elsewhere, http.StatusNotFound},
		{"a project that does not exist", "no-such-project", http.StatusNotFound},
		{"a project whose content the caller may not view", withheld, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, streamed := open(t, tc.project)
			assert.Equal(t, tc.want, code)
			assert.False(t, streamed)
		})
	}
	t.Run("a project of the workspace", func(t *testing.T) {
		code, streamed := open(t, pid)
		assert.Equal(t, http.StatusOK, code)
		assert.True(t, streamed)
	})
	assert.Eventually(t, func() bool { return srv.changeRelay.ClientCount() == 0 },
		2*time.Second, 10*time.Millisecond, "every stream unsubscribed")
}
