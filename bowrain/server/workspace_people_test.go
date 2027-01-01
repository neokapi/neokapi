package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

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

// peopleFixture is a workspace with a project, and an owner.
type peopleFixture struct {
	t                    *testing.T
	srv                  *Server
	owner, slug, ws, pid string
}

// withoutPlan is a workspace without a plan, on a server that takes no payment.
func withoutPlan(t *testing.T) *peopleFixture {
	t.Helper()
	srv, owner, slug, ws, pid := newProjectMembersTestServer(t)
	setPlan(t, srv, ws, billing.PlanNone)
	return &peopleFixture{t: t, srv: srv, owner: owner, slug: slug, ws: ws, pid: pid}
}

// onTeam is a workspace that pays for Team.
func onTeam(t *testing.T) *peopleFixture {
	t.Helper()
	f := withoutPlan(t)
	setPlan(t, f.srv, f.ws, billing.PlanTeam)
	f.srv.BillingStore = &mockBillingStore{sub: &billing.Subscription{
		WorkspaceID: f.ws, Plan: billing.PlanTeam, Status: "active", StripeSubscriptionID: "sub_1",
	}}
	return f
}

func (f *peopleFixture) user(name string) string {
	f.t.Helper()
	u := &platauth.User{Email: name + "@example.com", Name: name}
	require.NoError(f.t, f.srv.AuthStore.CreateUser(f.t.Context(), u))
	return u.ID
}

func (f *peopleFixture) person(name string, role platauth.Role) string {
	f.t.Helper()
	id := f.user(name)
	require.NoError(f.t, f.srv.AuthStore.AddMember(f.t.Context(), f.ws, id, role))
	return id
}

// signIn returns a session token of a person.
func (f *peopleFixture) signIn(userID string) string {
	f.t.Helper()
	u, err := f.srv.AuthStore.GetUser(f.t.Context(), userID)
	require.NoError(f.t, err)
	token, err := platauth.GenerateToken(u, f.srv.Config.JWTSecret, time.Hour)
	require.NoError(f.t, err)
	return token
}

// ask sends a request of the owner to a route of the workspace.
func (f *peopleFixture) ask(method, path string, payload any) *httptest.ResponseRecorder {
	f.t.Helper()
	return membersRequest(f.t, f.srv, method, "/api/v1/"+f.slug+path, f.owner, payload)
}

func (f *peopleFixture) role(name string) string { return roleIDNamed(f.t, f.srv, f.ws, name) }

// join gives a person a role in the project.
func (f *peopleFixture) join(userID, role string) *httptest.ResponseRecorder {
	return f.ask(http.MethodPost, "/"+f.pid+"/members", map[string]any{"user_id": userID, "role_id": f.role(role)})
}

func (f *peopleFixture) team(people ...string) string {
	f.t.Helper()
	g := &platauth.Group{WorkspaceID: f.ws, Name: "Brand"}
	require.NoError(f.t, f.srv.AuthStore.CreateGroup(f.t.Context(), g))
	for _, id := range people {
		require.NoError(f.t, f.srv.AuthStore.AddGroupMember(f.t.Context(), g.ID, id, platauth.WorkspaceRoles))
	}
	return g.ID
}

