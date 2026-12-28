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

	"github.com/labstack/echo/v5"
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

// seatsFixture is a workspace with a project and an owner, who is the first
// editor.
type seatsFixture struct {
	t                    *testing.T
	srv                  *Server
	owner, slug, ws, pid string
	sub                  *billing.Subscription
}

// onFree is a workspace without a paid plan.
func onFree(t *testing.T) *seatsFixture {
	t.Helper()
	srv, owner, slug, ws, pid := newProjectMembersTestServer(t)
	setPlan(t, srv, ws, billing.PlanFree)
	return &seatsFixture{t: t, srv: srv, owner: owner, slug: slug, ws: ws, pid: pid}
}

// onTeam is a workspace on Team that pays for seats.
func onTeam(t *testing.T, seats int) *seatsFixture {
	t.Helper()
	f := onFree(t)
	setPlan(t, f.srv, f.ws, billing.PlanTeam)
	f.sub = &billing.Subscription{WorkspaceID: f.ws, Plan: billing.PlanTeam, Status: "active", StripeSubscriptionID: "sub_1", SeatCount: seats}
	f.srv.BillingStore = &mockBillingStore{sub: f.sub}
	return f
}

func (f *seatsFixture) user(name string) string {
	f.t.Helper()
	u := &platauth.User{Email: name + "@example.com", Name: name}
	require.NoError(f.t, f.srv.AuthStore.CreateUser(f.t.Context(), u))
	return u.ID
}

func (f *seatsFixture) person(name string, role platauth.Role) string {
	f.t.Helper()
	id := f.user(name)
	require.NoError(f.t, f.srv.AuthStore.AddMember(f.t.Context(), f.ws, id, role))
	return id
}

// signIn returns a session token of a person.
func (f *seatsFixture) signIn(userID string) string {
	f.t.Helper()
	u, err := f.srv.AuthStore.GetUser(f.t.Context(), userID)
	require.NoError(f.t, err)
	token, err := platauth.GenerateToken(u, f.srv.Config.JWTSecret, time.Hour)
	require.NoError(f.t, err)
	return token
}

// ask sends a request of the owner to a route of the workspace.
func (f *seatsFixture) ask(method, path string, payload any) *httptest.ResponseRecorder {
	f.t.Helper()
	return membersRequest(f.t, f.srv, method, "/api/v1/"+f.slug+path, f.owner, payload)
}

func (f *seatsFixture) role(name string) string { return roleIDNamed(f.t, f.srv, f.ws, name) }

// join gives a person a role in the project.
func (f *seatsFixture) join(userID, role string) *httptest.ResponseRecorder {
	return f.ask(http.MethodPost, "/"+f.pid+"/members", map[string]any{"user_id": userID, "role_id": f.role(role)})
}

type editorList struct {
	Editors []struct {
		UserID   string `json:"user_id"`
		Name     string `json:"name"`
		Role     string `json:"role"`
		Projects []struct {
			ProjectID   string `json:"project_id"`
			ProjectName string `json:"project_name"`
			Role        string `json:"role"`
			Team        string `json:"team"`
		} `json:"projects"`
	} `json:"editors"`
	Limit     int      `json:"limit"`
	PaidSeats *int     `json:"paid_seats"`
	Planned   *int     `json:"planned_seats"`
	Trial     bool     `json:"trial"`
	Roles     []string `json:"roles"`
}

func (f *seatsFixture) editors(token string) editorList {
	f.t.Helper()
	return read[editorList](f.t, membersRequest(f.t, f.srv, http.MethodGet, "/api/v1/"+f.slug+"/billing/editors", token, nil))
}

func (f *seatsFixture) editorNames() []string {
	f.t.Helper()
	var names []string
	for _, e := range f.editors(f.owner).Editors {
		names = append(names, e.Name)
	}
	return names
}

// wayToEdit is a change that makes a person an editor, with the change before it
// that makes nobody one.
type wayToEdit struct {
	prepare func(f *seatsFixture, userID string) (change func() *httptest.ResponseRecorder)
	done    int
}

