package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	query := `UPDATE convergence_work SET state = $4, hold_reason = '', updated_at = $5
		 WHERE project_id = $1 AND stream = $2 AND locale = $3 AND state = $6 AND item = ANY($7)`
	if !s.pg {
		query = `UPDATE convergence_work SET state = $4, hold_reason = '', updated_at = $5
		 WHERE project_id = $1 AND stream = $2 AND locale = $3 AND state = $6
		   AND item IN (SELECT value FROM json_each($7))`
	}
	_, err := s.db.ExecContext(ctx, query,
		projectID, RunStream(stream), locale, WorkNeedsWork, workStamp(), WorkHeld, s.listArg(items))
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
	query := `SELECT project_id, stream, hold_reason FROM convergence_work
		 WHERE state = $1 AND hold_reason = ANY($3)
		 GROUP BY project_id, stream, hold_reason
		 ORDER BY CASE WHEN stream = 'main' THEN 0 ELSE 1 END, MAX(marked_at) DESC, project_id, stream
		 LIMIT $2`
	if !s.pg {
		query = `SELECT project_id, stream, hold_reason FROM convergence_work
		 WHERE state = $1 AND hold_reason IN (SELECT value FROM json_each($3))
		 GROUP BY project_id, stream, hold_reason
		 ORDER BY CASE WHEN stream = 'main' THEN 0 ELSE 1 END, MAX(marked_at) DESC, project_id, stream
		 LIMIT $2`
	}
	rows, err := s.db.QueryContext(ctx, query, WorkHeld, limit, s.listArg(reasons))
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

