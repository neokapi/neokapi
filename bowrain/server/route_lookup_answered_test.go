package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// lookupContext is a request in test-ws on proj-a, with path values beside
// the project's, as the router hands them to a handler.
func lookupContext(extra ...echo.PathValue) (*echo.Context, *httptest.ResponseRecorder) {
	e := echo.New()
	rec := httptest.NewRecorder()
	c := e.NewContext(httptest.NewRequest(http.MethodGet, "/", nil), rec)
	c.SetPathValues(append(echo.PathValues{{Name: "ws", Value: "test"}, {Name: "id", Value: "proj-a"}}, extra...))
	c.Set("workspace_id", "test-ws")
	c.Set("user_id", "test-user")
	setCallerPermissions(c, platauth.PermViewContent|platauth.PermManageAutomation|platauth.PermReview|platauth.PermManageMembers)
	return c, rec
}

// assertAnswered checks that a lookup helper wrote one JSON error object with
// status and returned errAnswered, so a caller that stops on a non-nil error
// stops here.
func assertAnswered(t *testing.T, err error, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	require.ErrorIs(t, err, errAnswered, "a helper that wrote the response returns errAnswered")
	assert.Equal(t, status, rec.Code)
	dec := json.NewDecoder(rec.Body)
	var body map[string]any
	require.NoError(t, dec.Decode(&body))
	assert.Contains(t, body, "error")
	assert.False(t, dec.More(), "the body is the refusal alone")
}

// Each lookup helper that refuses returns a non-nil error, whatever it
// refused with: a missing record, another project's or workspace's record, or
// a built-in rule.
func TestRouteLookups_ARefusalReturnsErrAnswered(t *testing.T) {
	f := newAutomationScopeFixture(t)
	f.rule(t, "proj-b", "rule-other", false)
	f.rule(t, "proj-a", "rule-builtin", true)
	pg := f.s.ContentStore.(*bstore.PostgresStore)
	f.s.ReviewQueueStore = bstore.NewReviewQueueStore(pg.SQLDB())

	t.Run("rule of another project", func(t *testing.T) {
		c, rec := lookupContext()
		rule, err := f.s.changeableRule(c, "proj-a", "rule-other")
		assert.Nil(t, rule)
		assertAnswered(t, err, rec, http.StatusNotFound)
	})
	t.Run("built-in rule", func(t *testing.T) {
		c, rec := lookupContext()
		rule, err := f.s.changeableRule(c, "proj-a", "rule-builtin")
		assert.Nil(t, rule)
		assertAnswered(t, err, rec, http.StatusConflict)
	})
	t.Run("run", func(t *testing.T) {
		c, rec := lookupContext(echo.PathValue{Name: "runId", Value: "no-such-run"})
		run, err := f.s.runInRoute(c, platauth.PermViewContent)
		assert.Nil(t, run)
		assertAnswered(t, err, rec, http.StatusNotFound)
	})
	t.Run("task", func(t *testing.T) {
		c, rec := lookupContext(echo.PathValue{Name: "taskId", Value: "no-such-task"})
		task, err := f.s.taskInRoute(c)
		assert.Nil(t, task)
		assertAnswered(t, err, rec, http.StatusNotFound)
	})
	t.Run("review item", func(t *testing.T) {
		c, rec := lookupContext()
		item, err := f.s.reviewItemInRoute(c, "no-such-item")
		assert.Nil(t, item)
		assertAnswered(t, err, rec, http.StatusNotFound)
	})
	t.Run("a permission refusal is an error too", func(t *testing.T) {
		c, _ := lookupContext(echo.PathValue{Name: "runId", Value: "no-such-run"})
		setCallerPermissions(c, platauth.PermViewContent)
		_, err := f.s.runInRoute(c, platauth.PermManageAutomation)
		assert.ErrorIs(t, err, errAccessDenied)
	})
}
