package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/contextgraph"
)

// A project's rows in most tables of the content store are deleted by a foreign key.
// The other stores of the server have rows of a project too, in tables of the same
// database without a foreign key to it. ProjectTables has every one of them.

// projectTable is a table with rows of a project, and the condition that finds them. $1
// is the id of the project.
type projectTable struct {
	name, where string
	// through is the other table that the condition reads, if there is one.
	through string
}

// foundThrough is a table whose rows have the id of a row in another table. ofIt finds
// the rows of the project there.
func foundThrough(name, column, through, ofIt string) projectTable {
	return projectTable{name, column + ` IN (SELECT id FROM ` + through + ` WHERE ` + ofIt + `)`, through}
}

const (
	ofProject = `project_id = $1`
	// inProjectGraph finds the rows by an index on their properties. The context graph has
	// the project under a property of its own.
	inProjectGraph = `(properties @> jsonb_build_object('project_id', $1::text)` +
		` OR properties @> jsonb_build_object('` + contextgraph.PropProject + `', $1::text))`
	// workOfProject leaves the pushes that did not finish. The row of such a push is the
	// only record of the files that it uploaded, and package removal deletes it after them.
	workOfProject = ofProject + ` AND NOT (item_name = '` + SyncPushItemName + `' AND model <> '' AND status <> 'completed')`
)

// SyncPushItemName is the item name of the job of a push (jobs.SyncPushItemName).
const SyncPushItemName = "__sync_push__"

// projectTables are in the order they are emptied in: a table whose rows are found
// through another one comes before it.
var projectTables = []projectTable{
	// Work that is waiting goes first, so that none of it starts now.
	foundThrough("push_applies", "job_id", "translation_jobs", workOfProject),
	{name: "translation_jobs", where: workOfProject},
	{name: "extraction_jobs", where: ofProject},
	{name: "extraction_scanned_blocks", where: ofProject},
	{name: "model_sweep_results", where: ofProject},
	{name: "pending_pushes", where: ofProject},
	{name: "pending_recipe_changes", where: ofProject},
	{name: "automation_history", where: ofProject},

	{name: "channel_alias_proposals", where: ofProject},
	{name: "dnt_entries", where: ofProject},
	{name: "kg_pilots", where: ofProject},
	{name: "voice_scores", where: ofProject},
	{name: "graph_edges", where: inProjectGraph},
	{name: "graph_nodes", where: inProjectGraph},
	{name: "change_log_archive", where: ofProject},

	// What people did, were told and may do.
	foundThrough("activity_rollup_events", "activity_id", "activities", ofProject),
	{name: "activities", where: ofProject},
	{name: "agent_conversations", where: ofProject},
	{name: "notifications", where: ofProject},
	{name: "tasks", where: ofProject},
	{name: "deny_rules", where: ofProject},
	{name: "group_role_bindings", where: ofProject},
	{name: "project_members", where: ofProject},
}

// automationLogs are found through the runs, which go with the project.
var automationLogs = foundThrough("automation_logs", "run_id", "automation_runs", ofProject)

const (
	sharedMemory = "the content memory is the workspace's"
	keptUsage    = "what the workspace used"
	keptRecord   = "the record of what happened in the workspace"
)

// projectRowsKept are the tables whose rows stay when their project is deleted, each
// with the reason.
var projectRowsKept = map[string]string{
	"tm_entries":             sharedMemory,
	"tm_entry_origins":       sharedMemory,
	"memory_entry_decisions": sharedMemory,
	"ai_usage":               keptUsage,
	"runner_usage":           keptUsage,
	"audit_log":              keptRecord,
	"audit_outbox":           keptRecord,
	"project_deletions":      "the record of the deletion, with ids and dates",
	"unclaimed_projects":     "the claim record, which the purge of unclaimed projects deletes",
}

// ProjectTables returns the tables that the deletion of a project empties besides those
// that a foreign key ties to it, and the tables whose rows stay, with the reasons.
func ProjectTables() (emptied []string, kept map[string]string) {
	emptied = append(storeutil.ProjectScopedTablesWithoutCascade(), automationLogs.name)
	for _, t := range projectTables {
		emptied = append(emptied, t.name)
	}
	return emptied, maps.Clone(projectRowsKept)
}

// stillGone is false for the id of a project that exists. kapi.yaml keeps the id of a
// deleted project, so a new one can have it.
const stillGone = `NOT EXISTS (SELECT 1 FROM projects WHERE projects.id = $1)`

// DeleteProjectRows deletes the rows of a deleted project that no foreign key reaches. It
// deletes nothing of a new project with the same id.
func DeleteProjectRows(ctx context.Context, tx *sql.Tx, id string) error {
	tables := projectTables
	for _, name := range storeutil.ProjectScopedTablesWithoutCascade() {
		tables = append(slices.Clip(tables), projectTable{name: name, where: ofProject})
	}
	for _, t := range tables {
		t.where = `(` + t.where + `) AND ` + stillGone
		if err := t.empty(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// recordDeletion writes which files the project has, for package removal: the rows with
// their keys go with the project. The locks come first, so a file that is stored at this
// moment is in the record, or its row is rejected.
func recordDeletion(ctx context.Context, tx *sql.Tx, id string) error {
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`SELECT FROM projects WHERE id = $1 FOR UPDATE`, []any{id}},
		{`SELECT FROM assets WHERE project_id = $1 FOR UPDATE`, []any{id}},
		{`SELECT FROM asset_variants v JOIN assets a ON a.id = v.asset_id WHERE a.project_id = $1 FOR UPDATE OF v`, []any{id}},
		{`INSERT INTO project_deletions AS d (project_id, workspace_id, requested_at, next_attempt_at, file_keys)
			SELECT p.id, p.workspace_id, $2, $2, ARRAY(
				SELECT blob_key FROM assets WHERE project_id = p.id AND blob_key <> ''
				UNION
				SELECT v.blob_key FROM asset_variants v JOIN assets a ON a.id = v.asset_id
				 WHERE a.project_id = p.id AND v.blob_key <> '')
			FROM projects p WHERE p.id = $1
			ON CONFLICT (project_id) DO UPDATE SET
				workspace_id = EXCLUDED.workspace_id, requested_at = EXCLUDED.requested_at, next_attempt_at = EXCLUDED.next_attempt_at,
				file_keys = d.file_keys || EXCLUDED.file_keys, emptied_at = NULL, finished_at = NULL, attempts = 0, last_error = ''`,
			[]any{id, time.Now().UTC()}},
	} {
		if _, err := tx.ExecContext(ctx, statement.query, statement.args...); err != nil {
			return fmt.Errorf("record the deletion of project %s: %w", id, err)
		}
	}
	return nil
}

// empty deletes the rows of the project from the table. A database can be without the
// tables of another store. Without the table that the rows are found through, none of
// them belongs to the project.
func (t projectTable) empty(ctx context.Context, tx *sql.Tx, id string) error {
	var there bool
	err := tx.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL AND ($2 = '' OR to_regclass($2) IS NOT NULL)`,
		t.name, t.through).Scan(&there)
	if err == nil && there {
		//nolint:gosec // name and where are constants of this file, never input
		_, err = tx.ExecContext(ctx, `DELETE FROM `+t.name+` WHERE `+t.where, id)
	}
	if err != nil {
		return fmt.Errorf("delete %s of project %s: %w", t.name, id, err)
	}
	return nil
}
