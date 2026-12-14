package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
//
// A row of one item and language also counts the drafts that left the item
// owing work (RecordDraftAttempt). The count belongs to the source the item
// holds: a mark from a source change bumps the row's source generation and
// resets it. After MaxDraftAttempts such drafts the row is needs_person: runs
// leave the item and language to a person, and keep the row until the item
// no longer owes a draft (ResolveNeedsPerson) or its source changes.
//
// A gate that refuses a draft (the platform's AI outage, the workspace's
// credits or its monthly AI quota) holds the rows it refused, with its reason
// (HoldWork), and queues nothing. A held row starts no run. A release moves
// the stream's held rows back to needs_work, unread (ReleaseHeld), and a mark
// on a held row does the same for that row.

// Work kinds. A draft mark wins over a check mark on the same row.
const (
	// WorkDraft is work a draft may answer: the source changed, a language
	// was added, or a target was turned down.
	WorkDraft = "draft"
	// WorkCheck is work a recheck answers: the context changed, or a review
	// decided.
	WorkCheck = "check"
)

// Work states.
const (
	// WorkNeedsWork is a row a run drafts or checks.
	WorkNeedsWork = "needs_work"
	// WorkNeedsPerson is an item and language whose drafts kept leaving it
	// owing work: runs leave it to a person.
	WorkNeedsPerson = "needs_person"
	// WorkHeld is work a gate refused: it waits, with its hold_reason, until
	// a release.
	WorkHeld = "held"
)

// MaxDraftAttempts is how many drafts of an item and language may leave it
// owing work against one source before the row needs a person.
const MaxDraftAttempts = 3

// WorkMark marks one row of the needs-work set. An empty Item is every item
// of the stream, and an empty Locale every target language of the project.
// Source says the mark comes from a change to the source (a push, an
// accepted source proposal): it resets the draft attempts
// of every row it covers, and returns a needs_person row to needs_work.
type WorkMark struct {
	Item   string
	Locale string
	Kind   string
	Source bool
}

