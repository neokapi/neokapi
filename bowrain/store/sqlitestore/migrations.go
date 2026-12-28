package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// storeMigrations defines the SQLite content store schema. Mirrors
// bowrain/store/migrations.go (the Postgres schema) with the dialect
// differences translated (TIMESTAMPTZ → TEXT, JSONB → TEXT, BIGSERIAL →
// INTEGER PRIMARY KEY AUTOINCREMENT). Version 1 is the launch baseline;
// desktops carry long-lived local databases, so every schema change after it
// MUST be an incremental migration.
//
// RETIRED VERSION NUMBERS, never reused: 2 ("Live Preview", AD-023/AD-036)
// and 3 ("block occurrences", AD-036) ran on live databases before being
// folded into the v1 baseline. New migrations start at 4. Versions 28 to 34
// were issued by this store before it was rebuilt from a new baseline, so the
// list continues at 35. Version 37 was issued by #3074 and removed by #3076;
// it is spent too, and re-issued as 39.
var storeMigrations = []storage.Migration{
	{
		Version:     1,
		Description: "content store schema (baseline)",
		SQL: `
			-- Projects
			CREATE TABLE projects (
				id                      TEXT PRIMARY KEY,
				name                    TEXT NOT NULL,
				default_source_language TEXT NOT NULL DEFAULT '',
				target_languages        TEXT NOT NULL DEFAULT '',
				target_language_mode    TEXT NOT NULL DEFAULT 'defined',
				default_stream          TEXT NOT NULL DEFAULT '',
				dashboard_visibility    TEXT NOT NULL DEFAULT 'private',
				properties              TEXT NOT NULL DEFAULT '{}',
				workspace_id            TEXT NOT NULL DEFAULT '',
				converge_policy         TEXT NOT NULL DEFAULT 'on-push',
				archived                BOOLEAN NOT NULL DEFAULT FALSE,
				archived_at             TEXT,
				created_at              TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at              TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_projects_workspace ON projects(workspace_id);

			-- Streams
			CREATE TABLE streams (
				project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name        TEXT NOT NULL,
				parent      TEXT NOT NULL DEFAULT '',
				base_cursor INTEGER NOT NULL DEFAULT 0,
				archived    BOOLEAN NOT NULL DEFAULT FALSE,
				visibility  TEXT NOT NULL DEFAULT 'public',
				description TEXT NOT NULL DEFAULT '',
				locked      BOOLEAN NOT NULL DEFAULT FALSE,
				locked_by   TEXT NOT NULL DEFAULT '',
				locked_at   TEXT,
				created_at  TEXT NOT NULL DEFAULT (datetime('now')),
				created_by  TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (project_id, name)
			);

			CREATE TABLE stream_members (
				project_id TEXT NOT NULL,
				stream     TEXT NOT NULL,
				user_id    TEXT NOT NULL,
				added_at   TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, user_id),
				FOREIGN KEY (project_id, stream) REFERENCES streams(project_id, name) ON DELETE CASCADE
			);

			CREATE TABLE stream_tags (
				id         TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				stream     TEXT NOT NULL,
				name       TEXT NOT NULL,
				kind       TEXT NOT NULL DEFAULT 'custom',
				cursor     INTEGER NOT NULL DEFAULT 0,
				metadata   TEXT NOT NULL DEFAULT '{}',
				created_by TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL DEFAULT (datetime('now')),
				FOREIGN KEY (project_id, stream) REFERENCES streams(project_id, name) ON DELETE CASCADE
			);
			CREATE UNIQUE INDEX idx_stream_tags_unique ON stream_tags(project_id, stream, name);
			CREATE INDEX idx_stream_tags_stream ON stream_tags(project_id, stream);
			CREATE INDEX idx_stream_tags_project_kind ON stream_tags(project_id, kind);

			-- Collections
			CREATE TABLE collections (
				id               TEXT NOT NULL,
				project_id       TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name             TEXT NOT NULL,
				kind             TEXT NOT NULL DEFAULT 'uploaded',
				item_label       TEXT NOT NULL DEFAULT 'item',
				is_default       BOOLEAN NOT NULL DEFAULT FALSE,
				stream           TEXT NOT NULL DEFAULT '',
				connector_config TEXT NOT NULL DEFAULT '{}',
				created_at       TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at       TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, id)
			);
			CREATE INDEX idx_collections_project ON collections(project_id);
			CREATE UNIQUE INDEX idx_collections_default ON collections(project_id)
				WHERE is_default = TRUE;

			-- Items
			CREATE TABLE items (
				project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name          TEXT NOT NULL,
				id            TEXT NOT NULL DEFAULT '',
				stream        TEXT NOT NULL DEFAULT 'main',
				format        TEXT NOT NULL DEFAULT '',
				item_type     TEXT NOT NULL DEFAULT 'file',
				block_index   TEXT NOT NULL DEFAULT '{}',
				preview_html  TEXT NOT NULL DEFAULT '',
				properties    TEXT NOT NULL DEFAULT '{}',
				collection_id TEXT NOT NULL DEFAULT '',
				created_at    TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at    TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, name)
			);
			CREATE INDEX idx_items_project ON items(project_id);
			CREATE INDEX idx_items_project_stream ON items(project_id, stream);
			CREATE INDEX idx_items_collection ON items(project_id, collection_id);
			CREATE UNIQUE INDEX idx_items_id ON items(project_id, stream, id);

			-- Blocks hold source content + project metadata only.
			-- Targets and annotations live in their own kind-specific
			-- tables (#403/#405). Mirrors Postgres baseline.
			CREATE TABLE blocks (
				id           TEXT NOT NULL,
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				item_name    TEXT NOT NULL DEFAULT '',
				source_id    TEXT NOT NULL DEFAULT '',
				name         TEXT NOT NULL DEFAULT '',
				type         TEXT NOT NULL DEFAULT '',
				mime_type    TEXT NOT NULL DEFAULT '',
				translatable BOOLEAN NOT NULL DEFAULT TRUE,
				content_hash TEXT NOT NULL DEFAULT '',
				context_hash TEXT NOT NULL DEFAULT '',
				source_json  TEXT NOT NULL DEFAULT '[]',
				properties   TEXT NOT NULL DEFAULT '{}',
				stored_at    TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at   TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, id)
			);
			CREATE INDEX idx_blocks_content_hash ON blocks(content_hash);
			CREATE INDEX idx_blocks_project ON blocks(project_id);
			CREATE INDEX idx_blocks_item ON blocks(project_id, item_name);
			CREATE UNIQUE INDEX idx_blocks_source_id ON blocks(project_id, item_name, source_id)
				WHERE source_id != '';

			-- Change log
			CREATE TABLE change_log (
				seq         INTEGER PRIMARY KEY AUTOINCREMENT,
				project_id  TEXT NOT NULL,
				block_id    TEXT NOT NULL,
				change_type TEXT NOT NULL,
				locale      TEXT,
				content_hash TEXT,
				stream      TEXT NOT NULL DEFAULT 'main',
				logged_at   TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_changelog_project_seq ON change_log(project_id, seq);
			CREATE INDEX idx_changelog_project_locale ON change_log(project_id, locale, seq);
			CREATE INDEX idx_changelog_stream ON change_log(project_id, stream, seq);

			-- Block history
			CREATE TABLE block_history (
				id          INTEGER PRIMARY KEY AUTOINCREMENT,
				project_id  TEXT NOT NULL,
				block_id    TEXT NOT NULL,
				locale      TEXT NOT NULL,
				change_type TEXT NOT NULL,
				text        TEXT NOT NULL DEFAULT '',
				coded_text  TEXT NOT NULL DEFAULT '',
				origin      TEXT NOT NULL DEFAULT '',
				author      TEXT NOT NULL DEFAULT '',
				stream      TEXT NOT NULL DEFAULT 'main',
				created_at  TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_block_history_lookup ON block_history(project_id, block_id, locale);
			CREATE INDEX idx_block_history_stream ON block_history(project_id, stream, block_id, locale);

			-- Versions
			CREATE TABLE versions (
				id          TEXT PRIMARY KEY,
				project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				label       TEXT NOT NULL,
				description TEXT NOT NULL DEFAULT '',
				block_count INTEGER NOT NULL DEFAULT 0,
				created_at  TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_versions_project ON versions(project_id);

			CREATE TABLE version_blocks (
				version_id   TEXT NOT NULL REFERENCES versions(id) ON DELETE CASCADE,
				block_id     TEXT NOT NULL,
				content_hash TEXT NOT NULL,
				PRIMARY KEY (version_id, block_id)
			);

			-- Assets (Bowrain AD-007)
			CREATE TABLE assets (
				id                TEXT PRIMARY KEY,
				project_id        TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				item_name         TEXT NOT NULL DEFAULT '',
				source_id         TEXT NOT NULL DEFAULT '',
				blob_key          TEXT NOT NULL,
				mime_type         TEXT NOT NULL,
				filename          TEXT NOT NULL DEFAULT '',
				size_bytes        INTEGER NOT NULL DEFAULT 0,
				alt_text          TEXT NOT NULL DEFAULT '',
				properties        TEXT NOT NULL DEFAULT '{}',
				processing_status TEXT NOT NULL DEFAULT 'none',
				processing_hint   TEXT NOT NULL DEFAULT '',
				stream            TEXT NOT NULL DEFAULT 'main',
				created_at        TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at        TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_assets_project_item ON assets(project_id, item_name);
			CREATE UNIQUE INDEX idx_assets_blob ON assets(project_id, blob_key)
				WHERE stream = 'main';

			CREATE TABLE asset_variants (
				asset_id   TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
				locale     TEXT NOT NULL,
				blob_key   TEXT NOT NULL,
				status     TEXT NOT NULL DEFAULT 'pending',
				mime_type  TEXT NOT NULL DEFAULT '',
				size_bytes INTEGER NOT NULL DEFAULT 0,
				properties TEXT NOT NULL DEFAULT '{}',
				created_at TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (asset_id, locale)
			);

			CREATE TABLE block_asset_refs (
				project_id TEXT NOT NULL,
				block_id   TEXT NOT NULL,
				asset_id   TEXT NOT NULL,
				ref_type   TEXT NOT NULL DEFAULT 'embedded',
				stream     TEXT NOT NULL DEFAULT 'main',
				PRIMARY KEY (project_id, block_id, asset_id)
			);
			CREATE INDEX idx_block_asset_refs_asset ON block_asset_refs(project_id, asset_id);

			-- Automations
			CREATE TABLE automation_rules (
				id         TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name       TEXT NOT NULL,
				trigger    TEXT NOT NULL,
				conditions TEXT NOT NULL DEFAULT '[]',
				actions    TEXT NOT NULL DEFAULT '[]',
				enabled    BOOLEAN NOT NULL DEFAULT TRUE,
				builtin    BOOLEAN NOT NULL DEFAULT FALSE,
				created_at TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_automation_rules_project ON automation_rules(project_id);

			CREATE TABLE automation_history (
				id         TEXT PRIMARY KEY,
				rule_id    TEXT NOT NULL,
				project_id TEXT NOT NULL,
				event_id   TEXT NOT NULL DEFAULT '',
				status     TEXT NOT NULL,
				error      TEXT NOT NULL DEFAULT '',
				started_at TEXT NOT NULL DEFAULT (datetime('now')),
				ended_at   TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_automation_history_project ON automation_history(project_id);
			CREATE INDEX idx_automation_history_rule ON automation_history(rule_id);

			-- Automation runs (Bowrain AD-013)
			CREATE TABLE automation_runs (
				id           TEXT PRIMARY KEY,
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				trigger_type TEXT NOT NULL,
				trigger_id   TEXT NOT NULL DEFAULT '',
				trigger_data TEXT NOT NULL DEFAULT '{}',
				status       TEXT NOT NULL DEFAULT 'pending',
				step_count   INTEGER NOT NULL DEFAULT 0,
				done_count   INTEGER NOT NULL DEFAULT 0,
				error        TEXT NOT NULL DEFAULT '',
				started_at   TEXT NOT NULL DEFAULT (datetime('now')),
				ended_at     TEXT
			);
			CREATE INDEX idx_automation_runs_project ON automation_runs(project_id, started_at DESC);

			CREATE TABLE automation_steps (
				id          TEXT PRIMARY KEY,
				run_id      TEXT NOT NULL REFERENCES automation_runs(id) ON DELETE CASCADE,
				rule_name   TEXT NOT NULL DEFAULT '',
				action_type TEXT NOT NULL,
				status      TEXT NOT NULL DEFAULT 'pending',
				config      TEXT NOT NULL DEFAULT '{}',
				job_ids     TEXT NOT NULL DEFAULT '[]',
				task_ids    TEXT NOT NULL DEFAULT '[]',
				total_jobs  INTEGER NOT NULL DEFAULT 0,
				done_jobs   INTEGER NOT NULL DEFAULT 0,
				error       TEXT NOT NULL DEFAULT '',
				started_at  TEXT NOT NULL DEFAULT (datetime('now')),
				ended_at    TEXT
			);
			CREATE INDEX idx_automation_steps_run ON automation_steps(run_id);

			CREATE TABLE automation_logs (
				id        TEXT PRIMARY KEY,
				step_id   TEXT NOT NULL,
				run_id    TEXT NOT NULL,
				level     TEXT NOT NULL DEFAULT 'info',
				message   TEXT NOT NULL,
				data      TEXT NOT NULL DEFAULT '{}',
				timestamp TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_automation_logs_step ON automation_logs(step_id, timestamp);
			CREATE INDEX idx_automation_logs_run ON automation_logs(run_id, timestamp);

			-- Convergence runs (strategy 2026-07-kapi-up doc 03): one
			-- goal-seeking reconciliation of a project toward its ship gates,
			-- driving the venue-neutral core/convergence.Loop server-side and
			-- persisting every emitted convergence.Event for SSE replay.
			CREATE TABLE convergence_runs (
				id             TEXT PRIMARY KEY,
				project_id     TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				trigger        TEXT NOT NULL DEFAULT 'manual',
				state          TEXT NOT NULL DEFAULT 'running',
				passes         INTEGER NOT NULL DEFAULT 0,
				standing       TEXT NOT NULL DEFAULT '{}',
				failing_checks INTEGER NOT NULL DEFAULT 0,
				error          TEXT NOT NULL DEFAULT '',
				created_at     TEXT NOT NULL DEFAULT (datetime('now')),
				finished_at    TEXT
			);
			CREATE INDEX idx_convergence_runs_project ON convergence_runs(project_id, created_at DESC);
			-- At most one running run per project: a DB-level guard so the
			-- one-run-per-project constraint is atomic (F8), not a racy SELECT.
			CREATE UNIQUE INDEX idx_convergence_runs_one_active ON convergence_runs(project_id) WHERE state = 'running';

			CREATE TABLE convergence_run_events (
				run_id  TEXT NOT NULL REFERENCES convergence_runs(id) ON DELETE CASCADE,
				seq     INTEGER NOT NULL,
				payload TEXT NOT NULL DEFAULT '{}',
				PRIMARY KEY (run_id, seq)
			);

			-- Review queue
			CREATE TABLE review_items (
				id          TEXT PRIMARY KEY,
				project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				type        TEXT NOT NULL,
				status      TEXT NOT NULL DEFAULT 'pending',
				push_id     TEXT NOT NULL DEFAULT '',
				data        TEXT NOT NULL,
				occurrences TEXT NOT NULL DEFAULT '[]',
				assigned_to TEXT NOT NULL DEFAULT '',
				decided_by  TEXT NOT NULL DEFAULT '',
				decided_at  TEXT,
				comment     TEXT NOT NULL DEFAULT '',
				edits       TEXT NOT NULL DEFAULT '{}',
				confidence  REAL NOT NULL DEFAULT 0,
				locale      TEXT NOT NULL DEFAULT '',
				created_at  TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_review_items_project_status ON review_items(project_id, status);
			CREATE INDEX idx_review_items_project_type ON review_items(project_id, type);
			CREATE INDEX idx_review_items_assigned ON review_items(project_id, assigned_to);
			CREATE INDEX idx_review_items_confidence ON review_items(project_id, confidence);

			CREATE TABLE rejected_terms (
				project_id  TEXT NOT NULL,
				term_text   TEXT NOT NULL,
				locale      TEXT NOT NULL,
				rejected_at TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, term_text, locale)
			);

			CREATE TABLE dnt_entries (
				project_id  TEXT NOT NULL,
				text        TEXT NOT NULL,
				entity_type TEXT NOT NULL DEFAULT '',
				locale      TEXT NOT NULL,
				source      TEXT NOT NULL DEFAULT '',
				created_at  TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, text, locale)
			);

			-- Notifications
			CREATE TABLE notifications (
				id         TEXT PRIMARY KEY,
				user_id    TEXT NOT NULL,
				type       TEXT NOT NULL DEFAULT 'general',
				title      TEXT NOT NULL,
				body       TEXT NOT NULL DEFAULT '',
				project_id TEXT NOT NULL DEFAULT '',
				link_url   TEXT NOT NULL DEFAULT '',
				read       BOOLEAN NOT NULL DEFAULT FALSE,
				category   TEXT NOT NULL DEFAULT '',
				group_key  TEXT NOT NULL DEFAULT '',
				actor_id   TEXT NOT NULL DEFAULT '',
				actor_name TEXT NOT NULL DEFAULT '',
				task_id    TEXT NOT NULL DEFAULT '',
				priority   TEXT NOT NULL DEFAULT 'normal',
				created_at TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_notifications_user ON notifications(user_id, read, created_at DESC);

			CREATE TABLE notification_preferences (
				user_id         TEXT NOT NULL,
				workspace_id    TEXT NOT NULL,
				category        TEXT NOT NULL,
				channel_web     BOOLEAN NOT NULL DEFAULT TRUE,
				channel_email   BOOLEAN NOT NULL DEFAULT FALSE,
				channel_push    BOOLEAN NOT NULL DEFAULT FALSE,
				channel_desktop BOOLEAN NOT NULL DEFAULT FALSE,
				updated_at      TEXT NOT NULL DEFAULT (datetime('now')),
				UNIQUE(user_id, workspace_id, category)
			);
			CREATE INDEX idx_notif_pref_user ON notification_preferences(user_id, workspace_id);

			-- Activities
			CREATE TABLE activities (
				id           TEXT PRIMARY KEY,
				workspace_id TEXT NOT NULL,
				project_id   TEXT NOT NULL DEFAULT '',
				stream       TEXT NOT NULL DEFAULT '',
				actor_id     TEXT NOT NULL,
				actor_name   TEXT NOT NULL DEFAULT '',
				type         TEXT NOT NULL,
				entity_type  TEXT NOT NULL DEFAULT '',
				entity_id    TEXT NOT NULL DEFAULT '',
				summary      TEXT NOT NULL DEFAULT '',
				data         TEXT NOT NULL DEFAULT '{}',
				created_at   TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_activities_workspace ON activities(workspace_id, created_at DESC);
			CREATE INDEX idx_activities_project ON activities(workspace_id, project_id, created_at DESC);
			CREATE INDEX idx_activities_actor ON activities(workspace_id, actor_id, created_at DESC);

			-- Tasks
			CREATE TABLE tasks (
				id           TEXT PRIMARY KEY,
				workspace_id TEXT NOT NULL,
				project_id   TEXT NOT NULL,
				stream       TEXT NOT NULL DEFAULT '',
				type         TEXT NOT NULL DEFAULT 'custom',
				status       TEXT NOT NULL DEFAULT 'open',
				priority     TEXT NOT NULL DEFAULT 'normal',
				title        TEXT NOT NULL,
				description  TEXT NOT NULL DEFAULT '',
				assignee_id  TEXT NOT NULL DEFAULT '',
				created_by   TEXT NOT NULL,
				completed_by TEXT NOT NULL DEFAULT '',
				data         TEXT NOT NULL DEFAULT '{}',
				due_at       TEXT,
				created_at   TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at   TEXT NOT NULL DEFAULT (datetime('now')),
				completed_at TEXT
			);
			CREATE INDEX idx_tasks_workspace ON tasks(workspace_id, status, created_at DESC);
			CREATE INDEX idx_tasks_project ON tasks(workspace_id, project_id, status);
			CREATE INDEX idx_tasks_assignee ON tasks(workspace_id, assignee_id, status);

			-- Digest
			CREATE TABLE digest_settings (
				user_id      TEXT NOT NULL,
				workspace_id TEXT NOT NULL,
				frequency    TEXT NOT NULL DEFAULT 'daily',
				quiet_start  TEXT NOT NULL DEFAULT '',
				quiet_end    TEXT NOT NULL DEFAULT '',
				timezone     TEXT NOT NULL DEFAULT 'UTC',
				PRIMARY KEY (user_id, workspace_id)
			);

			CREATE TABLE digest_state (
				user_id      TEXT NOT NULL,
				workspace_id TEXT NOT NULL,
				frequency    TEXT NOT NULL DEFAULT 'daily',
				last_sent_at TEXT NOT NULL,
				PRIMARY KEY (user_id, workspace_id, frequency)
			);

			-- Audit log
			CREATE TABLE audit_log (
				id         INTEGER PRIMARY KEY AUTOINCREMENT,
				project_id TEXT NOT NULL,
				event_type TEXT NOT NULL,
				actor      TEXT NOT NULL DEFAULT '',
				source     TEXT NOT NULL DEFAULT '',
				data       TEXT NOT NULL DEFAULT '{}',
				created_at TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX idx_audit_log_project ON audit_log(project_id, created_at DESC);
			CREATE INDEX idx_audit_log_type ON audit_log(project_id, event_type, created_at DESC);

			-- Leader leases (distributed coordination)
			CREATE TABLE leader_leases (
				name       TEXT PRIMARY KEY,
				holder_id  TEXT NOT NULL,
				expires_at TEXT NOT NULL
			);

			-- Pending pushes (push completion tracking)
			CREATE TABLE pending_pushes (
				push_id    TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				items      TEXT NOT NULL DEFAULT '',
				ws_slug    TEXT NOT NULL DEFAULT '',
				actor      TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL DEFAULT (datetime('now'))
			);

			-- Activity read state (cross-device sync)
			CREATE TABLE activity_state (
				user_id      TEXT NOT NULL,
				workspace_id TEXT NOT NULL,
				last_seen_at TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (user_id, workspace_id)
			);

-- Overlay storage, split by kind for access-pattern-specific
			-- indexes (#403). Mirrors the Postgres baseline with TEXT/JSON
			-- → TEXT dialect translation.
			CREATE TABLE translations (
				project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream        TEXT NOT NULL DEFAULT 'main',
				block_id      TEXT NOT NULL,
				locale        TEXT NOT NULL,
				text          TEXT NOT NULL DEFAULT '',
				target_json   TEXT NOT NULL DEFAULT '{}',
				provider      TEXT NOT NULL DEFAULT '',
				metadata      TEXT NOT NULL DEFAULT '{}',
				updated_at    TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, block_id, locale)
			);
			CREATE INDEX idx_translations_project_locale
				ON translations(project_id, stream, locale, updated_at DESC);
			CREATE INDEX idx_translations_project_block
				ON translations(project_id, stream, block_id);

			CREATE TABLE annotations (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL DEFAULT 'main',
				block_id   TEXT NOT NULL,
				kind       TEXT NOT NULL,
				payload    TEXT NOT NULL DEFAULT '{}',
				updated_at TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, block_id, kind)
			);
			CREATE INDEX idx_annotations_project_kind
				ON annotations(project_id, stream, kind, updated_at DESC);
			CREATE INDEX idx_annotations_project_block
				ON annotations(project_id, stream, block_id);

			CREATE TABLE overlays_ext (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL DEFAULT 'main',
				block_id   TEXT NOT NULL,
				kind       TEXT NOT NULL,
				payload    TEXT NOT NULL DEFAULT '{}',
				updated_at TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, block_id, kind)
			);
			CREATE INDEX idx_overlays_ext_project_kind
				ON overlays_ext(project_id, stream, kind);
			CREATE INDEX idx_overlays_ext_project_block
				ON overlays_ext(project_id, stream, block_id);
		`,
	},
	{Version: 2, Retired: true, Description: "spent by a migration since removed; never applied again"},
	{Version: 3, Retired: true, Description: "spent by a migration since removed; never applied again"},
	{
		Version:     4,
		Description: "workspace-scoped connector configs (durable connectors)",
		SQL: `
			-- Mirrors connector_configs in bowrain/store/migrations.go (Version 5).
			-- config is a JSON map (TEXT) whose secret values are sealed with
			-- crypto.Cipher; timestamps are TEXT RFC3339 so a single
			-- ConnectorConfigStore(*sql.DB) scans identically on both drivers.
			CREATE TABLE IF NOT EXISTS connector_configs (
				id           TEXT NOT NULL,
				workspace_id TEXT NOT NULL,
				type         TEXT NOT NULL,
				name         TEXT NOT NULL DEFAULT '',
				config       TEXT NOT NULL DEFAULT '{}',
				created_at   TEXT NOT NULL DEFAULT '',
				updated_at   TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (workspace_id, id)
			);
			CREATE INDEX IF NOT EXISTS idx_connector_configs_ws ON connector_configs(workspace_id);
		`,
	},
	{
		Version:     5,
		Description: "stream properties (extensible metadata, incl. voice binding)",
		SQL: `
			-- Mirrors streams.properties in bowrain/store/migrations.go (Version 6):
			-- a JSON TEXT map carrying the stream-level voice binding
			-- (voice_profile_id) and other extensible metadata.
			ALTER TABLE streams ADD COLUMN properties TEXT NOT NULL DEFAULT '{}';
		`,
	},
	{
		Version:     6,
		Description: "convergence run loop-observability columns (stall_reason, stage, activity)",
		SQL: `
			-- Mirrors convergence_runs observability columns in
			-- bowrain/store/migrations.go (Version 7): labeled stalls +
			-- loop-position context (strategy 2026-07-dogfood doc 06, themes C/D).
			-- SQLite ALTER TABLE ADD COLUMN adds one column per statement.
			ALTER TABLE convergence_runs ADD COLUMN stall_reason   TEXT NOT NULL DEFAULT '';
			ALTER TABLE convergence_runs ADD COLUMN current_stage  TEXT NOT NULL DEFAULT '';
			ALTER TABLE convergence_runs ADD COLUMN current_locale TEXT NOT NULL DEFAULT '';
			ALTER TABLE convergence_runs ADD COLUMN last_activity  TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     7,
		Description: "source-first convergence: blocked-on-source count on a run",
		SQL: `
			-- Mirrors bowrain/store/migrations.go (Version 8): the source-first
			-- settle phase holds source blocks below the gate; the run row carries
			-- how many, so the UI can render "N segments need source review"
			-- (strategy 2026-07-dogfood doc 07 / roadmap epic 019).
			ALTER TABLE convergence_runs ADD COLUMN blocked_on_source INTEGER NOT NULL DEFAULT 0;
		`,
	},
	{
		Version:     8,
		Description: "connector last-sync timestamp (real status, not fabricated now)",
		SQL: `
			-- Mirrors connector_configs.last_sync_at in
			-- bowrain/store/migrations.go (Version 9): the last successful
			-- fetch/publish time per connector, so status reports a real value.
			ALTER TABLE connector_configs ADD COLUMN last_sync_at TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     9,
		Description: "connector last-error (observable background ingest failures)",
		SQL: `
			-- Mirrors connector_configs.last_error in
			-- bowrain/store/migrations.go (Version 10): the most recent sync
			-- failure per connector, so a failed background ingest surfaces on
			-- status instead of leaving a silently empty project. Cleared on the
			-- next successful sync.
			ALTER TABLE connector_configs ADD COLUMN last_error TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     10,
		Description: "proposed source changes (back-to-source review, RV-F)",
		SQL: `
			-- Mirrors proposed_source_changes in bowrain/store/migrations.go
			-- (Version 11): a reviewer's proposed source-text fix, approved by a
			-- source owner (which re-drafts every locale) or rejected.
			CREATE TABLE IF NOT EXISTS proposed_source_changes (
				id              TEXT PRIMARY KEY,
				workspace_id    TEXT NOT NULL,
				project_id      TEXT NOT NULL,
				stream          TEXT NOT NULL DEFAULT 'main',
				item_name       TEXT NOT NULL DEFAULT '',
				block_id        TEXT NOT NULL,
				kind            TEXT NOT NULL DEFAULT 'text-fix',
				original_source TEXT NOT NULL DEFAULT '',
				proposed_source TEXT NOT NULL DEFAULT '',
				rationale       TEXT NOT NULL DEFAULT '',
				found_in_locale TEXT NOT NULL DEFAULT '',
				finder_user     TEXT NOT NULL DEFAULT '',
				status          TEXT NOT NULL DEFAULT 'open',
				decided_by      TEXT NOT NULL DEFAULT '',
				decision_reason TEXT NOT NULL DEFAULT '',
				created_at      TEXT NOT NULL DEFAULT '',
				updated_at      TEXT NOT NULL DEFAULT '',
				decided_at      TEXT
			);
			CREATE INDEX IF NOT EXISTS idx_source_proposals_project_status
				ON proposed_source_changes(project_id, status);
		`,
	},
	{
		Version:     11,
		Description: "block stand-off overlays column (persist term/entity/segmentation/qa overlays across store round-trip)",
		SQL: `
			-- Mirrors blocks.overlays in bowrain/store/migrations.go (Version 12):
			-- the positional, run-anchored stand-off layers (segmentation, term,
			-- entity, term-candidate, qa, alignment) persist alongside source_json
			-- so they survive a store round-trip instead of being dropped on the
			-- next GetBlocks (which broke the entity→concept promote path). Stored
			-- as a JSON array (TEXT); empty overlays default to '[]', like
			-- source_json.
			ALTER TABLE blocks ADD COLUMN overlays TEXT NOT NULL DEFAULT '[]';
		`,
	},
	{
		Version:     12,
		Description: "GitHub App installation ownership (an installation belongs to one workspace)",
		SQL: `
			-- Mirrors forge_installations in bowrain/store/migrations.go
			-- (Version 13): which workspace a GitHub App installation belongs to,
			-- the sole authority the post-install setup endpoints consult before
			-- acting on an installation id. workspace_id is empty until the signed
			-- setup state claims the row; the app-level webhook only records and
			-- removes. INTEGER PRIMARY KEY holds the same 64-bit id as the
			-- Postgres BIGINT.
			CREATE TABLE IF NOT EXISTS forge_installations (
				installation_id INTEGER PRIMARY KEY,
				workspace_id    TEXT NOT NULL DEFAULT '',
				account         TEXT NOT NULL DEFAULT '',
				created_at      TEXT NOT NULL DEFAULT '',
				updated_at      TEXT NOT NULL DEFAULT ''
			);
			CREATE INDEX IF NOT EXISTS idx_forge_installations_ws
				ON forge_installations(workspace_id);
		`,
	},
	{
		Version:     13,
		Description: "collection context: coordinates, ownership, and the entry hash the context content type reconciles on",
		SQL: `
			-- Mirrors the collections columns in bowrain/store/migrations.go
			-- (Version 14): the point the collection sits at in the project's
			-- context space, which side owns the row ('recipe' or 'workspace',
			-- backfilled to 'workspace' for everything created before the context
			-- content type existed), and the hash of the context entry it was
			-- reconciled from: the value that makes a re-push idempotent.
			-- SQLite ALTER TABLE ADD COLUMN adds one column per statement.
			ALTER TABLE collections ADD COLUMN context      TEXT NOT NULL DEFAULT '{}';
			ALTER TABLE collections ADD COLUMN owner        TEXT NOT NULL DEFAULT 'workspace';
			ALTER TABLE collections ADD COLUMN context_hash TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     14,
		Description: "unit decisions ledger (decisions travel the sync protocol)",
		SQL: `
			-- Mirrors unit_decisions in bowrain/store/migrations.go (Version
			-- 16): the latest workflow decision per (item, unit, variant), the
			-- server-side fold of core/state. One contract, two backends.
			CREATE TABLE IF NOT EXISTS unit_decisions (
				project_id   TEXT NOT NULL,
				stream       TEXT NOT NULL DEFAULT 'main',
				item_name    TEXT NOT NULL DEFAULT '',
				unit         TEXT NOT NULL,
				variant      TEXT NOT NULL,
				status       TEXT NOT NULL DEFAULT '',
				target_hash  TEXT NOT NULL DEFAULT '',
				review_state TEXT NOT NULL DEFAULT '',
				decided_by   TEXT NOT NULL DEFAULT '',
				decided_at   TEXT NOT NULL DEFAULT '',
				note         TEXT NOT NULL DEFAULT '',
				parked       INTEGER NOT NULL DEFAULT 0,
				assignee     TEXT NOT NULL DEFAULT '',
				updated      TEXT NOT NULL DEFAULT '',
				updated_at   TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, item_name, unit, variant)
			);
			CREATE INDEX IF NOT EXISTS idx_unit_decisions_project ON unit_decisions(project_id, stream);
		`,
	},
	{
		Version:     15,
		Description: "stream scope for convergence runs",
		SQL: `
			-- Mirrors migration 17 in bowrain/store/migrations.go: a run's
			-- derivation and produce are scoped to one stream; '' means "main".
			ALTER TABLE convergence_runs ADD COLUMN stream TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     16,
		Description: "source word count computed at write, not derived per read",
		SQL: `
			-- Mirrors migration 18 in bowrain/store/migrations.go: NULL marks a
			-- row that predates the column; readers decode its source_json once
			-- and every rewrite fills the column.
			ALTER TABLE blocks ADD COLUMN word_count INTEGER;
		`,
	},
	{
		Version:     17,
		Description: "a redelivered event files one line and tells one person once",
		SQL: `
			-- Mirrors the Postgres baseline: the event a row came from is what
			-- makes a second delivery of it a no-op rather than a duplicate.
			ALTER TABLE notifications ADD COLUMN source_event_id TEXT NOT NULL DEFAULT '';
			CREATE UNIQUE INDEX notifications_user_source_event
				ON notifications(user_id, source_event_id) WHERE source_event_id <> '';
			ALTER TABLE activities ADD COLUMN event_id TEXT NOT NULL DEFAULT '';
			CREATE UNIQUE INDEX activities_event_id
				ON activities(event_id) WHERE event_id <> '';
		`,
	},
	{
		Version:     18,
		Description: "a decision records the source it blessed, not only the translation",
		SQL: `
			-- Mirrors the Postgres baseline's unit_decisions.content_hash: the
			-- BASIS a decision blessed: the hash of the SOURCE it approved a
			-- translation FOR. Empty means the record predates the column, which
			-- a reader must not read as a source that has moved.
			ALTER TABLE unit_decisions ADD COLUMN content_hash TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     19,
		Description: "where a collection's strings can be read in place",
		SQL: `
			-- Mirrors the collections columns in bowrain/store/migrations.go
			-- (Version 25): the preview host a collection declares, and the
			-- kind that says how a view is found within it. One contract, two
			-- backends. SQLite adds one column per statement.
			ALTER TABLE collections ADD COLUMN preview_kind TEXT NOT NULL DEFAULT '';
			ALTER TABLE collections ADD COLUMN preview_url  TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     20,
		Description: "a stream owns its content, and a file is identified by what it is",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 27. One contract, two
			-- backends, and unlike the server's, this database belongs to
			-- whoever installed the desktop app, so it is migrated rather than
			-- reset.
			--
			-- SQLite cannot alter a primary key, so the three tables whose key
			-- moves are rebuilt beside themselves and renamed into place. The
			-- columns are spelled out because a rebuild is only as complete as
			-- its column list.

			-- ---- items: the id becomes the key, the path becomes an address ----
			UPDATE items SET id = lower(hex(randomblob(6))) WHERE id = '';

			CREATE TABLE items_rekeyed (
				project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name          TEXT NOT NULL,
				id            TEXT NOT NULL,
				stream        TEXT NOT NULL DEFAULT 'main',
				format        TEXT NOT NULL DEFAULT '',
				item_type     TEXT NOT NULL DEFAULT 'file',
				block_index   TEXT NOT NULL DEFAULT '{}',
				preview_html  TEXT NOT NULL DEFAULT '',
				properties    TEXT NOT NULL DEFAULT '{}',
				collection_id TEXT NOT NULL DEFAULT '',
				created_at    TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at    TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, id)
			);
			INSERT INTO items_rekeyed
				(project_id, name, id, stream, format, item_type, block_index, preview_html, properties, collection_id, created_at, updated_at)
				SELECT project_id, name, id, stream, format, item_type, block_index, preview_html, properties, collection_id, created_at, updated_at
				FROM items;
			DROP TABLE items;
			ALTER TABLE items_rekeyed RENAME TO items;
			CREATE INDEX idx_items_project ON items(project_id);
			CREATE INDEX idx_items_project_stream ON items(project_id, stream);
			CREATE INDEX idx_items_collection ON items(project_id, collection_id);
			-- A path still addresses at most one item within a stream. It is a
			-- constraint on the address, no longer the identity.
			CREATE UNIQUE INDEX idx_items_stream_name ON items(project_id, stream, name);

			-- ---- blocks: per stream, and pointing at the item's id ----
			CREATE TABLE blocks_rekeyed (
				id           TEXT NOT NULL,
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream       TEXT NOT NULL DEFAULT 'main',
				item_name    TEXT NOT NULL DEFAULT '',
				item_id      TEXT NOT NULL DEFAULT '',
				source_id    TEXT NOT NULL DEFAULT '',
				name         TEXT NOT NULL DEFAULT '',
				type         TEXT NOT NULL DEFAULT '',
				mime_type    TEXT NOT NULL DEFAULT '',
				translatable BOOLEAN NOT NULL DEFAULT TRUE,
				content_hash TEXT NOT NULL DEFAULT '',
				context_hash TEXT NOT NULL DEFAULT '',
				source_json  TEXT NOT NULL DEFAULT '[]',
				overlays     TEXT NOT NULL DEFAULT '[]',
				word_count   INTEGER,
				properties   TEXT NOT NULL DEFAULT '{}',
				stored_at    TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at   TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, id)
			);
			-- Every block written before this migration belongs to main: the
			-- stream column did not exist, and neither did a way for a branch to
			-- hold content of its own.
			INSERT INTO blocks_rekeyed
				(id, project_id, stream, item_name, item_id, source_id, name, type, mime_type, translatable,
				 content_hash, context_hash, source_json, overlays, word_count, properties, stored_at, updated_at)
				SELECT b.id, b.project_id, 'main', b.item_name,
				       COALESCE((SELECT i.id FROM items i
				                 WHERE i.project_id = b.project_id AND i.stream = 'main' AND i.name = b.item_name), ''),
				       b.source_id, b.name, b.type, b.mime_type, b.translatable,
				       b.content_hash, b.context_hash, b.source_json, b.overlays, b.word_count, b.properties,
				       b.stored_at, b.updated_at
				FROM blocks b;
			DROP TABLE blocks;
			ALTER TABLE blocks_rekeyed RENAME TO blocks;
			CREATE INDEX idx_blocks_content_hash ON blocks(content_hash);
			CREATE INDEX idx_blocks_project ON blocks(project_id);
			CREATE INDEX idx_blocks_item ON blocks(project_id, stream, item_name);
			CREATE INDEX idx_blocks_item_id ON blocks(project_id, stream, item_id);
			CREATE UNIQUE INDEX idx_blocks_source_id ON blocks(project_id, stream, item_name, source_id)
				WHERE source_id != '';

			-- ---- governance follows the file, not its address ----
			CREATE TABLE unit_decisions_rekeyed (
				project_id   TEXT NOT NULL,
				stream       TEXT NOT NULL DEFAULT 'main',
				item_id      TEXT NOT NULL DEFAULT '',
				item_name    TEXT NOT NULL DEFAULT '',
				unit         TEXT NOT NULL,
				variant      TEXT NOT NULL,
				status       TEXT NOT NULL DEFAULT '',
				target_hash  TEXT NOT NULL DEFAULT '',
				content_hash TEXT NOT NULL DEFAULT '',
				review_state TEXT NOT NULL DEFAULT '',
				decided_by   TEXT NOT NULL DEFAULT '',
				decided_at   TEXT NOT NULL DEFAULT '',
				note         TEXT NOT NULL DEFAULT '',
				parked       INTEGER NOT NULL DEFAULT 0,
				assignee     TEXT NOT NULL DEFAULT '',
				updated      TEXT NOT NULL DEFAULT '',
				updated_at   TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, item_id, unit, variant)
			);
			INSERT OR IGNORE INTO unit_decisions_rekeyed
				(project_id, stream, item_id, item_name, unit, variant, status, target_hash, content_hash,
				 review_state, decided_by, decided_at, note, parked, assignee, updated, updated_at)
				SELECT d.project_id, d.stream,
				       COALESCE((SELECT i.id FROM items i
				                 WHERE i.project_id = d.project_id AND i.stream = d.stream AND i.name = d.item_name), ''),
				       d.item_name, d.unit, d.variant, d.status, d.target_hash, d.content_hash,
				       d.review_state, d.decided_by, d.decided_at, d.note, d.parked, d.assignee, d.updated, d.updated_at
				FROM unit_decisions d;
			DROP TABLE unit_decisions;
			ALTER TABLE unit_decisions_rekeyed RENAME TO unit_decisions;
			CREATE INDEX idx_unit_decisions_project ON unit_decisions(project_id, stream);
			CREATE INDEX idx_unit_decisions_item ON unit_decisions(project_id, stream, item_id);

			ALTER TABLE assets                  ADD COLUMN item_id TEXT NOT NULL DEFAULT '';
			ALTER TABLE proposed_source_changes ADD COLUMN item_id TEXT NOT NULL DEFAULT '';
			UPDATE assets SET item_id = COALESCE((SELECT i.id FROM items i
				WHERE i.project_id = assets.project_id AND i.stream = assets.stream AND i.name = assets.item_name), '');
			UPDATE proposed_source_changes SET item_id = COALESCE((SELECT i.id FROM items i
				WHERE i.project_id = proposed_source_changes.project_id
				  AND i.stream = proposed_source_changes.stream
				  AND i.name = proposed_source_changes.item_name), '');
		`,
	},
	{
		Version:     21,
		Description: "the ledger records the source the platform last drafted a unit against",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 30: the source hash
			-- the platform's latest draft of the unit was made against, kept
			-- beside the decision on the same row and never written over it.
			-- Empty means the platform has recorded no draft for the unit.
			ALTER TABLE unit_decisions ADD COLUMN draft_basis TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     22,
		Description: "the ledger records the governing context a decision was made under",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 31: the fingerprint
			-- of the voice guidance and term rules in force when the decision
			-- was made, kept beside the decision. Empty means the record
			-- carries none.
			ALTER TABLE unit_decisions ADD COLUMN governing_fingerprint TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     23,
		Description: "an automation step names the rule it was dispatched from",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 32: the id of the
			-- rule the step's action came from, beside the name it carried at
			-- dispatch. The baseline creates the column, so this migration is
			-- what gives it to a database built before it.
			ALTER TABLE automation_steps ADD COLUMN rule_id TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     24,
		Description: "a block records its position in its item's document order",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 33: the block's index
			-- in the sequence its item reads to, counted from 1 and written
			-- from the tree a push declares. 0 means unplaced, and a listing
			-- breaks ties on id, so such a row keeps the order it had.
			ALTER TABLE blocks ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
			CREATE INDEX IF NOT EXISTS idx_blocks_item_position
				ON blocks(project_id, stream, item_name, position);
		`,
	},
	{
		Version:     25,
		Description: "the jobs a grouped notification counts",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 36: one row per thing
			-- a grouped notification stands for, so its count survives a
			-- redelivered event.
			CREATE TABLE notification_group_members (
				group_key  TEXT NOT NULL,
				member_id  TEXT NOT NULL,
				created_at TEXT NOT NULL,
				PRIMARY KEY (group_key, member_id)
			);
			CREATE INDEX idx_notification_group_members_created
				ON notification_group_members(created_at);
		`,
	},
	{
		Version:     26,
		Description: "the block notes table retired",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 38: a note is an
			-- annotation on the block, so the notes table goes. The server's
			-- note routes were its only writer and the server runs on
			-- PostgreSQL, where version 38 moves each note onto its block; a
			-- working copy's table holds none. A database built after the
			-- baseline dropped it has nothing to drop.
			DROP TABLE IF EXISTS block_notes;
		`,
	},
	{
		Version:     27,
		Description: "an agent's pre-review of a translation",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 39: the advice a
			-- decide with outcome advise records on one translation, against
			-- the revision it judged. One row per translation.
			CREATE TABLE pre_reviews (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL DEFAULT 'main',
				block_id   TEXT NOT NULL,
				locale     TEXT NOT NULL,
				score      INTEGER NOT NULL,
				reviewer   TEXT NOT NULL DEFAULT '',
				reasons    TEXT NOT NULL DEFAULT '[]',
				revision   TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, block_id, locale)
			);
		`,
	},
	{Version: 28, Retired: true, Description: "spent by a migration since removed; never applied again"},
	{Version: 29, Retired: true, Description: "spent by a migration since removed; never applied again"},
	{Version: 30, Retired: true, Description: "spent by a migration since removed; never applied again"},
	{Version: 31, Retired: true, Description: "spent by a migration since removed; never applied again"},
	{Version: 32, Retired: true, Description: "spent by a migration since removed; never applied again"},
	{Version: 33, Retired: true, Description: "spent by a migration since removed; never applied again"},
	{Version: 34, Retired: true, Description: "spent by a migration since removed; never applied again"},
	{
		Version:     35,
		Description: "a decision records the revisions of the pairing it blesses",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 40: the translation a
			-- decision blesses and the source it blessed it for, by revision.
			-- Empty on every row written before, which answers by its hashes.
			--
			-- A working copy made before the store was rebuilt records
			-- versions up to 34, so it skipped every version below this one
			-- and holds no ledger. The ledger is created for it here, in the
			-- shape the versions before this one give every other working
			-- copy, so the columns have a table to land on and the store
			-- opens. A working copy that holds the ledger is left as it was.
			CREATE TABLE IF NOT EXISTS unit_decisions (
				project_id            TEXT NOT NULL,
				stream                TEXT NOT NULL DEFAULT 'main',
				item_id               TEXT NOT NULL DEFAULT '',
				item_name             TEXT NOT NULL DEFAULT '',
				unit                  TEXT NOT NULL,
				variant               TEXT NOT NULL,
				status                TEXT NOT NULL DEFAULT '',
				target_hash           TEXT NOT NULL DEFAULT '',
				content_hash          TEXT NOT NULL DEFAULT '',
				review_state          TEXT NOT NULL DEFAULT '',
				decided_by            TEXT NOT NULL DEFAULT '',
				decided_at            TEXT NOT NULL DEFAULT '',
				note                  TEXT NOT NULL DEFAULT '',
				parked                INTEGER NOT NULL DEFAULT 0,
				assignee              TEXT NOT NULL DEFAULT '',
				updated               TEXT NOT NULL DEFAULT '',
				updated_at            TEXT NOT NULL DEFAULT (datetime('now')),
				draft_basis           TEXT NOT NULL DEFAULT '',
				governing_fingerprint TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (project_id, stream, item_id, unit, variant)
			);
			CREATE INDEX IF NOT EXISTS idx_unit_decisions_project ON unit_decisions(project_id, stream);
			CREATE INDEX IF NOT EXISTS idx_unit_decisions_item ON unit_decisions(project_id, stream, item_id);
			ALTER TABLE unit_decisions ADD COLUMN revision TEXT NOT NULL DEFAULT '';
			ALTER TABLE unit_decisions ADD COLUMN basis    TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     36,
		Description: "decisions are graded by revision",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 41: each block's
			-- source revision, stamped whenever the source is written, which a
			-- decision's basis is graded against; the text hashes of the
			-- pairing dropped; draft marks and source settlement stamps that
			-- named a text hash cleared. A row written before this version
			-- holds no source revision until its source is written again, and
			-- no basis is current against it until then.
			ALTER TABLE blocks ADD COLUMN source_revision TEXT NOT NULL DEFAULT '';
			ALTER TABLE unit_decisions DROP COLUMN target_hash;
			ALTER TABLE unit_decisions DROP COLUMN content_hash;
			UPDATE unit_decisions SET draft_basis = '' WHERE draft_basis <> '';
			UPDATE blocks SET properties = json_remove(properties, '$.__source_settled_hash')
			 WHERE properties LIKE '%"__source_settled_hash"%';
		`,
	},
	{Version: 37, Retired: true, Description: "spent by a migration since removed; never applied again"},
	{
		Version:     38,
		Description: "a project's context objects",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 44: the objects a
			-- project's context is shared through, under the names the
			-- context layout gives them. An object is created once and never
			-- replaced. sha256 is the hex digest of data; pushed_at is
			-- RFC 3339 in UTC.
			CREATE TABLE IF NOT EXISTS context_objects (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name       TEXT NOT NULL,
				data       BLOB NOT NULL,
				sha256     TEXT NOT NULL,
				pushed_by  TEXT NOT NULL DEFAULT '',
				pushed_at  TEXT NOT NULL,
				PRIMARY KEY (project_id, name)
			);
		`,
	},
	{
		// Re-issues version 37, which some desktop databases applied before
		// the change was lost from main. SQLite has no ADD COLUMN IF NOT
		// EXISTS, so Apply reads the table and adds only the columns it lacks.
		Version:     39,
		Description: "the block history records the basis each translation carried",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 45: the derivation
			-- the edition carried when the row was written, and no ledger row
			-- that carries a basis and nothing else.
			DELETE FROM unit_decisions
			 WHERE review_state = '' AND status = '' AND decided_by = ''
			   AND note = '' AND assignee = '' AND parked = 0;
		`,
		Revision: "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "block_history", []string{
				"basis      TEXT NOT NULL DEFAULT ''",
				"basis_from TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     40,
		Description: "a project's context key; term candidates leave the review queue",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 46. context_key is
			-- the project key the project's context objects carry, bound by
			-- the first push that names one and empty before it; Apply adds it.
			DELETE FROM review_items WHERE type = 'term_candidate';
			DROP TABLE IF EXISTS rejected_terms;
		`,
		Revision: "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "projects", []string{"context_key TEXT NOT NULL DEFAULT ''"})
		},
	},
	{
		Version:     41,
		Description: "the members a project's suggestions are assigned to",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 47: one row per
			-- suggestion of a project's context ledger that a member is
			-- assigned to decide. assigned_at is RFC 3339 in UTC.
			CREATE TABLE IF NOT EXISTS context_assignments (
				project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				suggestion_id TEXT NOT NULL,
				assignee      TEXT NOT NULL,
				assigned_by   TEXT NOT NULL DEFAULT '',
				assigned_at   TEXT NOT NULL,
				PRIMARY KEY (project_id, suggestion_id)
			);
			CREATE INDEX IF NOT EXISTS context_assignments_assignee ON context_assignments (assignee);
		`,
	},
	{
		Version:     42,
		Description: "the findings a project-wide check counted in each item",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 48: one row per
			-- item of a project's stream, what the last project-wide check at
			-- the source locale counted on its blocks. checked_at is RFC 3339
			-- in UTC.
			CREATE TABLE IF NOT EXISTS item_check_tallies (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL DEFAULT 'main',
				item_id    TEXT NOT NULL,
				findings   INTEGER NOT NULL DEFAULT 0,
				fixable    INTEGER NOT NULL DEFAULT 0,
				checked_at TEXT NOT NULL,
				PRIMARY KEY (project_id, stream, item_id)
			);
		`,
	},
	{
		Version:     43,
		Description: "the tool and token a context object was pushed with",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 52; Apply adds the columns.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "context_objects", []string{
				"pushed_tool  TEXT NOT NULL DEFAULT ''",
				"pushed_token TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     44,
		Description: "the findings of each rule in a check tally",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 53 for item_check_tallies; Apply adds the column.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "item_check_tallies", []string{
				"rules TEXT NOT NULL DEFAULT '[]'",
			})
		},
	},
	{
		Version:     45,
		Description: "the target languages each person follows in a project",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 54: one row per
			-- person and project, the followed locales as a JSON array.
			-- updated_at is RFC 3339 in UTC.
			CREATE TABLE IF NOT EXISTS followed_languages (
				user_id    TEXT NOT NULL,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				locales    TEXT NOT NULL DEFAULT '[]',
				updated_at TEXT NOT NULL,
				PRIMARY KEY (user_id, project_id)
			);
		`,
	},
	{
		Version:     46,
		Description: "context sessions and the cards they hold",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 55. Times are
			-- RFC 3339 in UTC; ended_at and last_decided_at are '' while
			-- unset.
			CREATE TABLE IF NOT EXISTS context_sessions (
				id              TEXT PRIMARY KEY,
				project_id      TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				user_id         TEXT NOT NULL,
				cards           TEXT NOT NULL DEFAULT '[]',
				reach           TEXT NOT NULL DEFAULT '{}',
				decisions       TEXT NOT NULL DEFAULT '[]',
				started_at      TEXT NOT NULL,
				expires_at      TEXT NOT NULL,
				ended_at        TEXT NOT NULL DEFAULT '',
				last_decided_at TEXT NOT NULL DEFAULT ''
			);
			CREATE INDEX IF NOT EXISTS context_sessions_project ON context_sessions (project_id, started_at);
			CREATE TABLE IF NOT EXISTS context_session_holds (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				item_key   TEXT NOT NULL,
				session_id TEXT NOT NULL REFERENCES context_sessions(id) ON DELETE CASCADE,
				PRIMARY KEY (project_id, item_key)
			);
			CREATE INDEX IF NOT EXISTS context_session_holds_session ON context_session_holds (session_id);
		`,
	},
	{
		Version:     47,
		Description: "the reasons of a review decision",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 63; Apply adds the column.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "unit_decisions", []string{
				"reasons TEXT NOT NULL DEFAULT '[]'",
			})
		},
	},
	{
		Version:     48,
		Description: "context session holds keyed by the item's parts",
		SQL: `
			-- A hold and a session's cards and decisions named an item by one
			-- string joined from its kind, profile and id. Each part is now
			-- stored as itself: the holds get a column per part with the key
			-- over them, and the cards and decisions an object per item. The
			-- sessions written before cannot be read as such, so they go:
			-- they are short passes over a deck, and the next one starts
			-- from the deck as it is.
			DROP TABLE IF EXISTS context_session_holds;
			DELETE FROM context_sessions;
			CREATE TABLE context_session_holds (
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				item_kind    TEXT NOT NULL,
				item_profile TEXT NOT NULL DEFAULT '',
				item_id      TEXT NOT NULL,
				session_id   TEXT NOT NULL REFERENCES context_sessions(id) ON DELETE CASCADE,
				PRIMARY KEY (project_id, item_kind, item_profile, item_id)
			);
			CREATE INDEX context_session_holds_session ON context_session_holds (session_id);
		`,
	},
	{
		Version:     49,
		Description: "the agent host a review decision was recorded from",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 65; Apply adds the column.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "unit_decisions", []string{
				"agent_host TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     50,
		Description: "the rejections of drafts of a unit's source",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 66; Apply adds the columns.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "unit_decisions", []string{
				"rejection_basis TEXT NOT NULL DEFAULT ''",
				"rejection_count INTEGER NOT NULL DEFAULT 0",
			})
		},
	},
	{
		Version:     51,
		Description: "the server instance that drives a convergence run, and its heartbeat",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 70; Apply adds the columns.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "convergence_runs", []string{
				"owner TEXT NOT NULL DEFAULT ''",
				"heartbeat_at TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     52,
		Description: "the blocks over a limit in a check tally",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 73; Apply adds the column.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "item_check_tallies", []string{
				"over_limit INTEGER",
			})
		},
	},
	{
		Version:     53,
		Description: "the claim token and the server mark a context object was written with",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 74; Apply adds the columns and marks no existing row.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "context_objects", []string{
				"pushed_claim  TEXT NOT NULL DEFAULT ''",
				"pushed_server INTEGER NOT NULL DEFAULT 0",
			})
		},
	},
	{
		Version:     54,
		Description: "the reach of a project's context items",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 77.
			CREATE TABLE IF NOT EXISTS context_reach (
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream       TEXT NOT NULL,
				item_kind    TEXT NOT NULL,
				item_profile TEXT NOT NULL DEFAULT '',
				item_id      TEXT NOT NULL,
				words_digest TEXT NOT NULL,
				blocks       INTEGER NOT NULL,
				counted_at   TEXT NOT NULL,
				PRIMARY KEY (project_id, stream, item_kind, item_profile, item_id)
			);
		`,
	},
	{
		Version:     55,
		Description: "the block history names the member a push brought a translation in for",
		// Mirrors bowrain/store/migrations.go version 78.
		Revision: "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "block_history", []string{
				"directed_by TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     56,
		Description: "the pushes a project's runs have derived from",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 83.
			CREATE TABLE IF NOT EXISTS convergence_pushes (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL,
				pushed     INTEGER NOT NULL DEFAULT 0,
				derived    INTEGER NOT NULL DEFAULT 0,
				PRIMARY KEY (project_id, stream)
			);
		`,
	},
	{
		Version:     57,
		Description: "one running convergence run per project and stream",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 84.
			UPDATE convergence_runs SET stream = 'main' WHERE stream = '';
			DROP INDEX IF EXISTS idx_convergence_runs_one_active;
			CREATE UNIQUE INDEX IF NOT EXISTS idx_convergence_runs_one_active_stream
				ON convergence_runs(project_id, stream) WHERE state = 'running';
		`,
	},
	{
		Version:     58,
		Description: "the needs-work set of server convergence",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 85.
			CREATE TABLE IF NOT EXISTS convergence_work (
				project_id      TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream          TEXT NOT NULL,
				item            TEXT NOT NULL DEFAULT '',
				locale          TEXT NOT NULL DEFAULT '',
				kind            TEXT NOT NULL DEFAULT 'draft',
				generation      INTEGER NOT NULL DEFAULT 1,
				read_generation INTEGER NOT NULL DEFAULT 0,
				marked_at       TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (project_id, stream, item, locale)
			);
			CREATE INDEX IF NOT EXISTS idx_convergence_work_unread
				ON convergence_work(project_id, stream) WHERE generation > read_generation;
			INSERT INTO convergence_work (project_id, stream, item, locale, kind)
				SELECT project_id, stream, '', '', 'draft' FROM convergence_pushes WHERE pushed > derived
				ON CONFLICT DO NOTHING;
			DROP TABLE IF EXISTS convergence_pushes;
		`,
	},
	{
		Version:     59,
		Description: "convergence work states and draft attempts",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 87; Apply adds the columns.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "convergence_work", []string{
				"state TEXT NOT NULL DEFAULT 'needs_work'",
				"attempts INTEGER NOT NULL DEFAULT 0",
				"source_generation INTEGER NOT NULL DEFAULT 0",
				"updated_at TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     60,
		Description: "convergence work holds replace paused runs",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 88; Apply adds the column and moves paused runs.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			if err := addMissingColumns(ctx, tx, "convergence_work", []string{
				"hold_reason TEXT NOT NULL DEFAULT ''",
			}); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `
				CREATE INDEX IF NOT EXISTS idx_convergence_work_held
					ON convergence_work (hold_reason, marked_at) WHERE state = 'held';
				INSERT INTO convergence_work (project_id, stream, item, locale, kind, generation, read_generation,
					marked_at, updated_at, state, hold_reason)
				SELECT DISTINCT project_id, CASE WHEN stream = '' THEN 'main' ELSE stream END, '', '', 'draft', 1, 1,
					created_at, created_at, 'held', 'ai_unavailable'
				FROM convergence_runs WHERE state = 'paused'
				ON CONFLICT (project_id, stream, item, locale) DO UPDATE SET
					state = 'held', hold_reason = 'ai_unavailable';
				UPDATE convergence_runs SET state = 'parked' WHERE state = 'paused';
				UPDATE convergence_runs SET state = 'canceled' WHERE state = 'superseded';
			`)
			if err != nil {
				return fmt.Errorf("hold the work of paused runs: %w", err)
			}
			return nil
		},
	},
	{
		Version:     61,
		Description: "convergence stream leases",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 89; Apply creates the table, adds the column and marks the main streams.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `
				CREATE TABLE IF NOT EXISTS convergence_streams (
					project_id     TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
					stream         TEXT NOT NULL,
					lease_owner    TEXT NOT NULL DEFAULT '',
					lease_until    TEXT NOT NULL DEFAULT '',
					last_active_at TEXT NOT NULL DEFAULT '',
					PRIMARY KEY (project_id, stream)
				)`); err != nil {
				return fmt.Errorf("create convergence_streams: %w", err)
			}
			if err := addMissingColumns(ctx, tx, "convergence_runs", []string{
				"locales TEXT NOT NULL DEFAULT ''",
			}); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO convergence_work (project_id, stream, item, locale, kind, generation, read_generation)
				SELECT id, 'main', '', '', 'check', 1, 0 FROM projects WHERE converge_policy <> 'manual'
				ON CONFLICT (project_id, stream, item, locale) DO NOTHING`); err != nil {
				return fmt.Errorf("mark the main streams: %w", err)
			}
			return nil
		},
	},
	{
		Version:     62,
		Description: "convergence stream full passes; drop the run heartbeat",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 90; Apply adds the column and drops the heartbeat columns.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			if err := addMissingColumns(ctx, tx, "convergence_streams", []string{
				"full_pass_at TEXT NOT NULL DEFAULT ''",
			}); err != nil {
				return err
			}
			return dropColumns(ctx, tx, "convergence_runs", "owner", "heartbeat_at")
		},
	},
	{
		Version:     63,
		Description: "convergence work rows a recheck failed",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 91; Apply adds the column.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "convergence_work", []string{
				"check_failed BOOLEAN NOT NULL DEFAULT FALSE",
			})
		},
	},
	{
		Version:     64,
		Description: "convergence stream activity",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 92; Apply creates the table and adds the column.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `
				CREATE TABLE IF NOT EXISTS convergence_activity (
					id         TEXT PRIMARY KEY,
					project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
					stream     TEXT NOT NULL,
					at         TEXT NOT NULL,
					data       TEXT NOT NULL DEFAULT ''
				)`); err != nil {
				return fmt.Errorf("create convergence_activity: %w", err)
			}
			if _, err := tx.ExecContext(ctx,
				`CREATE INDEX IF NOT EXISTS idx_convergence_activity_stream ON convergence_activity (project_id, stream, at)`); err != nil {
				return fmt.Errorf("index convergence_activity: %w", err)
			}
			return addMissingColumns(ctx, tx, "convergence_streams", []string{
				"languages TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     65,
		Description: "convergence stream covered languages",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 93; Apply adds the column.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "convergence_streams", []string{
				"covered_languages TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     66,
		Description: "stream kinds",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 94; Apply adds the column.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "streams", []string{
				"kind TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     67,
		Description: "connector deliveries",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 96.
			CREATE TABLE IF NOT EXISTS connector_deliveries (
				id           TEXT PRIMARY KEY,
				workspace_id TEXT NOT NULL,
				connector_id TEXT NOT NULL,
				state        TEXT NOT NULL,
				files        INTEGER NOT NULL DEFAULT 0,
				written      INTEGER NOT NULL DEFAULT 0,
				outcome      TEXT NOT NULL DEFAULT '',
				commit_sha   TEXT NOT NULL DEFAULT '',
				pr_number    INTEGER NOT NULL DEFAULT 0,
				pr_url       TEXT NOT NULL DEFAULT '',
				error        TEXT NOT NULL DEFAULT '',
				refused      BOOLEAN NOT NULL DEFAULT FALSE,
				created_at   TEXT NOT NULL,
				updated_at   TEXT NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_connector_deliveries_created ON connector_deliveries (created_at);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_connector_deliveries_running
				ON connector_deliveries (workspace_id, connector_id) WHERE state = 'running';
		`,
	},
	{
		Version:     68,
		Description: "delivery bars",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 100.
			-- One row per delivery bar a member set for a language of a
			-- project: the origins it admits (comma-separated, empty for every
			-- origin), the lowest review state it admits, and whether a failing
			-- check holds a translation back. Rows are never updated, so a
			-- language's rows are its history and the newest is in force. A
			-- language with no row has the default bar (store.DefaultDeliveryBar).
			CREATE TABLE IF NOT EXISTS delivery_bars (
				project_id        TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				locale            TEXT NOT NULL,
				origins           TEXT NOT NULL DEFAULT '',
				min_review        TEXT NOT NULL DEFAULT '',
				no_failing_checks BOOLEAN NOT NULL DEFAULT TRUE,
				set_by            TEXT NOT NULL DEFAULT '',
				reason            TEXT NOT NULL DEFAULT '',
				set_at            TEXT NOT NULL,
				PRIMARY KEY (project_id, locale, set_at)
			);
			-- One row per time a member turned publishing on or off for a
			-- project. Rows are never updated; the newest is in force. A
			-- project with no row publishes nothing: the delivery bucket is
			-- public, so a project's translations reach it only when a member
			-- asked for that.
			CREATE TABLE IF NOT EXISTS delivery_opt_ins (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				enabled    BOOLEAN NOT NULL DEFAULT FALSE,
				set_by     TEXT NOT NULL DEFAULT '',
				reason     TEXT NOT NULL DEFAULT '',
				set_at     TEXT NOT NULL,
				PRIMARY KEY (project_id, set_at)
			);
			-- This repository's own project opts in, the first to publish its
			-- docs from a bundle. Its bars: qpa delivers every origin and review state
			-- with no failing check; nb delivers what the recipe, which declares
			-- no gates, treats as shippable: translated or above, with no failing
			-- check. Nothing is written where the project does not exist.
			INSERT INTO delivery_opt_ins (project_id, enabled, set_by, reason, set_at)
			SELECT 'uek630Q5', TRUE, 'seed', 'the docs and landing builds of this repository read their translations from a bundle', '2026-12-15T00:00:00.000000000Z'
			WHERE EXISTS (SELECT 1 FROM projects WHERE id = 'uek630Q5')
			ON CONFLICT DO NOTHING;
			INSERT INTO delivery_bars (project_id, locale, origins, min_review, no_failing_checks, set_by, reason, set_at)
			SELECT 'uek630Q5', 'qpa', '', '', TRUE, 'seed', 'the docs and landing builds read qpa from a bundle', '2026-12-15T00:00:00.000000000Z'
			WHERE EXISTS (SELECT 1 FROM projects WHERE id = 'uek630Q5')
			ON CONFLICT DO NOTHING;
			INSERT INTO delivery_bars (project_id, locale, origins, min_review, no_failing_checks, set_by, reason, set_at)
			SELECT 'uek630Q5', 'nb', '', 'translated', TRUE, 'seed', 'what the recipe treats as shippable', '2026-12-15T00:00:00.000000000Z'
			WHERE EXISTS (SELECT 1 FROM projects WHERE id = 'uek630Q5')
			ON CONFLICT DO NOTHING;
		`,
	},
	{
		Version:     69,
		Description: "when each decision's verdict was recorded",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 106: when the
			-- record's verdict last changed, as RFC 3339 text with
			-- microseconds, or NULL where no time is known. SQLite has no
			-- ADD COLUMN IF NOT EXISTS, so Apply adds it.
		`,
		Revision: "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "unit_decisions", []string{"verdict_at TEXT"})
		},
	},
	{
		Version:     70,
		Description: "the account each writer id of a project's log belongs to",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 108.
			CREATE TABLE IF NOT EXISTS context_writers (
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				writer       TEXT NOT NULL,
				holder_user  TEXT NOT NULL DEFAULT '',
				holder_claim TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (project_id, writer)
			);
			CREATE TABLE IF NOT EXISTS context_claim_redeemers (
				project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
				user_id    TEXT NOT NULL
			);
			-- The earliest stamped segment by when the server stored it
			-- (pushed_at, then the order of the rows), never by its name.
			INSERT INTO context_writers (project_id, writer, holder_user, holder_claim)
			SELECT project_id, writer, pushed_by, CASE WHEN pushed_by <> '' THEN '' ELSE pushed_claim END
			FROM (
				SELECT project_id, substr(name, 5, instr(substr(name, 5), '/') - 1) AS writer,
					pushed_by, pushed_claim,
					ROW_NUMBER() OVER (
						PARTITION BY project_id, substr(name, 5, instr(substr(name, 5), '/') - 1)
						ORDER BY pushed_at, rowid
					) AS n
				FROM context_objects
				WHERE substr(name, 1, 4) = 'log/' AND pushed_server = 0
				  AND (pushed_by <> '' OR pushed_claim <> '')
			)
			WHERE n = 1 AND writer <> 'bowrain'
			ON CONFLICT DO NOTHING;
		`,
		Revision: "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return storeutil.WarnContestedWriters(ctx, tx, `
				SELECT project_id, writer FROM (
					SELECT DISTINCT project_id, substr(name, 5, instr(substr(name, 5), '/') - 1) AS writer,
						pushed_by, CASE WHEN pushed_by <> '' THEN '' ELSE pushed_claim END AS claim
					FROM context_objects
					WHERE substr(name, 1, 4) = 'log/' AND pushed_server = 0
					  AND (pushed_by <> '' OR pushed_claim <> '')
				)
				WHERE writer <> 'bowrain'
				GROUP BY project_id, writer
				HAVING COUNT(*) > 1
				ORDER BY project_id, writer`)
		},
	},
	{
		Version:     71,
		Description: "whether the member a translation names directed it",
		// Mirrors bowrain/store/migrations.go version 110 for block_history.
		Revision: "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "block_history", []string{
				"directed BOOLEAN NOT NULL DEFAULT 0",
			})
		},
	},
	{
		Version:     72,
		Description: "the redrafts of translations that failed the checks",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 111.
			CREATE TABLE IF NOT EXISTS check_redrafts (
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream       TEXT NOT NULL DEFAULT 'main',
				item_name    TEXT NOT NULL,
				unit         TEXT NOT NULL,
				variant      TEXT NOT NULL,
				basis        TEXT NOT NULL,
				state        TEXT NOT NULL,
				failed_check TEXT NOT NULL DEFAULT '',
				message      TEXT NOT NULL DEFAULT '',
				updated_at   TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, item_name, unit, variant, basis)
			);
		`,
	},
	{
		Version:     73,
		Description: "the version of a block its file last pushed, and the conflicts a push leaves",
		SQL: `
			-- Mirrors bowrain/store/migrations.go version 112, for the
			-- delete sweeps that name both tables. Nothing pushes to this
			-- store, so neither table gains a row here.
			CREATE TABLE IF NOT EXISTS pushed_blocks (
				project_id      TEXT NOT NULL,
				stream          TEXT NOT NULL DEFAULT 'main',
				block_id        TEXT NOT NULL,
				content_hash    TEXT NOT NULL,
				context_hash    TEXT NOT NULL,
				source_revision TEXT NOT NULL,
				translatable    BOOLEAN NOT NULL DEFAULT 1,
				gone            BOOLEAN NOT NULL DEFAULT 0,
				updated_at      TEXT NOT NULL DEFAULT (datetime('now')),
				PRIMARY KEY (project_id, stream, block_id)
			);
			CREATE TABLE IF NOT EXISTS block_conflicts (
				id                  TEXT PRIMARY KEY,
				project_id          TEXT NOT NULL,
				stream              TEXT NOT NULL DEFAULT 'main',
				block_id            TEXT NOT NULL,
				field               TEXT NOT NULL,
				server_revision     TEXT NOT NULL,
				pushed_revision     TEXT NOT NULL DEFAULT '',
				pushed_content_hash TEXT NOT NULL DEFAULT '',
				pushed_source       TEXT NOT NULL DEFAULT '[]',
				pushed_by           TEXT NOT NULL DEFAULT '',
				push_id             TEXT NOT NULL DEFAULT '',
				status              TEXT NOT NULL DEFAULT 'open',
				resolution          TEXT NOT NULL DEFAULT '',
				resolved_by         TEXT NOT NULL DEFAULT '',
				created_at          TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at          TEXT NOT NULL DEFAULT (datetime('now')),
				resolved_at         TEXT
			);
		`,
	},
	{
		Version:     74,
		Description: "how the last delivery to a repository went",
		// Mirrors bowrain/store/migrations.go version 117.
		Revision: "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "connector_configs", []string{
				"last_delivery TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     75,
		Description: "the decisions a check mark answers",
		// Mirrors the first statement of bowrain/store/migrations.go version 122.
		Revision: "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "convergence_work", []string{
				"decisions TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     76,
		Description: "the texts and the rules a check tally was counted under",
		SQL:         `-- Mirrors bowrain/store/migrations.go version 123; Apply adds the column.`,
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "item_check_tallies", []string{
				"basis TEXT NOT NULL DEFAULT ''",
			})
		},
	},
	{
		Version:     77,
		Description: "when an import of a connector last completed",
		// Mirrors bowrain/store/migrations.go version 125.
		Revision: "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			if err := addMissingColumns(ctx, tx, "connector_configs", []string{
				"imported_at TEXT NOT NULL DEFAULT ''",
			}); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE connector_configs SET imported_at = last_sync_at WHERE imported_at = ''`); err != nil {
				return fmt.Errorf("mark synced connectors as imported: %w", err)
			}
			return nil
		},
	},
	{
		Version:     78,
		Description: "the connector whose first import waits for a person",
		// Mirrors bowrain/store/migrations.go version 126.
		Revision: "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return addMissingColumns(ctx, tx, "convergence_work", []string{
				"connector_id TEXT NOT NULL DEFAULT ''",
			})
		},
	},
}

// addMissingColumns adds each column definition to table unless the table
// already has a column of that name. A definition starts with the column name.
func addMissingColumns(ctx context.Context, tx *sql.Tx, table string, defs []string) error {
	have, err := tableColumns(ctx, tx, table)
	if err != nil {
		return err
	}
	for _, def := range defs {
		name, _, _ := strings.Cut(def, " ")
		if have[name] {
			continue
		}
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN "+def); err != nil {
			return fmt.Errorf("add column %s.%s: %w", table, name, err)
		}
	}
	return nil
}

// dropColumns drops each named column of table that the table has.
func dropColumns(ctx context.Context, tx *sql.Tx, table string, names ...string) error {
	have, err := tableColumns(ctx, tx, table)
	if err != nil {
		return err
	}
	for _, name := range names {
		if !have[name] {
			continue
		}
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+table+" DROP COLUMN "+name); err != nil {
			return fmt.Errorf("drop column %s.%s: %w", table, name, err)
		}
	}
	return nil
}

// tableColumns returns the names of table's columns.
func tableColumns(ctx context.Context, tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, fmt.Errorf("read columns of %s: %w", table, err)
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("read columns of %s: %w", table, err)
		}
		have[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read columns of %s: %w", table, err)
	}
	return have, nil
}
