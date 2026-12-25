package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/venue"
)

// ---------------------------------------------------------------------------
// Stream CRUD (PostgreSQL)
// ---------------------------------------------------------------------------

func (s *PostgresStore) CreateStream(ctx context.Context, st *platstore.Stream) error {
	if st.Name == "" {
		return errors.New("stream name cannot be empty")
	}
	if platstore.ReservedStream(st.Name) || platstore.ReservedStream(st.Parent) {
		return platstore.ErrReservedStream
	}
	now := time.Now().UTC()
	st.CreatedAt = now

	// One transaction reading one state of the parent: a copy that fails leaves
	// no stream behind, and a push that lands meanwhile is in the copy whole or
	// not at all. The branch keeps the name of that state, so a merge can ask
	// for what was written to the parent outside it. Nobody waits for the copy.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if st.Parent != "" {
		cursor, err := latestCursorOn(ctx, tx, st.ProjectID, st.Parent)
		if err != nil {
			return fmt.Errorf("get parent cursor: %w", err)
		}
		st.BaseCursor = cursor
	}
	if !st.IsOverlay() {
		copied, err := stateToCopy(ctx, tx, st.ProjectID, storeutil.DefaultStream(st.Parent))
		if err != nil {
			return err
		}
		st.CopiedState = copied
	}
	// The new stream starts from what its parent holds, content model included.
	if parent := storeutil.DefaultStream(st.Parent); parent != st.Name {
		from, err := scanStreamPg(tx.QueryRowContext(ctx, streamSelect, st.ProjectID, parent))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("get parent stream: %w", err)
		}
		if held := from.ContentModel(); held > st.ContentModel() {
			st.Properties = maps.Clone(st.Properties)
			if st.Properties == nil {
				st.Properties = map[string]string{}
			}
			st.Properties[venue.ContentModelEpochProperty] = strconv.Itoa(held)
		}
	}

	stored := st.Properties
	if st.CopiedState != "" {
		stored = map[string]string{platstore.StreamPropertyBranchedAt: st.CopiedState}
		maps.Copy(stored, st.Properties)
	}
	propsJSON, err := json.Marshal(stored)
	if err != nil {
		return fmt.Errorf("marshal stream properties: %w", err)
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO streams (project_id, name, parent, base_cursor, archived, description, created_at, created_by, properties, kind)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		st.ProjectID, st.Name, st.Parent, st.BaseCursor, st.Archived,
		st.Description, now, st.CreatedBy, string(propsJSON), string(st.Kind))
	if err != nil {
		return fmt.Errorf("insert stream: %w", err)
	}

	// A stream deleted earlier under the same name can have left rows: work that
	// was going on when it was deleted writes them afterwards.
	if st.Name != mainStream {
		if err := eraseStream(ctx, tx, st.ProjectID, st.Name); err != nil {
			return err
		}
	}

	// A pull request's overlay starts empty and holds only the items that
	// differ from its parent (CopyItemsFromParent).
	if st.IsOverlay() {
		return tx.Commit()
	}

	// Copy content, translations and approvals with their existing IDs so the
	// branch remains comparable to its parent and retains review decisions.
	parentStream := storeutil.DefaultStream(st.Parent)
	if err := branchStreamContent(ctx, tx, st.ProjectID, parentStream, st.Name, true, now); err != nil {
		return fmt.Errorf("branch %q from %q: %w", st.Name, parentStream, err)
	}
	return tx.Commit()
}

// ensureMainStream writes the row of a project's main stream. A project created
// before CreateProject wrote it can lack one.
func ensureMainStream(ctx context.Context, ex Execer, projectID string, now time.Time) error {
	if _, err := ex.ExecContext(ctx,
		`INSERT INTO streams (project_id, name, created_at) VALUES ($1, 'main', $2)
		 ON CONFLICT (project_id, name) DO NOTHING`,
		projectID, now); err != nil {
		return fmt.Errorf("insert the main stream: %w", err)
	}
	return nil
}

// raiseContentModel raises the content model recorded for a stream to epoch.
// It never lowers it.
func raiseContentModel(ctx context.Context, ex Execer, projectID, stream string, epoch int) error {
	if epoch <= 0 {
		return nil
	}
	if stream == "main" {
		if err := ensureMainStream(ctx, ex, projectID, time.Now().UTC()); err != nil {
			return err
		}
	}
	held := jsonObject("properties") + ` ->> '` + venue.ContentModelEpochProperty + `'`
	if _, err := ex.ExecContext(ctx,
		`UPDATE streams SET properties = (`+jsonObject("properties")+` || jsonb_build_object('`+venue.ContentModelEpochProperty+`', $3::text))::text
		 WHERE project_id = $1 AND name = $2
		   AND CASE WHEN `+held+` ~ '^[0-9]{1,9}$' THEN (`+held+`)::int ELSE 0 END < $4`,
		projectID, stream, strconv.Itoa(epoch), epoch); err != nil {
		return fmt.Errorf("record the content model of stream %q: %w", stream, err)
	}
	return nil
}

// streamCopy is one table a branch copies from its parent.
type streamCopy struct {
	table, columns, stamp string
	mintID                bool
	where                 string
	ofFiles               bool
	branchOnly            string
	rowVersion            bool
}

