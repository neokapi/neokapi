package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// changeSetEnv is a matrix environment whose server keeps change-sets.
func changeSetEnv(t *testing.T) (*matrixEnv, *matrixFixture, *fakeKnowledgeStore) {
	t.Helper()
	env := newMatrixEnv(t, backendPostgres)
	ks := newFakeKnowledgeStore()
	env.s.KnowledgeStore = ks
	return env, env.fixture(t), ks
}

// banned is a concept that forbids words, in English.
func banned(id string, words ...string) termtypes.Concept {
	c := termtypes.Concept{ID: id}
	for _, w := range words {
		c.Terms = append(c.Terms, termtypes.Term{Text: w, Locale: "en", Status: model.TermForbidden})
	}
	return c
}

// pushTerms pushes, as p, a terms write putting c in project A, and returns
// the operation and what the push answered of the change-set its change
// waits in, nil when nothing waits.
func pushTerms(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, c termtypes.Concept) (string, *venue.PushTermsOutcome) {
	t.Helper()
	op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		projector.TermsChange{PutConcepts: []termtypes.Concept{c}}))
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	name := workspace.SegmentName(pushedWriter(p), op.ID)
	f.pushed = append(f.pushed, name)
	status, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/objects",
		apiclient.ContextObjectBatch{Objects: []apiclient.ContextObjectWire{{Name: name, Data: data}}})
	require.Less(t, status, 300, string(raw))
	if status == http.StatusNoContent {
		return op.ID, nil
	}
	var out ContextObjectsPushResponse
	require.NoError(t, json.Unmarshal(raw, &out))
	return op.ID, out.Terms
}

// pushWaiting is pushTerms for a change that waits.
func pushWaiting(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, c termtypes.Concept) (string, *venue.PushTermsOutcome) {
	t.Helper()
	op, out := pushTerms(t, env, f, p, c)
	require.NotNil(t, out, "the push names the change-set its change waits in")
	return op, out
}

// changeSet is the change-set id of the fake store, with its operations.
func changeSet(t *testing.T, ks *fakeKnowledgeStore, id string) (*knowledge.ChangeSet, []knowledge.ChangeSetOp) {
	t.Helper()
	cs, err := ks.GetChangeSet(t.Context(), "test-ws", id)
	require.NoError(t, err)
	require.NotNil(t, cs)
	ops, err := ks.ListOps(t.Context(), "test-ws", id)
	require.NoError(t, err)
	return cs, changeSetOpValues(ops)
}

// A push whose governed terms wait names the change-set they wait in and
// the terms. The author's later push replaces that change-set with one that
// holds everything of theirs that waits; a push that adds nothing leaves it
// as it is; another author's push opens a change-set of its own.
func TestReviewChangeSet_OnePerAuthorAndProject(t *testing.T) {
	env, f, ks := changeSetEnv(t)

	_, first := pushWaiting(t, env, f, pManager, banned("c-cs-one", "oneword"))
	require.NotEmpty(t, first.ChangesetID)
	assert.Equal(t, []string{"oneword"}, first.Waiting)
	cs, ops := changeSet(t, ks, first.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetInReview, cs.Status)
	releases, err := knowledge.LogReleases(ops)
	require.NoError(t, err)
	require.Len(t, releases, 1)
	assert.Len(t, releases[0].Ops, 1)

	_, second := pushWaiting(t, env, f, pManager, banned("c-cs-two", "twoword"))
	require.NotEqual(t, first.ChangesetID, second.ChangesetID)
	assert.ElementsMatch(t, []string{"oneword", "twoword"}, second.Waiting)
	old, _ := changeSet(t, ks, first.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetSuperseded, old.Status, "the author's open change-set is replaced, never duplicated")
	_, ops = changeSet(t, ks, second.ChangesetID)
	releases, err = knowledge.LogReleases(ops)
	require.NoError(t, err)
	require.Len(t, releases, 1)
	assert.Len(t, releases[0].Ops, 2)

	// A push of an ordinary term leaves what waits as it is.
	plain := termtypes.Concept{ID: "c-cs-plain", Terms: []termtypes.Term{{Text: "plainword", Locale: "en"}}}
	_, again := pushWaiting(t, env, f, pManager, plain)
	assert.Equal(t, second.ChangesetID, again.ChangesetID)
	assert.True(t, again.ChangesetUnchanged, "what waits is unchanged")

	_, other := pushWaiting(t, env, f, pAdmin, banned("c-cs-other", "otherword"))
	assert.NotEqual(t, second.ChangesetID, other.ChangesetID)
	still, _ := changeSet(t, ks, second.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetInReview, still.Status, "another author's push leaves this one open")
}

