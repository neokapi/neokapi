package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/model"
)

// approvePassingAs runs the bulk pass as user with body.
func approvePassingAs(t *testing.T, s *Server, wsID, projID, user, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := s.GetEcho().NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "rc"}, {Name: "id", Value: projID}})
	c.Set("workspace_id", wsID)
	c.Set("user_id", user)
	setCallerPermissions(c, platauth.PermAll)
	require.NoError(t, s.HandleApprovePassing(c))
	return rec
}

// The bulk pass takes the co-authorship filter the person reviewed under,
// and approves nothing outside it.
func TestApprovePassing_HonoursTheCoAuthoredFilter(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	// With the policy off the director's approval of their own drafts
	// decides, so the pass shows the filter alone.
	// TestApprovePassing_RecordsSelfReviewsOfDirectedWork covers a policy.
	require.NoError(t, s.AuthStore.SetSoDMode(t.Context(), wsID, platauth.SoDOff))
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{
		pendingFrBlock("b1", "Hello", "Bonjour"),
		pendingFrBlock("b2", "Bye", "Au revoir"),
		pendingFrBlock("b3", "Thanks", "Merci"),
		pendingFrBlock("b4", "Yes", "Oui"),
	})
	writeTarget(t, s, projID, ids["Hello"], "u-director", "Bonjour à tous", model.Origin{Kind: model.OriginAI, Engine: "Claude"})
	writeTarget(t, s, projID, ids["Bye"], "u-other", "À bientôt", model.Origin{Kind: model.OriginAgent})
	writeTarget(t, s, projID, ids["Thanks"], "u-other", "Merci bien", model.Origin{Kind: model.OriginHuman})
	writeTarget(t, s, projID, ids["Yes"], "u-other", "Oui oui", model.Origin{Kind: model.OriginMT, Engine: "deepl"})

	status := func(name string) model.TargetStatus {
		t.Helper()
		sb, err := s.ContentStore.GetBlock(t.Context(), projID, "main", ids[name])
		require.NoError(t, err)
		ed, _ := sb.Block.TargetEdition("fr")
		return model.TargetStatus(ed.Status)
	}

	rec := approvePassingAs(t, s, wsID, projID, "u-director", `{"coauthored":"someone"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Under Mine, the director approves the draft they pushed and nothing else.
	rec = approvePassingAs(t, s, wsID, projID, "u-director", `{"coauthored":"mine"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	res := decodeJSON[ApprovePassingResponse](t, rec)
	assert.Equal(t, 1, res.Approved, "%+v", res)
	assert.Equal(t, 3, res.RemainingPending, "the others' passing translations stay pending")
	assert.Equal(t, model.TargetStatusEstablished, status("Hello"))
	for _, other := range []string{"Bye", "Thanks", "Yes"} {
		assert.NotEqual(t, model.TargetStatusEstablished, status(other), other)
	}

	// Under Co-authored, the agent's draft goes too; a person's translation
	// and machine translation stay.
	rec = approvePassingAs(t, s, wsID, projID, "u-director", `{"coauthored":"agent"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, decodeJSON[ApprovePassingResponse](t, rec).Approved)
	assert.Equal(t, model.TargetStatusEstablished, status("Bye"))
	assert.NotEqual(t, model.TargetStatusEstablished, status("Thanks"))
	assert.NotEqual(t, model.TargetStatusEstablished, status("Yes"))

	// With no filter, the rest goes.
	rec = approvePassingAs(t, s, wsID, projID, "u-director", `{}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 2, decodeJSON[ApprovePassingResponse](t, rec).Approved)
}
