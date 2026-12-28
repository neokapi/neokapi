package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/analytics"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// setProjectWorkspace puts a project into a workspace, or into none.
func setProjectWorkspace(t *testing.T, cs store.ContentStore, projectID, workspaceID string) {
	t.Helper()
	_, _, err := cs.EditProject(t.Context(), projectID, func(p *store.Project) (bool, error) {
		p.WorkspaceID = workspaceID
		return true, nil
	})
	require.NoError(t, err)
}

// execSQL runs one statement on the test database.
func execSQL(t *testing.T, s *Server, statement string) {
	t.Helper()
	cs, ok := store.Capability[*bstore.PostgresStore](s.ContentStore)
	require.True(t, ok, "the test server's content store is %T", s.ContentStore)
	_, err := cs.SQLDB().ExecContext(t.Context(), statement)
	require.NoError(t, err, statement)
}

// hideTable takes a table away, so that everything that uses it fails, and
// returns what puts it back.
func hideTable(t *testing.T, s *Server, table string) (mend func()) {
	t.Helper()
	execSQL(t, s, "ALTER TABLE "+table+" RENAME TO "+table+"_hidden")
	return func() {
		t.Helper()
		execSQL(t, s, "ALTER TABLE "+table+"_hidden RENAME TO "+table)
	}
}

// personWithWorkspace signs in a person who has a personal workspace.
func personWithWorkspace(t *testing.T, s *Server, id string) (token, workspaceID string) {
	t.Helper()
	ctx := t.Context()
	user := &platauth.User{ID: id, Email: id + "@example.com", Name: id}
	require.NoError(t, s.AuthStore.CreateUser(ctx, user))
	ws := &platauth.Workspace{ID: "ws-" + id, Name: id, Slug: id, Type: platauth.WorkspaceTypePersonal}
	require.NoError(t, s.Services.Auth.CreateWorkspaceWithOwner(ctx, ws, id))
	token, err := platauth.GenerateToken(user, s.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	return token, ws.ID
}

// claimWith claims a project and returns the status and the answer.
func claimWith(t *testing.T, s *Server, token, claim string) (int, map[string]any) {
	t.Helper()
	return postJSON(t, s.GetEcho(), token, "/api/v1/projects/claim", `{"claim_token":"`+claim+`"}`)
}

// readWithClaim reads the state of a project's main stream with a claim token.
func readWithClaim(t *testing.T, s *Server, projectID, claim string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+projectID+"/sync/main/ref", nil)
	req.Header.Set("Authorization", "ClaimToken "+claim)
	rec := httptest.NewRecorder()
	s.GetEcho().ServeHTTP(rec, req)
	return rec
}

// claimEvents counts the claims reported to the analytics.
type claimEvents struct {
	mu sync.Mutex
	n  int
}

func (e *claimEvents) CaptureEvent(string, string, map[string]any) {}

func (e *claimEvents) CapturePersonEvent(_ context.Context, _, event string, _ map[string]any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if event == analytics.EventProjectClaimed {
		e.n++
	}
}

