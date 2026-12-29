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
	ofWorkspace = `workspace_id = ANY({names})`
	bySlug      = `workspace_slug = ANY({names})`
	ofProject   = `project_id = ANY({projects})`
	ofJob       = ofWorkspace + ` OR ` + bySlug + ` OR ` + ofProject
	// The graph has them in the properties of a row, where an index finds them.
	inGraph = `properties @> ANY(ARRAY(SELECT jsonb_build_object('workspace', n) FROM unnest({names}::text[]) n))` +
		` OR properties @> ANY(ARRAY(SELECT jsonb_build_object('project_id', p) FROM unnest({projects}::text[]) p))`
)

// tables are in the order they are deleted in: a table whose rows are found
// through another one comes before it.
var tables = []table{
	// Work that is waiting goes first, so that none of it starts now.
	{"push_applies", `job_id IN (SELECT id FROM translation_jobs WHERE ` + ofJob + `)`},
	{"translation_jobs", ofJob},
	{"extraction_jobs", ofJob},
	{"context_scan_jobs", ofWorkspace + ` OR ` + bySlug},
	{"pending_pushes", ofProject},
	{"pending_recipe_changes", ofWorkspace + ` OR ` + ofProject},
	{"automation_logs", `run_id IN (SELECT id FROM automation_runs WHERE ` + ofProject + `)`},
	{"automation_history", ofProject},

	// What connects it to other services. The secrets of a connection and the
	// keys of an AI provider are in these rows.
	{"connector_configs", ofWorkspace},
	{"connector_deliveries", ofWorkspace},
	{"forge_installations", ofWorkspace},
	{"provider_configs", ofWorkspace + ` OR ` + bySlug},

	// Terms, content memory and voice.
	{"tb_concepts", ofWorkspace},
	{"tb_imports", ofWorkspace},
	{"tb_revision", ofWorkspace},
	{"tm_entries", ofWorkspace},
	{"tm_import_sessions", ofWorkspace},
	{"memory_entry_decisions", ofWorkspace},
	{"voice_corrections", ofWorkspace},
	{"voice_profile_renames", ofWorkspace},
	{"voice_profile_tags", ofWorkspace},
	{"voice_profile_versions", ofWorkspace},
	{"voice_profiles", ofWorkspace},
	{"voice_profiles_legacy", ofWorkspace},
	{"voice_rule_decisions", ofWorkspace},
	{"voice_scores", ofProject},
	{"kg_changeset_ops", ofWorkspace},
	{"kg_changeset_reviews", ofWorkspace},
	{"kg_changesets", ofWorkspace},
	{"kg_comments", ofWorkspace},
	{"kg_concept_revisions", ofWorkspace},
	{"kg_markets", ofWorkspace},
	{"kg_observations", ofWorkspace},
	{"kg_pilots", ofWorkspace},
	{"channel_alias_proposals", ofWorkspace + ` OR ` + ofProject},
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
	{"proposed_source_changes", ofWorkspace + ` OR ` + ofProject},
	{"pushed_blocks", ofProject},
	{"unclaimed_projects", ofProject},
	{"unit_decisions", ofProject},

	// What people did and were told.
	{"activity_rollup_events", `activity_id IN (SELECT id FROM activities WHERE ` + ofWorkspace + ` OR ` + ofProject + `)`},
	{"activities", ofWorkspace + ` OR ` + ofProject},
	{"activity_state", ofWorkspace},
	{"tasks", ofWorkspace + ` OR ` + ofProject},
	{"workspace_notes", ofWorkspace},
	{"notifications", ofProject + ` OR (project_id = '' AND created_at <= {closed} AND split_part(link_url, '/', 2) = ANY({addresses}))`},
	{"notification_preferences", ofWorkspace},
	{"digest_settings", ofWorkspace},
	{"digest_state", ofWorkspace},
	{"agent_config", ofWorkspace},
	{"agent_conversations", ofWorkspace},
	{"project_members", ofWorkspace + ` OR ` + ofProject},

	// Usage and billing. The invoices are at Stripe.
	{"agent_usage", ofWorkspace},
	{"ai_quota_reservations", bySlug},
	{"ai_quotas", ofWorkspace + ` OR ` + bySlug},
	{"ai_usage", ofWorkspace + ` OR ` + bySlug},
	{"runner_usage", ofWorkspace},
	{"feature_overrides", ofWorkspace},
	{"billing_events", ofWorkspace},
	{"billing_notices", ofWorkspace},
	{"credit_reservations", ofWorkspace},
	{"credit_ledger", ofWorkspace},
	{"credit_allocations", ofWorkspace},
	{"subscriptions", ofWorkspace},

	// The audit log is last, because every step above can still be written to it.
	{"audit_outbox", ofWorkspace + ` OR ` + ofProject},
	{auditLog, ofWorkspace + ` OR ` + ofProject + ` OR chain_key = ANY({names}) OR chain_key = ANY({projects})`},
}

// auditLog has a trigger that rejects every deletion without a setting of its own
// (deleteBatch).
const auditLog = "audit_log"

// kept are the tables that a deleted workspace leaves alone, each with the reason.
var kept = map[string]string{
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
	"refresh_tokens":             "belongs to a person",
	"review_deck_sorter":         "which server does a one-time task",
	"user_forge_accounts":        "belongs to a person",
	"user_usage_data":            "belongs to a person",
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
