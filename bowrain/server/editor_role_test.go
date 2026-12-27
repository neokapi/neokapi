package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/contextop"
)

// A member with the role Editor limited to one brand decides the suggested
// terms of that brand, and none of another brand or of the whole project. When
// a Reviewer of the same brand keeps one, it is still a suggestion.
func TestEditorOfOneBrandDecidesItsTermsAlone(t *testing.T) {
	srv, owner, wsSlug, wsID, pid := newKeyedProjectMembersTestServer(t, "site")
	ctx := t.Context()
	setPlan(t, srv, wsID, billing.PlanTeam)

	project := "/api/v1/" + wsSlug + "/" + pid
	join := func(email, role string) (bearer string) {
		t.Helper()
		u := &platauth.User{Email: email, Name: email}
		require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
		require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, platauth.RoleMember))
		rec := membersRequest(t, srv, http.MethodPost, project+"/members", owner, map[string]any{
			"user_id": u.ID, "role_id": roleIDNamed(t, srv, wsID, role),
			"coordinates": map[string]string{"brand": "acme"},
		})
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		bearer, err := platauth.GenerateToken(u, srv.Config.JWTSecret, time.Hour)
		require.NoError(t, err)
		return bearer
	}
	editor, reviewer := join("editor@example.com", "editor"), join("reviewer@example.com", "reviewer")

	d := newDesktop(t, "site")
	atAcme := d.observeAt(t, "use", "utilise", map[string]string{"brand": "acme"}).ID
	atOther := d.observeAt(t, "sign in", "login", map[string]string{"brand": "other"}).ID
	everywhere := d.observe(t, "start", "commence").ID
	r := &routeRemote{h: srv.GetEcho(), base: project + "/context/objects", bearer: owner}
	require.NoError(t, r.Put(ctx, d.push(t)...))

	// keep decides on the suggested rule as the app does: it reads the card and
	// sends back what the card showed.
	keep := func(bearer, op string) (int, contextDeckDecideResponse) {
		t.Helper()
		rec := membersRequest(t, srv, http.MethodGet, project+"/context/deck/card?kind="+string(contextop.ItemOp)+"&item="+op, bearer, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var card contextDeckCard
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &card))
		rec = membersRequest(t, srv, http.MethodPost, project+"/context/deck/decide", bearer, contextDeckDecideRequest{
			Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: deckActionKeep,
		})
		var out contextDeckDecideResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	for _, tt := range []struct {
		name, who, op string
		code          int
		outcome       string
	}{
		{"a reviewer of acme, at acme", reviewer, atAcme, http.StatusOK, "suggested"},
		{"the editor of acme, at another brand", editor, atOther, http.StatusForbidden, ""},
		{"the editor of acme, for the whole project", editor, everywhere, http.StatusForbidden, ""},
		{"the editor of acme, at acme", editor, atAcme, http.StatusOK, "kept"},
	} {
		code, out := keep(tt.who, tt.op)
		assert.Equal(t, tt.code, code, tt.name)
		assert.Equal(t, tt.outcome, out.Outcome, tt.name)
	}
}
