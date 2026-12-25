package server

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// A role override that cannot be read grants nothing: the owner's self-review
// is withheld and a summons reaches no member of that role.
func TestRoleOverrideReadFailure_GrantsNothing(t *testing.T) {
	pw := newPolicyWorkspace(t)
	ctx := t.Context()
	srv := pw.srv
	readable := srv.AuthStore

	// A workspace where only its owner can review under the role defaults.
	require.NoError(t, readable.CreateWorkspace(ctx, &platauth.Workspace{
		ID: "solo-ws", Name: "Solo", Slug: "solo", Type: platauth.WorkspaceTypeTeam,
	}))
	require.NoError(t, readable.AddMember(ctx, "solo-ws", pw.ownerID, platauth.RoleOwner))
	require.NoError(t, readable.AddMember(ctx, "solo-ws", "user-member", platauth.RoleViewer))

	t.Run("readable overrides", func(t *testing.T) {
		alone, _ := srv.soloReview(ctx, "solo-ws", pw.ownerID, nil)
		assert.True(t, alone)
		assert.ElementsMatch(t, []string{pw.ownerID, "user-admin"}, srv.changeSetReviewers(ctx, pw.wsID, nil))
	})

	srv.AuthStore = overrideUnreadable{AuthStore: readable}
	t.Cleanup(func() { srv.AuthStore = readable })

	t.Run("the owner's self-review is withheld", func(t *testing.T) {
		alone, _ := srv.soloReview(ctx, "solo-ws", pw.ownerID, nil)
		assert.False(t, alone)
	})
	t.Run("a summons reaches no one", func(t *testing.T) {
		assert.Empty(t, srv.changeSetReviewers(ctx, pw.wsID, nil))
	})
}

// projectMembershipUnreadable is an auth store whose project permission reads
// fail with an error other than "not found".
type projectMembershipUnreadable struct {
	auth.AuthStore
}

func (projectMembershipUnreadable) ResolveProjectPermissions(context.Context, string, string) (*platauth.ResolvedPermission, error) {
	return nil, errors.New("project permission read failed")
}

// A project membership that cannot be read grants nothing: the source summons
// reaches no one rather than falling back to the workspace role.
func TestProjectMembershipReadFailure_SourceSummonsReachesNoOne(t *testing.T) {
	pw := newPolicyWorkspace(t)
	ctx := t.Context()
	srv := pw.srv
	proj := &platstore.Project{ID: "p-src", Name: "Src", WorkspaceID: pw.wsID, DefaultSourceLanguage: "en"}
	require.NoError(t, srv.ContentStore.CreateProject(ctx, proj))

	// No project membership: the workspace role stands in, and owner and
	// admin may edit source.
	assert.Equal(t, []string{pw.ownerID, "user-admin"}, srv.sourceOwners(ctx, proj))

	readable := srv.AuthStore
	srv.AuthStore = projectMembershipUnreadable{AuthStore: readable}
	t.Cleanup(func() { srv.AuthStore = readable })
	assert.Empty(t, srv.sourceOwners(ctx, proj))
}
