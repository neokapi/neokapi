package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustodialAuthoritySuspended(t *testing.T) {
	t.Parallel()

	// Free carries no custodian seats, which is the state a lapsed trial leaves
	// behind.
	assert.True(t, custodialAuthoritySuspended(string(billing.PlanFree)))
	assert.False(t, custodialAuthoritySuspended(string(billing.PlanPro)))
	assert.False(t, custodialAuthoritySuspended(string(billing.PlanTeam)))
	// An unknown or unset plan does not suspend anything: a workspace with no
	// plan recorded is not a workspace whose trial ran out.
	assert.False(t, custodialAuthoritySuspended(""))
	assert.False(t, custodialAuthoritySuspended("nonsense"))
}

// setPlan puts the workspace on a plan, the way every subscription writer does.
func setPlan(t *testing.T, srv *Server, wsID string, plan billing.Plan) {
	t.Helper()
	require.NoError(t, auth.NewPlanSyncer(srv.AuthStore).SyncWorkspacePlan(
		t.Context(), wsID, string(plan), ""))
}

// roleIDNamed resolves a seeded role template by name.
func roleIDNamed(t *testing.T, srv *Server, wsID, name string) string {
	t.Helper()
	templates, err := srv.AuthStore.ListRoleTemplates(t.Context(), wsID)
	require.NoError(t, err)
	for _, rt := range templates {
		if rt.Name == name {
			return rt.ID
		}
	}
	t.Fatalf("role template %q not found", name)
	return ""
}

func TestCustodianSeatGuard(t *testing.T) {
	srv, jwt, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	e := srv.GetEcho()
	ctx := t.Context()

	// Pro carries exactly one custodian.
	setPlan(t, srv, wsID, billing.PlanPro)
	admin := roleIDNamed(t, srv, wsID, "project-admin")
	reviewer := roleIDNamed(t, srv, wsID, "reviewer")

	post := func(userID, roleID string, coords map[string]string) *httptest.ResponseRecorder {
		payload := map[string]any{"user_id": userID, "role_id": roleID}
		if coords != nil {
			payload["coordinates"] = coords
		}
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/"+pid+"/members",
			strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwt)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	mustUser := func(email string) string {
		u := &platauth.User{Email: email, Name: email}
		require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
		require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, platauth.RoleMember))
		return u.ID
	}

	first := mustUser("custodian-one@example.com")
	second := mustUser("custodian-two@example.com")
	contributor := mustUser("contributor@example.com")
	unbounded := mustUser("unbounded@example.com")

	t.Run("the first custodian fits the allowance", func(t *testing.T) {
		rec := post(first, admin, map[string]string{"brand": "acme"})
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	})

	t.Run("the second is refused with the count and the limit", func(t *testing.T) {
		rec := post(second, admin, map[string]string{"brand": "other"})
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "custodian_limit_reached")
		assert.Contains(t, rec.Body.String(), "\"limit\":1")
	})

	t.Run("members are free and uncapped", func(t *testing.T) {
		// A reviewer bounded to a region is a contributor with a narrow beat,
		// not a custodian, so the allowance does not reach them.
		rec := post(contributor, reviewer, map[string]string{"brand": "other"})
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	})

	t.Run("blanket authority is not a custodian seat", func(t *testing.T) {
		// Someone with no region governs everywhere by role, which is the
		// workspace-owner shape rather than custody of a place.
		rec := post(unbounded, admin, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	})

	t.Run("re-saving a custodian does not count their own seat twice", func(t *testing.T) {
		payload := map[string]any{
			"role_id":     admin,
			"coordinates": map[string]string{"brand": "acme", "channel": "support"},
		}
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPut,
			"/api/v1/"+wsSlug+"/"+pid+"/members/"+first, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwt)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})
}

