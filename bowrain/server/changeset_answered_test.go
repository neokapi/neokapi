package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
)

// answerRule answers the question about rule id on the Decide screen as p.
func answerRule(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, id, answer string) {
	t.Helper()
	status, body := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/rules/main/decide", ruleDecideRequest{ID: id, Answer: answer})
	require.Equal(t, http.StatusOK, status, string(body))
}

// rejectCard rejects the card of rule id on the context deck as p.
func rejectCard(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, id string) {
	t.Helper()
	card := deckCardWhere(t, deckAs(t, env, f, p), func(c contextDeckCard) bool { return c.Item.ID == id })
	status, body := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide",
		contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: deckActionReject})
	require.Equal(t, http.StatusOK, status, string(body))
}

// approveAndMerge approves and merges change-set id as p.
func approveAndMerge(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, id string) {
	t.Helper()
	base := "/api/v1/test/changesets/" + id
	status, body := env.send(t, p, f, http.MethodPost, base+"/approve", env.shown(t, base))
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = env.send(t, p, f, http.MethodPost, base+"/merge", nil)
	require.Equal(t, http.StatusOK, status, string(body))
}

// Two kept rules wait in one change-set and a reviewer answers one of them.
// The change-set is replaced by one that holds the other, which then merges,
// and the merge leaves the answer as the reviewer gave it.
func TestReviewChangeSet_AnAnswerToOneRuleRenewsIt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer func(t *testing.T, env *matrixEnv, f *matrixFixture, id string)
		kept   bool
	}{
		{"kept on Decide", func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) {
			answerRule(t, env, f, pAdmin, id, ruleAnswerKeep)
		}, true},
		{"dropped on Decide", func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) {
			answerRule(t, env, f, pAdmin, id, ruleAnswerDrop)
		}, false},
		{"rejected on the deck", func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) {
			rejectCard(t, env, f, pAdmin, id)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, f, ks := changeSetEnv(t)
			rules, changeSetID := proposeKeeps(t, env, f, "mx-rule-answered", "mx-rule-left")

			tc.answer(t, env, f, rules[0])

			old, _ := changeSet(t, ks, changeSetID)
			require.Equal(t, knowledge.ChangeSetSuperseded, old.Status, "the change-set is brought up to the answer")
			require.NotEmpty(t, old.SupersededBy)
			renewed, ops := changeSet(t, ks, old.SupersededBy)
			require.Equal(t, knowledge.ChangeSetInReview, renewed.Status)
			assert.Equal(t, old.CreatedBy, renewed.CreatedBy, "it stays its author's")
			releases, err := knowledge.LogReleases(ops)
			require.NoError(t, err)
			require.Len(t, releases, 1)
			for _, change := range releases[0].Changes {
				assert.NotContains(t, change.After, "mx-rule-answered", "what was answered is no longer in it")
			}
			_, asked := questionOn(t, env, f, pAdmin, rules[0])
			assert.False(t, asked, "an answered rule is not asked about")

			approveAndMerge(t, env, f, pAdmin, renewed.ID)
			assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rules[1]))
			if tc.kept {
				assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rules[0]))
			} else {
				assert.Equal(t, optypes.StatusDropped, env.ruleStatus(t, f.A, rules[0]), "a merge never brings back what a reviewer dropped")
			}
		})
	}
}

// An answer to the only rule a change-set holds leaves it nothing to merge,
// so it closes.
func TestReviewChangeSet_AnAnswerToItsOnlyRuleRetiresIt(t *testing.T) {
	for _, answer := range []string{ruleAnswerKeep, ruleAnswerDrop} {
		t.Run(answer, func(t *testing.T) {
			env, f, ks := changeSetEnv(t)
			rules, changeSetID := proposeKeeps(t, env, f, "mx-rule-only")
			answerRule(t, env, f, pAdmin, rules[0], answer)
			cs, _ := changeSet(t, ks, changeSetID)
			assert.Equal(t, knowledge.ChangeSetAbandoned, cs.Status)
		})
	}
}

// A dropped term suggestion that waited leaves its change-set too.
func TestReviewChangeSet_ADroppedSuggestionLeavesIt(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	first, _ := pushWaiting(t, env, f, pManager, banned("c-cs-dropped", "droppedword"))
	_, out := pushWaiting(t, env, f, pManager, banned("c-cs-stays", "staysword"))

	status, body := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/"+f.A+"/terms/suggestions/"+first+"/drop", nil)
	require.Equal(t, http.StatusNoContent, status, string(body))

	old, _ := changeSet(t, ks, out.ChangesetID)
	require.Equal(t, knowledge.ChangeSetSuperseded, old.Status)
	approveAndMerge(t, env, f, pAdmin, old.SupersededBy)
	assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-cs-stays"))
	assert.Empty(t, env.termStatus(t, "c-cs-dropped"), "the dropped term stays out")
}

// An answer by a member who may not decide stands as a suggestion. It
// settles nothing, so what a teammate proposed goes on waiting.
func TestReviewChangeSet_AnAnswerThatOnlySuggestsLeavesIt(t *testing.T) {
	env, f, ks := changeSetEnv(t)
	rules, changeSetID := proposeKeeps(t, env, f, "mx-rule-suggested")
	status, body := env.send(t, pTranslator, f, http.MethodPost, "/api/v1/test/"+f.A+"/rules/main/decide",
		ruleDecideRequest{ID: rules[0], Answer: ruleAnswerDrop})
	require.Equal(t, http.StatusOK, status, string(body))

	cs, _ := changeSet(t, ks, changeSetID)
	assert.Equal(t, knowledge.ChangeSetInReview, cs.Status)
	approveAndMerge(t, env, f, pAdmin, changeSetID)
	assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rules[0]))
}
