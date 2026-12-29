package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// proposeWithEdit is proposeKeeps whose push also proposed an edit of the
// terms, which forbids word under concept id. Both wait in one change-set, as
// after a kapi push.
func proposeWithEdit(t *testing.T, env *matrixEnv, f *matrixFixture, ks *fakeKnowledgeStore, id, word string, terms ...string) (rules []string, changeSetID string) {
	t.Helper()
	rules, changeSetID = proposeKeeps(t, env, f, terms...)
	cs, _ := changeSet(t, ks, changeSetID)
	_, author, onBehalf, ok := knowledge.PushOriginOf(cs.Origin)
	require.True(t, ok)
	release, err := env.s.waitingRelease(t.Context(), admission.Project{ID: f.A, Key: f.KeyA}, matrixManager)
	require.NoError(t, err)
	require.NotNil(t, release)
	payload, err := json.Marshal(knowledge.ConceptCreatePayload{Concept: banned(id, word)})
	require.NoError(t, err)
	out, err := env.s.proposeChangeSet(t.Context(), f.A, author, onBehalf, env.s.ownOrigin(), release, &apiclient.TermsEdits{
		Proposal: &apiclient.TermsProposal{Name: "kapi push", Ops: []apiclient.ChangeSetOpInput{{Op: string(knowledge.OpConceptCreate), Payload: payload}}},
	})
	require.NoError(t, err)
	require.NotEqual(t, changeSetID, out.ChangesetID)
	_, ops := changeSet(t, ks, out.ChangesetID)
	require.Len(t, ops, 2, "the edit and the release")
	return rules, out.ChangesetID
}

// pushAnswer pushes, as p, an answer to rule id from a checkout.
func pushAnswer(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, kind contextop.Kind, id string) ContextObjectsPushResponse {
	t.Helper()
	at := time.Now()
	raw, err := json.Marshal(map[string]any{
		"actor": optypes.Actor{Kind: optypes.ActorPerson, Name: payloadActor(p)}, "target": id,
	})
	require.NoError(t, err)
	op := workspace.Op{ID: workspace.NewOpID(at, id), Project: f.KeyA, Kind: contextop.OpKindPrefix + string(kind), At: at, Payload: raw}
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	name := workspace.SegmentName(pushedWriter(p), op.ID)
	f.pushed = append(f.pushed, name)
	status, body := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/objects",
		apiclient.ContextObjectBatch{Objects: []apiclient.ContextObjectWire{{Name: name, Data: data}}})
	require.Less(t, status, 300, string(body))
	var out ContextObjectsPushResponse
	if status != http.StatusNoContent {
		require.NoError(t, json.Unmarshal(body, &out))
	}
	return out
}

// answersFromAnywhere are the ways a reviewer answers a rule: in the web app,
// and in a checkout that pushes the answer.
var answersFromAnywhere = map[string]func(t *testing.T, env *matrixEnv, f *matrixFixture, id string){
	"kept on Decide": func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) {
		answerRule(t, env, f, pAdmin, id, ruleAnswerKeep)
	},
	"dropped on Decide": func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) {
		answerRule(t, env, f, pAdmin, id, ruleAnswerDrop)
	},
	"dropped in a checkout": func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) {
		pushAnswer(t, env, f, pAdmin, contextop.KindDrop, id)
	},
}

// A change-set holds two kept rules and an edit of the terms. An answer to one
// of the rules takes that rule out, and the edit stays in review beside the
// other rule.
func TestReviewChangeSet_AnAnswerLeavesTheEditsInReview(t *testing.T) {
	for name, answer := range answersFromAnywhere {
		t.Run(name, func(t *testing.T) {
			env, f, ks := changeSetEnv(t)
			rules, changeSetID := proposeWithEdit(t, env, f, ks, "c-edit", "editword", "mx-edit-answered", "mx-edit-left")
			answer(t, env, f, rules[0])

			old, oldOps := changeSet(t, ks, changeSetID)
			require.Equal(t, knowledge.ChangeSetSuperseded, old.Status)
			renewed, ops := changeSet(t, ks, old.SupersededBy)
			require.Equal(t, knowledge.ChangeSetInReview, renewed.Status)
			assert.Equal(t, old.Name, renewed.Name)
			assert.Equal(t, old.CreatedBy, renewed.CreatedBy)
			require.Len(t, ops, 2)
			assert.Equal(t, oldOps[0].Op, ops[0].Op)
			assert.JSONEq(t, string(oldOps[0].Payload), string(ops[0].Payload), "the edit is as it was proposed")
			assert.Equal(t, oldOps[0].BaseRev, ops[0].BaseRev)
			releases, err := knowledge.LogReleases(ops)
			require.NoError(t, err)
			require.Len(t, releases, 1)
			for _, change := range releases[0].Changes {
				assert.NotContains(t, change.After, "mx-edit-answered")
			}

			approveAndMerge(t, env, f, pAdmin, renewed.ID)
			assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rules[1]))
			assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-edit"))
		})
	}
}

