package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	coreproj "github.com/neokapi/neokapi/core/project"
)

// racingContentStore answers the first read of one project id as absent and
// creates that project as it does, standing for a request that creates the
// project between another request's check and its own create.
type racingContentStore struct {
	store.ContentStore
	id    string
	raced atomic.Bool
}

func (r *racingContentStore) GetProject(ctx context.Context, id string) (*store.Project, error) {
	if id == r.id && r.raced.CompareAndSwap(false, true) {
		theirs := &store.Project{ID: id, Name: "Theirs", DefaultSourceLanguage: "en"}
		if err := r.ContentStore.CreateProject(ctx, theirs); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("project %s not found", id)
	}
	return r.ContentStore.GetProject(ctx, id)
}

// unclaimedRows counts the claim tokens the auth store holds for a project.
func unclaimedRows(t *testing.T, s *Server, projectID string) int {
	t.Helper()
	pg, ok := s.AuthStore.(*auth.PostgresAuthStore)
	require.True(t, ok, "the test server's auth store is %T", s.AuthStore)
	var n int
	require.NoError(t, pg.DB().QueryRowContext(t.Context(),
		`SELECT count(*) FROM unclaimed_projects WHERE project_id = $1`, projectID).Scan(&n))
	return n
}

// A project created under the requested id after the request checked for one
// refuses the anonymous create, and the request leaves no claim token behind:
// a claim token exists only for a project the request itself created.
func TestCreateAnonymousProject_ARacingCreateLeavesNoClaimToken(t *testing.T) {
	srv, _ := newTestServer(t)
	id := coreproj.NewID()
	srv.Services.Project = service.NewProjectService(&racingContentStore{ContentStore: srv.ContentStore, id: id})

	code, resp := postJSON(t, srv.GetEcho(), "", "/api/v1/projects/anonymous",
		fmt.Sprintf(`{"id":%q,"name":"Mine","default_source_language":"en"}`, id))
	assert.Equal(t, http.StatusConflict, code, "%v", resp)
	assert.Nil(t, resp["claim_token"])
	assert.Zero(t, unclaimedRows(t, srv, id), "no claim token is left for the project")

	p, err := srv.ContentStore.GetProject(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, "Theirs", p.Name, "the project that was created first is untouched")
}

// failingUnclaimedStore refuses every claim token insert.
type failingUnclaimedStore struct {
	auth.AuthStore
}

func (failingUnclaimedStore) CreateUnclaimedProject(context.Context, string, string, string, string, string, time.Time) error {
	return errors.New("unclaimed insert refused")
}

// When the claim token cannot be stored, the project the request created is
// removed again, so a failed anonymous create leaves nothing behind.
func TestCreateAnonymousProject_AFailedClaimTokenLeavesNoProject(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.Services.Auth = service.NewAuthService(failingUnclaimedStore{AuthStore: srv.AuthStore}, srv.Config.JWTSecret)
	id := coreproj.NewID()

	code, resp := postJSON(t, srv.GetEcho(), "", "/api/v1/projects/anonymous",
		fmt.Sprintf(`{"id":%q,"name":"Mine","default_source_language":"en"}`, id))
	assert.Equal(t, http.StatusInternalServerError, code, "%v", resp)
	_, err := srv.ContentStore.GetProject(t.Context(), id)
	require.Error(t, err, "the project the request created is removed")
	assert.Zero(t, unclaimedRows(t, srv, id))
}
