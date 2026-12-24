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
	if st.Visibility == "" {
		st.Visibility = platstore.StreamPublic
	}
	now := time.Now().UTC()
	st.CreatedAt = now

	if st.Parent != "" {
		parent := storeutil.DefaultStream(st.Parent)
		cursor, err := s.LatestCursor(ctx, st.ProjectID, parent)
		if err != nil {
			return fmt.Errorf("get parent cursor: %w", err)
		}
		st.BaseCursor = cursor
	}
	// The new stream starts from what its parent holds, content model included.
	if parent := storeutil.DefaultStream(st.Parent); parent != st.Name {
		from, err := s.GetStream(ctx, st.ProjectID, parent)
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

	propsJSON, err := json.Marshal(st.Properties)
	if err != nil {
		return fmt.Errorf("marshal stream properties: %w", err)
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO streams (project_id, name, parent, base_cursor, archived, visibility, description, created_at, created_by, properties, kind)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		st.ProjectID, st.Name, st.Parent, st.BaseCursor, st.Archived,
		string(st.Visibility), st.Description, now, st.CreatedBy, string(propsJSON), string(st.Kind))
	if err != nil {
		return fmt.Errorf("insert stream: %w", err)
	}

	// A pull request's overlay starts empty and holds only the items that
	// differ from its parent (CopyItemsFromParent).
	if st.IsOverlay() {
		return nil
	}

	// Copy content, translations and approvals with their existing IDs so the
	// branch remains comparable to its parent and retains review decisions.
	parentStream := storeutil.DefaultStream(st.Parent)
	if err := branchStreamContent(ctx, s.db.DB, st.ProjectID, parentStream, st.Name, true, now); err != nil {
		return fmt.Errorf("branch %q from %q: %w", st.Name, parentStream, err)
	}

	return nil
}