func TestFreeCarriesNoCustodian(t *testing.T) {
	srv, jwt, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	e := srv.GetEcho()
	ctx := t.Context()

	// A workspace is created on Free, which carries no custodian at all. This is
	// the state a lapsed trial leaves behind, and the reason the trial exists.
	setPlan(t, srv, wsID, billing.PlanFree)
	admin := roleIDNamed(t, srv, wsID, "project-admin")

	u := &platauth.User{Email: "would-be@example.com", Name: "would-be"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
	require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, platauth.RoleMember))

	post := func(coords map[string]string) *httptest.ResponseRecorder {
		payload := map[string]any{"user_id": u.ID, "role_id": admin}
		if coords != nil {
			payload["coordinates"] = coords
		}
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/"+pid+"/members",
			strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwt)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	rec := post(map[string]string{"brand": "acme"})
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "custodian_limit_reached")

	// And the refusal must actually refuse: no membership may exist behind the
	// 403. apiErr returns nil on success, so a guard that returns it rather than
	// a sentinel writes the error and grants the membership anyway.
	members, err := srv.AuthStore.ListProjectMembers(ctx, pid)
	require.NoError(t, err)
	for _, m := range members {
		assert.NotEqual(t, u.ID, m.UserID, "a refused grant must not be written")
	}

	// The same person with no region is not custody, and joins freely.
	rec = post(nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

func TestCustodialAuthorityLapsesWithoutDeletingAnything(t *testing.T) {
	srv, jwt, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	e := srv.GetEcho()
	ctx := t.Context()

	// Grant custody while the workspace is on a plan that carries a seat — the
	// trial's shape.
	setPlan(t, srv, wsID, billing.PlanPro)
	admin := roleIDNamed(t, srv, wsID, "project-admin")
	u := &platauth.User{Email: "custodian@example.com", Name: "Custodian"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
	require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, platauth.RoleMember))

	body, err := json.Marshal(map[string]any{
		"user_id": u.ID, "role_id": admin,
		"coordinates": map[string]string{"brand": "acme"},
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/"+pid+"/members",
		strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+jwt)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	resolvedWhilePaid, err := srv.AuthStore.ResolveProjectPermissions(ctx, pid, u.ID)
	require.NoError(t, err)
	require.True(t, platauth.IsCustodian(resolvedWhilePaid.Permissions, resolvedWhilePaid.Coordinates))

	// The trial lapses.
	setPlan(t, srv, wsID, billing.PlanFree)

	t.Run("the authority stops resolving", func(t *testing.T) {
		assert.True(t, custodialAuthoritySuspended(string(billing.PlanFree)))
	})

	t.Run("the governance itself is untouched", func(t *testing.T) {
		// The membership, its region and the role behind it all stay exactly as
		// they were. Suspension and deletion are different code paths, and only
		// one of them is reachable from a plan change.
		after, err := srv.AuthStore.GetProjectMembership(ctx, pid, u.ID)
		require.NoError(t, err)
		assert.Equal(t, platauth.CoordinateFilter{"brand": "acme"}, after.Coordinates)
		assert.Equal(t, admin, after.RoleID)

		resolved, err := srv.AuthStore.ResolveProjectPermissions(ctx, pid, u.ID)
		require.NoError(t, err)
		assert.Equal(t, resolvedWhilePaid.Permissions, resolved.Permissions,
			"the grant is unchanged; only what the request layer does with it changes")
	})

	t.Run("the authority returns with a plan", func(t *testing.T) {
		setPlan(t, srv, wsID, billing.PlanPro)
		assert.False(t, custodialAuthoritySuspended(string(billing.PlanPro)))
	})
}

func TestGrantCannotExceedTheGrantorsCustody(t *testing.T) {
	t.Parallel()

	// Delegation cannot exceed the grantor. Reaches() gives exactly subset
	// semantics here: a filter is inside the caller's reach when every axis the
	// caller names is satisfied by the grant.
	acme := platauth.CoordinateReach{platauth.CoordinateFilter{"brand": "acme"}}

	t.Run("a narrower grant inside the region is allowed", func(t *testing.T) {
		assert.True(t, acme.Reaches(platauth.CoordinateFilter{"brand": "acme", "channel": "support"}))
	})
	t.Run("the same region is allowed", func(t *testing.T) {
		assert.True(t, acme.Reaches(platauth.CoordinateFilter{"brand": "acme"}))
	})
	t.Run("a different region is refused", func(t *testing.T) {
		assert.False(t, acme.Reaches(platauth.CoordinateFilter{"brand": "other"}))
	})
	t.Run("a broader grant is refused", func(t *testing.T) {
		// Granting channel=support with no brand would let acme's custodian
		// hand out support content across every brand.
		assert.False(t, acme.Reaches(platauth.CoordinateFilter{"channel": "support"}))
	})
	t.Run("an unbounded caller grants anywhere", func(t *testing.T) {
		var everywhere platauth.CoordinateReach
		assert.True(t, everywhere.Reaches(platauth.CoordinateFilter{"brand": "other"}))
	})
}

func TestMembersAreNeverCapped(t *testing.T) {
	srv, jwt, wsSlug, wsID, _ := newProjectMembersTestServer(t)
	e := srv.GetEcho()
	ctx := t.Context()

	// Free used to allow one seat. Members are free and uncapped on every plan
	// now: the people worth having in the system are the ones who notice what no
	// rule caught, and a seat cap is a standing reason not to invite them.
	setPlan(t, srv, wsID, billing.PlanFree)

	for _, email := range []string{"m1@example.com", "m2@example.com", "m3@example.com"} {
		u := &platauth.User{Email: email, Name: email}
		require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
		body, err := json.Marshal(map[string]any{"user_id": u.ID, "role": "member"})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/members",
			strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwt)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Less(t, rec.Code, http.StatusBadRequest, "member %s: %s", email, rec.Body.String())
	}
}