// waysToEdit has every route that can make somebody an editor.
var waysToEdit = map[string]wayToEdit{
	"add an admin": {func(f *seatsFixture, _ string) func() *httptest.ResponseRecorder {
		id := f.user("new")
		return func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPost, "/members", map[string]any{"user_id": id, "role": "admin"})
		}
	}, http.StatusCreated},
	"make a member an admin": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		return func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPut, "/members/"+id+"/role", map[string]string{"role": "admin"})
		}
	}, http.StatusOK},
	"make a member an owner": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		return func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPut, "/members/"+id+"/role", map[string]string{"role": "owner"})
		}
	}, http.StatusOK},
	"invite an admin": {func(f *seatsFixture, _ string) func() *httptest.ResponseRecorder {
		return func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPost, "/invites", map[string]any{"role": "admin", "email": "new@example.com"})
		}
	}, http.StatusCreated},
	"add a project admin": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		return func() *httptest.ResponseRecorder { return f.join(id, "project-admin") }
	}, http.StatusCreated},
	"add a project admin for one part": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		return func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPost, "/"+f.pid+"/members", map[string]any{
				"user_id": id, "role_id": f.role("project-admin"), "languages": []string{"fr"}, "coordinates": map[string]string{"brand": "acme"},
			})
		}
	}, http.StatusCreated},
	"make a reviewer a project admin": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		require.Equal(f.t, http.StatusCreated, f.join(id, "reviewer").Code)
		return func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPut, "/"+f.pid+"/members/"+id, map[string]any{"role_id": f.role("project-admin")})
		}
	}, http.StatusOK},
	"add the terms to a role": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		require.Equal(f.t, http.StatusCreated, f.join(id, "reviewer").Code)
		return func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPut, "/roles/"+f.role("reviewer"), map[string]any{"permissions": []string{"view_content", "review", "manage_terms"}})
		}
	}, http.StatusOK},
	"add the voice to a workspace role": {func(f *seatsFixture, _ string) func() *httptest.ResponseRecorder {
		return func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPut, "/role-overrides/member", map[string]any{"permissions": []string{"view_content", "translate", "manage_voice"}})
		}
	}, http.StatusOK},
	"give a team a role": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		team := f.team(id)
		return func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPost, "/groups/"+team+"/bindings", map[string]any{"project_id": f.pid, "role_id": f.role("project-admin")})
		}
	}, http.StatusCreated},
	"add a person to a team": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		team := f.team()
		rec := f.ask(http.MethodPost, "/groups/"+team+"/bindings", map[string]any{"project_id": f.pid, "role_id": f.role("project-admin")})
		require.Equal(f.t, http.StatusCreated, rec.Code, "a team without people: %s", rec.Body)
		return func() *httptest.ResponseRecorder {
			return f.ask(http.MethodPost, "/groups/"+team+"/members", map[string]any{"user_id": id})
		}
	}, http.StatusNoContent},
	"remove a deny rule": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		rule := f.deny(platauth.DenySubjectUser, id)
		require.NoError(f.t, f.srv.AuthStore.UpdateRole(f.t.Context(), f.ws, id, platauth.RoleAdmin, platauth.WorkspaceRoles))
		return func() *httptest.ResponseRecorder { return f.ask(http.MethodDelete, "/deny-rules/"+rule, nil) }
	}, http.StatusNoContent},
	"remove a team with a deny rule": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		team := f.team(id)
		f.deny(platauth.DenySubjectGroup, team)
		require.NoError(f.t, f.srv.AuthStore.UpdateRole(f.t.Context(), f.ws, id, platauth.RoleAdmin, platauth.WorkspaceRoles))
		return func() *httptest.ResponseRecorder { return f.ask(http.MethodDelete, "/groups/"+team, nil) }
	}, http.StatusNoContent},
	"take a person out of a team with a deny rule": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		team := f.team(id)
		f.deny(platauth.DenySubjectGroup, team)
		require.NoError(f.t, f.srv.AuthStore.UpdateRole(f.t.Context(), f.ws, id, platauth.RoleAdmin, platauth.WorkspaceRoles))
		return func() *httptest.ResponseRecorder {
			return f.ask(http.MethodDelete, "/groups/"+team+"/members/"+id, nil)
		}
	}, http.StatusNoContent},
	"restore a project": {func(f *seatsFixture, id string) func() *httptest.ResponseRecorder {
		require.NoError(f.t, f.srv.AuthStore.AddProjectMember(f.t.Context(), &platauth.ProjectMembership{
			ProjectID: f.pid, UserID: id, WorkspaceID: f.ws, RoleID: f.role("project-admin"),
		}))
		require.NoError(f.t, f.srv.ContentStore.ArchiveProject(f.t.Context(), f.pid))
		return func() *httptest.ResponseRecorder { return f.ask(http.MethodPost, "/"+f.pid+"/restore", nil) }
	}, http.StatusNoContent},
}

