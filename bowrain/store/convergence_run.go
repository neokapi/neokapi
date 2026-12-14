package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
)

// Convergence-run lifecycle states (strategy 2026-07-kapi-up doc 03). The
// terminal states ARE the core/convergence wire values. A run row and the
// stream's done event report the same string, so they are defined once.
const (
	ConvergenceRunRunning   = "running" // no wire equivalent: a run is only "running" server-side
	ConvergenceRunConverged = convergence.RunConverged
	ConvergenceRunParked    = convergence.RunParked
	ConvergenceRunCanceled  = convergence.RunCanceled
	ConvergenceRunFailed    = convergence.RunFailed

	// ConvergenceRunPaused is a run the platform's AI outage stopped. It
	// holds no stream's one-run guard, and it resumes on its own when the
	// outage ends (ResumePausedRun). No wire equivalent: like running, it is
	// a server-side state between a start and an end.
	ConvergenceRunPaused = "paused"
	// ConvergenceRunSuperseded is a paused run a newer run for its project
	// and stream replaced while it waited, so it never resumed. Terminal.
	ConvergenceRunSuperseded = "superseded"
)

// ConvergenceRun is one server-side goal-seeking reconciliation of a project
// toward its ship gates: the venue-neutral core/convergence.Loop driven with
// server-backed IO. Standing is the per-locale rollup derived from the run's
// convergence.Event stream; every emitted event is persisted separately for
// SSE replay (ConvergenceRunEvents).
type ConvergenceRun struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	// Stream scopes the run's derivation and produce: pending-work reads and
	// translation jobs address this stream's targets. Empty means "main", so
	// pre-stream rows and stream-naive starters keep today's behavior.
	Stream        string                      `json:"stream,omitempty"`
	Trigger       string                      `json:"trigger"` // cli | push | manual
	State         string                      `json:"state"`
	Passes        int                         `json:"passes"`
	Standing      []ConvergenceLocaleStanding `json:"standing,omitempty"`
	FailingChecks int                         `json:"failing_checks"`
	// Error carries a terminal failure reason (state=failed/canceled), e.g.
	// "interrupted by server restart" or the loop's error. Empty otherwise.
	Error string `json:"error,omitempty"`

	// StallReason is the machine-readable cause a run did not converge:
	// needs_credits | needs_ai_key | rate_limited | no_progress |
	// checks_failing (core/convergence.Stall*). It labels a parked/failed run
	// so the UI and analytics distinguish "out of credits" from "pending
	// review" instead of reading a silent parked spinner (theme C). Empty on a
	// converged run.
	StallReason convergence.StallReason `json:"stall_reason,omitempty"`
	// CurrentStage/CurrentLocale are the run's live loop position
	// (sync|derive|recycle|ai_translate|checks|materialize + the locale being
	// produced), updated as the run progresses (theme D).
	CurrentStage  string `json:"current_stage,omitempty"`
	CurrentLocale string `json:"current_locale,omitempty"`
	// LastActivity is a heartbeat: the most recent time the run made observable
	// progress (an emitted event, or a polled job's updated_at). A frozen
	// LastActivity while jobs are still awaited is the signal that separates
	// "slow but alive" from "stalled" (theme D).
	LastActivity *time.Time `json:"last_activity,omitempty"`

	// BlockedOnSource is how many source blocks the source-first settle phase
	// held below the gate (settle-then-translate). The UI renders it as "N
	// segments need source review before translating"; a non-zero count with a
	// source_not_ready stall is the "settle your source first" hold (epic 019).
	BlockedOnSource int `json:"blocked_on_source,omitempty"`

	// Owner is the id of the server process that drives the run, and
	// HeartbeatAt the time it last renewed its claim (RenewOwnedRuns). A
	// process sweeps only running runs whose heartbeat has expired
	// (FailExpiredRuns), so it leaves another process's live runs alone.
	// Neither is part of the API: they name a process, not the run.
	Owner       string     `json:"-"`
	HeartbeatAt *time.Time `json:"-"`

	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// ConvergenceLocaleStanding is one locale's rollup within a run. It is the
// framework's standing type: the run row persists exactly what
// core/convergence.Standing folds out of the event stream.
type ConvergenceLocaleStanding = convergence.LocaleStanding

// ConvergenceRunStore persists convergence runs and their event streams. A
// single store serves both PostgreSQL and SQLite: SQLite-compatible `$N`
// placeholders and TEXT timestamps (RFC3339Nano UTC, chronological under
// ORDER BY) scan identically on both drivers.
type ConvergenceRunStore struct {
	db *sql.DB
}