func TestFreeProjectsAreGuardedNotMetered(t *testing.T) {
	srv, jwt, wsSlug, wsID, _ := newProjectMembersTestServer(t)
	e := srv.GetEcho()

	create := func(name string) *httptest.ResponseRecorder {
		body := `{"name":"` + name + `","default_source_language":"en","target_languages":["fr"]}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+wsSlug+"/projects", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+jwt)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	t.Run("free stops at the abuse cap", func(t *testing.T) {
		setPlan(t, srv, wsID, billing.PlanFree)
		// The fixture already created one, so the cap is reached partway through.
		created := 1
		for i := range billing.FreeProjectAbuseCap + 1 {
			rec := create("Free " + string(rune('A'+i)))
			if created >= billing.FreeProjectAbuseCap {
				require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				assert.Contains(t, rec.Body.String(), "project_limit_reached")
				return
			}
			require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
			created++
		}
		t.Fatalf("the abuse cap never engaged")
	})

	t.Run("a paid plan is not bounded", func(t *testing.T) {
		// Projects are not a meter: no paid plan sells more of them, and a card
		// is its own abuse control.
		setPlan(t, srv, wsID, billing.PlanPro)
		for i := range 4 {
			rec := create("Pro " + string(rune('A'+i)))
			require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		}
	})
}

func TestProjectCapIsNotAPlanFeature(t *testing.T) {
	t.Parallel()

	// The guard must never surface as a plan limit. The moment a project count
	// appears beside markets and brands, customers contort their structure to
	// fit the bill — the thing dropping the old meter was for.
	for _, p := range []billing.Plan{billing.PlanFree, billing.PlanPro, billing.PlanTeam, billing.PlanEnterprise} {
		assert.Equal(t, -1, billing.GetLimit(p, "max-projects"), "plan %s", p)
		info := billing.DescribePlan(p, false, false)
		assert.NotContains(t, planInfoJSON(t, info), "project")
	}
	assert.Equal(t, billing.FreeProjectAbuseCap, billing.ProjectAbuseCap(billing.PlanFree))
	assert.Equal(t, -1, billing.ProjectAbuseCap(billing.PlanPro))
}

func planInfoJSON(t *testing.T, info billing.PlanInfo) string {
	t.Helper()
	b, err := json.Marshal(info)
	require.NoError(t, err)
	return string(b)
}

// The Team plan bills custodians. Every other member is free, and so is an
// owner, also one whose role in a project is limited to a region.
func TestCheckoutSeats(t *testing.T) {
	srv, _, _, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()
	admin := roleIDNamed(t, srv, wsID, "project-admin")
	reviewer := roleIDNamed(t, srv, wsID, "reviewer")

	add := func(email string, role platauth.Role, projectRole string, coords platauth.CoordinateFilter) {
		u := &platauth.User{Email: email, Name: email}
		require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
		require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, role))
		if projectRole != "" {
			require.NoError(t, srv.AuthStore.AddProjectMember(ctx, &platauth.ProjectMembership{
				ProjectID: pid, UserID: u.ID, WorkspaceID: wsID, RoleID: projectRole, Coordinates: coords,
			}))
		}
	}
	seats := func(requested int) (int, error) {
		return srv.checkoutSeats(ctx, wsID, billing.PlanTeam, requested)
	}
	acme := platauth.CoordinateFilter{"brand": "acme"}

	for _, email := range []string{"one@example.com", "two@example.com", "three@example.com"} {
		add(email, platauth.RoleMember, "", nil)
	}
	add("reviewer@example.com", platauth.RoleMember, reviewer, acme)
	add("everywhere@example.com", platauth.RoleMember, admin, nil)
	add("second-owner@example.com", platauth.RoleOwner, admin, acme)
	got, err := seats(0)
	require.NoError(t, err)
	assert.Equal(t, 1, got, "no custodian: the smallest subscription")

	add("custodian-one@example.com", platauth.RoleMember, admin, acme)
	add("custodian-two@example.com", platauth.RoleMember, admin, platauth.CoordinateFilter{"brand": "other"})
	got, err = seats(0)
	require.NoError(t, err)
	assert.Equal(t, 2, got)

	got, err = seats(5)
	require.NoError(t, err)
	assert.Equal(t, 5, got, "more seats than custodians, up to what the plan includes")

	// Both limits are refused before Stripe is called.
	srv.StripeClient = billing.NewStripeClient("sk_test_fake")
	srv.Config.StripeTeamPriceID = "price_team"
	for seats, want := range map[string]string{
		"1":    "fewer than the workspace's current custodians (2)",
		"6":    "more than the 5 custodians the plan includes",
		"5000": "more than the 5 custodians the plan includes",
	} {
		rec := checkoutRequestIn(t, srv, wsID, `{"plan":"team","seats":`+seats+`,"success_url":"https://x/ok"}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code, seats)
		assert.Contains(t, rec.Body.String(), want, seats)
	}
}