func (f *seatsFixture) team(people ...string) string {
	f.t.Helper()
	g := &platauth.Group{WorkspaceID: f.ws, Name: "Brand"}
	require.NoError(f.t, f.srv.AuthStore.CreateGroup(f.t.Context(), g))
	for _, id := range people {
		require.NoError(f.t, f.srv.AuthStore.AddGroupMember(f.t.Context(), g.ID, id, platauth.WorkspaceRoles))
	}
	return g.ID
}

func (f *seatsFixture) deny(kind platauth.DenySubjectType, id string) string {
	f.t.Helper()
	rule := &platauth.DenyRule{WorkspaceID: f.ws, SubjectType: kind, SubjectID: id, DeniedPerms: platauth.PermManageVoice | platauth.PermManageTerms}
	require.NoError(f.t, f.srv.AuthStore.CreateDenyRule(f.t.Context(), rule, nil))
	return rule.ID
}

// On Free, only the owner is an editor. Each way to make another one is refused
// with an offer, and nothing is stored.
func TestEditors_FreeHasOnlyTheOwner(t *testing.T) {
	for name, way := range waysToEdit {
		t.Run(name, func(t *testing.T) {
			f := onFree(t)
			change := way.prepare(f, f.person("person", platauth.RoleMember))
			require.Equal(t, []string{"PM Admin"}, f.editorNames(), "nobody is an editor before the change")

			rec := change()

			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			var refused struct {
				Error, Message string
				Current, Limit int
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &refused))
			assert.Equal(t, codeEditorLimitReached, refused.Error)
			assert.Equal(t, 2, refused.Current)
			assert.Equal(t, 1, refused.Limit)
			assert.Contains(t, refused.Message, "Team")
			assert.Contains(t, refused.Message, "Developer")
			assert.Equal(t, []string{"PM Admin"}, f.editorNames(), "a refused change must not be written")
		})
	}
}

// On Team, each editor needs a paid seat.
func TestEditors_TeamNeedsAPaidSeat(t *testing.T) {
	for name, way := range waysToEdit {
		t.Run(name, func(t *testing.T) {
			f := onTeam(t, 1)
			change := way.prepare(f, f.person("person", platauth.RoleMember))

			rec := change()

			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), codeEditorSeatsReached)
			assert.Contains(t, rec.Body.String(), `"paid":1`)
			assert.Contains(t, rec.Body.String(), `"current":2`)
			assert.Contains(t, rec.Body.String(), "needs 2 editor seats, and the workspace pays for 1")

			f.sub.SeatCount = 2
			rec = change()
			assert.Equal(t, way.done, rec.Code, "with a seat for them: %s", rec.Body)
		})
	}
}