// An answer to the only rule of a change-set leaves its edit of the terms in
// review alone.
func TestReviewChangeSet_AnAnswerToTheOnlyRuleLeavesTheEdits(t *testing.T) {
	for name, answer := range answersFromAnywhere {
		t.Run(name, func(t *testing.T) {
			env, f, ks := changeSetEnv(t)
			rules, changeSetID := proposeWithEdit(t, env, f, ks, "c-edit-only", "onlyword", "mx-edit-only")
			answer(t, env, f, rules[0])

			old, _ := changeSet(t, ks, changeSetID)
			require.Equal(t, knowledge.ChangeSetSuperseded, old.Status)
			renewed, ops := changeSet(t, ks, old.SupersededBy)
			require.Equal(t, knowledge.ChangeSetInReview, renewed.Status)
			require.Len(t, ops, 1)
			assert.Equal(t, knowledge.OpConceptCreate, ops[0].Op)

			approveAndMerge(t, env, f, pAdmin, renewed.ID)
			assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-edit-only"))
		})
	}
}

// A change-set closes when its only rule is answered and the terms already say
// what its edit says.
func TestReviewChangeSet_AnAnswerClosesOneWhoseEditsAreInForce(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	rules, changeSetID := proposeWithEdit(t, env, f, ks, "c-edit-held", "heldword", "mx-edit-held")
	theirs, _ := pushWaiting(t, env, f, pAdmin, banned("c-edit-held", "heldword"))
	status, refusal := keepShown(t, env, f, pManager, theirs, shownOf(t, waitingSuggestion(t, env, f, pManager, theirs)))
	require.Equal(t, http.StatusNoContent, status, refusal.Error)
	cs, _ := changeSet(t, ks, changeSetID)
	require.Equal(t, knowledge.ChangeSetInReview, cs.Status, "it still holds the rule")

	answerRule(t, env, f, pAdmin, rules[0], ruleAnswerDrop)
	cs, _ = changeSet(t, ks, changeSetID)
	assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status)
}

// An answer to another rule leaves a change-set and its approval as they are.
func TestReviewChangeSet_AnAnswerElsewhereLeavesAnApproval(t *testing.T) {
	for _, edit := range []bool{false, true} {
		t.Run(map[bool]string{false: "rules alone", true: "rules and an edit"}[edit], func(t *testing.T) {
			env, f, ks := changeSetEnv(t)
			var changeSetID string
			if edit {
				_, changeSetID = proposeWithEdit(t, env, f, ks, "c-edit-approved", "approvedword", "mx-approved")
			} else {
				_, changeSetID = proposeKeeps(t, env, f, "mx-approved")
			}
			base := "/api/v1/test/changesets/" + changeSetID
			status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
			require.Equal(t, http.StatusOK, status, string(body))

			first, other := pushWaiting(t, env, f, pAdmin, banned("c-elsewhere", "elsewhereword"))
			require.NotEqual(t, changeSetID, other.ChangesetID)
			status, body = env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/"+f.A+"/terms/suggestions/"+first+"/drop", nil)
			require.Equal(t, http.StatusNoContent, status, string(body))

			answered, _ := changeSet(t, ks, other.ChangesetID)
			assert.Equal(t, knowledge.ChangeSetAbandoned, answered.Status)
			cs, _ := changeSet(t, ks, changeSetID)
			assert.Equal(t, knowledge.ChangeSetApproved, cs.Status, "its reviewer need not approve it again")
		})
	}
}

