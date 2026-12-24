package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
)

// The conflicts pushes leave, as a person reads and answers them. The push
// worker opens and ends them (pushmerge.go).

var _ platstore.ConflictStore = (*PostgresStore)(nil)

// openConflictWhere selects the open conflicts c with their block b. A
// conflict whose block has the file's source by now waits for nobody.
const openConflictWhere = ` FROM block_conflicts c
	 JOIN blocks b ON b.project_id = c.project_id AND b.stream = c.stream AND b.id = c.block_id
	 WHERE c.project_id = $1 AND c.status = 'open'
	   AND NOT (c.field = 'source' AND b.source_revision = c.pushed_revision)`

const openConflictSelect = `SELECT c.id, c.stream, c.block_id, c.field, b.source_revision, c.pushed_revision,
	c.pushed_content_hash, c.pushed_source, c.pushed_by, c.created_at,
	b.item_name, COALESCE(NULLIF(b.source_id, ''), b.id), b.source_json, b.access, ` + sourceEditable + openConflictWhere

// scanOpenConflict reads a row of openConflictSelect. The error is a
// BlockAccessError when the member it was asked for may not answer.
func scanOpenConflict(row scanner) (*platstore.OpenConflict, error) {
	var c platstore.OpenConflict
	var pushed, server, access string
	var editable bool
	if err := row.Scan(&c.ID, &c.Stream, &c.BlockID, &c.Field, &c.ServerRevision, &c.PushedRevision,
		&c.PushedContentHash, &pushed, &c.PushedBy, &c.Since, &c.ItemName, &c.Unit, &server, &access, &editable); err != nil {
		return nil, err
	}
	if !editable {
		return nil, &platstore.BlockAccessError{Access: access}
	}
	var runs []model.Run
	if err := json.Unmarshal([]byte(pushed), &runs); err != nil {
		return nil, fmt.Errorf("read the pushed source of conflict %s: %w", c.ID, err)
	}
	c.PushedSource, c.ServerSource = runs, UnmarshalSourceRuns(server)
	return &c, nil
}

// CountOpenConflicts counts the open conflicts of one stream that by may answer.
func (s *PostgresStore) CountOpenConflicts(ctx context.Context, projectID, stream string, by platstore.SourceEditor) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*)`+openConflictWhere+` AND c.stream = $2 AND `+sourceEditable,
		append([]any{projectID, storeutil.DefaultStream(stream)}, sourceEditorArgs(by)...)...).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count the open conflicts: %w", err)
	}
	return n, nil
}

// ListOpenConflicts pages the open conflicts of one stream that by may answer,
// oldest first.
func (s *PostgresStore) ListOpenConflicts(ctx context.Context, projectID, stream string, by platstore.SourceEditor, after *platstore.OpenConflictKey, limit int) ([]platstore.OpenConflict, error) {
	query := openConflictSelect + ` AND c.stream = $2 AND ` + sourceEditable
	args := append([]any{projectID, storeutil.DefaultStream(stream)}, sourceEditorArgs(by)...)
	args = append(args, limit)
	if after != nil {
		query += ` AND (c.created_at, c.id) > ($7, $8)`
		args = append(args, after.Since, after.ID)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY c.created_at, c.id LIMIT $6`, args...)
	if err != nil {
		return nil, fmt.Errorf("list the open conflicts: %w", err)
	}
	defer rows.Close()
	var out []platstore.OpenConflict
	for rows.Next() {
		c, err := scanOpenConflict(rows)
		if err != nil {
			return nil, fmt.Errorf("list the open conflicts: %w", err)
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// GetOpenConflict reads one open conflict that by may answer.
func (s *PostgresStore) GetOpenConflict(ctx context.Context, projectID, conflictID string, by platstore.SourceEditor) (*platstore.OpenConflict, error) {
	c, err := scanOpenConflict(s.db.QueryRowContext(ctx, openConflictSelect+` AND c.id = $2`,
		append([]any{projectID, conflictID}, sourceEditorArgs(by)...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, platstore.ErrConflictEnded
	}
	if err != nil {
		return nil, fmt.Errorf("read conflict %s: %w", conflictID, err)
	}
	return c, nil
}

// AnswerConflict settles a conflict under the stream's write lock, which a
// push holds alone, so a push either sees the answer or comes before it.
func (s *PostgresStore) AnswerConflict(ctx context.Context, projectID string, a platstore.ConflictAnswer) error {
	var stream string
	err := s.db.QueryRowContext(ctx, `SELECT stream FROM block_conflicts WHERE project_id = $1 AND id = $2`,
		projectID, a.ID).Scan(&stream)
	if errors.Is(err, sql.ErrNoRows) {
		return platstore.ErrConflictEnded
	}
	if err != nil {
		return fmt.Errorf("find conflict %s: %w", a.ID, err)
	}
	tx, err := beginStreamWrite(ctx, s.db, projectID, stream, false)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := answerConflictTx(ctx, tx, projectID, stream, a); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit the answer to conflict %s: %w", a.ID, err)
	}
	return nil
}

// answerConflictTx settles a conflict of the stream on a transaction that
// holds the stream's write lock and has not written the block yet. It holds the
// conflict's own block, so what it judges stands until the answer commits.
func answerConflictTx(ctx context.Context, tx Runner, projectID, stream string, a platstore.ConflictAnswer) error {
	var block, field, status, pushed, content, stored, access string
	var editable bool
	args := append([]any{projectID, a.ID}, sourceEditorArgs(a.By)...)
	err := tx.QueryRowContext(ctx,
		`SELECT c.block_id, c.field, c.status, c.pushed_revision, c.pushed_content_hash, b.source_revision, b.access, `+sourceEditable+`
		 FROM block_conflicts c
		 JOIN blocks b ON b.project_id = c.project_id AND b.stream = c.stream AND b.id = c.block_id
		 WHERE c.project_id = $1 AND c.id = $2 AND c.stream = $6 FOR UPDATE`, append(args, stream)...).
		Scan(&block, &field, &status, &pushed, &content, &stored, &access, &editable)
	if errors.Is(err, sql.ErrNoRows) || err == nil && status != "open" {
		return platstore.ErrConflictEnded
	}
	if err != nil {
		return fmt.Errorf("read conflict %s: %w", a.ID, err)
	}
	if !editable {
		return &platstore.BlockAccessError{Access: access}
	}
	if pushed != a.PushedRevision || stored != a.ServerRevision {
		return platstore.ErrConflictMoved
	}

	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE block_conflicts SET status = 'resolved', resolution = $3, resolved_by = $4,
			server_revision = $5, resolved_at = $6, updated_at = $6
		 WHERE project_id = $1 AND id = $2`,
		projectID, a.ID, a.Answer, a.By.UserID, stored, now); err != nil {
		return fmt.Errorf("record the answer to conflict %s: %w", a.ID, err)
	}
	switch {
	case field == platstore.ConflictSource:
		err = recordPushedVersionsTx(ctx, tx, projectID, stream, []platstore.PushedVersion{
			{BlockID: block, ContentHash: content, SourceRevision: pushed},
		})
	case a.Answer == platstore.AnswerPushed:
		err = deleteBlocksTx(ctx, tx, projectID, stream, []string{block})
	}
	return err
}
