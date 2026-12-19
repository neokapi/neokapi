package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// pushBan pushes, as p, a terms write that forbids word in project A, and
// returns the operation.
func pushBan(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, id, word string) workspace.Op {
	t.Helper()
	banned := termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: word, Locale: "en", Status: model.TermForbidden}}}
	op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		projector.TermsChange{PutConcepts: []termtypes.Concept{banned}}))
	accepted, raw := env.pushOps(t, p, f, f.A, pushedWriter(p), op)
	require.True(t, accepted, raw)
	return op
}

// termStatus is the status of the first term of the workspace's concept id,
// empty when the workspace holds no such concept.
func (env *matrixEnv) termStatus(t *testing.T, id string) string {
	t.Helper()
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	c, held, err := tb.GetConcept(t.Context(), id)
	require.NoError(t, err)
	if !held || len(c.Terms) == 0 {
		return ""
	}
	return string(c.Terms[0].Status)
}

// keepSuggestion keeps the suggestion op of project A as p.
func keepSuggestion(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind, op string) (int, ErrorResponse) {
	t.Helper()
	status, raw := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+f.A+"/terms/suggestions/"+op+"/keep", nil)
	var out ErrorResponse
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return status, out
}

// selfReviews are the self-review audit events collected so far.
func selfReviews(snapshot func() []platev.Event) []platev.Event {
	var out []platev.Event
	for _, ev := range snapshot() {
		if ev.Type == platev.EventType(eventContextSelfReview) {
			out = append(out, ev)
		}
	}
	return out
}

// A governed term a manager pushes waits for review. Its sender may not keep
// it; another member with the review permission approves it, and it takes
// effect.
func TestTermsSuggestionKeep_AWaitingChangeIsApprovedByAnotherMember(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	op := pushBan(t, env, f, pManager, "c-wait-ban", "waitword")
	assert.Empty(t, env.termStatus(t, "c-wait-ban"), "the manager's governed term waits")

	status, refusal := keepSuggestion(t, env, f, pManager, op.ID)
	assert.Equal(t, http.StatusForbidden, status, "its sender may not approve it")
	assert.Equal(t, keepRefusedOwnWork, refusal.Code)
	assert.Empty(t, env.termStatus(t, "c-wait-ban"))

	status, refusal = keepShown(t, env, f, pAdmin, op.ID, shownOf(t, waitingSuggestion(t, env, f, pAdmin, op.ID)))
	require.Equal(t, http.StatusNoContent, status, refusal.Error)
	assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-wait-ban"), "another member's approval puts it in force")
}

// A term a tool pushes is the tool's suggestion. The member who issued the
// token keeps it as a self-review, which the audit log records: with no
// separation-of-duties policy the keep decides it; under a policy in a team
// a peer decides it.
func TestTermsSuggestionKeep_TheIssuersKeepOfAToolsTermIsAudited(t *testing.T) {
	for _, tc := range []struct {
		mode    platauth.SoDMode
		decides bool
		basis   contextop.ReviewBasis
	}{
		{platauth.SoDOff, true, contextop.BasisAgentAuthored},
		{platauth.SoDWarn, false, contextop.BasisSelfReview},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			env := newMatrixEnv(t, backendPostgres)
			f := env.fixture(t)
			require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", tc.mode))
			snapshot, stop := collectEvents(t, env.s)
			defer stop()
			op := pushBan(t, env, f, pTool, "c-tool-ban", "toolword")

			rec := serve(t, env.s, http.MethodPost, "/api/v1/test/"+f.A+"/terms/suggestions/"+op.ID+"/keep", env.owner, nil)
			require.Less(t, rec.Code, 300, rec.Body.String())
			if tc.decides {
				assert.Equal(t, string(model.TermForbidden), env.termStatus(t, "c-tool-ban"), "the issuer's keep decides it")
			} else {
				assert.Empty(t, env.termStatus(t, "c-tool-ban"), "a peer decides it")
			}

			require.Eventually(t, func() bool { return len(selfReviews(snapshot)) > 0 }, 2*time.Second, 20*time.Millisecond,
				"the issuer's keep of the tool's governed term is a self-review")
			got := selfReviews(snapshot)
			require.Len(t, got, 1)
			assert.Equal(t, matrixOwner, got[0].Data["actor"])
			assert.Equal(t, "c-tool-ban", got[0].Data["item"])
			assert.Equal(t, string(tc.basis), got[0].Data["basis"])
			assert.Equal(t, string(tc.mode), got[0].Data["mode"])
			assert.Equal(t, f.A, got[0].ProjectID)
		})
	}
}

// A member who may decide terms but not review a governed change may not
// approve a waiting change, and nothing takes effect.
func TestTermsSuggestionKeep_ApprovalNeedsTheReviewPermission(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetWorkspaceRoleOverride(t.Context(), "test-ws", platauth.RoleAdmin, platauth.PermAll&^reviewPermission))
	op := pushBan(t, env, f, pManager, "c-perm-ban", "permword")

	status, refusal := keepSuggestion(t, env, f, pAdmin, op.ID)
	assert.Equal(t, http.StatusForbidden, status, refusal.Error)
	assert.Equal(t, keepRefusedNoPermission, refusal.Code)
	assert.Empty(t, env.termStatus(t, "c-perm-ban"), "without the review permission the keep approves nothing")
}

