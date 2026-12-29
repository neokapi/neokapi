package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
)

func recheckStream(t *testing.T, s *Server, projectID, body string, perms platauth.Permission) (*httptest.ResponseRecorder, error) {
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
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: projectID}, {Name: "stream", Value: "main"}})
	return rec, s.HandleRecheckStream(c)
}

// failingTargets leaves a converged project whose terms keep "Bravo" with two
// French translations of b.json that drop it: the first as a model drafted
// it, the second as a person wrote it. Nothing marks a recheck. It returns
// the second block's id.
func failingTargets(t *testing.T, h *outageHarness, p string) string {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	require.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
	h.awaitSettled(p)

	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	var stored []*model.Block
	var person string
	for _, sb := range blocks {
		switch sb.Block.SourceText() {
		case "Bravo sentence number 1":
			sb.Block.SetTargetText(model.LocaleFrench, "Phrase numéro 1")
		case "Bravo sentence number 2":
			person = sb.Block.ID
		}
		stored = append(stored, sb.Block)
	}
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "main", "b.json", stored))
	require.NotEmpty(t, person)
	writeTarget(t, h.s, p, person, "u-grace", "Phrase numéro 2", model.Origin{Kind: model.OriginHuman})

	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.Properties = map[string]string{"dnt_terms": "Bravo"}
	require.NoError(t, h.cs.UpdateProject(ctx, proj))
	return person
}

func frenchTargetOf(t *testing.T, h *outageHarness, p, blockID string) string {
	t.Helper()
	sb, err := h.cs.GetBlock(t.Context(), p, "main", blockID)
	require.NoError(t, err)
	return sb.Block.TargetText(model.LocaleFrench)
}

// After a fault that left a model's drafts failing the checks is fixed, a
// person who manages the project asks for a recheck. The run it starts drafts
// again the failing translation a model wrote, and leaves the one a person
// wrote as it is. The action is recorded with the person who took it.
func TestRecheckStream_RedraftsTheFailingModelDrafts(t *testing.T) {
	h := newOutageHarness(t)
	p := h.projectIn("recheck-request", "ws-recheck-request")
	person := failingTargets(t, h, p)
	recorded := make(chan platev.Event, 1)
	h.s.EventBus.Subscribe(platev.EventWorkRechecked, func(ev platev.Event) { recorded <- ev })
	callsBefore := len(theOutageFake.snapshot())

	rec, err := recheckStream(t, h.s, p, `{"locale":"fr"}`, platauth.PermManageProject)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out RecheckResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotEmpty(t, out.RunID, "the request starts the run that rechecks the stream")

	ev := <-recorded
	assert.Equal(t, "u-ada", ev.Actor)
	assert.Equal(t, "fr", ev.Data["locale"])

	// The person's translation still fails, so the run parks on the checks
	// and the item stays owed, to a person. No further run starts.
	done := h.await(out.RunID)
	require.Eventually(t, func() bool { return h.leaseOf(p, "main") == "" }, 30*time.Second, 50*time.Millisecond)
	assert.Equal(t, bstore.ConvergenceRunParked, done.State)
	assert.Equal(t, convergence.StallChecksFailing, done.StallReason)
	assert.Equal(t, []string{"b.json/fr"}, h.workLeft(p))
	assert.Len(t, h.runsOf(p), 2, "the push and the recheck")
	sent := theOutageFake.asked()[callsBefore:]
	require.Len(t, sent, 1, "one call drafts the failing translation")
	assert.Contains(t, sent[0], "sentence number 1", "the model's failing draft is drafted again")
	assert.NotContains(t, sent[0], "sentence number 2", "a person's translation is never sent to be drafted again")
	blocks, err := h.cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	for _, sb := range blocks {
		if sb.Block.ID == person {
			continue
		}
		assert.Contains(t, sb.Block.TargetText(model.LocaleFrench), "Bravo")
	}
	assert.Equal(t, "Phrase numéro 2", frenchTargetOf(t, h, p, person), "a person's translation is never drafted again")
}

// Only a member who manages the project may ask for a recheck, and only in a
// language the project translates into. A refused request marks nothing.
func TestRecheckStream_Refusals(t *testing.T) {
	h := newOutageHarness(t)
	p := h.projectIn("recheck-refused", "ws-recheck-refused")
	failingTargets(t, h, p)

	rec, err := recheckStream(t, h.s, p, `{}`, platauth.PermTranslate|platauth.PermManageConnectors)
	require.ErrorIs(t, err, errAccessDenied)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	rec, err = recheckStream(t, h.s, p, `{"locale":"de"}`, platauth.PermManageProject)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, h.workLeft(p), "nothing is marked")
}

// A recheck whose language is only partly covered when the run starts checks
// nothing at its first derive: the run drafts the new item first. The checks
// run once the language is covered, after the pass, and find the failing
// translations then. The run takes another pass and drafts them, though the
// pass that found them demoted more units than it drafted.
func TestRecheckStream_DraftsFailuresFoundAfterThePass(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := h.projectIn("recheck-partly-covered", "ws-recheck-partly-covered")
	require.NoError(t, h.s.startOnPushRun(pushOf(p, "a.json", "b.json"), "push"))
	require.Equal(t, bstore.ConvergenceRunConverged, h.awaitView(p).State)
	h.awaitSettled(p)

	// Two of b.json's model drafts drop "Bravo", which the project then keeps
	// as it is; a new item leaves French short of full coverage.
	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	var stored []*model.Block
	for _, sb := range blocks {
		switch sb.Block.SourceText() {
		case "Bravo sentence number 1":
			sb.Block.SetTargetText(model.LocaleFrench, "Phrase numéro 1")
		case "Bravo sentence number 2":
			sb.Block.SetTargetText(model.LocaleFrench, "Phrase numéro 2")
		}
		stored = append(stored, sb.Block)
	}
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "main", "b.json", stored))
	proj, err := h.cs.GetProject(ctx, p)
	require.NoError(t, err)
	proj.Properties = map[string]string{"dnt_terms": "Bravo"}
	require.NoError(t, h.cs.UpdateProject(ctx, proj))
	h.addItem(p, "c.json", "Charlie", 1)
	callsBefore := len(theOutageFake.snapshot())

	rec, err := recheckStream(t, h.s, p, `{"locale":"fr"}`, platauth.PermManageProject)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out RecheckResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.NotEmpty(t, out.RunID)

	done := h.await(out.RunID)
	h.awaitSettled(p)
	assert.Equal(t, bstore.ConvergenceRunConverged, done.State, "the run drafts what its own checks found")
	assert.Len(t, h.runsOf(p), 2, "the push and the recheck: no later run was needed")
	var bravo int
	for _, c := range theOutageFake.asked()[callsBefore:] {
		if strings.Contains(c, "sentence number 1") || strings.Contains(c, "sentence number 2") {
			bravo++
		}
	}
	assert.Positive(t, bravo, "the failing drafts are sent to the AI service")
	blocks, err = h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "b.json"})
	require.NoError(t, err)
	for _, sb := range blocks {
		assert.Contains(t, sb.Block.TargetText(model.LocaleFrench), "Bravo", "every translation keeps the term")
	}
}
