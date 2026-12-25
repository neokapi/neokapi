package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/contextop"
)

// sodAuthStore is the workspace's separation-of-duties policy, its owner
// member-b and its admin member-a, who may approve what the owner decides. Every
// other call is outside what a deck decision reads.
type sodAuthStore struct {
	plainAuthStore
	mode platauth.SoDMode
	// err, when set, is what reading the policy fails with.
	err error
}

func (a *sodAuthStore) GetSoDMode(context.Context, string) (platauth.SoDMode, error) {
	return a.mode, a.err
}

func (a *sodAuthStore) GetMembership(ctx context.Context, ws, user string) (*platauth.Membership, error) {
	members, err := a.ListMembers(ctx, ws)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		if m.UserID == user {
			return m, nil
		}
	}
	return nil, sql.ErrNoRows
}

func (a *sodAuthStore) ListMembers(_ context.Context, ws string) ([]*platauth.Membership, error) {
	return []*platauth.Membership{
		{WorkspaceID: ws, UserID: "member-a", Role: platauth.RoleAdmin},
		{WorkspaceID: ws, UserID: "member-b", Role: platauth.RoleOwner},
	}, nil
}

func (a *sodAuthStore) GetUser(_ context.Context, id string) (*platauth.User, error) {
	return &platauth.User{ID: id, Name: id}, nil
}

// keepWithWording keeps card with text and returns the status and outcome.
func keepWithWording(t *testing.T, e *echo.Echo, pid string, card contextDeckCard, text string) (int, string) {
	t.Helper()
	var out struct {
		contextDeckDecideResponse
		Code string `json:"code"`
	}
	status := decideRoute(t, e, http.MethodPost, pid, "/context/deck/decide",
		contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, Action: "keep", Text: text}, &out)
	return status, out.Outcome
}

// recordsAbout lists the ledger's records of kind that name target.
func recordsAbout(t *testing.T, srv *Server, pid string, kind contextop.Kind, target string) []contextop.Record {
	t.Helper()
	ledger, err := srv.ContextLedger(t.Context(), pid, LedgerMember{UserID: "member-a"})
	require.NoError(t, err)
	records, err := ledger.Records(t.Context(), contextop.Filter{Kinds: []contextop.Kind{kind}})
	require.NoError(t, err)
	return slices.DeleteFunc(records, func(r contextop.Record) bool {
		if r.Target == target {
			return false
		}
		return r.Attest == nil || r.Attest.Item.ID != target
	})
}

// Under block, the reviewer's own wording is theirs to suggest, never to keep:
// the keep stands as a suggestion for a second person, nothing is attested,
// and the rule still waits.
func TestContextDeck_EditUnderSoDBlockStaysASuggestion(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, _, srv := deckServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	// member-a pushed the agent's rules, so under block another member
	// reviews them.
	caller.userID = "member-b"
	// The policy is read once the project is seeded, as a deck decision reads it.
	srv.AuthStore = &sodAuthStore{mode: platauth.SoDBlock}

	signIn := deckCardWhere(t, readContextDeck(t, e, pid, ""), termCard("Sign In", "Sign in"))
	require.Contains(t, signIn.Actions, "edit")
	status, outcome := keepWithWording(t, e, pid, signIn, "Log in")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, deckOutcomeSuggested, outcome)

	keeps := recordsAbout(t, srv, pid, contextop.KindKeep, signIn.Item.ID)
	require.Len(t, keeps, 1, "the keep is recorded")
	rule, ok := keeps[0].Subject.Rule()
	require.True(t, ok)
	assert.Equal(t, "Log in", rule.Replacement, "with the reviewer's wording")
	assert.Equal(t, optypes.StatusSuggested, keeps[0].Status, "as a suggestion for a second person")
	assert.Empty(t, recordsAbout(t, srv, pid, contextop.KindAttest, signIn.Item.ID), "the reviewer attests nothing")

	after := readContextDeck(t, e, pid, "")
	still := deckCardWhere(t, after, func(c contextDeckCard) bool { return c.Term != nil && c.Term.Term == "Sign In" })
	assert.Equal(t, "suggested", still.Status, "the rule waits for a second person")
}

// With the policy off, the reviewer keeps their own wording, and the
// attestation rests on the card as it reads after the keep.
func TestContextDeck_EditUnderSoDOffIsKeptOnTheFreshBasis(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, _, srv := deckServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	// The policy is read once the project is seeded, as a deck decision reads it.
	srv.AuthStore = &sodAuthStore{mode: platauth.SoDOff}

	signIn := deckCardWhere(t, readContextDeck(t, e, pid, ""), termCard("Sign In", "Sign in"))
	status, outcome := keepWithWording(t, e, pid, signIn, "Log in")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, deckOutcomeKept, outcome)

	attests := recordsAbout(t, srv, pid, contextop.KindAttest, signIn.Item.ID)
	require.Len(t, attests, 1)
	assert.Equal(t, optypes.ActorPerson, attests[0].Actor.Kind)
	assert.Equal(t, contextop.BasisAgentAuthored, attests[0].Attest.Basis, "the fresh card's basis: an agent wrote the rule")
	assert.NotEqual(t, signIn.Revision, attests[0].Attest.Revision, "the revision the keep gave the rule")
	for _, c := range readContextDeck(t, e, pid, "").Cards {
		assert.False(t, c.Term != nil && c.Term.Term == "Sign In", "the kept rule waits no longer")
	}
}

