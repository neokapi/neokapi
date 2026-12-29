package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/billing/stripetest"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/core/id"
)

// signIns records the sign-ins that were deleted at the identity provider.
type signIns struct {
	deleted []string
	access  []string
	err     error
}

func (d *signIns) DeleteSignIn(_ context.Context, subject, access string) error {
	if d.err != nil {
		return d.err
	}
	d.deleted, d.access = append(d.deleted, subject), append(d.access, access)
	return nil
}

// accountEnv is a server with an identity provider.
type accountEnv struct {
	*addressEnv
	provider *signingProvider
	signIns  *signIns
	// claims are what the next fresh sign-in returns.
	claims map[string]any
}

func newAccountEnv(t *testing.T) *accountEnv {
	t.Helper()
	return accountEnvOf(t, newAddressEnv(t))
}

func accountEnvOf(t *testing.T, base *addressEnv) *accountEnv {
	t.Helper()
	e := &accountEnv{addressEnv: base, provider: newSigningProvider(t), signIns: &signIns{}}
	e.one.Config.OIDCIssuerURL, e.one.Config.OIDCClientID = e.provider.URL, "test-client"
	e.one.SignInDeleter = e.signIns
	e.provider.answer = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"access_token": "access-of-the-person", "token_type": "Bearer", "id_token": e.provider.idToken(t, e.claims),
		})
	}
	return e
}

// view is what the page shows for a person.
func (e *accountEnv) view(t *testing.T, token string) accountDeletionView {
	t.Helper()
	code, body := e.call(t, e.one, token, http.MethodGet, "account/deletion", "")
	require.Equal(t, http.StatusOK, code, body)
	var view accountDeletionView
	require.NoError(t, json.Unmarshal([]byte(body), &view), body)
	return view
}

// fates are the workspaces of the page by their address.
func (e *accountEnv) fates(t *testing.T, token string) map[string]string {
	t.Helper()
	fates := map[string]string{}
	for _, w := range e.view(t, token).Workspaces {
		fates[w.Slug] = string(w.Fate)
	}
	return fates
}

// confirm sends the address and the workspaces that go, as the page does.
func (e *accountEnv) confirm(t *testing.T, token, email string) (int, string) {
	t.Helper()
	ids := []string{}
	for _, w := range e.view(t, token).Workspaces {
		if w.Fate == "deleted" {
			ids = append(ids, w.ID)
		}
	}
	body, err := json.Marshal(deleteAccountRequest{Email: email, WorkspaceIDs: ids})
	require.NoError(t, err)
	return e.call(t, e.one, token, http.MethodPost, "account/deletion", string(body))
}

// start confirms the deletion and returns the query of the address that the browser
// opens at the identity provider.
func (e *accountEnv) start(t *testing.T, token, email string) url.Values {
	t.Helper()
	code, body := e.confirm(t, token, email)
	require.Equal(t, http.StatusOK, code, body)
	var answer map[string]string
	require.NoError(t, json.Unmarshal([]byte(body), &answer))
	require.True(t, strings.HasPrefix(answer["sign_in_url"], e.provider.URL+"/auth?"), body)
	u, err := url.Parse(answer["sign_in_url"])
	require.NoError(t, err)
	return u.Query()
}

// back returns from the identity provider and reports where the browser goes next.
func (e *accountEnv) back(t *testing.T, token string, query url.Values, claims map[string]any) (string, *httptest.ResponseRecorder) {
	t.Helper()
	e.claims = map[string]any{"nonce": query.Get("nonce"), "auth_time": time.Now().Unix()}
	maps.Copy(e.claims, claims)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/account/security/elevate/callback?"+
		url.Values{"code": {"a-code"}, "state": {query.Get("state")}}.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.one.GetEcho().ServeHTTP(rec, req)
	return rec.Header().Get("Location"), rec
}

func (e *accountEnv) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, e.db.QueryRowContext(t.Context(), query, args...).Scan(&n), query)
	return n
}

