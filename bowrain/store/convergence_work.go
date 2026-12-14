package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// The needs-work set of server convergence (#4398): one row per stream, item
// and language that needs machine work. A change marks a row (MarkWork), a
// derive reads the stream's rows (ReadWork), and a view that ends deletes the
// rows its last derive found current, unless a mark changed them since
// (ClearWork). A row marked later stays, and the reconciler takes the stream
// again. A row still owed stays read, for the next view of the stream to
// derive. Generations are compared with each other only.

// Draft attempts, holds and rechecks. After MaxDraftAttempts drafts that left the item owing work
// (RecordDraftAttempt), a row is needs_person. A gate that refuses a draft
// holds the rows with its reason (HoldWork) until a release (ReleaseHeld).
//
// A check mark asks for a recheck alone. A recheck that passes deletes the row
// like any other current row; one that fails turns it into a draft mark of
// the failing item and language (MarkCheckFailed).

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
// of every row it covers, and returns a needs_person row to needs_work. Read
// writes the mark as read: it opens no view of its own, and the stream's next
// view derives it.
type WorkMark struct {
	Item   string
	Locale string
	Kind   string
	Source bool
	Read   bool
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
			 VALUES ($1, $2, $3, $4, $5, 1, CASE WHEN $9 THEN 1 ELSE 0 END, $6, $6)
			 ON CONFLICT (project_id, stream, item, locale) DO UPDATE SET
				generation = convergence_work.generation + 1,
				read_generation = CASE WHEN $9 AND convergence_work.read_generation = convergence_work.generation
					THEN convergence_work.generation + 1 ELSE convergence_work.read_generation END,
				kind = CASE WHEN convergence_work.kind = 'draft' THEN 'draft' ELSE excluded.kind END,
				state = CASE WHEN convergence_work.state = $7 THEN $8 ELSE convergence_work.state END,
				hold_reason = '',
				marked_at = excluded.marked_at,
				updated_at = excluded.updated_at`,
			projectID, stream, m.Item, m.Locale, kind, now, WorkHeld, WorkNeedsWork, m.Read); err != nil {
			return fmt.Errorf("mark work: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("mark work: %w", err)
	}
	return nil
}

// WorkRow is one row of the needs-work set as a view reads it. An empty Item
// is every item of the stream, and an empty Locale every target language.
type WorkRow struct {
	Item       string
	Locale     string
	Kind       string
	State      string
	Generation int64
}

// ReadWork records that a view is about to derive the project's stream, so
// every row marked so far is read by that derive. It returns the rows the
// derive answers for: the needs_work and needs_person rows, read before or
// now, at most limit of them. more reports that the stream has rows past
// limit. Held rows wait for their release and are not returned.
func (s *ConvergenceRunStore) ReadWork(ctx context.Context, projectID, stream string, limit int) (rows []WorkRow, more bool, err error) {
	stream = RunStream(stream)
	if _, err := s.db.ExecContext(ctx,
		`UPDATE convergence_work SET read_generation = generation
		 WHERE project_id = $1 AND stream = $2 AND generation > read_generation`,
		projectID, stream); err != nil {
		return nil, false, fmt.Errorf("read work: %w", err)
	}
	q, err := s.db.QueryContext(ctx,
		`SELECT item, locale, kind, state, generation FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND state IN ($3, $4)
		 ORDER BY item, locale LIMIT $5`,
		projectID, stream, WorkNeedsWork, WorkNeedsPerson, limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("read work: %w", err)
	}
	defer q.Close()
	for q.Next() {
		var r WorkRow
		if err := q.Scan(&r.Item, &r.Locale, &r.Kind, &r.State, &r.Generation); err != nil {
			return nil, false, fmt.Errorf("read work: %w", err)
		}
		rows = append(rows, r)
	}
	if err := q.Err(); err != nil {
		return nil, false, fmt.Errorf("read work: %w", err)
	}
	if len(rows) > limit {
		return rows[:limit], true, nil
	}
	return rows, false, nil
}

// ClearWork deletes each of the stream's rows a view found current, when no
// mark has changed it since the view read it (its generation is the one
// read). A row that counts drafts which left its item owing work, or that
// needs a person, stays: only a draft that answers the item, a source change
// or ResolveNeedsPerson ends it. It returns the rows it deleted.
func (s *ConvergenceRunStore) ClearWork(ctx context.Context, projectID, stream string, rows []WorkRow) ([]WorkRow, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	stream = RunStream(stream)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("clear work: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var cleared []WorkRow
	for _, r := range rows {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM convergence_work
			 WHERE project_id = $1 AND stream = $2 AND item = $3 AND locale = $4
			   AND generation = $5 AND attempts = 0 AND state = $6`,
			projectID, stream, r.Item, r.Locale, r.Generation, WorkNeedsWork)
		if err != nil {
			return nil, fmt.Errorf("clear work: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			cleared = append(cleared, r)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("clear work: %w", err)
	}
	return cleared, nil
}

