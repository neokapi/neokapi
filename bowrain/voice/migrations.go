package voice

import "github.com/neokapi/neokapi/bowrain/storage"

// Migrations is the voice schema as a consolidated, idempotent baseline.
// Version 5 includes the profile constraints column. CREATE serves fresh
// databases; idempotent ALTER statements extend existing tables. Versions 1-4
// are retired.
//
// Versions issued after the baseline:
//
//	6  drop the profile vocabulary column (word rules live in the terms store)
//	7  drop the version author column (the context ledger records who wrote each version)
//	8  a revision for each voice profile
//	9  who last wrote each voice profile
//	10 profile ids are name slugs, unique within a workspace (a data reset)
//
// Retired numbers are never reused. The next migration is version 11.
var Migrations = []storage.Migration{
	{
		Version:     5,
		Description: "voice baseline (folds 1-4) + shared constraints",
		SQL: `
			CREATE TABLE IF NOT EXISTS voice_profiles (
				id           TEXT PRIMARY KEY,
				workspace_id TEXT NOT NULL,
				name         TEXT NOT NULL,
				description  TEXT NOT NULL DEFAULT '',
				tone         JSONB NOT NULL DEFAULT '{}',
				style        JSONB NOT NULL DEFAULT '{}',
				examples     JSONB NOT NULL DEFAULT '[]',
				locales      JSONB NOT NULL DEFAULT '{}',
				channels     JSONB NOT NULL DEFAULT '{}',
				autonomy     JSONB NOT NULL DEFAULT '{}',
				personas     JSONB NOT NULL DEFAULT '{}',
				constraints  JSONB NOT NULL DEFAULT '[]',
				-- The profile's own compliance bar (0-100); 0 means the default
				-- (core/profile.DefaultMinScore). The ship gate and bulk
				-- approve-passing read it through VoiceProfile.ComplianceBar.
				min_score    INTEGER NOT NULL DEFAULT 0,
				version      INTEGER NOT NULL DEFAULT 1,
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				created_by   TEXT NOT NULL DEFAULT '',
				UNIQUE (workspace_id, name)
			);
			CREATE INDEX IF NOT EXISTS idx_voice_profiles_workspace ON voice_profiles(workspace_id);
			-- The CREATE above serves an empty database; this serves one that
			-- already has the table, where CREATE ... IF NOT EXISTS is a no-op
			-- and would leave the new column missing. Both are idempotent.
			ALTER TABLE voice_profiles ADD COLUMN IF NOT EXISTS min_score INTEGER NOT NULL DEFAULT 0;
			ALTER TABLE voice_profiles ADD COLUMN IF NOT EXISTS constraints JSONB NOT NULL DEFAULT '[]';

			CREATE TABLE IF NOT EXISTS voice_profile_versions (
				profile_id TEXT NOT NULL,
				version    INTEGER NOT NULL,
				snapshot   JSONB NOT NULL,
				note       TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (profile_id, version)
			);

			CREATE TABLE IF NOT EXISTS voice_profile_tags (
				profile_id TEXT NOT NULL,
				name       TEXT NOT NULL,
				version    INTEGER NOT NULL,
				created_by TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (profile_id, name)
			);

			CREATE TABLE IF NOT EXISTS voice_scores (
				id              TEXT PRIMARY KEY,
				project_id      TEXT NOT NULL,
				stream          TEXT NOT NULL DEFAULT 'main',
				block_id        TEXT NOT NULL,
				profile_id      TEXT NOT NULL,
				profile_version INTEGER NOT NULL DEFAULT 0,
				locale          TEXT NOT NULL,
				score           INTEGER NOT NULL,
				dimensions      JSONB NOT NULL,
				findings        JSONB NOT NULL,
				checked_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_bvs_project_stream ON voice_scores(project_id, stream);
			CREATE INDEX IF NOT EXISTS idx_bvs_profile_score ON voice_scores(profile_id, score);
			CREATE INDEX IF NOT EXISTS idx_bvs_project_locale ON voice_scores(project_id, locale);

			CREATE TABLE IF NOT EXISTS voice_corrections (
				id             TEXT PRIMARY KEY,
				profile_id     TEXT NOT NULL,
				block_id       TEXT NOT NULL,
				dimension      TEXT NOT NULL,
				original_text  TEXT NOT NULL,
				corrected_text TEXT NOT NULL,
				finding_id     TEXT NOT NULL DEFAULT '',
				corrected_by   TEXT NOT NULL,
				corrected_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_bvc_profile_dim ON voice_corrections(profile_id, dimension);

			CREATE TABLE IF NOT EXISTS voice_rule_decisions (
				profile_id       TEXT NOT NULL,
				term             TEXT NOT NULL,
				replacement      TEXT NOT NULL DEFAULT '',
				dimension        TEXT NOT NULL DEFAULT '',
				status           TEXT NOT NULL,
				correction_count INTEGER NOT NULL DEFAULT 0,
				promoted_version INTEGER NOT NULL DEFAULT 0,
				auto             BOOLEAN NOT NULL DEFAULT FALSE,
				concept_id       TEXT NOT NULL DEFAULT '',
				decided_by       TEXT NOT NULL DEFAULT '',
				decided_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (profile_id, term)
			);
		`,
	},
	{
		Version:     6,
		Description: "drop the profile vocabulary column",
		SQL:         `ALTER TABLE voice_profiles DROP COLUMN IF EXISTS vocabulary;`,
	},
	{
		Version:     7,
		Description: "drop the version author column",
		SQL:         `ALTER TABLE voice_profile_versions DROP COLUMN IF EXISTS created_by;`,
	},
	{
		Version:     8,
		Description: "a revision for each voice profile",
		// A token the store replaces on every write. An update names the
		// revision it was based on, and the store refuses it when the profile
		// has changed since. Profiles are a few rows per workspace, so the
		// rewrite a volatile default causes is immaterial, and each existing
		// row gets a token of its own.
		SQL: `ALTER TABLE voice_profiles ADD COLUMN IF NOT EXISTS revision TEXT NOT NULL DEFAULT gen_random_uuid()::text;`,
	},
	{
		Version:     9,
		Description: "who last wrote each voice profile",
		// A constant default, so adding the column rewrites nothing. Rows
		// written before it name no one.
		SQL: `ALTER TABLE voice_profiles ADD COLUMN IF NOT EXISTS updated_by TEXT NOT NULL DEFAULT '';`,
	},
	{
		Version:     10,
		Description: "voice profile ids are name slugs within a workspace",
		// A data reset. A profile's id is its name slug (core/profile.Slug),
		// unique within a workspace, and every table that names a profile
		// names its workspace. Rows keyed by a server id (versions, tags,
		// scores, corrections, rule decisions) are dropped. The profiles are
		// copied to voice_profiles_legacy and kept for reference only. A
		// profile returns through a voice manager's push or edit.
		//
		// A schema whose versions already name their workspace is left
		// alone, so a replay drops nothing, and the baseline's indexes exist
		// on the new tables, so a replayed baseline changes nothing.
		SQL: `
		DO $$
		BEGIN
		IF NOT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'voice_profile_versions' AND column_name = 'workspace_id'
		) THEN
			CREATE TABLE voice_profiles_legacy AS SELECT * FROM voice_profiles;
			DROP TABLE voice_profiles;
			CREATE TABLE voice_profiles (
				id           TEXT NOT NULL,
				workspace_id TEXT NOT NULL,
				name         TEXT NOT NULL,
				description  TEXT NOT NULL DEFAULT '',
				tone         JSONB NOT NULL DEFAULT '{}',
				style        JSONB NOT NULL DEFAULT '{}',
				examples     JSONB NOT NULL DEFAULT '[]',
				locales      JSONB NOT NULL DEFAULT '{}',
				channels     JSONB NOT NULL DEFAULT '{}',
				autonomy     JSONB NOT NULL DEFAULT '{}',
				personas     JSONB NOT NULL DEFAULT '{}',
				constraints  JSONB NOT NULL DEFAULT '[]',
				min_score    INTEGER NOT NULL DEFAULT 0,
				version      INTEGER NOT NULL DEFAULT 1,
				revision     TEXT NOT NULL DEFAULT gen_random_uuid()::text,
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				created_by   TEXT NOT NULL DEFAULT '',
				updated_by   TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (workspace_id, id),
				UNIQUE (workspace_id, name)
			);
			CREATE INDEX idx_voice_profiles_workspace ON voice_profiles(workspace_id);

			DROP TABLE IF EXISTS voice_profile_versions;
			CREATE TABLE voice_profile_versions (
				workspace_id TEXT NOT NULL,
				profile_id   TEXT NOT NULL,
				version      INTEGER NOT NULL,
				snapshot     JSONB NOT NULL,
				note         TEXT NOT NULL DEFAULT '',
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (workspace_id, profile_id, version)
			);

			DROP TABLE IF EXISTS voice_profile_tags;
			CREATE TABLE voice_profile_tags (
				workspace_id TEXT NOT NULL,
				profile_id   TEXT NOT NULL,
				name         TEXT NOT NULL,
				version      INTEGER NOT NULL,
				created_by   TEXT NOT NULL DEFAULT '',
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (workspace_id, profile_id, name)
			);

			-- A score names its project, which names the workspace.
			TRUNCATE voice_scores;

			DROP TABLE IF EXISTS voice_corrections;
			CREATE TABLE voice_corrections (
				id             TEXT PRIMARY KEY,
				workspace_id   TEXT NOT NULL,
				profile_id     TEXT NOT NULL,
				block_id       TEXT NOT NULL,
				dimension      TEXT NOT NULL,
				original_text  TEXT NOT NULL,
				corrected_text TEXT NOT NULL,
				finding_id     TEXT NOT NULL DEFAULT '',
				corrected_by   TEXT NOT NULL,
				corrected_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX idx_bvc_profile_dim ON voice_corrections(profile_id, dimension);
			CREATE INDEX idx_bvc_workspace_profile_dim ON voice_corrections(workspace_id, profile_id, dimension);

			DROP TABLE IF EXISTS voice_rule_decisions;
			CREATE TABLE voice_rule_decisions (
				workspace_id     TEXT NOT NULL,
				profile_id       TEXT NOT NULL,
				term             TEXT NOT NULL,
				replacement      TEXT NOT NULL DEFAULT '',
				dimension        TEXT NOT NULL DEFAULT '',
				status           TEXT NOT NULL,
				correction_count INTEGER NOT NULL DEFAULT 0,
				promoted_version INTEGER NOT NULL DEFAULT 0,
				auto             BOOLEAN NOT NULL DEFAULT FALSE,
				concept_id       TEXT NOT NULL DEFAULT '',
				decided_by       TEXT NOT NULL DEFAULT '',
				decided_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (workspace_id, profile_id, term)
			);
		END IF;
		END $$;
		`,
	},
	{
		Version:     11,
		Description: "where a renamed voice profile went",
		SQL: `
			CREATE TABLE IF NOT EXISTS voice_profile_renames (
				workspace_id TEXT NOT NULL,
				old_id       TEXT NOT NULL,
				new_id       TEXT NOT NULL,
				renamed_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (workspace_id, old_id)
			);
		`,
	},
	{
		Version:     12,
		Description: "block ids sort as blocks does",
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
			ALTER TABLE IF EXISTS voice_scores ALTER COLUMN block_id TYPE TEXT COLLATE "C";
			ALTER TABLE IF EXISTS voice_corrections ALTER COLUMN block_id TYPE TEXT COLLATE "C";
		`,
	},
}