// A person who is alone in a workspace deletes it with the account. The others keep
// theirs, and nobody can use the former session.
func TestDeleteAccount(t *testing.T) {
	e := newAccountEnv(t)
	ctx := t.Context()
	nils := e.person(t, "nils")
	e.workspace(t, nils, "harbour")
	shared := e.workspace(t, nils, "fernwell")
	member := e.workspace(t, e.ada, "acme")
	require.NoError(t, e.one.AuthStore.AddMember(ctx, shared, "ada", platauth.RoleOwner))
	require.NoError(t, e.one.AuthStore.AddMember(ctx, member, "nils", platauth.RoleMember))
	require.NoError(t, e.one.AuthStore.CreateInvite(ctx, &platauth.Invite{
		WorkspaceID: member, Code: "a-code", Role: platauth.RoleMember, CreatedBy: "ada", Email: "nils@fernwell.test",
		ExpiresAt: time.Now().Add(time.Hour), MaxUses: 1,
	}))
	assert.Equal(t, map[string]string{"harbour": "deleted", "fernwell": "left", "acme": "left"}, e.fates(t, nils))

	query := e.start(t, nils, " Nils@fernwell.test ")
	assert.Equal(t, "login", query.Get("prompt"))
	assert.Equal(t, "openid email", query.Get("scope"))
	require.Equal(t, 1, e.count(t, `SELECT count(*) FROM users WHERE id = 'nils'`), "nothing is deleted before the fresh sign-in")
	to, rec := e.back(t, nils, query, map[string]any{"sub": "sub-nils", "email": "nils@fernwell.test"})
	require.Equal(t, accountDeletedPath, to)
	assert.Contains(t, strings.Join(rec.Header().Values("Set-Cookie"), "\n"), sessionCookieName+"=;")

	assert.Equal(t, []string{"sub-nils"}, e.signIns.deleted)
	assert.Equal(t, []string{"access-of-the-person"}, e.signIns.access)
	assert.Zero(t, e.count(t, `SELECT count(*) FROM users WHERE id = 'nils'`))
	assert.Zero(t, e.count(t, `SELECT count(*) FROM workspace_invites`))
	assert.ElementsMatch(t, []string{"fernwell", "acme"}, e.slugs(t, e.ada))
	assert.Equal(t, 2, e.count(t, `SELECT count(*) FROM workspace_members WHERE user_id = 'ada' AND role = 'owner'`))
	assert.Zero(t, e.count(t, `SELECT count(*) FROM workspaces WHERE slug = 'harbour'`))

	for name, call := range map[string]func() (int, string){
		"the page": func() (int, string) { return e.call(t, e.two, nils, http.MethodGet, "auth/me", "") },
		"a new workspace": func() (int, string) {
			return e.call(t, e.two, nils, http.MethodPost, "workspaces", `{"name":"N","slug":"n"}`)
		},
		"a second time": func() (int, string) {
			return e.call(t, e.one, nils, http.MethodPost, "account/deletion", `{"email":"nils@fernwell.test"}`)
		},
	} {
		code, body := call()
		assert.Equal(t, http.StatusUnauthorized, code, "%s: %s", name, body)
		assert.Contains(t, body, codeAccountDeleted, name)
	}
	assert.Zero(t, e.count(t, `SELECT count(*) FROM users WHERE id = 'nils'`), "the former session does not create it again")

	again, err := e.one.Services.Auth.GetOrCreateUser(ctx, "nils@fernwell.test", "Nils", "", "sub-new", "")
	require.NoError(t, err)
	assert.NotEqual(t, "nils", again.ID, "a new account is a new person")
}