// HeldStreamsAfter returns up to limit streams with work held for one of the
// reasons, ordered by project, stream and reason, starting after the stream
// after (the zero value starts at the beginning). Passing the last stream of
// one page as after gives the next page, so a caller visits every held
// stream once even while it releases some of them. limit <= 0 means 200.
func (s *ConvergenceRunStore) HeldStreamsAfter(ctx context.Context, reasons []string, after HeldStream, limit int) ([]HeldStream, error) {
	if len(reasons) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	match := "hold_reason = ANY($3)"
	if !s.pg {
		match = "hold_reason IN (SELECT value FROM json_each($3))"
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT project_id, stream, hold_reason FROM convergence_work
		 WHERE state = $1 AND `+match+`
		   AND (project_id, stream, hold_reason) > ($4, $5, $6)
		 GROUP BY project_id, stream, hold_reason
		 ORDER BY project_id, stream, hold_reason
		 LIMIT $2`,
		WorkHeld, limit, s.listArg(reasons), after.ProjectID, after.Stream, after.Reason)
	if err != nil {
		return nil, fmt.Errorf("held streams after: %w", err)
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

// WorkspaceHeldStreams returns every stream of the workspace's projects with
// work held for one of the reasons, in the order HeldStreams uses. The
// workspace is filtered in the query and nothing is cut off, so a release
// for one workspace reaches all of its streams however many other
// workspaces hold.
func (s *ConvergenceRunStore) WorkspaceHeldStreams(ctx context.Context, workspaceID string, reasons []string) ([]HeldStream, error) {
	if workspaceID == "" || len(reasons) == 0 {
		return nil, nil
	}
	match := "w.hold_reason = ANY($3)"
	if !s.pg {
		match = "w.hold_reason IN (SELECT value FROM json_each($3))"
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT w.project_id, w.stream, w.hold_reason
		 FROM convergence_work w JOIN projects p ON p.id = w.project_id
		 WHERE w.state = $1 AND p.workspace_id = $2 AND `+match+`
		 GROUP BY w.project_id, w.stream, w.hold_reason
		 ORDER BY CASE WHEN w.stream = 'main' THEN 0 ELSE 1 END, MAX(w.marked_at) DESC, w.project_id, w.stream`,
		WorkHeld, workspaceID, s.listArg(reasons))
	if err != nil {
		return nil, fmt.Errorf("workspace held streams: %w", err)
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

// StoppedWork is work of a stream that no run takes up by itself: held for
// Reason, or left to a person when Reason is empty.
type StoppedWork struct {
	ProjectID string
	Stream    string
	Reason    string
	// Rows are its first items, each in every language it waits in. A row for a
	// whole stream has no item.
	Rows [][2]string
	// Items is how many items it is in all.
	Items int
}

// StoppedWork returns what is held or left to a person in the projects, by
// project, stream and reason, with the rows of the first per items of each.
func (s *ConvergenceRunStore) StoppedWork(ctx context.Context, projectIDs []string, per int) ([]StoppedWork, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	match := "project_id = ANY($1)"
	if !s.pg {
		match = "project_id IN (SELECT value FROM json_each($1))"
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT project_id, stream, hold_reason, item, locale, place + from_last - 1 FROM (
			SELECT project_id, stream, hold_reason, item, locale,
				DENSE_RANK() OVER (PARTITION BY project_id, stream, state, hold_reason ORDER BY item) AS place,
				DENSE_RANK() OVER (PARTITION BY project_id, stream, state, hold_reason ORDER BY item DESC) AS from_last
			FROM convergence_work WHERE state IN ($2, $3) AND `+match+`
		 ) w WHERE place <= $4
		 ORDER BY project_id, CASE WHEN stream = 'main' THEN 0 ELSE 1 END, stream, hold_reason, item, locale`,
		s.listArg(projectIDs), WorkHeld, WorkNeedsPerson, max(per, 1))
	if err != nil {
		return nil, fmt.Errorf("stopped work: %w", err)
	}
	defer rows.Close()
	var out []StoppedWork
	for rows.Next() {
		var w StoppedWork
		var row [2]string
		if err := rows.Scan(&w.ProjectID, &w.Stream, &w.Reason, &row[0], &row[1], &w.Items); err != nil {
			return nil, fmt.Errorf("stopped work: %w", err)
		}
		if n := len(out); n == 0 || out[n-1].ProjectID != w.ProjectID || out[n-1].Stream != w.Stream || out[n-1].Reason != w.Reason {
			out = append(out, w)
		}
		last := &out[len(out)-1]
		last.Rows = append(last.Rows, row)
	}
	return out, rows.Err()
}

// StreamHoldReason returns the reason the project's stream holds work for,
// or "" when it holds none. Of several reasons it returns the one held
// longest. A project that starts no run by itself holds no first import.
func (s *ConvergenceRunStore) StreamHoldReason(ctx context.Context, projectID, stream string) (string, error) {
	var reason string
	err := s.db.QueryRowContext(ctx, `SELECT hold_reason FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND state = $3 AND NOT (hold_reason = $4 AND `+manualProject+`)
		 ORDER BY updated_at, item, locale LIMIT 1`,
		projectID, RunStream(stream), WorkHeld, FirstImportHold).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("stream hold reason: %w", err)
	}
	return reason, nil
}

// ReleaseHeld moves the stream's rows held for one of the reasons back to
// needs_work, unread, so the next run of the stream derives them. It returns
// how many rows this call moved: of several servers releasing the same
// stream, one moves them.
func (s *ConvergenceRunStore) ReleaseHeld(ctx context.Context, projectID, stream string, reasons ...string) (int, error) {
	return s.releaseHeld(ctx, s.db, projectID, stream, reasons)
}

func (s *ConvergenceRunStore) releaseHeld(ctx context.Context, db Execer, projectID, stream string, reasons []string) (int, error) {
	if len(reasons) == 0 {
		return 0, nil
	}
	query := `UPDATE convergence_work SET state = $3, hold_reason = '', read_generation = 0, updated_at = $4
		 WHERE project_id = $1 AND stream = $2 AND state = $5 AND hold_reason = ANY($6)`
	if !s.pg {
		query = `UPDATE convergence_work SET state = $3, hold_reason = '', read_generation = 0, updated_at = $4
		 WHERE project_id = $1 AND stream = $2 AND state = $5 AND hold_reason IN (SELECT value FROM json_each($6))`
	}
	res, err := db.ExecContext(ctx, query,
		projectID, RunStream(stream), WorkNeedsWork, workStamp(), WorkHeld, s.listArg(reasons))
	if err != nil {
		return 0, fmt.Errorf("release held work: %w", err)
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// ReleaseHeldAndOpenRun commits the release and its run together. Otherwise
// a reconciler can see the unread work first and start a run of its own.
// It returns the number of released rows and whether it opened run. An
// existing run keeps its trigger and picks up the work on its next read.
func (s *ConvergenceRunStore) ReleaseHeldAndOpenRun(ctx context.Context, run *ConvergenceRun, reason string) (int, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()
	n, err := s.releaseHeld(ctx, tx, run.ProjectID, run.Stream, []string{reason})
	if err != nil || n == 0 {
		return 0, false, err
	}
	view := *run
	view.State = ConvergenceRunRunning
	opened, err := insertConvergenceRun(ctx, tx, &view, true)
	if err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	if opened {
		*run = view
	}
	return n, opened, nil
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

// listArg binds values as one parameter: an array on PostgreSQL, which a
// query matches with `= ANY($n)`, and a JSON array on SQLite, which a query
// matches with `IN (SELECT value FROM json_each($n))`.
func (s *ConvergenceRunStore) listArg(values []string) any {
	if s.pg {
		return values
	}
	if values == nil {
		values = []string{}
	}
	b, _ := json.Marshal(values)
	return string(b)
}

// workStamp is the time a row of the needs-work set is marked or changed, in
// the fixed-width layout, so that ordering by the text orders by time.
func workStamp() string { return stampText(time.Now()) }