// A claim whose step fails says so with a 503, and the same token claims the
// project on a second attempt, whichever step it was. Once the project is in
// the workspace the token does nothing but finish that claim: it reads nothing,
// and another person who holds it is refused.
func TestClaimProject_AFailedClaimCanBeMadeAgain(t *testing.T) {
	hide := func(table string) func(*testing.T, *Server) func() {
		return func(t *testing.T, s *Server) func() { return hideTable(t, s, table) }
	}
	for _, tc := range []struct {
		name  string
		fail  func(*testing.T, *Server) (mend func())
		moved bool
	}{
		{name: "the token cannot be read", fail: hide("unclaimed_projects")},
		{name: "the workspaces cannot be read", fail: hide("workspaces")},
		{name: "the project cannot be moved", fail: hide("projects")},
		{name: "who claimed it cannot be recorded", fail: hide("context_claim_redeemers"), moved: true},
		{name: "the collection cannot be made", fail: hide("collections"), moved: true},
		{name: "the role templates cannot be read", fail: hide("role_templates"), moved: true},
		{name: "the token cannot be spent", moved: true, fail: func(t *testing.T, s *Server) func() {
			execSQL(t, s, `CREATE FUNCTION keep_token() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'not now'; END $$`)
			execSQL(t, s, `CREATE TRIGGER keep_token BEFORE DELETE ON unclaimed_projects FOR EACH ROW EXECUTE FUNCTION keep_token()`)
			return func() { execSQL(t, s, `DROP TRIGGER keep_token ON unclaimed_projects`) }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestServer(t)
			ada, adas := personWithWorkspace(t, s, "ada")
			ben, _ := personWithWorkspace(t, s, "ben")
			events := &claimEvents{}
			s.Services.SetEventTracker(events)
			pid, claim := anonymousProject(t, s, "")
			// A project made before every project got the default collection.
			execSQL(t, s, "DELETE FROM collections")

			mend := tc.fail(t, s)
			code, answer := claimWith(t, s, ada, claim)
			require.Equal(t, http.StatusServiceUnavailable, code, "%v", answer)
			assert.Equal(t, codeClaimFailed, answer["error"])
			assert.Contains(t, answer["message"], "try again")
			mend()

			assert.Equal(t, 1, unclaimedRows(t, s, pid), "the token is not spent")
			assert.Zero(t, events.n, "no claim is reported")
			p, err := s.ContentStore.GetProject(t.Context(), pid)
			require.NoError(t, err)
			if tc.moved {
				assert.Equal(t, adas, p.WorkspaceID)
				rec := readWithClaim(t, s, pid, claim)
				assert.Equal(t, http.StatusUnauthorized, rec.Code, "the token reads nothing: %s", rec.Body.String())
				code, answer = claimWith(t, s, ben, claim)
				assert.Equal(t, http.StatusConflict, code, "%v", answer)
				assert.Equal(t, codeClaimedByAnother, answer["error"])
			} else {
				assert.Empty(t, p.WorkspaceID)
				assert.NotEqual(t, http.StatusUnauthorized, readWithClaim(t, s, pid, claim).Code)
			}

			code, answer = claimWith(t, s, ada, claim)
			require.Equal(t, http.StatusOK, code, "%v", answer)
			assert.Equal(t, map[string]any{"project_id": pid, "workspace_slug": "ada"}, answer)
			p, err = s.ContentStore.GetProject(t.Context(), pid)
			require.NoError(t, err)
			assert.Equal(t, adas, p.WorkspaceID)
			assert.Zero(t, unclaimedRows(t, s, pid), "the token is spent")
			assert.Equal(t, 1, events.n)

			_, err = s.ContentStore.GetDefaultCollection(t.Context(), pid)
			require.NoError(t, err, "the project has its default collection")
			member, err := s.AuthStore.GetProjectMembership(t.Context(), pid, "ada")
			require.NoError(t, err, "who claimed the project is a member of it")
			role, err := s.AuthStore.GetRoleTemplate(t.Context(), adas, member.RoleID)
			require.NoError(t, err)
			assert.True(t, role.Permissions.Has(platauth.PermReview), "and may review in it")

			for who, token := range map[string]string{"ada": ada, "ben": ben} {
				code, answer = claimWith(t, s, token, claim)
				assert.Equal(t, http.StatusBadRequest, code, "%s: %v", who, answer)
				assert.Equal(t, "invalid claim token", answer["error"], who)
			}
		})
	}
}

// A project goes into the workspace of the person who claims it, also when they
// are a member of somebody else's personal workspace.
func TestClaimProject_IntoTheWorkspaceThePersonOwns(t *testing.T) {
	s, _ := newTestServer(t)
	_, adas := personWithWorkspace(t, s, "ada")
	ben, bens := personWithWorkspace(t, s, "ben")
	require.NoError(t, s.AuthStore.AddMember(t.Context(), adas, "ben", platauth.RoleAdmin))
	cyd := &platauth.User{ID: "cyd", Email: "cyd@example.com", Name: "Cyd"}
	require.NoError(t, s.AuthStore.CreateUser(t.Context(), cyd))
	require.NoError(t, s.AuthStore.AddMember(t.Context(), adas, "cyd", platauth.RoleAdmin))
	cyds, err := platauth.GenerateToken(cyd, s.Config.JWTSecret, time.Hour)
	require.NoError(t, err)
	pid, claim := anonymousProject(t, s, "")

	// Cyd has no workspace of their own.
	code, answer := claimWith(t, s, cyds, claim)
	assert.Equal(t, http.StatusBadRequest, code, "%v", answer)
	assert.Equal(t, "no personal workspace found", answer["error"])
	assert.Empty(t, s.personHandle(t.Context(), "cyd"))
	_, err = s.AuthStore.MarkUserOnboarded(t.Context(), "cyd", time.Now())
	require.NoError(t, err)
	needs, err := s.Services.Auth.NeedsOnboarding(t.Context(), "cyd")
	require.NoError(t, err)
	assert.True(t, needs, "and is offered one, whatever an earlier visit recorded")

	// Nor when they are an owner of Ada's beside her.
	require.NoError(t, s.AuthStore.UpdateRole(t.Context(), adas, "cyd", platauth.RoleOwner, platauth.WorkspaceRoles))
	code, answer = claimWith(t, s, cyds, claim)
	assert.Equal(t, http.StatusBadRequest, code, "%v", answer)
	assert.Equal(t, "no personal workspace found", answer["error"])
	assert.Empty(t, s.personHandle(t.Context(), "cyd"))
	require.NoError(t, s.AuthStore.RemoveMember(t.Context(), adas, "ada", platauth.WorkspaceRoles))
	assert.Equal(t, "ada", s.personHandle(t.Context(), "cyd"), "once Ada has left, it is Cyd's")

	code, answer = claimWith(t, s, ben, claim)
	require.Equal(t, http.StatusOK, code, "%v", answer)
	assert.Equal(t, "ben", answer["workspace_slug"])
	assert.Equal(t, "ben", s.personHandle(t.Context(), "ben"))
	p, err := s.ContentStore.GetProject(t.Context(), pid)
	require.NoError(t, err)
	assert.Equal(t, bens, p.WorkspaceID)
}

