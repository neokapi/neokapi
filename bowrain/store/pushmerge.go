package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
)

// The store behind concurrent edits of a block's source: what each block's
// file last pushed (pushed_blocks) and the conflicts a push leaves
// (block_conflicts). The rule that reads them is the push worker's
// (jobs.mergeSources). Every verb here is one statement over arrays, so a push
// of a whole project costs as many statements as a push of one block.

// pushedColumns reads the pushed version of a block b from the joined row p.
const pushedColumns = `p.block_id IS NOT NULL, COALESCE(p.content_hash, ''), COALESCE(p.context_hash, ''),
	COALESCE(p.source_revision, ''), COALESCE(p.translatable, FALSE), COALESCE(p.gone, FALSE)`

// pushedJoin joins the pushed version p of a block b.
const pushedJoin = ` LEFT JOIN pushed_blocks p
	ON p.project_id = b.project_id AND p.stream = b.stream AND p.block_id = b.id`

// pushedScan holds pushedColumns of one row.
type pushedScan struct {
	held    bool
	version platstore.BlockVersion
	gone    bool
}

func (p *pushedScan) into() []any {
	return []any{&p.held, &p.version.ContentHash, &p.version.ContextHash, &p.version.SourceRevision, &p.version.Translatable, &p.gone}
}

func (p *pushedScan) set(r *platstore.BlockHashRow) {
	if p.held {
		v := p.version
		v.LayoutHash = r.LayoutHash
		r.Pushed = &v
	}
	r.Gone = p.gone
}

// HeldSources reads the blocks of the items that a push may have to settle,
// with what their files last pushed and, on an overlay, the revision its parent
// holds of each. The database compares each block with its base, so the blocks
// whose files are up to date never leave it.
func (a pushApply) HeldSources(ctx context.Context, projectID, stream string, items, sent []string) ([]platstore.HeldSource, error) {
	if len(items) == 0 {
		return nil, nil
	}
	rows, err := a.tx.QueryContext(ctx,
		`SELECT b.item_name, b.id, b.source_id, b.content_hash, b.context_hash, b.source_revision, b.translatable,
			`+pushedColumns+`, COALESCE(c.id, ''), COALESCE(m.source_revision, '')
		 FROM blocks b`+pushedJoin+`
		 LEFT JOIN block_conflicts c ON c.project_id = b.project_id AND c.stream = b.stream
			AND c.block_id = b.id AND c.status = 'open'
		 LEFT JOIN blocks m ON m.project_id = b.project_id AND m.id = b.id AND m.stream = (
			SELECT COALESCE(NULLIF(o.parent, ''), 'main') FROM streams o
			WHERE o.project_id = $1 AND o.name = $2 AND o.kind = $4)
		 WHERE b.project_id = $1 AND b.stream = $2 AND b.item_name = ANY($3)
			AND (p.block_id IS NULL OR p.gone OR p.source_revision <> b.source_revision
				OR c.id IS NOT NULL OR b.id = ANY($5))`,
		projectID, storeutil.DefaultStream(stream), items, string(platstore.StreamKindOverlay), sent)
	if err != nil {
		return nil, fmt.Errorf("read what the files last pushed: %w", err)
	}
	defer rows.Close()
	var out []platstore.HeldSource
	for rows.Next() {
		var h platstore.HeldSource
		var p pushedScan
		dest := []any{&h.ItemName, &h.ID, &h.SourceID, &h.ContentHash, &h.ContextHash, &h.SourceRevision, &h.Translatable}
		dest = append(dest, p.into()...)
		dest = append(dest, &h.Conflict, &h.ParentRevision)
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("scan what a file last pushed: %w", err)
		}
		p.set(&h.BlockHashRow)
		out = append(out, h)
	}
	return out, rows.Err()
}

// EditedOnServer finds the last source change of each block in the change log
// and asks the audit log whether the change service made it. Every row one
// operation writes carries its correlation id, and the operation's audit
// record names the same id: content.changed for an edit made on the server,
// push.completed for a push. Compacting the change log keeps the newest row of
// each block, so the live log answers.
func (a pushApply) EditedOnServer(ctx context.Context, projectID, stream string, blockIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(blockIDs) == 0 {
		return out, nil
	}
	edited, err := stringColumn(ctx, a.tx, editedOnServerSQL,
		projectID, storeutil.DefaultStream(stream), blockIDs, string(platev.EventContentChanged))
	if err != nil {
		return nil, fmt.Errorf("look for source changes made on the server: %w", err)
	}
	for _, id := range edited {
		out[id] = true
	}
	return out, nil
}

const editedOnServerSQL = `WITH last AS (
	SELECT DISTINCT ON (l.block_id) l.block_id, l.correlation_id
	FROM change_log l
	WHERE l.project_id = $1 AND l.stream = $2 AND l.block_id = ANY($3)
	  AND l.change_type IN ('source_added', 'source_modified')
	ORDER BY l.block_id, l.seq DESC
)
SELECT last.block_id FROM last
WHERE last.correlation_id <> '' AND EXISTS (
	SELECT 1 FROM audit_log a
	WHERE a.data ? 'correlation_id' AND a.data->>'correlation_id' = last.correlation_id
	  AND a.project_id = $1 AND a.event_type = $4)`