// An approval ends when one of the rules it is for is answered elsewhere: a new
// change-set, which waits for approval, replaces the approved one.
func TestReviewChangeSet_AnAnswerEndsAnApproval(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	rules, changeSetID := proposeWithEdit(t, env, f, ks, "c-edit-ended", "endedword", "mx-ended-answered", "mx-ended-left")
	base := "/api/v1/test/changesets/" + changeSetID
	status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
	require.Equal(t, http.StatusOK, status, string(body))

	answerRule(t, env, f, pAdmin, rules[0], ruleAnswerDrop)
	old, _ := changeSet(t, ks, changeSetID)
	require.Equal(t, knowledge.ChangeSetSuperseded, old.Status)
	renewed, ops := changeSet(t, ks, old.SupersededBy)
	assert.Equal(t, knowledge.ChangeSetInReview, renewed.Status)
	assert.Len(t, ops, 2)
	approveAndMerge(t, env, f, pAdmin, renewed.ID)
	assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-edit-ended"))
}

// A pushed answer has the same result for a change-set as the same answer in
// the web app, and one that stands as a suggestion settles nothing.
func TestReviewChangeSet_APushedAnswerSettlesIt(t *testing.T) {
	t.Run("one of two rules", func(t *testing.T) {
		env, f, ks := changeSetEnv(t)
		rules, changeSetID := proposeKeeps(t, env, f, "mx-pushed-answered", "mx-pushed-left")
		pushAnswer(t, env, f, pAdmin, contextop.KindDrop, rules[0])
		old, _ := changeSet(t, ks, changeSetID)
		require.Equal(t, knowledge.ChangeSetSuperseded, old.Status)
		approveAndMerge(t, env, f, pAdmin, old.SupersededBy)
		assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rules[1]))
		assert.Equal(t, optypes.StatusDropped, env.ruleStatus(t, f.A, rules[0]))
	})
	t.Run("the only rule", func(t *testing.T) {
		env, f, ks := changeSetEnv(t)
		rules, changeSetID := proposeKeeps(t, env, f, "mx-pushed-only")
		pushAnswer(t, env, f, pAdmin, contextop.KindDrop, rules[0])
		cs, _ := changeSet(t, ks, changeSetID)
		assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status)
	})
	t.Run("without the right to review", func(t *testing.T) {
		env, f, ks := changeSetEnv(t)
		rules, changeSetID := proposeKeeps(t, env, f, "mx-pushed-held")
		pushAnswer(t, env, f, pTranslator, contextop.KindDrop, rules[0])
		cs, _ := changeSet(t, ks, changeSetID)
		assert.Equal(t, knowledge.ChangeSetInReview, cs.Status)
		approveAndMerge(t, env, f, pAdmin, changeSetID)
		assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rules[0]))
	})
}

// The worker stores the answers of a content push and tells the server, which
// brings the open change-sets up to them. The event may arrive twice.
func TestPushedChangeSet_AnAnswerOfAContentPushSettlesIt(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	rules, changeSetID := proposeKeeps(t, env, f, "mx-worker-answered", "mx-worker-left")
	at := time.Now()
	drop := workspace.Op{ID: workspace.NewOpID(at, rules[1]), Project: f.KeyA, Kind: contextop.OpKindPrefix + string(contextop.KindDrop), At: at,
		Payload: []byte(`{"actor":{"kind":"person","name":"` + matrixAdmin + `"},"target":"` + rules[0] + `"}`)}
	_, settled, err := env.s.admitPush(t.Context(), f.A, f.KeyA, principal.Principal{
		Kind: principal.Person, UserID: matrixAdmin, WorkspaceID: "test-ws", ProjectID: f.A, Project: platauth.PermAll, Workspace: platauth.PermAll,
	}, admission.Batch{Ops: []workspace.Op{drop}, Pushed: true})
	require.NoError(t, err)
	require.Len(t, settled, 1)
	cs, _ := changeSet(t, ks, changeSetID)
	require.Equal(t, knowledge.ChangeSetInReview, cs.Status)

	ev := platev.Event{
		ID: "evt-answered", Type: platev.EventContextAnswered, Source: pushWorkerSource,
		ProjectID: f.A, WorkspaceID: "test-ws", Actor: matrixAdmin, Data: map[string]string{"workspace_slug": "test"},
	}
	require.NoError(t, env.s.handlePushedChangeSet(ev))
	old, _ := changeSet(t, ks, changeSetID)
	require.Equal(t, knowledge.ChangeSetSuperseded, old.Status)
	require.NoError(t, env.s.handlePushedChangeSet(ev))
	renewed, _ := changeSet(t, ks, old.SupersededBy)
	assert.Equal(t, knowledge.ChangeSetInReview, renewed.Status, "the second delivery leaves it as it is")
}