// Who cannot confirm, and with what.
func TestDeleteAccount_Refusals(t *testing.T) {
	e := newAccountEnv(t)
	ctx := t.Context()
	e.person(t, "nils")
	id := e.workspace(t, e.ada, "fernwell")
	_, apiToken, err := e.one.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{
		UserID: "ada", WorkspaceID: id, Name: "full", ScopesJSON: `["*"]`,
	})
	require.NoError(t, err)

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		code, body := e.call(t, e.one, apiToken, method, "account/deletion", "")
		assert.Equal(t, http.StatusForbidden, code, "%s with a token: %s", method, body)
		code, _ = e.call(t, e.one, "", method, "account/deletion", "")
		assert.Equal(t, http.StatusUnauthorized, code, method)
	}
	code, body := e.confirm(t, e.ada, "nils@fernwell.test")
	assert.Equal(t, http.StatusUnprocessableEntity, code)
	assert.Contains(t, body, codeEmailDiffers)
	code, body = e.call(t, e.one, e.ada, http.MethodPost, "account/deletion", `{"email":"ada@fernwell.test","workspace_ids":[]}`)
	assert.Equal(t, http.StatusConflict, code, "without the workspace that goes")
	assert.Contains(t, body, codeWorkspacesChanged)

	// Somebody else needs an owner.
	require.NoError(t, e.one.AuthStore.AddMember(ctx, id, "nils", platauth.RoleAdmin))
	assert.Equal(t, map[string]string{"fernwell": "blocks"}, e.fates(t, e.ada))
	_, body = e.call(t, e.one, e.ada, http.MethodGet, "account/deletion", "")
	assert.Contains(t, body, `"api_token":true`)
	code, body = e.confirm(t, e.ada, "ada@fernwell.test")
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, body, codeWorkspacesChanged)
	require.NoError(t, e.one.AuthStore.UpdateRole(ctx, id, "nils", platauth.RoleOwner, platauth.WorkspaceRoles))
	code, body = e.confirm(t, e.ada, "ada@fernwell.test")
	assert.Equal(t, http.StatusOK, code, body)
}