// The price of a plan is for the workspace, so everybody can join it with any role.
func TestPeople_EverybodyIsIncluded(t *testing.T) {
	f := onTeam(t)
	for i := range 4 {
		admin := f.user(fmt.Sprintf("admin-%d", i))
		rec := f.ask(http.MethodPost, "/members", map[string]any{"user_id": admin, "role": "admin"})
		assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		lead := f.person(fmt.Sprintf("lead-%d", i), platauth.RoleMember)
		rec = f.join(lead, "project-admin")
		assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		late := f.user(fmt.Sprintf("late-%d", i))
		invite := read201[platauth.Invite](t, f.ask(http.MethodPost, "/invites", map[string]any{"role": "admin", "email": fmt.Sprintf("late-%d@example.com", i)}))
		rec = membersRequest(t, f.srv, http.MethodPost, "/api/v1/join/"+invite.Code, f.signIn(late), nil)
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
}

// The plan of a workspace takes no right away from anybody. A read-only workspace
// rejects every change for a reason of its own (writeGate).
func TestPeople_ThePlanTakesNoRights(t *testing.T) {
	f := onTeam(t)
	admin := f.person("admin", platauth.RoleAdmin)
	lead := f.person("lead", platauth.RoleMember)
	require.Equal(t, http.StatusCreated, f.join(lead, "project-admin").Code)

	for _, plan := range []billing.Plan{billing.PlanTeam, billing.PlanNone, billing.PlanEnterprise} {
		setPlan(t, f.srv, f.ws, plan)
		for name, id := range map[string]string{"admin": admin, "lead": lead} {
			rec := f.addTerm(id, name+" on "+string(plan))
			assert.Less(t, rec.Code, http.StatusBadRequest, "%s on %s: %s", name, plan, rec.Body)
		}
		assert.Contains(t, f.srv.changeSetReviewers(t.Context(), f.ws, nil), admin, plan)
	}
}

func read201[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var got T
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return got
}

// A member who creates a project becomes its admin.
func TestPeople_TheCreatorOfAProject(t *testing.T) {
	f := onTeam(t)
	require.Equal(t, http.StatusOK, f.ask(http.MethodPut, "/role-overrides/member", map[string]any{
		"permissions": []string{"view_content", "translate", "manage_files", "run_flows", "manage_project"},
	}).Code)
	for _, name := range []string{"first", "second"} {
		creator := f.person(name, platauth.RoleMember)
		p := read201[platstore.Project](t, membersRequest(t, f.srv, http.MethodPost, "/api/v1/"+f.slug+"/projects", f.signIn(creator),
			map[string]any{"name": name, "default_source_language": "en", "target_languages": []string{"fr"}}))
		m, err := f.srv.AuthStore.GetProjectMembership(t.Context(), p.ID, creator)
		require.NoError(t, err)
		assert.Equal(t, f.role("project-admin"), m.RoleID)
	}
}

func TestGrantCannotExceedTheGrantorsReach(t *testing.T) {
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
		// Granting channel=support with no brand would let an editor of acme
		// hand out support content across every brand.
		assert.False(t, acme.Reaches(platauth.CoordinateFilter{"channel": "support"}))
	})
	t.Run("an unbounded caller grants anywhere", func(t *testing.T) {
		var everywhere platauth.CoordinateReach
		assert.True(t, everywhere.Reaches(platauth.CoordinateFilter{"brand": "other"}))
	})
}

// A workspace has as many projects as it needs, on every plan. With a number of
// projects in a plan, people would divide their content by it.
func TestProjectsAreNoPlanLimit(t *testing.T) {
	srv, jwt, wsSlug, wsID, _ := newProjectMembersTestServer(t)
	for _, plan := range []billing.Plan{billing.PlanNone, billing.PlanTeam, billing.PlanEnterprise} {
		setPlan(t, srv, wsID, plan)
		for i := range 4 {
			rec := membersRequest(t, srv, http.MethodPost, "/api/v1/"+wsSlug+"/projects", jwt, map[string]any{
				"name": fmt.Sprintf("%s %d", plan, i), "default_source_language": "en", "target_languages": []string{"fr"},
			})
			require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		}
		assert.Equal(t, -1, billing.GetLimit(plan, "max-projects"), "plan %s", plan)
		assert.NotContains(t, planInfoJSON(t, billing.DescribePlan(plan, false, false)), "project")
	}
}

func planInfoJSON(t *testing.T, info billing.PlanInfo) string {
	t.Helper()
	b, err := json.Marshal(info)
	require.NoError(t, err)
	return string(b)
}