// A count that cannot be established sells nothing.
func TestCheckoutSeats_RefusesWithoutACount(t *testing.T) {
	_, err := (&Server{}).checkoutSeats(t.Context(), "ws-1", billing.PlanTeam, 0)
	assert.ErrorContains(t, err, "count the workspace's custodians")
}

// An owner with a role for a part of the content counts towards the limit, so
// a later change from owner to member cannot bring the workspace over it.
func TestCustodianSeatGuard_CountsAnOwnerWithABoundedRole(t *testing.T) {
	srv, owner, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()
	setPlan(t, srv, wsID, billing.PlanPro)
	admin := roleIDNamed(t, srv, wsID, "project-admin")

	add := func(email string, role platauth.Role) string {
		u := &platauth.User{Email: email, Name: email}
		require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
		require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, role))
		return u.ID
	}
	grant := func(userID string) *httptest.ResponseRecorder {
		return membersRequest(t, srv, http.MethodPost, "/api/v1/"+wsSlug+"/"+pid+"/members", owner, map[string]any{
			"user_id": userID, "role_id": admin, "coordinates": map[string]string{"brand": "acme"},
		})
	}
	rec := grant(add("second-owner@example.com", platauth.RoleOwner))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = grant(add("member@example.com", platauth.RoleMember))
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "custodian_limit_reached")
}

