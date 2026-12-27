package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/screens/screentypes"
)

// proposeKeeps is proposeKeepsAs as the manager.
func proposeKeeps(t *testing.T, env *matrixEnv, f *matrixFixture, terms ...string) (rules []string, changeSetID string) {
	t.Helper()
	return proposeKeepsAs(t, env, f, pManager, terms...)
}

// proposeKeepsAs pushes, as p, a rule for each of terms and a keep of each,
// which wait for review. It returns the rules' ids and the change-set the
// push proposed them in.
func proposeKeepsAs(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, terms ...string) (rules []string, changeSetID string) {
	t.Helper()
	person := payloadActor(p)
	var ops []workspace.Op
	for _, term := range terms {
		d, rule := recordRule(t, f.KeyA, person, term)
		_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
			Project: f.KeyA, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: person},
			Kind: contextop.KindKeep, Target: rule.ID,
		})
		require.NoError(t, err)
		rules, ops = append(rules, rule.ID), append(ops, desktopOps(t, d, f.KeyA)...)
	}
	workspace.SortOps(ops)
	accepted, raw := env.pushOps(t, p, f, f.A, pushedWriter(p), ops...)
	require.True(t, accepted, raw)
	_, body, _ := strings.Cut(raw, " ")
	var answer ContextObjectsPushResponse
	require.NoError(t, json.Unmarshal([]byte(body), &answer), raw)
	require.NotNil(t, answer.Terms, "the answer says what waits")
	// Each rule avoids one of terms and writes "use" for it, and a release puts
	// both words in the terms.
	require.ElementsMatch(t, append([]string{"use"}, terms...), answer.Terms.Waiting, "the answer names the words the kept rules change")
	for _, id := range rules {
		require.NotEqual(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, id), "the keep waits")
	}
	open, err := env.s.KnowledgeStore.ListChangeSets(t.Context(), "test-ws", "")
	require.NoError(t, err)
	require.Len(t, open, 1, "the push proposes what waits in one change-set")
	return rules, open[0].ID
}

// contextFeed reads the context changes of project A's feed as p, newest
// first, once every event published so far is recorded.
func contextFeed(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind) []FeedEntry {
	t.Helper()
	drainContext(t, env.s)
	status, raw := env.send(t, p, f, http.MethodGet, "/api/v1/test/"+f.A+"/feed?kind="+string(bstore.FeedKindContextChange), nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var out FeedResponse
	require.NoError(t, json.Unmarshal(raw, &out))
	return out.Entries
}

// questionOn reads the question about the suggestion id as p, and whether one
// is asked.
func questionOn(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, id string) (screentypes.RuleDecisionDTO, bool) {
	t.Helper()
	status, raw := env.send(t, p, f, http.MethodGet, "/api/v1/test/"+f.A+"/rules/main/decide", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var view screentypes.RulesDecideViewDTO
	require.NoError(t, json.Unmarshal(raw, &view))
	for _, d := range view.Decisions {
		if d.ID == id {
			return d, true
		}
	}
	return screentypes.RuleDecisionDTO{}, false
}

// A keep a member pushes waits for review, so the feed says they proposed it
// and Review names them on the question. Once another member approves it, the
// feed says that member kept it, and who proposed it.
func TestFeed_AKeepThatWaitsIsProposedAndThenKept(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	consumeContextEvents(t, env.s)
	rules, _ := proposeKeeps(t, env, f, "mx-rule-feed")
	manager := env.s.personName(t.Context(), matrixManager)
	require.NotEmpty(t, manager)

	entries := contextFeed(t, env, f, pAdmin)
	require.Len(t, entries, 1)
	assert.Equal(t, matrixManager, entries[0].Actor.ID)
	assert.Equal(t, map[string]int{"add": 1, "propose": 1, "term_rule": 2}, entries[0].Counts, "a keep that waits is not kept")
	assert.Equal(t, "pending", entries[0].Link.Mode, "all of it waits for a decision")
	assert.Empty(t, entries[0].ProposedBy, "the actor proposed it")

	question, asked := questionOn(t, env, f, pAdmin, rules[0])
	require.True(t, asked, "the rule is asked about until someone approves it")
	assert.Equal(t, []screentypes.ContextActorDTO{{Kind: "person", Name: manager}}, question.ProposedBy)

	card := deckCardWhere(t, deckAs(t, env, f, pAdmin), func(c contextDeckCard) bool { return c.Item.ID == rules[0] })
	require.NotNil(t, card.Approval)
	assert.Equal(t, []string{manager}, card.Approval.ProposedBy, "the card names who proposed the change")
	status, body := keepAs(t, env, f, pAdmin, card)
	require.Equal(t, http.StatusOK, status, body)

	entries = contextFeed(t, env, f, pAdmin)
	require.Len(t, entries, 2)
	kept := entries[0]
	assert.Equal(t, matrixAdmin, kept.Actor.ID)
	assert.True(t, kept.Actor.Viewer)
	assert.Equal(t, map[string]int{"keep": 1, "term_rule": 1}, kept.Counts)
	assert.Equal(t, []FeedMember{{ID: matrixManager, Name: manager}}, kept.ProposedBy)
	assert.Equal(t, []string{rules[0]}, kept.Link.Items)
	assert.Equal(t, []platev.ContextSample{{
		Kind: platev.ContextItemTermRule, Operation: platev.ContextOpKeep, Term: "mx-rule-feed", Replacement: "use",
	}}, kept.Samples)
	_, asked = questionOn(t, env, f, pAdmin, rules[0])
	assert.False(t, asked, "an approved rule is not asked about")

	entries = contextFeed(t, env, f, pManager)
	require.Len(t, entries, 2)
	require.Len(t, entries[0].ProposedBy, 1)
	assert.True(t, entries[0].ProposedBy[0].Viewer, "the proposer sees that it was theirs")
}

// An answer on the Decide screen settles a keep that waits as the deck does,
// so its entry names the teammate who proposed it too. A drop is the
// reviewer's own decision and names nobody.
func TestFeed_AnAnswerNamesWhoProposedTheRule(t *testing.T) {
	for _, tc := range []struct {
		answer, op string
		proposer   []string
	}{
		{ruleAnswerKeep, "keep", []string{matrixManager}},
		{ruleAnswerDrop, "drop", nil},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			env, f, _ := changeSetEnv(t)
			consumeContextEvents(t, env.s)
			rules, _ := proposeKeeps(t, env, f, "mx-rule-answer")

			status, body := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/"+f.A+"/rules/main/decide",
				ruleDecideRequest{ID: rules[0], Answer: tc.answer})
			require.Equal(t, http.StatusOK, status, string(body))

			entries := contextFeed(t, env, f, pManager)
			require.Len(t, entries, 2)
			assert.Equal(t, matrixAdmin, entries[0].Actor.ID)
			assert.Equal(t, map[string]int{tc.op: 1, "term_rule": 1}, entries[0].Counts)
			var by []string
			for _, m := range entries[0].ProposedBy {
				by = append(by, m.ID)
			}
			assert.Equal(t, tc.proposer, by)
		})
	}
}