// The fresh sign-in has to be a new one of the same person, and works once.
func TestDeleteAccount_TheFreshSignIn(t *testing.T) {
	e := newAccountEnv(t)
	ctx := t.Context()
	e.person(t, "nils")
	id := e.workspace(t, e.ada, "fernwell")
	ada := map[string]any{"sub": "sub-ada", "email": "ada@fernwell.test"}
	with := func(more map[string]any) map[string]any {
		all := maps.Clone(ada)
		maps.Copy(all, more)
		return all
	}
	for name, c := range map[string]struct {
		claims map[string]any
		want   accountDeletionProblem
	}{
		"of somebody else":         {map[string]any{"sub": "sub-nils", "email": "nils@fernwell.test"}, anotherPerson},
		"an address nobody proved": {with(map[string]any{"email_verified": false}), anotherPerson},
		"an older one":             {with(map[string]any{"auth_time": time.Now().Add(-time.Hour).Unix()}), notConfirmed},
		"without a time":           {with(map[string]any{"auth_time": 0}), notConfirmed},
		"for something else":       {with(map[string]any{"nonce": "another"}), notConfirmed},
	} {
		query := e.start(t, e.ada, "ada@fernwell.test")
		to, _ := e.back(t, e.ada, query, c.claims)
		assert.Equal(t, accountDeletionPath+"?problem="+string(c.want), to, name)
	}
	// Somebody joined while the person signed in.
	query := e.start(t, e.ada, "ada@fernwell.test")
	require.NoError(t, e.one.AuthStore.AddMember(ctx, id, "nils", platauth.RoleMember))
	to, _ := e.back(t, e.ada, query, ada)
	assert.Equal(t, accountDeletionPath+"?problem="+string(workspacesChanged), to)
	require.NoError(t, e.one.AuthStore.RemoveMember(ctx, id, "nils", platauth.WorkspaceRoles))

	assert.Empty(t, e.signIns.deleted)
	assert.Equal(t, 2, e.count(t, `SELECT count(*) FROM users`))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM workspace_members`))
	assert.Zero(t, e.count(t, `SELECT count(*) FROM account_deletions`))

	query = e.start(t, e.ada, "ada@fernwell.test")
	to, _ = e.back(t, e.ada, query, ada)
	assert.Equal(t, accountDeletedPath, to)
	_, rec := e.back(t, e.ada, query, ada)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "the second time")
	assert.Len(t, e.signIns.deleted, 1)
}

// The person stays signed in when the sign-in cannot be deleted, and tries again.
func TestDeleteAccount_ASecondTry(t *testing.T) {
	e := newAccountEnv(t)
	e.workspace(t, e.ada, "fernwell")
	ada := map[string]any{"sub": "sub-ada", "email": "ada@fernwell.test"}
	e.signIns.err = errors.New("no answer")
	to, rec := e.back(t, e.ada, e.start(t, e.ada, "ada@fernwell.test"), ada)
	assert.Equal(t, accountDeletionPath+"?problem="+string(deletionFailed), to)
	assert.Empty(t, rec.Header().Values("Set-Cookie"))
	code, _ := e.call(t, e.two, e.ada, http.MethodGet, "auth/me", "")
	assert.Equal(t, http.StatusOK, code)
	assert.Empty(t, e.view(t, e.ada).Workspaces, "the workspace is deleted already")

	e.signIns.err = nil
	to, _ = e.back(t, e.ada, e.start(t, e.ada, "ada@fernwell.test"), ada)
	assert.Equal(t, accountDeletedPath, to)
	assert.Zero(t, e.count(t, `SELECT count(*) FROM users`))
}

// Without a client for it, the sign-in stays and the page states that.
func TestDeleteAccount_TheSignInStays(t *testing.T) {
	e := newAccountEnv(t)
	assert.False(t, e.view(t, e.ada).SignInStays)
	e.one.SignInDeleter = nil
	assert.True(t, e.view(t, e.ada).SignInStays)
	to, _ := e.back(t, e.ada, e.start(t, e.ada, "ada@fernwell.test"), map[string]any{"sub": "sub-ada", "email": "ada@fernwell.test"})
	assert.Equal(t, accountDeletedPath, to)
	assert.Zero(t, e.count(t, `SELECT count(*) FROM users`))
}

// The subscription of a workspace ends with the account. A workspace that somebody
// else keeps keeps its subscription.
func TestDeleteAccount_WithASubscription(t *testing.T) {
	account := stripetest.New()
	t.Cleanup(account.Close)
	account.AddPrice("price_team", "team", 2000)
	s := newSignUps(t, func(cfg *Config) {
		cfg.StripeSecretKey, cfg.StripeWebhookSecret = "sk_test_1", stripeTestSecret
		cfg.StripeTeamPriceID = "price_team"
		cfg.StripeOptions = []billing.StripeOption{billing.WithStripeAPI(account.URL)}
	})
	kari := s.person(t, "kari")
	s.person(t, "ola")
	subs := map[string]string{}
	for i, slug := range []string{"fernwell", "harbour"} {
		customer := "cus_" + string(rune('1'+i))
		w := s.create(t, kari, slug)
		id := w["id"].(string)
		account.Create("customers", stripetest.Object{"id": customer, "email": "kari@fernwell.test"})
		subs[slug] = account.Create("subscriptions", stripetest.Subscription(customer, id, "price_team", "team", 1, "active"))
		paid := s.subscription(t, w)
		paid.Status, paid.StripeCustomerID, paid.StripeSubscriptionID = "active", customer, subs[slug]
		require.NoError(t, s.BillingStore.UpsertSubscription(t.Context(), paid))
		if slug == "harbour" {
			require.NoError(t, s.AuthStore.AddMember(t.Context(), id, "ola", platauth.RoleOwner))
		}
	}
	e := accountEnvOf(t, &addressEnv{one: s.Server, two: s.Server, db: s.wsStores.pgDB, secret: s.Config.JWTSecret, ada: kari})
	view := e.view(t, kari)
	require.Len(t, view.Workspaces, 2)
	for _, w := range view.Workspaces {
		assert.Equal(t, w.Slug == "fernwell", w.Subscribed, w.Slug)
	}
	to, _ := e.back(t, kari, e.start(t, kari, view.Email), map[string]any{"sub": "sub-kari", "email": view.Email})
	require.Equal(t, accountDeletedPath, to)

	remover := e.remover(t)
	remover.Payments = s.StripeClient
	remover.Sweep(t.Context())
	assert.Equal(t, "canceled", account.Get(subs["fernwell"])["status"])
	assert.Equal(t, "active", account.Get(subs["harbour"])["status"])
	assert.Equal(t, "ola@fernwell.test", account.Get("cus_2")["email"], "of the owner who is still there")
	assert.Zero(t, e.count(t, `SELECT count(*) FROM account_deletions WHERE emptied_at IS NULL`))
}

// The end of a trial never keeps a person from deleting their account.
func TestReadOnly_DeleteAccount(t *testing.T) {
	w := newReadOnlyWorkspace(t)
	shared := w.create(t, w.token, "harbour")["id"].(string)
	w.endTrials(t)
	w.person(t, "ola")
	require.NoError(t, w.AuthStore.AddMember(t.Context(), shared, "ola", platauth.RoleMember))
	for _, id := range []string{w.id, shared} {
		require.NotNil(t, w.readOnly(t.Context(), id), "%s is read-only", id)
	}
	e := accountEnvOf(t, &addressEnv{one: w.Server, two: w.Server, db: w.wsStores.pgDB, secret: w.Config.JWTSecret, ada: w.token})
	assert.Equal(t, map[string]string{"fernwell": "deleted", "harbour": "blocks"}, e.fates(t, w.token))
	code, body := e.call(t, e.one, w.token, http.MethodPost, "harbour/members/ola/hand-over", `{}`)
	require.Equal(t, http.StatusOK, code, body)

	to, _ := e.back(t, w.token, e.start(t, w.token, "kari@fernwell.test"), map[string]any{"sub": "sub-kari", "email": "kari@fernwell.test"})
	require.Equal(t, accountDeletedPath, to)
	assert.Zero(t, e.count(t, `SELECT count(*) FROM users WHERE id = 'kari'`))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM workspaces`))
}

