package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// changeSetAs runs a change-set handler as member, holding perms in the
// workspace, as the auth middleware would have resolved them.
func changeSetAs(t *testing.T, env *matrixEnv, member string, perms platauth.Permission, id string, handler func(*Server, *echo.Context) error) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	rec := httptest.NewRecorder()
	c := env.s.GetEcho().NewContext(req, rec)
	c.Set("user_id", member)
	c.Set("workspace_id", "test-ws")
	setCallerPermissions(c, perms)
	c.SetPathValues(pathValuesOf([]string{"ws", "id"}, []string{"test", id}))
	if err := handler(env.s, c); err != nil {
		require.ErrorIs(t, err, errAccessDenied)
	}
	return rec.Code
}

// stillWaits asserts, from the project's log in the store, that op waits
// for review.
func stillWaits(t *testing.T, env *matrixEnv, f *matrixFixture, op string) {
	t.Helper()
	_, _, waiting, err := env.s.projectWaiting(t.Context(), f.A)
	require.NoError(t, err)
	assert.Contains(t, waiting, op, "the change still waits, in the store")
}

// A merge the gate refuses writes nothing: the change-set was never
// approved, so what it releases still waits and none of it is in force.
func TestReviewChangeSet_AMergeTheGateRefusesPutsNothingInForce(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pManager, banned("c-cs-gate", "gateword"))

	status, body := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/changesets/"+out.ChangesetID+"/merge", nil)
	assert.Equal(t, http.StatusConflict, status, string(body))
	assert.Empty(t, env.termStatus(t, "c-cs-gate"), "nothing comes into force")
	assert.NotNil(t, waitingSuggestion(t, env, f, pAdmin, op)["approval"], "the change still waits")
	stillWaits(t, env, f, op)
	cs, _ := changeSet(t, ks, out.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetInReview, cs.Status)
}

// In a team, the author of a change-set neither approves nor merges it, and
// their refused merge leaves what it releases waiting.
func TestReviewChangeSet_TheAuthorDoesNotMergeTheirOwn(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pAdmin, banned("c-cs-own", "ownword"))
	base := "/api/v1/test/changesets/" + out.ChangesetID

	status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
	require.Equal(t, http.StatusForbidden, status, string(body))
	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
	assert.Equal(t, http.StatusConflict, status, string(body))
	assert.Empty(t, env.termStatus(t, "c-cs-own"), "nothing comes into force")
	assert.NotNil(t, waitingSuggestion(t, env, f, pManager, op)["approval"], "the change still waits")
	stillWaits(t, env, f, op)
}

// Only the author, the person a tool acted for, or a reviewer withdraws
// what a change-set releases. Another member who manages terms is refused.
func TestReviewChangeSet_OnlyTheAuthorOrAReviewerAbandonsIt(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pManager, banned("c-cs-who", "whoword"))
	abandon := (*Server).HandleAbandonChangeSet
	termsOnly := platauth.PermViewContent | platauth.PermManageTerms

	assert.Equal(t, http.StatusForbidden, changeSetAs(t, env, matrixTranslator, termsOnly, out.ChangesetID, abandon))
	cs, _ := changeSet(t, ks, out.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetInReview, cs.Status, "the refused abandon changes nothing")
	assert.NotNil(t, waitingSuggestion(t, env, f, pAdmin, op)["approval"], "the change still waits")
	stillWaits(t, env, f, op)

	assert.Equal(t, http.StatusOK, changeSetAs(t, env, matrixManager, termsOnly, out.ChangesetID, abandon), "the author withdraws their own")
	cs, _ = changeSet(t, ks, out.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status)
}

// A rejection withdraws what waits too, so it needs the review permission.
func TestReviewChangeSet_ARejectionNeedsTheReviewPermission(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pManager, banned("c-cs-rej", "rejword"))
	reject := (*Server).HandleRejectChangeSet

	assert.Equal(t, http.StatusForbidden, changeSetAs(t, env, matrixTranslator, platauth.PermViewContent|platauth.PermManageTerms, out.ChangesetID, reject))
	cs, _ := changeSet(t, ks, out.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetInReview, cs.Status)
	assert.NotNil(t, waitingSuggestion(t, env, f, pAdmin, op)["approval"], "the change still waits")
	stillWaits(t, env, f, op)
}

// A merge is one step: when the change-set's own operations cannot apply,
// what its releases hold stays waiting too, and none of it is in force. The
// release is written first in the merge's transaction, so a conflict found
// after it shows the rollback.
func TestReviewChangeSet_AMergeThatFailsReleasesNothing(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pManager, banned("c-cs-both", "bothword"))
	// An edit pinned to a revision the concept never reached conflicts.
	payload, err := json.Marshal(knowledge.ConceptCreatePayload{Concept: termtypes.Concept{ID: "c-cs-pinned",
		Terms: []termtypes.Term{{Text: "pinned", Locale: "en", Status: model.TermApproved}}}})
	require.NoError(t, err)
	require.NoError(t, ks.AppendOp(t.Context(), &knowledge.ChangeSetOp{
		WorkspaceID: "test-ws", ChangesetID: out.ChangesetID, Op: knowledge.OpConceptCreate, Payload: payload, CreatedBy: "manager", BaseRev: 7,
	}))

	base := "/api/v1/test/changesets/" + out.ChangesetID
	status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
	assert.Equal(t, http.StatusConflict, status, string(body))
	assert.Contains(t, string(body), "conflicts")
	var answer map[string]any
	require.NoError(t, json.Unmarshal(body, &answer))
	assert.NotContains(t, answer, "applied", "nothing was applied")
	assert.NotContains(t, answer, "applied_ops", "nothing was applied")
	assert.Empty(t, env.termStatus(t, "c-cs-both"), "the release did not take effect")
	assert.NotNil(t, waitingSuggestion(t, env, f, pAdmin, op)["approval"], "the change still waits")
	stillWaits(t, env, f, op)
}