// A checkout that sends its context alone (kapi context sync) says nothing of
// the terms it proposed before, so their edits stay in review beside what waits
// now.
func TestReviewChangeSet_ALogOnlyPushKeepsTheEdits(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	_, changeSetID := proposeWithEdit(t, env, f, ks, "c-edit-synced", "syncedword", "mx-edit-synced")
	_, out := pushWaiting(t, env, f, pManager, banned("c-edit-later", "laterword"))
	require.NotEqual(t, changeSetID, out.ChangesetID)
	_, before := changeSet(t, ks, changeSetID)
	renewed, ops := changeSet(t, ks, out.ChangesetID)
	require.Equal(t, knowledge.ChangeSetInReview, renewed.Status)
	require.Len(t, ops, 2, "the edit and the release")
	assert.Equal(t, before[0].Op, ops[0].Op)
	assert.JSONEq(t, string(before[0].Payload), string(ops[0].Payload))
	approveAndMerge(t, env, f, pAdmin, renewed.ID)
	assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-edit-synced"))
	assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-edit-later"))
}

// A change-set that also holds another member's edit stays as it is. In a new
// one that edit would have the name of the member who pushed, and its writer
// could approve it.
func TestReviewChangeSet_AnAnswerLeavesOneOfTwoAuthors(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	rules, changeSetID := proposeWithEdit(t, env, f, ks, "c-edit-two", "twoauthors", "mx-two-answered", "mx-two-left")
	stored, err := ks.ListOps(t.Context(), "test-ws", changeSetID)
	require.NoError(t, err)
	stored[0].CreatedBy = matrixAdmin
	open := len(ks.changesets)

	answerRule(t, env, f, pAdmin, rules[0], ruleAnswerDrop)
	cs, _ := changeSet(t, ks, changeSetID)
	assert.Equal(t, knowledge.ChangeSetInReview, cs.Status)
	assert.Len(t, ks.changesets, open)
}

// kapi push sends an edit of a term twice, in its log and as an edit of the
// change. A dropped term takes both out of review, so a merge of what is left
// does not put it in force.
func TestReviewChangeSet_ADroppedTermTakesItsEditWithIt(t *testing.T) {
	env, f := writerEnv(t)
	at := checkout{f.A, f.KeyA, pManager}
	first := env.pushTwice(t, f, at, create(banned("c-twice-dropped", "droppedword")), create(banned("c-twice-left", "leftword")))
	drop := func(changeSetID, word string) {
		t.Helper()
		stored, err := env.s.KnowledgeStore.ListOps(t.Context(), "test-ws", changeSetID)
		require.NoError(t, err)
		releases, err := knowledge.LogReleases(changeSetOpValues(stored))
		require.NoError(t, err)
		require.Len(t, stored, len(releases[0].Ops)+1, "an edit for each operation")
		for _, op := range releases[0].Ops {
			if strings.Contains(fmt.Sprint(waitingSuggestion(t, env, f, pAdmin, op)), word) {
				env.ask(t, pAdmin, f, http.MethodPost, "/"+f.A+"/terms/suggestions/"+op+"/drop", nil, nil)
				return
			}
		}
		t.Fatalf("%q does not wait in %s", word, changeSetID)
	}

	drop(first.ID, "droppedword")
	left := env.waitingChange(t, at)
	require.NotEqual(t, first.ID, left.ID)
	status, res := env.approveAndMerge(t, pAdmin, f, left)
	require.Equal(t, http.StatusOK, status, "%+v", res)
	assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-twice-left"))
	assert.Empty(t, env.termStatus(t, "c-twice-dropped"))

	last := env.pushTwice(t, f, at, create(banned("c-twice-only", "onlyword")))
	drop(last.ID, "onlyword")
	held, err := env.s.KnowledgeStore.GetChangeSet(t.Context(), "test-ws", last.ID)
	require.NoError(t, err)
	assert.Equal(t, knowledge.ChangeSetAbandoned, held.Status, "nothing of it is left")
}
