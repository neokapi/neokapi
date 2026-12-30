package removal

import "slices"

// A table holds rows of a workspace that no foreign key deletes. The rest of the
// schema is deleted with these: with the workspace itself when it is closed
// (auth.DeleteWorkspace), with its projects, or with a row of one of these.
//
// tables has every one of them, and TestEveryTableIsAccountedFor fails for a
// table that is in neither list below and that no foreign key reaches.
type table struct {
	name string
	// where is the condition for the rows of the workspace, with the values of
	// bind in braces.
	where string
}

const (
	// byID finds the rows in a table that has the id of the workspace.
	byID = `workspace_id = {id}`
	// byKey finds them in a table that has its key (package storekey). The rows of
	// some of these have the id instead.
	byKey = `workspace_id = ANY({keys})`
	// byQuotaKey is byKey for the tables of the AI limit, whose column with the
	// key has the name of an address.
	byQuotaKey = `workspace_slug = ANY({keys})`
	// byAddress finds the jobs that have an address of the workspace and no id. Any
	// other job with the address can be of another workspace that had it.
	byAddress = `(workspace_id = '' AND ` + hadAddress + `workspace_slug))`
	// hadAddress is true for a row that was written while the workspace had the
	// address that follows.
	hadAddress = `EXISTS (SELECT 1 FROM jsonb_to_recordset({addresses}::jsonb) AS had(slug text, since timestamptz, until timestamptz)` +
		` WHERE created_at BETWEEN had.since AND had.until AND had.slug = `
	ofProject = `project_id = ANY({projects})`
	ofJob     = byID + ` OR ` + byAddress + ` OR ` + ofProject
	// The graph has them in the properties of a row, where an index finds them.
	inGraph = `properties @> jsonb_build_object('workspace', {id}::text)` +
		` OR properties @> ANY(ARRAY(SELECT jsonb_build_object('project_id', p) FROM unnest({projects}::text[]) p))`
)

