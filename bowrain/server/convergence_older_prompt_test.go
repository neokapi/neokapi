package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/ai/tools/toolstest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

func olderPromptCall(t *testing.T, s *Server, method, projectID string, perms platauth.Permission, h func(*echo.Context) error) (*httptest.ResponseRecorder, error) {
	t.Helper()
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(httptest.NewRequest(method, "/", nil), rec)
	c.Set("workspace_id", "ws1")
	c.Set("user_id", "u-ada")
	c.Set("name", "Ada")
	c.Set("workspace_role", platauth.RoleMember)
	setCallerPermissions(c, perms)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: projectID}, {Name: "stream", Value: "main"}})
	return rec, h(c)
}

func olderPromptOf(t *testing.T, s *Server, projectID string) OlderPromptView {
	t.Helper()
	rec, err := olderPromptCall(t, s, http.MethodGet, projectID, platauth.PermViewContent|platauth.PermTranslate, s.HandleGetOlderPrompt)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var v OlderPromptView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v))
	return v
}

// madeWithContractOne leaves a converged project whose French translations a
// model made under prompt contract 1, except one a person wrote, and
// raises the server's contract to 2. It returns the person's block id and how
// many translations the model made.
func madeWithContractOne(t *testing.T, h *outageHarness, p string) (string, int) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, h.s.startOnPushRun(pushOf(p, "b.json"), "push"))
	require.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
	h.awaitSettled(p)
	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main"})
	require.NoError(t, err)
	var person string
	made := 0
	for _, sb := range blocks {
		e, ok := sb.Block.TargetEdition("fr")
		if !ok {
			continue
		}
		if c, ok := venue.EditionPromptContract(e); ok {
			require.Equal(t, 1, c, "the push drafted under contract 1")
			if person == "" {
				person = sb.Block.ID
				continue
			}
			made++
		}
	}
	require.NotEmpty(t, person)
	require.Positive(t, made)
	writeTarget(t, h.s, p, person, "u-grace", "Traduction de Grace", model.Origin{Kind: model.OriginHuman})
	toolstest.RaisePromptContract(t, 2)
	return person, made
}

// A person who manages the project asks to translate again the AI
// translations made with an older prompt. Every one a model wrote is drafted
// again under the current contract, the one a person wrote stays, and the
// decision is recorded with the person who made it.
func TestRetranslateOlderPrompt(t *testing.T) {
	h := newOutageHarness(t)
	p := h.projectIn("older-prompt-retranslate", "ws-older-prompt-retranslate")
	person, made := madeWithContractOne(t, h, p)

	before := olderPromptOf(t, h.s, p)
	assert.Equal(t, made, before.Count)
	assert.Greater(t, before.Tokens, 500, "the price includes the instructions of a request")
	assert.Equal(t, billing.TokensToCredits(before.Tokens), before.Credits)
	assert.Equal(t, 2, before.Contract)
	assert.Equal(t, venue.RedraftAsk, before.Policy)
	assert.False(t, before.Retranslating)

	recorded := make(chan platev.Event, 1)
	h.s.EventBus.Subscribe(platev.EventWorkOlderPromptDecided, func(ev platev.Event) { recorded <- ev })
	callsBefore := len(theOutageFake.asked())

	rec, err := olderPromptCall(t, h.s, http.MethodPost, p, platauth.PermManageProject, h.s.HandleRetranslateOlderPrompt)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out OlderPromptDecision
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, made, out.Count)
	require.NotEmpty(t, out.RunID)

	ev := <-recorded
	assert.Equal(t, "u-ada", ev.Actor)
	assert.Equal(t, "retranslate", ev.Data["decision"])

	done := h.await(out.RunID)
	require.Eventually(t, func() bool { return h.leaseOf(p, "main") == "" }, 30*time.Second, 50*time.Millisecond)
	assert.Equal(t, bstore.ConvergenceRunConverged, done.State)
	assert.Empty(t, h.workLeft(p))
	sent := theOutageFake.asked()[callsBefore:]
	require.NotEmpty(t, sent, "the model's translations are drafted again")
	for _, call := range sent {
		assert.NotContains(t, call, "Traduction de Grace", "a person's translation is never sent to be drafted again")
	}

	after := olderPromptOf(t, h.s, p)
	assert.Zero(t, after.Count, "every one is now made under contract 2")
	assert.True(t, after.Retranslating)
	assert.Equal(t, "Traduction de Grace", frenchTargetOf(t, h, p, person))
}

