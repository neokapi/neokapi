package store

import (
	"context"
	"database/sql"
	"fmt"
)

// Pushes a run has derived from. A push to an on-push project records itself
// (RecordPush) before it starts a run. When a run of the project is already
// running, the push joins it and starts nothing, so the run must see what the
// push brought. Each derive of a run first marks the pushes recorded so far as
// derived (MarkPushesDerived): a push records itself only after its content
// has landed, so the derive that follows reads that content. When a run has
// ended, a stream whose pushes are ahead of what was derived received a push
// that no run read (StreamsWithUnderivedPushes), and a follow-up run starts
// for it.
//
// A run failed because no process drives it any more (FailExpiredRuns,
// FailOwnedRuns) died between reading pushes and finishing what it derived
// from them. Its stream's pushes count as unread again (releasePushReads), so
// a follow-up run derives them.
//
// The counters are compared with each other only, so no clock is involved.

// RecordPush counts one completed push to the project's stream.
func (s *ConvergenceRunStore) RecordPush(ctx context.Context, projectID, stream string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO convergence_pushes (project_id, stream, pushed, derived) VALUES ($1, $2, 1, 0)
		 ON CONFLICT (project_id, stream) DO UPDATE SET pushed = convergence_pushes.pushed + 1`,
		projectID, stream)
	if err != nil {
		return fmt.Errorf("record push: %w", err)
	}
	return nil
}

// MarkPushesDerived records that a run is about to derive the project's
// stream, so every push recorded so far is read by that derive.
func (s *ConvergenceRunStore) MarkPushesDerived(ctx context.Context, projectID, stream string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE convergence_pushes SET derived = pushed WHERE project_id = $1 AND stream = $2`,
		projectID, stream)
	if err != nil {
		return fmt.Errorf("mark pushes derived: %w", err)
	}
	return nil
}

// releasePushReads counts every push to each failed run's stream as unread.
// The run read them and died before it finished deriving, and the derived mark
// cannot tell how far it got, so the follow-up derives the stream again. That
// is safe to repeat: a derive reads coverage from the block store, so what
// the failed run finished counts as done and only the rest is produced, and
// the jobs the failed run queued are skipped by the worker once it has ended.
//
// A failed run that had read nothing gets the same follow-up. Its own work
// was not done either, and that run finds what is still pending.
func releasePushReads(ctx context.Context, tx *sql.Tx, failed []*ConvergenceRun) error {
	released := map[[2]string]bool{}
	for _, run := range failed {
		stream := run.Stream
		if stream == "" {
			stream = "main" // pre-stream rows; a push records the normalized stream
		}
		key := [2]string{run.ProjectID, stream}
		if released[key] {
			continue
		}
		released[key] = true
		if _, err := tx.ExecContext(ctx,
			`UPDATE convergence_pushes SET derived = 0 WHERE project_id = $1 AND stream = $2`,
			run.ProjectID, stream); err != nil {
			return fmt.Errorf("release pushes read by run %s: %w", run.ID, err)
		}
	}
	return nil
}

// ProjectsAwaitingAFollowUp returns the projects with a stream whose pushes no
// run has derived and no running run: their last run ended in a way that
// started no follow-up, such as the server stopping while it ran.
func (s *ConvergenceRunStore) ProjectsAwaitingAFollowUp(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT p.project_id FROM convergence_pushes p
		 WHERE p.pushed > p.derived
		   AND NOT EXISTS (SELECT 1 FROM convergence_runs r WHERE r.project_id = p.project_id AND r.state = $1)
		 ORDER BY p.project_id LIMIT 1000`,
		ConvergenceRunRunning)
	if err != nil {
		return nil, fmt.Errorf("projects awaiting a follow-up run: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var projectID string
		if err := rows.Scan(&projectID); err != nil {
			return nil, err
		}
		out = append(out, projectID)
	}
	return out, rows.Err()
}

// StreamsWithUnderivedPushes returns the project's streams that received a
// push after the last derive of any run on them. A project has a handful of
// streams at most.
func (s *ConvergenceRunStore) StreamsWithUnderivedPushes(ctx context.Context, projectID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT stream FROM convergence_pushes WHERE project_id = $1 AND pushed > derived ORDER BY stream LIMIT 100`,
		projectID)
	if err != nil {
		return nil, fmt.Errorf("streams with underived pushes: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var stream string
		if err := rows.Scan(&stream); err != nil {
			return nil, err
		}
		out = append(out, stream)
	}
	return out, rows.Err()
}
