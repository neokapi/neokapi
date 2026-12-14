package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Stream leases of server convergence (#4398). One server at a time works a
// stream: it takes the lease (TakeStream), renews it while it works
// (RenewStream) and gives it up when done (ReleaseStream). A lease that is not
// renewed expires, and the next server to take the stream adopts the run view
// left open.
//
// A stream has work when its project converges on push and it has needs_work
// rows no derive has read, or when it has an open run view that no server
// drives (StreamsWithWork).

// StreamCandidate is a stream with work that no server holds.
type StreamCandidate struct {
	ProjectID string
	Stream    string
	// OpenView reports that the stream has a running run view to adopt.
	OpenView bool
}

// StreamsWithWork returns up to limit streams with work whose lease is free
// at now, in the order the reconciler takes them: main streams first, then
// streams with an open view, then the oldest mark. Marked work counts once it
// was marked before markedBefore, so the change that marked it can open its
// own view first.
func (s *ConvergenceRunStore) StreamsWithWork(ctx context.Context, now, markedBefore time.Time, limit int) ([]StreamCandidate, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT c.project_id, c.stream, MAX(c.open_view) FROM (
			SELECT w.project_id, w.stream, 0 AS open_view, w.marked_at AS since
			FROM convergence_work w JOIN projects p ON p.id = w.project_id
			WHERE w.generation > w.read_generation AND w.state = $1 AND p.converge_policy <> 'manual'
			  AND w.marked_at <= $5
			UNION ALL
			SELECT r.project_id, CASE WHEN r.stream = '' THEN 'main' ELSE r.stream END, 1, r.created_at
			FROM convergence_runs r
			WHERE r.state = $2
		 ) c
		 WHERE NOT EXISTS (SELECT 1 FROM convergence_streams l
		                   WHERE l.project_id = c.project_id AND l.stream = c.stream
		                     AND l.lease_owner <> '' AND l.lease_until >= $3)
		 GROUP BY c.project_id, c.stream
		 ORDER BY CASE WHEN c.stream = 'main' THEN 0 ELSE 1 END, MAX(c.open_view) DESC, MIN(c.since), c.project_id, c.stream
		 LIMIT $4`,
		WorkNeedsWork, ConvergenceRunRunning, stampText(now), limit, stampText(markedBefore))
	if err != nil {
		return nil, fmt.Errorf("streams with work: %w", err)
	}
	defer rows.Close()
	var out []StreamCandidate
	for rows.Next() {
		var c StreamCandidate
		var open int
		if err := rows.Scan(&c.ProjectID, &c.Stream, &open); err != nil {
			return nil, fmt.Errorf("streams with work: %w", err)
		}
		c.OpenView = open > 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// TakeStream gives owner the lease of the project's stream until until, when
// no other owner holds it at now. It reports whether owner holds the lease.
func (s *ConvergenceRunStore) TakeStream(ctx context.Context, projectID, stream, owner string, until, now time.Time) (bool, error) {
	if owner == "" {
		return false, errors.New("take stream: no owner")
	}
	stream = RunStream(stream)
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO convergence_streams (project_id, stream, lease_owner, lease_until, last_active_at)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (project_id, stream) DO UPDATE SET
			lease_owner = excluded.lease_owner,
			lease_until = excluded.lease_until,
			last_active_at = excluded.last_active_at
		 WHERE convergence_streams.lease_owner = '' OR convergence_streams.lease_owner = excluded.lease_owner
		    OR convergence_streams.lease_until < excluded.last_active_at`,
		projectID, stream, owner, stampText(until), stampText(now))
	if err != nil {
		return false, fmt.Errorf("take stream: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("take stream: %w", err)
	}
	return n == 1, nil
}

// RenewStream extends owner's lease of the stream to until. It reports false
// when owner no longer holds the lease.
func (s *ConvergenceRunStore) RenewStream(ctx context.Context, projectID, stream, owner string, until time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE convergence_streams SET lease_until = $4
		 WHERE project_id = $1 AND stream = $2 AND lease_owner = $3`,
		projectID, RunStream(stream), owner, stampText(until))
	if err != nil {
		return false, fmt.Errorf("renew stream: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("renew stream: %w", err)
	}
	return n == 1, nil
}

// ReleaseStream gives up owner's lease of the stream, so any server may take
// it at once.
func (s *ConvergenceRunStore) ReleaseStream(ctx context.Context, projectID, stream, owner string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE convergence_streams SET lease_owner = '', lease_until = '', last_active_at = $4
		 WHERE project_id = $1 AND stream = $2 AND lease_owner = $3`,
		projectID, RunStream(stream), owner, workStamp())
	if err != nil {
		return fmt.Errorf("release stream: %w", err)
	}
	return nil
}

// HasUnreadWork reports whether the stream has needs_work rows no derive has
// read.
func (s *ConvergenceRunStore) HasUnreadWork(ctx context.Context, projectID, stream string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND generation > read_generation AND state = $3 LIMIT 1`,
		projectID, RunStream(stream), WorkNeedsWork).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("unread work: %w", err)
	}
	return true, nil
}

// ViewRunning reports whether the run view is still running. A view canceled
// elsewhere reports false, and the server working it stops.
func (s *ConvergenceRunStore) ViewRunning(ctx context.Context, runID string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM convergence_runs WHERE id = $1 AND state = $2`,
		runID, ConvergenceRunRunning).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("run view running: %w", err)
	}
	return true, nil
}

// FullPassDue reports whether no view of the project's stream has derived the
// whole stream since before. A stream no server has worked has had no such
// view.
func (s *ConvergenceRunStore) FullPassDue(ctx context.Context, projectID, stream string, before time.Time) (bool, error) {
	var at string
	err := s.db.QueryRowContext(ctx,
		`SELECT full_pass_at FROM convergence_streams WHERE project_id = $1 AND stream = $2`,
		projectID, RunStream(stream)).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("full pass due: %w", err)
	}
	return at < stampText(before), nil
}

// RecordFullPass records that a view derived the whole of the project's
// stream at at.
func (s *ConvergenceRunStore) RecordFullPass(ctx context.Context, projectID, stream string, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO convergence_streams (project_id, stream, full_pass_at) VALUES ($1, $2, $3)
		 ON CONFLICT (project_id, stream) DO UPDATE SET full_pass_at = excluded.full_pass_at`,
		projectID, RunStream(stream), stampText(at))
	if err != nil {
		return fmt.Errorf("record full pass: %w", err)
	}
	return nil
}