// The owner has chosen fewer seats from the next period on. Until then the paid
// seats stay, and a new editor needs a seat in the smaller number.
func TestEditors_FewerSeatsPlanned(t *testing.T) {
	for name, way := range waysToEdit {
		t.Run(name, func(t *testing.T) {
			f := onTeam(t, 4)
			f.sub.PlannedSeats = 1
			change := way.prepare(f, f.person("person", platauth.RoleMember))

			rec := change()

			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), codeEditorSeatsPlanned)
			assert.Contains(t, rec.Body.String(), `"current":2`)
			assert.Contains(t, rec.Body.String(), `"planned":1`)
			assert.Contains(t, rec.Body.String(), "Undo change")
			assert.Equal(t, []string{"PM Admin"}, f.editorNames(), "a refused change must not be written")

			f.sub.PlannedSeats = 0
			rec = change()
			assert.Equal(t, way.done, rec.Code, "after the owner undid the change: %s", rec.Body)
		})
	}
}

// Everybody who does not change the voice or the terms is free, on every plan
// and in any number.
func TestEditors_EverybodyElseIsFree(t *testing.T) {
	f := onFree(t)
	for i, role := range []string{"developer", "translator", "reviewer", "observer"} {
		id := f.user(role)
		rec := f.ask(http.MethodPost, "/members", map[string]any{"user_id": id, "role": []string{"member", "viewer"}[i%2]})
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		rec = f.join(id, role)
		require.Equal(t, http.StatusCreated, rec.Code, "%s: %s", role, rec.Body)
	}
	rec := f.ask(http.MethodPost, "/invites", map[string]any{"role": "member", "email": "more@example.com"})
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"PM Admin"}, f.editorNames())
}

// After a trial, the rights of the other editors stay stored and have no effect.
// They work again when the workspace is on Team.
func TestEditors_BackToFree(t *testing.T) {
	f := onFree(t)
	setPlan(t, f.srv, f.ws, billing.PlanTeam)
	admin := f.person("admin", platauth.RoleAdmin)
	lead := f.person("lead", platauth.RoleMember)
	require.Equal(t, http.StatusCreated, f.join(lead, "project-admin").Code)
	addTerm := func(userID string) *httptest.ResponseRecorder {
		return membersRequest(t, f.srv, http.MethodPost, "/api/v1/"+f.slug+"/concepts", f.signIn(userID), AddConceptRequest{
			ProjectID: f.pid, Terms: []TermInfoResponse{{Text: "seat " + userID, Locale: "en", Status: "approved"}},
		})
	}
	for _, id := range []string{admin, lead} {
		rec := addTerm(id)
		require.Less(t, rec.Code, http.StatusBadRequest, rec.Body.String())
	}

	setPlan(t, f.srv, f.ws, billing.PlanFree)

	for _, id := range []string{admin, lead} {
		rec := addTerm(id)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), codeOnlyOwnerEdits)
	}
	rec := f.ask(http.MethodPost, "/concepts", AddConceptRequest{
		ProjectID: f.pid, Terms: []TermInfoResponse{{Text: "owned", Locale: "en", Status: "approved"}},
	})
	assert.Less(t, rec.Code, http.StatusBadRequest, "the owner: %s", rec.Body)
	assert.Len(t, f.srv.changeSetReviewers(t.Context(), f.ws, nil), 1, "only the owner is asked for a review")
	stored, err := f.srv.AuthStore.GetProjectMembership(t.Context(), f.pid, lead)
	require.NoError(t, err)
	assert.Equal(t, f.role("project-admin"), stored.RoleID)
	assert.Len(t, f.editorNames(), 3, "the page lists the stored editors, each of whom takes a seat on Team")

	setPlan(t, f.srv, f.ws, billing.PlanTeam)
	assert.Contains(t, f.srv.changeSetReviewers(t.Context(), f.ws, nil), admin)
	for _, id := range []string{admin, lead} {
		rec := addTerm(id)
		assert.Less(t, rec.Code, http.StatusBadRequest, rec.Body.String())
	}
}