// ensureMainStream writes the row of a project's main stream. A project created
// before CreateProject wrote it can lack one.
func ensureMainStream(ctx context.Context, ex Execer, projectID string, now time.Time) error {
	if _, err := ex.ExecContext(ctx,
		`INSERT INTO streams (project_id, name, visibility, created_at) VALUES ($1, 'main', $2, $3)
		 ON CONFLICT (project_id, name) DO NOTHING`,
		projectID, string(platstore.StreamPublic), now); err != nil {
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
var branchStreamCopies = []struct {
	table, columns, stamp string
	mintID                bool
	where                 string
	ofFiles               bool
}{
	{table: "items", columns: "id, project_id, name, format, item_type, block_index, preview_html, properties, collection_id, created_at", stamp: "updated_at", where: itemIsLive},
	{table: "blocks", columns: "id, project_id, item_name, item_id, source_id, name, type, mime_type, translatable, " +
		"content_hash, context_hash, source_revision, source_json, overlays, word_count, properties, owner_id, access, stored_at", stamp: "updated_at"},
	{table: "translations", columns: "project_id, block_id, locale, text, target_json, provider, metadata", stamp: "updated_at"},
	{table: "annotations", columns: "project_id, block_id, kind, payload", stamp: "updated_at"},
	{table: "overlays_ext", columns: "project_id, block_id, kind, payload", stamp: "updated_at"},
	{table: "pre_reviews", columns: "project_id, block_id, locale, score, reviewer, reasons, revision, created_at"},
	{table: "unit_decisions", columns: "project_id, item_id, item_name, unit, variant, status, " +
		"revision, basis, review_state, decided_by, decided_at, note, parked, assignee, governing_fingerprint, updated, verdict_at", stamp: "updated_at",
		where: decisionOnLiveItem},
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
		cols, sel := "stream, "+c.columns, "$1, "+c.columns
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
	tx, err := s.db.BeginTx(ctx, nil)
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
		case "blocks", "unit_decisions":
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
	return tx.Commit()
}

func (s *PostgresStore) GetStream(ctx context.Context, projectID, name string) (*platstore.Stream, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT project_id, name, parent, base_cursor, archived, visibility, description, created_at, created_by, locked, locked_by, locked_at, properties, kind
		 FROM streams WHERE project_id = $1 AND name = $2`, projectID, name)
	return scanStreamPg(row)
}

func (s *PostgresStore) ListStreams(ctx context.Context, projectID string, includeArchived bool) ([]*platstore.Stream, error) {
	var query string
	var args []any
	if includeArchived {
		query = `SELECT project_id, name, parent, base_cursor, archived, visibility, description, created_at, created_by, locked, locked_by, locked_at, properties, kind
				 FROM streams WHERE project_id = $1 ORDER BY name`
		args = []any{projectID}
	} else {
		query = `SELECT project_id, name, parent, base_cursor, archived, visibility, description, created_at, created_by, locked, locked_by, locked_at, properties, kind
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
		`SELECT project_id, name, parent, base_cursor, archived, visibility, description, created_at, created_by, locked, locked_by, locked_at, properties, kind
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
		`UPDATE streams SET parent=$1, base_cursor=$2, archived=$3, visibility=$4, description=$5, locked=$6, locked_by=$7, locked_at=$8,
		   properties = (
		     (SELECT COALESCE(jsonb_object_agg(key, value), '{}'::jsonb) FROM jsonb_each(`+jsonObject("$9")+`) WHERE NOT (starts_with(key, $12) OR key = $13))
		     || (SELECT COALESCE(jsonb_object_agg(key, value), '{}'::jsonb)
		         FROM jsonb_each(`+jsonObject("streams.properties")+`) WHERE starts_with(key, $12) OR key = $13)
		   )::text
		 WHERE project_id=$10 AND name=$11`,
		st.Parent, st.BaseCursor, st.Archived, string(st.Visibility),
		st.Description, st.Locked, st.LockedBy, st.LockedAt, string(propsJSON), st.ProjectID, st.Name,
		platstore.StreamPropertyOverlayPrefix, venue.ContentModelEpochProperty)
	if err != nil {
		return fmt.Errorf("update stream: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("stream %q not found in project %s: %w", st.Name, st.ProjectID, sql.ErrNoRows)
	}
	return nil
}

// DeleteStream removes a stream and everything filed under it. A deleted stream
// is ERASED, not retained: its items, targets, annotations, overlays, history,
// notes, change log, decision ledger and source proposals go with it, so a
// stream created again under the same name starts empty instead of inheriting a
// dead one's work. stream_members and stream_tags follow on their foreign key.
func (s *PostgresStore) DeleteStream(ctx context.Context, projectID, name string) error {
	if name == "main" {
		return errors.New("cannot delete the main stream")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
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

	// What the ship gate recorded of the stream goes too. A merge leaves it to
	// the parent, whose next pass judges what the merge moved.
	tables := append(storeutil.StreamScopedTables(), "ship_verdicts", "ship_gate_failures", "ship_feed", "voice_days")
	for _, table := range tables {
		//nolint:gosec // table is a fixed literal, never user input
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM `+table+` WHERE project_id=$1 AND stream=$2`, projectID, name); err != nil {
			return fmt.Errorf("delete %s for stream %q: %w", table, name, err)
		}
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
func (s *PostgresStore) MergeStream(ctx context.Context, projectID, streamName string, opts platstore.MergeOptions) (*platstore.MergeResult, error) {
	stream, err := s.GetStream(ctx, projectID, streamName)
	if err != nil {
		return nil, fmt.Errorf("get stream: %w", err)
	}
	if stream.Parent == "" {
		return nil, fmt.Errorf("stream %q has no parent to merge into", streamName)
	}
	parentStream := storeutil.DefaultStream(stream.Parent)

	// Has the parent moved since this branch was taken? base_cursor is where it
	// stood then; anything past it is work the branch never saw.
	parentCursor, err := s.LatestCursor(ctx, projectID, parentStream)
	if err != nil {
		return nil, fmt.Errorf("read parent cursor: %w", err)
	}
	if parentCursor != stream.BaseCursor {
		return nil, fmt.Errorf(
			"%q has moved since %q branched from it (branched at %d, now at %d): merge is fast-forward only, so re-branch or bring the changes across deliberately",
			parentStream, streamName, stream.BaseCursor, parentCursor)
	}

	changes, err := s.GetChanges(ctx, projectID, streamName, stream.BaseCursor, nil, MaxChangesPerRequest)
	if err != nil {
		return nil, fmt.Errorf("get stream changes: %w", err)
	}

	result := &platstore.MergeResult{}
	blockChanges := map[string]string{}
	for _, c := range changes.Changes {
		blockChanges[c.BlockID] = c.ChangeType
	}
	for _, blockID := range slices.Sorted(maps.Keys(blockChanges)) {
		changeType := blockChanges[blockID]
		var ct platstore.ChangeType
		switch {
		case changeType == "source_added":
			ct = platstore.ChangeAdded
			result.AddedBlocks++
		case changeType == "source_removed":
			ct = platstore.ChangeRemoved
			result.RemovedBlocks++
		default:
			ct = platstore.ChangeModified
			result.ModifiedBlocks++
		}
		result.Changes = append(result.Changes, platstore.BlockChange{BlockID: blockID, ChangeType: ct})
	}
	result.MergedBlocks = len(blockChanges)

	if opts.DryRun {
		return result, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// A retired item of the parent keeps its row and its decisions, unless the
	// branch holds a file at the same path. The branch's file then takes the
	// path, as a push that returns the file does, and the retired content stays
	// under the reserved stream value, where a later write to the path finds
	// it.
	if _, err := tx.ExecContext(ctx,
		`UPDATE items p SET retired_at=NULL WHERE p.project_id=$1 AND p.stream=$2 AND p.retired_at IS NOT NULL
		 AND EXISTS (SELECT 1 FROM items b WHERE b.project_id=$1 AND b.stream=$3 AND (b.name=p.name OR b.id=p.id))`,
		projectID, parentStream, streamName); err != nil {
		return nil, fmt.Errorf("return the items %q brings back: %w", streamName, err)
	}

	// The parent becomes the branch. Its rows go first, because a
	// fast-forward replaces state rather than merging into it. All of it is
	// one transaction, so a failure leaves the parent exactly as it was.
	for _, table := range storeutil.StreamScopedTables() {
		switch table {
		case "change_log":
			continue // the parent's history is appended to below, not replaced
		case "pushed_blocks":
			continue // the parent's own files are what pushes to it next
		}
		//nolint:gosec // table is a fixed literal from storeutil, never user input
		q := `DELETE FROM ` + table + ` WHERE project_id=$1 AND stream=$2`
		switch table {
		case "items":
			q += ` AND ` + itemIsLive
		case "unit_decisions":
			q += ` AND ` + decisionOnLiveItem
		}
		if _, err := tx.ExecContext(ctx, q, projectID, parentStream); err != nil {
			return nil, fmt.Errorf("clear %s on %q: %w", table, parentStream, err)
		}
	}
	now := time.Now().UTC()
	if err := branchStreamContent(ctx, tx, projectID, streamName, parentStream, false, now); err != nil {
		return nil, fmt.Errorf("fast-forward %q onto %q: %w", parentStream, streamName, err)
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

	for _, blockID := range slices.Sorted(maps.Keys(blockChanges)) {
		changeType := blockChanges[blockID]
		if err := logChange(ctx, tx, projectID, parentStream, blockID, changeType, "", ""); err != nil {
			return nil, fmt.Errorf("log merge change: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit merge: %w", err)
	}

	return result, nil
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
// Stream membership
// ---------------------------------------------------------------------------

func (s *PostgresStore) AddStreamMember(ctx context.Context, projectID, streamName, userID string) error {
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO stream_members (project_id, stream, user_id, added_at) VALUES ($1, $2, $3, $4)
		 ON CONFLICT(project_id, stream, user_id) DO NOTHING`,
		projectID, streamName, userID, now)
	if err != nil {
		return fmt.Errorf("add stream member: %w", err)
	}
	return nil
}

func (s *PostgresStore) RemoveStreamMember(ctx context.Context, projectID, streamName, userID string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM stream_members WHERE project_id=$1 AND stream=$2 AND user_id=$3`,
		projectID, streamName, userID)
	if err != nil {
		return fmt.Errorf("remove stream member: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("member %s not found in stream %s/%s: %w", userID, projectID, streamName, sql.ErrNoRows)
	}
	return nil
}

func (s *PostgresStore) ListStreamMembers(ctx context.Context, projectID, streamName string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT user_id FROM stream_members WHERE project_id=$1 AND stream=$2 ORDER BY user_id`,
		projectID, streamName)
	if err != nil {
		return nil, fmt.Errorf("list stream members: %w", err)
	}
	defer rows.Close()

	var members []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("scan stream member: %w", err)
		}
		members = append(members, uid)
	}
	return members, rows.Err()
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
	var visibility, kind string
	var propsJSON string
	err := row.Scan(&st.ProjectID, &st.Name, &st.Parent, &st.BaseCursor,
		&st.Archived, &visibility, &st.Description, &st.CreatedAt, &st.CreatedBy,
		&st.Locked, &st.LockedBy, &st.LockedAt, &propsJSON, &kind)
	if err != nil {
		return nil, fmt.Errorf("scan stream: %w", err)
	}
	st.Visibility = platstore.StreamVisibility(visibility)
	st.Kind = platstore.StreamKind(kind)
	if propsJSON != "" {
		if err := json.Unmarshal([]byte(propsJSON), &st.Properties); err != nil {
			return nil, fmt.Errorf("unmarshal stream properties: %w", err)
		}
	}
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
