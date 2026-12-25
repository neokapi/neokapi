package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// keptBefore records an answer that keeps a rule of project A as a log can hold
// it from before the server wrote the terms with each.
func (env *matrixEnv) keptBefore(t *testing.T, f *matrixFixture, by platstore.Pusher, rule string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"target": rule, "actor": personNamed("A member")})
	require.NoError(t, err)
	at := time.Now()
	env.logWriteIn(t, f.A, by, workspace.Op{
		ID: workspace.NewOpID(at, ""), Project: f.KeyA, Kind: contextop.OpKindPrefix + string(contextop.KindKeep), At: at, Payload: body,
	})
	ledger, err := env.s.ContextSettler(f.A)
	require.NoError(t, err)
	kept, err := ledger.Get(t.Context(), rule)
	require.NoError(t, err)
	require.Equal(t, optypes.StatusEstablished, kept.Status)
	// A keep in Review records that the member read the rule.
	body, err = json.Marshal(map[string]any{"target": rule, "actor": personNamed("A member"), "attest": contextop.Attestation{
		Item: contextop.ItemRef{Kind: contextop.ItemOp, ID: rule}, Revision: kept.Revision, Verdict: contextop.VerdictKeep, Basis: contextop.BasisPeer,
	}})
	require.NoError(t, err)
	env.logWriteIn(t, f.A, by, workspace.Op{
		ID: workspace.NewOpID(at, workspace.NewOpID(at, "")), Project: f.KeyA, Kind: contextop.OpKindPrefix + string(contextop.KindAttest), At: at, Payload: body,
	})
}

// uncarried are the projects the pass has yet to do, and setUncarried makes a
// project one, as it is after the upgrade.
func (env *matrixEnv) uncarried(t *testing.T) (out []string) {
	t.Helper()
	projects, err := env.cs.UncarriedProjects(t.Context(), "", 10)
	require.NoError(t, err)
	for _, p := range projects {
		out = append(out, p.ID)
	}
	return out
}

func (env *matrixEnv) setUncarried(t *testing.T, projectID string) {
	t.Helper()
	_, err := env.cs.DB().ExecContext(t.Context(), `UPDATE projects SET rules_carried_at = NULL WHERE id = $1`, projectID)
	require.NoError(t, err)
}

// Rules that were kept before the server wrote the terms with an answer come
// into force beside its start, once, however many servers start. A rule whose
// keeper has left waits for somebody else, and its card says so.
func TestPastRules_AreCarriedOutOnce(t *testing.T) {
	env, f := writerEnv(t)
	ids := env.suggestedByAgent(t, f, profile.TermRule{Term: "widgetron"}, profile.TermRule{Term: "gadgetron"}, profile.TermRule{Term: "doodad"})
	env.keptBefore(t, f, platstore.Member(matrixManager), ids[0])
	env.keptBefore(t, f, platstore.Member(matrixAdmin), ids[1])
	env.keptBefore(t, f, platstore.Member(matrixAdmin), ids[2])
	ws, err := env.s.AuthStore.GetWorkspaceBySlug(t.Context(), "test")
	require.NoError(t, err)
	require.NoError(t, env.s.addProjectCreatorMembership(t.Context(), ws.ID, f.A, matrixAdmin), "a role in the project outlives the membership")
	require.NoError(t, env.s.AuthStore.RemoveMember(t.Context(), ws.ID, matrixAdmin, []platauth.Role{platauth.RoleAdmin}))
	require.Empty(t, env.uncarried(t), "a project created today holds no such answer")
	env.setUncarried(t, f.A)
	_, held := env.judges(t, f.A, "widgetron")
	require.False(t, held)

	stopped, stop := context.WithCancel(t.Context())
	stop()
	assert.False(t, env.s.carryOutPastRules(stopped, env.cs))
	assert.Equal(t, []string{f.A}, env.uncarried(t), "a run that was stopped leaves the project for the next")

	ended := make(chan bool)
	for range 2 {
		go func() { ended <- env.s.carryOutPastRules(t.Context(), env.cs) }()
	}
	assert.True(t, <-ended)
	assert.True(t, <-ended)
	assert.Empty(t, env.uncarried(t))

	_, held = env.judges(t, f.A, "widgetron")
	assert.True(t, held)
	assert.False(t, env.asksAbout(t, f, pOwner, "widgetron"))
	entries, err := admission.ReadProjectLog(t.Context(), env.cs, f.A, f.KeyA)
	require.NoError(t, err)
	writes := 0
	for _, e := range entries {
		if e.Op.Kind == projector.KindTerms {
			writes++
			assert.Equal(t, platstore.Member(matrixManager), e.PushedBy)
		}
	}
	assert.Equal(t, 1, writes, "one of two servers does the work")

	_, held = env.judges(t, f.A, "gadgetron")
	assert.False(t, held)
	for i, word := range map[int]string{1: "gadgetron", 2: "doodad"} {
		card := env.ruleCard(t, f, pManager, ids[i])
		assert.Equal(t, string(optypes.StatusSuggested), card.Status, word)
		assert.Equal(t, &contextDeckLapse{By: env.s.personName(t.Context(), matrixAdmin), Why: workspace.LapseRights}, card.Lapsed, word)
		status, raw := keepAs(t, env, f, pManager, card)
		require.Equal(t, 200, status, raw)
		_, held = env.judges(t, f.A, word)
		assert.True(t, held, "somebody else keeps %s", word)
		assert.False(t, env.asksAboutRule(t, f, pManager, ids[i]), word)
	}
}