// Of two people who claim with one token at the same time, one gets the project
// and the other is refused.
func TestClaimProject_OnePersonGetsTheProject(t *testing.T) {
	s, _ := newTestServer(t)
	workspaces, tokens := map[string]string{}, map[string]string{}
	for _, who := range []string{"ada", "ben"} {
		tokens[who], workspaces[who] = personWithWorkspace(t, s, who)
	}
	pid, claim := anonymousProject(t, s, "")

	var mu sync.Mutex
	var wg sync.WaitGroup
	codes := map[string]int{}
	for who, token := range tokens {
		wg.Go(func() {
			code, _ := claimWith(t, s, token, claim)
			mu.Lock()
			defer mu.Unlock()
			codes[who] = code
		})
	}
	wg.Wait()

	p, err := s.ContentStore.GetProject(t.Context(), pid)
	require.NoError(t, err)
	for who, code := range codes {
		if workspaces[who] == p.WorkspaceID {
			assert.Equal(t, http.StatusOK, code, who)
			continue
		}
		assert.Contains(t, []int{http.StatusBadRequest, http.StatusConflict}, code, who)
	}
}

// A claim of a project that is deleted finds nothing to claim.
func TestClaimProject_ADeletedProjectIsNotClaimed(t *testing.T) {
	s, _ := newTestServer(t)
	ada, _ := personWithWorkspace(t, s, "ada")
	pid, claim := anonymousProject(t, s, "")
	require.NoError(t, s.ContentStore.DeleteProject(t.Context(), pid))

	assert.Equal(t, http.StatusUnauthorized, readWithClaim(t, s, pid, claim).Code)
	code, answer := claimWith(t, s, ada, claim)
	assert.Equal(t, http.StatusBadRequest, code, "%v", answer)
	assert.Equal(t, "invalid claim token", answer["error"])
}

// A claim token that cannot be read is not refused: a client that is told the
// token is wrong starts again and leaves its project behind.
func TestClaimToken_AnUnreadTokenAsksForAnotherTry(t *testing.T) {
	for _, table := range []string{"unclaimed_projects", "projects"} {
		t.Run(table, func(t *testing.T) {
			s, _ := newTestServer(t)
			pid, claim := anonymousProject(t, s, "")

			mend := hideTable(t, s, table)
			rec := readWithClaim(t, s, pid, claim)
			assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
			refused := apiclient.NewStatusError("sync", rec.Code, rec.Body.Bytes())
			assert.Equal(t, codeClaimLookupFailed, refused.Code)
			assert.False(t, refused.Permanent())
			mend()
			assert.NotEqual(t, http.StatusUnauthorized, readWithClaim(t, s, pid, claim).Code, "the token still works")
		})
	}
}

// A project made before anyone signs in gets the default collection of every
// project, so what its first push stores is in a collection.
func TestCreateAnonymousProject_HasTheDefaultCollection(t *testing.T) {
	s, _ := newTestServer(t)
	pid, _ := anonymousProject(t, s, "")
	c, err := s.ContentStore.GetDefaultCollection(t.Context(), pid)
	require.NoError(t, err)
	assert.Equal(t, "default", c.Name)
}
