package removal

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextgraph"
)

// A new table with rows of a project is a decision: a foreign key or the deletion of
// the project empties it, or its rows stay with the reason.
func TestEveryTableOfAProjectIsAccountedFor(t *testing.T) {
	s := readSchema(t)
	emptied, kept := store.ProjectTables()
	gone := s.deletedBy("projects")
	for _, name := range slices.Sorted(maps.Keys(s.columns)) {
		if !slices.Contains(s.columns[name], "project_id") {
			continue
		}
		reason, stays := kept[name]
		listed := slices.Contains(emptied, name)
		switch {
		case stays:
			assert.NotEmpty(t, reason, name)
			assert.False(t, listed || gone[name], "%s is emptied, and its rows stay too", name)
		case !gone[name]:
			assert.True(t, listed, "a deleted project leaves its rows in %s. Add the table to projectTables or to projectRowsKept in package store", name)
		}
	}
	for name := range kept {
		assert.Contains(t, s.columns, name)
	}
}

// A deleted project leaves only the rows that stay, and takes nothing of the rest of
// its workspace or of another one.
func TestADeletedProject(t *testing.T) {
	w := newWorld(t)
	content, err := store.NewPostgresStoreFromDB(w.db)
	require.NoError(t, err)
	files := map[string][]string{}
	for _, id := range []string{goneID, staysID} {
		of := w.tenant(t, id)
		files[id] = w.everything(t, of)
		w.row(t, "deny_rules", map[string]any{"workspace_id": of.id, "project_id": of.project})
		w.row(t, "groups", map[string]any{"id": "group-" + of.id, "workspace_id": of.id})
		w.row(t, "group_role_bindings", map[string]any{"workspace_id": of.id, "project_id": of.project, "group_id": "group-" + of.id})
		w.contextGraph(t, of)
	}
	before := w.contents(t)
	require.NoError(t, content.DeleteProject(t.Context(), goneProject))
	after := w.contents(t)

	emptied, kept := store.ProjectTables()
	for name, rows := range after {
		if name == "project_deletions" {
			require.Len(t, rows, 1, "the record of the deletion")
			continue
		}
		if _, stays := kept[name]; stays {
			assert.Equal(t, before[name], rows, name)
			continue
		}
		for _, row := range rows {
			if name == "translation_jobs" && strings.Contains(row, jobs.SyncPushItemName) {
				continue
			}
			assert.NotContains(t, row, `"`+goneProject+`"`, "%s has a row of the deleted project", name)
		}
	}
	// These rows have the id of one of the project's rows, and not the project itself.
	through := []string{"push_applies", "automation_logs", "activity_rollup_events"}
	for _, name := range through {
		assert.NotEmpty(t, after[name], name)
		for _, row := range after[name] {
			assert.NotContains(t, row, "-"+goneID, "%s has a row of the deleted project", name)
		}
	}
	// An edge goes with its node.
	through = append(through, "graph_edges")
	deleted := less(before, after)
	for name, rows := range deleted {
		for _, row := range rows {
			its := strings.Contains(row, goneProject) || slices.Contains(through, name) && strings.Contains(row, "-"+goneID)
			assert.True(t, its, "%s lost a row that is not the project's: %s", name, row)
		}
	}
	for _, name := range emptied {
		// The content store's own test writes the rows of these.
		if len(before[name]) > 0 {
			assert.NotEmpty(t, deleted[name], "%s has a row in this test, and none was deleted", name)
		}
	}
	delete(after, "project_deletions")
	assert.Empty(t, less(after, before))
	assert.True(t, slices.ContainsFunc(after["projects"], func(row string) bool { return strings.Contains(row, staysProject) }))

	// The files of a push that did not finish are only in its row.
	const push = `SELECT count(*) FROM translation_jobs WHERE project_id = $1 AND item_name = $2`
	assert.Equal(t, 1, w.count(t, push, goneProject, jobs.SyncPushItemName))
	part, manifest := files[goneID][2], files[goneID][3]
	assert.True(t, w.has(t, part) && w.has(t, manifest))
	w.remover.Sweep(t.Context())
	assert.False(t, w.has(t, part) || w.has(t, manifest))
	assert.Zero(t, w.count(t, push, goneProject, jobs.SyncPushItemName))
}

// contextGraph writes a collection of the project and the coordinate that it is governed
// by, which the workspace has for all of its projects.
func (w *world) contextGraph(t *testing.T, of tenant) {
	t.Helper()
	scope := contextgraph.Scope{Workspace: of.id, Project: of.project, Stream: "main"}
	properties := func(s contextgraph.Scope) string {
		text, err := json.Marshal(s.Properties())
		require.NoError(t, err)
		return string(text)
	}
	collection := contextgraph.NodeID{Label: contextgraph.NodeCollection, Scope: scope, Local: "default"}.String()
	coordinate := contextgraph.NodeID{Label: contextgraph.NodeCoordinate, Scope: scope.WorkspaceScope()}.String()
	w.row(t, "graph_nodes", map[string]any{"id": collection, "properties": properties(scope)})
	w.row(t, "graph_nodes", map[string]any{"id": coordinate, "properties": properties(scope.WorkspaceScope())})
	w.row(t, "graph_edges", map[string]any{"source": collection, "target": coordinate, "properties": properties(scope)})
}

// A push that finished has no files any more, and its row goes with the project.
func TestADeletedProject_PushThatFinished(t *testing.T) {
	w := newWorld(t)
	content, err := store.NewPostgresStoreFromDB(w.db)
	require.NoError(t, err)
	of := w.tenant(t, goneID)
	for _, status := range []jobs.JobStatus{jobs.StatusCompleted, jobs.StatusFailed} {
		w.row(t, "translation_jobs", map[string]any{
			"id": "push-" + string(status), "workspace_id": of.id, "project_id": of.project,
			"item_name": jobs.SyncPushItemName, "model": "a-manifest", "status": string(status),
		})
	}
	require.NoError(t, content.DeleteProject(t.Context(), goneProject))
	assert.Equal(t, "push-failed", w.text(t, `SELECT string_agg(id, ' ') FROM translation_jobs`))
}

// A project that a workspace has is not an unclaimed one, and keeps its rows.
func TestAClaimedProjectKeepsItsRows(t *testing.T) {
	w := newWorld(t)
	content, err := store.NewPostgresStoreFromDB(w.db)
	require.NoError(t, err)
	w.fill(t, w.tenant(t, goneID))
	before := w.contents(t)
	deleted, err := content.DeleteUnclaimedProject(t.Context(), goneProject)
	require.NoError(t, err)
	assert.False(t, deleted)
	assert.Equal(t, before, w.contents(t))
}
