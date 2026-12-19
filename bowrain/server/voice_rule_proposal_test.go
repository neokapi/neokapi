package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// proposalEnv is a server whose workspace has a voice profile that proposes
// a rule once two corrections stand behind it.
func proposalEnv(t *testing.T, sod platauth.SoDMode) (*matrixEnv, *matrixFixture, *coreprofile.VoiceProfile) {
	t.Helper()
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", sod))
	profile := &coreprofile.VoiceProfile{
		ID: "proposals-" + f.A, Scope: "test-ws", Name: "Proposals " + f.A,
		Autonomy: coreprofile.AutonomyConfig{AutoPromoteAtCount: 2},
	}
	require.NoError(t, env.s.VoiceStore.CreateProfile(t.Context(), profile))
	return env, f, profile
}

// correctAs records a correction in project A as a principal and returns the
// response body.
func correctAs(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, profile *coreprofile.VoiceProfile, term, replacement string) map[string]any {
	t.Helper()
	status, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/voice/main/corrections", VoiceCorrectionRequest{
		ProfileID: profile.ID, Dimension: coreprofile.DimensionVocabulary, OriginalText: term, CorrectedText: replacement,
	})
	require.Equal(t, http.StatusCreated, status, string(raw))
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

// ruleCard is the card of the rule proposed to avoid term.
func ruleCard(t *testing.T, deck contextDeckResponse, term string) contextDeckCard {
	t.Helper()
	return deckCardWhere(t, deck, func(c contextDeckCard) bool {
		return c.Kind == deckKindConcept && slices.ContainsFunc(c.Terms, func(ct contextDeckConceptTerm) bool { return ct.Text == term })
	})
}

// ruleInForce reports whether the workspace's terms hold term as a word rule
// that fails a check.
func ruleInForce(t *testing.T, env *matrixEnv, term string) bool {
	t.Helper()
	for _, r := range workspaceWordRulesFor(t, env.s, "test") {
		if strings.EqualFold(r.Term, term) {
			return true
		}
	}
	return false
}

// Corrections that reach the profile's threshold propose the rule for review
// and put nothing in force: no word rule, and no decision on the term.
func TestVoiceRuleProposal_ThresholdProposesAndPutsNothingInForce(t *testing.T) {
	env, f, profile := proposalEnv(t, platauth.SoDOff)

	first := correctAs(t, env, f, pManager, profile, "utilize", "use")
	assert.Nil(t, first["proposed"], "one correction is below the threshold")
	second := correctAs(t, env, f, pManager, profile, "utilize", "use")
	assert.Equal(t, "utilize", second["proposed"])
	third := correctAs(t, env, f, pManager, profile, "utilize", "use")
	assert.Nil(t, third["proposed"], "a proposed rule is not filed again")

	assert.False(t, ruleInForce(t, env, "utilize"), "a proposed rule is not in force")
	d, err := env.s.voiceIn("test-ws").GetRuleDecision(t.Context(), profile.ID, "utilize")
	require.NoError(t, err)
	assert.Nil(t, d, "nobody has decided the rule")

	card := ruleCard(t, deckAs(t, env, f, pAdmin), "utilize")
	assert.True(t, card.Proposed)
	require.NotNil(t, card.Term, "the card shows the rule")
	assert.Equal(t, "utilize", card.Term.Term)
	assert.Equal(t, "use", card.Term.Replacement)
}

// Keeping the proposed rule on the deck puts it in force and records the
// decision with the profile, naming who kept it. Dropping another records a
// rejection, and further corrections propose it no more.
func TestVoiceRuleProposal_KeepPutsItInForce(t *testing.T) {
	env, f, profile := proposalEnv(t, platauth.SoDOff)
	for range 2 {
		correctAs(t, env, f, pManager, profile, "utilize", "use")
		correctAs(t, env, f, pManager, profile, "leverage", "use")
	}

	status, raw := keepAs(t, env, f, pAdmin, ruleCard(t, deckAs(t, env, f, pAdmin), "utilize"))
	require.Equal(t, http.StatusOK, status, raw)
	rules := workspaceWordRulesFor(t, env.s, "test")
	require.Len(t, rules, 1)
	assert.Equal(t, "utilize", rules[0].Term)
	assert.Equal(t, "use", rules[0].Replacement)
	d, err := env.s.voiceIn("test-ws").GetRuleDecision(t.Context(), profile.ID, "utilize")
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.Equal(t, coreprofile.RuleDecisionPromoted, d.Status)
	assert.Equal(t, matrixAdmin, d.DecidedBy)
	assert.False(t, d.Auto, "a person kept it")
	assert.Equal(t, rules[0].ConceptID, d.ConceptID)

	drop := ruleCard(t, deckAs(t, env, f, pAdmin), "leverage")
	status, rawDrop := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide",
		contextDeckDecideRequest{Item: drop.Item, Revision: drop.Revision, BaseRevision: drop.BaseRevision, Action: deckActionReject})
	require.Equal(t, http.StatusOK, status, string(rawDrop))
	d, err = env.s.voiceIn("test-ws").GetRuleDecision(t.Context(), profile.ID, "leverage")
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.Equal(t, coreprofile.RuleDecisionRejected, d.Status)
	again := correctAs(t, env, f, pManager, profile, "leverage", "use")
	assert.Nil(t, again["proposed"], "a rejected rule is not proposed again")
	assert.False(t, ruleInForce(t, env, "leverage"))
}

// Under separation of duties, the member whose corrections produced the rule
// does not count as its reviewer when the workspace has another: their keep
// is a self-review that puts nothing in force, and another member's keep
// decides it. A member who may not review governed rules cannot keep it.
func TestVoiceRuleProposal_TheCorrectorIsNotTheReviewer(t *testing.T) {
	env, f, profile := proposalEnv(t, platauth.SoDBlock)
	for range 2 {
		correctAs(t, env, f, pManager, profile, "utilize", "use")
	}

	translator := ruleCard(t, deckAs(t, env, f, pTranslator), "utilize")
	assert.NotContains(t, translator.Actions, deckActionKeep, "keeping it puts a governed rule in force")

	own := ruleCard(t, deckAs(t, env, f, pManager), "utilize")
	assert.Equal(t, contextop.BasisSelfReview, own.Basis, "the corrections directed the proposal")
	status, raw := keepAs(t, env, f, pManager, own)
	require.Equal(t, http.StatusOK, status, raw)
	var res contextDeckDecideResponse
	require.NoError(t, json.Unmarshal([]byte(raw), &res))
	assert.Equal(t, deckOutcomeSelfReviewed, res.Outcome)
	assert.False(t, ruleInForce(t, env, "utilize"), "a self-review puts nothing in force")

	peer := ruleCard(t, deckAs(t, env, f, pAdmin), "utilize")
	assert.Equal(t, contextop.BasisAgentAuthored, peer.Basis)
	status, raw = keepAs(t, env, f, pAdmin, peer)
	require.Equal(t, http.StatusOK, status, raw)
	assert.True(t, ruleInForce(t, env, "utilize"), "another member's keep puts it in force")
}