// NewConvergenceRunStore builds a store over a shared *sql.DB (PostgreSQL or
// SQLite).
func NewConvergenceRunStore(db *sql.DB) *ConvergenceRunStore {
	return &ConvergenceRunStore{db: db}
}

const rfc3339Nano = time.RFC3339Nano

// heartbeatLayout is the fixed-width layout of heartbeat_at. RFC3339Nano drops
// trailing zeros, so two of its values can sort out of time order as text; a
// fixed width keeps the text order and the time order the same, which the
// sweep's comparison relies on.
const heartbeatLayout = "2006-01-02T15:04:05.000000000Z07:00"

// heartbeatText formats t for heartbeat_at, in UTC.
func heartbeatText(t time.Time) string { return t.UTC().Format(heartbeatLayout) }

// CreateRun inserts a new run, defaulting ID, CreatedAt, and State.
func (s *ConvergenceRunStore) CreateRun(ctx context.Context, run *ConvergenceRun) error {
	if run.ID == "" {
		run.ID = id.New()
	}
	if run.CreatedAt.IsZero() {
		run.CreatedAt = time.Now().UTC()
	}
	if run.State == "" {
		run.State = ConvergenceRunRunning
	}
	run.Stream = RunStream(run.Stream)
	// A run with an owner starts with a live heartbeat, so a sweep that runs
	// before the owner's first renewal leaves it alone.
	heartbeat := ""
	if run.Owner != "" {
		if run.HeartbeatAt == nil {
			at := run.CreatedAt
			run.HeartbeatAt = &at
		}
		heartbeat = heartbeatText(*run.HeartbeatAt)
	}
	standing, _ := json.Marshal(run.Standing)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO convergence_runs
			(id, project_id, stream, trigger, state, passes, standing, failing_checks, error,
			 stall_reason, current_stage, current_locale, last_activity, blocked_on_source, created_at, finished_at,
			 owner, heartbeat_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)`,
		run.ID, run.ProjectID, run.Stream, run.Trigger, run.State, run.Passes,
		string(standing), run.FailingChecks, run.Error,
		run.StallReason, run.CurrentStage, run.CurrentLocale, finishedText(run.LastActivity),
		run.BlockedOnSource,
		run.CreatedAt.UTC().Format(rfc3339Nano), finishedText(run.FinishedAt),
		run.Owner, heartbeat)
	if err != nil {
		return fmt.Errorf("create convergence run: %w", err)
	}
	return nil
}

// ErrActiveRunExists is returned by CreateRun when the one-running-run-per-
// stream unique constraint rejects a second concurrent run. Callers treat it
// as "join the existing run" rather than an error.
var ErrActiveRunExists = errors.New("a convergence run is already active for this stream")

// RunStream normalizes a run's stream: an empty stream is main.
func RunStream(stream string) string {
	if stream == "" {
		return "main"
	}
	return stream
}

// CreateRunGuarded inserts a run and maps the unique-constraint violation from
// the partial index (one running run per project and stream) to
// ErrActiveRunExists, so a racing starter can fall back to the in-flight run.
// The mapping is driver-agnostic: on any insert error it re-checks ActiveRun
// and, if one now exists, reports the conflict.
func (s *ConvergenceRunStore) CreateRunGuarded(ctx context.Context, run *ConvergenceRun) error {
	if err := s.CreateRun(ctx, run); err != nil {
		if active, aerr := s.ActiveRun(ctx, run.ProjectID, run.Stream); aerr == nil && active != nil {
			return ErrActiveRunExists
		}
		return err
	}
	return nil
}

// UpdateRun updates the mutable fields of a run (state, passes, standing,
// failing checks, finished_at).
//
// Only a running run is updated. A terminal state is final: once a cancel from
// another process or an expired-heartbeat sweep has ended a run, a later write
// from the loop that drove it changes nothing, so the row keeps the outcome
// recorded first. The loop learns of it on its next heartbeat
// (RenewOwnedRuns) and stops.
func (s *ConvergenceRunStore) UpdateRun(ctx context.Context, run *ConvergenceRun) error {
	standing, _ := json.Marshal(run.Standing)
	_, err := s.db.ExecContext(ctx,
		`UPDATE convergence_runs
			SET state=$1, passes=$2, standing=$3, failing_checks=$4, error=$5,
			    stall_reason=$6, current_stage=$7, current_locale=$8, last_activity=$9,
			    blocked_on_source=$10, finished_at=$11
			WHERE id=$12 AND state=$13`,
		run.State, run.Passes, string(standing), run.FailingChecks, run.Error,
		run.StallReason, run.CurrentStage, run.CurrentLocale, finishedText(run.LastActivity),
		run.BlockedOnSource, finishedText(run.FinishedAt), run.ID, ConvergenceRunRunning)
	if err != nil {
		return fmt.Errorf("update convergence run: %w", err)
	}
	return nil
}

// RenewOwnedRuns sets the heartbeat of every running run owner drives to at,
// and returns the ids of the runs owner still drives. A run the owner holds in
// memory but that is missing from the answer was ended elsewhere (canceled by
// another process, or swept after its heartbeat expired), and the owner stops
// its loop.
func (s *ConvergenceRunStore) RenewOwnedRuns(ctx context.Context, owner string, at time.Time) (map[string]bool, error) {
	if owner == "" {
		return nil, errors.New("renew convergence runs: no owner")
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE convergence_runs SET heartbeat_at=$1 WHERE owner=$2 AND state=$3`,
		heartbeatText(at), owner, ConvergenceRunRunning); err != nil {
		return nil, fmt.Errorf("renew convergence runs: %w", err)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM convergence_runs WHERE owner=$1 AND state=$2`, owner, ConvergenceRunRunning)
	if err != nil {
		return nil, fmt.Errorf("list owned convergence runs: %w", err)
	}
	defer rows.Close()
	live := map[string]bool{}
	for rows.Next() {
		var runID string
		if err := rows.Scan(&runID); err != nil {
			return nil, fmt.Errorf("list owned convergence runs: %w", err)
		}
		live[runID] = true
	}
	return live, rows.Err()
}

// FailExpiredRuns marks failed, with the given reason, every running run whose
// heartbeat is older than cutoff: the process that drove it stopped renewing
// it, so no loop drives it, and it would otherwise hold the one-run guard for
// its project forever. Returns the runs it swept, each with its id, project and
// stream. The pushes each swept run had read count as unread again
// (releasePushReads).
//
// A run with no heartbeat (written before runs had owners) is judged by its
// last_activity, and failing that by created_at. Every process sweeps on the
// same rule, so a run another process still renews is never touched. The
// heartbeat and the cutoff both come from server process clocks; the lease is
// long enough that clock skew between tasks does not matter.
func (s *ConvergenceRunStore) FailExpiredRuns(ctx context.Context, reason string, cutoff time.Time) ([]*ConvergenceRun, error) {
	swept, err := s.failRunsReleasingPushes(ctx, reason,
		`UPDATE convergence_runs SET state=$1, error=$2, finished_at=$3
		 WHERE state=$4
		   AND COALESCE(NULLIF(heartbeat_at, ''), NULLIF(last_activity, ''), created_at) < $5
		 RETURNING id, project_id, stream`,
		ConvergenceRunFailed, reason, time.Now().UTC().Format(rfc3339Nano), ConvergenceRunRunning,
		heartbeatText(cutoff))
	if err != nil {
		return nil, fmt.Errorf("sweep expired convergence runs: %w", err)
	}
	return swept, nil
}

// FailOwnedRuns marks failed, with the given reason, every running run owner
// drives, and returns them. A process calls it as it shuts down: its loops end
// with it, and failing their runs at once frees each stream's one-run guard
// without waiting for the heartbeat to expire. The pushes each failed run had
// read count as unread again (releasePushReads).
func (s *ConvergenceRunStore) FailOwnedRuns(ctx context.Context, owner, reason string) ([]*ConvergenceRun, error) {
	if owner == "" {
		return nil, nil
	}
	failed, err := s.failRunsReleasingPushes(ctx, reason,
		`UPDATE convergence_runs SET state=$1, error=$2, finished_at=$3 WHERE owner=$4 AND state=$5
		 RETURNING id, project_id, stream`,
		ConvergenceRunFailed, reason, time.Now().UTC().Format(rfc3339Nano), owner, ConvergenceRunRunning)
	if err != nil {
		return nil, fmt.Errorf("fail owned convergence runs: %w", err)
	}
	return failed, nil
}

// failRunsReleasingPushes runs failSQL, an UPDATE of convergence_runs that
// returns the id, project and stream of each run it fails, and releases the
// pushes those runs had read, in one transaction: a run is never failed with
// its reads still counted as derived.
func (s *ConvergenceRunStore) failRunsReleasingPushes(ctx context.Context, reason, failSQL string, args ...any) ([]*ConvergenceRun, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, failSQL, args...)
	if err != nil {
		return nil, err
	}
	var failed []*ConvergenceRun
	for rows.Next() {
		run := &ConvergenceRun{State: ConvergenceRunFailed, Error: reason}
		if err := rows.Scan(&run.ID, &run.ProjectID, &run.Stream); err != nil {
			_ = rows.Close()
			return nil, err
		}
		failed = append(failed, run)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := releasePushReads(ctx, tx, failed); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return failed, nil
}

// GetRun retrieves a run by ID.
func (s *ConvergenceRunStore) GetRun(ctx context.Context, runID string) (*ConvergenceRun, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, stream, trigger, state, passes, standing, failing_checks, error, stall_reason, current_stage, current_locale, last_activity, blocked_on_source, created_at, finished_at
		 FROM convergence_runs WHERE id = $1`, runID)
	return scanConvergenceRun(row)
}