// Approving several rules at once is one change of the context: one entry
// that counts them, by the member who approved them.
func TestFeed_AnApprovalOfSeveralRulesIsOneEntry(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	consumeContextEvents(t, env.s)
	rules, changeSetID := proposeKeeps(t, env, f, "mx-rule-one", "mx-rule-two", "mx-rule-three")

	base := "/api/v1/test/changesets/" + changeSetID
	status, body := env.send(t, pAdmin, f, http.MethodPost, base+"/approve", env.shown(t, base))
	require.Equal(t, http.StatusOK, status, string(body))
	status, body = env.send(t, pAdmin, f, http.MethodPost, base+"/merge", nil)
	require.Equal(t, http.StatusOK, status, string(body))
	for _, id := range rules {
		assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, id))
	}

	entries := contextFeed(t, env, f, pManager)
	require.Len(t, entries, 2, "one entry for the push, one for the approval")
	assert.Equal(t, matrixAdmin, entries[0].Actor.ID)
	assert.Equal(t, map[string]int{"keep": 3, "term_rule": 3}, entries[0].Counts)
	require.Len(t, entries[0].ProposedBy, 1)
	assert.Equal(t, matrixManager, entries[0].ProposedBy[0].ID)
	assert.Len(t, entries[0].Samples, 3)
}

// An operation an agent recorded and a member synced is in the feed as the
// member's, with the agent beside them under the name it recorded. An agent
// without a name has none there, and never the member's a second time.
func TestFeed_AnAgentsChangeHasItsOwnName(t *testing.T) {
	for _, tc := range []struct{ name, agent string }{
		{"named", "claude-code"},
		{"without a name", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, f, _ := changeSetEnv(t)
			consumeContextEvents(t, env.s)
			d := newDesktop(t, f.KeyA)
			_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
				Project: f.KeyA, Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: tc.agent, Session: "s1"},
				Kind:    contextop.KindObserve,
				Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "Write studio in lower case."},
			})
			require.NoError(t, err)
			accepted, raw := env.pushOps(t, pManager, f, f.A, pushedWriter(pManager), desktopOps(t, d, f.KeyA)...)
			require.True(t, accepted, raw)

			entries := contextFeed(t, env, f, pAdmin)
			require.Len(t, entries, 1)
			assert.Equal(t, FeedActor{ID: matrixManager, Kind: "agent", Name: tc.agent, Session: "s1"}, entries[0].Actor)
			manager := env.s.personName(t.Context(), matrixManager)
			require.NotEmpty(t, manager)
			assert.Equal(t, &FeedMember{ID: matrixManager, Name: manager}, entries[0].OnBehalfOf)
		})
	}
}