// TranslationsEditedOnServer finds the last change of each translation's wording
// in the block history. A change that a member made in a request has their role
// there. For any other, the audit log is read, as for EditedOnServer.
func (a pushApply) TranslationsEditedOnServer(ctx context.Context, projectID, stream string, translations []platstore.TargetRef) (map[platstore.TargetRef]bool, error) {
	out := map[platstore.TargetRef]bool{}
	if len(translations) == 0 {
		return out, nil
	}
	from, err := takenOverFrom(ctx, a.tx, projectID, stream)
	if err != nil {
		return nil, err
	}
	blocks, locales := make([]string, len(translations)), make([]string, len(translations))
	for i, t := range translations {
		blocks[i], locales[i] = t.BlockID, t.Locale
	}
	rows, err := a.tx.QueryContext(ctx, translationsEditedSQL,
		projectID, append(historyStreams(stream), from...), blocks, locales, string(platev.EventContentChanged))
	if err != nil {
		return nil, fmt.Errorf("look for translations written on the server: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var t platstore.TargetRef
		if err := rows.Scan(&t.BlockID, &t.Locale); err != nil {
			return nil, fmt.Errorf("scan a translation written on the server: %w", err)
		}
		out[t] = true
	}
	return out, rows.Err()
}

const translationsEditedSQL = `WITH last AS (
	SELECT DISTINCT ON (h.block_id, h.locale) h.block_id, h.locale, h.correlation_id, h.actor_role
	FROM unnest($3::text[], $4::text[]) AS t(block_id, locale)
	JOIN block_history h ON h.block_id = t.block_id AND h.locale = t.locale
	WHERE h.project_id = $1 AND h.stream = ANY($2::text[]) AND h.change_type IN ` + targetContentChangeTypes + `
	ORDER BY h.block_id, h.locale, array_position($2::text[], h.stream), h.id DESC
)
SELECT last.block_id, last.locale FROM last
WHERE last.actor_role <> '' OR last.correlation_id <> '' AND EXISTS (
	SELECT 1 FROM audit_log a
	WHERE a.data ? 'correlation_id' AND a.data->>'correlation_id' = last.correlation_id
	  AND a.project_id = $1 AND a.event_type = $5)`

// AnsweredConflicts reads the clashes on the blocks a person settled for the
// server.
func (a pushApply) AnsweredConflicts(ctx context.Context, projectID, stream string, blockIDs []string) (map[platstore.AnsweredConflict]bool, error) {
	out := map[platstore.AnsweredConflict]bool{}
	if len(blockIDs) == 0 {
		return out, nil
	}
	rows, err := a.tx.QueryContext(ctx,
		`SELECT block_id, server_revision, pushed_revision FROM block_conflicts
		 WHERE project_id = $1 AND stream = $2 AND block_id = ANY($3) AND status = 'resolved' AND resolution = 'server'`,
		projectID, storeutil.DefaultStream(stream), blockIDs)
	if err != nil {
		return nil, fmt.Errorf("read the settled conflicts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c platstore.AnsweredConflict
		if err := rows.Scan(&c.BlockID, &c.ServerRevision, &c.PushedRevision); err != nil {
			return nil, fmt.Errorf("scan a settled conflict: %w", err)
		}
		out[c] = true
	}
	return out, rows.Err()
}

// RecordPushedVersions records what each block's file holds after this push.
func (a pushApply) RecordPushedVersions(ctx context.Context, projectID, stream string, versions []platstore.PushedVersion) error {
	if len(versions) == 0 {
		return nil
	}
	if err := a.hold(ctx, projectID, stream); err != nil {
		return err
	}
	return recordPushedVersionsTx(ctx, a.tx, projectID, storeutil.DefaultStream(stream), versions)
}

func recordPushedVersionsTx(ctx context.Context, tx Runner, projectID, stream string, versions []platstore.PushedVersion) error {
	ids := make([]string, len(versions))
	stored := make([]bool, len(versions))
	content := make([]string, len(versions))
	revision := make([]string, len(versions))
	gone := make([]bool, len(versions))
	for i, v := range versions {
		ids[i], stored[i], content[i], revision[i], gone[i] = v.BlockID, v.Stored, v.ContentHash, v.SourceRevision, v.Gone
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO pushed_blocks (project_id, stream, block_id, content_hash, context_hash, source_revision, translatable, gone, updated_at)
		 SELECT b.project_id, b.stream, b.id,
			CASE WHEN v.stored THEN b.content_hash ELSE v.content END, b.context_hash,
			CASE WHEN v.stored THEN b.source_revision ELSE v.revision END, b.translatable, v.gone, $8
		 FROM (SELECT DISTINCT ON (id) * FROM unnest($3::text[], $4::boolean[], $5::text[], $6::text[], $7::boolean[])
			AS u(id, stored, content, revision, gone)) v
		 JOIN blocks b ON b.project_id = $1 AND b.stream = $2 AND b.id = v.id
		 ON CONFLICT (project_id, stream, block_id) DO UPDATE SET
			content_hash = EXCLUDED.content_hash, context_hash = EXCLUDED.context_hash,
			source_revision = EXCLUDED.source_revision, translatable = EXCLUDED.translatable,
			gone = EXCLUDED.gone, updated_at = EXCLUDED.updated_at
		 WHERE (pushed_blocks.content_hash, pushed_blocks.context_hash, pushed_blocks.source_revision, pushed_blocks.translatable, pushed_blocks.gone)
			IS DISTINCT FROM (EXCLUDED.content_hash, EXCLUDED.context_hash, EXCLUDED.source_revision, EXCLUDED.translatable, EXCLUDED.gone)`,
		projectID, stream, ids, stored, content, revision, gone, time.Now().UTC()); err != nil {
		return fmt.Errorf("record what the files hold: %w", err)
	}
	return nil
}

// conflictRow is one conflict as OpenConflicts hands it to the database.
type conflictRow struct {
	ID       string `json:"id"`
	Block    string `json:"block"`
	Field    string `json:"field"`
	Server   string `json:"server"`
	Pushed   string `json:"pushed"`
	Content  string `json:"content"`
	RunsJSON string `json:"runs"`
}

// OpenConflicts opens or updates the one open conflict of each block. One that
// names the same two versions already is left as it is, with the member who
// pushed it first, and is not among the ids returned.
func (a pushApply) OpenConflicts(ctx context.Context, projectID, stream, pushedBy, pushID string, conflicts []platstore.PushConflict) (map[string]string, error) {
	out := map[string]string{}
	if len(conflicts) == 0 {
		return out, nil
	}
	if err := a.hold(ctx, projectID, stream); err != nil {
		return nil, err
	}
	list := make([]conflictRow, len(conflicts))
	for i, c := range conflicts {
		runs := c.PushedSource
		if runs == nil {
			runs = []model.Run{}
		}
		raw, err := json.Marshal(runs)
		if err != nil {
			return nil, fmt.Errorf("marshal the pushed source of block %s: %w", c.BlockID, err)
		}
		if c.ID == "" {
			c.ID = id.New()
		}
		list[i] = conflictRow{ID: c.ID, Block: c.BlockID, Field: c.Field, Server: c.ServerRevision,
			Pushed: c.PushedRevision, Content: c.PushedContentHash, RunsJSON: string(raw)}
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return nil, fmt.Errorf("marshal the conflicts: %w", err)
	}
	rows, err := a.tx.QueryContext(ctx,
		`INSERT INTO block_conflicts (id, project_id, stream, block_id, field, server_revision,
			pushed_revision, pushed_content_hash, pushed_source, pushed_by, push_id, created_at, updated_at)
		 SELECT c.id, $1, $2, c.block, c.field, c.server, c.pushed, c.content, c.runs, $4, $5, $6, $6
		 FROM jsonb_to_recordset($3::jsonb)
			AS c(id text, block text, field text, server text, pushed text, content text, runs text)
		 ON CONFLICT (project_id, stream, block_id) WHERE status = 'open' DO UPDATE SET
			field = EXCLUDED.field, server_revision = EXCLUDED.server_revision,
			pushed_revision = EXCLUDED.pushed_revision, pushed_content_hash = EXCLUDED.pushed_content_hash,
			pushed_source = EXCLUDED.pushed_source, pushed_by = EXCLUDED.pushed_by,
			push_id = EXCLUDED.push_id, updated_at = EXCLUDED.updated_at
		 WHERE (block_conflicts.field, block_conflicts.server_revision, block_conflicts.pushed_revision)
			IS DISTINCT FROM (EXCLUDED.field, EXCLUDED.server_revision, EXCLUDED.pushed_revision)
		 RETURNING block_id, id`,
		projectID, storeutil.DefaultStream(stream), string(raw), pushedBy, pushID, time.Now().UTC())
	if err != nil {
		return nil, fmt.Errorf("open the conflicts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var block, conflict string
		if err := rows.Scan(&block, &conflict); err != nil {
			return nil, fmt.Errorf("scan an opened conflict: %w", err)
		}
		out[block] = conflict
	}
	return out, rows.Err()
}

// EndConflicts closes the open conflicts of blocks whose two sides agree
// again. Nobody decided them, so they name no answer.
func (a pushApply) EndConflicts(ctx context.Context, projectID, stream string, blockIDs []string) error {
	if len(blockIDs) == 0 {
		return nil
	}
	if err := a.hold(ctx, projectID, stream); err != nil {
		return err
	}
	if _, err := a.tx.ExecContext(ctx,
		`UPDATE block_conflicts SET status = 'ended', updated_at = $4
		 WHERE project_id = $1 AND stream = $2 AND block_id = ANY($3) AND status = 'open'`,
		projectID, storeutil.DefaultStream(stream), blockIDs, time.Now().UTC()); err != nil {
		return fmt.Errorf("end the conflicts: %w", err)
	}
	return nil
}
