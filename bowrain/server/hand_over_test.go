package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/service"
)

// handOver sends a request to hand the workspace over to a person.
func (f *seatsFixture) handOver(token, to string) *httptest.ResponseRecorder {
	f.t.Helper()
	return membersRequest(f.t, f.srv, http.MethodPost, "/api/v1/"+f.slug+"/members/"+to+"/hand-over", token, nil)
}

// ownerID is the person that the fixture made the owner.
func (f *seatsFixture) ownerID() string {
	f.t.Helper()
	u, err := f.srv.AuthStore.GetUserByEmail(f.t.Context(), "pm-admin@example.com")
	require.NoError(f.t, err)
	return u.ID
}

// roles has the workspace role of each member.
func (f *seatsFixture) roles() map[string]platauth.Role {
	f.t.Helper()
	members, err := f.srv.AuthStore.ListMembers(f.t.Context(), f.ws)
	require.NoError(f.t, err)
	roles := map[string]platauth.Role{}
	for _, m := range members {
		roles[m.UserID] = m.Role
	}
	return roles
}

func (f *seatsFixture) projectRole(userID string) string {
	f.t.Helper()
	pm, err := f.srv.AuthStore.GetProjectMembership(f.t.Context(), f.pid, userID)
	require.NoError(f.t, err)
	return pm.RoleID
}

// addTerm changes the terms as a person, which only an editor may do.
func (f *seatsFixture) addTerm(userID, term string) *httptest.ResponseRecorder {
	f.t.Helper()
	return membersRequest(f.t, f.srv, http.MethodPost, "/api/v1/"+f.slug+"/concepts", f.signIn(userID), AddConceptRequest{
		ProjectID: f.pid, Terms: []TermInfoResponse{{Text: term, Locale: "en", Status: "approved"}},
	})
}

// errorCode is the code of a rejected request, in either of the two shapes.
func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct{ Error, Code string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	if body.Code != "" {
		return body.Code
	}
	return body.Error
}

// A workspace changes its owner in one step. It has one editor before the change and
// one after it, so one seat is enough.
func TestHandOver_WithOneSeat(t *testing.T) {
	f := onTeam(t, 1)
	ada, sam := f.ownerID(), f.person("Sam", platauth.RoleViewer)
	require.Equal(t, f.role("project-admin"), f.projectRole(ada), "who creates a project is an admin of it")
	require.Equal(t, []string{"PM Admin"}, f.editorNames())
	require.Equal(t, http.StatusForbidden, f.addTerm(sam, "before").Code)
	snapshot, stop := collectEvents(t, f.srv)
	defer stop()

	got := read[HandOverResponse](t, f.handOver(f.owner, sam))

	assert.Equal(t, HandOverResponse{Owner: sam, FormerOwnerRole: platauth.RoleMember}, got)
	assert.Equal(t, map[string]platauth.Role{ada: platauth.RoleMember, sam: platauth.RoleOwner}, f.roles())
	assert.Equal(t, f.role("developer"), f.projectRole(ada), "a project role that takes no seat")
	assert.Equal(t, []string{"Sam"}, f.editorNames())
	assert.Less(t, f.addTerm(sam, "after").Code, http.StatusBadRequest)
	assert.Equal(t, http.StatusForbidden, f.addTerm(ada, "former").Code)
	rec := f.ask(http.MethodPut, "/members/"+ada+"/role", map[string]string{"role": "owner"})
	assert.Equal(t, http.StatusForbidden, rec.Code, "the former owner cannot take the workspace back: %s", rec.Body)

	var logged platev.Event
	require.Eventually(t, func() bool {
		var ok bool
		logged, ok = findEvent(snapshot(), platev.EventOwnerChanged)
		return ok
	}, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, ada, logged.Actor)
	assert.Equal(t, f.ws, logged.WorkspaceID)
	assert.Equal(t, sam, logged.ResourceID)
	assert.Equal(t, "PM Admin", logged.Data["from_name"])
	assert.Equal(t, "Sam", logged.Data["to_name"])
	assert.Equal(t, map[string]string{"owner": ada}, logged.Before)
	assert.Equal(t, map[string]string{"owner": sam, "former_owner_role": "member"}, logged.After)
	assert.True(t, intentFor(t, outboxDB(t, f.srv), logged), "the entry commits with the change")

	assert.Equal(t, http.StatusOK, f.handOver(f.signIn(sam), ada).Code, "the new owner can hand it back")
	assert.Equal(t, map[string]platauth.Role{ada: platauth.RoleOwner, sam: platauth.RoleMember}, f.roles())
}