// ListRuns returns a project's runs, newest first. limit <= 0 uses 20.
func (s *ConvergenceRunStore) ListRuns(ctx context.Context, projectID string, limit int) ([]*ConvergenceRun, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, stream, trigger, state, passes, standing, failing_checks, error, stall_reason, current_stage, current_locale, last_activity, blocked_on_source, created_at, finished_at
		 FROM convergence_runs WHERE project_id = $1 ORDER BY created_at DESC LIMIT $2`, projectID, limit)
	if err != nil {
		return nil, fmt.Errorf("list convergence runs: %w", err)
	}
	defer rows.Close()
	var result []*ConvergenceRun
	for rows.Next() {
		r, err := scanConvergenceRun(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

// LatestRunForProjects returns the single most recent run across the given
// projects, or (nil, nil) when none of them has ever run. It is the workspace
// home's loop-rollup read. One indexed query: the IN probe rides
// idx_convergence_runs_project (project_id, created_at DESC), so the scan is
// bounded by the given projects' run rows, never the whole table, and no
// per-project fan-out is needed.
func (s *ConvergenceRunStore) LatestRunForProjects(ctx context.Context, projectIDs []string) (*ConvergenceRun, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(projectIDs))
	args := make([]any, len(projectIDs))
	for i, id := range projectIDs {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = id
	}
	row := s.db.QueryRowContext(ctx, fmt.Sprintf(
		`SELECT id, project_id, stream, trigger, state, passes, standing, failing_checks, error, stall_reason, current_stage, current_locale, last_activity, blocked_on_source, created_at, finished_at
		 FROM convergence_runs WHERE project_id IN (%s) ORDER BY created_at DESC LIMIT 1`,
		strings.Join(placeholders, ", ")), args...)
	run, err := scanConvergenceRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return run, err
}

// HasRunBefore reports whether any run exists across the given projects that
// started at or before the cutoff, ignoring excludeRunID. It is the cold-start
// probe behind the `first_run` analytics marker: pass a workspace's project ids
// and a run's own id + created_at, and a false answer means that run is the
// workspace's FIRST convergence run ever.
//
// It is deliberately a bounded existence probe, not a COUNT: the IN + created_at
// predicate rides idx_convergence_runs_project (project_id, created_at DESC) and
// LIMIT 1 stops at the first hit, so no schema column is needed to know whether
// a workspace has ever run. Excluding the run's own id (rather than a strict
// created_at <) keeps the answer stable whether it is asked at run start or at
// terminal state, when later runs may already exist.
func (s *ConvergenceRunStore) HasRunBefore(ctx context.Context, projectIDs []string, at time.Time, excludeRunID string) (bool, error) {
	if len(projectIDs) == 0 {
		return false, nil
	}
	placeholders := make([]string, len(projectIDs))
	args := make([]any, 0, len(projectIDs)+2)
	for i, pid := range projectIDs {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args = append(args, pid)
	}
	args = append(args, at.UTC().Format(rfc3339Nano), excludeRunID)
	var one int
	err := s.db.QueryRowContext(ctx, fmt.Sprintf(
		`SELECT 1 FROM convergence_runs
		 WHERE project_id IN (%s) AND created_at <= $%d AND id <> $%d LIMIT 1`,
		strings.Join(placeholders, ", "), len(projectIDs)+1, len(projectIDs)+2), args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("probe earlier convergence run: %w", err)
	}
	return true, nil
}

// ActiveRun returns the running run of the project's stream, or (nil, nil)
// when none is in flight. It is the guard a start uses to avoid a second
// concurrent run on the stream. An empty stream means main.
func (s *ConvergenceRunStore) ActiveRun(ctx context.Context, projectID, stream string) (*ConvergenceRun, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, stream, trigger, state, passes, standing, failing_checks, error, stall_reason, current_stage, current_locale, last_activity, blocked_on_source, created_at, finished_at
		 FROM convergence_runs WHERE project_id = $1 AND stream = $2 AND state = $3 ORDER BY created_at DESC LIMIT 1`,
		projectID, RunStream(stream), ConvergenceRunRunning)
	run, err := scanConvergenceRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return run, err
}

