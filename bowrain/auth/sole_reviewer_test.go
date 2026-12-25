package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// unreadableOverrides is an auth store whose role overrides cannot be read.
type unreadableOverrides struct{ *PostgresAuthStore }

func (unreadableOverrides) GetWorkspaceRoleOverride(context.Context, string, platauth.Role) (platauth.Permission, bool, error) {
	return 0, false, errors.New("read role override: connection reset by peer")
}

// The owner is the workspace's only reviewer when no other member's role holds
// review permission. When another member's permissions cannot be read, the
// owner is not taken for the only reviewer, so their self-review does not
// decide.
func TestSoleReviewer(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	ws := &platauth.Workspace{ID: "ws-solo", Name: "Solo", Slug: "solo"}
	require.NoError(t, s.CreateWorkspace(ctx, ws))
	for _, u := range []*platauth.User{
		{ID: "u-owner", Email: "owner@example.com", Name: "Owner"},
		{ID: "u-viewer", Email: "viewer@example.com", Name: "Viewer"},
		{ID: "u-admin", Email: "admin@example.com", Name: "Admin"},
	} {
		require.NoError(t, s.CreateUser(ctx, u))
	}
	require.NoError(t, s.AddMember(ctx, ws.ID, "u-owner", platauth.RoleOwner))
	require.NoError(t, s.AddMember(ctx, ws.ID, "u-viewer", platauth.RoleViewer))

	assert.True(t, SoleReviewer(ctx, s, ws.ID, "u-owner", platauth.PermReview), "a viewer does not review")
	assert.False(t, SoleReviewer(ctx, s, ws.ID, "u-viewer", platauth.PermReview), "only an owner is a sole reviewer")
	assert.False(t, SoleReviewer(ctx, unreadableOverrides{s}, ws.ID, "u-owner", platauth.PermReview),
		"a member whose permissions cannot be read may be a reviewer")

	require.NoError(t, s.AddMember(ctx, ws.ID, "u-admin", platauth.RoleAdmin))
	assert.False(t, SoleReviewer(ctx, s, ws.ID, "u-owner", platauth.PermReview), "an admin reviews")
	others, owns := OtherReviewers(ctx, s, ws.ID, "u-owner", platauth.PermReview)
	assert.True(t, owns)
	assert.Equal(t, []string{"u-admin"}, others)
	_, owns = OtherReviewers(ctx, s, ws.ID, "u-admin", platauth.PermReview)
	assert.False(t, owns)
	others, _ = OtherReviewers(ctx, unreadableOverrides{s}, ws.ID, "u-owner", platauth.PermReview)
	assert.ElementsMatch(t, []string{"u-admin", "u-viewer"}, others, "one whose permissions cannot be read counts as a reviewer")
}