// A hand-over leaves the other editors as they are. It needs no free seat, also in a
// workspace with more editors than seats.
func TestHandOver_WithOtherEditors(t *testing.T) {
	f := onTeam(t, 3)
	ada, admin := f.ownerID(), f.person("Admin", platauth.RoleAdmin)
	lead := f.person("Lead", platauth.RoleMember)
	sam := f.person("Sam", platauth.RoleMember)
	require.Equal(t, http.StatusCreated, f.join(lead, "project-admin").Code)
	require.Len(t, f.editorNames(), 3)
	f.sub.SeatCount = 1

	require.Equal(t, http.StatusOK, f.handOver(f.owner, sam).Code)

	assert.ElementsMatch(t, []string{"Admin", "Lead", "Sam"}, f.editorNames())
	require.Equal(t, http.StatusOK, f.handOver(f.signIn(sam), ada).Code)

	require.Equal(t, http.StatusOK, f.handOver(f.owner, admin).Code)

	assert.ElementsMatch(t, []string{"Admin", "Lead"}, f.editorNames())
	assert.Equal(t, map[string]platauth.Role{ada: platauth.RoleMember, admin: platauth.RoleOwner, lead: platauth.RoleMember, sam: platauth.RoleMember}, f.roles())
	assert.Equal(t, f.role("project-admin"), f.projectRole(lead))
	assert.Less(t, f.addTerm(admin, "admin").Code, http.StatusBadRequest)
}

// Everything that rejects a hand-over leaves the roles and the log as they were.
func TestHandOver_IsRejected(t *testing.T) {
	token := func(f *seatsFixture, spec service.APITokenSpec) string {
		spec.UserID, spec.WorkspaceID, spec.Name = f.ownerID(), f.ws, "test"
		_, plaintext, err := f.srv.Services.Auth.CreateAPIToken(t.Context(), spec)
		require.NoError(t, err)
		return plaintext
	}
	for name, tc := range map[string]struct {
		// ask changes the workspace, and sends the request for the member sam.
		ask    func(f *seatsFixture, sam string) *httptest.ResponseRecorder
		status int
		code   string
	}{
		"a member takes the workspace": {func(f *seatsFixture, sam string) *httptest.ResponseRecorder {
			return f.handOver(f.signIn(sam), sam)
		}, http.StatusForbidden, codeOwnerOnly},
		"a member gives the workspace to another": {func(f *seatsFixture, sam string) *httptest.ResponseRecorder {
			return f.handOver(f.signIn(f.person("Kim", platauth.RoleMember)), sam)
		}, http.StatusForbidden, codeOwnerOnly},
		"an admin": {func(f *seatsFixture, sam string) *httptest.ResponseRecorder {
			return f.handOver(f.signIn(f.person("Kim", platauth.RoleAdmin)), sam)
		}, http.StatusForbidden, codeOwnerOnly},
		"somebody outside the workspace": {func(f *seatsFixture, sam string) *httptest.ResponseRecorder {
			return f.handOver(f.signIn(f.user("Kim")), sam)
		}, http.StatusForbidden, "not a member of this workspace"},
		"nobody signed in": {func(f *seatsFixture, sam string) *httptest.ResponseRecorder {
			return f.handOver("", sam)
		}, http.StatusUnauthorized, ""},
		"a token of the owner without full access": {func(f *seatsFixture, sam string) *httptest.ResponseRecorder {
			return f.handOver(token(f, service.APITokenSpec{ScopesJSON: `["read","manage"]`}), sam)
		}, http.StatusForbidden, codeOwnerOnly},
		"a tool of the owner": {func(f *seatsFixture, sam string) *httptest.ResponseRecorder {
			return f.handOver(token(f, service.APITokenSpec{ToolName: "sync"}), sam)
		}, http.StatusForbidden, codeOwnerOnly},
		"an owner who may not manage the members": {func(f *seatsFixture, sam string) *httptest.ResponseRecorder {
			require.NoError(t, f.srv.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
				WorkspaceID: f.ws, SubjectType: platauth.DenySubjectUser, SubjectID: f.ownerID(), DeniedPerms: platauth.PermManageMembers,
			}, nil))
			return f.handOver(f.owner, sam)
		}, http.StatusForbidden, ""},
		"to a person who is no member": {func(f *seatsFixture, _ string) *httptest.ResponseRecorder {
			return f.handOver(f.owner, f.user("Kim"))
		}, http.StatusNotFound, "membership not found"},
		"to an account that does not exist": {func(f *seatsFixture, _ string) *httptest.ResponseRecorder {
			return f.handOver(f.owner, "nobody")
		}, http.StatusNotFound, "membership not found"},
		"to the owner": {func(f *seatsFixture, _ string) *httptest.ResponseRecorder {
			return f.handOver(f.owner, f.ownerID())
		}, http.StatusConflict, codeAlreadyOwner},
		"to a second owner": {func(f *seatsFixture, _ string) *httptest.ResponseRecorder {
			return f.handOver(f.owner, f.person("Kim", platauth.RoleOwner))
		}, http.StatusConflict, codeAlreadyOwner},
		"the owner would stay an editor in a team, and there is no seat": {func(f *seatsFixture, sam string) *httptest.ResponseRecorder {
			team := f.team(f.ownerID())
			rec := f.ask(http.MethodPost, "/groups/"+team+"/bindings", map[string]any{"project_id": f.pid, "role_id": f.role("project-admin")})
			require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
			return f.handOver(f.owner, sam)
		}, http.StatusForbidden, codeEditorSeatsReached},
	} {
		t.Run(name, func(t *testing.T) {
			f := onTeam(t, 1)
			sam := f.person("Sam", platauth.RoleMember)
			snapshot, stop := collectEvents(t, f.srv)
			defer stop()

			rec := tc.ask(f, sam)

			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			if tc.code != "" {
				assert.Equal(t, tc.code, errorCode(t, rec))
			}
			roles := f.roles()
			assert.Equal(t, platauth.RoleOwner, roles[f.ownerID()])
			assert.Equal(t, platauth.RoleMember, roles[sam])
			assert.Equal(t, f.role("project-admin"), f.projectRole(f.ownerID()))

			f.srv.EventBus.Publish(platev.Event{Type: "test.marker"})
			require.Eventually(t, func() bool {
				_, ok := findEvent(snapshot(), "test.marker")
				return ok
			}, 2*time.Second, 10*time.Millisecond)
			_, logged := findEvent(snapshot(), platev.EventOwnerChanged)
			assert.False(t, logged)
		})
	}
}