// AppendEvent persists one convergence.Event payload at the next sequence
// number for the run and returns that sequence. The orchestrator's Emitter
// serializes emissions, so the read-then-insert of the next seq has a single
// writer per run.
func (s *ConvergenceRunStore) AppendEvent(ctx context.Context, runID string, payload []byte) (int, error) {
	var next int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), -1) + 1 FROM convergence_run_events WHERE run_id = $1`, runID).Scan(&next); err != nil {
		return 0, fmt.Errorf("next event seq: %w", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO convergence_run_events (run_id, seq, payload) VALUES ($1, $2, $3)`,
		runID, next, string(payload)); err != nil {
		return 0, fmt.Errorf("append convergence run event: %w", err)
	}
	return next, nil
}

// ListEvents returns a run's persisted event payloads at or after fromSeq, in
// order, the SSE replay source.
func (s *ConvergenceRunStore) ListEvents(ctx context.Context, runID string, fromSeq int) ([]int, [][]byte, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, payload FROM convergence_run_events WHERE run_id = $1 AND seq >= $2 ORDER BY seq`,
		runID, fromSeq)
	if err != nil {
		return nil, nil, fmt.Errorf("list convergence run events: %w", err)
	}
	defer rows.Close()
	var seqs []int
	var payloads [][]byte
	for rows.Next() {
		var seq int
		var payload string
		if err := rows.Scan(&seq, &payload); err != nil {
			return nil, nil, err
		}
		seqs = append(seqs, seq)
		payloads = append(payloads, []byte(payload))
	}
	return seqs, payloads, rows.Err()
}

// DeleteRunsOlderThan removes runs (and cascading events) created before the
// cutoff, returning how many runs were removed.
func (s *ConvergenceRunStore) DeleteRunsOlderThan(ctx context.Context, age time.Duration) (int64, error) {
	cutoff := time.Now().UTC().Add(-age).Format(rfc3339Nano)
	_, _ = s.db.ExecContext(ctx,
		`DELETE FROM convergence_run_events WHERE run_id IN
			(SELECT id FROM convergence_runs WHERE created_at < $1)`, cutoff)
	res, err := s.db.ExecContext(ctx, `DELETE FROM convergence_runs WHERE created_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("delete old convergence runs: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// finishedText renders an optional finish time for storage (” when unset).
func finishedText(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(rfc3339Nano)
}

func scanConvergenceRun(row scannable) (*ConvergenceRun, error) {
	var r ConvergenceRun
	var standing, createdStr string
	var finishedStr, activityStr sql.NullString
	if err := row.Scan(&r.ID, &r.ProjectID, &r.Stream, &r.Trigger, &r.State, &r.Passes,
		&standing, &r.FailingChecks, &r.Error,
		&r.StallReason, &r.CurrentStage, &r.CurrentLocale, &activityStr,
		&r.BlockedOnSource,
		&createdStr, &finishedStr); err != nil {
		return nil, err
	}
	if standing != "" && standing != "{}" {
		if err := json.Unmarshal([]byte(standing), &r.Standing); err != nil {
			return nil, fmt.Errorf("unmarshal run standing for %s: %w", r.ID, err)
		}
	}
	var err error
	if r.CreatedAt, err = storeutil.ParseStoredTime("created_at", createdStr); err != nil {
		return nil, fmt.Errorf("convergence run %s: %w", r.ID, err)
	}
	if r.FinishedAt, err = parseOptionalTime("finished_at", finishedStr); err != nil {
		return nil, fmt.Errorf("convergence run %s: %w", r.ID, err)
	}
	if r.LastActivity, err = parseOptionalTime("last_activity", activityStr); err != nil {
		return nil, fmt.Errorf("convergence run %s: %w", r.ID, err)
	}
	return &r, nil
}

// parseOptionalTime parses a nullable/empty RFC3339Nano timestamp column into
// an optional *time.Time in UTC (nil when absent), the store's shared
// representation for finished_at / last_activity.
func parseOptionalTime(column string, s sql.NullString) (*time.Time, error) {
	t, err := storeutil.ParseOptionalStoredTime(column, s)
	if err != nil || t == nil {
		return nil, err
	}
	tu := t.UTC()
	return &tu, nil
}
