package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// waitingSuggestion is the suggestion op of project A as p lists it.
func waitingSuggestion(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, op string) map[string]any {
	t.Helper()
	status, raw := env.send(t, p, f, http.MethodGet, "/api/v1/test/"+f.A+"/terms/suggestions", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var list struct {
		Suggestions []map[string]any `json:"suggestions"`
	}
	require.NoError(t, json.Unmarshal(raw, &list))
	for _, sg := range list.Suggestions {
		if sg["id"] == op {
			return sg
		}
	}
	require.FailNow(t, "the suggestion is not listed")
	return nil
}

// shownOf is the review a client sends back: what it showed of a waiting
// change, as the server listed it.
func shownOf(t *testing.T, listed map[string]any) map[string]any {
	t.Helper()
	review, ok := listed["approval"].(map[string]any)
	require.True(t, ok, "a waiting change is listed with what it changes")
	require.NotEmpty(t, review["changes"])
	require.NotEmpty(t, review["digest"])
	return map[string]any{"waiting": review["waiting"], "digest": review["digest"]}
}

// keepShown keeps the suggestion op of project A as p, sending what the
// client showed.
func keepShown(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, op string, shown map[string]any) (int, ErrorResponse) {
	t.Helper()
	var body any
	if shown != nil {
		body = map[string]any{"approval": shown}
	}
	status, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/terms/suggestions/"+op+"/keep", body)
	var out ErrorResponse
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return status, out
}

// pushWaitingConcept pushes, as p, a terms write that puts the concept c in
// project A, and returns the operation.
func pushWaitingConcept(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, c termtypes.Concept) workspace.Op {
	t.Helper()
	op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		projector.TermsChange{PutConcepts: []termtypes.Concept{c}}))
	accepted, raw := env.pushOps(t, p, f, f.A, pushedWriter(p), op)
	require.True(t, accepted, raw)
	return op
}

// A tool's token and a project's claim token decide nothing a person must
// review: neither approves a change that waits for review, on either route.
func TestReview_OnlyAPersonApprovesAWaitingChange(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	op := pushBan(t, env, f, pManager, "c-person-ban", "personword")
	shown := shownOf(t, waitingSuggestion(t, env, f, pAdmin, op.ID))

	for _, p := range []principalKind{pTool, pClaim} {
		status, _ := keepShown(t, env, f, p, op.ID, shown)
		assert.GreaterOrEqual(t, status, 400, "%s may not approve", p)
		assert.Empty(t, env.termStatus(t, "c-person-ban"), "%s approved nothing", p)
	}

	person := payloadActor(pManager)
	d, rule := recordRule(t, f.KeyA, person, "mx-rule-person-wait")
	_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: f.KeyA, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: person},
		Kind: contextop.KindKeep, Target: rule.ID,
	})
	require.NoError(t, err)
	accepted, raw := env.pushOps(t, pManager, f, f.A, pushedWriter(pManager), desktopOps(t, d, f.KeyA)...)
	require.True(t, accepted, raw)
	card := deckCardWhere(t, deckAs(t, env, f, pAdmin), func(c contextDeckCard) bool { return c.Item.ID == rule.ID })
	require.NotNil(t, card.Approval)
	for _, p := range []principalKind{pTool, pClaim} {
		status, _ := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide", map[string]any{
			"item": card.Item, "revision": card.Revision, "action": deckActionKeep,
			"approval": map[string]any{"waiting": card.Approval.Waiting, "digest": card.Approval.Digest},
		})
		assert.GreaterOrEqual(t, status, 400, "%s may not approve on the deck", p)
		assert.NotEqual(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID), "%s approved nothing", p)
	}
}

// An approval holds only for the change the reviewer was shown. A keep that
// says nothing of what it showed asks for an updated app; a keep whose
// shown change differs from what the change does now is refused as stale.
func TestReview_AnApprovalHoldsOnlyForWhatWasShown(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	banned := func(words ...string) termtypes.Concept {
		c := termtypes.Concept{ID: "c-shown"}
		for _, w := range words {
			c.Terms = append(c.Terms, termtypes.Term{Text: w, Locale: "en", Status: model.TermForbidden})
		}
		return c
	}
	first := pushWaitingConcept(t, env, f, pManager, banned("shownword"))
	second := pushWaitingConcept(t, env, f, pManager, banned("shownword", "otherword"))
	shownFirst := shownOf(t, waitingSuggestion(t, env, f, pAdmin, first.ID))
	shownSecond := shownOf(t, waitingSuggestion(t, env, f, pAdmin, second.ID))

	status, refusal := keepShown(t, env, f, pAdmin, first.ID, nil)
	assert.Equal(t, http.StatusPreconditionRequired, status, "a keep must say what it showed")
	assert.Equal(t, deckCodeUpdateApp, refusal.Code)

	status, refusal = keepShown(t, env, f, pAdmin, first.ID, map[string]any{"waiting": shownFirst["waiting"], "digest": shownSecond["digest"]})
	assert.Equal(t, http.StatusConflict, status, "a different difference is stale")
	assert.Equal(t, deckCodeStale, refusal.Code)
	assert.Empty(t, env.termStatus(t, "c-shown"))

	status, refusal = keepShown(t, env, f, pAdmin, second.ID, shownSecond)
	require.Equal(t, http.StatusNoContent, status, refusal.Error)

	// The second change is in force, so the first now changes something else
	// than what the reviewer was shown.
	status, refusal = keepShown(t, env, f, pAdmin, first.ID, shownFirst)
	assert.Equal(t, http.StatusConflict, status, "what the first change does moved after it was shown")
	assert.Equal(t, deckCodeStale, refusal.Code)
}
