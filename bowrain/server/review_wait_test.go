package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/workspace"
)

// approveWaiting puts in force every operation of the project's log that
// waits for review, as a second member approves what they were shown. A
// fixture that seeds a checkout's rules in force pushes them and then
// approves them, as a workspace with two members does.
func approveWaiting(t *testing.T, srv *Server, projectID string) {
	t.Helper()
	ctx := t.Context()
	cs, ok := srv.ContentStore.(interface {
		platstore.ContextObjectStore
		platstore.ContextTxStore
	})
	require.True(t, ok, "the content store holds context objects")
	raw, err := cs.ContextKey(ctx, projectID)
	require.NoError(t, err)
	key := workspace.ProjectKey(raw)
	project := admission.Project{ID: projectID, Key: key}
	var waiting []string
	var shown []admission.Difference
	require.NoError(t, cs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		if waiting, err = admission.Waiting(ctx, tx, project); err != nil || len(waiting) == 0 {
			return err
		}
		shown, err = admission.Changes(ctx, tx, project, waiting)
		return err
	}))
	if len(waiting) == 0 {
		return
	}
	_, err = srv.releaseWaiting(ctx, projectID, key, unguardedPrincipal(requestActor{UserID: "reviewer"}, projectID), waiting, admission.ChangeDigest(shown))
	require.NoError(t, err)
}