// branchStreamCopies lists the tables and columns copied into a new stream.
// Update them when adding a stream-scoped column.
//
// change_log is excluded: base_cursor records the branch point, and copying
// history would mark inherited content as changed on the new branch.
// stamp names a column to set to the branch time, or is empty.
//
// mintID marks globally keyed rows that need new IDs. Items and blocks
// preserve IDs so they can be compared with their parent stream.
//
// where narrows the rows copied. A retired item's row and its decisions stay
// on main alone: its content is not there to copy, and a branch that held the
// row would list a file nobody has.
//
// ofFiles marks rows about the files that push to a stream. A new branch
// starts from its parent's files, so it copies them. A merge brings the parent
// content and no files, so the parent keeps its own rows.
//
// branchOnly are columns a branch takes and an overlay leaves empty. An
// overlay's reviewed_by says that somebody decided on the overlay itself, and
// such a decision goes to main (promoteOverlayDecisions).
//
// rowVersion marks a table without a written_xid column. The transaction that
// wrote a row is then the one its row version names (rowVersionXid).
var branchStreamCopies = []streamCopy{
	{table: "items", columns: "id, project_id, name, format, item_type, block_index, preview_html, properties, collection_id, created_at", stamp: "updated_at", where: itemIsLive},
	{table: "blocks", columns: "id, project_id, item_name, item_id, source_id, name, type, mime_type, translatable, " +
		"content_hash, context_hash, source_revision, source_json, overlays, word_count, properties, owner_id, access, position, stored_at", stamp: "updated_at"},
	{table: "translations", columns: "project_id, block_id, locale, text, target_json, provider, metadata", stamp: "updated_at"},
	{table: "annotations", columns: "project_id, block_id, kind, payload", stamp: "updated_at", rowVersion: true},
	{table: "overlays_ext", columns: "project_id, block_id, kind, payload", stamp: "updated_at", rowVersion: true},
	{table: "pre_reviews", columns: "project_id, block_id, locale, score, reviewer, reasons, revision, created_at"},
	{table: "unit_decisions", columns: "project_id, item_id, item_name, unit, variant, status, " +
		"revision, basis, review_state, decided_by, decided_at, note, reasons, agent_host, by_reviewer, parked, assignee, " +
		"draft_basis, rejection_basis, rejection_count, governing_fingerprint, updated, verdict_at", stamp: "updated_at",
		where: decisionOnLiveItem, branchOnly: "reviewed_by, reviewed_at"},
	{table: "edition_writers", columns: "project_id, item_name, unit, variant, revision, author, origin, written_at, directed", rowVersion: true},
	{table: "translation_credits", columns: "project_id, block_id, variant, revision, author, created_at", rowVersion: true},
	{table: "pushed_blocks", columns: "project_id, block_id, content_hash, context_hash, source_revision, translatable, gone",
		stamp: "updated_at", ofFiles: true},
}

// branchStreamContent copies one stream's content into another, ids intact.
// Takes an Execer so a branch (its own statement) and a fast-forward merge
// (inside the transaction that just cleared the target) share one definition
// of what copying a stream means. files says whether what the files last
// pushed comes too, which a merge leaves out.
func branchStreamContent(ctx context.Context, ex Execer, projectID, from, to string, files bool, now time.Time) error {
	for _, c := range branchStreamCopies {
		if c.ofFiles && !files {
			continue
		}
		columns := c.columns
		if c.branchOnly != "" {
			columns += ", " + c.branchOnly
		}
		cols, sel := "stream, "+columns, "$1, "+columns
		args := []any{to}
		next := 2
		if c.mintID {
			cols = "id, " + cols
			sel = "substr(md5(random()::text || " + c.table + ".id), 1, 12), " + sel
		}
		if c.stamp != "" {
			cols += ", " + c.stamp
			sel += fmt.Sprintf(", $%d", next)
			args = append(args, now)
			next++
		}
		q := fmt.Sprintf(`INSERT INTO %s (%s) SELECT %s FROM %s WHERE project_id = $%d AND stream = $%d`,
			c.table, cols, sel, c.table, next, next+1)
		if c.where != "" {
			q += ` AND ` + c.where
		}
		args = append(args, projectID, from)
		if _, err := ex.ExecContext(ctx, q, args...); err != nil {
			return fmt.Errorf("copy %s: %w", c.table, err)
		}
	}
	return nil
}

