package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// The needs-work set of server convergence (#4398): one row per stream, item
// and language that needs machine work. A change marks a row (MarkWork), each
// derive of a run reads the stream's rows (ReadWork), and a run that ends
// deletes the rows it read and that no mark has changed since (ClearReadWork).
// A row marked after the last derive stays, and the stream gets a follow-up
// run (StreamsWithUnreadWork).
//
// A run failed because no process drives it (FailExpiredRuns, FailOwnedRuns)
// releases its reads (releaseWorkReads), so a follow-up derives them.
// Generations are compared with each other only, so no clock is involved.

// Work kinds. A draft mark wins over a check mark on the same row.
const (
	// WorkDraft is work a draft may answer: the source changed, a language
	// was added, or a target was turned down.
	WorkDraft = "draft"
	// WorkCheck is work a recheck answers: the context changed, or a review
	// decided.
	WorkCheck = "check"
)

// WorkMark marks one row of the needs-work set. An empty Item is every item
// of the stream, and an empty Locale every target language of the project.
type WorkMark struct {
	Item   string
	Locale string
	Kind   string
}

// MarkWork marks each row as needing work on the project's stream, in one
// transaction. Marking a row again bumps its generation, so a run that read
// the row before the mark does not clear it.
func (s *ConvergenceRunStore) MarkWork(ctx context.Context, projectID, stream string, marks []WorkMark) error {
	if len(marks) == 0 {
		return nil
	}
	stream = RunStream(stream)
	now := time.Now().UTC().Format(rfc3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("mark work: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, m := range marks {
		kind := m.Kind
		if kind != WorkCheck {
			kind = WorkDraft
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO convergence_work (project_id, stream, item, locale, kind, generation, read_generation, marked_at)
			 VALUES ($1, $2, $3, $4, $5, 1, 0, $6)
			 ON CONFLICT (project_id, stream, item, locale) DO UPDATE SET
				generation = convergence_work.generation + 1,
				kind = CASE WHEN convergence_work.kind = 'draft' THEN 'draft' ELSE excluded.kind END,
				marked_at = excluded.marked_at`,
			projectID, stream, m.Item, m.Locale, kind, now); err != nil {
			return fmt.Errorf("mark work: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("mark work: %w", err)
	}
	return nil
}

// ReadWork records that a run is about to derive the project's stream, so
// every row marked so far is read by that derive.
func (s *ConvergenceRunStore) ReadWork(ctx context.Context, projectID, stream string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE convergence_work SET read_generation = generation
		 WHERE project_id = $1 AND stream = $2 AND generation > read_generation`,
		projectID, RunStream(stream))
	if err != nil {
		return fmt.Errorf("read work: %w", err)
	}
	return nil
}

// ClearReadWork deletes the stream's rows a run read and that no mark has
// changed since. A run calls it when it ends.
func (s *ConvergenceRunStore) ClearReadWork(ctx context.Context, projectID, stream string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND generation = read_generation`,
		projectID, RunStream(stream))
	if err != nil {
		return fmt.Errorf("clear read work: %w", err)
	}
	return nil
}

// releaseWorkReads counts every row of each failed run's stream as unread.
// The run read them and died before it finished, and the read mark cannot
// tell how far it got, so the follow-up derives the stream again. A derive
// reads coverage from the block store, so what the failed run finished counts
// as done, and the worker skips the jobs a run queued once it has ended.
func releaseWorkReads(ctx context.Context, tx *sql.Tx, failed []*ConvergenceRun) error {
	released := map[[2]string]bool{}
	for _, run := range failed {
		key := [2]string{run.ProjectID, RunStream(run.Stream)}
		if released[key] {
			continue
		}
		released[key] = true
		if _, err := tx.ExecContext(ctx,
			`UPDATE convergence_work SET read_generation = 0 WHERE project_id = $1 AND stream = $2`,
			key[0], key[1]); err != nil {
			return fmt.Errorf("release work read by run %s: %w", run.ID, err)
		}
	}
	return nil
}

// ProjectsAwaitingAFollowUp returns the projects with a stream that has
// unread work and no running run: the stream's last run ended in a way that
// started no follow-up, such as the server stopping while it ran.
func (s *ConvergenceRunStore) ProjectsAwaitingAFollowUp(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT w.project_id FROM convergence_work w
		 WHERE w.generation > w.read_generation
		   AND NOT EXISTS (SELECT 1 FROM convergence_runs r
		                   WHERE r.project_id = w.project_id AND r.stream = w.stream AND r.state = $1)
		 ORDER BY w.project_id LIMIT 1000`,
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

// StreamsWithUnreadWork returns the project's streams with a row no derive
// has read, main first. A project has a handful of streams at most.
func (s *ConvergenceRunStore) StreamsWithUnreadWork(ctx context.Context, projectID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT stream FROM convergence_work WHERE project_id = $1 AND generation > read_generation
		 GROUP BY stream
		 ORDER BY CASE WHEN stream = 'main' THEN 0 ELSE 1 END, stream LIMIT 100`,
		projectID)
	if err != nil {
		return nil, fmt.Errorf("streams with unread work: %w", err)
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
