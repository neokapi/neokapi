package store

import (
	"context"
	"database/sql"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// The ledger of every version this subsystem has issued. Versions 1 to 23
// are folded into the consolidated baseline:
//
//	 1  content store schema (baseline).
//	 2  workspace-scoped AI provider configs (Epic 004 hybrid AI).
//	 3  Live Preview: per-project settings + block content key (AD-023/AD-036).
//	 4  block occurrences (AD-036).
//	 5  workspace-scoped connector configs (durable connectors).
//	 6  stream properties (extensible metadata, incl. voice binding).
//	 7  convergence run loop-observability columns (stall_reason, stage, activity).
//	 8  source-first convergence: blocked-on-source count on a run.
//	 9  connector last-sync timestamp (real status, not fabricated now).
//	10  connector last-error (observable background ingest failures).
//	11  proposed source changes (back-to-source review, RV-F).
//	12  block stand-off overlays column.
//	13  GitHub App installation ownership.
//	14  collection context: coordinates, ownership, and the entry hash.
//	15  the first consolidated baseline (folded 1-14).
//	16  unit decisions ledger (decisions travel the sync protocol).
//	17  stream scope for convergence runs.
//	18  source word count computed at write.
//	19  blocks access ladder renamed (open|restricted|published).
//	20  the second consolidated baseline (folded 1-19).
//	21  the audit log keyed on the bus event it records.
//	22  channel alias proposals.
//	23  the third consolidated baseline (folded 1-22) + channel alias judgements.
//
// Version 24 is the consolidated baseline. The versions after it:
//
//	25  where a collection's strings can be read in place.
//	26  the ship gate's per-block verdict.
//	27  a stream owns its content, and a file is identified by what it is.
//	30  the ledger records the source the platform last drafted a unit against.
//	31  the ledger records the governing context a decision was made under.
//	34  the ship gate's verdict records the terminology verdict.
//	36  the jobs a grouped notification counts.
//	37  who wrote each translation a checkout holds by hand.
//	38  block notes moved onto their blocks as note annotations; the table retired.
//	39  an agent's pre-review of a translation.
//	40  a decision records the revisions of the pairing it blesses.
//	41  a block records its source revision; decisions drop their text hashes.
//	42  an edition write names its unit by the venue's key alone.
//	43  spent: issued by #3074 and removed by #3076; re-issued as 45.
//	44  a project's context objects, as the context layout names them.
//	45  the block history records the basis each translation carried.
//	46  a project's context key; term candidates leave the review queue.
//	47  the members a project's suggestions are assigned to.
//	48  the findings a project-wide check counted in each item.
//	49  the review deck's group for each translation waiting for review.
//	50  the project feed's columns on activities, and the events a roll-up row counts.
//	51  the pushes a worker has applied, so a redelivered push job applies once.
//	52  the tool and token a context object was pushed with.
//	53  the findings of each rule in a check tally and in a translation's deck facts.
//	54  the target languages each person follows in a project.
//	55  context sessions and the cards they hold.
//	71  the recipe's governance document a push carries, per stream.
//	75  the point each file of a stream sits at, for the project map.
//	76  block ids and item names compare byte by byte.
//	79  a trigram index over each block's text, kept by triggers.
//	80  the text index filled for the blocks written before it.
//	103 each decision records the transaction that last wrote it, so a pull reads what changed.
//	104 the review deck's rows record the transaction that last wrote them, so a deck knows nothing changed.

// Migrations is the complete PostgreSQL content store schema as a single
// consolidated baseline and subsequent migrations, including hash-partitioned
// blocks, translations, annotations and overlays_ext tables.
//
// Preserve the issued version numbers in the ledger above: databases record
// applied versions, so reusing one would skip new SQL. Baseline changes
// belong in CREATE statements. Choose new versions above the highest version
// already issued, and add each one to the ledger.
var Migrations = []storage.Migration{
	{
		Version:     24,
		Description: "content store baseline (folds 1-23) + the decision basis",
		SQL: `
			-- Projects
			CREATE TABLE IF NOT EXISTS projects (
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
				archived_at             TIMESTAMPTZ,
				created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_projects_workspace ON projects(workspace_id);

			-- Streams
			CREATE TABLE IF NOT EXISTS streams (
				project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name        TEXT NOT NULL,
				parent      TEXT NOT NULL DEFAULT '',
				base_cursor BIGINT NOT NULL DEFAULT 0,
				archived    BOOLEAN NOT NULL DEFAULT FALSE,
				visibility  TEXT NOT NULL DEFAULT 'public',
				description TEXT NOT NULL DEFAULT '',
				locked      BOOLEAN NOT NULL DEFAULT FALSE,
				locked_by   TEXT NOT NULL DEFAULT '',
				locked_at   TIMESTAMPTZ,
				-- Extensible key/value metadata, like projects and items carry:
				-- most immediately the stream-level voice binding
				-- (voice_profile_id), a rung in the hierarchical profile
				-- resolver.
				properties  TEXT NOT NULL DEFAULT '{}',
				created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				created_by  TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (project_id, name)
			);

			CREATE TABLE IF NOT EXISTS stream_members (
				project_id TEXT NOT NULL,
				stream     TEXT NOT NULL,
				user_id    TEXT NOT NULL,
				added_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, user_id),
				FOREIGN KEY (project_id, stream) REFERENCES streams(project_id, name) ON DELETE CASCADE
			);

			CREATE TABLE IF NOT EXISTS stream_tags (
				id         TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				stream     TEXT NOT NULL,
				name       TEXT NOT NULL,
				kind       TEXT NOT NULL DEFAULT 'custom',
				cursor     BIGINT NOT NULL DEFAULT 0,
				metadata   TEXT NOT NULL DEFAULT '{}',
				created_by TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				FOREIGN KEY (project_id, stream) REFERENCES streams(project_id, name) ON DELETE CASCADE
			);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_stream_tags_unique ON stream_tags(project_id, stream, name);
			CREATE INDEX IF NOT EXISTS idx_stream_tags_stream ON stream_tags(project_id, stream);
			CREATE INDEX IF NOT EXISTS idx_stream_tags_project_kind ON stream_tags(project_id, kind);

			-- Collections
			CREATE TABLE IF NOT EXISTS collections (
				id               TEXT NOT NULL,
				project_id       TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name             TEXT NOT NULL,
				kind             TEXT NOT NULL DEFAULT 'uploaded',
				item_label       TEXT NOT NULL DEFAULT 'item',
				is_default       BOOLEAN NOT NULL DEFAULT FALSE,
				stream           TEXT NOT NULL DEFAULT '',
				connector_config TEXT NOT NULL DEFAULT '{}',
				-- The point the collection's content occupies in the project's
				-- context space (axis → value), as the recipe declares under
				-- 'context:'. Slugs a recipe writes in plain sight, so unlike
				-- connector_config (credentials) this column is not sealed.
				context          TEXT NOT NULL DEFAULT '{}',
				-- 'recipe' or 'workspace': which side is authoritative. Rows
				-- created by the web hub, the editor or a connector default to
				-- 'workspace', because reading them as recipe-owned would hand authority
				-- over them to a kapi.yaml that never mentioned them.
				owner            TEXT NOT NULL DEFAULT 'workspace',
				-- Hash of the context entry the row was reconciled from. It is
				-- what makes a re-push idempotent: an unchanged hash leaves the
				-- row, and its updated_at, untouched. Empty until a push
				-- reconciles the row.
				context_hash     TEXT NOT NULL DEFAULT '',
				created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, id)
			);
			CREATE INDEX IF NOT EXISTS idx_collections_project ON collections(project_id);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_collections_default ON collections(project_id)
				WHERE is_default = TRUE;

			-- Items
			CREATE TABLE IF NOT EXISTS items (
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
				created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, name)
			);
			CREATE INDEX IF NOT EXISTS idx_items_project ON items(project_id);
			CREATE INDEX IF NOT EXISTS idx_items_project_stream ON items(project_id, stream);
			CREATE INDEX IF NOT EXISTS idx_items_collection ON items(project_id, collection_id);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_items_id ON items(project_id, stream, id);

			-- Blocks hold source content + project metadata only.
			-- Targets and annotations live in their own kind-specific
			-- tables (#403/#405) so each access pattern gets the right
			-- indexes and a single source of truth.
			CREATE TABLE IF NOT EXISTS blocks (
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
				-- The positional, run-anchored stand-off layers (segmentation,
				-- term, entity, term-candidate, qa, alignment) persist alongside
				-- source_json so they survive a store round-trip. Serialized as a
				-- JSON array (the model's own JSON, each span's typed Value in a
				-- {"type","data"} envelope, mirroring the annotations payload).
				overlays     JSONB NOT NULL DEFAULT '[]'::jsonb,
				-- Source words, counted where the words are written. NULL marks a
				-- row written before the column existed; readers decode its
				-- source_json once and every rewrite fills the column in. Deriving
				-- coverage used to deserialize every block's source runs on every
				-- call: minutes at corpus scale, for numbers the write path
				-- already knew.
				word_count   INTEGER,
				properties   TEXT NOT NULL DEFAULT '{}',
				owner_id     TEXT NOT NULL DEFAULT '',         -- ABAC: content owner
				-- ABAC, and its values name the access consequence rather than
				-- borrowing the review ladder's words: open (normal perms),
				-- restricted (review perms or ownership), published (re-opening is
				-- privileged). The column was called status and read 'draft' /
				-- 'in_review' (one letter from 'reviewed' on the other side of the
				-- same block) until version 19 renamed it.
				access       TEXT NOT NULL DEFAULT 'open',
				stored_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, id)
			);
			CREATE INDEX IF NOT EXISTS idx_blocks_content_hash ON blocks(content_hash);
			CREATE INDEX IF NOT EXISTS idx_blocks_project ON blocks(project_id);
			CREATE INDEX IF NOT EXISTS idx_blocks_item ON blocks(project_id, item_name);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_blocks_source_id ON blocks(project_id, item_name, source_id)
				WHERE source_id != '';

			-- Change log
			CREATE TABLE IF NOT EXISTS change_log (
				seq         BIGSERIAL PRIMARY KEY,
				project_id  TEXT NOT NULL,
				block_id    TEXT NOT NULL,
				change_type TEXT NOT NULL,
				locale      TEXT,
				content_hash TEXT,
				stream      TEXT NOT NULL DEFAULT 'main',
				correlation_id TEXT NOT NULL DEFAULT '', -- groups changes from one push/merge/request
				logged_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_changelog_project_seq ON change_log(project_id, seq);
			CREATE INDEX IF NOT EXISTS idx_changelog_project_locale ON change_log(project_id, locale, seq);
			CREATE INDEX IF NOT EXISTS idx_changelog_stream ON change_log(project_id, stream, seq);
			CREATE INDEX IF NOT EXISTS idx_changelog_correlation ON change_log(project_id, correlation_id);

			-- Compaction moves old change_log rows here rather than deleting them,
			-- so the sync trail is retained (not destroyed) when the live feed is
			-- trimmed.
			CREATE TABLE IF NOT EXISTS change_log_archive (
				seq            BIGINT PRIMARY KEY,
				project_id     TEXT NOT NULL,
				block_id       TEXT NOT NULL,
				change_type    TEXT NOT NULL,
				locale         TEXT,
				content_hash   TEXT,
				stream         TEXT NOT NULL DEFAULT 'main',
				correlation_id TEXT NOT NULL DEFAULT '',
				logged_at      TIMESTAMPTZ NOT NULL,
				archived_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_changelog_archive_project ON change_log_archive(project_id, seq);

			-- Block history: append-only prior content per (block, locale). The
			-- attribution columns (actor_role/edit_reason/correlation_id) make it
			-- audit-grade and let a whole push/merge be reverted as a unit.
			CREATE TABLE IF NOT EXISTS block_history (
				id             BIGSERIAL PRIMARY KEY,
				project_id     TEXT NOT NULL,
				block_id       TEXT NOT NULL,
				locale         TEXT NOT NULL,
				change_type    TEXT NOT NULL,
				text           TEXT NOT NULL DEFAULT '',
				coded_text     TEXT NOT NULL DEFAULT '',
				origin         TEXT NOT NULL DEFAULT '',
				author         TEXT NOT NULL DEFAULT '',
				actor_role     TEXT NOT NULL DEFAULT '',
				edit_reason    TEXT NOT NULL DEFAULT '',
				correlation_id TEXT NOT NULL DEFAULT '',
				stream         TEXT NOT NULL DEFAULT 'main',
				created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_block_history_lookup ON block_history(project_id, block_id, locale);
			CREATE INDEX IF NOT EXISTS idx_block_history_stream ON block_history(project_id, stream, block_id, locale);
			CREATE INDEX IF NOT EXISTS idx_block_history_correlation ON block_history(project_id, correlation_id);

			-- Versions
			CREATE TABLE IF NOT EXISTS versions (
				id          TEXT PRIMARY KEY,
				project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				label       TEXT NOT NULL,
				description TEXT NOT NULL DEFAULT '',
				block_count INTEGER NOT NULL DEFAULT 0,
				created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_versions_project ON versions(project_id);

			CREATE TABLE IF NOT EXISTS version_blocks (
				version_id   TEXT NOT NULL REFERENCES versions(id) ON DELETE CASCADE,
				block_id     TEXT NOT NULL,
				content_hash TEXT NOT NULL,
				PRIMARY KEY (version_id, block_id)
			);

			-- Assets (Bowrain AD-007)
			CREATE TABLE IF NOT EXISTS assets (
				id                TEXT PRIMARY KEY,
				project_id        TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				item_name         TEXT NOT NULL DEFAULT '',
				source_id         TEXT NOT NULL DEFAULT '',
				blob_key          TEXT NOT NULL,
				mime_type         TEXT NOT NULL,
				filename          TEXT NOT NULL DEFAULT '',
				size_bytes        BIGINT NOT NULL DEFAULT 0,
				alt_text          TEXT NOT NULL DEFAULT '',
				properties        TEXT NOT NULL DEFAULT '{}',
				processing_status TEXT NOT NULL DEFAULT 'none',
				processing_hint   TEXT NOT NULL DEFAULT '',
				stream            TEXT NOT NULL DEFAULT 'main',
				created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_assets_project_item ON assets(project_id, item_name);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_assets_blob ON assets(project_id, blob_key)
				WHERE stream = 'main';

			CREATE TABLE IF NOT EXISTS asset_variants (
				asset_id   TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
				locale     TEXT NOT NULL,
				blob_key   TEXT NOT NULL,
				status     TEXT NOT NULL DEFAULT 'pending',
				mime_type  TEXT NOT NULL DEFAULT '',
				size_bytes BIGINT NOT NULL DEFAULT 0,
				properties TEXT NOT NULL DEFAULT '{}',
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (asset_id, locale)
			);

			CREATE TABLE IF NOT EXISTS block_asset_refs (
				project_id TEXT NOT NULL,
				block_id   TEXT NOT NULL,
				asset_id   TEXT NOT NULL,
				ref_type   TEXT NOT NULL DEFAULT 'embedded',
				stream     TEXT NOT NULL DEFAULT 'main',
				PRIMARY KEY (project_id, block_id, asset_id)
			);
			CREATE INDEX IF NOT EXISTS idx_block_asset_refs_asset ON block_asset_refs(project_id, asset_id);

			-- Automations
			CREATE TABLE IF NOT EXISTS automation_rules (
				id         TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name       TEXT NOT NULL,
				trigger    TEXT NOT NULL,
				conditions TEXT NOT NULL DEFAULT '[]',
				actions    TEXT NOT NULL DEFAULT '[]',
				enabled    BOOLEAN NOT NULL DEFAULT TRUE,
				builtin    BOOLEAN NOT NULL DEFAULT FALSE,
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_automation_rules_project ON automation_rules(project_id);

			CREATE TABLE IF NOT EXISTS automation_history (
				id         TEXT PRIMARY KEY,
				rule_id    TEXT NOT NULL,
				project_id TEXT NOT NULL,
				event_id   TEXT NOT NULL DEFAULT '',
				status     TEXT NOT NULL,
				error      TEXT NOT NULL DEFAULT '',
				started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				ended_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_automation_history_project ON automation_history(project_id);
			CREATE INDEX IF NOT EXISTS idx_automation_history_rule ON automation_history(rule_id);

			-- Automation runs (Bowrain AD-013)
			CREATE TABLE IF NOT EXISTS automation_runs (
				id           TEXT PRIMARY KEY,
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				trigger_type TEXT NOT NULL,
				trigger_id   TEXT NOT NULL DEFAULT '',
				trigger_data JSONB NOT NULL DEFAULT '{}',
				status       TEXT NOT NULL DEFAULT 'pending',
				step_count   INT NOT NULL DEFAULT 0,
				done_count   INT NOT NULL DEFAULT 0,
				error        TEXT NOT NULL DEFAULT '',
				started_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				ended_at     TIMESTAMPTZ
			);
			CREATE INDEX IF NOT EXISTS idx_automation_runs_project ON automation_runs(project_id, started_at DESC);

			CREATE TABLE IF NOT EXISTS automation_steps (
				id          TEXT PRIMARY KEY,
				run_id      TEXT NOT NULL REFERENCES automation_runs(id) ON DELETE CASCADE,
				rule_name   TEXT NOT NULL DEFAULT '',
				action_type TEXT NOT NULL,
				status      TEXT NOT NULL DEFAULT 'pending',
				config      JSONB NOT NULL DEFAULT '{}',
				job_ids     JSONB NOT NULL DEFAULT '[]',
				task_ids    JSONB NOT NULL DEFAULT '[]',
				total_jobs  INT NOT NULL DEFAULT 0,
				done_jobs   INT NOT NULL DEFAULT 0,
				error       TEXT NOT NULL DEFAULT '',
				started_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				ended_at    TIMESTAMPTZ
			);
			CREATE INDEX IF NOT EXISTS idx_automation_steps_run ON automation_steps(run_id);

			CREATE TABLE IF NOT EXISTS automation_logs (
				id        TEXT PRIMARY KEY,
				step_id   TEXT NOT NULL,
				run_id    TEXT NOT NULL,
				level     TEXT NOT NULL DEFAULT 'info',
				message   TEXT NOT NULL,
				data      JSONB NOT NULL DEFAULT '{}',
				timestamp TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_automation_logs_step ON automation_logs(step_id, timestamp);
			CREATE INDEX IF NOT EXISTS idx_automation_logs_run ON automation_logs(run_id, timestamp);

			-- Convergence runs: one goal-seeking reconciliation of a project
			-- toward its ship gates (strategy 2026-07-kapi-up doc 03). A run
			-- drives the venue-neutral core/convergence.Loop server-side and
			-- streams its convergence.Event feed; standing holds the per-locale
			-- rollup, and every emitted event is persisted for SSE replay.
			-- Timestamps are stored as RFC3339 TEXT (not TIMESTAMPTZ) so a single
			-- ConvergenceRunStore(*sql.DB) scans identically on PostgreSQL and
			-- SQLite; UTC RFC3339Nano sorts chronologically under ORDER BY.
			CREATE TABLE IF NOT EXISTS convergence_runs (
				id             TEXT PRIMARY KEY,
				project_id     TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				trigger        TEXT NOT NULL DEFAULT 'manual',      -- cli | push | manual
				-- A run's derivation and produce are scoped to one stream (targets
				-- are per-stream overlays). '' means "main", so pre-stream rows and
				-- stream-naive starters keep their behavior.
				stream         TEXT NOT NULL DEFAULT '',
				state          TEXT NOT NULL DEFAULT 'running',     -- running | converged | parked | canceled | failed
				passes         INT NOT NULL DEFAULT 0,
				standing       TEXT NOT NULL DEFAULT '{}',          -- per-locale standing rollup (JSON)
				failing_checks INT NOT NULL DEFAULT 0,
				-- Loop observability + labeled stalls. A run carries the
				-- machine-readable stall_reason (needs_credits | needs_ai_key |
				-- rate_limited | no_progress | checks_failing), the current loop
				-- stage/locale, and a heartbeat (last_activity) refreshed from the
				-- job queue's updated_at, so a run that is "slow but alive" is
				-- distinguishable from one that has stalled.
				stall_reason   TEXT NOT NULL DEFAULT '',
				current_stage  TEXT NOT NULL DEFAULT '',
				current_locale TEXT NOT NULL DEFAULT '',
				last_activity  TEXT NOT NULL DEFAULT '',
				-- Source-first convergence: how many source blocks are held below
				-- the source gate (settle-then-translate): what the UI renders as
				-- "N segments need source review before translating", and the
				-- signal behind a source_not_ready hold.
				blocked_on_source INTEGER NOT NULL DEFAULT 0,
				error          TEXT NOT NULL DEFAULT '',
				created_at     TEXT NOT NULL DEFAULT '',
				finished_at    TEXT NOT NULL DEFAULT ''
			);
			CREATE INDEX IF NOT EXISTS idx_convergence_runs_project ON convergence_runs(project_id, created_at DESC);
			-- At most one running run per project. A DB constraint (not just an
			-- app-level check) makes the one-run-per-project guard atomic and
			-- correct across replicas: a concurrent push-event + CLI start race
			-- to INSERT and exactly one wins; the loser returns the existing run.
			CREATE UNIQUE INDEX IF NOT EXISTS idx_convergence_runs_one_active ON convergence_runs(project_id) WHERE state = 'running';

			CREATE TABLE IF NOT EXISTS convergence_run_events (
				run_id  TEXT NOT NULL REFERENCES convergence_runs(id) ON DELETE CASCADE,
				seq     INT NOT NULL,
				payload TEXT NOT NULL DEFAULT '{}',
				PRIMARY KEY (run_id, seq)
			);

			-- Review queue
			CREATE TABLE IF NOT EXISTS review_items (
				id          TEXT PRIMARY KEY,
				project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				type        TEXT NOT NULL,
				status      TEXT NOT NULL DEFAULT 'pending',
				push_id     TEXT NOT NULL DEFAULT '',
				data        TEXT NOT NULL,
				occurrences TEXT NOT NULL DEFAULT '[]',
				assigned_to TEXT NOT NULL DEFAULT '',
				decided_by  TEXT NOT NULL DEFAULT '',
				decided_at  TIMESTAMPTZ,
				comment     TEXT NOT NULL DEFAULT '',
				edits       TEXT NOT NULL DEFAULT '{}',
				confidence  DOUBLE PRECISION NOT NULL DEFAULT 0,
				locale      TEXT NOT NULL DEFAULT '',
				created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_review_items_project_status ON review_items(project_id, status);
			CREATE INDEX IF NOT EXISTS idx_review_items_project_type ON review_items(project_id, type);
			CREATE INDEX IF NOT EXISTS idx_review_items_assigned ON review_items(project_id, assigned_to);
			CREATE INDEX IF NOT EXISTS idx_review_items_confidence ON review_items(project_id, confidence);

			CREATE TABLE IF NOT EXISTS rejected_terms (
				project_id  TEXT NOT NULL,
				term_text   TEXT NOT NULL,
				locale      TEXT NOT NULL,
				rejected_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, term_text, locale)
			);

			CREATE TABLE IF NOT EXISTS dnt_entries (
				project_id  TEXT NOT NULL,
				text        TEXT NOT NULL,
				entity_type TEXT NOT NULL DEFAULT '',
				locale      TEXT NOT NULL,
				source      TEXT NOT NULL DEFAULT '',
				created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, text, locale)
			);

			-- Notifications
			CREATE TABLE IF NOT EXISTS notifications (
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

				-- The bus event this notification came from. One user hears
				-- about one event once: a redelivery, which every deploy
				-- rollover produces, must not put a second row in the inbox
				-- and a second email in the mailbox.
				source_event_id TEXT NOT NULL DEFAULT '',

				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_notifications_user ON notifications(user_id, read, created_at DESC);
			-- Serves a database that already has notifications, where the
			-- CREATE above is a no-op.
			ALTER TABLE notifications ADD COLUMN IF NOT EXISTS source_event_id TEXT NOT NULL DEFAULT '';
			CREATE UNIQUE INDEX IF NOT EXISTS notifications_user_source_event
				ON notifications(user_id, source_event_id) WHERE source_event_id <> '';

			CREATE TABLE IF NOT EXISTS notification_preferences (
				user_id         TEXT NOT NULL,
				workspace_id    TEXT NOT NULL,
				category        TEXT NOT NULL,
				channel_web     BOOLEAN NOT NULL DEFAULT TRUE,
				channel_email   BOOLEAN NOT NULL DEFAULT FALSE,
				channel_push    BOOLEAN NOT NULL DEFAULT FALSE,
				channel_desktop BOOLEAN NOT NULL DEFAULT FALSE,
				updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				UNIQUE(user_id, workspace_id, category)
			);
			CREATE INDEX IF NOT EXISTS idx_notif_pref_user ON notification_preferences(user_id, workspace_id);

			-- Activities
			CREATE TABLE IF NOT EXISTS activities (
				id           TEXT PRIMARY KEY,

				-- The bus event this entry came from, so a redelivered event
				-- files one line rather than a second copy of it. '' for the
				-- entries written directly rather than from an event.
				event_id     TEXT NOT NULL DEFAULT '',

				workspace_id TEXT NOT NULL,
				project_id   TEXT NOT NULL DEFAULT '',
				stream       TEXT NOT NULL DEFAULT '',
				actor_id     TEXT NOT NULL,
				actor_name   TEXT NOT NULL DEFAULT '',
				type         TEXT NOT NULL,
				entity_type  TEXT NOT NULL DEFAULT '',
				entity_id    TEXT NOT NULL DEFAULT '',
				summary      TEXT NOT NULL DEFAULT '',
				data         JSONB NOT NULL DEFAULT '{}',
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_activities_workspace ON activities(workspace_id, created_at DESC);
			CREATE INDEX IF NOT EXISTS idx_activities_project ON activities(workspace_id, project_id, created_at DESC);
			CREATE INDEX IF NOT EXISTS idx_activities_actor ON activities(workspace_id, actor_id, created_at DESC);
			-- Serves a database that already has activities, where the CREATE
			-- above is a no-op.
			ALTER TABLE activities ADD COLUMN IF NOT EXISTS event_id TEXT NOT NULL DEFAULT '';
			CREATE UNIQUE INDEX IF NOT EXISTS activities_event_id
				ON activities(event_id) WHERE event_id <> '';

			-- Tasks
			CREATE TABLE IF NOT EXISTS tasks (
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
				data         JSONB NOT NULL DEFAULT '{}',
				due_at       TIMESTAMPTZ,
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				completed_at TIMESTAMPTZ
			);
			CREATE INDEX IF NOT EXISTS idx_tasks_workspace ON tasks(workspace_id, status, created_at DESC);
			CREATE INDEX IF NOT EXISTS idx_tasks_project ON tasks(workspace_id, project_id, status);
			CREATE INDEX IF NOT EXISTS idx_tasks_assignee ON tasks(workspace_id, assignee_id, status);

			-- Digest
			CREATE TABLE IF NOT EXISTS digest_settings (
				user_id      TEXT NOT NULL,
				workspace_id TEXT NOT NULL,
				frequency    TEXT NOT NULL DEFAULT 'daily',
				quiet_start  TEXT NOT NULL DEFAULT '',
				quiet_end    TEXT NOT NULL DEFAULT '',
				timezone     TEXT NOT NULL DEFAULT 'UTC',
				PRIMARY KEY (user_id, workspace_id)
			);

			CREATE TABLE IF NOT EXISTS digest_state (
				user_id      TEXT NOT NULL,
				workspace_id TEXT NOT NULL,
				frequency    TEXT NOT NULL DEFAULT 'daily',
				last_sent_at TIMESTAMPTZ NOT NULL,
				PRIMARY KEY (user_id, workspace_id, frequency)
			);

			-- Audit log: append-only, hash-chained system-of-record for every
			-- auditable event (content mutations + security/governance actions).
			-- Each row links to the previous row in its chain (chain_key) via a
			-- SHA-256 hash chain so tampering is detectable. project_id is
			-- nullable so workspace-scoped (non-project) events are recorded.
			CREATE TABLE IF NOT EXISTS audit_log (
				id            BIGSERIAL PRIMARY KEY,

				-- The bus event this row records. A failed append leaves its
				-- event pending for redelivery, and the reclaim sweep re-runs
				-- handlers whose consumer died after finishing, so the append
				-- has to be keyed on something the event carries, or recovery
				-- would trade a lost record for a doubled one.
				event_id      TEXT NOT NULL DEFAULT '',

				chain_key     TEXT NOT NULL DEFAULT 'system', -- chain partition (workspace/project/system)
				project_id    TEXT,
				workspace_id  TEXT NOT NULL DEFAULT '',
				event_type    TEXT NOT NULL,
				actor         TEXT NOT NULL DEFAULT '',
				source        TEXT NOT NULL DEFAULT '',
				resource_type TEXT NOT NULL DEFAULT '',
				resource_id   TEXT NOT NULL DEFAULT '',
				effect        TEXT NOT NULL DEFAULT '',
				data          JSONB NOT NULL DEFAULT '{}',
				before_state  JSONB,
				after_state   JSONB,
				request_id    TEXT NOT NULL DEFAULT '',
				ip            TEXT NOT NULL DEFAULT '',
				user_agent    TEXT NOT NULL DEFAULT '',
				causation_id  TEXT NOT NULL DEFAULT '',
				prev_hash     TEXT NOT NULL DEFAULT '',
				hash          TEXT NOT NULL DEFAULT '',
				created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_audit_log_project ON audit_log(project_id, created_at DESC);
			CREATE INDEX IF NOT EXISTS idx_audit_log_workspace ON audit_log(workspace_id, created_at DESC);
			CREATE INDEX IF NOT EXISTS idx_audit_log_type ON audit_log(workspace_id, event_type, created_at DESC);
			CREATE INDEX IF NOT EXISTS idx_audit_log_actor ON audit_log(actor, created_at DESC);
			CREATE INDEX IF NOT EXISTS idx_audit_log_chain ON audit_log(chain_key, id);
			-- Serves a database that already has audit_log, where the CREATE
			-- above is a no-op.
			ALTER TABLE audit_log ADD COLUMN IF NOT EXISTS event_id TEXT NOT NULL DEFAULT '';
			CREATE UNIQUE INDEX IF NOT EXISTS audit_log_event_id
				ON audit_log(event_id) WHERE event_id <> '';

			-- Append-only enforcement: block UPDATE always, and block DELETE
			-- unless a session explicitly opts in (used only by the retention
			-- pruner via SET LOCAL bowrain.audit_allow_delete = 'on'). This makes
			-- the trail tamper-evident at the database layer.
			CREATE OR REPLACE FUNCTION audit_log_no_mutate() RETURNS TRIGGER AS $audit$
			BEGIN
				IF (TG_OP = 'DELETE') THEN
					IF current_setting('bowrain.audit_allow_delete', true) = 'on' THEN
						RETURN OLD;
					END IF;
					RAISE EXCEPTION 'audit_log is append-only: DELETE is not permitted';
				END IF;
				RAISE EXCEPTION 'audit_log is append-only: UPDATE is not permitted';
			END;
			$audit$ LANGUAGE plpgsql;

			-- OR REPLACE, because a baseline must survive being applied to a
			-- database that already has the trigger. Postgres has no
			-- CREATE TRIGGER IF NOT EXISTS; replace is the idempotent form,
			-- and is available from Postgres 14 (production runs 16).
			CREATE OR REPLACE TRIGGER audit_log_append_only
				BEFORE UPDATE OR DELETE ON audit_log
				FOR EACH ROW EXECUTE FUNCTION audit_log_no_mutate();

			-- Project flow definitions (Bowrain AD-013). Server-side, editable
			-- flow graphs (reader → tool(s) → writer) that automation run_flow
			-- actions reference by id. graph holds the full FlowDefinition JSON
			-- (nodes, edges, stages, positions). Built-in flows are not stored
			-- here; they are merged in at the API layer.
			CREATE TABLE IF NOT EXISTS flow_definitions (
				id          TEXT NOT NULL,
				project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name        TEXT NOT NULL,
				description TEXT NOT NULL DEFAULT '',
				graph       JSONB NOT NULL DEFAULT '{}',
				created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, id)
			);
			CREATE INDEX IF NOT EXISTS idx_flow_definitions_project ON flow_definitions(project_id, name);

			-- Leader leases (distributed coordination)
			CREATE TABLE IF NOT EXISTS leader_leases (
				name       TEXT PRIMARY KEY,
				holder_id  TEXT NOT NULL,
				expires_at TIMESTAMPTZ NOT NULL
			);

			-- Pending pushes (push completion tracking)
			CREATE TABLE IF NOT EXISTS pending_pushes (
				push_id    TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				items      TEXT NOT NULL DEFAULT '',
				ws_slug    TEXT NOT NULL DEFAULT '',
				actor      TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);

			-- Activity read state (cross-device sync)
			CREATE TABLE IF NOT EXISTS activity_state (
				user_id      TEXT NOT NULL,
				workspace_id TEXT NOT NULL,
				last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (user_id, workspace_id)
			);

-- Overlay storage, split by kind for access-pattern-specific
			-- indexes (#403). The blockstore.Store interface routes by
			-- kind prefix: targets/* → translations, annotations/* →
			-- annotations, everything else → overlays_ext. Callers see
			-- one polymorphic Store API; the server-side adapter does
			-- the dispatch.

			-- All three overlay tables are hash-partitioned on project_id so
			-- per-project queries hit one partition and drop-project is
			-- O(1) per partition. 8 partitions covers single-digit-millions
			-- of rows per-kind-per-partition comfortably; bump via pg_repack
			-- if needed later.

			-- Per-locale translation targets. Hot read path: dashboards,
			-- editor fetches, sync export. Indexes serve both
			-- (project, locale, updated_at) feeds and per-block fetches.
			CREATE TABLE IF NOT EXISTS translations (
				project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream        TEXT NOT NULL DEFAULT 'main',
				block_id      TEXT NOT NULL,
				locale        TEXT NOT NULL,
				text          TEXT NOT NULL DEFAULT '',
				target_json   JSONB NOT NULL DEFAULT '{}'::jsonb,
				provider      TEXT NOT NULL DEFAULT '',
				metadata      JSONB NOT NULL DEFAULT '{}'::jsonb,
				updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, block_id, locale)
			) PARTITION BY HASH (project_id);
			CREATE TABLE IF NOT EXISTS translations_p0 PARTITION OF translations FOR VALUES WITH (MODULUS 8, REMAINDER 0);
			CREATE TABLE IF NOT EXISTS translations_p1 PARTITION OF translations FOR VALUES WITH (MODULUS 8, REMAINDER 1);
			CREATE TABLE IF NOT EXISTS translations_p2 PARTITION OF translations FOR VALUES WITH (MODULUS 8, REMAINDER 2);
			CREATE TABLE IF NOT EXISTS translations_p3 PARTITION OF translations FOR VALUES WITH (MODULUS 8, REMAINDER 3);
			CREATE TABLE IF NOT EXISTS translations_p4 PARTITION OF translations FOR VALUES WITH (MODULUS 8, REMAINDER 4);
			CREATE TABLE IF NOT EXISTS translations_p5 PARTITION OF translations FOR VALUES WITH (MODULUS 8, REMAINDER 5);
			CREATE TABLE IF NOT EXISTS translations_p6 PARTITION OF translations FOR VALUES WITH (MODULUS 8, REMAINDER 6);
			CREATE TABLE IF NOT EXISTS translations_p7 PARTITION OF translations FOR VALUES WITH (MODULUS 8, REMAINDER 7);
			CREATE INDEX IF NOT EXISTS idx_translations_project_locale
				ON translations(project_id, stream, locale, updated_at DESC);
			CREATE INDEX IF NOT EXISTS idx_translations_project_block
				ON translations(project_id, stream, block_id);

			-- Semantic annotations (content-memory hits, term hits, check findings,
			-- translator notes). Grouped-by queries are the common
			-- access pattern: "all check findings for this project".
			CREATE TABLE IF NOT EXISTS annotations (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL DEFAULT 'main',
				block_id   TEXT NOT NULL,
				kind       TEXT NOT NULL,
				payload    JSONB NOT NULL DEFAULT '{}'::jsonb,
				updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, block_id, kind)
			) PARTITION BY HASH (project_id);
			CREATE TABLE IF NOT EXISTS annotations_p0 PARTITION OF annotations FOR VALUES WITH (MODULUS 8, REMAINDER 0);
			CREATE TABLE IF NOT EXISTS annotations_p1 PARTITION OF annotations FOR VALUES WITH (MODULUS 8, REMAINDER 1);
			CREATE TABLE IF NOT EXISTS annotations_p2 PARTITION OF annotations FOR VALUES WITH (MODULUS 8, REMAINDER 2);
			CREATE TABLE IF NOT EXISTS annotations_p3 PARTITION OF annotations FOR VALUES WITH (MODULUS 8, REMAINDER 3);
			CREATE TABLE IF NOT EXISTS annotations_p4 PARTITION OF annotations FOR VALUES WITH (MODULUS 8, REMAINDER 4);
			CREATE TABLE IF NOT EXISTS annotations_p5 PARTITION OF annotations FOR VALUES WITH (MODULUS 8, REMAINDER 5);
			CREATE TABLE IF NOT EXISTS annotations_p6 PARTITION OF annotations FOR VALUES WITH (MODULUS 8, REMAINDER 6);
			CREATE TABLE IF NOT EXISTS annotations_p7 PARTITION OF annotations FOR VALUES WITH (MODULUS 8, REMAINDER 7);
			CREATE INDEX IF NOT EXISTS idx_annotations_project_kind
				ON annotations(project_id, stream, kind, updated_at DESC);
			CREATE INDEX IF NOT EXISTS idx_annotations_project_block
				ON annotations(project_id, stream, block_id);

			-- Plugin catchall for overlay kinds that don't fit the
			-- purpose-built tables above. Same schema shape as the
			-- former block_overlays; renamed to signal "extension".
			CREATE TABLE IF NOT EXISTS overlays_ext (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL DEFAULT 'main',
				block_id   TEXT NOT NULL,
				kind       TEXT NOT NULL,
				payload    JSONB NOT NULL DEFAULT '{}'::jsonb,
				updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, block_id, kind)
			) PARTITION BY HASH (project_id);
			CREATE TABLE IF NOT EXISTS overlays_ext_p0 PARTITION OF overlays_ext FOR VALUES WITH (MODULUS 8, REMAINDER 0);
			CREATE TABLE IF NOT EXISTS overlays_ext_p1 PARTITION OF overlays_ext FOR VALUES WITH (MODULUS 8, REMAINDER 1);
			CREATE TABLE IF NOT EXISTS overlays_ext_p2 PARTITION OF overlays_ext FOR VALUES WITH (MODULUS 8, REMAINDER 2);
			CREATE TABLE IF NOT EXISTS overlays_ext_p3 PARTITION OF overlays_ext FOR VALUES WITH (MODULUS 8, REMAINDER 3);
			CREATE TABLE IF NOT EXISTS overlays_ext_p4 PARTITION OF overlays_ext FOR VALUES WITH (MODULUS 8, REMAINDER 4);
			CREATE TABLE IF NOT EXISTS overlays_ext_p5 PARTITION OF overlays_ext FOR VALUES WITH (MODULUS 8, REMAINDER 5);
			CREATE TABLE IF NOT EXISTS overlays_ext_p6 PARTITION OF overlays_ext FOR VALUES WITH (MODULUS 8, REMAINDER 6);
			CREATE TABLE IF NOT EXISTS overlays_ext_p7 PARTITION OF overlays_ext FOR VALUES WITH (MODULUS 8, REMAINDER 7);
			CREATE INDEX IF NOT EXISTS idx_overlays_ext_project_kind
				ON overlays_ext(project_id, stream, kind);
			CREATE INDEX IF NOT EXISTS idx_overlays_ext_project_block
				ON overlays_ext(project_id, stream, block_id);

			-- ---- folded from version 2: workspace-scoped AI provider configs (Epic 004 hybrid AI) ----
			-- Per-workspace AI provider configurations (Epic 004). This replaces
			-- the machine-global, keychain-backed core/credentials store for
			-- server-side provider keys, which does not work in a headless,
			-- multi-tenant production container (no Secret Service; one config
			-- shared across all workspaces).
			--
			-- The API key is sealed at rest with crypto.Cipher / BOWRAIN_SECRETS_KEY,
			-- exactly like connector secrets (collections.connector_config). A NULL
			-- api_key_sealed means "no key stored" (e.g. keyless providers like
			-- Ollama). workspace_id is the durable scope key; workspace_slug is kept
			-- as a secondary resolution key so the worker can resolve a saved config
			-- from a queued job that only persists the workspace slug.
			CREATE TABLE IF NOT EXISTS provider_configs (
				id             TEXT PRIMARY KEY,
				workspace_id   TEXT NOT NULL,
				workspace_slug TEXT NOT NULL DEFAULT '',
				name           TEXT NOT NULL,
				type           TEXT NOT NULL DEFAULT '',
				model          TEXT NOT NULL DEFAULT '',
				base_url       TEXT NOT NULL DEFAULT '',
				api_key_sealed BYTEA,
				created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_provider_configs_ws_name ON provider_configs(workspace_id, name);
			CREATE INDEX IF NOT EXISTS idx_provider_configs_ws ON provider_configs(workspace_id);
			CREATE INDEX IF NOT EXISTS idx_provider_configs_ws_slug ON provider_configs(workspace_slug)
				WHERE workspace_slug != '';

			-- ---- folded from version 5: workspace-scoped connector configs (durable connectors) ----

			-- RETIRED VERSION NUMBERS, never reuse: 3 ("Live Preview: per-project
			-- settings + block content key", AD-023/AD-036) and 4 ("block occurrences",
			-- AD-036) ran on live databases before being folded into the v1 baseline.
			-- A live database records those numbers as applied, so a new migration
			-- reusing them is silently skipped. New migrations start at 5.
			-- Per-workspace connector configurations. The ConnectorService keeps
			-- only live instances in memory, so without this table a connector,
			-- and its credentials, is lost on restart. On boot the server reads
			-- these rows and re-instantiates each connector.
			--
			-- config is a JSON map (stored as TEXT, like collections.connector_config)
			-- whose SECRET values (wordpress=password, figma=token, hubspot=api_key)
			-- are individually sealed with crypto.Cipher / BOWRAIN_SECRETS_KEY,
			-- exactly like provider_configs.api_key_sealed. Non-secret fields (url,
			-- username, file_key, …) are stored in plaintext. Timestamps are TEXT
			-- RFC3339 (UTC) so one ConnectorConfigStore(*sql.DB) scans identically
			-- on PostgreSQL and SQLite.
			CREATE TABLE IF NOT EXISTS connector_configs (
				id           TEXT NOT NULL,
				workspace_id TEXT NOT NULL,
				type         TEXT NOT NULL,
				name         TEXT NOT NULL DEFAULT '',
				config       TEXT NOT NULL DEFAULT '{}',
				-- Last successful fetch/publish, so the status endpoint reports a
				-- real timestamp instead of the connector's own fabricated
				-- wall-clock time. Empty until the first sync ("never synced").
				last_sync_at TEXT NOT NULL DEFAULT '',
				-- Most recent sync failure, so an asynchronous ingest that fails (a
				-- webhook re-ingest, the first fetch after a GitHub App bind)
				-- surfaces on the connector's status instead of leaving a silently
				-- empty project. Cleared by the next successful sync.
				last_error   TEXT NOT NULL DEFAULT '',
				created_at   TEXT NOT NULL DEFAULT '',
				updated_at   TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (workspace_id, id)
			);
			CREATE INDEX IF NOT EXISTS idx_connector_configs_ws ON connector_configs(workspace_id);

			-- ---- folded from version 6: stream properties (extensible metadata, incl. voice binding) ----
			-- Streams carry extensible key/value metadata like projects and items
			-- do: most immediately the stream-level voice binding
			-- (voice_profile_id), a rung in the hierarchical profile
			-- resolver. Stored as a JSON TEXT map, matching items.properties.

			-- ---- folded from version 7: convergence run loop-observability columns (stall_reason, stage, activity) ----
			-- Loop observability + labeled stalls (strategy 2026-07-dogfood doc 06,
			-- themes C/D). A run row now carries the machine-readable stall_reason
			-- (needs_credits | needs_ai_key | rate_limited | no_progress |
			-- checks_failing), the current loop stage/locale, and a heartbeat
			-- (last_activity) refreshed from the job queue's updated_at so a run
			-- that is "slow but alive" is distinguishable from one that has
			-- stalled. All default empty so existing rows read as an unlabeled
			-- run with no reason.

			-- ---- folded from version 8: source-first convergence: blocked-on-source count on a run ----
			-- Source-first convergence (strategy 2026-07-dogfood doc 07 / roadmap
			-- epic 019). A run row now carries how many source blocks are held
			-- below the source gate (settle-then-translate): the count the UI
			-- renders as "N segments need source review before translating" and
			-- the signal behind a source_not_ready hold. Defaults 0 so existing
			-- rows read as "nothing blocked on source".

			-- ---- folded from version 9: connector last-sync timestamp (real status, not fabricated now) ----
			-- Records the last successful fetch/publish per remote connector so the
			-- status endpoint reports a real timestamp instead of the connector's
			-- own fabricated wall-clock time. Empty until the first sync (read as
			-- "never synced").

			-- ---- folded from version 10: connector last-error (observable background ingest failures) ----
			-- Records the most recent sync failure per remote connector so an
			-- asynchronous ingest that fails (a webhook re-ingest, the first fetch
			-- after a GitHub App bind) surfaces on the connector's status instead
			-- of leaving a silently empty project. Cleared by the next successful
			-- sync (written together with last_sync_at).

			-- ---- folded from version 11: proposed source changes (back-to-source review, RV-F) ----
			-- A reviewer catching a source-TEXT problem while reviewing a target
			-- proposes a fix here. A source owner (PermEditSource) approves it,
			-- which applies the change to the block's source and re-drafts every
			-- locale; or rejects it. Additive, append-only lifecycle.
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
				created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				decided_at      TIMESTAMPTZ
			);
			CREATE INDEX IF NOT EXISTS idx_source_proposals_project_status
				ON proposed_source_changes(project_id, status);

			-- ---- folded from version 12: block stand-off overlays column (persist term/entity/segmentation/qa overlays across store round-trip) ----
			-- Block.Overlays, the positional, run-anchored stand-off layers
			-- (segmentation, term, entity, term-candidate, qa, alignment), persist
			-- alongside source_json so they survive a store round-trip. Without this
			-- column GetBlocks dropped every overlay, breaking entity/term handlers
			-- and the entity→concept promote path (which worked only while the block
			-- stayed in memory). Serialized as a JSON array (the model's own JSON,
			-- with each span's typed Value in a {"type","data"} envelope, mirroring
			-- the annotations payload). Empty overlays default to '[]', like
			-- source_json.

			-- ---- folded from version 13: GitHub App installation ownership (an installation belongs to one workspace) ----
			-- Which workspace a GitHub App installation belongs to. One registered
			-- app serves every workspace on a shared instance, and an installation
			-- id is a bare integer that carries no tenancy of its own, so the
			-- post-install setup endpoints have nothing to answer "may THIS
			-- workspace act on installation N?" with unless the answer is written
			-- down. This table is that record, and it is the sole authority: an
			-- installation with no row here is reachable from no workspace.
			--
			-- workspace_id is empty until the installation is CLAIMED. The two
			-- steps arrive independently and in either order:
			--   - the app-level 'installation' webhook records the installation as
			--     soon as GitHub reports it. It is authentic (signed with the app's
			--     webhook secret) but names no workspace, so it can only ever
			--     record, never claim;
			--   - the post-install redirect carries the signed setup state minted
			--     when the workspace started the install, which names the
			--     workspace and is what claims the row.
			-- First claim wins: once workspace_id is set, a claim from any other
			-- workspace is refused, and an uninstall ('installation' deleted) drops
			-- the row so a re-install starts unclaimed again.
			--
			-- Timestamps are TEXT RFC3339 (UTC) so one ForgeInstallationStore
			-- (*sql.DB) scans identically on PostgreSQL and SQLite, like
			-- connector_configs.
			CREATE TABLE IF NOT EXISTS forge_installations (
				installation_id BIGINT PRIMARY KEY,
				workspace_id    TEXT NOT NULL DEFAULT '',
				account         TEXT NOT NULL DEFAULT '',
				created_at      TEXT NOT NULL DEFAULT '',
				updated_at      TEXT NOT NULL DEFAULT ''
			);
			CREATE INDEX IF NOT EXISTS idx_forge_installations_ws
				ON forge_installations(workspace_id);

			-- ---- folded from version 14: collection context: coordinates, ownership, and the entry hash the context content type reconciles on ----
			-- The context content type (sync protocol): a push carries the
			-- collections the recipe declares, so a collection now has a
			-- server-side existence instead of being a name items merely
			-- mentioned.
			--
			-- context      is the point the collection's content occupies in the
			--                project's context space (axis → value), as the
			--                recipe declares under 'context:'. Slugs a recipe
			--                writes in plain sight, so unlike connector_config
			--                (credentials) this column is not sealed.
			-- owner        is 'recipe' or 'workspace': which side is
			--                authoritative. Existing rows were created by the web
			--                hub, the editor or a connector, so they backfill to
			--                'workspace', the conservative default, since
			--                reading them as recipe-owned would hand authority
			--                over them to a kapi.yaml that never mentioned them.
			-- context_hash is the hash of the context entry the row was
			--                reconciled from. It is what makes a re-push
			--                idempotent: an unchanged hash leaves the row, and
			--                its updated_at, untouched. Empty until a push
			--                reconciles the row.

			-- ---- folded from version 16: unit decisions ledger (decisions travel the sync protocol) ----
			-- The latest workflow decision per (item, unit, variant): the
			-- server side of core/state.UnitState. A decision is a FACT (who,
			-- when, which rung, and the hashes of the pairing it blesses: the
			-- translation, and the source it was blessed for); freshness against
			-- current content is derived by readers, never stored. History lives in block_history (change_type 'decision');
			-- this table is the fold of that log, kept because joins and
			-- projections need current state without replaying events.
			--
			-- unit is the durable identity (blocks.source_id), scoped by
			-- item_name because structural names recur across items. item_name
			-- may be '' when a decision arrives for content this store has
			-- never held, stored rather than dropped, so the ledger cannot
			-- lose what the corpus has not caught up to.
			CREATE TABLE IF NOT EXISTS unit_decisions (
				project_id  TEXT NOT NULL,
				stream      TEXT NOT NULL DEFAULT 'main',
				item_name   TEXT NOT NULL DEFAULT '',
				unit        TEXT NOT NULL,
				variant     TEXT NOT NULL,
				status      TEXT NOT NULL DEFAULT '',
				target_hash TEXT NOT NULL DEFAULT '',
				content_hash TEXT NOT NULL DEFAULT '',
				review_state TEXT NOT NULL DEFAULT '',
				decided_by  TEXT NOT NULL DEFAULT '',
				decided_at  TEXT NOT NULL DEFAULT '',
				note        TEXT NOT NULL DEFAULT '',
				parked      BOOLEAN NOT NULL DEFAULT FALSE,
				assignee    TEXT NOT NULL DEFAULT '',
				updated     TEXT NOT NULL DEFAULT '',
				updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, item_name, unit, variant)
			);
			CREATE INDEX IF NOT EXISTS idx_unit_decisions_project ON unit_decisions(project_id, stream);
			-- The BASIS a decision blessed: the hash of the SOURCE it approved a
			-- translation FOR. Declared in the CREATE above for an empty database
			-- and added here for one that already ran 16-23. Empty means the
			-- record predates the column: unknown, which a reader must not read
			-- as a source that has moved.
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS content_hash TEXT NOT NULL DEFAULT '';

			-- Channel-slug equivalence proposals.
			--
			-- A workspace owns EQUIVALENCE, never RESOLUTION. Two projects that
			-- spell one channel differently fragment the workspace's view of it,
			-- and the server can see that where neither project can, though it may
			-- not fix it: a project resolves its own coordinates from its own
			-- recipe, offline, and a server that rewrote a pushed slug would make
			-- the same recipe mean different things depending on whether it had
			-- been connected.
			--
			-- So the row is a PROPOSAL: these two slugs look like one channel,
			-- here is the evidence, here is who raised it. Nothing reads it to
			-- resolve anything.
			CREATE TABLE IF NOT EXISTS channel_alias_proposals (
				workspace_id     TEXT NOT NULL,
				profile          TEXT NOT NULL DEFAULT '',
				proposed_channel TEXT NOT NULL,
				existing_channel TEXT NOT NULL,
				evidence         TEXT NOT NULL DEFAULT '',
				project_id       TEXT NOT NULL DEFAULT '',
				collection       TEXT NOT NULL DEFAULT '',
				status           TEXT NOT NULL DEFAULT 'proposed',
				judged_by        TEXT NOT NULL DEFAULT '',
				judged_at        TIMESTAMPTZ,
				created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (workspace_id, profile, proposed_channel, existing_channel)
			);
			CREATE INDEX IF NOT EXISTS idx_channel_alias_proposals_ws
				ON channel_alias_proposals(workspace_id, status);
			-- ---- folded from version 22: the judgement's own instant ----
			-- updated_at moves on every re-sighting of the same fragmentation,
			-- so it cannot say when a reviewer settled the row. These two say
			-- who settled it and when, and nothing but a judgement writes them.
			ALTER TABLE channel_alias_proposals ADD COLUMN IF NOT EXISTS judged_by TEXT NOT NULL DEFAULT '';
			ALTER TABLE channel_alias_proposals ADD COLUMN IF NOT EXISTS judged_at TIMESTAMPTZ;

			-- ---- folded from version 17: stream scope for convergence runs ----
			-- convergence_runs.stream, declared in that table's CREATE above. A
			-- run's derivation and produce are scoped to one stream, because
			-- targets are per-stream overlays.

			-- ---- folded from version 18: source word count computed at write, not derived per read ----
			-- blocks.word_count, declared in that table's CREATE above. It is the
			-- one nullable column in blocks: NULL is "written before the column
			-- existed", which is what tells a reader to decode source_json and
			-- fill it in.

			-- ---- folded from version 19: the access ladder stops borrowing the review ladder's words ----
			-- blocks.access, declared in that table's CREATE above under its own
			-- name. Version 19 renamed the column from status and rewrote its
			-- values (draft → open, in_review → restricted); a database built
			-- from this baseline never has the old name to rename, which is why
			-- the fold is a column declaration rather than a guarded ALTER.
		`,
	},
	{
		Version:     25,
		Description: "where a collection's strings can be read in place",
		SQL: `
			-- The preview host a collection declares: the component explorer or
			-- running site that shows its strings as a reader sees them. Per
			-- collection because a repository publishes one per surface it
			-- ships, and carried on the collection's context entry, so these
			-- move with the coordinates and the voice rather than separately.
			--
			-- kind names how a view is FOUND within that host (a Storybook
			-- resolves an item to a story through its published index), and a
			-- kind this server does not recognise is stored and served
			-- unchanged: the client decides what it can read.
			ALTER TABLE collections ADD COLUMN IF NOT EXISTS preview_kind TEXT NOT NULL DEFAULT '';
			ALTER TABLE collections ADD COLUMN IF NOT EXISTS preview_url  TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     26,
		Description: "the ship gate's per-block verdict, so the dashboard counts instead of reading",
		SQL: `
			-- One row per (block, locale) whose target has been judged against
			-- the ship gate: fails is true where the target carries an
			-- error-severity check finding or breaches terminology governance.
			-- The dashboard's failing and compliant counts are aggregates over
			-- this table, so a load costs two grouped queries rather than a
			-- read of every block the customer has.
			--
			-- Derived, and says so: gate fingerprints the governance in force,
			-- basis names the source hash and target revision judged. A row
			-- whose gate or basis has moved is not counted: it is recomputed.
			-- Nothing here is authored, so the table can be truncated at any
			-- time and the next dashboard load rebuilds it.
			--
			-- Not partitioned, unlike the overlay families: it holds one small
			-- fixed-width row per translated pair and is only ever read by the
			-- two project-scoped aggregates below.
			CREATE TABLE IF NOT EXISTS ship_verdicts (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL DEFAULT 'main',
				block_id   TEXT NOT NULL,
				locale     TEXT NOT NULL,
				gate       TEXT NOT NULL DEFAULT '',
				basis      TEXT NOT NULL DEFAULT '',
				fails      BOOLEAN NOT NULL DEFAULT FALSE,
				updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, block_id, locale)
			);
			CREATE INDEX IF NOT EXISTS idx_ship_verdicts_scope
				ON ship_verdicts(project_id, stream, locale);
		`,
	},
	{
		Version:     27,
		Description: "a stream owns its content, and a file is identified by what it is rather than where it sits",
		SQL: `
			-- Two changes, one migration, because they rewrite the same keys.
			--
			-- ONE: a stream owns its content. CreateStream copied item rows and
			-- left blocks shared, so two branches could not differ in source by
			-- construction: a branch was a translation branch, and MergeStream
			-- counted changes without moving any. blocks gains the stream every
			-- table describing a block already carries.
			--
			-- TWO: a file is identified by what it IS. items_pkey was
			-- (project_id, stream, name), making the PATH the primary key, so a
			-- rename was a delete and an insert, and every row pointing at the
			-- old name was orphaned. unit_decisions had the path in its key too,
			-- which is how renaming a file dropped its approvals.
			--
			-- The id is the identity and is STABLE ACROSS STREAMS: branching
			-- copies rows verbatim under a new stream, so the same unit has the
			-- same id on every branch that holds it. That is what lets a diff
			-- or a merge compare branches by key instead of guessing by content,
			-- and it is why a branch inherits its parent's approvals rather than
			-- starting ungoverned.

			-- ---- items: the id becomes the key, the path becomes an address ----
			-- Existing rows may carry '' (the column's old default) or an id
			-- minted per stream by CreateStream. Fill the blanks first.
			UPDATE items SET id = substr(md5(random()::text || project_id || stream || name), 1, 12)
				WHERE id = '';

			ALTER TABLE items DROP CONSTRAINT IF EXISTS items_pkey;
			ALTER TABLE items ADD PRIMARY KEY (project_id, stream, id);
			-- A path still addresses at most one item within a stream. It is a
			-- constraint on the address, no longer the identity.
			CREATE UNIQUE INDEX IF NOT EXISTS idx_items_stream_name
				ON items(project_id, stream, name);

			-- ---- blocks: per stream, and pointing at the item's id ----
			ALTER TABLE blocks ADD COLUMN IF NOT EXISTS stream  TEXT NOT NULL DEFAULT 'main';
			ALTER TABLE blocks ADD COLUMN IF NOT EXISTS item_id TEXT NOT NULL DEFAULT '';

			UPDATE blocks b SET item_id = i.id
				FROM items i
				WHERE i.project_id = b.project_id
				  AND i.stream     = b.stream
				  AND i.name       = b.item_name
				  AND b.item_id    = '';

			-- Every block written before this migration belongs to the stream it
			-- was authored on, which is main; the column default says so.
			--
			-- Branches that already exist are NOT carried over, and nothing here
			-- tries to. They held no blocks of their own (they read main's)
			-- and MergeStream never moved a row, so there is no branch work to
			-- preserve. Content this migration reshapes is re-pushed rather than
			-- repaired: see bowrain-infra/docs/runbooks/data-reset.md.

			ALTER TABLE blocks DROP CONSTRAINT IF EXISTS blocks_pkey;
			ALTER TABLE blocks ADD PRIMARY KEY (project_id, stream, id);

			-- The reader's id is unique within an item, and an item is within a
			-- stream: the old index spanned streams and would now collide
			-- between a branch and its parent.
			DROP INDEX IF EXISTS idx_blocks_source_id;
			CREATE UNIQUE INDEX IF NOT EXISTS idx_blocks_source_id
				ON blocks(project_id, stream, item_name, source_id) WHERE source_id != '';
			CREATE INDEX IF NOT EXISTS idx_blocks_item_id ON blocks(project_id, stream, item_id);
			DROP INDEX IF EXISTS idx_blocks_item;
			CREATE INDEX IF NOT EXISTS idx_blocks_item ON blocks(project_id, stream, item_name);

			-- ---- governance follows the file, not its address ----
			ALTER TABLE unit_decisions          ADD COLUMN IF NOT EXISTS item_id TEXT NOT NULL DEFAULT '';
			ALTER TABLE proposed_source_changes ADD COLUMN IF NOT EXISTS item_id TEXT NOT NULL DEFAULT '';
			ALTER TABLE assets                  ADD COLUMN IF NOT EXISTS item_id TEXT NOT NULL DEFAULT '';

			UPDATE unit_decisions d SET item_id = i.id
				FROM items i
				WHERE i.project_id = d.project_id AND i.stream = d.stream
				  AND i.name = d.item_name AND d.item_id = '';
			UPDATE proposed_source_changes c SET item_id = i.id
				FROM items i
				WHERE i.project_id = c.project_id AND i.stream = c.stream
				  AND i.name = c.item_name AND c.item_id = '';
			UPDATE assets a SET item_id = i.id
				FROM items i
				WHERE i.project_id = a.project_id AND i.stream = a.stream
				  AND i.name = a.item_name AND a.item_id = '';

			-- The ledger is the one table that cannot be re-derived from a push,
			-- so its key is the one that most needed the path out of it.
			ALTER TABLE unit_decisions DROP CONSTRAINT IF EXISTS unit_decisions_pkey;
			ALTER TABLE unit_decisions ADD PRIMARY KEY (project_id, stream, item_id, unit, variant);
			CREATE INDEX IF NOT EXISTS idx_unit_decisions_item
				ON unit_decisions(project_id, stream, item_id);
		`,
	},
	{
		Version:     28,
		Description: "drift activity and notifications carry the voice spelling",
		SQL: `
			-- The drift activity and notification types were renamed with the
			-- subsystem, identifier AND stored value. Both columns are plain
			-- TEXT with no CHECK, so rows written before the rename keep the
			-- former spelling and the two coexist indefinitely: nothing errors,
			-- and nothing today reads the value exactly: the feed matches on
			-- "drift" being present and preferences key on the category. The
			-- first consumer that does match exactly would silently miss every
			-- historical row.
			--
			-- One statement each, and idempotent by construction: the second
			-- pass finds nothing left to update.
			UPDATE activities    SET type = 'voice.drift' WHERE type = 'brand.drift';
			UPDATE notifications SET type = 'voice.drift' WHERE type = 'brand.drift';
		`,
	},
	{
		Version:     29,
		Description: "pending recipe changes: a proposal in flight to the working tree",
		SQL: `
			-- A coordinate is minted by the recipe and by nothing else, so an
			-- approved axis becomes real only once kapi.yaml says so and a push
			-- carries it. This table holds the proposal in between: one row per
			-- recipe field an approval wants set, waiting for the next pull to
			-- write it into the working tree where git reviews it.
			--
			-- It is deliberately NOT a registry of axes. A row exists to become
			-- a recipe line and is spent when applied; nothing reads it to
			-- decide what a project's context space is. That question is
			-- answered from the collections a push reconciled, which is the
			-- recipe's own account of itself.
			CREATE TABLE IF NOT EXISTS pending_recipe_changes (
				id           TEXT PRIMARY KEY,
				workspace_id TEXT NOT NULL,
				project_id   TEXT NOT NULL,
				-- The dotted recipe path and its JSON value, exactly as a
				-- kapi apply recipe entry carries them: the client hands
				-- these to the same setRecipeField the local fix loop uses,
				-- so there is one allowlist and one writer, not two.
				path         TEXT NOT NULL,
				value        TEXT NOT NULL,
				status       TEXT NOT NULL DEFAULT 'pending',
				created_by   TEXT NOT NULL DEFAULT '',
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				applied_at   TIMESTAMPTZ
			);
			-- The pull asks one question, what is pending for this project,
			-- so that is the index.
			CREATE INDEX IF NOT EXISTS idx_pending_recipe_changes_project
				ON pending_recipe_changes(project_id, status);
			-- One pending row per path: approving the same axis twice restates
			-- the same recipe line rather than queueing it again.
			CREATE UNIQUE INDEX IF NOT EXISTS idx_pending_recipe_changes_path
				ON pending_recipe_changes(project_id, path) WHERE status = 'pending';
		`,
	},
	{
		Version:     30,
		Description: "the ledger records the source the platform last drafted a unit against",
		SQL: `
			-- The source hash the platform's latest draft of the unit was made
			-- against, kept beside the decision on the same row and never
			-- written over it. A decision's content_hash is what a person
			-- blessed; this is what the platform last translated. The two
			-- differ for exactly as long as a rewritten source waits on a
			-- re-review: the decision stays stale, and this column is what
			-- tells the convergence loop that the re-draft is done and the
			-- unit now waits on a reviewer rather than on another pass.
			-- Empty means the platform has recorded no draft for the unit.
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS draft_basis TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     31,
		Description: "the ledger records the governing context a decision was made under",
		SQL: `
			-- The fingerprint of the voice guidance and term rules in force
			-- when the decision was made (state.UnitState.GoverningFingerprint,
			-- the value every translation producer stamps on a target's
			-- origin), kept beside the decision so a pull returns what the
			-- project's record says and the content memory can carry it for
			-- an answer read out of a format with no slot for provenance.
			-- Empty means the record carries none: an ungoverned decision, or
			-- a row written before the column existed. Additive, with no
			-- rewrite of existing rows.
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS governing_fingerprint TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     32,
		Description: "an automation step names the rule it was dispatched from",
		SQL: `
			-- The id of the automation rule the step's action came from: the
			-- rule's row id for one a user authored, and "builtin:<name>" for
			-- one of the platform's own, which have no row. The step already
			-- carried rule_name, which a rename or a second rule of the same
			-- name makes ambiguous. Empty on a row written before the column
			-- existed; rule_name still names those. Additive, with no rewrite
			-- of existing rows, and the only place the column is declared:
			-- the baseline CREATE TABLE does not carry it, so a fresh database
			-- and an existing one reach the same schema through this.
			ALTER TABLE automation_steps ADD COLUMN IF NOT EXISTS rule_id TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     33,
		Description: "a block records its position in its item's document order",
		SQL: `
			-- A block's index in the sequence its item reads to, counted from
			-- 1 and written from the tree a push declares (core/venue.TreeItem
			-- Keys, which are in document order). Block ids are minted on push,
			-- so ordering a listing by id put a file's blocks in the order they
			-- happened to be stored: the heading of a section could sit below
			-- the paragraphs under it.
			--
			-- 0 means unplaced: a row written before the column existed, or one
			-- stored by a path that carries no item order (the editor saving a
			-- single block). A listing orders by position and breaks ties on
			-- id, so an unplaced row keeps exactly the order it had. Additive,
			-- with no rewrite of existing rows.
			ALTER TABLE blocks ADD COLUMN IF NOT EXISTS position INTEGER NOT NULL DEFAULT 0;
			CREATE INDEX IF NOT EXISTS idx_blocks_item_position
				ON blocks(project_id, stream, item_name, position);
		`,
	},
	{
		Version:     34,
		Description: "the ship gate's verdict records the terminology verdict",
		SQL: `
			-- The pair's terminology verdict (core/store.TermCompliance):
			-- 'compliant', 'violation', 'not_governed', or '' for a pair whose
			-- locale terms govern but which had nothing to check, such as an
			-- empty target. fails holds a violation too; this column is what
			-- separates a clean pair whose terminology was checked from one that
			-- was not, so the dashboard counts the second as not checked rather
			-- than as compliant. A row written before the column existed carries
			-- '' and is never counted: it was computed under an older gate
			-- fingerprint, so the next load judges it again. Additive, with no
			-- rewrite of existing rows.
			ALTER TABLE ship_verdicts ADD COLUMN IF NOT EXISTS terms TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     35,
		Description: "the ship gate records the gate failures it has announced",
		SQL: `
			-- One row per unmet gate of a locale's ship state (core/store
			-- ShipGateResults) that has been announced as a quality.gate.fail
			-- event. Each derivation compares its results with these rows: an unmet
			-- gate with no row, or whose not_checked flag differs, is announced and
			-- recorded, and a row whose gate is met again is deleted and announced as
			-- a quality.gate.pass. A gate with no row is never announced as passing.
			--
			-- ship_verdicts holds per-block verdicts, replaced in place, and holds
			-- nothing about coverage, stale decisions or rejections, so it cannot say
			-- what a locale's gates were when they were last announced. These rows
			-- can be truncated: the next derivation announces each current failure
			-- once. A new table, so applying this version to an existing database
			-- creates it there as it does in an empty one.
			CREATE TABLE IF NOT EXISTS ship_gate_failures (
				project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream      TEXT NOT NULL DEFAULT 'main',
				locale      TEXT NOT NULL,
				gate        TEXT NOT NULL,
				not_checked BOOLEAN NOT NULL DEFAULT FALSE,
				actual      INTEGER NOT NULL DEFAULT 0,
				required    INTEGER NOT NULL DEFAULT 0,
				opened_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, locale, gate)
			);
		`,
	},
	{
		Version:     36,
		Description: "the jobs a grouped notification counts",
		SQL: `
			-- One row per thing a grouped notification stands for, keyed by the
			-- notification's group_key. A burst of failed jobs that share a
			-- cause is told as one notification per recipient; these rows are
			-- how its count stays exact when the same failure event is
			-- delivered twice or handled on two instances. Rows older than a
			-- day are pruned when a new group opens. A new table, so applying
			-- this version to an existing database creates it there as it does
			-- in an empty one.
			CREATE TABLE IF NOT EXISTS notification_group_members (
				group_key  TEXT NOT NULL,
				member_id  TEXT NOT NULL,
				created_at TIMESTAMPTZ NOT NULL,
				PRIMARY KEY (group_key, member_id)
			);
			CREATE INDEX IF NOT EXISTS idx_notification_group_members_created
				ON notification_group_members(created_at);
		`,
	},
	{
		Version:     37,
		Description: "who wrote each translation a checkout holds by hand",
		SQL: `
			-- One row per translation a push said the pusher wrote by hand on
			-- their checkout (core/venue.EditionWrite.ByHand): the pusher, and
			-- the revision of the translation the write left. Separation of
			-- duties reads it when an approval of that translation arrives in a
			-- later push than the write did. The first pusher of a revision
			-- stays its author when another checkout sends the same write
			-- again, and a write of another revision by anybody else ends the
			-- row. Keyed as the decision ledger keys a unit (item name and
			-- durable unit), with the key the checkout's own records give the
			-- unit beside it where that differs. A new table, so applying this
			-- version to an existing database creates it there as it does in
			-- an empty one.
			CREATE TABLE IF NOT EXISTS edition_writers (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL DEFAULT 'main',
				item_name  TEXT NOT NULL,
				unit       TEXT NOT NULL,
				variant    TEXT NOT NULL,
				block      TEXT NOT NULL DEFAULT '',
				revision   TEXT NOT NULL,
				author     TEXT NOT NULL,
				origin     TEXT NOT NULL DEFAULT '',
				written_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, item_name, unit, variant)
			);
		`,
	},
	{
		Version:     38,
		Description: "block notes moved onto their blocks",
		SQL: `
			-- A note is an annotation of type note on the block's own edition,
			-- written by a change set and read with the block. Each row this
			-- table holds moves onto its block as a span of the block's note
			-- overlay, in the shape an annotate writes and the notes route
			-- reads: the note's id, the whole block as its range, its author
			-- and the time it was written as props, and its text as a note
			-- payload. A block that already carries notes keeps them, and the
			-- moved ones join them. A note whose block is gone goes with the
			-- table. A database built after the baseline stopped creating the
			-- table has nothing to move.
			DO $$
			BEGIN
				IF to_regclass('block_notes') IS NULL THEN
					RETURN;
				END IF;
				WITH moved AS (
					SELECT project_id, stream, block_id,
						jsonb_agg(jsonb_build_object(
							'id', id,
							'range', jsonb_build_object('kind', 'block'),
							'props', jsonb_build_object(
								'author', author,
								'created_at', to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')),
							'value', jsonb_build_object('type', 'note', 'data', jsonb_build_object(
								'items', jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
									'text', text, 'from', NULLIF(author, '')))))))
							ORDER BY created_at, id) AS spans
					FROM block_notes
					GROUP BY project_id, stream, block_id
				)
				UPDATE blocks b
				SET overlays = CASE
					WHEN EXISTS (
						SELECT 1 FROM jsonb_array_elements(b.overlays) AS o(v)
						WHERE v->>'type' = 'note' AND COALESCE(v->>'layer', '') = ''
							AND COALESCE(v->'variant', 'null'::jsonb) = 'null'::jsonb)
					THEN (
						SELECT jsonb_agg(CASE
							WHEN v->>'type' = 'note' AND COALESCE(v->>'layer', '') = ''
								AND COALESCE(v->'variant', 'null'::jsonb) = 'null'::jsonb
							THEN jsonb_set(v, '{spans}', COALESCE(v->'spans', '[]'::jsonb) || m.spans)
							ELSE v END ORDER BY n)
						FROM jsonb_array_elements(b.overlays) WITH ORDINALITY AS o(v, n))
					ELSE b.overlays || jsonb_build_array(jsonb_build_object('type', 'note', 'spans', m.spans))
				END
				FROM moved m
				WHERE b.project_id = m.project_id AND b.stream = m.stream AND b.id = m.block_id;
				DROP TABLE block_notes;
			END $$;
		`,
	},
	{
		Version:     39,
		Description: "an agent's pre-review of a translation",
		SQL: `
			-- The advice a decide with outcome advise records on one
			-- translation: a score from 0 to 100, the reasons for it and who
			-- gave it, against the revision of the translation it judged. One
			-- row per translation; newer advice takes the row. It decides
			-- nothing: the review queue shows it beside the translation while
			-- the translation is at that revision. A new table, so applying
			-- this version to an existing database creates it there as it does
			-- in an empty one.
			CREATE TABLE IF NOT EXISTS pre_reviews (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL DEFAULT 'main',
				block_id   TEXT NOT NULL,
				locale     TEXT NOT NULL,
				score      INTEGER NOT NULL,
				reviewer   TEXT NOT NULL DEFAULT '',
				reasons    TEXT NOT NULL DEFAULT '[]',
				revision   TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, block_id, locale)
			);
		`,
	},
	{
		Version:     40,
		Description: "a decision records the revisions of the pairing it blesses",
		SQL: `
			-- The pairing a decision blesses, by revision
			-- (model.EditionRevision): the translation it blesses (revision)
			-- and the source it blessed it for (basis). A revision counts
			-- inline codes, where target_hash and content_hash hash the text
			-- alone, so a reader grades a record that carries them by them.
			-- Empty on every row written before this version, which keeps
			-- answering by its hashes. Additive, with no rewrite of existing
			-- rows.
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS revision TEXT NOT NULL DEFAULT '';
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS basis    TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     41,
		Description: "decisions are graded by revision",
		SQL: `
			-- The revision of each block's source (core/venue.SourceRevision:
			-- its runs under the project's source language), stamped whenever
			-- the source is written. A decision is current while its basis is
			-- this revision, and the transfer hash a push compares folds it,
			-- so a change to an inline code alone reaches the store and
			-- retires the decisions made on the old source. Empty on a row
			-- written before this version until its source is written again:
			-- no basis is current against it until then.
			ALTER TABLE blocks ADD COLUMN IF NOT EXISTS source_revision TEXT NOT NULL DEFAULT '';

			-- A decision names its pairing by revision alone (revision,
			-- basis). The text hashes it was graded by before go.
			ALTER TABLE unit_decisions DROP COLUMN IF EXISTS target_hash;
			ALTER TABLE unit_decisions DROP COLUMN IF EXISTS content_hash;

			-- A draft mark names the revision of the source the platform's
			-- latest draft was made against. A mark written before this
			-- version names a text hash, which no revision equals, so it is
			-- cleared: the unit reads as not yet drafted against its source.
			UPDATE unit_decisions SET draft_basis = '' WHERE draft_basis <> '';

			-- The source settlement stamps the revision of the source a
			-- block's status was settled against (__source_settled_revision).
			-- The text hash it stamped before goes; the next settle pass
			-- stamps the revision.
			UPDATE blocks SET properties = (properties::jsonb - '__source_settled_hash')::text
			 WHERE properties LIKE '%"__source_settled_hash"%';
		`,
	},
	{
		Version:     42,
		Description: "an edition write names its unit by the venue's key alone",
		SQL: `
			-- A push sends its decisions and its edition writes under the key
			-- it resolved each block to (Block.Key), so a write no longer
			-- carries the key the checkout's records give the unit beside it.
			ALTER TABLE edition_writers DROP COLUMN IF EXISTS block;
		`,
	},
	{Version: 43, Retired: true, Description: "spent by a migration since removed; never applied again"},
	{
		Version:     44,
		Description: "a project's context objects",
		SQL: `
			-- The objects a project's context is shared through, under the
			-- names the context layout gives them (core/workspace: log/,
			-- blobs/, checkpoints/). An object is created once and never
			-- replaced, so a row is never updated. sha256 is the hex digest of
			-- data; pushed_by is the member whose push created the row.
			CREATE TABLE IF NOT EXISTS context_objects (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name       TEXT NOT NULL,
				data       BYTEA NOT NULL,
				sha256     TEXT NOT NULL,
				pushed_by  TEXT NOT NULL DEFAULT '',
				pushed_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, name)
			);
		`,
	},
	{
		Version:     45,
		Description: "the block history records the basis each translation carried",
		SQL: `
			-- Re-issues version 43, which some databases applied before the
			-- change was lost from main. Every statement is safe to run on a
			-- database that already holds it.
			--
			-- The derivation the edition carried when the row was written
			-- (model.Edition.Derived): the revision of the edition it was
			-- made from (basis) and that edition's key in text form
			-- (basis_from, '' for the edition the document is written in).
			-- Empty on every row written before this version.
			ALTER TABLE block_history ADD COLUMN IF NOT EXISTS basis      TEXT NOT NULL DEFAULT '';
			ALTER TABLE block_history ADD COLUMN IF NOT EXISTS basis_from TEXT NOT NULL DEFAULT '';

			-- A translation's basis lives on its edition, so the ledger holds
			-- no row that carries a basis and nothing else. Such a row would
			-- shadow the derivation the translation records, so the ones a
			-- push or a draft wrote before this version go.
			DELETE FROM unit_decisions
			 WHERE review_state = '' AND status = '' AND decided_by = ''
			   AND note = '' AND assignee = '' AND NOT parked;
		`,
	},
	{
		Version:     46,
		Description: "a project's context key; term candidates leave the review queue",
		SQL: `
			-- context_key is the project key (core/workspace ProjectKey) the
			-- project's context objects carry, bound by the first push that
			-- names one and empty before it.
			ALTER TABLE projects ADD COLUMN IF NOT EXISTS context_key TEXT NOT NULL DEFAULT '';
			-- Name suggestions are kept in the context ledger. The review
			-- queue holds entity reviews alone, and rejected_terms held the
			-- term candidates a reviewer rejected.
			DELETE FROM review_items WHERE type = 'term_candidate';
			DROP TABLE IF EXISTS rejected_terms;
		`,
	},
	{
		Version:     47,
		Description: "the members a project's suggestions are assigned to",
		SQL: `
			-- One row per suggestion of a project's context ledger that a
			-- member is assigned to decide. suggestion_id is the id of the
			-- suggestion's operation, or of one side of a disagreement. An
			-- assignment is team workflow: the ledger records no operation
			-- for it.
			CREATE TABLE IF NOT EXISTS context_assignments (
				project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				suggestion_id TEXT NOT NULL,
				assignee      TEXT NOT NULL,
				assigned_by   TEXT NOT NULL DEFAULT '',
				assigned_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, suggestion_id)
			);
			CREATE INDEX IF NOT EXISTS context_assignments_assignee ON context_assignments (assignee);
		`,
	},
	{
		Version:     48,
		Description: "the findings a project-wide check counted in each item",
		SQL: `
			-- One row per item of a project's stream: what the last
			-- project-wide check at the source locale counted on its blocks.
			-- The Map reads the rows; a project with none has not been
			-- checked yet.
			CREATE TABLE IF NOT EXISTS item_check_tallies (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL DEFAULT 'main',
				item_id    TEXT NOT NULL,
				findings   INTEGER NOT NULL DEFAULT 0,
				fixable    INTEGER NOT NULL DEFAULT 0,
				checked_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, item_id)
			);
		`,
	},
	{
		Version:     49,
		Description: "the review deck's group for each translation waiting for review",
		SQL: `
			-- One row per (block, locale) a review deck has classified: the
			-- group and the facts it was placed by, with the values of the
			-- rows it was read from. A row stands while each of those values
			-- still holds (the translation's updated_at, the source revision,
			-- the pre-review's and the decision's timestamps, the policy) and
			-- for a day at most; the deck classifies a row again otherwise.
			CREATE TABLE IF NOT EXISTS review_deck_facts (
				project_id        TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream            TEXT NOT NULL DEFAULT 'main',
				block_id          TEXT NOT NULL,
				locale            TEXT NOT NULL,
				target_updated_at TIMESTAMPTZ NOT NULL,
				source_revision   TEXT NOT NULL DEFAULT '',
				prereview_at      TIMESTAMPTZ,
				decision_at       TIMESTAMPTZ,
				policy            TEXT NOT NULL DEFAULT '',
				group_rank        INTEGER NOT NULL,
				deck_group        TEXT NOT NULL,
				reason            TEXT NOT NULL DEFAULT '',
				findings          INTEGER NOT NULL DEFAULT 0,
				failing           INTEGER NOT NULL DEFAULT 0,
				term_compliance   TEXT NOT NULL DEFAULT '',
				voice_score       INTEGER,
				voice_bar         INTEGER,
				computed_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, block_id, locale)
			);
		`,
	},
	{
		Version:     50,
		Description: "the project feed's columns on activities, and the events a roll-up row counts",
		SQL: `
			-- The project feed (GET /:ws/:id/feed) reads these. kind is one of
			-- the feed's kinds and empty for a row outside the project feed;
			-- counts holds the entry's typed counts. Rows written before this
			-- version keep kind empty: no backfill.
			ALTER TABLE activities ADD COLUMN IF NOT EXISTS kind        TEXT   NOT NULL DEFAULT '';
			ALTER TABLE activities ADD COLUMN IF NOT EXISTS actor_kind  TEXT   NOT NULL DEFAULT '';
			ALTER TABLE activities ADD COLUMN IF NOT EXISTS session     TEXT   NOT NULL DEFAULT '';
			ALTER TABLE activities ADD COLUMN IF NOT EXISTS locales     TEXT[] NOT NULL DEFAULT '{}';
			ALTER TABLE activities ADD COLUMN IF NOT EXISTS coordinates JSONB  NOT NULL DEFAULT '{}';
			ALTER TABLE activities ADD COLUMN IF NOT EXISTS counts      JSONB  NOT NULL DEFAULT '{}';
			CREATE INDEX IF NOT EXISTS idx_activities_feed
				ON activities(workspace_id, project_id, created_at DESC, id DESC) WHERE kind <> '';

			-- A roll-up row (one per project, actor, language and hour of
			-- review decisions) counts many events. Each event it has counted
			-- is listed here, so a redelivered event is counted once.
			CREATE TABLE IF NOT EXISTS activity_rollup_events (
				event_id    TEXT PRIMARY KEY,
				activity_id TEXT NOT NULL,
				created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
		`,
	},
	{
		Version:     51,
		Description: "the pushes a worker has applied, so a redelivered push job applies once",
		SQL: `
			-- One row per applied push job, written in the transaction that
			-- applies the push. A job redelivered after that transaction
			-- committed finds its row, applies nothing again, and finishes
			-- from the record: what the push stored and the events it owes.
			CREATE TABLE IF NOT EXISTS push_applies (
				job_id     TEXT PRIMARY KEY,
				record     JSONB NOT NULL DEFAULT '{}',
				applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
		`,
	},
	{
		Version:     52,
		Description: "the tool and token a context object was pushed with",
		SQL: `
			-- pushed_tool is the tool whose token pushed the object, and
			-- pushed_token that token's id; pushed_by is then the member who
			-- issued it. Both are empty for an object a person pushed. The
			-- server reads every operation of a tool's segment as the tool's.
			ALTER TABLE context_objects ADD COLUMN IF NOT EXISTS pushed_tool  TEXT NOT NULL DEFAULT '';
			ALTER TABLE context_objects ADD COLUMN IF NOT EXISTS pushed_token TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     53,
		Description: "the findings of each rule in a check tally and in a translation's deck facts",
		SQL: `
			-- rules is a JSON array of rule tallies (store.RuleTally): a
			-- rule id, its subject (a term or a pattern), a message, the
			-- concept, whether it fails, and the count. The review plan
			-- groups exceptions by rule from it. Rows written before this
			-- version hold '[]' until they are counted again: no backfill.
			ALTER TABLE item_check_tallies ADD COLUMN IF NOT EXISTS rules JSONB NOT NULL DEFAULT '[]';
			ALTER TABLE review_deck_facts ADD COLUMN IF NOT EXISTS rules JSONB NOT NULL DEFAULT '[]';
		`,
	},
	{
		Version:     54,
		Description: "the target languages each person follows in a project",
		SQL: `
			-- One row per person and project: the target languages the
			-- person follows there, as a JSON array of locales. The review
			-- inbox lists only these. No row means every language the
			-- person may review; an empty array is a choice to follow none.
			-- user_id names an auth user, which lives in another subsystem,
			-- so it carries no foreign key.
			CREATE TABLE IF NOT EXISTS followed_languages (
				user_id    TEXT NOT NULL,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				locales    JSONB NOT NULL DEFAULT '[]',
				updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (user_id, project_id)
			);
		`,
	},
	{
		Version:     55,
		Description: "context sessions and the cards they hold",
		SQL: `
			-- A context session is one person's pass over a project's
			-- context deck: the cards it dealt (cards), the reach of the
			-- project's terms when it started (reach, concept id to
			-- blocks), and the decisions made in it (decisions). It runs
			-- until ended_at is set or expires_at passes; each decision
			-- moves expires_at on.
			CREATE TABLE IF NOT EXISTS context_sessions (
				id              TEXT PRIMARY KEY,
				project_id      TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				user_id         TEXT NOT NULL,
				cards           JSONB NOT NULL DEFAULT '[]',
				reach           JSONB NOT NULL DEFAULT '{}',
				decisions       JSONB NOT NULL DEFAULT '[]',
				started_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				expires_at      TIMESTAMPTZ NOT NULL,
				ended_at        TIMESTAMPTZ,
				last_decided_at TIMESTAMPTZ
			);
			CREATE INDEX IF NOT EXISTS context_sessions_project ON context_sessions (project_id, started_at);
			-- One row per card a session holds. The key makes a card held
			-- by one session at a time; a row whose session ended or
			-- expired is cleared before the next session takes cards.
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
		Version:     56,
		Description: "index the translations waiting for review",
		SQL: `
			-- The review deck, the review plan and the review inbox read a
			-- language's translations waiting for review: non-empty and not
			-- established. They are a small share of a project's
			-- translations, so a partial index holds just them.
			CREATE INDEX IF NOT EXISTS idx_translations_waiting
				ON translations (project_id, stream, locale, block_id)
				WHERE text <> '' AND COALESCE(target_json->>'status', '') <> 'established';
			-- The planner estimates the share from statistics on the
			-- status expression, kept per partition because a query on one
			-- project reads one partition. Without them it takes nearly
			-- every translation to be waiting and plans for that.
			CREATE STATISTICS IF NOT EXISTS translations_p0_status ON (COALESCE(target_json->>'status', '')) FROM translations_p0;
			CREATE STATISTICS IF NOT EXISTS translations_p1_status ON (COALESCE(target_json->>'status', '')) FROM translations_p1;
			CREATE STATISTICS IF NOT EXISTS translations_p2_status ON (COALESCE(target_json->>'status', '')) FROM translations_p2;
			CREATE STATISTICS IF NOT EXISTS translations_p3_status ON (COALESCE(target_json->>'status', '')) FROM translations_p3;
			CREATE STATISTICS IF NOT EXISTS translations_p4_status ON (COALESCE(target_json->>'status', '')) FROM translations_p4;
			CREATE STATISTICS IF NOT EXISTS translations_p5_status ON (COALESCE(target_json->>'status', '')) FROM translations_p5;
			CREATE STATISTICS IF NOT EXISTS translations_p6_status ON (COALESCE(target_json->>'status', '')) FROM translations_p6;
			CREATE STATISTICS IF NOT EXISTS translations_p7_status ON (COALESCE(target_json->>'status', '')) FROM translations_p7;
			ANALYZE translations;
		`,
	},
	{
		Version:     57,
		Description: "the review plan's snapshots",
		SQL: `
			-- One row per project and stream: the review plan's counts that
			-- read the project's translations (data), taken at computed_at.
			-- The server recomputes a row in the background after changes.
			-- A change bumps dirty_seq and a compute records the sequence it
			-- read at in computed_seq, so a row is due while dirty_seq is the
			-- greater. dirty_at is the last change and first_dirty_at the
			-- first one not yet computed: a row is due once quiet, or once
			-- changed long enough ago. lease_until and lease_token hold the
			-- one compute running for the row. workspace_id and
			-- workspace_slug let a change to a workspace's terms mark its
			-- projects.
			CREATE TABLE IF NOT EXISTS review_plan_snapshots (
				project_id     TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream         TEXT NOT NULL,
				workspace_id   TEXT NOT NULL DEFAULT '',
				workspace_slug TEXT NOT NULL DEFAULT '',
				data           JSONB,
				computed_at    TIMESTAMPTZ,
				computed_seq   BIGINT NOT NULL DEFAULT 0,
				dirty_seq      BIGINT NOT NULL DEFAULT 0,
				dirty_at       TIMESTAMPTZ,
				first_dirty_at TIMESTAMPTZ,
				claimed_at     TIMESTAMPTZ,
				lease_until    TIMESTAMPTZ,
				lease_token    TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (project_id, stream)
			);
			CREATE INDEX IF NOT EXISTS review_plan_snapshots_due
				ON review_plan_snapshots (first_dirty_at) WHERE dirty_seq > computed_seq;
			CREATE INDEX IF NOT EXISTS review_plan_snapshots_workspace
				ON review_plan_snapshots (workspace_id);
		`,
	},
	{
		Version:     58,
		Description: "a revision column on project flow definitions",
		SQL: `
			-- A token the store replaces on every write of a flow. A save
			-- names the revision it was based on and the store refuses it
			-- when the flow has moved on, so a later save never silently
			-- replaces an earlier one. Tokens never repeat, so a flow deleted
			-- and created again under the same id never matches an old save.
			--
			-- Added in the steps that never rewrite the table. This one adds
			-- the column nullable and gives new rows a token by default. Both
			-- statements take ACCESS EXCLUSIVE on flow_definitions for a
			-- catalog change only: no row is read or written. A default on a
			-- column that already exists applies only to rows inserted later.
			ALTER TABLE flow_definitions ADD COLUMN IF NOT EXISTS revision TEXT;
			ALTER TABLE flow_definitions ALTER COLUMN revision SET DEFAULT gen_random_uuid()::text;
		`,
	},
	{
		Version:     59,
		Description: "a revision for each existing project flow definition",
		SQL: `
			-- Gives each row that predates the column a token of its own.
			-- ROW EXCLUSIVE on the table and a row lock on each row it
			-- updates: reads go on, and only a write to the same flow waits.
			UPDATE flow_definitions SET revision = gen_random_uuid()::text WHERE revision IS NULL;
		`,
	},
	{
		Version:     60,
		Description: "a not-null check on flow definition revisions, not yet validated",
		SQL: `
			-- NOT VALID checks new and updated rows only, so adding it reads
			-- no rows: ACCESS EXCLUSIVE for a catalog change.
			ALTER TABLE flow_definitions
				ADD CONSTRAINT flow_definitions_revision_not_null CHECK (revision IS NOT NULL) NOT VALID;
		`,
	},
	{
		Version:     61,
		Description: "validate the flow definition revision check",
		SQL: `
			-- Reads every row under SHARE UPDATE EXCLUSIVE, which lets reads
			-- and writes of the table go on while it scans.
			ALTER TABLE flow_definitions VALIDATE CONSTRAINT flow_definitions_revision_not_null;
		`,
	},
	{
		Version:     62,
		Description: "flow definition revisions are not null",
		SQL: `
			-- With the validated check in place, SET NOT NULL proves the
			-- column from it and scans nothing: ACCESS EXCLUSIVE for a
			-- catalog change. The check is then redundant and is dropped,
			-- also a catalog change.
			ALTER TABLE flow_definitions ALTER COLUMN revision SET NOT NULL;
			ALTER TABLE flow_definitions DROP CONSTRAINT flow_definitions_revision_not_null;
		`,
	},
	{
		Version:     63,
		Description: "the reasons of a review decision",
		SQL: `
			-- The reasons a person chose for a rejection or a correction,
			-- kept beside the note. A column with a constant default is a
			-- catalog change on PostgreSQL 11 and later: ACCESS EXCLUSIVE
			-- for that change only, and no row is rewritten.
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS reasons JSONB NOT NULL DEFAULT '[]';
		`,
	},
	{
		Version:     64,
		Description: "context session holds keyed by the item's parts",
		SQL: `
			-- A hold named its card by one string joined from the item's
			-- kind, profile and id with NUL bytes. PostgreSQL refuses NUL in
			-- text, so no hold was ever written. Each part gets a column of
			-- its own and the key spans them, so no two items share a key.
			-- A session row a failed hold left behind names its cards the
			-- old way, so those go too: a session is a short pass over a
			-- deck, and the next one starts from the deck as it is.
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
		Version:     65,
		Description: "the agent host a review decision was recorded from",
		SQL: `
			-- The agent host whose shell a person declared themselves in to
			-- decide (KAPI_ACTOR=person), kept beside the note rather than
			-- inside it. Rows a released client wrote keep the host inside
			-- the note; they are read that way and not rewritten. A constant
			-- default is a catalog change, and no row is rewritten.
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS agent_host TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     66,
		Description: "the rejections of drafts of a unit's source",
		SQL: `
			-- How many drafts of one source a unit has had turned down: each
			-- rejected draft, and each draft that came back in wording a
			-- reviewer had rejected. The row keeps only the latest decision,
			-- so the count sits beside it with the source revision it counts
			-- for, and a rejection against another source starts it again.
			-- Once it reaches the stop the platform drafts the unit no more.
			-- A constant default is a catalog change, and no row is rewritten.
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS rejection_basis TEXT NOT NULL DEFAULT '';
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS rejection_count INTEGER NOT NULL DEFAULT 0;
		`,
	},
	{
		Version:     67,
		Description: "source approvals proposed by push",
		SQL: `
			-- A source approval a push carried and the venue did not accept
			-- from the pusher is kept as a proposal of kind 'approve': the
			-- durable unit, the revision of the source it blessed, the push
			-- that carried it and whether that push wrote the wording. A
			-- constant default is a catalog change, and no row is rewritten.
			ALTER TABLE proposed_source_changes ADD COLUMN IF NOT EXISTS unit            TEXT NOT NULL DEFAULT '';
			ALTER TABLE proposed_source_changes ADD COLUMN IF NOT EXISTS source_revision TEXT NOT NULL DEFAULT '';
			ALTER TABLE proposed_source_changes ADD COLUMN IF NOT EXISTS push_job_id     TEXT NOT NULL DEFAULT '';
			ALTER TABLE proposed_source_changes ADD COLUMN IF NOT EXISTS wrote_source    BOOLEAN NOT NULL DEFAULT FALSE;
			-- One open approval per unit and revision: a push that carries
			-- the same approval again refreshes the row it filed.
			CREATE UNIQUE INDEX IF NOT EXISTS idx_source_proposals_open_approval
				ON proposed_source_changes(project_id, stream, item_name, unit, source_revision)
				WHERE kind = 'approve' AND status = 'open';
			-- A push asks which of its approvals a reviewer declined, and a
			-- write of a new source revision lapses the open ones, by unit.
			CREATE INDEX IF NOT EXISTS idx_source_proposals_approval_unit
				ON proposed_source_changes(project_id, stream, item_name, unit)
				WHERE kind = 'approve';
		`,
	},
	{
		Version:     68,
		Description: "event claims: one act per consumer and event",
		SQL: `
			-- The event bus delivers an event at least once. A consumer whose
			-- act cannot be repeated safely inserts its row here before it
			-- acts, and a delivery that finds the row skips the act. The
			-- settled time is written once the act has ended; a row that has
			-- none is an act that stopped part way, which is reported rather
			-- than repeated. An act that ended in an error is reported too:
			-- error holds its full text and error_class a short code the act
			-- set, which is all a log line carries. reported_at is set when
			-- the sweeper has reported a row, so each is reported once. A new
			-- table, so no existing row is touched.
			CREATE TABLE IF NOT EXISTS event_claims (
				consumer    TEXT NOT NULL,
				event_id    TEXT NOT NULL,
				claimed_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				settled_at  TIMESTAMPTZ,
				error       TEXT NOT NULL DEFAULT '',
				error_class TEXT NOT NULL DEFAULT '',
				reported_at TIMESTAMPTZ,
				PRIMARY KEY (consumer, event_id)
			);
			CREATE INDEX IF NOT EXISTS idx_event_claims_claimed_at ON event_claims(claimed_at);
			CREATE INDEX IF NOT EXISTS idx_event_claims_unreported ON event_claims(claimed_at)
				WHERE reported_at IS NULL AND (settled_at IS NULL OR error <> '');
		`,
	},
	{
		Version:     69,
		Description: "the audit trail's outbox",
		SQL: `
			-- The audit event a change will publish, written on the change's
			-- own transaction, so the intent to record it commits with the
			-- change. The audit consumer deletes the row when it appends the
			-- event to audit_log; a relay appends what is still here after a
			-- grace period. So the table holds only intents not yet appended,
			-- and an old row is a gap in the trail. created_at is the
			-- database's clock, the one the relay and the gap report read.
			-- payload is the event as JSON in a TEXT column: JSONB refuses an
			-- escaped NUL, which would fail the change it records.
			CREATE TABLE IF NOT EXISTS audit_outbox (
				event_id     TEXT PRIMARY KEY,
				event_type   TEXT NOT NULL,
				project_id   TEXT NOT NULL DEFAULT '',
				workspace_id TEXT NOT NULL DEFAULT '',
				payload      TEXT NOT NULL,
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				-- The relay's failed appends of this intent: how many, the
				-- last error, when it may try again, and when it stopped
				-- trying. A parked intent waits for a person and is listed
				-- by the gap report; the relay passes over it.
				attempts        INTEGER NOT NULL DEFAULT 0,
				last_error      TEXT NOT NULL DEFAULT '',
				next_attempt_at TIMESTAMPTZ,
				parked_at       TIMESTAMPTZ
			);
			CREATE INDEX IF NOT EXISTS idx_audit_outbox_created ON audit_outbox (created_at);

			-- The gap report asks, for each correlation id the change log
			-- holds, whether an audit row names it by request id, causation
			-- id or the correlation id in its data. Requests never write
			-- audit_log: the audit consumer and the relay do, and an insert
			-- that waits on the build is retried.
			CREATE INDEX IF NOT EXISTS idx_audit_log_request ON audit_log (request_id) WHERE request_id <> '';
			CREATE INDEX IF NOT EXISTS idx_audit_log_causation ON audit_log (causation_id) WHERE causation_id <> '';
			CREATE INDEX IF NOT EXISTS idx_audit_log_correlation ON audit_log ((data->>'correlation_id'))
				WHERE data ? 'correlation_id';
		`,
	},
	{
		Version:     70,
		Description: "the server instance that drives a convergence run, and its heartbeat",
		SQL: `
			-- owner is the id of the server process driving a running run,
			-- and heartbeat_at the time that process last renewed it (UTC,
			-- fixed-width RFC3339 with nanoseconds, so the text sorts in time
			-- order). A process sweeps only the running runs whose heartbeat
			-- has expired, so a second task, or the next task of a rolling
			-- deploy, leaves another task's live runs alone. Both columns
			-- default to '', which reads as "no heartbeat": a run written
			-- before this migration is judged by its last_activity instead.
			-- Adding a column with a constant default rewrites no rows.
			ALTER TABLE convergence_runs ADD COLUMN IF NOT EXISTS owner TEXT NOT NULL DEFAULT '';
			ALTER TABLE convergence_runs ADD COLUMN IF NOT EXISTS heartbeat_at TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     71,
		Description: "the recipe's governance document a push carries, per stream",
		SQL: `
			-- One row per stream: the governance document the last push
			-- that carried one wrote (core/project.EncodeGovernance), and
			-- its digest, which the push negotiation compares. A new table,
			-- so no existing row is read or locked.
			CREATE TABLE IF NOT EXISTS project_governance (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL,
				digest     TEXT NOT NULL,
				document   BYTEA NOT NULL,
				pushed_by  TEXT NOT NULL DEFAULT '',
				pushed_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream)
			);
		`,
	},
	{
		Version:     72,
		Description: "the decisions one person recorded, newest first",
		SQL: `
			-- Navigation lists the decisions one person recorded on a
			-- stream, the newest first, a page at a time
			-- (ListUnitDecisionsBy). Without this index the page reads
			-- every decision on the stream to find that person's.
			CREATE INDEX IF NOT EXISTS idx_unit_decisions_decider
				ON unit_decisions(project_id, stream, decided_by, decided_at DESC);
		`,
	},
	{
		Version:     73,
		Description: "the blocks over a limit in a check tally",
		SQL: `
			-- How many of an item's blocks run past a length limit at the
			-- last project-wide check. NULL on a tally recorded before the
			-- column, which counted none, so the map reports the file as
			-- unchecked for limits rather than as within them. Adding a
			-- nullable column rewrites no rows.
			ALTER TABLE item_check_tallies ADD COLUMN IF NOT EXISTS over_limit INTEGER;
		`,
	},
	{
		Version:     74,
		Description: "the claim token and the server mark a context object was written with",
		SQL: `
			-- pushed_claim is the unclaimed project whose claim token
			-- pushed the object, and pushed_server marks an object the
			-- server wrote itself. Server authorship is read from
			-- pushed_server alone, never from the segment's name.
			ALTER TABLE context_objects ADD COLUMN IF NOT EXISTS pushed_claim  TEXT    NOT NULL DEFAULT '';
			ALTER TABLE context_objects ADD COLUMN IF NOT EXISTS pushed_server BOOLEAN NOT NULL DEFAULT FALSE;
			-- No existing row is marked: an object stored with no pusher
			-- before this version may be the server's or a claim token's
			-- forgery, and nothing in the row tells them apart. Such rows
			-- are never admitted; on start the server judges the logs again
			-- and rebuilds the rows of those workspaces from admitted
			-- operations alone (Server.resetUnmarkedRows).
		`,
	},
	{
		Version:     75,
		Description: "the point each file of a stream sits at, for the project map",
		SQL: `
			-- One row per file and axis of the point the file sits at, as
			-- the stream's governance document resolves it, and a row with
			-- the empty axis for every file. A push replaces a stream's rows
			-- whole (blockstore.RefreshItemCoordinates), so the rows are
			-- derived and never migrated: a stream pushed before this
			-- version holds none, and the map resolves each file's point
			-- from the governance document until its next push. New tables,
			-- so no existing row is read or locked.
			CREATE TABLE IF NOT EXISTS item_coordinates (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL,
				collection TEXT NOT NULL,
				document   TEXT NOT NULL,
				axis       TEXT NOT NULL,
				value      TEXT NOT NULL,
				PRIMARY KEY (project_id, stream, collection, document, axis)
			);
			CREATE INDEX IF NOT EXISTS idx_item_coordinates_axis
				ON item_coordinates (project_id, stream, axis, value);
			-- The governance digest a stream's rows were resolved under.
			CREATE TABLE IF NOT EXISTS item_coordinate_state (
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream       TEXT NOT NULL,
				digest       TEXT NOT NULL,
				refreshed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream)
			);
		`,
	},
	{
		Version:     76,
		Description: "block ids and item names compare byte by byte",
		SQL: `
			-- Block ids are mixed-case, and a keyset walk, the review deck and
			-- every listing order blocks by id and item name. Under the
			-- database's collation that order depended on the server: musl
			-- (the CI image) compares bytes, glibc and macOS en_US.UTF-8
			-- compare case-insensitively first. The SQLite store compares
			-- bytes. The C collation on the columns makes every database
			-- order them as SQLite does, in every query and index that reads
			-- them. Equality is unchanged, and a comparison with a column of
			-- the default collation takes the column's C collation, so no
			-- join changes. The indexes on the two columns are rebuilt; the
			-- table is not rewritten.
			ALTER TABLE blocks
				ALTER COLUMN id TYPE TEXT COLLATE "C",
				ALTER COLUMN item_name TYPE TEXT COLLATE "C";
		`,
	},
	{
		Version:     77,
		Description: "the reach of a project's context items",
		SQL: `
			-- How many blocks of a stream use each context item's words, as
			-- counted after the last push and at a session start. The review
			-- deck ranks by it, and counting it on every session start ran a
			-- scan of the stream per card. words_digest names the words
			-- counted, so an item whose words changed is counted again.
			-- Derived state: never part of a concept, the context log or a
			-- pushed file.
			CREATE TABLE IF NOT EXISTS context_reach (
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream       TEXT NOT NULL,
				item_kind    TEXT NOT NULL,
				item_profile TEXT NOT NULL DEFAULT '',
				item_id      TEXT NOT NULL,
				words_digest TEXT NOT NULL,
				blocks       INTEGER NOT NULL,
				counted_at   TIMESTAMPTZ NOT NULL,
				PRIMARY KEY (project_id, stream, item_kind, item_profile, item_id)
			);
		`,
	},
	{
		Version:     78,
		Description: "the block history names the member a push brought a translation in for",
		SQL: `
			-- The member whose push brought in a translation revision the
			-- venue held no row for, whatever the push declared about how it
			-- was written: a tool's or an agent's work they directed, a merge
			-- they made, or wording they sent with no record of its writer.
			-- Separation of duties judges the member as answering for it
			-- (LastTargetAuthors). author stays the person who wrote it by
			-- hand. Empty on every row written before this version.
			ALTER TABLE block_history ADD COLUMN IF NOT EXISTS directed_by TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     79,
		Description: "a trigram index over the plain text of each block and translation",
		SQL: `
			-- One row per block text: the source under the empty locale, and
			-- each translation under its locale column (the edition key, so
			-- a toned target is "nb;tone=formal"). text is the lower-cased
			-- flattening blockstore.BlockTexts reads, as far as SQL can reach
			-- it: text runs, "{equiv}" for a placeholder, "[equiv]" for a
			-- subblock reference. A plural or select picks one branch by name,
			-- which one expression cannot do, so such a text sets nested and
			-- is a candidate for every needle. The index narrows a text search
			-- and the reader verifies every candidate, so a row may hold more
			-- than the reader matches and never less. An empty text has no
			-- row.
			--
			-- Triggers on blocks and translations keep the rows in step with
			-- every write, including a branch copy and a merge, so no write
			-- path has to remember the index. New table, functions and
			-- triggers only: the rows written before this version are filled
			-- by version 80, after the lock CREATE TRIGGER takes here is gone.
			CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

			CREATE TABLE IF NOT EXISTS block_texts (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL,
				block_id   TEXT COLLATE "C" NOT NULL,
				locale     TEXT NOT NULL,
				text       TEXT NOT NULL,
				nested     BOOLEAN NOT NULL DEFAULT FALSE,
				PRIMARY KEY (project_id, stream, block_id, locale)
			);
			CREATE INDEX IF NOT EXISTS idx_block_texts_trgm
				ON block_texts USING gin (text public.gin_trgm_ops);
			CREATE INDEX IF NOT EXISTS idx_block_texts_nested
				ON block_texts (project_id, stream, block_id) WHERE nested;

			-- The run array, or an empty array for anything that is not one:
			-- a nil run slice marshals to null, a target with no runs has no
			-- key, and an unreadable source must not fail the write that
			-- carries it. plpgsql rather than SQL: a SQL function is inlined,
			-- and the planner folds the cast of a constant argument before the
			-- CASE that guards it is evaluated.
			CREATE OR REPLACE FUNCTION block_text_runs(raw TEXT) RETURNS JSONB
			LANGUAGE plpgsql STABLE PARALLEL SAFE AS $fn$
			BEGIN
				IF raw IS NULL OR NOT pg_input_is_valid(raw, 'jsonb') THEN
					RETURN '[]'::jsonb;
				END IF;
				RETURN block_text_runs(raw::jsonb);
			END
			$fn$;
			CREATE OR REPLACE FUNCTION block_text_runs(runs JSONB) RETURNS JSONB
			LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $fn$
				SELECT CASE WHEN jsonb_typeof(runs) = 'array' THEN runs ELSE '[]'::jsonb END
			$fn$;

			-- The lower-cased plain text of a run array. Text runs serialize
			-- flat ({"text":"literal"}); every other kind nests under its own
			-- discriminator. WITH ORDINALITY keeps document order, so a needle
			-- straddling two runs is found.
			CREATE OR REPLACE FUNCTION block_text_flat(runs JSONB) RETURNS TEXT
			LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $fn$
				SELECT lower(COALESCE(string_agg(CASE
						WHEN r->>'text' IS NOT NULL THEN r->>'text'
						WHEN r->'ph' IS NOT NULL THEN '{' || COALESCE(r->'ph'->>'equiv', '') || '}'
						WHEN r->'sub' IS NOT NULL THEN '[' || COALESCE(r->'sub'->>'equiv', '') || ']'
						ELSE '' END, '' ORDER BY ord), ''))
				FROM jsonb_array_elements(runs) WITH ORDINALITY AS e(r, ord)
			$fn$;

			-- Whether a run array holds a plural or a select.
			CREATE OR REPLACE FUNCTION block_text_nested(runs JSONB) RETURNS BOOLEAN
			LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $fn$
				SELECT EXISTS (SELECT 1 FROM jsonb_array_elements(runs) AS n(r)
					WHERE r->'plural' IS NOT NULL OR r->'select' IS NOT NULL)
			$fn$;

			-- Writes one text row, or removes it when there is no text.
			CREATE OR REPLACE FUNCTION block_text_put(p TEXT, s TEXT, b TEXT, l TEXT, runs JSONB) RETURNS VOID
			LANGUAGE plpgsql AS $fn$
			DECLARE
				t TEXT := block_text_flat(runs);
				n BOOLEAN := block_text_nested(runs);
			BEGIN
				IF t = '' AND NOT n THEN
					DELETE FROM block_texts
						WHERE project_id = p AND stream = s AND block_id = b AND locale = l;
					RETURN;
				END IF;
				INSERT INTO block_texts (project_id, stream, block_id, locale, text, nested)
					VALUES (p, s, b, l, t, n)
					ON CONFLICT (project_id, stream, block_id, locale)
					DO UPDATE SET text = EXCLUDED.text, nested = EXCLUDED.nested;
			END
			$fn$;

			-- A block's row is its source text. Deleting a block removes that
			-- row only: each translation has a row of its own, removed with
			-- the translation. An update that leaves the text and the key alone
			-- (a status, a position, an access level) changes nothing here.
			CREATE OR REPLACE FUNCTION block_texts_of_block() RETURNS TRIGGER
			LANGUAGE plpgsql AS $fn$
			BEGIN
				IF TG_OP = 'UPDATE'
				   AND OLD.source_json IS NOT DISTINCT FROM NEW.source_json
				   AND OLD.project_id = NEW.project_id AND OLD.stream = NEW.stream
				   AND OLD.id = NEW.id THEN
					RETURN NULL;
				END IF;
				IF TG_OP <> 'INSERT' THEN
					DELETE FROM block_texts
						WHERE project_id = OLD.project_id AND stream = OLD.stream
						  AND block_id = OLD.id AND locale = '';
				END IF;
				IF TG_OP <> 'DELETE' THEN
					PERFORM block_text_put(NEW.project_id, NEW.stream, NEW.id, '', block_text_runs(NEW.source_json));
				END IF;
				RETURN NULL;
			END
			$fn$;

			CREATE OR REPLACE FUNCTION block_texts_of_translation() RETURNS TRIGGER
			LANGUAGE plpgsql AS $fn$
			BEGIN
				IF TG_OP = 'UPDATE'
				   AND OLD.target_json->'runs' IS NOT DISTINCT FROM NEW.target_json->'runs'
				   AND OLD.project_id = NEW.project_id AND OLD.stream = NEW.stream
				   AND OLD.block_id = NEW.block_id AND OLD.locale = NEW.locale THEN
					RETURN NULL;
				END IF;
				IF TG_OP <> 'INSERT' THEN
					DELETE FROM block_texts
						WHERE project_id = OLD.project_id AND stream = OLD.stream
						  AND block_id = OLD.block_id AND locale = OLD.locale;
				END IF;
				IF TG_OP <> 'DELETE' THEN
					PERFORM block_text_put(NEW.project_id, NEW.stream, NEW.block_id, NEW.locale,
						block_text_runs(NEW.target_json->'runs'));
				END IF;
				RETURN NULL;
			END
			$fn$;

			-- No WHEN clause: a column a trigger's WHEN names cannot change
			-- type, and replaying the baselines over a built schema alters
			-- blocks.id (version 76). The functions return early instead.
			CREATE OR REPLACE TRIGGER block_texts_block
				AFTER INSERT OR UPDATE OR DELETE ON blocks
				FOR EACH ROW EXECUTE FUNCTION block_texts_of_block();
			CREATE OR REPLACE TRIGGER block_texts_translation
				AFTER INSERT OR UPDATE OR DELETE ON translations
				FOR EACH ROW EXECUTE FUNCTION block_texts_of_translation();
		`,
	},
	{
		Version:     80,
		Description: "the text index filled for the blocks and translations written before it",
		SQL: `
			-- Reads blocks and translations under ACCESS SHARE, so writes go
			-- on while it runs, and the triggers of version 79 index each
			-- one. A row a concurrent write indexed first keeps that write's
			-- text (DO NOTHING); a write after this insert replaces it. A row
			-- filled for a block deleted meanwhile is never read: a search
			-- joins every candidate to its block.
			INSERT INTO block_texts (project_id, stream, block_id, locale, text, nested)
			SELECT project_id, stream, id, '', t, n
			FROM (SELECT project_id, stream, id,
					block_text_flat(block_text_runs(source_json)) AS t,
					block_text_nested(block_text_runs(source_json)) AS n
				FROM blocks) b
			WHERE t <> '' OR n
			ON CONFLICT (project_id, stream, block_id, locale) DO NOTHING;

			INSERT INTO block_texts (project_id, stream, block_id, locale, text, nested)
			SELECT project_id, stream, block_id, locale, t, n
			FROM (SELECT project_id, stream, block_id, locale,
					block_text_flat(block_text_runs(target_json->'runs')) AS t,
					block_text_nested(block_text_runs(target_json->'runs')) AS n
				FROM translations) tr
			WHERE t <> '' OR n
			ON CONFLICT (project_id, stream, block_id, locale) DO NOTHING;
		`,
	},
	{
		Version:     81,
		Description: "the convergence runs paused on an AI outage",
		SQL: `
			-- A run the platform's AI outage paused waits in state 'paused'
			-- until the outage ends; every server asks for them on each tick,
			-- so they are indexed apart from the rest. The index is empty
			-- while nothing is paused.
			CREATE INDEX IF NOT EXISTS idx_convergence_runs_paused
				ON convergence_runs(project_id) WHERE state = 'paused';
		`,
	},
	{
		Version:     82,
		Description: "pull request impact heads: the latest head each pull request's report runs for",
		SQL: `
			-- One row per pull request the impact report covers, holding the
			-- head commit of its latest push. A report run for any other head
			-- has been superseded and stops, whichever server instance runs it.
			-- comment_id is the report comment the server created, the only
			-- comment it edits (0 until it writes one). The row is deleted
			-- when the pull request closes.
			CREATE TABLE IF NOT EXISTS pr_impact_heads (
				repo       TEXT NOT NULL,
				pr_number  INTEGER NOT NULL,
				head_sha   TEXT NOT NULL,
				comment_id BIGINT NOT NULL DEFAULT 0,
				updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (repo, pr_number)
			);
		`,
	},
	{
		Version:     83,
		Description: "the pushes a project's runs have derived from",
		SQL: `
			-- One row per project and stream: how many completed pushes have
			-- landed on it (pushed), and how many of those a run had seen when
			-- it last derived (derived). A run that ends with pushed ahead of
			-- derived missed a push that joined it, and a follow-up run starts.
			-- Counters rather than times, so no clock is compared.
			CREATE TABLE IF NOT EXISTS convergence_pushes (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL,
				pushed     BIGINT NOT NULL DEFAULT 0,
				derived    BIGINT NOT NULL DEFAULT 0,
				PRIMARY KEY (project_id, stream)
			);
		`,
	},
	{
		Version:     84,
		Description: "one running convergence run per project and stream",
		SQL: `
			-- A run converges one stream, so the one-run guard is per stream:
			-- a run on a branch leaves main and every other branch free. Rows
			-- written before runs were scoped carry '' for main.
			UPDATE convergence_runs SET stream = 'main' WHERE stream = '';
			DROP INDEX IF EXISTS idx_convergence_runs_one_active;
			CREATE UNIQUE INDEX IF NOT EXISTS idx_convergence_runs_one_active_stream
				ON convergence_runs(project_id, stream) WHERE state = 'running';
		`,
	},
	{
		Version:     85,
		Description: "the needs-work set of server convergence",
		SQL: `
			-- One row per stream, item and language that needs machine work
			-- (#4398). An empty item is every item of the stream, an empty
			-- locale every target language. A mark bumps generation; a derive
			-- copies it to read_generation; a run that ends deletes the rows it
			-- read unchanged. A stream's unread pushes carry over as a mark of
			-- the whole stream.
			CREATE TABLE IF NOT EXISTS convergence_work (
				project_id      TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream          TEXT NOT NULL,
				item            TEXT NOT NULL DEFAULT '',
				locale          TEXT NOT NULL DEFAULT '',
				kind            TEXT NOT NULL DEFAULT 'draft',
				generation      BIGINT NOT NULL DEFAULT 1,
				read_generation BIGINT NOT NULL DEFAULT 0,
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
	}, {
		Version:     86,
		Description: "the translations a release tag pins",
		SQL: `
			-- A release tag holds a copy of its stream's translated blocks as
			-- they stood when it was made, so a pull at the tag gives the same
			-- translations however the stream moves on. The copy is taken
			-- from blocks and translations, and nothing reads it but a pull
			-- at the tag: compacting the change log or rewriting a block
			-- leaves it as it was. Tags made before this version hold no copy
			-- (snapshot is false), and a pull at one is refused.
			ALTER TABLE stream_tags ADD COLUMN IF NOT EXISTS snapshot BOOLEAN NOT NULL DEFAULT FALSE;

			CREATE TABLE IF NOT EXISTS tag_blocks (
				tag_id          TEXT NOT NULL REFERENCES stream_tags(id) ON DELETE CASCADE,
				seq             BIGINT NOT NULL,
				id              TEXT NOT NULL,
				project_id      TEXT NOT NULL,
				item_name       TEXT NOT NULL DEFAULT '',
				source_id       TEXT NOT NULL DEFAULT '',
				name            TEXT NOT NULL DEFAULT '',
				type            TEXT NOT NULL DEFAULT '',
				mime_type       TEXT NOT NULL DEFAULT '',
				translatable    BOOLEAN NOT NULL DEFAULT TRUE,
				content_hash    TEXT NOT NULL DEFAULT '',
				context_hash    TEXT NOT NULL DEFAULT '',
				source_revision TEXT NOT NULL DEFAULT '',
				source_json     TEXT NOT NULL DEFAULT '[]',
				properties      TEXT NOT NULL DEFAULT '{}',
				overlays        JSONB NOT NULL DEFAULT '[]'::jsonb,
				stored_at       TIMESTAMPTZ NOT NULL,
				updated_at      TIMESTAMPTZ NOT NULL,
				PRIMARY KEY (tag_id, seq),
				UNIQUE (tag_id, id)
			);

			CREATE TABLE IF NOT EXISTS tag_translations (
				tag_id      TEXT NOT NULL REFERENCES stream_tags(id) ON DELETE CASCADE,
				block_id    TEXT NOT NULL,
				locale      TEXT NOT NULL,
				target_json JSONB NOT NULL DEFAULT '{}'::jsonb,
				PRIMARY KEY (tag_id, block_id, locale)
			);
		`,
	},
	{
		Version:     87,
		Description: "convergence work states and draft attempts",
		SQL: `
			-- A row of the needs-work set is needs_work or needs_person
			-- (#4398). attempts counts the drafts of an item and language that
			-- left it owing work, against the source it holds now: a mark from
			-- a source change bumps source_generation and resets them. After
			-- three the row is needs_person, and runs leave it to a person.
			ALTER TABLE convergence_work ADD COLUMN IF NOT EXISTS state TEXT NOT NULL DEFAULT 'needs_work';
			ALTER TABLE convergence_work ADD COLUMN IF NOT EXISTS attempts INTEGER NOT NULL DEFAULT 0;
			ALTER TABLE convergence_work ADD COLUMN IF NOT EXISTS source_generation BIGINT NOT NULL DEFAULT 0;
			ALTER TABLE convergence_work ADD COLUMN IF NOT EXISTS updated_at TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     88,
		Description: "convergence work holds replace paused runs",
		SQL: `
			-- A gate that refuses work (the platform's AI outage, credits, the
			-- monthly AI quota) holds the rows of the needs-work set with its
			-- reason, instead of pausing the run (#4398). A release moves them
			-- back to needs_work.
			ALTER TABLE convergence_work ADD COLUMN IF NOT EXISTS hold_reason TEXT NOT NULL DEFAULT '';
			CREATE INDEX IF NOT EXISTS idx_convergence_work_held
				ON convergence_work (hold_reason, marked_at) WHERE state = 'held';
			-- A paused run's stream holds its work on the outage, and the run
			-- ends parked: the outage monitor releases the stream, and a new
			-- run derives it.
			INSERT INTO convergence_work (project_id, stream, item, locale, kind, generation, read_generation,
				marked_at, updated_at, state, hold_reason)
			SELECT DISTINCT project_id, CASE WHEN stream = '' THEN 'main' ELSE stream END, '', '', 'draft', 1, 1,
				created_at, created_at, 'held', 'ai_unavailable'
			FROM convergence_runs WHERE state = 'paused'
			ON CONFLICT (project_id, stream, item, locale) DO UPDATE SET
				state = 'held', hold_reason = 'ai_unavailable';
			UPDATE convergence_runs SET state = 'parked' WHERE state = 'paused';
			UPDATE convergence_runs SET state = 'canceled' WHERE state = 'superseded';
			DROP INDEX IF EXISTS idx_convergence_runs_paused;
		`,
	},
	{
		Version:     89,
		Description: "convergence stream leases",
		SQL: `
			-- One server at a time works a stream of a project (#4398): it
			-- holds the stream's lease while it works, and the next server
			-- takes an expired lease and adopts the run view left open.
			CREATE TABLE IF NOT EXISTS convergence_streams (
				project_id     TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream         TEXT NOT NULL,
				lease_owner    TEXT NOT NULL DEFAULT '',
				lease_until    TEXT NOT NULL DEFAULT '',
				last_active_at TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (project_id, stream)
			);
			-- The target languages a converge-now asked for, so the server
			-- that works the view converges those.
			ALTER TABLE convergence_runs ADD COLUMN IF NOT EXISTS locales TEXT NOT NULL DEFAULT '';
			-- The reconciler rederives every main stream that converges on
			-- push once.
			INSERT INTO convergence_work (project_id, stream, item, locale, kind, generation, read_generation)
			SELECT id, 'main', '', '', 'check', 1, 0 FROM projects WHERE converge_policy <> 'manual'
			ON CONFLICT (project_id, stream, item, locale) DO NOTHING;
		`,
	},
	{
		Version:     90,
		Description: "convergence stream full passes; drop the run heartbeat",
		SQL: `
			-- A view of a stream derives the items its marks name (#4398).
			-- full_pass_at is when a view last derived the whole stream, the
			-- slow safety net for work no mark names.
			ALTER TABLE convergence_streams ADD COLUMN IF NOT EXISTS full_pass_at TEXT NOT NULL DEFAULT '';
			-- Stream leases replaced the run heartbeat; no server reads it.
			ALTER TABLE convergence_runs DROP COLUMN IF EXISTS owner;
			ALTER TABLE convergence_runs DROP COLUMN IF EXISTS heartbeat_at;
		`,
	},
	{
		Version:     91,
		Description: "convergence work rows a recheck failed",
		SQL: `
			-- A check mark whose recheck failed becomes a draft mark
			-- (#4398), and check_failed says so: the draft job of the item
			-- and language redrafts the targets that fail the checks at their
			-- point, beside the ones it owes for any other reason.
			ALTER TABLE convergence_work ADD COLUMN IF NOT EXISTS check_failed BOOLEAN NOT NULL DEFAULT FALSE;
		`,
	},
	{
		Version:     92,
		Description: "convergence stream activity",
		SQL: `
			-- What each view of a stream did, kept until the stream goes
			-- quiet (#4398). The reconciler then publishes the stream's work,
			-- item and language events and one summary for the whole quiet
			-- period, and deletes the rows it summarized.
			CREATE TABLE IF NOT EXISTS convergence_activity (
				id         TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL,
				at         TEXT NOT NULL,
				data       TEXT NOT NULL DEFAULT ''
			);
			CREATE INDEX IF NOT EXISTS idx_convergence_activity_stream ON convergence_activity (project_id, stream, at);
			-- Each target language's state on the stream when it last went
			-- quiet, so the next summary says which languages passed and
			-- which fell behind.
			ALTER TABLE convergence_streams ADD COLUMN IF NOT EXISTS languages TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     93,
		Description: "convergence stream covered languages",
		SQL: `
			-- The target languages a whole-stream derive of the stream has
			-- answered for, as a JSON array (#4503). A target language
			-- outside it has never been derived: it reads behind, never
			-- passed, and the stream's next view derives the whole stream.
			ALTER TABLE convergence_streams ADD COLUMN IF NOT EXISTS covered_languages TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     94,
		Description: "stream kinds",
		SQL: `
			-- A pull request's preview push lands in an overlay stream
			-- (#4487), which no AI provider drafts. Main and branch streams
			-- keep the empty kind.
			ALTER TABLE streams ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     95,
		Description: "decision review provenance",
		SQL: `
			-- Who decided a record through an authenticated review action,
			-- as the server recorded it, and when by the server's clock. Any
			-- other write of the record clears both, so decided_by, which a
			-- push names, is never the only word on who decided (#4487).
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS reviewed_by TEXT NOT NULL DEFAULT '';
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS reviewed_at TIMESTAMPTZ;
		`,
	},
	{
		Version:     96,
		Description: "connector deliveries",
		SQL: `
			-- A client's file delivery through a forge connector runs off the
			-- request that carried it. Its row is how any server instance
			-- answers the client polling for the result. state is running,
			-- done or failed; outcome is opened, updated or unchanged once
			-- done; refused marks a failure the request itself caused. The
			-- timestamps are fixed-width UTC text, so one store scans and
			-- compares them alike on PostgreSQL and SQLite.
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
			-- A connector runs one delivery at a time.
			CREATE UNIQUE INDEX IF NOT EXISTS idx_connector_deliveries_running
				ON connector_deliveries (workspace_id, connector_id) WHERE state = 'running';
		`,
	},
	{
		Version:     97,
		Description: "overlay pending carries",
		SQL: `
			-- A reviewer's decision in a merged pull request's overlay on
			-- content main does not hold yet, kept until main's push brings
			-- the content and main takes the decision, or until it expires
			-- (#4487). held_at is the database's clock, which the expiry
			-- compares against. claimed_until is set while a pass judges the
			-- record, so two passes never judge it at once; a record held
			-- again has a new held_at and no claim.
			CREATE TABLE IF NOT EXISTS overlay_pending_carries (
				project_id      TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				item_name       TEXT NOT NULL,
				unit            TEXT NOT NULL,
				variant         TEXT NOT NULL,
				overlay         TEXT NOT NULL DEFAULT '',
				revision        TEXT NOT NULL DEFAULT '',
				source_revision TEXT NOT NULL DEFAULT '',
				review_state    TEXT NOT NULL DEFAULT '',
				status          TEXT NOT NULL DEFAULT '',
				note            TEXT NOT NULL DEFAULT '',
				reviewed_by     TEXT NOT NULL,
				reviewed_at     TIMESTAMPTZ NOT NULL,
				held_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
				claimed_until   TIMESTAMPTZ,
				PRIMARY KEY (project_id, item_name, unit, variant)
			);
			CREATE INDEX IF NOT EXISTS idx_overlay_pending_carries_held ON overlay_pending_carries (held_at);
		`,
	},
	{
		Version:     98,
		Description: "query statistics",
		SQL: `
			-- pg_stat_statements keeps each query's calls and total time,
			-- which names the query behind a slow database. It counts only
			-- when the server preloads the library (RDS does, through the
			-- parameter group). Diagnostics are optional: a role that may not
			-- create the extension, or a server without it, leaves it out and
			-- the migration still applies. Another session creating it at the
			-- same moment is the same outcome.
			DO $$
			BEGIN
				CREATE EXTENSION IF NOT EXISTS pg_stat_statements WITH SCHEMA public;
			EXCEPTION
				WHEN insufficient_privilege OR undefined_file OR feature_not_supported
					OR unique_violation OR duplicate_object THEN
					RAISE NOTICE 'pg_stat_statements not created: %', SQLERRM;
			END
			$$;
		`,
	},
	{
		Version:     99,
		Description: "block ids and item names sort as blocks does",
		SQL: `
			-- A block id or item name compares with blocks.id and
			-- blocks.item_name, which sort in "C". A comparison across two
			-- collations can use no index, so a join of this column with
			-- blocks scanned the table once per row. Changing only the
			-- collation rewrites no table; the indexes that hold the column
			-- are rebuilt. lock_timeout lets the migration fail, and the
			-- next start retry it, rather than queue every query behind
			-- the lock while a long one runs.
			SET LOCAL lock_timeout = '10s';
			ALTER TABLE IF EXISTS translations ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS annotations ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS overlays_ext ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS block_history ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS items ALTER COLUMN name TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS unit_decisions ALTER COLUMN item_name TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS change_log ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS change_log_archive ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS review_deck_facts ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS ship_verdicts ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS edition_writers ALTER COLUMN item_name TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS pre_reviews ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS overlay_pending_carries ALTER COLUMN item_name TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS version_blocks ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS assets ALTER COLUMN item_name TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS block_asset_refs ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS proposed_source_changes ALTER COLUMN item_name TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS proposed_source_changes ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS tag_blocks ALTER COLUMN item_name TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS tag_translations ALTER COLUMN block_id TYPE TEXT COLLATE "C";
		`,
	},
	{
		Version:     100,
		Description: "delivery bars",
		SQL: `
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
		Version:     101,
		Description: "when the review deck sorter last swept",
		SQL: `
			-- One row: when a server last started and last finished a sweep
			-- of every project's review deck. Every server task runs the
			-- sorter, and the advisory lock keeps two sweeps from running at
			-- once; this row keeps a task from repeating a sweep another task
			-- has just finished, as each new task of a deploy otherwise does.
			-- Times are the database's clock, the one every task compares.
			CREATE TABLE IF NOT EXISTS review_deck_sorter (
				id          SMALLINT PRIMARY KEY CHECK (id = 1),
				started_at  TIMESTAMPTZ,
				finished_at TIMESTAMPTZ
			);
			INSERT INTO review_deck_sorter (id) VALUES (1) ON CONFLICT (id) DO NOTHING;
		`,
	},
	{
		Version:     102,
		Description: "an index of the rejected review decisions",
		SQL: `
			-- Every translation batch reads the rejected decisions of its
			-- language to tell the draft what a reviewer turned down. Without
			-- an index the read visits every decision of the stream; this one
			-- holds only the rejected rows, which are few.
			CREATE INDEX IF NOT EXISTS idx_unit_decisions_rejected
				ON unit_decisions(project_id, stream, variant)
				WHERE review_state = 'rejected';
		`,
	},
	{
		Version:     103,
		Description: "the transaction that last wrote each decision",
		SQL: `
			-- The id of the transaction that last inserted or updated each
			-- ledger row. A pull asks for the rows written at or after a
			-- position (PostgresStore.ListUnitDecisionsSince), so a client
			-- that holds the ledger is sent what changed rather than the
			-- whole of it on every page. A trigger sets it on every write,
			-- so no write path has to remember it. Rows written before this
			-- version hold 0, which only a read of the whole ledger returns,
			-- and every client reads the whole ledger before it holds a
			-- position. Adding a column with a constant default rewrites no
			-- rows.
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS written_xid xid8 NOT NULL DEFAULT '0';

			CREATE OR REPLACE FUNCTION unit_decisions_written_xid() RETURNS trigger
			LANGUAGE plpgsql AS $fn$
			BEGIN
				NEW.written_xid := pg_current_xact_id();
				RETURN NEW;
			END
			$fn$;
			DROP TRIGGER IF EXISTS unit_decisions_written_xid ON unit_decisions;
			CREATE TRIGGER unit_decisions_written_xid
				BEFORE INSERT OR UPDATE ON unit_decisions
				FOR EACH ROW EXECUTE FUNCTION unit_decisions_written_xid();

			CREATE INDEX IF NOT EXISTS idx_unit_decisions_written
				ON unit_decisions (project_id, stream, written_xid);
		`,
	},
	{
		Version:     104,
		Description: "the transaction that last wrote each row a review deck reads",
		SQL: `
			-- The id of the transaction that last inserted or updated each
			-- row a review deck's freshness reads, as unit_decisions records
			-- it (version 103). A deck whose scan for translations to
			-- classify found none remembers the position the scan read from,
			-- and the next request checks, from these indexes, that no row
			-- was written at or after it before it scans again
			-- (PostgresStore.UnclassifiedReview). A trigger sets the column
			-- on every write, so no write path has to remember it. Rows
			-- written before this version hold 0. Adding a column with a
			-- constant default rewrites no rows.
			CREATE OR REPLACE FUNCTION stamp_written_xid() RETURNS trigger
			LANGUAGE plpgsql AS $fn$
			BEGIN
				NEW.written_xid := pg_current_xact_id();
				RETURN NEW;
			END
			$fn$;

			ALTER TABLE translations ADD COLUMN IF NOT EXISTS written_xid xid8 NOT NULL DEFAULT '0';
			DROP TRIGGER IF EXISTS translations_written_xid ON translations;
			CREATE TRIGGER translations_written_xid
				BEFORE INSERT OR UPDATE ON translations
				FOR EACH ROW EXECUTE FUNCTION stamp_written_xid();
			CREATE INDEX IF NOT EXISTS idx_translations_written ON translations (project_id, stream, written_xid);

			ALTER TABLE blocks ADD COLUMN IF NOT EXISTS written_xid xid8 NOT NULL DEFAULT '0';
			DROP TRIGGER IF EXISTS blocks_written_xid ON blocks;
			CREATE TRIGGER blocks_written_xid
				BEFORE INSERT OR UPDATE ON blocks
				FOR EACH ROW EXECUTE FUNCTION stamp_written_xid();
			CREATE INDEX IF NOT EXISTS idx_blocks_written ON blocks (project_id, stream, written_xid);

			ALTER TABLE items ADD COLUMN IF NOT EXISTS written_xid xid8 NOT NULL DEFAULT '0';
			DROP TRIGGER IF EXISTS items_written_xid ON items;
			CREATE TRIGGER items_written_xid
				BEFORE INSERT OR UPDATE ON items
				FOR EACH ROW EXECUTE FUNCTION stamp_written_xid();
			CREATE INDEX IF NOT EXISTS idx_items_written ON items (project_id, stream, written_xid);

			ALTER TABLE pre_reviews ADD COLUMN IF NOT EXISTS written_xid xid8 NOT NULL DEFAULT '0';
			DROP TRIGGER IF EXISTS pre_reviews_written_xid ON pre_reviews;
			CREATE TRIGGER pre_reviews_written_xid
				BEFORE INSERT OR UPDATE ON pre_reviews
				FOR EACH ROW EXECUTE FUNCTION stamp_written_xid();
			CREATE INDEX IF NOT EXISTS idx_pre_reviews_written ON pre_reviews (project_id, stream, written_xid);

			ALTER TABLE review_deck_facts ADD COLUMN IF NOT EXISTS written_xid xid8 NOT NULL DEFAULT '0';
			DROP TRIGGER IF EXISTS review_deck_facts_written_xid ON review_deck_facts;
			CREATE TRIGGER review_deck_facts_written_xid
				BEFORE INSERT OR UPDATE ON review_deck_facts
				FOR EACH ROW EXECUTE FUNCTION stamp_written_xid();
			CREATE INDEX IF NOT EXISTS idx_review_deck_facts_written ON review_deck_facts (project_id, stream, written_xid);
		`,
	},
	{
		Version:     105,
		Description: "the transaction that created each context object",
		SQL: `
			-- The id of the transaction that created each context object, as
			-- unit_decisions records it (version 103). A context pull asks
			-- for the names created at or after a position
			-- (PostgresStore.ListContextObjectsSince), so a client with
			-- nothing to read is not sent every name the project holds. A
			-- trigger sets it on every insert, so a server of an earlier
			-- release that still writes during a deploy stamps its rows too.
			-- Rows written before this version hold 0, which only a read of
			-- every name returns, and every client reads those before it
			-- holds a position. Adding a column with a constant default
			-- rewrites no rows.
			ALTER TABLE context_objects ADD COLUMN IF NOT EXISTS written_xid xid8 NOT NULL DEFAULT '0';
			DROP TRIGGER IF EXISTS context_objects_written_xid ON context_objects;
			CREATE TRIGGER context_objects_written_xid
				BEFORE INSERT OR UPDATE ON context_objects
				FOR EACH ROW EXECUTE FUNCTION stamp_written_xid();
			CREATE INDEX IF NOT EXISTS idx_context_objects_written ON context_objects (project_id, written_xid);
		`,
	},
	{
		Version:     106,
		Description: "when each decision's verdict was recorded",
		SQL: `
			-- When the record's verdict (status, review state, revision,
			-- basis) last changed, by the server's clock. updated_at moves
			-- with any write to the row, a draft mark or a note among them,
			-- so it cannot say which of two verdicts is later. A push states
			-- the verdict time it last read, and its verdict is taken only
			-- while that is still the record's. Rows written before this
			-- version hold NULL: no time is known for their verdict, and an
			-- approval never replaces a rejection of the same wording on
			-- such a row. Adding a nullable column rewrites no rows.
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS verdict_at TIMESTAMPTZ;
		`,
	},
	{
		Version:     107,
		Description: "retired items",
		SQL: `
			-- When a push from main found the item's source file gone. Set
			-- on main only; the content of a retired item is held under the
			-- reserved stream value the streams table refuses below
			-- (bowrain/store/retire.go). A nullable column with no default
			-- rewrites no row, and a server of the previous release reads and
			-- writes the table unchanged.
			--
			-- Both statements need a moment alone with their table. Each
			-- try waits one second for it and then gives way, so the queries
			-- queued behind the lock run between tries; a busy table costs
			-- this start some seconds rather than failing it. After thirty
			-- tries the migration fails with nothing applied, and the next
			-- start begins again.
			DO $$
			BEGIN
				FOR attempt IN 1..30 LOOP
					BEGIN
						SET LOCAL lock_timeout = '1s';
						ALTER TABLE items ADD COLUMN IF NOT EXISTS retired_at TIMESTAMPTZ;
						ALTER TABLE streams DROP CONSTRAINT IF EXISTS streams_name_not_reserved;
						ALTER TABLE streams ADD CONSTRAINT streams_name_not_reserved
							CHECK (name <> '` + platstore.StreamRetired + `') NOT VALID;
						RETURN;
					EXCEPTION WHEN lock_not_available THEN
						IF attempt = 30 THEN
							RAISE;
						END IF;
					END;
					PERFORM pg_sleep(0.5);
				END LOOP;
			END
			$$;
		`,
	},
	{
		Version:     108,
		Description: "the account each writer id of a project's log belongs to",
		SQL: `
			-- The account that holds each writer id of a project's log: the
			-- member (holder_user) or, before anyone signed in, the claim
			-- token of an unclaimed project (holder_claim). A put of a
			-- segment inserts the row on the transaction that stores it, so
			-- of two first pushes under one writer id the second finds the
			-- first one's row. The server's own writer id has no row.
			CREATE TABLE IF NOT EXISTS context_writers (
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				writer       TEXT NOT NULL,
				holder_user  TEXT NOT NULL DEFAULT '',
				holder_claim TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (project_id, writer)
			);
			-- The member who redeemed the claim of an unclaimed project, keyed
			-- by the project, which is the claim's id. That member takes over
			-- the writer ids the claim token held. A claim token is redeemed
			-- once, and the row goes with the project, so a project created
			-- later under the same id starts with no redeemer.
			CREATE TABLE IF NOT EXISTS context_claim_redeemers (
				project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
				user_id    TEXT NOT NULL
			);
			-- Each writer id already in a log is held by the account that
			-- pushed its earliest stamped segment. The order rests on what the
			-- server recorded at the push (pushed_at, then the writing
			-- transaction), never on a segment's name, which the client
			-- chooses.
			INSERT INTO context_writers (project_id, writer, holder_user, holder_claim)
			SELECT DISTINCT ON (o.project_id, w.writer)
				o.project_id, w.writer, o.pushed_by, CASE WHEN o.pushed_by <> '' THEN '' ELSE o.pushed_claim END
			FROM context_objects o
			CROSS JOIN LATERAL (SELECT split_part(o.name, '/', 2) AS writer) w
			WHERE starts_with(o.name, 'log/') AND NOT o.pushed_server
			  AND (o.pushed_by <> '' OR o.pushed_claim <> '')
			  AND w.writer <> 'bowrain'
			ORDER BY o.project_id, w.writer, o.pushed_at, o.written_xid, o.name
			ON CONFLICT DO NOTHING;
		`,
		// The Go step logs each writer id more than one account pushed
		// under, which the statement above bound to the earliest.
		Revision: "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return storeutil.WarnContestedWriters(ctx, tx, `
				SELECT project_id, writer FROM (
					SELECT DISTINCT o.project_id, split_part(o.name, '/', 2) AS writer,
						o.pushed_by, CASE WHEN o.pushed_by <> '' THEN '' ELSE o.pushed_claim END AS claim
					FROM context_objects o
					WHERE starts_with(o.name, 'log/') AND NOT o.pushed_server
					  AND (o.pushed_by <> '' OR o.pushed_claim <> '')
					  AND split_part(o.name, '/', 2) <> 'bowrain'
				) h
				GROUP BY project_id, writer
				HAVING COUNT(*) > 1
				ORDER BY project_id, writer`)
		},
	},
	{
		Version:     109,
		Description: "people credited with writing a translation",
		SQL: `
			-- A row names one more person who counts as the writer of one
			-- revision of one translation, beside edition_writers and the
			-- block history: someone who wrote that wording by hand at
			-- another path in the project before a push brought it here.
			-- The review gate refuses each of them as the approver of that
			-- revision. Rows are only added; a credit for a revision the
			-- translation no longer holds says nothing. A new table rewrites
			-- no row, and a server of the previous release never reads it.
			CREATE TABLE IF NOT EXISTS translation_credits (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL DEFAULT 'main',
				block_id   TEXT COLLATE "C" NOT NULL,
				variant    TEXT NOT NULL,
				revision   TEXT NOT NULL,
				author     TEXT NOT NULL,
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, block_id, variant, revision, author)
			);
		`,
	},
	{
		Version:     110,
		Description: "whether the member a translation names directed it",
		SQL: `
			-- A translation an agent or a tool wrote for a member is that
			-- member's directed work, not their hand-written work: they may
			-- self-review it. A row recorded before these columns reads as
			-- written by hand, which refuses what it refused before.
			ALTER TABLE edition_writers ADD COLUMN IF NOT EXISTS directed BOOLEAN NOT NULL DEFAULT FALSE;
			ALTER TABLE block_history ADD COLUMN IF NOT EXISTS directed BOOLEAN NOT NULL DEFAULT FALSE;
		`,
	},
	{
		Version:     111,
		Description: "the redrafts of translations that failed the checks",
		SQL: `
			-- A row records that a translation a model drafted failed the
			-- checks at its point and was drafted once more against one
			-- source revision (basis), and whether that redraft failed
			-- again and waits for review (state 'held'). A row of another
			-- basis says nothing about the source the block holds now. A
			-- new table rewrites no row, and a server of the previous
			-- release never reads it.
			CREATE TABLE IF NOT EXISTS check_redrafts (
				project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream       TEXT NOT NULL DEFAULT 'main',
				item_name    TEXT COLLATE "C" NOT NULL,
				unit         TEXT NOT NULL,
				variant      TEXT NOT NULL,
				basis        TEXT NOT NULL,
				state        TEXT NOT NULL,
				failed_check TEXT NOT NULL DEFAULT '',
				message      TEXT NOT NULL DEFAULT '',
				updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, item_name, unit, variant, basis)
			);
		`,
	},
	{
		Version:     112,
		Description: "the version of a block its file last pushed, and the conflicts a push leaves",
		SQL: `
			-- pushed_blocks holds, by its hashes, the version of a block the
			-- stream's files held in the last push that read it. The stored
			-- block differs from it once somebody changed the source on the
			-- server, and a push that sends this version again carries no
			-- change of its own. gone marks a block its file no longer
			-- holds, kept because of such a change.
			--
			-- A block with no row was stored before this table existed. The
			-- first push that sends it reads the change_log and the
			-- audit_log to learn whether a person changed it. Rows of either
			-- log must not be cut before that push: a change whose
			-- content.changed record is gone reads as the file's own, and the
			-- push replaces it.
			--
			-- block_conflicts holds a source that changed on the server and
			-- in the file to two different texts. The stored block keeps the
			-- server's text, so only the pushed one is here. A block has at
			-- most one open conflict; a later push updates it.
			--
			-- Two new tables: no row is read or rewritten, neither has a
			-- foreign key, so no other table is locked, and a server of the
			-- previous release never reads them. The delete sweeps name both
			-- (storeutil).
			CREATE TABLE IF NOT EXISTS pushed_blocks (
				project_id      TEXT NOT NULL,
				stream          TEXT NOT NULL DEFAULT 'main',
				block_id        TEXT COLLATE "C" NOT NULL,
				content_hash    TEXT NOT NULL,
				context_hash    TEXT NOT NULL,
				source_revision TEXT NOT NULL,
				translatable    BOOLEAN NOT NULL DEFAULT TRUE,
				gone            BOOLEAN NOT NULL DEFAULT FALSE,
				updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, block_id)
			);
			CREATE TABLE IF NOT EXISTS block_conflicts (
				id                  TEXT PRIMARY KEY,
				project_id          TEXT NOT NULL,
				stream              TEXT NOT NULL DEFAULT 'main',
				block_id            TEXT COLLATE "C" NOT NULL,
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
				created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				resolved_at         TIMESTAMPTZ
			);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_block_conflicts_open
				ON block_conflicts (project_id, stream, block_id) WHERE status = 'open';
			CREATE INDEX IF NOT EXISTS idx_block_conflicts_block
				ON block_conflicts (project_id, stream, block_id);
		`,
	},
	{
		Version:     113,
		Description: "the ship gate's verdict records the translation's voice standing",
		SQL: `
			-- voice is the pair's standing against the bar of the voice in
			-- force where the block sits (core/store.VoiceCompliance), judged
			-- with the rest of the verdict. voice_scoring is the revision of
			-- the scoring that judged it (core/store.ShipVoiceScoring), and
			-- voice_at the updated_at of the verdict it was judged with. A
			-- standing counts while both are the present ones, so a row
			-- written before these columns has none, and neither has a row a
			-- server of the previous release writes over during an upgrade:
			-- the next pass judges those pairs, and their checks and
			-- terminology count meanwhile. Additive, with no rewrite of
			-- existing rows.
			ALTER TABLE ship_verdicts
				ADD COLUMN IF NOT EXISTS voice         TEXT NOT NULL DEFAULT '',
				ADD COLUMN IF NOT EXISTS voice_scoring INTEGER NOT NULL DEFAULT 0,
				ADD COLUMN IF NOT EXISTS voice_at      TIMESTAMPTZ;
		`,
	},
	{
		Version:     114,
		Description: "the last finished answer of the public ship manifest",
		SQL: `
			-- One row per language of a stream whose public manifest has been
			-- read: what the manifest said of the language while everything in
			-- it was judged (core/store.ShipFeedEntry). Sites that read the
			-- manifest go on with it while a pass judges the language again,
			-- through a restart and on every server of a deployment.
			-- waiting_since is when a read first found translations of the
			-- language still to be judged, and NULL while none wait.
			CREATE TABLE IF NOT EXISTS ship_feed (
				project_id         TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream             TEXT NOT NULL,
				locale             TEXT NOT NULL,
				state              TEXT NOT NULL,
				terms_not_governed BOOLEAN NOT NULL DEFAULT FALSE,
				waiting_since      TIMESTAMPTZ,
				PRIMARY KEY (project_id, stream, locale)
			);
		`,
	},
	{
		Version:     115,
		Description: "rejections by a reviewer, the draft mark of a rejected translation somebody has written since, and blocks by item and unit",
		SQL: `
			-- A rejection takes a translation out of the review queue, so it
			-- takes the review permission. by_reviewer says that a verdict
			-- was given under that rule. Before this version the translate
			-- permission was enough and no record says which the person held,
			-- so no stored row is marked: a translation rejected earlier
			-- waits for review as it did. A server of the previous release
			-- leaves the column out, and what it writes is not marked either.
			ALTER TABLE unit_decisions ADD COLUMN IF NOT EXISTS by_reviewer BOOLEAN NOT NULL DEFAULT FALSE;

			-- The review queue looks up the block of every rejected
			-- translation, by item and unit. On the item alone it read every
			-- block of the document for each of them. The index serves the
			-- lookups of idx_blocks_item_id too, so it replaces that one.
			CREATE INDEX IF NOT EXISTS idx_blocks_item_unit ON blocks(project_id, stream, item_id, source_id);
			DROP INDEX IF EXISTS idx_blocks_item_id;

			-- A rejected translation waits for a new draft until its row
			-- carries a draft mark for the source its block holds. A write
			-- of the translation sets the mark; before this version only a
			-- run's write did, so a translation a person wrote after its
			-- rejection has none and would count as rejected still. The
			-- history says which those are: a change of the translation
			-- recorded after the decision. The two times can come from two
			-- clocks. A translation marked by mistake waits for a reviewer
			-- all the same, and only is not drafted again by a run.
			--
			-- The rejected rows are few and have an index of their own
			-- (version 102). No row is removed, and a server of the previous
			-- release reads a mark as it always has.
			UPDATE unit_decisions d SET draft_basis = b.source_revision
			FROM blocks b
			WHERE d.review_state = 'rejected' AND d.draft_basis = ''
				AND b.project_id = d.project_id AND b.stream = d.stream
				AND b.item_id = d.item_id AND b.source_id = d.unit AND b.source_revision <> ''
				AND EXISTS (SELECT 1 FROM block_history h
					WHERE h.project_id = b.project_id AND h.stream = b.stream
						AND h.block_id = b.id AND h.locale = d.variant
						AND h.change_type IN ('target_added', 'target_modified')
						AND h.created_at > d.updated_at);
		`,
	},
	{
		Version:     116,
		Description: "the voice's averages are counted from the ship verdicts, one state per day",
		SQL: `
			-- voice_score is the score behind a verdict's voice standing, and
			-- voice_lost what the findings took from each dimension
			-- (core/store.VoiceTally), as numbers: no text and no finding.
			-- voice_score is NULL where nothing was scored, voice_lost also
			-- where nothing was found. They count while the standing does, and
			-- the scoring that writes them has a revision of its own
			-- (core/store.ShipVoiceScoring), so a row a server of an earlier
			-- release writes has neither.
			--
			-- voice_days holds what they add up to at the end of each day, by
			-- language and voice. A pass writes the day's rows in place of the
			-- ones the day had, so a day is one state and never a sum of
			-- several. A trend starts with the first day recorded.
			--
			-- voice_scores, where the averages were read from, is neither
			-- written nor read any more and stays as it is.
			ALTER TABLE ship_verdicts
				ADD COLUMN IF NOT EXISTS voice_score INTEGER,
				ADD COLUMN IF NOT EXISTS voice_lost  JSONB;
			CREATE TABLE IF NOT EXISTS voice_days (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL,
				day        DATE NOT NULL,
				locale     TEXT NOT NULL,
				profile_id TEXT NOT NULL,
				texts      INTEGER NOT NULL,
				waiting    INTEGER NOT NULL,
				score      BIGINT NOT NULL,
				lost       JSONB NOT NULL DEFAULT '{}',
				counted_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, stream, day, locale, profile_id)
			);
		`,
	},
	{
		Version:     117,
		Description: "how the last delivery to a repository went",
		SQL: `
			-- What the last delivery of a project's translations through the
			-- connector did (store.ConnectorLastDelivery): when, its outcome,
			-- how many files it wrote and left out, and the paths of the first
			-- few it left out. '' before the first one.
			ALTER TABLE connector_configs
				ADD COLUMN IF NOT EXISTS last_delivery TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     118,
		Description: "stored verdicts name the wording they judged",
		// Fills the empty revision of a verdict where the store shows which
		// wording was judged (nameverdicts.go). It adds no column
		// and removes no row, a revision needs Go, and a server of the
		// previous release reads the result as any other verdict.
		Revision: "1",
		Apply:    nameVerdicts,
	},
	{
		Version:     119,
		Description: "what a kapi.yaml field held before a change waiting for the working tree",
		SQL: `
			-- The JSON value the field had before the change, so that a pull
			-- can bring the change into a kapi.yaml that was edited as well
			-- (PendingRecipeChange.Was). '' where nobody recorded it.
			ALTER TABLE pending_recipe_changes
				ADD COLUMN IF NOT EXISTS was TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     120,
		Description: "what a ship verdict was made with and why it fails",
		SQL: `
			-- same_text marks a verdict whose only failure is that the
			-- translation is its source's text. checks names the revision of
			-- the checks that made it, and is empty for every verdict made
			-- before the column. found_by_new_checks marks a translation that
			-- began to fail when the checks changed and has not passed since:
			-- nobody's change made it fail, so no event announces it.
			ALTER TABLE ship_verdicts
				ADD COLUMN IF NOT EXISTS same_text BOOLEAN NOT NULL DEFAULT FALSE,
				ADD COLUMN IF NOT EXISTS checks TEXT NOT NULL DEFAULT '',
				ADD COLUMN IF NOT EXISTS found_by_new_checks BOOLEAN NOT NULL DEFAULT FALSE;
		`,
	},
	{
		Version:     121,
		Description: "the texts a feed entry about review or editing counts",
		SQL: `
			-- An item of a roll-up row names the text it is about, so that the
			-- feed shows the text (ActivityStore.RollupTexts). An item is a
			-- decision, by the event that announced it, or a text somebody
			-- changed. locale is the variant of the translation, '' for the
			-- source text; both are '' for an item about no single text.
			ALTER TABLE activity_rollup_events ADD COLUMN IF NOT EXISTS block_id TEXT COLLATE "C" NOT NULL DEFAULT '';
			ALTER TABLE activity_rollup_events ADD COLUMN IF NOT EXISTS locale   TEXT NOT NULL DEFAULT '';
			-- The decisions filed before name their text in the audit log.
			UPDATE activity_rollup_events r
			SET block_id = a.resource_id, locale = COALESCE(a.data->>'locale', '')
			FROM audit_log a
			WHERE a.event_id = r.event_id AND a.event_id <> ''
			  AND a.event_type = 'review.decided' AND a.resource_type = 'block' AND r.block_id = '';
			CREATE INDEX IF NOT EXISTS idx_activity_rollup_events_activity
				ON activity_rollup_events(activity_id, created_at DESC);
		`,
	},
	{
		Version:     122,
		Description: "what a decision led to, and the translations that fail a check",
		SQL: `
			-- The decisions a check mark answers, comma-separated, so that the
			-- run that reads the mark can count for them. A server of the
			-- previous release leaves the column alone.
			ALTER TABLE convergence_work ADD COLUMN IF NOT EXISTS decisions TEXT NOT NULL DEFAULT '';
			-- One row per stream whose translations a decision asks to check
			-- (Decision). concepts are the terms it changed; everything says it
			-- can reach any text. checked and texts are how many translations the
			-- run checked for it and the first of them, once checked_at is set.
			-- uncounted says later decisions were checked with it and counted.
			CREATE TABLE IF NOT EXISTS decision_checks (
				decision   TEXT NOT NULL,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL,
				decided_at TIMESTAMPTZ NOT NULL,
				concepts   TEXT[] NOT NULL DEFAULT '{}',
				everything BOOLEAN NOT NULL DEFAULT FALSE,
				checked_at TIMESTAMPTZ,
				checked    INTEGER NOT NULL DEFAULT 0,
				texts      JSONB NOT NULL DEFAULT '[]',
				uncounted  BOOLEAN NOT NULL DEFAULT FALSE,
				PRIMARY KEY (decision, project_id, stream)
			);
			-- The translations that failed the check a decision asked for. A
			-- translation has one row, for the last decision it failed for, so
			-- nothing is counted for two. drafted is set once it is drafted again.
			CREATE TABLE IF NOT EXISTS decision_texts (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream     TEXT NOT NULL,
				block_id   TEXT COLLATE "C" NOT NULL,
				locale     TEXT NOT NULL,
				decision   TEXT NOT NULL,
				drafted    BOOLEAN NOT NULL DEFAULT FALSE,
				PRIMARY KEY (project_id, stream, block_id, locale)
			);
			CREATE INDEX IF NOT EXISTS idx_decision_texts_decision ON decision_texts(decision);
			-- The translations that fail a check are few among the verdicts.
			CREATE INDEX IF NOT EXISTS idx_ship_verdicts_failing
				ON ship_verdicts(project_id, stream, locale, block_id) WHERE fails;
		`,
	},
	{
		Version:     123,
		Description: "the texts and the rules a check tally was counted under",
		SQL: `
			-- basis is a digest of the file's texts and of the terms, the voice
			-- and the limits in force there when its findings were counted. A
			-- check of the project counts a file again once it is another one.
			-- '' in every row counted before the column.
			ALTER TABLE item_check_tallies ADD COLUMN IF NOT EXISTS basis TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     124,
		Description: "which projects' earlier answers about rules changed the terms",
		SQL: `
			-- An answer about a term rule changes the project's terms with it.
			-- rules_carried_at is when the answers a project held from before
			-- that were carried out (admission.CarryOutPast), and NULL while
			-- they wait. A new project has none, so it starts as done.
			ALTER TABLE projects ADD COLUMN IF NOT EXISTS rules_carried_at TIMESTAMPTZ;
			ALTER TABLE projects ALTER COLUMN rules_carried_at SET DEFAULT NOW();
		`,
	},
	{
		Version:     125,
		Description: "when an import of a connector last completed",
		SQL: `
			-- imported_at is when all content of the connector was last stored
			-- in its project, '' before the first time. last_sync_at is no
			-- measure for that: a delivery sets it too. A connector that has
			-- synced counts as imported.
			ALTER TABLE connector_configs
				ADD COLUMN IF NOT EXISTS imported_at TEXT NOT NULL DEFAULT '';
			UPDATE connector_configs SET imported_at = last_sync_at WHERE imported_at = '';
		`,
	},
	{
		Version:     126,
		Description: "the connector whose first import waits for a person",
		SQL: `
			-- connector_id is the connector that brought a file whose
			-- translation waits for a person (hold_reason first_import), and ''
			-- in every other row.
			ALTER TABLE convergence_work ADD COLUMN IF NOT EXISTS connector_id TEXT NOT NULL DEFAULT '';
		`,
	},
	{
		Version:     127,
		Description: "the stored estimate of each stream, and the transaction that last wrote each annotation",
		SQL: `
			-- What a run of the stream would do. counts and basis are JSON the
			-- server writes and reads: basis is what the counts were counted
			-- from beside the content, and content is the state of the content
			-- at counted_at, when the count began. The started columns are
			-- those of a count that has not ended. A second count of the
			-- stream begins only after it, or when it has taken too long.
			CREATE TABLE IF NOT EXISTS stream_estimates (
				project_id      TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				stream          TEXT NOT NULL,
				counts          JSONB,
				basis           JSONB,
				content         JSONB,
				counted_at      TIMESTAMPTZ,
				started_at      TIMESTAMPTZ,
				started_basis   JSONB,
				started_content JSONB,
				PRIMARY KEY (project_id, stream)
			);

			-- The last table of a stream's content without the column that
			-- version 104 gave the others. An estimate reads the annotations,
			-- so whether it is current depends on them too. Adding a column
			-- with a constant default rewrites no rows.
			ALTER TABLE annotations ADD COLUMN IF NOT EXISTS written_xid xid8 NOT NULL DEFAULT '0';

			-- A merge finds in this column whether a row of the parent changed
			-- since the branch. For each branch with such a row, one of them
			-- gets the transaction of its row version, which is enough to
			-- find a change, and 0 is a change for no branch. Writing every
			-- row would lock a large table for seconds. xmin is the lower
			-- half of the id, and no row is as old as a whole turn of that
			-- half. A branch without a readable snapshot is not merged.
			WITH branches AS MATERIALIZED (
				SELECT project_id, name, COALESCE(NULLIF(parent, ''), 'main') AS parent,
				       substring(properties from '\\"snapshot\\":\\"([0-9]+:[0-9]+:[0-9,]*)')::pg_snapshot AS copied
				FROM streams WHERE strpos(properties, '"branched_at"') > 0
			), parents AS (
				SELECT project_id, parent, min(pg_snapshot_xmin(copied)::text::bigint) AS oldest
				FROM branches WHERE copied IS NOT NULL GROUP BY project_id, parent
			), versions AS (
				SELECT a.project_id, a.stream, a.block_id, a.kind, p.oldest, n.now,
				       n.now - n.now % 4294967296 + a.xmin::text::bigint AS here
				FROM annotations a
				JOIN parents p ON p.project_id = a.project_id AND p.parent = a.stream
				CROSS JOIN (SELECT pg_snapshot_xmax(pg_current_snapshot())::text::bigint AS now) n
			), written AS MATERIALIZED (
				SELECT project_id, stream, block_id, kind,
				       (CASE WHEN here > now THEN here - 4294967296 ELSE here END)::text::xid8 AS wrote
				FROM versions WHERE CASE WHEN here > now THEN here - 4294967296 ELSE here END >= oldest
			), changed AS (
				SELECT w.* FROM branches b CROSS JOIN LATERAL (
					SELECT * FROM written
					WHERE written.project_id = b.project_id AND written.stream = b.parent
					  AND NOT pg_visible_in_snapshot(written.wrote, b.copied)
					LIMIT 1) w
			)
			UPDATE annotations a SET written_xid = c.wrote FROM changed c
			WHERE a.project_id = c.project_id AND a.stream = c.stream AND a.block_id = c.block_id AND a.kind = c.kind;

			DROP TRIGGER IF EXISTS annotations_written_xid ON annotations;
			CREATE TRIGGER annotations_written_xid
				BEFORE INSERT OR UPDATE ON annotations
				FOR EACH ROW EXECUTE FUNCTION stamp_written_xid();
			CREATE INDEX IF NOT EXISTS idx_annotations_written ON annotations (project_id, stream, written_xid);
		`,
	},
	{
		Version:     128,
		Description: "the transaction that last wrote what a file pushed",
		SQL: `
			-- The tree a push compares its files with is made from these rows
			-- too. A client that keeps a tree asks whether it is still
			-- current, and the server finds that out from the state of the
			-- rows (storage.RowsState). Rows written before this version hold
			-- 0. Adding a column with a constant default rewrites no rows.
			ALTER TABLE pushed_blocks ADD COLUMN IF NOT EXISTS written_xid xid8 NOT NULL DEFAULT '0';
			DROP TRIGGER IF EXISTS pushed_blocks_written_xid ON pushed_blocks;
			CREATE TRIGGER pushed_blocks_written_xid
				BEFORE INSERT OR UPDATE ON pushed_blocks
				FOR EACH ROW EXECUTE FUNCTION stamp_written_xid();
			CREATE INDEX IF NOT EXISTS idx_pushed_blocks_written ON pushed_blocks (project_id, stream, written_xid);
		`,
	},
	{
		Version:     129,
		Description: "remove the auto_translate action from automation rules",
		SQL: `
			-- A project's setting for new content (projects.converge_policy)
			-- decides whether a push drafts, and no rule does it beside that. A
			-- rule that did nothing else is deleted. One with other actions keeps
			-- those, in their order.
			DELETE FROM automation_rules
			WHERE jsonb_path_exists(actions::jsonb, '$[*] ? (@.type == "auto_translate")')
			  AND NOT jsonb_path_exists(actions::jsonb, '$[*] ? (!(@.type == "auto_translate"))');
			UPDATE automation_rules
			SET actions = jsonb_path_query_array(actions::jsonb, '$[*] ? (!(@.type == "auto_translate"))')::text
			WHERE jsonb_path_exists(actions::jsonb, '$[*] ? (@.type == "auto_translate")');
		`,
	},
	{
		Version:     130,
		Description: "the projects whose files are being deleted",
		SQL: `
			-- A project that was deleted for good, and whose files still have to
			-- go (PostgresStore.DeleteProject, package removal). It has no
			-- foreign key: the project is gone when the row is written. A
			-- finished one keeps ids and dates only.
			CREATE TABLE IF NOT EXISTS project_deletions (
				project_id      TEXT PRIMARY KEY,
				workspace_id    TEXT NOT NULL,
				-- The keys of its files, whose rows went with the project.
				file_keys       TEXT[] NOT NULL DEFAULT '{}',
				requested_at    TIMESTAMPTZ NOT NULL,
				emptied_at      TIMESTAMPTZ,
				finished_at     TIMESTAMPTZ,
				attempts        INTEGER NOT NULL DEFAULT 0,
				last_error      TEXT NOT NULL DEFAULT '',
				next_attempt_at TIMESTAMPTZ NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_project_deletions_due
				ON project_deletions (next_attempt_at) WHERE finished_at IS NULL;

			-- Before a file is deleted, the worker looks whether another
			-- project has it.
			CREATE INDEX IF NOT EXISTS idx_assets_blob_key ON assets (blob_key);
			CREATE INDEX IF NOT EXISTS idx_asset_variants_blob_key ON asset_variants (blob_key);
		`,
	},
}