// A former owner who stays an editor in a team takes the second seat.
func TestHandOver_TheFormerOwnerStaysAnEditor(t *testing.T) {
	f := onTeam(t, 2)
	ada, sam := f.ownerID(), f.person("Sam", platauth.RoleMember)
	team := f.team(ada)
	rec := f.ask(http.MethodPost, "/groups/"+team+"/bindings", map[string]any{"project_id": f.pid, "role_id": f.role("project-admin")})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = f.handOver(f.owner, sam)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.ElementsMatch(t, []string{"PM Admin", "Sam"}, f.editorNames())
	assert.Equal(t, map[string]platauth.Role{ada: platauth.RoleMember, sam: platauth.RoleOwner}, f.roles())
}

// A workspace that pays for no seat is handed over too.
func TestHandOver_WithoutPaidSeats(t *testing.T) {
	f := withoutPlan(t)
	ada, sam := f.ownerID(), f.person("Sam", platauth.RoleMember)
	for _, sub := range []billing.Subscription{
		{Plan: billing.PlanTeam, Status: "trialing", SeatCount: 1},
		{Plan: billing.PlanEnterprise, Status: "active", SeatCount: 1},
		{Plan: billing.PlanNone, Status: "canceled", SeatCount: 1},
	} {
		setPlan(t, f.srv, f.ws, sub.Plan)
		sub.WorkspaceID = f.ws
		f.srv.BillingStore = &mockBillingStore{sub: &sub}

		rec := f.handOver(f.owner, sam)

		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", sub.Plan, rec.Body)
		assert.Equal(t, map[string]platauth.Role{ada: platauth.RoleMember, sam: platauth.RoleOwner}, f.roles(), sub.Plan)
		require.Equal(t, http.StatusOK, f.handOver(f.signIn(sam), ada).Code)
	}
}