// Merging the change-set puts what waits in force, once another member
// approved it. Its author may not approve it.
func TestReviewChangeSet_TheMergePutsTheChangeInForce(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pManager, banned("c-cs-merge", "mergeword"))
	base := "/api/v1/test/changesets/" + out.ChangesetID

	status, body := env.send(t, pManager, f, http.MethodPost, base+"/approve", env.shown(t, base))
	assert.GreaterOrEqual(t, status, 400, "its author may not approve it: %s", body)
	assert.Empty(t, env.termStatus(t, "c-cs-merge"))

	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-cs-merge"), "the merge puts the waiting change in force")
	assert.False(t, listed(t, env, f, op), "nothing waits any more")
}

// A merge holds only while the waiting change is what the change-set
// proposed. When the same term changes after the reviewer approved the
// change-set, the approved one no longer merges: it shows what it changes now
// and waits for another approval. One that nobody has approved shows it at once.
func TestReviewChangeSet_AMergeOfAMovedChangeIsRefused(t *testing.T) {
	for _, approved := range []bool{true, false} {
		t.Run(map[bool]string{true: "approved", false: "in review"}[approved], func(t *testing.T) {
			env, f := writerEnv(t)
			other, _ := pushWaiting(t, env, f, pAdmin, banned("c-cs-moved", "movedword", "laterword"))
			_, first := pushWaiting(t, env, f, pManager, banned("c-cs-moved", "movedword"))
			base := "/api/v1/test/changesets/" + first.ChangesetID
			before := env.shown(t, base)
			if approved {
				status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", before)
				require.Equal(t, http.StatusOK, status, string(body))
			}

			status, refusal := keepShown(t, env, f, pManager, other, shownOf(t, waitingSuggestion(t, env, f, pManager, other)))
			require.Equal(t, http.StatusNoContent, status, refusal.Error)

			if approved {
				status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
				assert.Equal(t, http.StatusConflict, status, string(body))
			}
			assert.NotEqual(t, before, env.shown(t, base), "it shows what it changes now")
			status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", before)
			assert.Equal(t, http.StatusConflict, status, string(body))

			held, err := env.s.KnowledgeStore.GetChangeSet(t.Context(), "test-ws", first.ChangesetID)
			require.NoError(t, err)
			require.Equal(t, knowledge.ChangeSetInReview, held.Status)
			status, res := env.approveAndMerge(t, pAdmin, f, held)
			require.Equal(t, http.StatusOK, status, "%+v", res)
			assert.Equal(t, []string{"movedword"}, env.wordsOf(t, "c-cs-moved"))
		})
	}
}

// wordsOf are the terms of a concept in force.
func (env *matrixEnv) wordsOf(t *testing.T, id string) []string {
	t.Helper()
	held, _, ok := env.conceptRow(t, id)
	require.True(t, ok)
	var out []string
	for _, term := range held.Terms {
		out = append(out, term.Text)
	}
	return out
}

// A change-set whose rule is overtaken by a later edit that is approved has
// nothing left to put in force, so it closes, and a merge of it is refused.
func TestReviewChangeSet_AnOvertakenChangeCloses(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	_, first := pushWaiting(t, env, f, pManager, banned("c-cs-late", "lateword"))
	base := "/api/v1/test/changesets/" + first.ChangesetID
	status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
	require.Equal(t, http.StatusOK, status, string(body))

	closed := make(chan platev.Event, 2)
	env.s.EventBus.Subscribe(knowledge.EventChangeSetAbandoned, func(ev platev.Event) { closed <- ev })
	later, _ := pushWaiting(t, env, f, pAdmin, banned("c-cs-late", "lateword", "laterword"))
	status, refusal := keepShown(t, env, f, pManager, later, shownOf(t, waitingSuggestion(t, env, f, pManager, later)))
	require.Equal(t, http.StatusNoContent, status, refusal.Error)

	cs, _ := changeSet(t, ks, first.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status)
	// The change that held the later edit closes too, with all of it approved.
	ids := map[string]bool{}
	for range 2 {
		ev := <-closed
		ids[ev.Data["changeset_id"]] = true
		assert.NotEmpty(t, ev.Data["nothing_left"], "nobody withdrew it")
	}
	assert.True(t, ids[first.ChangesetID])
	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
	assert.Equal(t, http.StatusConflict, status, string(body))
	for _, cs := range ks.changesets {
		assert.NotEqual(t, knowledge.ChangeSetInReview, cs.Status, "nothing is proposed that changes nothing")
	}
}