// attestEdited judges the card afresh: the basis of the card the reviewer saw
// is never carried over, and a tool never attests.
func TestAttestEditedUsesTheFreshCardOnly(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, _, srv := deckServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	// member-a pushed the agent's rules, so under block another member
	// reviews them.
	caller.userID = "member-b"
	// The policy is read once the project is seeded, as a deck decision reads it.
	srv.AuthStore = &sodAuthStore{mode: platauth.SoDBlock}

	// Under block the edited keep stands as a suggestion, so the rule is
	// dealt again with a basis judged for this reader.
	signIn := deckCardWhere(t, readContextDeck(t, e, pid, ""), termCard("Sign In", "Sign in"))
	_, outcome := keepWithWording(t, e, pid, signIn, "Log in")
	require.Equal(t, deckOutcomeSuggested, outcome)
	fresh := deckCardWhere(t, readContextDeck(t, e, pid, ""), func(c contextDeckCard) bool { return c.Term != nil && c.Term.Term == "Sign In" })
	require.Equal(t, contextop.BasisAgentAuthored, fresh.Basis)

	attest := func(stale contextDeckCard, member LedgerMember) {
		t.Helper()
		g := e.Group("/api/v1/:ws")
		g.POST("/:id/test-attest-edited", func(c *echo.Context) error {
			c.Set("user_id", caller.userID)
			c.Set("workspace_id", "ws")
			setCallerPermissions(c, caller.perms)
			src, rv, err := srv.deckRequest(c)
			require.NoError(t, err)
			st := &decideState{project: src.project, key: src.key, member: member, reader: optypes.Actor{Kind: optypes.ActorPerson, Name: rv.name}, byID: map[string]contextop.Record{}}
			srv.attestEdited(c, st, stale, "")
			return c.NoContent(http.StatusNoContent)
		})
		require.Equal(t, http.StatusNoContent, decideRoute(t, e, http.MethodPost, pid, "/test-attest-edited", nil, nil))
	}

	// A tool never attests, whatever the card says.
	stale := signIn
	stale.Basis = contextop.BasisPeer
	attest(stale, LedgerMember{UserID: "member-b", Permissions: caller.perms, Tool: "dogfood-sync"})
	assert.Empty(t, recordsAbout(t, srv, pid, contextop.KindAttest, signIn.Item.ID))

	// A person's attestation takes the fresh card's basis and revision, never
	// the stale card's.
	attest(stale, LedgerMember{UserID: "member-b", Permissions: caller.perms})
	attests := recordsAbout(t, srv, pid, contextop.KindAttest, signIn.Item.ID)
	require.Len(t, attests, 1)
	assert.Equal(t, fresh.Basis, attests[0].Attest.Basis)
	assert.NotEqual(t, contextop.BasisPeer, attests[0].Attest.Basis)
	assert.Equal(t, fresh.Revision, attests[0].Attest.Revision)
}

// A policy the store cannot read refuses the decision with a server error
// that names nothing of the failure, and records no keep and no attestation:
// an unreadable policy is never read as off.
func TestContextDeck_EditWithUnreadableSoDPolicyIsRefused(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, _, srv := deckServer(t, caller)
	pid := seedDecideParity(t, e, cs)
	// member-a pushed the agent's rules; another member reviews them.
	caller.userID = "member-b"
	signIn := deckCardWhere(t, readContextDeck(t, e, pid, ""), termCard("Sign In", "Sign in"))
	srv.AuthStore = &sodAuthStore{err: errors.New("pq: relation workspace_policies does not exist")}

	rec := (&routeRemote{h: e}).do(t.Context(), http.MethodPost, "/api/v1/ws/"+pid+"/context/deck/decide",
		mustJSON(t, contextDeckDecideRequest{Item: signIn.Item, Revision: signIn.Revision, Action: "keep", Text: "Log in"}))
	assert.GreaterOrEqual(t, rec.Code, http.StatusInternalServerError)
	assert.NotContains(t, rec.Body.String(), "workspace_policies", "the store's error stays out of the response")
	assert.Empty(t, recordsAbout(t, srv, pid, contextop.KindKeep, signIn.Item.ID), "no keep is recorded")
	assert.Empty(t, recordsAbout(t, srv, pid, contextop.KindAttest, signIn.Item.ID), "no attestation is recorded")
}