// On a plan with a price per seat, the seats the workspace pays for limit the
// custodians, below the number the plan includes.
func TestPaidSeatsLimitTheCustodians(t *testing.T) {
	srv, owner, wsSlug, wsID, pid := newProjectMembersTestServer(t)
	ctx := t.Context()
	setPlan(t, srv, wsID, billing.PlanTeam)
	sub := &billing.Subscription{WorkspaceID: wsID, Plan: billing.PlanTeam, Status: "active", StripeSubscriptionID: "sub_1", SeatCount: 2}
	srv.BillingStore = &mockBillingStore{sub: sub}
	admin := roleIDNamed(t, srv, wsID, "project-admin")
	reviewer := roleIDNamed(t, srv, wsID, "reviewer")

	add := func(email string, role platauth.Role) string {
		u := &platauth.User{Email: email, Name: email}
		require.NoError(t, srv.AuthStore.CreateUser(ctx, u))
		require.NoError(t, srv.AuthStore.AddMember(ctx, wsID, u.ID, role))
		return u.ID
	}
	members := "/api/v1/" + wsSlug + "/" + pid + "/members"
	grant := func(userID, roleID, brand string) *httptest.ResponseRecorder {
		return membersRequest(t, srv, http.MethodPost, members, owner, map[string]any{
			"user_id": userID, "role_id": roleID, "coordinates": map[string]string{"brand": brand},
		})
	}
	one, two, three := add("one@example.com", platauth.RoleMember), add("two@example.com", platauth.RoleMember), add("three@example.com", platauth.RoleMember)

	require.Equal(t, http.StatusCreated, grant(one, admin, "acme").Code)
	rec := grant(add("second-owner@example.com", platauth.RoleOwner), admin, "acme")
	require.Equal(t, http.StatusCreated, rec.Code, "an owner takes no paid seat: %s", rec.Body)
	require.Equal(t, http.StatusCreated, grant(two, admin, "acme").Code)

	rec = grant(three, admin, "acme")
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "custodian_seats_reached")
	assert.Contains(t, rec.Body.String(), `"paid":2`)
	assert.Contains(t, rec.Body.String(), `"current":3`)
	assert.Contains(t, rec.Body.String(), "pays for 2 custodian seat(s), and this change needs 3")
	stored, err := srv.AuthStore.ListProjectMembers(ctx, pid)
	require.NoError(t, err)
	for _, m := range stored {
		assert.NotEqual(t, three, m.UserID, "a refused grant must not be written")
	}
	rec = grant(three, reviewer, "acme")
	require.Equal(t, http.StatusCreated, rec.Code, "a reviewer of a region is free: %s", rec.Body)

	t.Run("an edit of a role makes custodians too", func(t *testing.T) {
		edit := func(permissions ...string) *httptest.ResponseRecorder {
			return membersRequest(t, srv, http.MethodPut, "/api/v1/"+wsSlug+"/roles/"+reviewer, owner, map[string]any{"permissions": permissions})
		}
		rec := edit("view_content", "review", "manage_terms")
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "custodian_seats_reached")
		rt, err := srv.AuthStore.GetRoleTemplate(ctx, wsID, reviewer)
		require.NoError(t, err)
		assert.Zero(t, rt.Permissions&platauth.PermManageTerms, "a refused edit must not be written")
		rec = edit("view_content", "review")
		assert.Equal(t, http.StatusOK, rec.Code, "an edit that makes no custodian: %s", rec.Body)
	})

	t.Run("fewer seats than custodians", func(t *testing.T) {
		sub.SeatCount = 1
		t.Cleanup(func() { sub.SeatCount = 2 })
		rec := membersRequest(t, srv, http.MethodPut, members+"/"+two, owner, map[string]any{
			"role_id": admin, "coordinates": map[string]string{"brand": "acme", "channel": "support"},
		})
		assert.Equal(t, http.StatusOK, rec.Code, "a custodian can still be changed: %s", rec.Body)
		assert.Equal(t, http.StatusForbidden, grant(add("four@example.com", platauth.RoleMember), admin, "acme").Code)
	})

	t.Run("one more seat", func(t *testing.T) {
		sub.SeatCount = 3
		t.Cleanup(func() { sub.SeatCount = 2 })
		rec := grant(add("five@example.com", platauth.RoleMember), admin, "acme")
		assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	})
}

// seatsFixture is a workspace on Team that pays for seats, with a project.
type seatsFixture struct {
	t                    *testing.T
	srv                  *Server
	owner, slug, ws, pid string
	custodian            string // a role that makes its holder a custodian
	sub                  *billing.Subscription
}

func newSeatsFixture(t *testing.T, seats int) *seatsFixture {
	t.Helper()
	srv, owner, slug, ws, pid := newProjectMembersTestServer(t)
	setPlan(t, srv, ws, billing.PlanTeam)
	sub := &billing.Subscription{WorkspaceID: ws, Plan: billing.PlanTeam, Status: "active", StripeSubscriptionID: "sub_1", SeatCount: seats}
	srv.BillingStore = &mockBillingStore{sub: sub}
	return &seatsFixture{t, srv, owner, slug, ws, pid, roleIDNamed(t, srv, ws, "project-admin"), sub}
}