// An abandoned change-set does not merge, and its merge puts nothing in
// force: the abandon withdrew what it held, and the merge changes nothing.
func TestReviewChangeSet_AnAbandonedChangeSetDoesNotMerge(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pManager, banned("c-cs-left", "leftword"))
	base := "/api/v1/test/changesets/" + out.ChangesetID
	status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/abandon", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	_, _, before, err := env.s.projectWaiting(t.Context(), f.A)
	require.NoError(t, err)
	require.NotContains(t, before, op, "the abandon withdrew it")

	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
	assert.Equal(t, http.StatusConflict, status, string(body))
	assert.Empty(t, env.termStatus(t, "c-cs-left"), "nothing comes into force")
	cs, _ := changeSet(t, ks, out.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status)
}

// approvedBy records an approval of the change-set id by reviewer, as one
// recorded on another route would be, and marks the change-set approved.
func approvedBy(t *testing.T, ks *fakeKnowledgeStore, id, reviewer string) {
	t.Helper()
	require.NoError(t, ks.AddReview(t.Context(), &knowledge.ChangeSetReview{
		WorkspaceID: "test-ws", ChangesetID: id, Reviewer: reviewer,
		Verdict: knowledge.VerdictApprove, Basis: knowledge.BasisPeer,
	}))
	if cs, _ := changeSet(t, ks, id); cs.Status != knowledge.ChangeSetApproved {
		require.NoError(t, ks.SetChangeSetStatus(t.Context(), "test-ws", id, knowledge.ChangeSetApproved))
	}
}

// ownerPushes pushes, with the workspace owner's own token, a terms write
// putting c in project A, and returns the operation.
func ownerPushes(t *testing.T, env *matrixEnv, f *matrixFixture, c termtypes.Concept) string {
	t.Helper()
	op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		projector.TermsChange{PutConcepts: []termtypes.Concept{c}}))
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	name := workspace.SegmentName("mxowner", op.ID)
	rec := serve(t, env.s, http.MethodPost, "/api/v1/test/"+f.A+"/context/objects", env.owner,
		apiclient.ContextObjectBatch{Objects: []apiclient.ContextObjectWire{{Name: name, Data: data}}})
	require.Less(t, rec.Code, 300, rec.Body.String())
	return op.ID
}

// The member a tool acted for is an author of the change-set the tool's
// push opens to release what that member sent: they neither approve it nor
// count as its reviewer at the merge.
func TestReviewChangeSet_TheMemberAToolActedForDoesNotApproveIt(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	op := ownerPushes(t, env, f, banned("c-cs-tool", "toolword"))
	_, out := pushWaiting(t, env, f, pTool, banned("c-cs-tool-2", "toolsuggestion"))
	cs, _ := changeSet(t, ks, out.ChangesetID)
	require.NotEqual(t, matrixOwner, cs.CreatedBy, "the tool opened the change-set")
	base := "/api/v1/test/changesets/" + out.ChangesetID

	rec := serve(t, env.s, http.MethodPost, base+"/approve", env.owner, map[string]any{})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	approvedBy(t, ks, out.ChangesetID, matrixOwner)
	status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
	assert.Equal(t, http.StatusConflict, status, string(body))
	assert.Empty(t, env.termStatus(t, "c-cs-tool"), "nothing comes into force")
	stillWaits(t, env, f, op)
}

// The member who sent an operation a change-set releases is its author,
// whoever the change-set and its operations name as their author.
func TestReviewChangeSet_TheSenderOfAReleasedChangeIsItsAuthor(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pAdmin, banned("c-cs-sender", "senderword"))
	base := "/api/v1/test/changesets/" + out.ChangesetID
	ks.changesets[fakeKey("test-ws", out.ChangesetID)].CreatedBy = "someone-else"
	ops, err := ks.ListOps(t.Context(), "test-ws", out.ChangesetID)
	require.NoError(t, err)
	for _, o := range ops {
		o.CreatedBy = "someone-else"
	}

	status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
	assert.Equal(t, http.StatusForbidden, status, string(body))

	approvedBy(t, ks, out.ChangesetID, matrixAdmin)
	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
	assert.Equal(t, http.StatusConflict, status, string(body))
	assert.Empty(t, env.termStatus(t, "c-cs-sender"), "nothing comes into force")
	stillWaits(t, env, f, op)
}
