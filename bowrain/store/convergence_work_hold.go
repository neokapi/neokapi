package store

import (
	"context"
	"fmt"
	"time"
)

// Held work: a gate refused to queue a draft for the rows, and they wait with
// the gate's reason until a release (#4398). The reasons are the stall
// reasons the server parks a run with; the store keeps them as text.

// HoldWork holds the item and language rows of the project's stream with the
// reason a gate refused them. A row the stream has not marked is written as
// read, so it starts no run until a release. A row that needs a person stays
// as it is: a gate does not decide that a person's work waits.
func (s *ConvergenceRunStore) HoldWork(ctx context.Context, projectID, stream, locale string, items []string, reason string) error {
	if len(items) == 0 {
		return nil
	}
	stream = RunStream(stream)
	now := workStamp()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("hold work: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, item := range items {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO convergence_work (project_id, stream, item, locale, kind, generation, read_generation,
				marked_at, updated_at, state, hold_reason)
			 VALUES ($1, $2, $3, $4, 'draft', 1, 1, $5, $5, $6, $7)
			 ON CONFLICT (project_id, stream, item, locale) DO UPDATE SET
				state = excluded.state, hold_reason = excluded.hold_reason, updated_at = excluded.updated_at
			 WHERE convergence_work.state <> $8`,
			projectID, stream, item, locale, now, WorkHeld, reason, WorkNeedsPerson); err != nil {
			return fmt.Errorf("hold work: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("hold work: %w", err)
	}
	return nil
}

// ReleaseHeldItems returns the item and language rows a gate held to
// needs_work, as read as they were: a run that queued their drafts after all
// clears them when it ends.
func (s *ConvergenceRunStore) ReleaseHeldItems(ctx context.Context, projectID, stream, locale string, items []string) error {
	if len(items) == 0 {
		return nil
	}
	args := []any{projectID, RunStream(stream), locale, WorkNeedsWork, workStamp(), WorkHeld}
	for _, item := range items {
		args = append(args, item)
	}
	//nolint:gosec // the IN list is $N tokens from placeholderList; every value binds through args
	_, err := s.db.ExecContext(ctx,
		`UPDATE convergence_work SET state = $4, hold_reason = '', updated_at = $5
		 WHERE project_id = $1 AND stream = $2 AND locale = $3 AND state = $6
		   AND item IN (`+placeholderList("pg", 7, len(items))+`)`, args...)
	if err != nil {
		return fmt.Errorf("release held items: %w", err)
	}
	return nil
}

// HeldStream is one project's stream with work held for one reason.
type HeldStream struct {
	ProjectID string
	Stream    string
	Reason    string
}

// HeldStreams returns the streams with work held for one of the reasons, in
// the order a release takes them: main streams first, then the streams whose
// newest mark is newest. At most limit (<= 0 means 200).
func (s *ConvergenceRunStore) HeldStreams(ctx context.Context, reasons []string, limit int) ([]HeldStream, error) {
	if len(reasons) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	args := []any{WorkHeld, limit}
	for _, r := range reasons {
		args = append(args, r)
	}
	//nolint:gosec // the IN list is $N tokens from placeholderList; every value binds through args
	rows, err := s.db.QueryContext(ctx,
		`SELECT project_id, stream, hold_reason FROM convergence_work
		 WHERE state = $1 AND hold_reason IN (`+placeholderList("pg", 3, len(reasons))+`)
		 GROUP BY project_id, stream, hold_reason
		 ORDER BY CASE WHEN stream = 'main' THEN 0 ELSE 1 END, MAX(marked_at) DESC, project_id, stream
		 LIMIT $2`, args...)
	if err != nil {
		return nil, fmt.Errorf("held streams: %w", err)
	}
	defer rows.Close()
	var out []HeldStream
	for rows.Next() {
		var h HeldStream
		if err := rows.Scan(&h.ProjectID, &h.Stream, &h.Reason); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ReleaseHeld moves the stream's rows held for one of the reasons back to
// needs_work, unread, so the next run of the stream derives them. It returns
// how many rows this call moved: of several servers releasing the same
// stream, one moves them.
func (s *ConvergenceRunStore) ReleaseHeld(ctx context.Context, projectID, stream string, reasons ...string) (int, error) {
	if len(reasons) == 0 {
		return 0, nil
	}
	args := []any{projectID, RunStream(stream), WorkNeedsWork, workStamp(), WorkHeld}
	for _, r := range reasons {
		args = append(args, r)
	}
	//nolint:gosec // the IN list is $N tokens from placeholderList; every value binds through args
	res, err := s.db.ExecContext(ctx,
		`UPDATE convergence_work SET state = $3, hold_reason = '', read_generation = 0, updated_at = $4
		 WHERE project_id = $1 AND stream = $2 AND state = $5 AND hold_reason IN (`+placeholderList("pg", 6, len(reasons))+`)`, args...)
	if err != nil {
		return 0, fmt.Errorf("release held work: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// HeldWork returns the stream's held rows, item and language, by reason.
func (s *ConvergenceRunStore) HeldWork(ctx context.Context, projectID, stream string) (map[string][][2]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT hold_reason, item, locale FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND state = $3
		 ORDER BY hold_reason, item, locale LIMIT 10000`,
		projectID, RunStream(stream), WorkHeld)
	if err != nil {
		return nil, fmt.Errorf("held work: %w", err)
	}
	defer rows.Close()
	out := map[string][][2]string{}
	for rows.Next() {
		var reason, item, locale string
		if err := rows.Scan(&reason, &item, &locale); err != nil {
			return nil, err
		}
		out[reason] = append(out[reason], [2]string{item, locale})
	}
	return out, rows.Err()
}

// workStamp is the time a row of the needs-work set is marked or changed, in
// the fixed-width layout, so that ordering by the text orders by time.
func workStamp() string { return heartbeatText(time.Now()) }