// tokensUnread is an auth store that cannot read an API token.
type tokensUnread struct{ auth.AuthStore }

func (tokensUnread) GetAPITokenByID(context.Context, string) (*platauth.APIToken, error) {
	return nil, errNoAnswer
}

// An answer that an API token gave is worth what the token may do today. One
// that is gone or has expired may do nothing, whatever its member may do.
func TestPastRules_AnAnswerHasTheLimitsOfItsToken(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	for _, tt := range []struct {
		name    string
		scopes  string
		expires *time.Time
		gone    bool
		held    bool
	}{
		{name: "one that may do everything", scopes: `["*"]`, held: true},
		{name: "one that only translates", scopes: `["translate"]`},
		{name: "one of another project", scopes: `["B"]`},
		{name: "one that has expired", scopes: `["*"]`, expires: &past},
		{name: "one that was deleted", scopes: `["*"]`, gone: true},
		{name: "one that only translated, and was deleted", scopes: `["translate"]`, gone: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env, f := writerEnv(t)
			if tt.scopes == `["B"]` {
				tt.scopes = `["project:` + f.B + `:admin"]`
			}
			rule := env.suggestedByAgent(t, f, profile.TermRule{Term: "widgetron"})[0]
			token := &platauth.APIToken{ID: "tok-past", UserID: matrixOwner, WorkspaceID: "test-ws", Name: "past", TokenPrefix: "bwt_past", Scopes: tt.scopes, ExpiresAt: tt.expires}
			require.NoError(t, env.s.AuthStore.CreateAPIToken(t.Context(), token, "hash-past"))
			env.keptBefore(t, f, platstore.Pusher{UserID: matrixOwner, TokenID: token.ID}, rule)
			if tt.gone {
				require.NoError(t, env.s.AuthStore.DeleteAPIToken(t.Context(), token.ID))
			}
			env.setUncarried(t, f.A)

			live := env.s.AuthStore
			env.s.AuthStore = tokensUnread{live}
			assert.False(t, env.s.carryOutPastRules(t.Context(), env.cs))
			env.s.AuthStore = live
			assert.Equal(t, []string{f.A}, env.uncarried(t), "a token that could not be read is asked about again")
			require.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule))

			require.True(t, env.s.carryOutPastRules(t.Context(), env.cs))
			_, held := env.judges(t, f.A, "widgetron")
			assert.Equal(t, tt.held, held)
			if tt.held {
				return
			}
			card := env.ruleCard(t, f, pManager, rule)
			assert.Equal(t, string(optypes.StatusSuggested), card.Status)
			assert.Equal(t, workspace.LapseToken, card.Lapsed.Why)
		})
	}
}