// The audit log keeps its entries and its chain. A reader gets no name of a former
// member, and no address of a person or a browser.
func TestDeleteAccount_TheAuditLog(t *testing.T) {
	e := newAccountEnv(t)
	ctx := t.Context()
	nils := e.person(t, "nils")
	acme := e.workspace(t, e.ada, "acme")
	require.NoError(t, e.one.AuthStore.AddMember(ctx, acme, "nils", platauth.RoleMember))
	recorded := func(events string, want int) {
		t.Helper()
		require.Eventually(t, func() bool {
			return e.count(t, `SELECT count(*) FROM audit_log WHERE event_type = $1`, events) == want
		}, 10*time.Second, 10*time.Millisecond, events)
	}
	from := func(actor, kind string, more map[string]string) platev.Event {
		data := map[string]string{"actor_kind": kind, "actor_name": "Name of " + actor}
		maps.Copy(data, more)
		return platev.Event{
			ID: id.New(), Type: platev.EventOwnerChanged, WorkspaceID: acme, Actor: actor, ResourceType: "workspace_member",
			ResourceID: "ada", IP: "192.0.2.7", UserAgent: "a browser", Timestamp: time.Now(), Data: data,
		}
	}
	handOver := map[string]string{"from_user": "nils", "from_name": "Name of nils", "to_user": "ada", "to_name": "Name of ada"}
	e.one.EventBus.Publish(from("nils", "person", handOver))
	e.one.EventBus.Publish(from("ada", "person", map[string]string{"email": "kim@fernwell.test", "role": "member"}))
	e.one.EventBus.Publish(from("ada", "tool", nil))
	for _, actor := range []string{"ada", "nils"} {
		agent := from(actor, "agent", map[string]string{"actor_name": "codex@build-01"})
		agent.Type = "agent.changed"
		e.one.EventBus.Publish(agent)
	}
	recorded("member.owner_changed", 3)
	recorded("agent.changed", 2)
	assert.Zero(t, e.count(t, `SELECT count(*) FROM audit_log WHERE data::text LIKE '%Name of nils%' OR data::text LIKE '%kim@%'`),
		"a new entry has no name")
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM audit_log WHERE data->>'actor_name' = 'Name of ada'`), "but the one of a tool")
	_, err := e.db.ExecContext(ctx, `INSERT INTO audit_log (event_id, chain_key, workspace_id, event_type, actor, source, ip, data)
		VALUES ('old', 'old', $1, 'member.old', 'ada', 'server', '192.0.2.8', '{"email": "kim@fernwell.test", "actor_name": "Ada", "role": "member"}'),
		       ('old-agent', 'old', $1, 'agent.old', 'ada', 'server', '', '{"actor_kind": "agent", "actor_name": "ada", "session": "s-1"}')`, acme)
	require.NoError(t, err)

	_, _ = e.back(t, nils, e.start(t, nils, "nils@fernwell.test"), map[string]any{"sub": "sub-nils", "email": "nils@fernwell.test"})
	require.Zero(t, e.count(t, `SELECT count(*) FROM users WHERE id = 'nils'`))
	recorded("member.removed", 1)

	code, body := e.call(t, e.two, e.ada, http.MethodGet, "acme/audit-log?type=member", "")
	require.Equal(t, http.StatusOK, code, body)
	var rows []auditRow
	require.NoError(t, json.Unmarshal([]byte(body), &rows))
	got := map[string]auditRow{}
	for _, r := range rows {
		got[r.EventType+" "+r.Actor+" "+r.ResourceID+" "+r.IP] = r
	}
	gone := got["member.owner_changed nils ada "]
	assert.Equal(t, []string{"nils"}, gone.Former)
	assert.Empty(t, gone.UserAgent)
	assert.JSONEq(t, `{"actor_kind": "person", "from_user": "nils", "to_user": "ada", "to_name": "ada"}`, gone.Data)
	left := got["member.removed nils nils "]
	assert.Equal(t, []string{"nils"}, left.Former, "%v", rows)
	assert.JSONEq(t, `{"scope": "workspace", "reason": "account_deleted"}`, left.Data)
	assert.Contains(t, got, "member.owner_changed ada ada 192.0.2.7", "a member keeps the address")
	assert.JSONEq(t, `{"role": "member"}`, got["member.old ada  192.0.2.8"].Data, "an entry from before")

	names := map[string]string{}
	for _, kind := range []string{"agent.changed", "agent.old"} {
		code, body = e.call(t, e.two, e.ada, http.MethodGet, "acme/audit-log?type="+kind, "")
		require.Equal(t, http.StatusOK, code, body)
		require.NoError(t, json.Unmarshal([]byte(body), &rows))
		for _, r := range rows {
			var data map[string]string
			require.NoError(t, json.Unmarshal([]byte(r.Data), &data))
			names[kind+" "+r.Actor] = data["actor_name"]
		}
	}
	assert.Equal(t, map[string]string{"agent.changed ada": "codex@build-01", "agent.changed nils": "", "agent.old ada": ""}, names,
		"an agent shows its own name, and never the one of a member")

	code, body = e.call(t, e.two, e.ada, http.MethodGet, "acme/audit-log/verify", "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"valid":true`)
}