// A workspace can have more editors than it pays for. Those can still be
// changed, and nobody can be added.
func TestEditors_MoreThanTheSeats(t *testing.T) {
	f := onTeam(t, 3)
	one, two := f.person("one", platauth.RoleMember), f.person("two", platauth.RoleMember)
	require.Equal(t, http.StatusCreated, f.join(one, "project-admin").Code)
	require.Equal(t, http.StatusCreated, f.join(two, "project-admin").Code)
	f.sub.SeatCount = 1

	rec := f.ask(http.MethodPut, "/"+f.pid+"/members/"+two, map[string]any{"role_id": f.role("project-admin"), "languages": []string{"fr"}})
	assert.Equal(t, http.StatusOK, rec.Code, "an editor can still be changed: %s", rec.Body)
	assert.Equal(t, http.StatusForbidden, f.join(f.person("three", platauth.RoleMember), "project-admin").Code)
	rec = f.ask(http.MethodDelete, "/"+f.pid+"/members/"+two, nil)
	assert.Equal(t, http.StatusNoContent, rec.Code, "an editor can be removed: %s", rec.Body)
}

// A seat is free again when its editor leaves the workspace.
func TestEditors_AfterOneLeaves(t *testing.T) {
	f := onTeam(t, 2)
	first, second := f.person("first", platauth.RoleMember), f.person("second", platauth.RoleMember)
	require.Equal(t, http.StatusCreated, f.join(first, "project-admin").Code)
	require.Equal(t, http.StatusForbidden, f.join(second, "project-admin").Code)

	rec := f.ask(http.MethodDelete, "/members/"+first, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	rec = f.join(second, "project-admin")
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

// The seat of an invited admin is taken when they join, so an invitation from
// before can be refused then. It works again when there is a seat.
func TestEditors_AcceptAnInvitationWithoutASeat(t *testing.T) {
	f := onTeam(t, 2)
	invite := read201[platauth.Invite](t, f.ask(http.MethodPost, "/invites", map[string]any{"role": "admin", "email": "late@example.com"}))
	require.Equal(t, http.StatusCreated, f.join(f.person("quick", platauth.RoleMember), "project-admin").Code)
	late := f.user("late")
	accept := func() *httptest.ResponseRecorder {
		return membersRequest(t, f.srv, http.MethodPost, "/api/v1/join/"+invite.Code, f.signIn(late), nil)
	}

	rec := accept()
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), codeEditorSeatsReached)
	members, err := f.srv.AuthStore.ListMembers(t.Context(), f.ws)
	require.NoError(t, err)
	assert.False(t, slices.ContainsFunc(members, func(m *platauth.Membership) bool { return m.UserID == late }))

	f.sub.SeatCount = 3
	rec = accept()
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// An invitation that had a seat has none after the owner chose fewer.
func TestEditors_AcceptAnInvitationWithFewerSeatsPlanned(t *testing.T) {
	f := onTeam(t, 2)
	invite := read201[platauth.Invite](t, f.ask(http.MethodPost, "/invites", map[string]any{"role": "admin", "email": "late@example.com"}))
	late := f.user("late")
	accept := func() *httptest.ResponseRecorder {
		return membersRequest(t, f.srv, http.MethodPost, "/api/v1/join/"+invite.Code, f.signIn(late), nil)
	}

	f.sub.PlannedSeats = 1
	rec := accept()
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), codeEditorSeatsPlanned)
	assert.Equal(t, []string{"PM Admin"}, f.editorNames())

	f.sub.PlannedSeats = 0
	rec = accept()
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func read201[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var got T
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return got
}

