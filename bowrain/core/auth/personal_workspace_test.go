package auth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPersonalWorkspace(t *testing.T) {
	made := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	workspace := func(slug string, typ WorkspaceType, role Role, joined time.Duration) *Workspace {
		return &Workspace{Slug: slug, Type: typ, Role: role, CreatedAt: made, JoinedAt: made.Add(joined)}
	}
	own := workspace("ola", WorkspaceTypePersonal, RoleOwner, time.Millisecond)
	inherited := workspace("kari", WorkspaceTypePersonal, RoleOwner, 40*24*time.Hour)
	coOwned := workspace("kari", WorkspaceTypePersonal, RoleOwner, 40*24*time.Hour)
	coOwned.EarlierOwner = true

	tests := []struct {
		name       string
		workspaces []*Workspace
		want       string
	}{
		{"none", nil, ""},
		{"a team they own", []*Workspace{workspace("team", WorkspaceTypeTeam, RoleOwner, 0)}, ""},
		{"a member of somebody else's", []*Workspace{workspace("kari", WorkspaceTypePersonal, RoleAdmin, 0)}, ""},
		{"their own", []*Workspace{own}, "ola"},
		{"their own, and an owner of somebody else's", []*Workspace{coOwned, own}, "ola"},
		{"in either order", []*Workspace{own, coOwned}, "ola"},
		{"an owner of somebody else's only", []*Workspace{coOwned}, ""},
		{"one whose maker has left", []*Workspace{inherited}, "kari"},
		{"their own, and one whose maker has left", []*Workspace{inherited, own}, "ola"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PersonalWorkspace(tt.workspaces)
			if tt.want == "" {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tt.want, got.Slug)
		})
	}
}
