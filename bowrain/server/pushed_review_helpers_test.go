package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/workspace"
)

// recordCheckout stores a checkout's context objects as a log whose terms
// were reviewed: the server records them for the person, so no governed
// change waits. It is for tests that read an accepted log; a push goes
// through contextRemote.
func recordCheckout(t *testing.T, srv *Server, projectID, userID string, objects ...workspace.Object) {
	t.Helper()
	var key workspace.ProjectKey
	batch := make([]platstore.ContextObject, 0, len(objects))
	for _, o := range objects {
		batch = append(batch, platstore.ContextObject{Name: o.Name, Data: o.Data})
		if strings.HasPrefix(o.Name, workspace.RemoteLogDir) && key == "" {
			var first struct {
				Project workspace.ProjectKey `json:"project"`
			}
			line, _, _ := strings.Cut(string(o.Data), "\n")
			require.NoError(t, json.Unmarshal([]byte(line), &first))
			key = first.Project
		}
	}
	require.NotEmpty(t, key, "the checkout's log names its project")
	ops, err := pushedOps(batch, key)
	require.NoError(t, err)
	_, err = srv.admitContext(t.Context(), projectID, key, managerOf(projectID, userID),
		admission.Batch{Ops: ops, Objects: batch, Bind: true})
	require.NoError(t, err)
	if srv.AuthStore == nil {
		return
	}
	require.NoError(t, srv.materializeProjectTerms(t.Context(), projectID))
	proj, err := srv.ContentStore.GetProject(t.Context(), projectID)
	require.NoError(t, err)
	require.NoError(t, srv.materializeVoice(t.Context(), proj.WorkspaceID))
	require.NoError(t, srv.materializeGovernance(t.Context(), projectID, proj.WorkspaceID, userID, key, ops))
}

// acceptWaiting makes the ledger decisions that wait in a project's log take
// effect, each under the person who pushed it, as a decision recorded on the
// server does.
func acceptWaiting(t *testing.T, cs platstore.ContentStore, projectID string) {
	t.Helper()
	cos, ok := platstore.ContextObjects(cs)
	require.True(t, ok)
	txs, ok := platstore.ContextTxs(cs)
	require.True(t, ok)
	raw, err := cos.ContextKey(t.Context(), projectID)
	require.NoError(t, err)
	key := workspace.ProjectKey(raw)
	waits := suggestedOps(t, cos, projectID)
	entries, err := admission.ReadProjectLog(t.Context(), cos, projectID, key)
	require.NoError(t, err)
	for _, e := range entries {
		if !waits[e.Op.ID] {
			continue
		}
		_, err := admitOn(t.Context(), txs, projectID, key, managerOf(projectID, e.PushedBy.UserID), admission.Batch{Ops: []workspace.Op{e.Op}})
		require.NoError(t, err)
	}
	require.Empty(t, suggestedOps(t, cos, projectID), "every decision is in force")
}

func managerOf(projectID, userID string) principal.Principal {
	return principal.Principal{Kind: principal.Person, UserID: userID, ProjectID: projectID,
		Project: platauth.PermAll, Workspace: platauth.PermAll}
}

// reviewPushedTerms approves and merges every push proposal in review through
// the routes, as the person reviewer's token names, and records what the
// merge decided. It returns the change-sets.
func reviewPushedTerms(t *testing.T, srv *Server, reviewer string) []*knowledge.ChangeSet {
	t.Helper()
	sets, err := srv.KnowledgeStore.ListChangeSets(t.Context(), "test-ws", knowledge.ChangeSetInReview)
	require.NoError(t, err)
	for _, cs := range sets {
		for _, step := range []string{"approve", "merge"} {
			rec := memoryReq(t, srv, http.MethodPost, "/api/v1/test/changesets/"+cs.ID+"/"+step, reviewer, "{}")
			require.Equal(t, http.StatusOK, rec.Code, "%s: %s", step, rec.Body.String())
		}
		ev := changesetEvent(knowledge.EventChangeSetMerged, "test-ws", cs.ID, "reviewer")
		require.NoError(t, srv.handlePushedChangeSet(knowledge.PlatformEvent(ev, "knowledge", "test", "reviewer", nil, cs.CreatedAt)))
	}
	return sets
}