func (f *seatsFixture) person(email string, role platauth.Role) string {
	f.t.Helper()
	u := &platauth.User{Email: email, Name: email}
	require.NoError(f.t, f.srv.AuthStore.CreateUser(f.t.Context(), u))
	require.NoError(f.t, f.srv.AuthStore.AddMember(f.t.Context(), f.ws, u.ID, role))
	return u.ID
}

func (f *seatsFixture) appoint(userID string) *httptest.ResponseRecorder {
	return membersRequest(f.t, f.srv, http.MethodPost, "/api/v1/"+f.slug+"/"+f.pid+"/members", f.owner, map[string]any{
		"user_id": userID, "role_id": f.custodian, "coordinates": map[string]string{"brand": "acme"},
	})
}

// A seat is free again when its custodian leaves the workspace.
func TestPaidSeats_AfterACustodianLeaves(t *testing.T) {
	f := newSeatsFixture(t, 1)
	first, second := f.person("first@example.com", platauth.RoleMember), f.person("second@example.com", platauth.RoleMember)
	require.Equal(t, http.StatusCreated, f.appoint(first).Code)
	require.Equal(t, http.StatusForbidden, f.appoint(second).Code)

	rec := membersRequest(t, f.srv, http.MethodDelete, "/api/v1/"+f.slug+"/members/"+first, f.owner, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	rec = f.appoint(second)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

// No seat is paid for an owner, so an owner with a bounded role takes one when
// they become a member.
func TestPaidSeats_AnOwnerWhoBecomesAMember(t *testing.T) {
	f := newSeatsFixture(t, 1)
	require.Equal(t, http.StatusCreated, f.appoint(f.person("member@example.com", platauth.RoleMember)).Code)
	custodian, plain := f.person("custodian-owner@example.com", platauth.RoleOwner), f.person("plain-owner@example.com", platauth.RoleOwner)
	require.Equal(t, http.StatusCreated, f.appoint(custodian).Code)

	change := func(userID string) *httptest.ResponseRecorder {
		return membersRequest(t, f.srv, http.MethodPut, "/api/v1/"+f.slug+"/members/"+userID+"/role", f.owner, map[string]string{"role": "member"})
	}
	rec := change(custodian)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "custodian_seats_reached")
	m, err := f.srv.AuthStore.GetMembership(t.Context(), f.ws, custodian)
	require.NoError(t, err)
	assert.Equal(t, platauth.RoleOwner, m.Role, "a refused change must not be written")

	rec = change(plain)
	assert.Equal(t, http.StatusOK, rec.Code, "an owner without a bounded role: %s", rec.Body)
	f.sub.SeatCount = 2
	rec = change(custodian)
	assert.Equal(t, http.StatusOK, rec.Code, "with a seat for them: %s", rec.Body)
}

// The custodians of an archived project take no seat, and take one again when
// the project is restored.
func TestPaidSeats_RestoringAProject(t *testing.T) {
	f := newSeatsFixture(t, 1)
	first, second := f.person("first@example.com", platauth.RoleMember), f.person("second@example.com", platauth.RoleMember)
	require.Equal(t, http.StatusCreated, f.appoint(first).Code)
	archived := f.pid
	require.NoError(t, f.srv.ContentStore.ArchiveProject(t.Context(), archived))

	p := &platstore.Project{Name: "Second", WorkspaceID: f.ws, DefaultSourceLanguage: "en"}
	require.NoError(t, f.srv.ContentStore.CreateProject(t.Context(), p))
	f.pid = p.ID
	rec := f.appoint(second)
	require.Equal(t, http.StatusCreated, rec.Code, "the seat is free: %s", rec.Body)

	restore := func() *httptest.ResponseRecorder {
		return membersRequest(t, f.srv, http.MethodPost, "/api/v1/"+f.slug+"/"+archived+"/restore", f.owner, nil)
	}
	rec = restore()
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "custodian_seats_reached")
	left, err := f.srv.ContentStore.ListArchivedProjects(t.Context(), f.ws)
	require.NoError(t, err)
	require.Len(t, left, 1, "a refused restore must not be written")

	f.sub.SeatCount = 2
	rec = restore()
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
}

