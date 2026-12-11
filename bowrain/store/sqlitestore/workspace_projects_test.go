package sqlitestore

import (
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestListWorkspaceProjects proves the listing reads one workspace's active
// projects and nothing of another workspace's.
func TestListWorkspaceProjects(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()

	add := func(name, ws string) *platstore.Project {
		p := &platstore.Project{Name: name, WorkspaceID: ws, DefaultSourceLanguage: model.LocaleEnglish}
		require.NoError(t, s.CreateProject(ctx, p))
		return p
	}
	add("Beta", "ws-a")
	add("Alpha", "ws-a")
	add("Other", "ws-b")
	archived := add("Gone", "ws-a")
	require.NoError(t, s.ArchiveProject(ctx, archived.ID))

	names := func(ps []*platstore.Project) []string {
		out := make([]string, 0, len(ps))
		for _, p := range ps {
			out = append(out, p.Name)
		}
		return out
	}

	got, err := s.ListWorkspaceProjects(ctx, "ws-a")
	require.NoError(t, err)
	assert.Equal(t, []string{"Alpha", "Beta"}, names(got), "the workspace's active projects, by name")

	got, err = s.ListWorkspaceProjects(ctx, "ws-b")
	require.NoError(t, err)
	assert.Equal(t, []string{"Other"}, names(got))

	got, err = s.ListWorkspaceProjects(ctx, "ws-none")
	require.NoError(t, err)
	assert.Empty(t, got)
}