// tables are in the order they are deleted in: a table whose rows are found
// through another one comes before it.
var tables = []table{
	// Work that is waiting goes first, so that none of it starts now.
	{"push_applies", `job_id IN (SELECT id FROM translation_jobs WHERE ` + ofJob + `)`},
	{"translation_jobs", ofJob},
	{"extraction_jobs", ofJob},
	{"context_scan_jobs", byID + ` OR ` + byAddress},
	{"pending_pushes", ofProject},
	{"pending_recipe_changes", byID + ` OR ` + ofProject},
	{"automation_logs", `run_id IN (SELECT id FROM automation_runs WHERE ` + ofProject + `)`},
	{"automation_history", ofProject},

	// What connects it to other services. The secrets of a connection and the
	// keys of an AI provider are in these rows.
	{"connector_configs", byID},
	{"connector_deliveries", byID},
	{"forge_installations", byID},
	{"provider_configs", byID},

	// Terms, content memory and voice.
	{"tb_concepts", byKey},
	{"tb_imports", byKey},
	{"tb_revision", byKey},
	{"tm_entries", byKey},
	{"tm_import_sessions", byKey},
	{"memory_entry_decisions", byKey},
	{"voice_corrections", byID},
	{"voice_profile_renames", byID},
	{"voice_profile_tags", byID},
	{"voice_profile_versions", byID},
	{"voice_profiles", byID},
	{"voice_profiles_legacy", byID},
	{"voice_rule_decisions", byID},
	{"voice_scores", ofProject},
	{"kg_changeset_ops", byID},
	{"kg_changeset_reviews", byID},
	{"kg_changesets", byID},
	{"kg_comments", byID},
	{"kg_concept_revisions", byID},
	{"kg_markets", byID},
	{"kg_observations", byID},
	{"kg_pilots", byID},
	{"channel_alias_proposals", byID + ` OR ` + ofProject},
	{"graph_edges", inGraph},
	{"graph_nodes", inGraph},

	// The content of the projects that has no foreign key to them.
	{"block_asset_refs", ofProject},
	{"block_conflicts", ofProject},
	{"block_history", ofProject},
	{"change_log", ofProject},
	{"change_log_archive", ofProject},
	{"dnt_entries", ofProject},
	{"extraction_scanned_blocks", ofProject},
	{"model_sweep_results", ofProject},
	{"proposed_source_changes", byID + ` OR ` + ofProject},
	{"pushed_blocks", ofProject},
	{"unclaimed_projects", ofProject},
	{"unit_decisions", ofProject},

	// What people did and were told.
	{"activity_rollup_events", `activity_id IN (SELECT id FROM activities WHERE ` + byKey + ` OR ` + ofProject + `)`},
	{"activities", byKey + ` OR ` + ofProject},
	{"activity_state", byID},
	{"tasks", byID + ` OR ` + ofProject},
	{"workspace_notes", byID},
	{"notifications", ofProject + ` OR (project_id = '' AND ` + hadAddress + `split_part(link_url, '/', 2)))`},
	{"notification_preferences", byKey},
	{"digest_settings", byKey},
	{"digest_state", byKey},
	{"agent_config", byID},
	{"agent_conversations", byID},
	{"project_members", byID + ` OR ` + ofProject},

	// Usage and billing. The invoices are at Stripe.
	{"agent_usage", byID},
	{"ai_quota_reservations", byQuotaKey},
	{"ai_quotas", byID + ` OR ` + byQuotaKey},
	{"ai_usage", byID + ` OR ` + byQuotaKey},
	{"runner_usage", byID},
	{"feature_overrides", byID},
	{"billing_events", byID},
	{"billing_notices", byID},
	{"billing_purchases", byID},
	{"billing_refunds", byID},
	{"billing_start_requests", byID},
	{"credit_reservations", byID},
	{"credit_ledger", byID},
	{"credit_allocations", byID},
	{"subscriptions", byID},

	// The audit log is last, because every step above can still be written to it.
	{"audit_outbox", byID + ` OR ` + ofProject},
	{auditLog, byID + ` OR ` + ofProject + ` OR chain_key = {id} OR chain_key = ANY({projects})`},
}

// auditLog has a trigger that rejects every deletion without a setting of its own
// (deleteBatch).
const auditLog = "audit_log"

// kept are the tables that a deleted workspace leaves alone, each with the reason.
var kept = map[string]string{
	"account_deletions":          "the record of the deletion of an account",
	"account_trials":             "a person has one trial, whatever becomes of its workspace",
	"ai_outage":                  "the state of the AI service",
	"ai_rate_leases":             "short-lived counters of an AI service",
	"ai_rate_limits":             "counters of an AI service or of a key, without content",
	"email_change_requests":      "belongs to a person",
	"event_claims":               "ids of events, removed by age",
	"leader_leases":              "which server does a periodic task",
	"notification_group_members": "ids of jobs, removed by age",
	"platform_config":            "settings of the server",
	"pr_impact_heads":            "a pull request and its last commit, without content",
	"processed_stripe_events":    "ids of events from Stripe",
	"project_deletions":          "the record of the deletion of a project, with ids and dates",
	"refresh_tokens":             "belongs to a person",
	"review_deck_sorter":         "which server does a one-time task",
	"user_forge_accounts":        "belongs to a person",
	"user_terms":                 "belongs to a person",
	"user_usage_data":            "belongs to a person",
	"trial_cards":                "a card gives the credits of a trial once, and its hash is removed by age",
	"users":                      "belongs to a person",
	"workspace_deletions":        "the record of the deletion, with ids and dates",
}

// Tables are the names of the tables that a deletion empties, in order.
func Tables() []string {
	names := make([]string, len(tables))
	for i, t := range tables {
		names[i] = t.name
	}
	return slices.Clip(names)
}
