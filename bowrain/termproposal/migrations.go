package termproposal

import "github.com/neokapi/neokapi/bowrain/storage"

// LedgerTable records which of Migrations a database has applied.
const LedgerTable = "term_proposal_schema_migrations"

// Migrations is the schema of the proposed target terms. It names the
// workspaces table, so the auth schema is applied before it.
var Migrations = []storage.Migration{
	{
		Version:     1,
		Description: "the target terms the server proposes for a concept",
		SQL: `
			-- One row per concept and target language the server has asked the
			-- AI about, or holds an answer for. text is the proposed term and
			-- empty when none waits, forms its other shapes, and turned_down
			-- the terms a person refused, in lower case. suggested is the
			-- wording each member who may not decide the proposal suggests for
			-- it. asked names the question last put to the AI and asked_by the
			-- job that put it, so the same question is not paid for twice.
			--
			-- workspace_id is the workspace's id. A deleted workspace takes
			-- its rows with it; the terms log removes those of a concept it
			-- drops (termslog.Log.Materialize).
			CREATE TABLE IF NOT EXISTS term_proposals (
				workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
				concept_id   TEXT NOT NULL,
				locale       TEXT NOT NULL,
				text         TEXT NOT NULL DEFAULT '',
				forms        JSONB NOT NULL DEFAULT '[]',
				turned_down  JSONB NOT NULL DEFAULT '[]',
				suggested    JSONB NOT NULL DEFAULT '[]',
				asked        TEXT NOT NULL DEFAULT '',
				asked_by     TEXT NOT NULL DEFAULT '',
				updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (workspace_id, concept_id, locale)
			);

			-- A proposal and the terms turned down may stand as properties of
			-- the concept: term_proposal.<locale> and, one term per line,
			-- term_proposal_rejected.<locale>. Both are read over once. The
			-- properties stay on their concepts and nothing reads them. A concept
			-- names its workspace by its key (bowrain/storekey). A new database
			-- has no terms table yet, and nothing to read over.
			DO $$ BEGIN
				IF to_regclass('tb_concepts') IS NULL THEN
					RETURN;
				END IF;
				INSERT INTO term_proposals (workspace_id, concept_id, locale, text, turned_down)
				SELECT w.id, c.id, substring(p.key FROM '\.(.+)$'),
					COALESCE(max(btrim(p.value)) FILTER (WHERE p.key LIKE 'term\_proposal.%'), ''),
					COALESCE(jsonb_agg(DISTINCT lower(btrim(line.text)))
						FILTER (WHERE p.key LIKE 'term\_proposal\_rejected.%' AND btrim(line.text) <> ''), '[]')
				FROM tb_concepts c
				JOIN workspaces w ON COALESCE(NULLIF(w.store_key, ''), w.slug) = c.workspace_id
				CROSS JOIN LATERAL jsonb_each_text(CASE
					WHEN strpos(COALESCE(c.properties, ''), '"term_proposal') > 0 AND pg_input_is_valid(c.properties, 'jsonb') THEN
						CASE WHEN jsonb_typeof(c.properties::jsonb) = 'object' THEN c.properties::jsonb ELSE '{}' END
					ELSE '{}' END) p
				CROSS JOIN LATERAL regexp_split_to_table(p.value, E'\n') AS line(text)
				WHERE p.key ~ '^term_proposal(_rejected)?\..+$'
				GROUP BY w.id, c.id, substring(p.key FROM '\.(.+)$')
				ON CONFLICT (workspace_id, concept_id, locale) DO NOTHING;
			END $$;
		`,
	},
}
