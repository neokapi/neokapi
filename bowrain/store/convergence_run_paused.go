package store

import (
	"context"
	"fmt"
	"time"
)

// Paused runs: a run the platform's AI outage stopped waits in
// ConvergenceRunPaused, with its finished_at set to the moment it paused. When
// the outage ends a server resumes it, or marks it superseded when a newer
// run for its project and stream has started since. Both transitions are
// conditional on the row still being paused, so of several servers that try
// the same transition, one makes it.

// ListPausedRuns returns the paused runs, at most limit (<= 0 means 200), in
// no particular order.
func (s *ConvergenceRunStore) ListPausedRuns(ctx context.Context, limit int) ([]*ConvergenceRun, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, stream, trigger, state, passes, standing, failing_checks, error, stall_reason, current_stage, current_locale, last_activity, blocked_on_source, created_at, finished_at
		 FROM convergence_runs WHERE state = $1 LIMIT $2`, ConvergenceRunPaused, limit)
	if err != nil {
		return nil, fmt.Errorf("list paused convergence runs: %w", err)
	}
	defer rows.Close()
	var out []*ConvergenceRun
	for rows.Next() {
		r, err := scanConvergenceRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ResumePausedRun moves a paused run back to running, owned by owner, and
// reports whether this call moved it. It returns ErrActiveRunExists when
// another run of the project's stream is running, which the one-run guard
// allows to hold only one at a time.
func (s *ConvergenceRunStore) ResumePausedRun(ctx context.Context, runID, owner string, at time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE convergence_runs
		 SET state = $1, owner = $2, heartbeat_at = $3, error = '', stall_reason = '',
		     current_stage = '', current_locale = '', finished_at = ''
		 WHERE id = $4 AND state = $5`,
		ConvergenceRunRunning, owner, heartbeatText(at), runID, ConvergenceRunPaused)
	if err != nil {
		var projectID, stream string
		if qerr := s.db.QueryRowContext(ctx,
			`SELECT project_id, stream FROM convergence_runs WHERE id = $1`, runID).Scan(&projectID, &stream); qerr == nil {
			if active, aerr := s.ActiveRun(ctx, projectID, stream); aerr == nil && active != nil {
				return false, ErrActiveRunExists
			}
		}
		return false, fmt.Errorf("resume paused convergence run: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// EndPausedRun ends a paused run in state (superseded or canceled) with the
// given reason, and reports whether this call ended it.
func (s *ConvergenceRunStore) EndPausedRun(ctx context.Context, runID, state, reason string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE convergence_runs SET state = $1, error = $2, finished_at = $3
		 WHERE id = $4 AND state = $5`,
		state, reason, time.Now().UTC().Format(rfc3339Nano), runID, ConvergenceRunPaused)
	if err != nil {
		return false, fmt.Errorf("end paused convergence run: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}