// The workspace's only member approves their own waiting change, and the
// audit log records the self-keep.
func TestTermsSuggestionKeep_TheSoleOwnerApprovesTheirOwnChange(t *testing.T) {
	s, owner := newTestServer(t)
	p := gateProject(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	snapshot, stop := collectEvents(t, s)
	defer stop()

	co := openGateCheckout(t, "prj_termssolosolotermssolosolot")
	banned := termtypes.Concept{ID: "c-solo-ban", Terms: []termtypes.Term{{Text: "soloword", Locale: "en", Status: model.TermForbidden}}}
	require.NoError(t, co.w.Terms().AddConcept(t.Context(), banned))
	co.push(t, hs.URL, p.ID, owner)

	rec := memoryReq(t, s, http.MethodGet, "/api/v1/test/"+p.ID+"/terms/suggestions", owner, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list TermsSuggestionsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Suggestions, 1, "the owner's governed term waits")

	shown := list.Suggestions[0].Approval
	require.NotNil(t, shown, "the waiting change is listed with what it changes")
	body, err := json.Marshal(map[string]any{"approval": reviewShown{Waiting: shown.Waiting, Digest: shown.Digest}})
	require.NoError(t, err)
	rec = memoryReq(t, s, http.MethodPost, "/api/v1/test/"+p.ID+"/terms/suggestions/"+list.Suggestions[0].ID+"/keep", owner, string(body))
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, model.TermForbidden, termStatus(t, s, "c-solo-ban"))

	require.Eventually(t, func() bool { return len(selfReviews(snapshot)) > 0 }, 2*time.Second, 20*time.Millisecond)
	got := selfReviews(snapshot)
	require.Len(t, got, 1)
	assert.Equal(t, string(contextop.BasisSoloOwner), got[0].Data["basis"])
	assert.Equal(t, "test-user", got[0].Data["actor"])
}

// A keep a manager pushed waits for review. On the deck the manager may not
// keep the rule it settles; another member with the review permission keeps
// it, which approves the waiting keep, and the rule is established.
func TestContextDeck_AKeepThatWaitsIsApprovedFromTheDeck(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	person := payloadActor(pManager)
	d, rule := recordRule(t, f.KeyA, person, "mx-rule-deck-wait")
	_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: f.KeyA, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: person},
		Kind: contextop.KindKeep, Target: rule.ID,
	})
	require.NoError(t, err)
	accepted, raw := env.pushOps(t, pManager, f, f.A, pushedWriter(pManager), desktopOps(t, d, f.KeyA)...)
	require.True(t, accepted, raw)
	require.NotEqual(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID), "the manager's keep waits")

	own := deckCardWhere(t, mineAs(t, env, f, pManager), func(c contextDeckCard) bool { return c.Item.ID == rule.ID })
	assert.NotContains(t, own.Actions, deckActionKeep, "the keep's sender may not approve it")
	assert.Equal(t, keepRefusedOwnWork, own.KeepRefused)

	card := deckCardWhere(t, deckAs(t, env, f, pAdmin), func(c contextDeckCard) bool { return c.Item.ID == rule.ID })
	require.Contains(t, card.Actions, deckActionKeep)
	require.NotNil(t, card.Approval, "the card shows what the waiting keep changes")
	assert.NotEmpty(t, card.Approval.Changes)

	// A keep that says nothing of what the card showed asks for an updated
	// app, and one that showed another change is stale.
	decide := func(approval *reviewShown) int {
		status, _ := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide", contextDeckDecideRequest{
			Item: card.Item, Revision: card.Revision, Action: deckActionKeep, Approval: approval,
		})
		return status
	}
	assert.Equal(t, http.StatusPreconditionRequired, decide(nil))
	assert.Equal(t, http.StatusConflict, decide(&reviewShown{Waiting: card.Approval.Waiting, Digest: card.Approval.Digest + "0"}))
	assert.Equal(t, http.StatusConflict, decide(&reviewShown{Waiting: append([]string{"another"}, card.Approval.Waiting...), Digest: card.Approval.Digest}))
	require.NotEqual(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID))

	status, body := keepAs(t, env, f, pAdmin, card)
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID), "the approval establishes the rule")

	// The approval put the manager's keep in force; it recorded no keep of
	// its own.
	ledger, err := env.s.ContextSettler(f.A)
	require.NoError(t, err)
	keeps, err := ledger.Records(t.Context(), contextop.Filter{Kinds: []contextop.Kind{contextop.KindKeep}})
	require.NoError(t, err)
	var onRule []contextop.Record
	for _, k := range keeps {
		if k.Target == rule.ID {
			onRule = append(onRule, k)
		}
	}
	require.Len(t, onRule, 1)
	assert.Equal(t, person, onRule[0].Actor.Name, "the keep stays the manager's")
}