// When the role of the former owner cannot be written, the other member does not
// become an owner either.
func TestHandOver_BothChangesOrNone(t *testing.T) {
	f := onTeam(t, 1)
	sam := f.person("Sam", platauth.RoleMember)
	before := f.roles()
	db := outboxDB(t, f.srv)
	for _, broken := range []string{
		`CREATE TRIGGER broken BEFORE UPDATE ON workspace_members FOR EACH ROW WHEN (NEW.role = 'member') EXECUTE FUNCTION broken()`,
		`CREATE TRIGGER broken BEFORE UPDATE ON workspace_members FOR EACH ROW WHEN (NEW.role = 'owner') EXECUTE FUNCTION broken()`,
		`CREATE TRIGGER broken BEFORE UPDATE ON project_members FOR EACH ROW EXECUTE FUNCTION broken()`,
		`CREATE TRIGGER broken BEFORE INSERT ON audit_outbox FOR EACH ROW EXECUTE FUNCTION broken()`,
	} {
		_, err := db.ExecContext(t.Context(), `CREATE OR REPLACE FUNCTION broken() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'broken'; END $$`)
		require.NoError(t, err)
		_, err = db.ExecContext(t.Context(), broken)
		require.NoError(t, err)

		rec := f.handOver(f.owner, sam)

		assert.Equal(t, http.StatusInternalServerError, rec.Code, "%s: %s", broken, rec.Body)
		assert.Equal(t, before, f.roles(), broken)
		assert.Equal(t, f.role("project-admin"), f.projectRole(f.ownerID()), broken)
		_, err = db.ExecContext(t.Context(), `DROP FUNCTION broken() CASCADE`)
		require.NoError(t, err)
	}
	assert.Equal(t, http.StatusOK, f.handOver(f.owner, sam).Code, "nothing of the failed changes is left")
}

// Of hand-overs at the same time, one is made. The workspace has one owner and
// one editor after it.
func TestHandOver_AtTheSameTime(t *testing.T) {
	f := onTeam(t, 1)
	people := make([]string, 6)
	for i := range people {
		people[i] = f.person(string(rune('a'+i)), platauth.RoleMember)
	}
	codes := make([]int, len(people))
	var wg sync.WaitGroup
	for i, id := range people {
		wg.Go(func() { codes[i] = f.handOver(f.owner, id).Code })
	}
	wg.Wait()

	made := slices.Index(codes, http.StatusOK)
	require.GreaterOrEqual(t, made, 0, "%v", codes)
	want := map[string]platauth.Role{f.ownerID(): platauth.RoleMember}
	for i, id := range people {
		want[id] = platauth.RoleMember
		if i == made {
			want[id] = platauth.RoleOwner
			continue
		}
		assert.Equal(t, http.StatusForbidden, codes[i])
	}
	assert.Equal(t, want, f.roles())
	assert.Len(t, f.editorNames(), 1)
}

// A member who leaves while they become the owner either stays as the owner, or
// is gone and the workspace keeps the one it had.
func TestHandOver_WhileTheMemberLeaves(t *testing.T) {
	f := onTeam(t, 1)
	ada := f.ownerID()
	for round := range 8 {
		sam := f.person(fmt.Sprintf("sam-%d", round), platauth.RoleMember)
		var handed, removed int
		var wg sync.WaitGroup
		wg.Go(func() { handed = f.handOver(f.owner, sam).Code })
		wg.Go(func() {
			err := f.srv.AuthStore.RemoveMember(t.Context(), f.ws, sam, platauth.WorkspaceRoles)
			if err == nil {
				removed = 1
			}
		})
		wg.Wait()
		if removed == 1 {
			assert.Equal(t, http.StatusNotFound, handed)
			require.Equal(t, map[string]platauth.Role{ada: platauth.RoleOwner}, f.roles())
		} else {
			assert.Equal(t, http.StatusOK, handed)
			require.Equal(t, map[string]platauth.Role{ada: platauth.RoleMember, sam: platauth.RoleOwner}, f.roles())
			require.Equal(t, http.StatusOK, f.handOver(f.signIn(sam), ada).Code)
			require.NoError(t, f.srv.AuthStore.RemoveMember(t.Context(), f.ws, sam, platauth.WorkspaceRoles))
		}
	}
}