// pushedOpOf is the first log operation change-set id releases.
func pushedOpOf(t *testing.T, ks *fakeKnowledgeStore, id string) (string, knowledge.LogReleasePayload) {
	t.Helper()
	_, ops := changeSet(t, ks, id)
	releases, err := knowledge.LogReleases(ops)
	require.NoError(t, err)
	require.NotEmpty(t, releases)
	require.NotEmpty(t, releases[0].Ops)
	return releases[0].Ops[0], releases[0]
}

// Abandoning the change-set stops what it held from waiting: the change
// stays a suggestion nobody decided, and it is not in force.
func TestReviewChangeSet_AbandoningItWithdrawsTheChange(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pManager, banned("c-cs-gone", "goneword"))
	status, body := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/changesets/"+out.ChangesetID+"/abandon", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	cs, _ := changeSet(t, ks, out.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status)
	assert.Nil(t, waitingSuggestion(t, env, f, pAdmin, op)["approval"], "the change no longer waits")
	assert.Empty(t, env.termStatus(t, "c-cs-gone"))
}

// Approving what waits on the project's suggestions retires the change-set
// that held only it: nothing is left to merge.
func TestReviewChangeSet_AnApprovalElsewhereRetiresIt(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pManager, banned("c-cs-else", "elseword"))
	status, refusal := keepShown(t, env, f, pAdmin, op, shownOf(t, waitingSuggestion(t, env, f, pAdmin, op)))
	require.Equal(t, http.StatusNoContent, status, refusal.Error)
	cs, _ := changeSet(t, ks, out.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status)
}

// A client may not propose a release of waiting operations.
func TestReviewChangeSet_NoClientProposesARelease(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	status, body := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/changesets", map[string]any{"name": "mine"})
	require.Equal(t, http.StatusCreated, status, string(body))
	var cs knowledge.ChangeSet
	require.NoError(t, json.Unmarshal(body, &cs))
	status, body = env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/changesets/"+cs.ID+"/ops", map[string]any{
		"op": knowledge.OpLogRelease, "payload": knowledge.LogReleasePayload{ProjectID: f.A, Ops: []string{"x"}, Digest: "d"},
	})
	assert.Equal(t, http.StatusBadRequest, status, string(body))
}

// Keeping a suggestion that changes a governed rule needs the review
// permission, as merging a governed change-set does.
func TestTermsSuggestionKeep_AGovernedSuggestionNeedsTheReviewPermission(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	op, out := pushTerms(t, env, f, pTranslator, banned("c-plain-ban", "plainban"))
	assert.Nil(t, out, "a translator's write is a plain suggestion, and no change-set holds it")
	assert.Nil(t, waitingSuggestion(t, env, f, pAdmin, op)["approval"])

	require.NoError(t, env.s.AuthStore.SetWorkspaceRoleOverride(t.Context(), "test-ws", platauth.RoleAdmin, platauth.PermAll&^reviewPermission))
	status, refusal := keepSuggestion(t, env, f, pAdmin, op)
	assert.Equal(t, http.StatusForbidden, status, refusal.Error)
	assert.Empty(t, env.termStatus(t, "c-plain-ban"))
}

// listed reports whether project A lists the suggestion op.
func listed(t *testing.T, env *matrixEnv, f *matrixFixture, op string) bool {
	t.Helper()
	status, raw := env.send(t, pAdmin, f, http.MethodGet, "/api/v1/test/"+f.A+"/terms/suggestions", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var list TermsSuggestionsResponse
	require.NoError(t, json.Unmarshal(raw, &list))
	for _, sg := range list.Suggestions {
		if sg.ID == op {
			return true
		}
	}
	return false
}

// appendCreate adds to change-set id an ordinary create of concept cid, as
// a push's own terms operations sit beside its release.
func appendCreate(t *testing.T, ks *fakeKnowledgeStore, id, cid string) {
	t.Helper()
	payload, err := json.Marshal(knowledge.ConceptCreatePayload{Concept: termtypes.Concept{ID: cid,
		Terms: []termtypes.Term{{Text: cid, Locale: "en", Status: model.TermApproved}}}})
	require.NoError(t, err)
	require.NoError(t, ks.AppendOp(t.Context(), &knowledge.ChangeSetOp{
		WorkspaceID: "test-ws", ChangesetID: id, Op: knowledge.OpConceptCreate, Payload: payload, CreatedBy: "manager",
	}))
}

// A change-set whose waiting change was approved on its own, exactly as the
// change-set proposed it, still merges the rest of what it holds.
func TestReviewChangeSet_AMergeSkipsAReleaseApprovedAsProposed(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pManager, banned("c-cs-done", "doneword"))
	appendCreate(t, ks, out.ChangesetID, "c-cs-beside")

	status, refusal := keepShown(t, env, f, pAdmin, op, shownOf(t, waitingSuggestion(t, env, f, pAdmin, op)))
	require.Equal(t, http.StatusNoContent, status, refusal.Error)
	cs, _ := changeSet(t, ks, out.ChangesetID)
	require.Equal(t, knowledge.ChangeSetInReview, cs.Status, "the change-set holds more than the release")

	base := "/api/v1/test/changesets/" + out.ChangesetID
	status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	cs, _ = changeSet(t, ks, out.ChangesetID)
	assert.Equal(t, knowledge.ChangeSetMerged, cs.Status)
	assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-cs-done"))
}