// RecordOwedWork writes a read needs_work row for each item and language a
// view found owing work that has no row of its own, so the next view of the
// stream derives it. The rows are written as read: they start no view.
func (s *ConvergenceRunStore) RecordOwedWork(ctx context.Context, projectID, stream string, owed []WorkRow) error {
	if len(owed) == 0 {
		return nil
	}
	stream = RunStream(stream)
	now := workStamp()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record owed work: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, r := range owed {
		kind := r.Kind
		if kind != WorkCheck {
			kind = WorkDraft
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO convergence_work (project_id, stream, item, locale, kind, generation, read_generation, marked_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, 1, 1, $6, $6)
			 ON CONFLICT (project_id, stream, item, locale) DO NOTHING`,
			projectID, stream, r.Item, r.Locale, kind, now); err != nil {
			return fmt.Errorf("record owed work: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record owed work: %w", err)
	}
	return nil
}

// MarkCheckFailed records that a recheck of each item and language found
// targets failing the checks at their point: the row becomes a draft mark with
// check_failed set, so the item's draft job redrafts those targets. The row is
// written as read and keeps its generation, so the view that rechecked it
// drafts it, and clears it once a derive finds it current. A held row, or one
// that needs a person, is left as it is. It returns how many rows it marked.
func (s *ConvergenceRunStore) MarkCheckFailed(ctx context.Context, projectID, stream string, failed []WorkRow) (int, error) {
	if len(failed) == 0 {
		return 0, nil
	}
	stream = RunStream(stream)
	now := workStamp()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("mark check failed: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	marked := 0
	for _, r := range failed {
		if r.Item == "" || r.Locale == "" {
			continue
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO convergence_work (project_id, stream, item, locale, kind, check_failed, generation, read_generation, marked_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, TRUE, 1, 1, $6, $6)
			 ON CONFLICT (project_id, stream, item, locale) DO UPDATE SET
				kind = excluded.kind, check_failed = TRUE, updated_at = excluded.updated_at
			 WHERE convergence_work.state = $7 AND NOT convergence_work.check_failed`,
			projectID, stream, r.Item, r.Locale, WorkDraft, now, WorkNeedsWork)
		if err != nil {
			return 0, fmt.Errorf("mark check failed: %w", err)
		}
		n, _ := res.RowsAffected()
		marked += int(n)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("mark check failed: %w", err)
	}
	return marked, nil
}

// DraftScope is one item and language's row as a draft job reads it before it
// drafts: its state, and the source generation its attempts belong to.
type DraftScope struct {
	State            string
	SourceGeneration int64
	Attempts         int
	// CheckFailed says a recheck of the row failed (MarkCheckFailed): the
	// targets that fail the checks at their point are owed a draft.
	CheckFailed bool
}

// ReadDraftScope returns the row of the item and language on the project's
// stream. An item and language with no row of its own reads as needs_work at
// source generation 0.
func (s *ConvergenceRunStore) ReadDraftScope(ctx context.Context, projectID, stream, item, locale string) (DraftScope, error) {
	d := DraftScope{State: WorkNeedsWork}
	err := s.db.QueryRowContext(ctx,
		`SELECT state, source_generation, attempts, check_failed FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND item = $3 AND locale = $4`,
		projectID, RunStream(stream), item, locale).Scan(&d.State, &d.SourceGeneration, &d.Attempts, &d.CheckFailed)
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