// A member who creates a project becomes its admin when there is a seat, and
// otherwise a developer: the project is created in both cases.
func TestEditors_TheCreatorOfAProject(t *testing.T) {
	f := onTeam(t, 2)
	require.Equal(t, http.StatusOK, f.ask(http.MethodPut, "/role-overrides/member", map[string]any{
		"permissions": []string{"view_content", "translate", "manage_files", "run_flows", "manage_project"},
	}).Code)
	create := func(name string) string {
		creator := f.person(name, platauth.RoleMember)
		p := read201[platstore.Project](t, membersRequest(t, f.srv, http.MethodPost, "/api/v1/"+f.slug+"/projects", f.signIn(creator),
			map[string]any{"name": name, "default_source_language": "en", "target_languages": []string{"fr"}}))
		m, err := f.srv.AuthStore.GetProjectMembership(t.Context(), p.ID, creator)
		require.NoError(t, err)
		return m.RoleID
	}
	assert.Equal(t, f.role("project-admin"), create("first"), "the last seat")
	assert.Equal(t, f.role("developer"), create("second"), "no seat is free")

	f.sub.SeatCount, f.sub.PlannedSeats = 4, 2
	assert.Equal(t, f.role("developer"), create("third"), "no seat is free from the next period on")
}

// The administrators of the platform take a seat for a person too.
func TestEditors_AddedByAnAdministrator(t *testing.T) {
	f := onFree(t)
	id := f.user("helper")
	add := func(role string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"user_id":"`+id+`","role":"`+role+`"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c := f.srv.GetEcho().NewContext(req, rec)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: f.ws}})
		_ = f.srv.HandleAdminAddMember(c)
		return rec
	}
	rec := add("admin")
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), codeEditorLimitReached)
	rec = add("member")
	assert.Less(t, rec.Code, http.StatusBadRequest, rec.Body.String())
}

// The Billing page lists each editor with the role that makes them one. Projects
// that a reader may not open are left out for them.
func TestListEditors(t *testing.T) {
	f := onTeam(t, 5)
	f.person("admin", platauth.RoleAdmin)
	lead := f.person("lead", platauth.RoleMember)
	require.Equal(t, http.StatusCreated, f.join(lead, "project-admin").Code)
	team := f.team(f.person("teammate", platauth.RoleMember))
	rec := f.ask(http.MethodPost, "/groups/"+team+"/bindings", map[string]any{"project_id": f.pid, "role_id": f.role("project-admin")})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, http.StatusCreated, f.join(f.person("free", platauth.RoleMember), "reviewer").Code)

	got := f.editors(f.owner)

	assert.Equal(t, -1, got.Limit)
	assert.Equal(t, []string{"owner", "admin"}, got.Roles)
	require.NotNil(t, got.PaidSeats)
	assert.Equal(t, 5, *got.PaidSeats)
	assert.Nil(t, got.Planned)
	f.sub.PlannedSeats = 4
	planned := f.editors(f.owner)
	require.NotNil(t, planned.Planned)
	assert.Equal(t, 4, *planned.Planned)
	assert.Equal(t, 5, *planned.PaidSeats)
	f.sub.PlannedSeats = 0
	reasons := map[string]string{}
	for _, e := range got.Editors {
		reasons[e.Name] = e.Role
		if len(e.Projects) > 0 {
			require.Len(t, e.Projects, 1, e.Name)
			p := e.Projects[0]
			reasons[e.Name] = p.Role + " of " + p.ProjectName + " (" + p.Team + ")"
		}
	}
	assert.Equal(t, map[string]string{
		"PM Admin": "owner", "admin": "admin",
		"lead": "Project Admin of Members Test ()", "teammate": "Project Admin of Members Test (Brand)",
	}, reasons)

	setPlan(t, f.srv, f.ws, billing.PlanFree)
	free := f.editors(f.owner)
	assert.Equal(t, 1, free.Limit)
	assert.Nil(t, free.PaidSeats)
	assert.False(t, free.Trial)

	setPlan(t, f.srv, f.ws, billing.PlanTeam)
	f.sub.Status, f.sub.StripeSubscriptionID = "trialing", ""
	trial := f.editors(f.owner)
	assert.True(t, trial.Trial)
	assert.Nil(t, trial.PaidSeats)
}