// Keeping them stamps each with the current contract, so none is offered
// again and no run drafts them.
func TestKeepOlderPrompt(t *testing.T) {
	h := newOutageHarness(t)
	p := h.projectIn("older-prompt-keep", "ws-older-prompt-keep")
	_, made := madeWithContractOne(t, h, p)
	recorded := make(chan platev.Event, 1)
	h.s.EventBus.Subscribe(platev.EventWorkOlderPromptDecided, func(ev platev.Event) { recorded <- ev })
	callsBefore := len(theOutageFake.snapshot())

	rec, err := olderPromptCall(t, h.s, http.MethodPost, p, platauth.PermManageProject, h.s.HandleKeepOlderPrompt)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out OlderPromptDecision
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, made, out.Count)
	assert.Empty(t, out.RunID)
	ev := <-recorded
	assert.Equal(t, "keep", ev.Data["decision"])

	assert.Zero(t, olderPromptOf(t, h.s, p).Count)
	assert.Len(t, theOutageFake.snapshot(), callsBefore, "keeping drafts nothing")
}

// Under the always policy the next recheck drafts them again with no person
// asking, and under never it keeps them.
func TestOlderPromptPolicy(t *testing.T) {
	h := newOutageHarness(t)
	p := h.projectIn("older-prompt-policy", "ws-older-prompt-policy")
	_, made := madeWithContractOne(t, h, p)
	setProp := func(v string) {
		proj, err := h.cs.GetProject(t.Context(), p)
		require.NoError(t, err)
		if proj.Properties == nil {
			proj.Properties = map[string]string{}
		}
		proj.Properties[venue.PropertyRedraftOnContractChange] = v
		require.NoError(t, h.cs.UpdateProject(t.Context(), proj))
	}
	recheck := func() {
		rec, err := recheckStream(t, h.s, p, `{}`, platauth.PermManageProject)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out RecheckResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		h.await(out.RunID)
		require.Eventually(t, func() bool { return h.leaseOf(p, "main") == "" }, 30*time.Second, 50*time.Millisecond)
	}

	setProp("never")
	recheck()
	v := olderPromptOf(t, h.s, p)
	assert.Equal(t, made, v.Count, "never keeps them")
	assert.False(t, v.Retranslating)

	setProp("always")
	assert.True(t, olderPromptOf(t, h.s, p).Retranslating)
	assert.Equal(t, 2, jobs.OlderPromptRedraftBelow(map[string]string{venue.PropertyRedraftOnContractChange: "always"}))
	recheck()
	assert.Zero(t, olderPromptOf(t, h.s, p).Count, "always drafts them again")
}

// Only a member who manages the project decides. A refused request changes
// nothing.
func TestOlderPrompt_Refusals(t *testing.T) {
	h := newOutageHarness(t)
	p := h.projectIn("older-prompt-refused", "ws-older-prompt-refused")
	_, made := madeWithContractOne(t, h, p)
	for _, handler := range []func(*echo.Context) error{h.s.HandleKeepOlderPrompt, h.s.HandleRetranslateOlderPrompt} {
		rec, err := olderPromptCall(t, h.s, http.MethodPost, p, platauth.PermTranslate|platauth.PermManageConnectors, handler)
		require.ErrorIs(t, err, errAccessDenied)
		assert.Equal(t, http.StatusForbidden, rec.Code)
	}
	v := olderPromptOf(t, h.s, p)
	assert.Equal(t, made, v.Count)
	assert.False(t, v.Retranslating)
	assert.Empty(t, h.workLeft(p))
}
