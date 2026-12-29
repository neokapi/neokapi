package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/tool"
)

// startRunCall starts a run the way `kapi up` does, with body as the request.
func startRunCall(t *testing.T, s *Server, projectID, body string, perms platauth.Permission) (*httptest.ResponseRecorder, error) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(body)))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(r, rec)
	c.Set("workspace_id", "ws1")
	c.Set("user_id", "u-ada")
	c.Set("name", "Ada")
	c.Set("workspace_role", platauth.RoleMember)
	setCallerPermissions(c, perms)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: projectID}})
	return rec, s.HandleStartConvergenceRun(c)
}

// `kapi up --redraft=redraft` on the server venue: the run translates again
// every AI translation made with an older prompt, keeps the one a person
// wrote, and the decision is recorded with the person who ran it.
func TestRunStart_RedraftTranslatesOlderPromptAgain(t *testing.T) {
	h := newOutageHarness(t)
	p := h.projectIn("run-redraft", "ws-run-redraft")
	person, made := madeWithContractOne(t, h, p)
	recorded := make(chan platev.Event, 1)
	h.s.EventBus.Subscribe(platev.EventWorkOlderPromptDecided, func(ev platev.Event) { recorded <- ev })
	callsBefore := len(theOutageFake.snapshot())

	rec, err := startRunCall(t, h.s, p, `{"trigger":"cli","stream":"main","redraft":"redraft"}`, platauth.PermTranslate|platauth.PermManageProject)
	require.NoError(t, err)
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, rec.Code, rec.Body.String())
	var run convergenceRunView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &run))
	require.NotNil(t, run.OlderPrompt)
	assert.Equal(t, RunOlderPrompt{Decision: tool.OlderPromptRedraft, Count: made}, *run.OlderPrompt)
	ev := <-recorded
	assert.Equal(t, "u-ada", ev.Actor)
	assert.Equal(t, "retranslate", ev.Data["decision"])

	h.await(run.ID)
	require.Eventually(t, func() bool { return h.leaseOf(p, "main") == "" }, 30*time.Second, 50*time.Millisecond)
	require.Eventually(t, func() bool { return olderPromptOf(t, h.s, p).Count == 0 }, 30*time.Second, 50*time.Millisecond,
		"every one is drafted again under the current contract")
	sent := theOutageFake.asked()[callsBefore:]
	require.NotEmpty(t, sent)
	for _, call := range sent {
		assert.NotContains(t, call, "Traduction de Grace", "a person's translation is never sent to be drafted again")
	}
	assert.Equal(t, "Traduction de Grace", frenchTargetOf(t, h, p, person))
}

// `kapi up --redraft=keep` stamps them with the current contract and the run
// drafts none of them.
func TestRunStart_RedraftKeep(t *testing.T) {
	h := newOutageHarness(t)
	p := h.projectIn("run-redraft-keep", "ws-run-redraft-keep")
	_, made := madeWithContractOne(t, h, p)
	callsBefore := len(theOutageFake.snapshot())

	rec, err := startRunCall(t, h.s, p, `{"trigger":"cli","stream":"main","redraft":"keep"}`, platauth.PermTranslate|platauth.PermManageProject)
	require.NoError(t, err)
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, rec.Code, rec.Body.String())
	var run convergenceRunView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &run))
	require.NotNil(t, run.OlderPrompt)
	assert.Equal(t, RunOlderPrompt{Decision: tool.OlderPromptKeep, Count: made}, *run.OlderPrompt)
	assert.Equal(t, bstore.ConvergenceRunConverged, h.await(run.ID).State)
	assert.Zero(t, olderPromptOf(t, h.s, p).Count)
	assert.Len(t, theOutageFake.snapshot(), callsBefore, "keeping drafts nothing")
}

// --redraft decides for the whole project. A member who may start a run but
// does not manage the project is refused with the reason, and nothing changes
// and no run starts. A value other than keep or redraft is refused too.
func TestRunStart_RedraftRefusals(t *testing.T) {
	h := newOutageHarness(t)
	p := h.projectIn("run-redraft-refused", "ws-run-redraft-refused")
	_, made := madeWithContractOne(t, h, p)
	runsBefore := len(h.runsOf(p))

	rec, err := startRunCall(t, h.s, p, `{"trigger":"cli","redraft":"redraft"}`, platauth.PermTranslate)
	require.ErrorIs(t, err, errAccessDenied)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "manage-project permission")

	rec, err = startRunCall(t, h.s, p, `{"trigger":"cli","redraft":"sometimes"}`, platauth.PermTranslate|platauth.PermManageProject)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	assert.Len(t, h.runsOf(p), runsBefore, "no run started")
	v := olderPromptOf(t, h.s, p)
	assert.Equal(t, made, v.Count)
	assert.False(t, v.Retranslating)
}

// A release that raises the prompt contract is deployed. Under the default
// policy (ask) the next push and its run draft none of the AI translations
// made with the older prompt: a contract change re-drafts only where a
// project opted in or a person decided.
func TestOlderPrompt_ADeployDraftsNothingUnderTheDefaultPolicy(t *testing.T) {
	h := newOutageHarness(t)
	p := h.projectIn("older-prompt-deploy", "ws-older-prompt-deploy")
	_, made := madeWithContractOne(t, h, p)
	callsBefore := len(theOutageFake.snapshot())
	seen := make([]string, 0)
	for _, r := range h.runsOf(p) {
		seen = append(seen, r.ID)
	}

	require.NoError(t, h.s.startOnPushRun(pushOf(p, "b.json"), "push"))
	assert.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p, seen...).State)
	h.awaitSettled(p)

	assert.Len(t, theOutageFake.snapshot(), callsBefore, "no AI translation is drafted again")
	v := olderPromptOf(t, h.s, p)
	assert.Equal(t, made, v.Count, "they wait for a decision")
	assert.False(t, v.Retranslating)
}