// Team has a seat for each editor, and the owner is the first. Everybody else is
// free.
func TestCheckoutSeats(t *testing.T) {
	f := onFree(t)
	seats := func(requested int) (int, error) { return f.srv.checkoutSeats(t.Context(), f.ws, requested) }
	got, err := seats(0)
	require.NoError(t, err)
	assert.Equal(t, 1, got, "the owner")

	setPlan(t, f.srv, f.ws, billing.PlanEnterprise)
	for _, role := range []string{"reviewer", "translator", "developer"} {
		require.Equal(t, http.StatusCreated, f.join(f.person(role, platauth.RoleMember), role).Code)
	}
	f.person("admin", platauth.RoleAdmin)
	require.Equal(t, http.StatusCreated, f.join(f.person("lead", platauth.RoleMember), "project-admin").Code)
	got, err = seats(0)
	require.NoError(t, err)
	assert.Equal(t, 3, got, "the owner, the admin and the project admin")
	got, err = seats(40)
	require.NoError(t, err)
	assert.Equal(t, 40, got, "the plan sets no limit")

	// A smaller number is refused before Stripe is called.
	f.srv.StripeClient = billing.NewStripeClient("sk_test_fake")
	f.srv.Config.StripeTeamPriceID = "price_team"
	f.srv.PlatformConfig = openedPayment()
	f.srv.BillingStore = &mockBillingStore{}
	rec := checkoutRequestIn(t, f.srv, f.ws, `{"plan":"team","seats":2,"success_url":"https://x/ok"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "the workspace has 3 editors, so it needs at least 3 seats")
}

// A count that cannot be established sells nothing.
func TestCheckoutSeats_RefusesWithoutACount(t *testing.T) {
	_, err := (&Server{}).checkoutSeats(t.Context(), "ws-1", 0)
	assert.ErrorContains(t, err, "count the workspace's editors")
}

// Requests at the same time cannot all take the last seat.
func TestEditors_ConcurrentRequestsForTheLastSeat(t *testing.T) {
	f := onTeam(t, 2)
	people := make([]string, 8)
	for i := range people {
		people[i] = f.person(fmt.Sprintf("person-%d", i), platauth.RoleMember)
	}
	codes := make([]int, len(people))
	var wg sync.WaitGroup
	for i, id := range people {
		wg.Go(func() { codes[i] = f.join(id, "project-admin").Code })
	}
	wg.Wait()
	slices.Sort(codes)
	assert.Equal(t, http.StatusCreated, codes[0])
	for _, code := range codes[1:] {
		assert.Equal(t, http.StatusForbidden, code)
	}
}

// The lock on the editors of a workspace covers two server instances on one
// database, and leaves another workspace alone.
func TestLockSeats_CoversTwoInstances(t *testing.T) {
	db := onTeam(t, 1).srv.advisoryDB()
	require.NotNil(t, db)
	one, two := &Server{lockDB: db}, &Server{lockDB: db}

	unlock, err := one.lockSeats(t.Context(), "ws-1")
	require.NoError(t, err)
	other, err := two.lockSeats(t.Context(), "ws-2")
	require.NoError(t, err)
	other()

	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err = two.lockSeats(short, "ws-1")
	require.Error(t, err, "the first instance has the lock")

	unlock()
	unlock, err = two.lockSeats(t.Context(), "ws-1")
	require.NoError(t, err)
	unlock()
}

// Changes in many workspaces at once leave database connections for the work
// that each does under its lock.
func TestLockSeats_LeavesConnectionsForTheChange(t *testing.T) {
	source := onTeam(t, 1).srv.advisoryDB()
	before := source.Stats().MaxOpenConnections
	source.SetMaxOpenConns(seatLockConns + 1)
	t.Cleanup(func() { source.SetMaxOpenConns(before) })
	srv := &Server{lockDB: source}

	errs := make([]error, 12)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			unlock, err := srv.lockSeats(t.Context(), fmt.Sprintf("ws-%d", i))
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

// A plan without a Stripe subscription has no paid seats, so a trial and a plan
// that an administrator gave have any number of editors.
func TestPaidSeats_OnlyForASubscription(t *testing.T) {
	t.Parallel()
	broken := errors.New("connection reset")
	bought := &billing.Subscription{StripeSubscriptionID: "sub_1", SeatCount: 3}
	planned := func(seats int) *mockBillingStore {
		return &mockBillingStore{sub: &billing.Subscription{StripeSubscriptionID: "sub_1", SeatCount: 3, PlannedSeats: seats}}
	}
	seats := func(paid, planned int) seatCount { return seatCount{Paid: paid, Planned: planned} }
	for name, tc := range map[string]struct {
		plan  billing.Plan
		store billing.BillingStore
		seats seatCount
		pays  bool
		err   error
	}{
		"team, bought":               {billing.PlanTeam, &mockBillingStore{sub: bought}, seats(3, 0), true, nil},
		"team, fewer planned":        {billing.PlanTeam, planned(2), seats(3, 2), true, nil},
		"team, not fewer planned":    {billing.PlanTeam, planned(3), seats(3, 0), true, nil},
		"team, no quantity recorded": {billing.PlanTeam, &mockBillingStore{sub: &billing.Subscription{StripeSubscriptionID: "sub_1"}}, seats(1, 0), true, nil},
		"team, given":                {billing.PlanTeam, &mockBillingStore{sub: &billing.Subscription{SeatCount: 1}}, seats(0, 0), false, nil},
		"team, in a trial":           {billing.PlanTeam, &mockBillingStore{sub: &billing.Subscription{Status: "trialing", SeatCount: 1}}, seats(0, 0), false, nil},
		"team, no subscription":      {billing.PlanTeam, &mockBillingStore{}, seats(0, 0), false, nil},
		"team, no billing":           {billing.PlanTeam, nil, seats(0, 0), false, nil},
		"team, unreadable":           {billing.PlanTeam, &unreadableBilling{err: broken}, seats(0, 0), false, broken},
		"free":                       {billing.PlanFree, &mockBillingStore{sub: bought}, seats(0, 0), false, nil},
		"enterprise":                 {billing.PlanEnterprise, &mockBillingStore{sub: bought}, seats(0, 0), false, nil},
		"a plan that is gone":        {billing.Plan("pro"), &mockBillingStore{sub: bought}, seats(0, 0), false, nil},
	} {
		got, pays, err := (&Server{BillingStore: tc.store}).paidSeats(t.Context(), "ws-1", string(tc.plan))
		require.ErrorIs(t, err, tc.err, name)
		assert.Equal(t, tc.seats, got, name)
		assert.Equal(t, tc.pays, pays, name)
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
		setPlan(t, srv, wsID, billing.PlanTeam)
		for i := range 4 {
			rec := create("Team " + string(rune('A'+i)))
			require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		}
	})
}

func TestProjectCapIsNotAPlanFeature(t *testing.T) {
	t.Parallel()

	// The guard must never surface as a plan limit. The moment a project count
	// appears beside markets and brands, customers contort their structure to
	// fit the bill — the thing dropping the old meter was for.
	for _, p := range []billing.Plan{billing.PlanFree, billing.PlanTeam, billing.PlanEnterprise} {
		assert.Equal(t, -1, billing.GetLimit(p, "max-projects"), "plan %s", p)
		info := billing.DescribePlan(p, false, false)
		assert.NotContains(t, planInfoJSON(t, info), "project")
	}
	assert.Equal(t, billing.FreeProjectAbuseCap, billing.ProjectAbuseCap(billing.PlanFree))
	assert.Equal(t, -1, billing.ProjectAbuseCap(billing.PlanTeam))
}

func planInfoJSON(t *testing.T, info billing.PlanInfo) string {
	t.Helper()
	b, err := json.Marshal(info)
	require.NoError(t, err)
	return string(b)
}
