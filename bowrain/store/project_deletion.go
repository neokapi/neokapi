package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"

	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/contextgraph"
)

// A project's rows in most tables of the content store are deleted by a foreign key.
// The other stores of the server have rows of a project too, in tables of the same
// database without a foreign key to it. ProjectTables has every one of them.

// projectTable is a table with rows of a project, and the condition that finds them. $1
// is the id of the project.
type projectTable struct{ name, where string }

const (
	ofProject = `project_id = $1`
	// inProjectGraph finds the rows by an index on their properties. The context graph has
	// the project under a property of its own.
	inProjectGraph = `(properties @> jsonb_build_object('project_id', $1::text)` +
		` OR properties @> jsonb_build_object('` + contextgraph.PropProject + `', $1::text))`
	// workOfProject leaves the pushes that did not finish. The row of such a push is the
	// only record of the files that it uploaded, and the deletion of the workspace finds
	// them there (removal.Remover).
	workOfProject = ofProject + ` AND NOT (item_name = '` + SyncPushItemName + `' AND model <> '' AND status <> 'completed')`
)

// SyncPushItemName is the item name of the job of a push (jobs.SyncPushItemName).
const SyncPushItemName = "__sync_push__"

// projectTables are in the order they are emptied in: a table whose rows are found
// through another one comes before it.
var projectTables = []projectTable{
	// Work that is waiting goes first, so that none of it starts now.
	{"push_applies", `job_id IN (SELECT id FROM translation_jobs WHERE ` + workOfProject + `)`},
	{"translation_jobs", workOfProject},
	{"extraction_jobs", ofProject},
	{"extraction_scanned_blocks", ofProject},
	{"model_sweep_results", ofProject},
	{"pending_pushes", ofProject},
	{"pending_recipe_changes", ofProject},
	{"automation_history", ofProject},

	{"channel_alias_proposals", ofProject},
	{"dnt_entries", ofProject},
	{"kg_pilots", ofProject},
	{"voice_scores", ofProject},
	{"graph_edges", inProjectGraph},
	{"graph_nodes", inProjectGraph},
	{"change_log_archive", ofProject},

	// What people did, were told and may do.
	{"activity_rollup_events", `activity_id IN (SELECT id FROM activities WHERE ` + ofProject + `)`},
	{"activities", ofProject},
	{"agent_conversations", ofProject},
	{"notifications", ofProject},
	{"tasks", ofProject},
	{"deny_rules", ofProject},
	{"group_role_bindings", ofProject},
	{"project_members", ofProject},
}

// automationLogs are found through the runs, which go with the project.
var automationLogs = projectTable{"automation_logs", `run_id IN (SELECT id FROM automation_runs WHERE ` + ofProject + `)`}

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
	"unclaimed_projects":     "the claim record, which the purge of unclaimed projects deletes last",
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

// deleteProjectRows deletes the rows of a deleted project that no foreign key reaches.
func deleteProjectRows(ctx context.Context, tx *sql.Tx, id string) error {
	for _, name := range storeutil.ProjectScopedTablesWithoutCascade() {
		if err := (projectTable{name, ofProject}).empty(ctx, tx, id); err != nil {
			return err
		}
	}
	for _, t := range projectTables {
		if err := t.empty(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// empty deletes the rows of the project from the table. A database can be without a
// table that another store creates.
func (t projectTable) empty(ctx context.Context, tx *sql.Tx, id string) error {
	var there bool
	err := tx.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, t.name).Scan(&there)
	if err == nil && there {
		//nolint:gosec // name and where are constants of this file, never input
		_, err = tx.ExecContext(ctx, `DELETE FROM `+t.name+` WHERE `+t.where, id)
	}
	if err != nil {
		return fmt.Errorf("delete %s of project %s: %w", t.name, id, err)
	}
	return nil
}
