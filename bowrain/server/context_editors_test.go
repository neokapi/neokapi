package server

import (
	"testing"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// editorsFixture stands up a workspace with one project and the four kinds of
// member that matter: an editor of one brand, an editor of another, a reviewer
// of one brand, who is no editor, and an editor of everything.
func editorsFixture(t *testing.T) (srv *Server, wsID string, acme, other, reviewer, everywhere string) {
	t.Helper()
	srv, _, wsID = newWorkflowTestServer(t)
	projID := createWorkflowProject(t, srv, wsID, map[string]string{})

	acme = addProjectMemberAt(t, srv, wsID, projID, "editor", nil,
		platauth.CoordinateFilter{"brand": "acme"})
	other = addProjectMemberAt(t, srv, wsID, projID, "project-admin", nil,
		platauth.CoordinateFilter{"brand": "other"})
	reviewer = addProjectMemberAt(t, srv, wsID, projID, "reviewer", nil,
		platauth.CoordinateFilter{"brand": "acme"})
	everywhere = addProjectMember(t, srv, wsID, projID, "project-admin", nil)
	return srv, wsID, acme, other, reviewer, everywhere
}

func editorIDs(list []ContextProfileEditor) []string {
	out := make([]string, 0, len(list))
	for _, c := range list {
		out = append(out, c.UserID)
	}
	return out
}

func TestAttachEditors(t *testing.T) {
	srv, wsID, acme, other, reviewer, everywhere := editorsFixture(t)
	ctx := t.Context()

	projects, err := srv.Services.Project.ListWorkspaceProjects(ctx, wsID)
	require.NoError(t, err)

	profiles := []ContextProfile{
		{Slug: defaultProfileSlug, IsDefault: true},
		{Slug: "brand~acme", Declared: true, Coordinates: map[string]string{"brand": "acme"}},
		{Slug: "brand~acme.channel~support", Declared: true,
			Coordinates: map[string]string{"brand": "acme", "channel": "support"}},
		{Slug: "brand~third", Declared: true, Coordinates: map[string]string{"brand": "third"}},
		{Slug: "voice~v-unbound"}, // a voice bound to no point
	}
	srv.attachEditors(ctx, wsID, projects, profiles)

	t.Run("a point with an editor of its own is covered", func(t *testing.T) {
		c := profiles[1].Editors
		require.NotNil(t, c)
		assert.True(t, c.Covered)
		assert.Equal(t, []string{acme}, editorIDs(c.Own))
	})

	t.Run("an editor of a part reaches every point inside it", func(t *testing.T) {
		c := profiles[2].Editors
		require.NotNil(t, c)
		assert.True(t, c.Covered)
		assert.Equal(t, []string{acme}, editorIDs(c.Own),
			"brand=acme reaches acme/support, and brand=other does not")
	})

	t.Run("a point without an editor of its own is uncovered", func(t *testing.T) {
		c := profiles[3].Editors
		require.NotNil(t, c)
		assert.False(t, c.Covered)
		assert.Empty(t, c.Own)
		assert.NotEmpty(t, c.Everywhere, "somebody can still decide at an uncovered point")
	})

	t.Run("the default point is a real place that can be uncovered", func(t *testing.T) {
		// Content that declared no coordinates sits here, outside the reach of
		// an editor of acme.
		c := profiles[0].Editors
		require.NotNil(t, c)
		assert.False(t, c.Covered)
		assert.NotContains(t, editorIDs(c.Own), acme)
		assert.NotContains(t, editorIDs(c.Own), other)
	})

	t.Run("an editor of everything never makes a point covered", func(t *testing.T) {
		// The report shows which content has nobody who knows it.
		for _, i := range []int{0, 1, 3} {
			assert.Contains(t, editorIDs(profiles[i].Editors.Everywhere), everywhere)
			assert.NotContains(t, editorIDs(profiles[i].Editors.Own), everywhere)
		}
	})

	t.Run("a reviewer of a part is no editor", func(t *testing.T) {
		// A reviewer works by the rules and does not change them.
		c := profiles[1].Editors
		assert.NotContains(t, editorIDs(c.Own), reviewer)
		assert.NotContains(t, editorIDs(c.Everywhere), reviewer)
	})

	t.Run("a voice bound to no point has no editors", func(t *testing.T) {
		assert.Nil(t, profiles[4].Editors, "an unbound voice is not a place and cannot be uncovered")
	})
}

func TestAttachEditorsIgnoresOtherWorkspaces(t *testing.T) {
	srv, wsID, acme, _, _, _ := editorsFixture(t)
	ctx := t.Context()

	projects, err := srv.Services.Project.ListWorkspaceProjects(ctx, wsID)
	require.NoError(t, err)

	profiles := []ContextProfile{
		{Slug: "brand~acme", Declared: true, Coordinates: map[string]string{"brand": "acme"}},
	}
	srv.attachEditors(ctx, "some-other-workspace", projects, profiles)

	require.NotNil(t, profiles[0].Editors)
	assert.False(t, profiles[0].Editors.Covered)
	assert.NotContains(t, editorIDs(profiles[0].Editors.Own), acme)

	// And the workspace that does own it still reads as covered.
	profiles[0].Editors = nil
	srv.attachEditors(ctx, wsID, projects, profiles)
	require.NotNil(t, profiles[0].Editors)
	assert.True(t, profiles[0].Editors.Covered)
}
