package server

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/host/reviewdeck"
	"github.com/neokapi/neokapi/memory"
)

// spentCredits is a workspace without credits that counts what is charged to it.
type spentCredits struct {
	zeroCreditBillingStore
	charges int
}

func (s *spentCredits) DeductCredits(context.Context, string, int64, string, string) error {
	s.charges++
	return nil
}

// onPlanTeam runs a handler in a workspace on the plan Team.
func onPlanTeam(h echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		if id, _ := c.Get("workspace_id").(string); id == "" {
			c.Set("workspace_id", "ws-1")
		}
		c.Set("workspace_plan", "team")
		return h(c)
	}
}

// The routes that call the AI within the request do not call it when the workspace
// has no credits, and nothing is written or charged.
func TestAIRoutes_WithoutCredits(t *testing.T) {
	t.Run("translate in the editor", func(t *testing.T) {
		s, cs, pid := seedTwoDocuments(t)
		s.PlatformConfig = platformconfig.NewInMemoryService(platformconfig.Defaults{AIProvider: "demo"}, nil)
		s.latestProviderConfig = noKey
		store := &spentCredits{}
		s.BillingStore, s.BillingHooks = store, &billing.UsageHooks{Store: store}
		before := storedTexts(t, cs, pid)

		rec, err := editorCall(t, s, http.MethodPost, pid, "/", `{"item":"docs/account.md","target_locale":"fr"}`, onPlanTeam(s.HandleAITranslate))

		require.NoError(t, err)
		require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
		assert.Equal(t, "credits_exhausted", decodeJSON[ErrorResponse](t, rec).Error)
		assert.Equal(t, before, storedTexts(t, cs, pid))
		assert.Zero(t, store.charges)
	})

	// The review keeps the fixes that need no AI, and has the reason.
	t.Run("a rewrite in the review", func(t *testing.T) {
		s, wsID := fixHarness(t)
		projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
		tm, err := s.wsStores.getMemory(t.Context(), "rc")
		require.NoError(t, err)
		require.NoError(t, tm.Add(t.Context(), memory.Entry{ID: "m1", Variants: map[model.LocaleID][]model.Run{
			"en": {model.TextR("Hello")}, "fr": {model.TextR("Salut")},
		}}))
		store := &spentCredits{}
		s.BillingStore, s.BillingHooks = store, &billing.UsageHooks{Store: store}

		rec := deckCall(t, s, onPlanTeam(s.HandleGetFixCandidates), wsID, projID, ids["Hello"], "u-reviewer", testReviewer, nil,
			url.Values{"locale": {"fr"}, "ai": {"true"}})

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		res := decodeJSON[fixCandidatesResponse](t, rec)
		require.Len(t, res.Candidates, 1)
		assert.Equal(t, reviewdeck.FixMemory, res.Candidates[0].Kind)
		assert.Equal(t, []string{"no AI rewrite: This workspace has no AI credits left. The owner can get more on the Billing page."}, res.Notes)
		assert.Zero(t, store.charges)
	})
}