// MarkWork marks each row as needing work on the project's stream, in one
// transaction. Marking a row again bumps its generation, so a run that read
// the row before the mark does not clear it.
func (s *ConvergenceRunStore) MarkWork(ctx context.Context, projectID, stream string, marks []WorkMark) error {
	if len(marks) == 0 {
		return nil
	}
	stream = RunStream(stream)
	now := workStamp()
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
		if m.Source {
			if _, err := tx.ExecContext(ctx,
				`UPDATE convergence_work
				 SET source_generation = source_generation + 1, attempts = 0, state = $5, hold_reason = '', updated_at = $6
				 WHERE project_id = $1 AND stream = $2
				   AND ($3 = '' OR item = $3) AND ($4 = '' OR locale = $4)`,
				projectID, stream, m.Item, m.Locale, WorkNeedsWork, now); err != nil {
				return fmt.Errorf("mark work: reset draft attempts: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO convergence_work (project_id, stream, item, locale, kind, generation, read_generation, marked_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, 1, 0, $6, $6)
			 ON CONFLICT (project_id, stream, item, locale) DO UPDATE SET
				generation = convergence_work.generation + 1,
				kind = CASE WHEN convergence_work.kind = 'draft' THEN 'draft' ELSE excluded.kind END,
				state = CASE WHEN convergence_work.state = $7 THEN $8 ELSE convergence_work.state END,
				hold_reason = '',
				marked_at = excluded.marked_at,
				updated_at = excluded.updated_at`,
			projectID, stream, m.Item, m.Locale, kind, now, WorkHeld, WorkNeedsWork); err != nil {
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
// changed since. A run calls it when it ends. A row that counts drafts which
// left its item owing work, or that needs a person, stays: the next run reads
// its count, and only a draft that answers the item, a source change or
// ResolveNeedsPerson ends it.
func (s *ConvergenceRunStore) ClearReadWork(ctx context.Context, projectID, stream string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND generation = read_generation
		   AND attempts = 0 AND state = $3`,
		projectID, RunStream(stream), WorkNeedsWork)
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
// started no follow-up, such as the server stopping while it ran. Held work
// waits for its release.
func (s *ConvergenceRunStore) ProjectsAwaitingAFollowUp(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT w.project_id FROM convergence_work w
		 WHERE w.generation > w.read_generation AND w.state <> $2
		   AND NOT EXISTS (SELECT 1 FROM convergence_runs r
		                   WHERE r.project_id = w.project_id AND r.stream = w.stream AND r.state = $1)
		 ORDER BY w.project_id LIMIT 1000`,
		ConvergenceRunRunning, WorkHeld)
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
// has read, main first. A project has a handful of streams at most. Held work
// waits for its release.
func (s *ConvergenceRunStore) StreamsWithUnreadWork(ctx context.Context, projectID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT stream FROM convergence_work WHERE project_id = $1 AND generation > read_generation AND state <> $2
		 GROUP BY stream
		 ORDER BY CASE WHEN stream = 'main' THEN 0 ELSE 1 END, stream LIMIT 100`,
		projectID, WorkHeld)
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

// DraftScope is one item and language's row as a draft job reads it before it
// drafts: its state, and the source generation its attempts belong to.
type DraftScope struct {
	State            string
	SourceGeneration int64
	Attempts         int
}

// ReadDraftScope returns the row of the item and language on the project's
// stream. An item and language with no row of its own reads as needs_work at
// source generation 0.
func (s *ConvergenceRunStore) ReadDraftScope(ctx context.Context, projectID, stream, item, locale string) (DraftScope, error) {
	d := DraftScope{State: WorkNeedsWork}
	err := s.db.QueryRowContext(ctx,
		`SELECT state, source_generation, attempts FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND item = $3 AND locale = $4`,
		projectID, RunStream(stream), item, locale).Scan(&d.State, &d.SourceGeneration, &d.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return DraftScope{State: WorkNeedsWork}, nil
	}
	if err != nil {
		return DraftScope{}, fmt.Errorf("read draft scope: %w", err)
	}
	return d, nil
}

// RecordDraftAttempt records a draft of the item and language made against the
// source generation the job read (ReadDraftScope). A draft that left the item
// owing work counts one attempt, and the attempt that reaches MaxDraftAttempts
// moves the row to needs_person; a draft that answered the item resets the
// count. A source change since the job read the row has reset the count, so
// the draft is not counted against the new source. Returns the row's state
// afterwards, or "" when nothing was counted.
//
// The row is written as read (read_generation = generation): a draft is no
// mark, and starts no run.
func (s *ConvergenceRunStore) RecordDraftAttempt(ctx context.Context, projectID, stream, item, locale string, sourceGeneration int64, stillOwed bool) (string, error) {
	stream = RunStream(stream)
	now := workStamp()
	if !stillOwed {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE convergence_work SET attempts = 0, updated_at = $6
			 WHERE project_id = $1 AND stream = $2 AND item = $3 AND locale = $4
			   AND source_generation = $5 AND state = $7 AND attempts > 0`,
			projectID, stream, item, locale, sourceGeneration, now, WorkNeedsWork); err != nil {
			return "", fmt.Errorf("record draft attempt: %w", err)
		}
		return WorkNeedsWork, nil
	}
	var state string
	err := s.db.QueryRowContext(ctx,
		`INSERT INTO convergence_work (project_id, stream, item, locale, kind, generation, read_generation,
			marked_at, updated_at, state, attempts, source_generation)
		 VALUES ($1, $2, $3, $4, 'draft', 1, 1, $6, $6, CASE WHEN 1 >= $7 THEN $8 ELSE $9 END, 1, $5)
		 ON CONFLICT (project_id, stream, item, locale) DO UPDATE SET
			attempts = convergence_work.attempts + 1,
			state = CASE WHEN convergence_work.attempts + 1 >= $7 THEN $8 ELSE convergence_work.state END,
			updated_at = excluded.updated_at
		 WHERE convergence_work.source_generation = excluded.source_generation
		   AND convergence_work.state = $9
		 RETURNING state`,
		projectID, stream, item, locale, sourceGeneration, now, MaxDraftAttempts, WorkNeedsPerson, WorkNeedsWork).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		// The source changed since the job read the row, or the row needs a
		// person already: there is nothing to count.
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("record draft attempt: %w", err)
	}
	return state, nil
}

// NeedsPerson returns the items of the project's stream that need a person,
// by language.
func (s *ConvergenceRunStore) NeedsPerson(ctx context.Context, projectID, stream string) (map[string]map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT item, locale FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND state = $3 AND item <> '' AND locale <> ''
		 ORDER BY locale, item LIMIT 10000`,
		projectID, RunStream(stream), WorkNeedsPerson)
	if err != nil {
		return nil, fmt.Errorf("work that needs a person: %w", err)
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var item, locale string
		if err := rows.Scan(&item, &locale); err != nil {
			return nil, err
		}
		if out[locale] == nil {
			out[locale] = map[string]bool{}
		}
		out[locale][item] = true
	}
	return out, rows.Err()
}

// ResolveNeedsPerson deletes the needs_person row of the item and language: a
// person answered it, and it owes no draft any more.
func (s *ConvergenceRunStore) ResolveNeedsPerson(ctx context.Context, projectID, stream, item, locale string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND item = $3 AND locale = $4 AND state = $5`,
		projectID, RunStream(stream), item, locale, WorkNeedsPerson)
	if err != nil {
		return fmt.Errorf("resolve needs person: %w", err)
	}
	return nil
}