// CopyItemsFromParent copies the named items of the overlay's parent into the
// overlay, with their blocks, translations, annotations, reviews and unit
// decisions, ids intact, as a branch copies its parent whole. A preview push
// calls it for each item it is about to change that the overlay does not hold
// yet, so the blocks the change leaves alone keep the parent's translations.
// An item the overlay already holds, or the parent lacks, is skipped.
func (s *PostgresStore) CopyItemsFromParent(ctx context.Context, projectID, overlay string, items []string) error {
	if len(items) == 0 {
		return nil
	}
	st, err := s.GetStream(ctx, projectID, overlay)
	if err != nil {
		return fmt.Errorf("read overlay %q: %w", overlay, err)
	}
	parent := storeutil.DefaultStream(st.Parent)
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Only the items the overlay does not hold already.
	rows, err := tx.QueryContext(ctx,
		`SELECT name FROM items WHERE project_id = $1 AND stream = $2 AND name = ANY($3) AND `+itemIsLive+`
		 AND name NOT IN (SELECT name FROM items WHERE project_id = $1 AND stream = $4)`,
		projectID, parent, items, overlay)
	if err != nil {
		return fmt.Errorf("list the items to copy: %w", err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			_ = rows.Close()
			return err
		}
		names = append(names, n)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(names) == 0 {
		return nil
	}

	// A file the overlay held and dropped can have left rows that say who wrote
	// its translations.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM edition_writers WHERE project_id=$1 AND stream=$2 AND item_name=ANY($3)`, projectID, overlay, names); err != nil {
		return fmt.Errorf("clear the writers of the items to copy: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM translation_credits WHERE project_id=$1 AND stream=$2 AND block_id IN
		 (SELECT id FROM blocks WHERE project_id=$1 AND stream=$3 AND item_name=ANY($4))`, projectID, overlay, parent, names); err != nil {
		return fmt.Errorf("clear the credited writers of the items to copy: %w", err)
	}

	now := time.Now().UTC()
	for _, c := range branchStreamCopies {
		cols := "stream, " + c.columns
		sel := "$1, " + c.columns
		args := []any{overlay}
		next := 2
		if c.stamp != "" {
			cols += ", " + c.stamp
			sel += fmt.Sprintf(", $%d", next)
			args = append(args, now)
			next++
		}
		var filter string
		switch c.table {
		case "items":
			filter = fmt.Sprintf("name = ANY($%d)", next+2)
		case "blocks", "unit_decisions", "edition_writers":
			filter = fmt.Sprintf("item_name = ANY($%d)", next+2)
		default:
			filter = fmt.Sprintf(`block_id IN (SELECT id FROM blocks WHERE project_id = $%d AND stream = $%d AND item_name = ANY($%d))`,
				next, next+1, next+2)
		}
		q := fmt.Sprintf(`INSERT INTO %s (%s) SELECT %s FROM %s WHERE project_id = $%d AND stream = $%d AND %s`,
			c.table, cols, sel, c.table, next, next+1, filter)
		if c.where != "" {
			q += ` AND ` + c.where
		}
		args = append(args, projectID, parent, names)
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return fmt.Errorf("copy %s into the overlay: %w", c.table, err)
		}
	}
	if err := fileUnderSeen(ctx, tx, projectID, overlay); err != nil {
		return err
	}
	return tx.Commit()
}

// streamSelect reads the row of project $1's stream $2 (scanStreamPg).
const streamSelect = `SELECT project_id, name, parent, base_cursor, archived, description, created_at, created_by, locked, locked_by, locked_at, properties, kind
	 FROM streams WHERE project_id = $1 AND name = $2`

func (s *PostgresStore) GetStream(ctx context.Context, projectID, name string) (*platstore.Stream, error) {
	return scanStreamPg(s.db.QueryRowContext(ctx, streamSelect, projectID, name))
}

func (s *PostgresStore) ListStreams(ctx context.Context, projectID string, includeArchived bool) ([]*platstore.Stream, error) {
	var query string
	var args []any
	if includeArchived {
		query = `SELECT project_id, name, parent, base_cursor, archived, description, created_at, created_by, locked, locked_by, locked_at, properties, kind
				 FROM streams WHERE project_id = $1 ORDER BY name`
		args = []any{projectID}
	} else {
		query = `SELECT project_id, name, parent, base_cursor, archived, description, created_at, created_by, locked, locked_by, locked_at, properties, kind
				 FROM streams WHERE project_id = $1 AND archived = FALSE ORDER BY name`
		args = []any{projectID}
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list streams: %w", err)
	}
	defer rows.Close()

	var result []*platstore.Stream
	for rows.Next() {
		st, err := scanStreamPg(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, st)
	}
	return result, rows.Err()
}

// jsonObject is the SQL for a stream's properties text, read as a JSON
// object: an empty value, a JSON null and anything else that is not an
// object read as the empty object.
func jsonObject(column string) string {
	v := "COALESCE(NULLIF(" + column + "::text, ''), '{}')::jsonb"
	return "(CASE WHEN jsonb_typeof(" + v + ") = 'object' THEN " + v + " ELSE '{}'::jsonb END)"
}

// SetStreamProperties sets and removes overlay_ properties of a stream in
// one statement, so a concurrent change to another property is never lost.
func (s *PostgresStore) SetStreamProperties(ctx context.Context, projectID, stream string, set map[string]string, unset []string) error {
	for key := range set {
		if !strings.HasPrefix(key, platstore.StreamPropertyOverlayPrefix) {
			return fmt.Errorf("stream property %q is not an overlay property", key)
		}
	}
	for _, key := range unset {
		if !strings.HasPrefix(key, platstore.StreamPropertyOverlayPrefix) {
			return fmt.Errorf("stream property %q is not an overlay property", key)
		}
	}
	if set == nil {
		set = map[string]string{}
	}
	if unset == nil {
		unset = []string{}
	}
	setJSON, err := json.Marshal(set)
	if err != nil {
		return fmt.Errorf("marshal stream properties: %w", err)
	}
	unsetJSON, err := json.Marshal(unset)
	if err != nil {
		return fmt.Errorf("marshal stream properties: %w", err)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE streams SET properties = (
		   (`+jsonObject("properties")+` || $1::jsonb)
		   - ARRAY(SELECT jsonb_array_elements_text($2::jsonb))
		 )::text
		 WHERE project_id=$3 AND name=$4`,
		string(setJSON), string(unsetJSON), projectID, stream)
	if err != nil {
		return fmt.Errorf("set stream properties: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("stream %q not found in project %s: %w", stream, projectID, sql.ErrNoRows)
	}
	return nil
}

// ListOverlays returns every overlay stream of every project.
func (s *PostgresStore) ListOverlays(ctx context.Context) ([]*platstore.Stream, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT project_id, name, parent, base_cursor, archived, description, created_at, created_by, locked, locked_by, locked_at, properties, kind
		 FROM streams WHERE kind = $1 ORDER BY project_id, name`, string(platstore.StreamKindOverlay))
	if err != nil {
		return nil, fmt.Errorf("list overlays: %w", err)
	}
	defer rows.Close()
	var result []*platstore.Stream
	for rows.Next() {
		st, err := scanStreamPg(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, st)
	}
	return result, rows.Err()
}

func (s *PostgresStore) UpdateStream(ctx context.Context, st *platstore.Stream) error {
	propsJSON, err := json.Marshal(st.Properties)
	if err != nil {
		return fmt.Errorf("marshal stream properties: %w", err)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE streams SET parent=$1, base_cursor=$2, archived=$3, description=$4, locked=$5, locked_by=$6, locked_at=$7,
		   properties = (
		     (SELECT COALESCE(jsonb_object_agg(key, value), '{}'::jsonb) FROM jsonb_each(`+jsonObject("$8")+`) WHERE NOT (starts_with(key, $11) OR key = ANY($12)))
		     || (SELECT COALESCE(jsonb_object_agg(key, value), '{}'::jsonb)
		         FROM jsonb_each(`+jsonObject("streams.properties")+`) WHERE starts_with(key, $11) OR key = ANY($12))
		   )::text
		 WHERE project_id=$9 AND name=$10`,
		st.Parent, st.BaseCursor, st.Archived, st.Description,
		st.Locked, st.LockedBy, st.LockedAt, string(propsJSON), st.ProjectID, st.Name,
		platstore.StreamPropertyOverlayPrefix, []string{venue.ContentModelEpochProperty, platstore.StreamPropertyBranchedAt})
	if err != nil {
		return fmt.Errorf("update stream: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("stream %q not found in project %s: %w", st.Name, st.ProjectID, sql.ErrNoRows)
	}
	return nil
}

// erasedWithAStream are the tables besides storeutil.StreamScopedTables that
// hold the work of one stream: who wrote its translations, what runs, checks
// and the ship gate found on it, what waits to be done, and what is derived
// from its content.
var erasedWithAStream = []string{
	"edition_writers", "translation_credits",
	"assets", "project_governance",
	"check_redrafts", "decision_checks", "decision_texts",
	"convergence_activity", "convergence_runs", "convergence_streams", "convergence_work",
	"ship_feed", "ship_gate_failures", "ship_verdicts", "voice_days",
	"block_texts", "context_reach", "item_check_tallies", "item_coordinates", "item_coordinate_state",
	"review_deck_facts", "review_plan_snapshots",
}

// eraseStream removes everything filed under a stream's name. stream_members
// and stream_tags follow the stream's row on their foreign key.
func eraseStream(ctx context.Context, tx *sql.Tx, projectID, name string) error {
	for _, table := range slices.Concat(storeutil.StreamScopedTables(), erasedWithAStream) {
		//nolint:gosec // table is a fixed literal, never user input
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM `+table+` WHERE project_id=$1 AND stream=$2`, projectID, name); err != nil {
			return fmt.Errorf("delete %s of stream %q: %w", table, name, err)
		}
	}
	// Its own collections, except one that a file of a stream made from it still
	// names because that stream sees no other by the name.
	streams, err := madeFrom(ctx, tx, projectID, name)
	if err != nil {
		return err
	}
	if err := fileUnderSeen(ctx, tx, projectID, streams...); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM collections c WHERE c.project_id=$1 AND c.stream=$2 AND NOT c.is_default
		 AND NOT EXISTS (SELECT 1 FROM items i WHERE i.project_id=$1 AND i.collection_id=c.id)`, projectID, name); err != nil {
		return fmt.Errorf("delete the collections of stream %q: %w", name, err)
	}
	// A task stays as the record of who was asked. An open one has no work left.
	if _, err := tx.ExecContext(ctx,
		`UPDATE tasks SET status='completed', completed_by='system', completed_at=$3, updated_at=$3
		 WHERE project_id=$1 AND stream=$2 AND status IN ('open', 'in_progress')`, projectID, name, time.Now().UTC()); err != nil {
		return fmt.Errorf("close the tasks of stream %q: %w", name, err)
	}
	return nil
}

// DeleteStream removes a stream and everything filed under it. A deleted stream
// is ERASED, not retained, so a stream created again under the same name starts
// empty instead of inheriting a dead one's work. It waits for the push and the
// block writes that hold the stream.
func (s *PostgresStore) DeleteStream(ctx context.Context, projectID, name string) error {
	if name == mainStream {
		return errors.New("cannot delete the main stream")
	}
	tx, err := beginStreamWrite(ctx, s.db, projectID, name, true)
	if err != nil {
		return fmt.Errorf("delete stream: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`DELETE FROM streams WHERE project_id=$1 AND name=$2`, projectID, name)
	if err != nil {
		return fmt.Errorf("delete stream: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("stream %q not found in project %s: %w", name, projectID, sql.ErrNoRows)
	}
	if err := eraseStream(ctx, tx, projectID, name); err != nil {
		return err
	}
	return tx.Commit()
}

// ---------------------------------------------------------------------------
// Stream operations
// ---------------------------------------------------------------------------

// MergeStream copies a branch into its parent while preserving content IDs,
// translations and approvals. It rejects the merge if the parent has changed
// since branching; divergent edits require an explicit decision by a person.
// The store copies rows because streams are stored as content rows, not commits.
//
// It is one transaction, which holds the write lock of both streams and the
// branch's row from before the parent is compared until the merge is in. So no
// push, edit or decision lands in between, and the branch is not deleted.
func (s *PostgresStore) MergeStream(ctx context.Context, projectID, streamName string, opts platstore.MergeOptions) (*platstore.MergeResult, error) {
	named, err := s.GetStream(ctx, projectID, streamName)
	if err != nil {
		return nil, fmt.Errorf("get stream: %w", err)
	}
	if named.Parent == "" {
		return nil, refusal.Newf("stream %q has no parent to merge into", streamName)
	}
	parentStream := storeutil.DefaultStream(named.Parent)
	// An overlay holds only the items its change alters. As the parent's whole
	// content it would delete every other one.
	if named.IsOverlay() {
		return nil, refusal.Newf("%q is a preview and cannot be merged: push the change itself to %q", streamName, parentStream)
	}

	// The parent's lock is taken before the branch's, so two merges down one
	// line of streams wait for each other in one order.
	query := streamSelect
	var tx *sql.Tx
	if opts.DryRun {
		tx, err = s.db.BeginTx(ctx, nil)
	} else {
		query += ` FOR UPDATE`
		tx, err = beginStreamWrite(ctx, s.db, projectID, parentStream, true)
	}
	if err != nil {
		return nil, fmt.Errorf("begin the merge of %q: %w", streamName, err)
	}
	defer func() { _ = tx.Rollback() }()
	if !opts.DryRun {
		if err := lockStream(ctx, tx, projectID, streamName, true); err != nil {
			return nil, err
		}
	}
	stream, err := scanStreamPg(tx.QueryRowContext(ctx, query, projectID, streamName))
	if err != nil {
		return nil, fmt.Errorf("get stream: %w", err)
	}
	// The parent's content becomes the branch's. Its rows go first, because a
	// fast-forward replaces state rather than merging into it. Exactly the rows
	// the copy brings back go: what people proposed on the parent, its open
	// conflicts, its history and what its files last pushed stay. All of it is
	// one transaction, so a refusal or a failure leaves the parent as it was.
	moved, err := movedSinceBranch(ctx, tx, stream, parentStream, !opts.DryRun)
	if err != nil {
		return nil, err
	}
	if moved || storeutil.DefaultStream(stream.Parent) != parentStream {
		return nil, refusal.Newf(
			"%q has moved since %q branched from it: merge is fast-forward only, so branch again or bring the changes across",
			parentStream, streamName)
	}

	result, err := branchChanges(ctx, tx, stream)
	if err != nil {
		return nil, err
	}
	if opts.DryRun {
		return result, nil
	}

	if err := returnRetiredItems(ctx, tx, projectID, streamName, parentStream); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if err := branchStreamContent(ctx, tx, projectID, streamName, parentStream, false, now); err != nil {
		return nil, fmt.Errorf("fast-forward %q onto %q: %w", parentStream, streamName, err)
	}
	if err := appendBranchHistory(ctx, tx, projectID, streamName, parentStream); err != nil {
		return nil, err
	}
	if err := lapseMergedApprovals(ctx, tx, projectID, parentStream, now); err != nil {
		return nil, err
	}
	if err := s.bringCollections(ctx, tx, projectID, streamName, parentStream); err != nil {
		return nil, err
	}
	if err := bringQuestions(ctx, tx, projectID, streamName, parentStream); err != nil {
		return nil, err
	}
	if err := raiseContentModel(ctx, tx, projectID, parentStream, stream.ContentModel()); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM pushed_blocks p WHERE p.project_id=$1 AND p.stream=$2
		 AND NOT EXISTS (SELECT 1 FROM blocks b WHERE b.project_id=$1 AND b.stream=$2 AND b.id=p.block_id)`,
		projectID, parentStream); err != nil {
		return nil, fmt.Errorf("drop what the files of %q pushed of the blocks the merge removed: %w", parentStream, err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO change_log (project_id, stream, block_id, change_type, correlation_id, logged_at)
		 SELECT $1, $4, block_id, change_type, $5, $6 FROM (`+latestBranchChanges+`) c ORDER BY block_id`,
		projectID, streamName, stream.BaseCursor, parentStream, ChangeContextFromContext(ctx).CorrelationID, now); err != nil {
		return nil, fmt.Errorf("log merge changes: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit merge: %w", err)
	}

	return result, nil
}

// rowVersionXid is the transaction that wrote a row, from the row version
// itself. A row version holds the lower half of the transaction's id, and no
// row is as old as a whole turn of that half. A write inside a savepoint has an
// id of its own there, so a table written in one needs a written_xid column.
const rowVersionXid = `(SELECT (CASE WHEN here > now THEN here - 4294967296 ELSE here END)::text::xid8
	FROM (SELECT now, now - now % 4294967296 + xmin::text::bigint AS here
	      FROM (SELECT pg_snapshot_xmax(pg_current_snapshot())::text::bigint AS now) n) v)`

// branchedAt is the state of its parent a branch copied: the database's name
// for it, and how many rows each table a merge replaces held in it.
//
// The snapshot counts transactions, which is a count of one database cluster. A
// database restored from a dump into another begins to count anew.
type branchedAt struct {
	Cluster  string         `json:"cluster"`
	Snapshot string         `json:"snapshot"`
	Rows     map[string]int `json:"rows"`
}

// replaced asks about the rows of one table a merge replaces on project $1's
// stream $2: how many there are, and how many of them were written outside the
// state $3. With clear it removes them, so what is asked about and what goes
// are the same rows.
func (c streamCopy) replaced(clear bool) string {
	wrote, where := "written_xid", ` WHERE project_id=$1 AND stream=$2`
	if c.rowVersion {
		wrote = rowVersionXid
	}
	if c.where != "" {
		where += ` AND ` + c.where
	}
	rows := `SELECT ` + wrote + ` AS wrote FROM ` + c.table + where
	if clear {
		rows = `DELETE FROM ` + c.table + where + ` RETURNING ` + wrote + ` AS wrote`
	}
	return `WITH held AS (` + rows + `)
		SELECT count(*), count(*) FILTER (WHERE NOT pg_visible_in_snapshot(wrote, $3::pg_snapshot)) FROM held`
}

// ClusterName names the database cluster the store is in, or nothing where the
// server's role may not read the name. A merge then notices that the database
// was restored from a dump only while the cluster it is in now has counted fewer
// transactions than the one the stream was copied in.
func (s *PostgresStore) ClusterName(ctx context.Context) (string, error) {
	return clusterOf(ctx, s.db)
}

// clusterOf is ClusterName against an arbitrary runner.
func clusterOf(ctx context.Context, tx Runner) (string, error) {
	var may bool
	if err := tx.QueryRowContext(ctx, `SELECT has_function_privilege('pg_control_system()', 'execute')`).Scan(&may); err != nil {
		return "", fmt.Errorf("name the database cluster: %w", err)
	}
	if !may {
		return "", nil
	}
	var name string
	if err := tx.QueryRowContext(ctx, `SELECT system_identifier::text FROM pg_control_system()`).Scan(&name); err != nil {
		return "", fmt.Errorf("name the database cluster: %w", err)
	}
	return name, nil
}

// stateToCopy names the state of a parent the transaction reads, for the branch
// that is about to copy it.
func stateToCopy(ctx context.Context, tx *sql.Tx, projectID, parent string) (string, error) {
	cluster, err := clusterOf(ctx, tx)
	if err != nil {
		return "", err
	}
	at := branchedAt{Cluster: cluster, Rows: map[string]int{}}
	if err := tx.QueryRowContext(ctx, `SELECT pg_current_snapshot()::text`).Scan(&at.Snapshot); err != nil {
		return "", fmt.Errorf("name the state of %q: %w", parent, err)
	}
	for _, c := range branchStreamCopies {
		if c.ofFiles {
			continue
		}
		var held, outside int
		if err := tx.QueryRowContext(ctx, c.replaced(false), projectID, parent, at.Snapshot).Scan(&held, &outside); err != nil {
			return "", fmt.Errorf("count the %s of %q: %w", c.table, parent, err)
		}
		at.Rows[c.table] = held
	}
	b, err := json.Marshal(at)
	if err != nil {
		return "", fmt.Errorf("record the state of %q: %w", parent, err)
	}
	return string(b), nil
}

// movedSinceBranch reports whether the parent of a branch holds or lacks
// anything the branch did not copy. Every row of a table a merge replaces names
// the transaction that last wrote it, whatever it changed: a text, an access, a
// note or a decision. The database keeps that name, so no write has to remember
// it. With no row written since, a removed one shows in the count. With clear
// it also removes the rows, and the caller rolls back when the parent moved.
func movedSinceBranch(ctx context.Context, tx *sql.Tx, st *platstore.Stream, parent string, clear bool) (bool, error) {
	cursor, err := latestCursorOn(ctx, tx, st.ProjectID, parent)
	if err != nil {
		return false, fmt.Errorf("read parent cursor: %w", err)
	}
	if cursor != st.BaseCursor {
		return true, nil
	}
	unknown := refusal.Newf("%q does not say which state of %q it copied, so it cannot be merged: create the stream again", st.Name, parent)
	cluster, err := clusterOf(ctx, tx)
	if err != nil {
		return false, err
	}
	var at branchedAt
	if err := json.Unmarshal([]byte(st.CopiedState), &at); err != nil || at.Snapshot == "" || at.Cluster != cluster {
		return false, unknown
	}
	// A cluster that has not counted as far as the snapshot is another one too.
	var counted bool
	if err := tx.QueryRowContext(ctx,
		`SELECT pg_snapshot_xmax($1::pg_snapshot) <= pg_snapshot_xmax(pg_current_snapshot())`, at.Snapshot).Scan(&counted); err != nil {
		return false, fmt.Errorf("compare the state %q copied with the database: %w", st.Name, err)
	}
	if !counted {
		return false, unknown
	}
	for _, c := range branchStreamCopies {
		if c.ofFiles {
			continue
		}
		var held, outside int
		if err := tx.QueryRowContext(ctx, c.replaced(clear), st.ProjectID, parent, at.Snapshot).Scan(&held, &outside); err != nil {
			return false, fmt.Errorf("compare the %s of %q with what %q copied: %w", c.table, parent, st.Name, err)
		}
		if outside > 0 || held != at.Rows[c.table] {
			return true, nil
		}
	}
	return false, nil
}

// returnRetiredItems makes room for the files of a branch at whose path the
// parent holds a retired one. The branch's file takes the path with the
// decisions of the retired one it has none of its own for, as a push that
// returns the file keeps them. The retired content stays under the reserved
// stream value, where a later write to the path finds it. Any other retired
// item stays as it is.
func returnRetiredItems(ctx context.Context, tx *sql.Tx, projectID, branch, parent string) error {
	const returned = `items p JOIN items b ON b.project_id=p.project_id AND b.stream=$3 AND (b.name=p.name OR b.id=p.id)`
	for _, q := range []string{
		`DELETE FROM unit_decisions d USING ` + returned + `
		 JOIN unit_decisions o ON o.project_id=b.project_id AND o.stream=b.stream AND o.item_id=b.id
		 WHERE p.project_id=$1 AND p.stream=$2 AND p.retired_at IS NOT NULL
		   AND d.project_id=p.project_id AND d.stream=p.stream AND d.item_id=p.id AND o.unit=d.unit AND o.variant=d.variant`,
		`UPDATE unit_decisions d SET item_id=b.id, item_name=b.name FROM ` + returned + `
		 WHERE p.project_id=$1 AND p.stream=$2 AND p.retired_at IS NOT NULL
		   AND d.project_id=p.project_id AND d.stream=p.stream AND d.item_id=p.id`,
		`DELETE FROM items d USING ` + returned + `
		 WHERE p.project_id=$1 AND p.stream=$2 AND p.retired_at IS NOT NULL
		   AND d.project_id=p.project_id AND d.stream=p.stream AND d.id=p.id`,
	} {
		if _, err := tx.ExecContext(ctx, q, projectID, parent, branch); err != nil {
			return fmt.Errorf("return the items %q brings back: %w", branch, err)
		}
	}
	return nil
}

// latestBranchChanges is the latest change of each block of project $1's stream
// $2 since the cursor $3.
const latestBranchChanges = `SELECT DISTINCT ON (block_id) block_id, change_type FROM change_log
	WHERE project_id=$1 AND stream=$2 AND seq > $3 ORDER BY block_id, seq DESC`

// branchChanges counts what a merge of the branch brings, and lists the first
// MaxChangesPerRequest of it.
func branchChanges(ctx context.Context, tx *sql.Tx, st *platstore.Stream) (*platstore.MergeResult, error) {
	rows, err := tx.QueryContext(ctx, latestBranchChanges, st.ProjectID, st.Name, st.BaseCursor)
	if err != nil {
		return nil, fmt.Errorf("get stream changes: %w", err)
	}
	defer rows.Close()
	result := &platstore.MergeResult{}
	for rows.Next() {
		var blockID, changeType string
		if err := rows.Scan(&blockID, &changeType); err != nil {
			return nil, fmt.Errorf("scan a stream change: %w", err)
		}
		ct := platstore.ChangeModified
		switch changeType {
		case "source_added":
			ct = platstore.ChangeAdded
			result.AddedBlocks++
		case "source_removed":
			ct = platstore.ChangeRemoved
			result.RemovedBlocks++
		default:
			result.ModifiedBlocks++
		}
		result.MergedBlocks++
		if len(result.Changes) < MaxChangesPerRequest {
			result.Changes = append(result.Changes, platstore.BlockChange{BlockID: blockID, ChangeType: ct})
		}
	}
	return result, rows.Err()
}

// historyColumns are the columns of block_history a merge brings to the parent.
// The database numbers each row it writes.
const historyColumns = `project_id, block_id, locale, change_type, text, coded_text, origin, author, actor_role,
	edit_reason, correlation_id, basis, basis_from, directed_by, directed, created_at`

// appendBranchHistory puts the edits made on a branch after its parent's own.
// A branch merges once, so no edit comes twice.
func appendBranchHistory(ctx context.Context, tx *sql.Tx, projectID, branch, parent string) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO block_history (stream, `+historyColumns+`)
		 SELECT $3, `+historyColumns+` FROM block_history WHERE project_id=$1 AND stream=$2 ORDER BY id`, projectID, branch, parent); err != nil {
		return fmt.Errorf("bring the history of %q to %q: %w", branch, parent, err)
	}
	return nil
}

// lapseMergedApprovals ends the open proposals to approve a source the merge
// replaced, as a push that changes the source does (lapseSourceApprovalsPg).
func lapseMergedApprovals(ctx context.Context, tx *sql.Tx, projectID, stream string, now time.Time) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE proposed_source_changes c
		 SET status='lapsed', decided_by='system', decision_reason='source content changed', decided_at=$3, updated_at=$3
		 FROM blocks b
		 WHERE c.project_id=$1 AND c.stream=$2 AND c.kind='approve' AND c.status='open'
		   AND b.project_id=c.project_id AND b.stream=c.stream AND b.item_name=c.item_name AND b.source_id=c.unit
		   AND b.source_revision <> c.source_revision`, projectID, stream, now); err != nil {
		return fmt.Errorf("lapse the proposed approvals of %q: %w", stream, err)
	}
	return nil
}

// bringQuestions moves the source proposals, with the tasks about them, and the
// conflicts of a branch to its parent, which holds the texts they are about now.
// The parent keeps its own.
//
// Two rows that ask the same stay two: an open proposal to approve a revision
// the parent has an open one for, and an open conflict on a text the parent has
// an open one on, stay on the branch. A text has one open conflict at a time,
// and the push that carries the branch's file to the parent asks again.
func bringQuestions(ctx context.Context, tx *sql.Tx, projectID, branch, parent string) error {
	for _, q := range []string{
		`UPDATE proposed_source_changes c SET stream=$3 WHERE c.project_id=$1 AND c.stream=$2
		 AND NOT (c.kind='approve' AND c.status='open' AND EXISTS (
			SELECT 1 FROM proposed_source_changes p WHERE p.project_id=$1 AND p.stream=$3 AND p.kind='approve' AND p.status='open'
			AND p.item_name=c.item_name AND p.unit=c.unit AND p.source_revision=c.source_revision))`,
		`UPDATE block_conflicts c SET stream=$3 WHERE c.project_id=$1 AND c.stream=$2
		 AND NOT (c.status='open' AND EXISTS (
			SELECT 1 FROM block_conflicts p WHERE p.project_id=$1 AND p.stream=$3 AND p.status='open' AND p.block_id=c.block_id))`,
		`UPDATE tasks t SET stream=$3 FROM proposed_source_changes c WHERE t.project_id=$1 AND t.stream=$2
		 AND c.project_id=$1 AND c.stream=$3 AND c.id=t.data->>'proposal_id'`,
	} {
		if _, err := tx.ExecContext(ctx, q, projectID, branch, parent); err != nil {
			return fmt.Errorf("bring the open questions of %q to %q: %w", branch, parent, err)
		}
	}
	return nil
}

// DiffStream compares a stream against its parent, by content.
//
// It reads both sides rather than replaying the change log. The log records
// what a stream DID; a diff has to answer what the two streams ARE, and those
// stop agreeing the moment a branch edits a unit back to the value its parent
// already held: the log has two entries and the streams have no difference.
//
// The comparison is by key, which is what stable ids across streams buy: the
// same unit carries the same id on both sides, so a difference is a hash
// inequality rather than a guess about which block corresponds to which.
func (s *PostgresStore) DiffStream(ctx context.Context, projectID, streamName string) (*platstore.StreamDiff, error) {
	stream, err := s.GetStream(ctx, projectID, streamName)
	if err != nil {
		return nil, fmt.Errorf("get stream: %w", err)
	}
	parentName := storeutil.DefaultStream(stream.Parent)

	diff := &platstore.StreamDiff{StreamName: streamName, ParentName: parentName}

	// A full outer join over the two sides: present on one only is an add or a
	// remove, present on both with differing content is a modification, and
	// present on both alike contributes nothing. Content is the wording (the
	// content hash) and the source revision, which also moves with an inline
	// code, so a branch that changed only a link reports that block modified.
	rows, err := s.db.QueryContext(ctx,
		`SELECT COALESCE(b.id, p.id),
			CASE WHEN p.id IS NULL THEN 'added'
			     WHEN b.id IS NULL THEN 'removed'
			     ELSE 'modified' END
		 FROM (SELECT id, content_hash, source_revision FROM blocks WHERE project_id=$1 AND stream=$2) b
		 FULL OUTER JOIN
		     (SELECT id, content_hash, source_revision FROM blocks WHERE project_id=$1 AND stream=$3) p
		 ON p.id = b.id
		 WHERE p.id IS NULL OR b.id IS NULL
		    OR p.content_hash <> b.content_hash OR p.source_revision <> b.source_revision
		 ORDER BY 1`,
		projectID, streamName, parentName)
	if err != nil {
		return nil, fmt.Errorf("diff stream %q against %q: %w", streamName, parentName, err)
	}
	defer rows.Close()

	for rows.Next() {
		var blockID, kind string
		if err := rows.Scan(&blockID, &kind); err != nil {
			return nil, fmt.Errorf("scan stream diff: %w", err)
		}
		var ct platstore.ChangeType
		switch kind {
		case "added":
			ct = platstore.ChangeAdded
		case "removed":
			ct = platstore.ChangeRemoved
		default:
			ct = platstore.ChangeModified
		}
		diff.Changes = append(diff.Changes, platstore.BlockChange{BlockID: blockID, ChangeType: ct})
	}
	return diff, rows.Err()
}

// ---------------------------------------------------------------------------
// Scan helper
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// Stream lock (PostgreSQL)
// ---------------------------------------------------------------------------

func (s *PostgresStore) LockStream(ctx context.Context, projectID, streamName, userID string) error {
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx,
		`UPDATE streams SET locked = TRUE, locked_by = $1, locked_at = $2
		 WHERE project_id = $3 AND name = $4 AND locked = FALSE`,
		userID, now, projectID, streamName)
	if err != nil {
		return fmt.Errorf("lock stream: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		st, err := s.GetStream(ctx, projectID, streamName)
		if err != nil {
			return fmt.Errorf("lock stream %q: %w", streamName, err)
		}
		if st.Locked {
			return fmt.Errorf("stream %q is already locked: %w", streamName, platstore.ErrStreamLocked)
		}
	}
	return nil
}

func (s *PostgresStore) UnlockStream(ctx context.Context, projectID, streamName string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE streams SET locked = FALSE, locked_by = '', locked_at = NULL
		 WHERE project_id = $1 AND name = $2`,
		projectID, streamName)
	if err != nil {
		return fmt.Errorf("unlock stream: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("stream %q not found in project %s: %w", streamName, projectID, sql.ErrNoRows)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Stream tags (PostgreSQL)
// ---------------------------------------------------------------------------

func (s *PostgresStore) CreateStreamTag(ctx context.Context, tag *platstore.StreamTag) error {
	if tag.ID == "" {
		tag.ID = id.New()
	}
	if tag.Kind == "" {
		tag.Kind = platstore.TagKindCustom
	}
	now := time.Now().UTC()
	tag.CreatedAt = now

	metaJSON, err := json.Marshal(tag.Metadata)
	if err != nil {
		return fmt.Errorf("marshal tag metadata: %w", err)
	}

	if tag.Kind == platstore.TagKindRelease {
		return s.createReleaseTag(ctx, tag, string(metaJSON))
	}

	_, err = s.db.ExecContext(ctx,
		`INSERT INTO stream_tags (id, project_id, stream, name, kind, cursor, metadata, created_by, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		tag.ID, tag.ProjectID, tag.Stream, tag.Name, string(tag.Kind),
		tag.Cursor, string(metaJSON), tag.CreatedBy, now)
	if isUniqueViolation(err) {
		return platstore.ErrTagExists
	}
	if err != nil {
		return fmt.Errorf("insert stream tag: %w", err)
	}
	return nil
}

func (s *PostgresStore) ListStreamTags(ctx context.Context, projectID, stream string) ([]*platstore.StreamTag, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, stream, name, kind, cursor, metadata, created_by, created_at, snapshot
		 FROM stream_tags WHERE project_id = $1 AND stream = $2 ORDER BY created_at DESC`,
		projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list stream tags: %w", err)
	}
	defer rows.Close()
	return scanStreamTagsPg(rows)
}

func (s *PostgresStore) GetStreamTag(ctx context.Context, projectID, stream, tagName string) (*platstore.StreamTag, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, stream, name, kind, cursor, metadata, created_by, created_at, snapshot
		 FROM stream_tags WHERE project_id = $1 AND stream = $2 AND name = $3`,
		projectID, stream, tagName)
	return scanStreamTagPg(row)
}

func (s *PostgresStore) DeleteStreamTag(ctx context.Context, projectID, stream, tagName string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM stream_tags WHERE project_id = $1 AND stream = $2 AND name = $3`,
		projectID, stream, tagName)
	if err != nil {
		return fmt.Errorf("delete stream tag: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("tag %q on stream %s: %w", tagName, stream, platstore.ErrTagNotFound)
	}
	return nil
}

func (s *PostgresStore) ListProjectTags(ctx context.Context, projectID string, kind platstore.StreamTagKind) ([]*platstore.StreamTag, error) {
	var query string
	var args []any
	if kind != "" {
		query = `SELECT id, project_id, stream, name, kind, cursor, metadata, created_by, created_at, snapshot
				 FROM stream_tags WHERE project_id = $1 AND kind = $2 ORDER BY created_at DESC`
		args = []any{projectID, string(kind)}
	} else {
		query = `SELECT id, project_id, stream, name, kind, cursor, metadata, created_by, created_at, snapshot
				 FROM stream_tags WHERE project_id = $1 ORDER BY created_at DESC`
		args = []any{projectID}
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list project tags: %w", err)
	}
	defer rows.Close()
	return scanStreamTagsPg(rows)
}

// ---------------------------------------------------------------------------
// Scan helpers
// ---------------------------------------------------------------------------

func scanStreamPg(row scanner) (*platstore.Stream, error) {
	var st platstore.Stream
	var kind string
	var propsJSON string
	err := row.Scan(&st.ProjectID, &st.Name, &st.Parent, &st.BaseCursor,
		&st.Archived, &st.Description, &st.CreatedAt, &st.CreatedBy,
		&st.Locked, &st.LockedBy, &st.LockedAt, &propsJSON, &kind)
	if err != nil {
		return nil, fmt.Errorf("scan stream: %w", err)
	}
	st.Kind = platstore.StreamKind(kind)
	if propsJSON != "" {
		if err := json.Unmarshal([]byte(propsJSON), &st.Properties); err != nil {
			return nil, fmt.Errorf("unmarshal stream properties: %w", err)
		}
	}
	st.CopiedState = st.Properties[platstore.StreamPropertyBranchedAt]
	delete(st.Properties, platstore.StreamPropertyBranchedAt)
	return &st, nil
}

func scanStreamTagPg(row scanner) (*platstore.StreamTag, error) {
	var tag platstore.StreamTag
	var kindStr, metaStr string
	err := row.Scan(&tag.ID, &tag.ProjectID, &tag.Stream, &tag.Name,
		&kindStr, &tag.Cursor, &metaStr, &tag.CreatedBy, &tag.CreatedAt, &tag.Snapshot)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, platstore.ErrTagNotFound
		}
		return nil, fmt.Errorf("scan stream tag: %w", err)
	}
	tag.Kind = platstore.StreamTagKind(kindStr)
	if metaStr != "" && metaStr != "{}" {
		if err := json.Unmarshal([]byte(metaStr), &tag.Metadata); err != nil {
			return nil, fmt.Errorf("unmarshal stream tag metadata: %w", err)
		}
	}
	return &tag, nil
}

func scanStreamTagsPg(rows *sql.Rows) ([]*platstore.StreamTag, error) {
	var result []*platstore.StreamTag
	for rows.Next() {
		tag, err := scanStreamTagPg(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, tag)
	}
	return result, rows.Err()
}
