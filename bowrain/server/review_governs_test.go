package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/contextop/optypes"
)

// A member who may manage terms but not review a governed change may not
// keep a suggestion that would put a governed rule in force, on the deck or
// on the project's terms suggestions. Admission refuses the deck's keep, and
// nothing comes into force.
func TestKeep_AGovernedSuggestionNeedsTheReviewPermissionOnEveryRoute(t *testing.T) {
	t.Run("deck", func(t *testing.T) {
		env := newMatrixEnv(t, backendPostgres)
		f := env.fixture(t)
		d, rule := recordRule(t, f.KeyA, payloadActor(pTranslator), "mx-governs-deck")
		accepted, raw := env.pushOps(t, pTranslator, f, f.A, pushedWriter(pTranslator), desktopOps(t, d, f.KeyA)...)
		require.True(t, accepted, raw)
		require.NoError(t, env.s.AuthStore.SetWorkspaceRoleOverride(t.Context(), "test-ws", platauth.RoleAdmin, platauth.PermAll&^reviewPermission))

		card := deckCardWhere(t, deckAs(t, env, f, pAdmin), func(c contextDeckCard) bool { return c.Item.ID == rule.ID })
		status, body := keepAs(t, env, f, pAdmin, card)
		assert.Equal(t, http.StatusForbidden, status, body)
		assert.NotEqual(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID), "nothing comes into force")
	})
	t.Run("suggestions", func(t *testing.T) {
		env, f, _ := changeSetEnv(t)
		op, out := pushTerms(t, env, f, pTranslator, banned("c-governs-sg", "governsword"))
		require.Nil(t, out)
		require.NoError(t, env.s.AuthStore.SetWorkspaceRoleOverride(t.Context(), "test-ws", platauth.RoleAdmin, platauth.PermAll&^reviewPermission))
		status, refusal := keepSuggestion(t, env, f, pAdmin, op)
		assert.Equal(t, http.StatusForbidden, status, refusal.Error)
		assert.Equal(t, keepRefusedNoPermission, refusal.Code)
		assert.Empty(t, env.termStatus(t, "c-governs-sg"), "nothing comes into force")
	})
}