// A change-set whose waiting operations were settled other than as it
// proposed them (here, one approved without the other) is refused at merge.
func TestReviewChangeSet_AMergeOfAReleaseSettledOtherwiseIsRefused(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	first, _ := pushWaiting(t, env, f, pManager, banned("c-cs-half", "halfword"))
	_, out := pushWaiting(t, env, f, pManager, banned("c-cs-rest", "restword"))
	appendCreate(t, ks, out.ChangesetID, "c-cs-aside")

	status, refusal := keepShown(t, env, f, pAdmin, first, shownOf(t, waitingSuggestion(t, env, f, pAdmin, first)))
	require.Equal(t, http.StatusNoContent, status, refusal.Error)

	base := "/api/v1/test/changesets/" + out.ChangesetID
	status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
	assert.Equal(t, http.StatusConflict, status, string(body))
	assert.Empty(t, env.termStatus(t, "c-cs-rest"), "the other change still waits")
	assert.Empty(t, env.termStatus(t, "c-cs-aside"), "the refused merge changes nothing")
}

// A rejection declines what the change-set put in force: the change no
// longer waits, and the author's next push with no change opens no
// change-set.
func TestReviewChangeSet_ARejectionDeclinesWhatWaits(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	op, out := pushWaiting(t, env, f, pManager, banned("c-cs-no", "noword"))
	status, body := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/changesets/"+out.ChangesetID+"/reject", map[string]any{})
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Nil(t, waitingSuggestion(t, env, f, pAdmin, op)["approval"], "the change no longer waits")

	before := len(ks.changesets)
	_, again := pushTerms(t, env, f, pManager, termtypes.Concept{ID: "c-cs-plain2", Terms: []termtypes.Term{{Text: "plain2", Locale: "en"}}})
	assert.Nil(t, again, "nothing waits, so the push proposes nothing")
	assert.Len(t, ks.changesets, before)
}

// After an abandon, the author's next push with no change opens no
// change-set.
func TestReviewChangeSet_APushAfterAnAbandonOpensNone(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	_, out := pushWaiting(t, env, f, pManager, banned("c-cs-ab", "abword"))
	status, body := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/changesets/"+out.ChangesetID+"/abandon", nil)
	require.Equal(t, http.StatusOK, status, string(body))

	before := len(ks.changesets)
	_, again := pushTerms(t, env, f, pManager, termtypes.Concept{ID: "c-cs-plain3", Terms: []termtypes.Term{{Text: "plain3", Locale: "en"}}})
	assert.Nil(t, again)
	assert.Len(t, ks.changesets, before)
}

// Approving one of two waiting changes elsewhere replaces the change-set
// that released both with one that releases the other, which then merges.
func TestReviewChangeSet_APartApprovalRenewsTheChangeSet(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	first, _ := pushWaiting(t, env, f, pManager, banned("c-cs-p1", "partone"))
	_, out := pushWaiting(t, env, f, pManager, banned("c-cs-p2", "parttwo"))

	status, refusal := keepShown(t, env, f, pAdmin, first, shownOf(t, waitingSuggestion(t, env, f, pAdmin, first)))
	require.Equal(t, http.StatusNoContent, status, refusal.Error)
	old, _ := changeSet(t, ks, out.ChangesetID)
	require.Equal(t, knowledge.ChangeSetSuperseded, old.Status, "the change-set is renewed")
	require.NotEmpty(t, old.SupersededBy)

	renewed, ops := changeSet(t, ks, old.SupersededBy)
	assert.Equal(t, knowledge.ChangeSetInReview, renewed.Status)
	releases, err := knowledge.LogReleases(ops)
	require.NoError(t, err)
	require.Len(t, releases, 1)
	assert.Len(t, releases[0].Ops, 1, "it releases what still waits")

	base := "/api/v1/test/changesets/" + renewed.ID
	status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-cs-p2"))
}