// A person whose account is gone has a name that a reader understands, wherever the
// server looks one up.
func TestPersonName_AFormerMember(t *testing.T) {
	e := newAccountEnv(t)
	nils := e.person(t, "nils")
	_, _ = e.back(t, nils, e.start(t, nils, "nils@fernwell.test"), map[string]any{"sub": "sub-nils", "email": "nils@fernwell.test"})

	assert.Equal(t, "Former member", e.one.personName(t.Context(), "nils"))
	assert.Equal(t, "Former member", e.one.ledgerName(t.Context(), "nils"), "and never the id")
	assert.Empty(t, e.one.personName(t.Context(), "somebody"), "nobody the server knows")
	assert.Equal(t, "ada", e.one.personName(t.Context(), "ada"))
}

// refusingIdentity is an identity provider that takes no new address.
type refusingIdentity struct{ auth.IdentityAdmin }

func (refusingIdentity) UpdateUserEmail(context.Context, string, string) error {
	return errors.New("not authorized")
}

// The link in the email confirms a new address. When the identity provider does not
// take it, the person keeps the old one, and the link works again later.
func TestConfirmEmailChange_NotTaken(t *testing.T) {
	e := newAccountEnv(t)
	hash := sha256.Sum256([]byte("a-token"))
	require.NoError(t, e.one.AuthStore.CreateEmailChangeRequest(t.Context(), &platauth.EmailChangeRequest{
		ID: "change", UserID: "ada", NewEmail: "ada@new.test", ExpiresAt: time.Now().Add(time.Hour),
	}, hex.EncodeToString(hash[:])))
	require.NoError(t, e.one.AuthStore.UpdateUser(t.Context(), &platauth.User{
		ID: "ada", Email: "ada@fernwell.test", Name: "Ada", OIDCSub: "sub-ada",
	}))
	e.one.IdentityAdmin = refusingIdentity{}

	code, body := e.call(t, e.one, "", http.MethodPost, "auth/email/confirm", `{"token":"a-token"}`)
	assert.Equal(t, http.StatusBadGateway, code)
	assert.Contains(t, body, codeEmailNotChanged)
	assert.NotContains(t, body, "not authorized")
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM users WHERE id = 'ada' AND email = 'ada@fernwell.test'`))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM email_change_requests WHERE user_id = 'ada'`))
}
