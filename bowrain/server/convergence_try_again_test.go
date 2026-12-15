package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
)

// needsPersonProject runs the project until a.json needs a person in French:
// its drafts keep coming back blank.
func needsPersonProject(t *testing.T, h *outageHarness, name string) string {
	t.Helper()
	p := h.project(name)
	theOutageFake.blank("Alpha")
	t.Cleanup(func() { theOutageFake.blank("") })
	for range bstore.MaxDraftAttempts + 1 {
		if h.await(h.start(h.s, p).ID).StallReason == StallNeedsPerson {
			break
		}
	}
	left, err := h.runs.NeedsPerson(t.Context(), p, "main")
	require.NoError(t, err)
	require.Equal(t, map[string]map[string]bool{"fr": {"a.json": true}}, left)
	return p
}

func tryAgain(t *testing.T, s *Server, projectID, body string, perms platauth.Permission) (*httptest.ResponseRecorder, error) {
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
	return rec, s.HandleTryNeedsPersonAgain(c)
}

// Once the cause of the failed drafts is fixed, a person who manages the
// project tries again: the rows go back to the runs, the run the request
// starts drafts them, and the action is recorded with the person who took it.
func TestTryAgain_ReopenedRowsAreDrafted(t *testing.T) {
	h := newOutageHarness(t)
	p := needsPersonProject(t, h, "try-again")
	recorded := make(chan platev.Event, 1)
	h.s.EventBus.Subscribe(platev.EventWorkTriedAgain, func(ev platev.Event) { recorded <- ev })

	theOutageFake.blank("")
	rec, err := tryAgain(t, h.s, p, `{"locale":"fr"}`, platauth.PermManageProject)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out TryAgainResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, []TryAgainRow{{Item: "a.json", Locale: "fr"}}, out.Reopened)
	assert.Empty(t, out.Kept)
	require.NotEmpty(t, out.RunID, "the request starts the run that drafts them")

	ev := <-recorded
	assert.Equal(t, "u-ada", ev.Actor)
	assert.Equal(t, p, ev.ProjectID)
	assert.Equal(t, "1", ev.Data["reopened_count"])
	assert.Equal(t, "a.json", ev.Data["items"])
	assert.Equal(t, "Ada", ev.Data["actor_name"])

	done := h.await(out.RunID)
	assert.Equal(t, bstore.ConvergenceRunConverged, done.State)
	assert.Equal(t, 3, h.frenchTargets(p, "Alpha"), "the reopened item is drafted")
	left, err := h.runs.NeedsPerson(t.Context(), p, "main")
	require.NoError(t, err)
	assert.Empty(t, left)
}

// Only a member who manages the project may try again. A refused request
// changes nothing.
func TestTryAgain_NeedsManageProject(t *testing.T) {
	h := newOutageHarness(t)
	p := needsPersonProject(t, h, "try-again-refused")

	rec, err := tryAgain(t, h.s, p, `{}`, platauth.PermTranslate|platauth.PermManageConnectors)
	require.ErrorIs(t, err, errAccessDenied)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	scope, err := h.runs.ReadDraftScope(t.Context(), p, "main", "a.json", "fr")
	require.NoError(t, err)
	assert.Equal(t, bstore.WorkNeedsPerson, scope.State)
	assert.Equal(t, bstore.MaxDraftAttempts, scope.Attempts)
}

// A person who translated in the item after its drafts stopped is answering
// it: trying again keeps that row as it is, and names it as kept.
func TestTryAgain_KeepsARowAPersonIsTranslating(t *testing.T) {
	h := newOutageHarness(t)
	ctx := context.Background()
	p := needsPersonProject(t, h, "try-again-person")

	blocks, err := h.cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p, Stream: "main", ItemName: "a.json"})
	require.NoError(t, err)
	var alpha string
	for _, b := range blocks {
		if strings.Contains(b.Block.SourceText(), "Alpha") {
			alpha = b.ID
			break
		}
	}
	require.NotEmpty(t, alpha)
	writeTarget(t, h.s, p, alpha, "u-grace", "Alpha, phrase numéro zéro", model.Origin{Kind: model.OriginHuman})

	theOutageFake.blank("")
	rec, err := tryAgain(t, h.s, p, `{"items":["a.json"]}`, platauth.PermManageProject)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out TryAgainResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Empty(t, out.Reopened)
	assert.Equal(t, []TryAgainRow{{Item: "a.json", Locale: "fr"}}, out.Kept)
	assert.Empty(t, out.RunID, "nothing was reopened, so no run starts")

	scope, err := h.runs.ReadDraftScope(ctx, p, "main", "a.json", "fr")
	require.NoError(t, err)
	assert.Equal(t, bstore.WorkNeedsPerson, scope.State, "the row is left to the person")
	assert.Equal(t, bstore.MaxDraftAttempts, scope.Attempts)
}
