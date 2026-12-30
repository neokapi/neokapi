package auth

import "github.com/neokapi/neokapi/bowrain/storage"

// Migrations is the complete PostgreSQL auth schema as a single consolidated
// baseline.
//
// LEDGER — every version this subsystem has ever issued; 1-12 are folded into
// the baseline:
//
//	1  auth schema (baseline)
//	2  add onboarded_at + slug reservations + email-change requests (#428 catch-up)
//	3  groups, deny rules, workspace role overrides, separation-of-duties settings
//	4  per-workspace preferred AI model (customer model choice)
//	5  refresh-token reuse detection (family_id + consumed_at)
//	6  workspace default voice profile (hierarchical resolver base)
//	7  user locale preference (locale-aware transactional emails)
//	8  auth baseline (folded 1-7)
//	9  auth baseline (folds 1-8) + api token machine identity
//	10 auth baseline (folds 1-9) + workspace voice profile column rename
//	11 auth baseline (folds 1-10) + membership coordinates and custodian seat billing
//	12 auth baseline (folds 1-11) + api token tool name
//	13 linked forge accounts
//	14 the key of a workspace's rows
//	15 the role Editor in the workspaces that exist
//	16 the answers about usage data
//	17 the mark of an internal or test account
//	18 the workspaces that are being deleted
//
// Versions 2, 4 and 6 were catch-ups: PR #428 had already added their columns
// and tables to the v1 baseline, so they existed only to roll forward
// databases that applied v1 before it was amended. A baseline creates
// everything at once, so they leave no trace here beyond this ledger.
//
// The v5 backfill (UPDATE refresh_tokens SET family_id = id WHERE family_id =
// ”) is not carried. It gave each pre-existing token its own singleton family
// so a legacy token could never trigger a cross-token family wipe; a database
// built from this baseline has no such tokens, and every token minted since
// carries a family_id from the code.
//
// Baseline is version 12, above every number issued, so an existing database
// applies it once and any drift between its schema and its bookkeeping is
// repaired. Retired numbers are never reused. Version 12 renames
// api_tokens.agent_name to tool_name.
//
// Version 12 has shipped, and the migration ledger pins it
// (scripts/migrationguard), so a later schema change is a migration of its
// own after the baseline: version 13 adds user_forge_accounts. The next
// migration is version 19. Version 11 adds the coordinate columns that scope a
// membership to a region of the context space, plus the workspace that a
// membership is billed to. They reach an existing database through the ALTERs
// beside each CREATE, and an existing database reads the baseline again only
// because the version moved — which is the lesson version 10 paid for: its column
// rename reached the CREATE and stopped there, so it moved for databases built
// after it and stayed put for every database built before, and every workspace
// query in production failed until the bump landed.
var Migrations = []storage.Migration{
	{
		Version:     12,
		Description: "auth baseline (folds 1-11) + api token tool name",
		SQL: `
			CREATE TABLE IF NOT EXISTS users (
				id            TEXT PRIMARY KEY,
				email         TEXT UNIQUE NOT NULL,
				name          TEXT NOT NULL,
				avatar_url    TEXT NOT NULL DEFAULT '',
				oidc_sub      TEXT NOT NULL DEFAULT '',
				onboarded_at  TIMESTAMPTZ,
				-- BCP-47 primary subtag captured from Accept-Language at first
				-- OIDC sign-in (empty = unknown → English). Drives the
				-- locale-aware transactional-email send path.
				locale        TEXT NOT NULL DEFAULT '',
				created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_users_oidc_sub ON users(oidc_sub);

			CREATE TABLE IF NOT EXISTS workspaces (
				id                   TEXT PRIMARY KEY,
				name                 TEXT NOT NULL,
				slug                 TEXT UNIQUE NOT NULL,
				description          TEXT NOT NULL DEFAULT '',
				logo_url             TEXT NOT NULL DEFAULT '',
				type                 TEXT NOT NULL DEFAULT 'team',
				languages            TEXT NOT NULL DEFAULT '[]',
				plan                 TEXT NOT NULL DEFAULT 'free',
				stripe_customer_id   TEXT,
				dashboard_visibility TEXT NOT NULL DEFAULT 'private',
				pulse_term_sources   TEXT NOT NULL DEFAULT '{"terminology":true,"brand_vocabulary":false}',
				pulse_access_key     TEXT NOT NULL DEFAULT '',
				preferred_model      TEXT NOT NULL DEFAULT '',
				voice_profile_id     TEXT NOT NULL DEFAULT '',
				created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			-- The CREATE above serves an empty database; this serves one that
			-- already has workspaces, where CREATE ... IF NOT EXISTS is a no-op
			-- and would leave the column under its former name while every
			-- query in postgres.go asks for the new one.
			--
			-- RENAME COLUMN takes no IF EXISTS, so the guard is explicit: rename
			-- only where the old name is still there and the new one is not.
			DO $$
			BEGIN
				IF EXISTS (
					SELECT 1 FROM information_schema.columns
					WHERE table_schema = current_schema() AND table_name = 'workspaces' AND column_name = 'brand_voice_profile_id'
				) AND NOT EXISTS (
					SELECT 1 FROM information_schema.columns
					WHERE table_schema = current_schema() AND table_name = 'workspaces' AND column_name = 'voice_profile_id'
				) THEN
					ALTER TABLE workspaces RENAME COLUMN brand_voice_profile_id TO voice_profile_id;
				END IF;
			END $$;

			CREATE TABLE IF NOT EXISTS workspace_members (
				workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
				user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				role         TEXT NOT NULL DEFAULT 'member',
				joined_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (workspace_id, user_id)
			);

			CREATE TABLE IF NOT EXISTS unclaimed_projects (
				project_id               TEXT PRIMARY KEY,
				claim_token              TEXT UNIQUE NOT NULL,
				name                     TEXT NOT NULL,
				default_source_language  TEXT NOT NULL,
				target_languages         TEXT NOT NULL,
				created_at               TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				expires_at               TIMESTAMPTZ NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_unclaimed_expires ON unclaimed_projects(expires_at);

			CREATE TABLE IF NOT EXISTS workspace_invites (
				id           TEXT PRIMARY KEY,
				workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
				code         TEXT UNIQUE NOT NULL,
				email        TEXT,
				role         TEXT NOT NULL DEFAULT 'member',
				max_uses     INTEGER NOT NULL DEFAULT 1,
				use_count    INTEGER NOT NULL DEFAULT 0,
				created_by   TEXT NOT NULL REFERENCES users(id),
				expires_at   TIMESTAMPTZ NOT NULL,
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);

			-- Rotating refresh tokens with reuse detection. family_id groups a
			-- rotation chain: initial login opens a family, each rotation mints
			-- the successor in the same family. consumed_at marks a token as
			-- already rotated; presenting a consumed token again is the
			-- signature of a stolen, replayed token and revokes the whole family.
			CREATE TABLE IF NOT EXISTS refresh_tokens (
				id          TEXT PRIMARY KEY,
				user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				token_hash  TEXT NOT NULL UNIQUE,
				family_id   TEXT NOT NULL DEFAULT '',
				consumed_at TIMESTAMPTZ,
				expires_at  TIMESTAMPTZ NOT NULL,
				created_at  TIMESTAMPTZ NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_refresh_tokens_user ON refresh_tokens(user_id);
			CREATE INDEX IF NOT EXISTS idx_refresh_tokens_family ON refresh_tokens(family_id);

			CREATE TABLE IF NOT EXISTS api_tokens (
				id           TEXT PRIMARY KEY,
				user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
				name         TEXT NOT NULL,
				-- The tool this token belongs to, when it is a tool token: a CI
				-- workflow, a kapi-action step. The server records work done
				-- under it as the tool's ("tool/<tool_name>"), issued by user_id,
				-- so the member who issued it stays an eligible reviewer of what
				-- the tool proposes. '' = a personal token.
				tool_name    TEXT NOT NULL DEFAULT '',
				token_hash   TEXT UNIQUE NOT NULL,
				token_prefix TEXT NOT NULL,
				scopes       TEXT NOT NULL DEFAULT '["*"]',
				last_used_at TIMESTAMPTZ,
				expires_at   TIMESTAMPTZ,
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			-- The CREATE above serves an empty database; this serves one that
			-- already has api_tokens, where CREATE ... IF NOT EXISTS is a no-op
			-- and would leave the column missing or under its former name,
			-- agent_name. The rename runs only where the former name is still
			-- there and the new one is not; the ADD then covers a table that
			-- had neither. Both are idempotent and neither is a second baseline.
			DO $$
			BEGIN
				IF EXISTS (
					SELECT 1 FROM information_schema.columns
					WHERE table_schema = current_schema() AND table_name = 'api_tokens' AND column_name = 'agent_name'
				) AND NOT EXISTS (
					SELECT 1 FROM information_schema.columns
					WHERE table_schema = current_schema() AND table_name = 'api_tokens' AND column_name = 'tool_name'
				) THEN
					ALTER TABLE api_tokens RENAME COLUMN agent_name TO tool_name;
				END IF;
			END $$;
			ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS tool_name TEXT NOT NULL DEFAULT '';
			CREATE INDEX IF NOT EXISTS idx_api_tokens_workspace ON api_tokens(workspace_id);
			CREATE INDEX IF NOT EXISTS idx_api_tokens_user ON api_tokens(user_id);

			CREATE TABLE IF NOT EXISTS role_templates (
				id           TEXT NOT NULL,
				workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
				name         TEXT NOT NULL,
				display_name TEXT NOT NULL DEFAULT '',
				description  TEXT NOT NULL DEFAULT '',
				permissions  BIGINT NOT NULL DEFAULT 0,
				is_builtin   BOOLEAN NOT NULL DEFAULT FALSE,
				position     INTEGER NOT NULL DEFAULT 0,
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (workspace_id, id),
				UNIQUE (workspace_id, name)
			);

			CREATE TABLE IF NOT EXISTS project_members (
				project_id   TEXT NOT NULL,
				user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				role_id      TEXT NOT NULL,
				workspace_id TEXT NOT NULL,
				languages    TEXT NOT NULL DEFAULT '[]',
				-- The region of the project's context space this membership
				-- governs, as a JSON object of axis → value. '{}' is the whole
				-- space, which is what every membership written before regions
				-- existed carries.
				coordinates  TEXT NOT NULL DEFAULT '{}',
				-- The workspace that pays for this membership when it is a
				-- custodian seat. Always workspace_id today; it exists so the
				-- seat count a plan is priced on does not have to be retrofitted
				-- when an external custodian is billed to their own workspace.
				billed_to_workspace_id TEXT NOT NULL DEFAULT '',
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (project_id, user_id)
			);
			-- The CREATE above serves an empty database; these serve one that
			-- already has project_members, where CREATE ... IF NOT EXISTS is a
			-- no-op and would leave the new columns missing.
			ALTER TABLE project_members ADD COLUMN IF NOT EXISTS coordinates TEXT NOT NULL DEFAULT '{}';
			ALTER TABLE project_members ADD COLUMN IF NOT EXISTS billed_to_workspace_id TEXT NOT NULL DEFAULT '';
			CREATE INDEX IF NOT EXISTS idx_project_members_user ON project_members(user_id, workspace_id);
			CREATE INDEX IF NOT EXISTS idx_project_members_role ON project_members(workspace_id, role_id);

			-- Slug rename history: when a workspace is renamed, the old slug is
			-- reserved for a grace period (default 30d) so it cannot be reused
			-- for impersonation. Reservations are GC'd after expiry.
			CREATE TABLE IF NOT EXISTS workspace_slug_reservations (
				slug           TEXT PRIMARY KEY,
				workspace_id   TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
				reserved_until TIMESTAMPTZ NOT NULL,
				created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_slug_reservations_until ON workspace_slug_reservations(reserved_until);

			-- Email-change requests: a verification token is sent to the new
			-- address. Confirmation writes the new email through to Keycloak
			-- via the admin API and updates users.email.
			CREATE TABLE IF NOT EXISTS email_change_requests (
				id         TEXT PRIMARY KEY,
				user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				new_email  TEXT NOT NULL,
				token_hash TEXT UNIQUE NOT NULL,
				expires_at TIMESTAMPTZ NOT NULL,
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_email_change_user ON email_change_requests(user_id);
			CREATE INDEX IF NOT EXISTS idx_email_change_expires ON email_change_requests(expires_at);

			-- Groups (teams): bind a set of users to project roles in bulk.
			CREATE TABLE IF NOT EXISTS groups (
				id           TEXT PRIMARY KEY,
				workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
				name         TEXT NOT NULL,
				description  TEXT NOT NULL DEFAULT '',
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				UNIQUE (workspace_id, name)
			);
			CREATE INDEX IF NOT EXISTS idx_groups_workspace ON groups(workspace_id);

			CREATE TABLE IF NOT EXISTS group_members (
				group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
				user_id  TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				PRIMARY KEY (group_id, user_id)
			);
			CREATE INDEX IF NOT EXISTS idx_group_members_user ON group_members(user_id);

			-- Group → project role bindings. Languages scope is JSON (empty = all).
			-- Regions on group bindings, for the same reason as on
			-- project_members: permission resolution unions both sources, so a
			-- binding without one would hand out unconstrained custody through a
			-- door the direct grant had closed.
			CREATE TABLE IF NOT EXISTS group_role_bindings (
				id           TEXT PRIMARY KEY,
				group_id     TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
				workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
				project_id   TEXT NOT NULL,
				role_id      TEXT NOT NULL,
				languages    TEXT NOT NULL DEFAULT '[]',
				coordinates  TEXT NOT NULL DEFAULT '{}',
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			ALTER TABLE group_role_bindings ADD COLUMN IF NOT EXISTS coordinates TEXT NOT NULL DEFAULT '{}';
			CREATE INDEX IF NOT EXISTS idx_group_bindings_project ON group_role_bindings(project_id);
			CREATE INDEX IF NOT EXISTS idx_group_bindings_group ON group_role_bindings(group_id);

			-- Deny rules: negative permissions that always win over grants.
			-- subject_type is 'user' | 'role' | 'group'; project_id empty = workspace-wide.
			CREATE TABLE IF NOT EXISTS deny_rules (
				id           TEXT PRIMARY KEY,
				workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
				subject_type TEXT NOT NULL,
				subject_id   TEXT NOT NULL,
				project_id   TEXT NOT NULL DEFAULT '',
				denied_perms BIGINT NOT NULL DEFAULT 0,
				reason       TEXT NOT NULL DEFAULT '',
				created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
			CREATE INDEX IF NOT EXISTS idx_deny_rules_workspace ON deny_rules(workspace_id);

			-- Per-workspace overrides for the default permissions of the four
			-- built-in workspace roles (owner/admin/member/viewer), so the
			-- workspace-role fallback is tunable without code changes.
			CREATE TABLE IF NOT EXISTS workspace_role_overrides (
				workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
				role         TEXT NOT NULL,
				permissions  BIGINT NOT NULL DEFAULT 0,
				PRIMARY KEY (workspace_id, role)
			);

			-- Separation-of-duties policy per workspace. mode is 'off' | 'warn' | 'block'.
			CREATE TABLE IF NOT EXISTS sod_settings (
				workspace_id TEXT PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
				mode         TEXT NOT NULL DEFAULT 'warn',
				updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
			);
		`,
	},
	{
		Version:     13,
		Description: "linked forge accounts",
		SQL: `
			-- A forge account a member proved they hold by signing in to it,
			-- such as a GitHub account. A forge event names the account by
			-- its id, which never changes, and the login is kept for display.
			-- One account links to one person, and a person links one
			-- account per forge.
			CREATE TABLE IF NOT EXISTS user_forge_accounts (
				user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				forge      TEXT NOT NULL,
				account_id BIGINT NOT NULL,
				login      TEXT NOT NULL,
				linked_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (user_id, forge),
				UNIQUE (forge, account_id)
			);
		`,
	},
	{
		Version:     14,
		Description: "the key of a workspace's rows",
		SQL: `
			-- The name a workspace's rows are stored under (package storekey).
			-- It is empty while that is the address the workspace has, and
			-- holds the first address once the address changed.
			ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS store_key TEXT NOT NULL DEFAULT '';
			-- No two workspaces ever share it.
			CREATE UNIQUE INDEX IF NOT EXISTS workspaces_store_key
				ON workspaces (COALESCE(NULLIF(store_key, ''), slug));
		`,
	},
	{
		Version:     15,
		Description: "the role Editor in the workspaces that exist",
		SQL: `
			-- A new workspace gets its built-in roles when it is created
			-- (SeedDefaultRoleTemplates), so one that exists gets this role
			-- here. The values are those of the role in DefaultRoleTemplates:
			-- 8221 is view content, translate, review, manage terms and manage
			-- voice. Every other role stays as it is, and a workspace that has
			-- a role of its own named editor keeps that one.
			INSERT INTO role_templates
				(id, workspace_id, name, display_name, description, permissions, is_builtin, position)
			SELECT gen_random_uuid()::text, id, 'editor', 'Editor',
				'Change the terms and the voice, translate and review', 8221, TRUE, 1
			FROM workspaces
			ON CONFLICT (workspace_id, name) DO NOTHING;
		`,
	},
	{
		Version:     16,
		Description: "the answers about usage data",
		SQL: `
			-- What a person answered to the question whether Bowrain may send
			-- how they use it (UsageData). allowed is null while there is no
			-- answer. times_asked and asked_session count the sign-ins that
			-- showed the question, so that it returns once and no more.
			CREATE TABLE IF NOT EXISTS user_usage_data (
				user_id       TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
				allowed       BOOLEAN,
				answered_at   TIMESTAMPTZ,
				times_asked   INTEGER NOT NULL DEFAULT 0,
				asked_session TEXT NOT NULL DEFAULT ''
			);
		`,
	},
	{
		Version:     17,
		Description: "the mark of an internal or test account",
		SQL: `
			-- Set in the admin site. Usage data of a marked account that said
			-- yes gets a property, so that the figures can leave it out.
			ALTER TABLE users ADD COLUMN IF NOT EXISTS internal_account BOOLEAN NOT NULL DEFAULT FALSE;
		`,
	},
	{
		Version:     18,
		Description: "the workspaces that are being deleted",
		SQL: `
			-- A deleted workspace whose content, files and subscription still
			-- have to go (WorkspaceDeletion). It has no foreign key: the
			-- workspace is gone when the row is written. A finished one keeps
			-- ids and dates only.
			CREATE TABLE IF NOT EXISTS workspace_deletions (
				workspace_id    TEXT PRIMARY KEY,
				requested_by    TEXT NOT NULL DEFAULT '',
				requested_at    TIMESTAMPTZ NOT NULL,
				-- What the rows of the workspace are stored under (package
				-- storekey), the addresses it had with their times, its
				-- projects, and its customers in Stripe.
				store_key       TEXT NOT NULL,
				addresses       JSONB NOT NULL DEFAULT '[]',
				project_ids     TEXT[] NOT NULL DEFAULT '{}',
				customer_ids    TEXT[] NOT NULL DEFAULT '{}',
				emptied_at      TIMESTAMPTZ,
				finished_at     TIMESTAMPTZ,
				attempts        INTEGER NOT NULL DEFAULT 0,
				last_error      TEXT NOT NULL DEFAULT '',
				next_attempt_at TIMESTAMPTZ NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_workspace_deletions_due
				ON workspace_deletions (next_attempt_at) WHERE finished_at IS NULL;
		`,
	},
	{
		Version:     19,
		Description: "the accounts that are being deleted",
		SQL: `
			-- An account that its person deleted (AccountDeletion). It has no
			-- foreign key: the account goes, and the row stays, so that an
			-- access token that is still valid does not create it again. A
			-- finished one keeps the id and dates only.
			CREATE TABLE IF NOT EXISTS account_deletions (
				user_id         TEXT PRIMARY KEY,
				requested_at    TIMESTAMPTZ NOT NULL,
				-- When the sign-in was gone and the account with it.
				closed_at       TIMESTAMPTZ,
				-- The name that rows of the workspaces can still have, the email
				-- address that their customers in Stripe can still have, and
				-- the workspaces that the person left.
				name            TEXT NOT NULL DEFAULT '',
				email           TEXT NOT NULL DEFAULT '',
				workspace_ids   TEXT[] NOT NULL DEFAULT '{}',
				emptied_at      TIMESTAMPTZ,
				finished_at     TIMESTAMPTZ,
				attempts        INTEGER NOT NULL DEFAULT 0,
				last_error      TEXT NOT NULL DEFAULT '',
				next_attempt_at TIMESTAMPTZ NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_account_deletions_due
				ON account_deletions (next_attempt_at) WHERE finished_at IS NULL;
		`,
	},
	{
		Version:     20,
		Description: "the identity provider of a user's sign-in",
		SQL: `
			-- The provider that oidc_sub is an id at. It is empty until the
			-- person signs in the next time.
			ALTER TABLE users ADD COLUMN IF NOT EXISTS oidc_issuer TEXT NOT NULL DEFAULT '';
		`,
	}, {
		Version:     21,
		Description: "the terms of service that a person accepted",
		SQL: `
			CREATE TABLE IF NOT EXISTS user_terms (
				user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				version     TEXT NOT NULL,
				accepted_at TIMESTAMPTZ NOT NULL,
				PRIMARY KEY (user_id, version)
			);
		`,
	},
}