// Requests at the same time cannot all take the last seat.
func TestPaidSeats_ConcurrentRequestsForTheLastSeat(t *testing.T) {
	f := newSeatsFixture(t, 1)
	people := make([]string, 8)
	for i := range people {
		people[i] = f.person(fmt.Sprintf("person-%d@example.com", i), platauth.RoleMember)
	}
	codes := make([]int, len(people))
	var wg sync.WaitGroup
	for i, id := range people {
		wg.Go(func() { codes[i] = f.appoint(id).Code })
	}
	wg.Wait()
	slices.Sort(codes)
	assert.Equal(t, http.StatusCreated, codes[0])
	for _, code := range codes[1:] {
		assert.Equal(t, http.StatusForbidden, code)
	}
}

// The lock on a workspace's custody covers two server instances on one
// database, and leaves another workspace alone.
func TestLockCustody_CoversTwoInstances(t *testing.T) {
	db := newSeatsFixture(t, 1).srv.advisoryDB()
	require.NotNil(t, db)
	one, two := &Server{lockDB: db}, &Server{lockDB: db}

	unlock, err := one.lockCustody(t.Context(), "ws-1")
	require.NoError(t, err)
	other, err := two.lockCustody(t.Context(), "ws-2")
	require.NoError(t, err)
	other()

	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err = two.lockCustody(short, "ws-1")
	require.Error(t, err, "the first instance has the lock")

	unlock()
	unlock, err = two.lockCustody(t.Context(), "ws-1")
	require.NoError(t, err)
	unlock()
}

// Changes in many workspaces at once leave database connections for the work
// that each does under its lock.
func TestLockCustody_LeavesConnectionsForTheChange(t *testing.T) {
	source := newSeatsFixture(t, 1).srv.advisoryDB()
	before := source.Stats().MaxOpenConnections
	source.SetMaxOpenConns(custodyConns + 1)
	t.Cleanup(func() { source.SetMaxOpenConns(before) })
	srv := &Server{lockDB: source}

	errs := make([]error, 12)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			unlock, err := srv.lockCustody(t.Context(), fmt.Sprintf("ws-%d", i))
			if err != nil {
				errs[i] = err
				return
			}
			defer unlock()
			var one int
			errs[i] = source.QueryRowContext(t.Context(), `SELECT 1`).Scan(&one)
		})
	}
	wg.Wait()
	require.NoError(t, errors.Join(errs...))
}

// A plan without a Stripe subscription has no paid seats: only its own limit
// applies.
func TestPaidSeats_OnlyForASubscription(t *testing.T) {
	t.Parallel()
	broken := errors.New("connection reset")
	for name, tc := range map[string]struct {
		plan    billing.Plan
		store   billing.BillingStore
		seats   int
		bounded bool
		err     error
	}{
		"team, bought":               {billing.PlanTeam, &mockBillingStore{sub: &billing.Subscription{StripeSubscriptionID: "sub_1", SeatCount: 3}}, 3, true, nil},
		"team, no quantity recorded": {billing.PlanTeam, &mockBillingStore{sub: &billing.Subscription{StripeSubscriptionID: "sub_1"}}, 1, true, nil},
		"team, given":                {billing.PlanTeam, &mockBillingStore{sub: &billing.Subscription{SeatCount: 1}}, 0, false, nil},
		"team, no subscription":      {billing.PlanTeam, &mockBillingStore{}, 0, false, nil},
		"team, no billing":           {billing.PlanTeam, nil, 0, false, nil},
		"team, unreadable":           {billing.PlanTeam, &unreadableBilling{err: broken}, 0, false, broken},
		"pro, bought":                {billing.PlanPro, &mockBillingStore{sub: &billing.Subscription{StripeSubscriptionID: "sub_1", SeatCount: 1}}, 0, false, nil},
	} {
		seats, bounded, err := (&Server{BillingStore: tc.store}).paidSeats(t.Context(), "ws-1", string(tc.plan))
		require.ErrorIs(t, err, tc.err, name)
		assert.Equal(t, tc.seats, seats, name)
		assert.Equal(t, tc.bounded, bounded, name)
	}
}

// unreadableBilling is a billing store whose subscriptions cannot be read.
type unreadableBilling struct {
	mockBillingStore
	err error
}

func (u *unreadableBilling) GetSubscription(context.Context, string) (*billing.Subscription, error) {
	return nil, u.err
}
