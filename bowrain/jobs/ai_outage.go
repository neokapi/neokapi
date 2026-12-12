package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
)

// The platform's AI outage: the state the platform is in while its AI service
// refuses work for a reason that is the platform's own (an exhausted account
// quota or spend limit, rate limiting past the retries, server errors, refused
// credentials). See resilience.FailurePlatformAI.
//
// The state is one row of ai_outage, and every transition is a conditional
// UPDATE on it, so it holds across any number of server and worker processes:
//
//   - Enter opens the outage. Many jobs and runs meet the same failure; the
//     first write opens it and the rest only refresh the error it records.
//   - ClaimAlert hands the one operator alert to one process.
//   - ClaimProbe hands each recovery probe to one process, and backs the next
//     one off.
//   - Recover closes the outage, once.
//   - ClaimResume paces the resumption of paused runs across the platform.

// AIOutage is the outage as a transition read it.
type AIOutage struct {
	StartedAt  time.Time
	LastError  string
	PausedRuns int
	Probes     int
}

// AIOutageStore holds the platform's AI outage state in PostgreSQL. The table
// is created by the job migrations (JobMigrations version 16), so a process
// that has opened the job store can open this one.
type AIOutageStore struct {
	db *storage.PgDB
}

// NewAIOutageStore opens the outage state over a database the job migrations
// have run on.
func NewAIOutageStore(db *storage.PgDB) *AIOutageStore {
	return &AIOutageStore{db: db}
}

// Enter opens an outage with rawErr as its cause, and reports whether this
// call opened it. During an open outage it records rawErr as the latest cause
// and reports false.
func (s *AIOutageStore) Enter(ctx context.Context, rawErr string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE ai_outage
		 SET started_at = NOW(), last_error = $1, paused_runs = 0, alerted_at = NULL,
		     probes = 0, next_probe_at = NOW()
		 WHERE id = 1 AND started_at IS NULL`, rawErr)
	if err != nil {
		return false, fmt.Errorf("enter AI outage: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return true, nil
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE ai_outage SET last_error = $1 WHERE id = 1 AND started_at IS NOT NULL`, rawErr); err != nil {
		return false, fmt.Errorf("record AI outage cause: %w", err)
	}
	return false, nil
}

// Open reports whether an outage is open.
func (s *AIOutageStore) Open(ctx context.Context) (bool, error) {
	var open bool
	err := s.db.QueryRowContext(ctx,
		`SELECT started_at IS NOT NULL FROM ai_outage WHERE id = 1`).Scan(&open)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read AI outage: %w", err)
	}
	return open, nil
}

// AddPausedRun counts one more run the open outage paused.
func (s *AIOutageStore) AddPausedRun(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE ai_outage SET paused_runs = paused_runs + 1 WHERE id = 1 AND started_at IS NOT NULL`); err != nil {
		return fmt.Errorf("count paused run: %w", err)
	}
	return nil
}

// ClaimAlert claims the operator alert for the open outage once it has been
// open for at least after, so the alert can say how many runs it paused
// meanwhile. It returns the outage and true for exactly one caller per outage.
func (s *AIOutageStore) ClaimAlert(ctx context.Context, after time.Duration) (AIOutage, bool, error) {
	var o AIOutage
	err := s.db.QueryRowContext(ctx,
		`UPDATE ai_outage SET alerted_at = NOW()
		 WHERE id = 1 AND started_at IS NOT NULL AND alerted_at IS NULL
		   AND started_at <= NOW() - make_interval(secs => $1)
		 RETURNING started_at, last_error, paused_runs, probes`, after.Seconds()).
		Scan(&o.StartedAt, &o.LastError, &o.PausedRuns, &o.Probes)
	if errors.Is(err, sql.ErrNoRows) {
		return AIOutage{}, false, nil
	}
	if err != nil {
		return AIOutage{}, false, fmt.Errorf("claim AI outage alert: %w", err)
	}
	return o, true, nil
}

// ClaimProbe claims the next recovery probe of the open outage when one is
// due, and sets the one after it: base doubled for each probe already made,
// up to ceiling. It returns true for exactly one caller per due probe.
func (s *AIOutageStore) ClaimProbe(ctx context.Context, base, ceiling time.Duration) (AIOutage, bool, error) {
	var o AIOutage
	err := s.db.QueryRowContext(ctx,
		`UPDATE ai_outage
		 SET probes = probes + 1,
		     next_probe_at = NOW() + make_interval(secs => LEAST($1 * power(2, LEAST(probes, 30)), $2))
		 WHERE id = 1 AND started_at IS NOT NULL AND next_probe_at <= NOW()
		 RETURNING started_at, last_error, paused_runs, probes`, base.Seconds(), ceiling.Seconds()).
		Scan(&o.StartedAt, &o.LastError, &o.PausedRuns, &o.Probes)
	if errors.Is(err, sql.ErrNoRows) {
		return AIOutage{}, false, nil
	}
	if err != nil {
		return AIOutage{}, false, fmt.Errorf("claim AI outage probe: %w", err)
	}
	return o, true, nil
}

// Recover closes the open outage and returns it as it stood. It returns true
// for exactly one caller per outage.
func (s *AIOutageStore) Recover(ctx context.Context) (AIOutage, bool, error) {
	var o AIOutage
	err := s.db.QueryRowContext(ctx,
		`UPDATE ai_outage AS o
		 SET started_at = NULL, alerted_at = NULL, next_resume_at = NOW()
		 FROM (SELECT started_at, last_error, paused_runs, probes FROM ai_outage WHERE id = 1 FOR UPDATE) AS prev
		 WHERE o.id = 1 AND o.started_at IS NOT NULL
		 RETURNING prev.started_at, prev.last_error, prev.paused_runs, prev.probes`).
		Scan(&o.StartedAt, &o.LastError, &o.PausedRuns, &o.Probes)
	if errors.Is(err, sql.ErrNoRows) {
		return AIOutage{}, false, nil
	}
	if err != nil {
		return AIOutage{}, false, fmt.Errorf("recover from AI outage: %w", err)
	}
	return o, true, nil
}

// ClaimResume claims the next slot to resume a paused run while no outage is
// open, and holds the following one for interval. Every process asks, and
// one gets each slot, so runs resume at one per interval across the platform
// rather than one per interval per process.
func (s *AIOutageStore) ClaimResume(ctx context.Context, interval time.Duration) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE ai_outage SET next_resume_at = NOW() + make_interval(secs => $1)
		 WHERE id = 1 AND started_at IS NULL AND next_resume_at <= NOW()`, interval.Seconds())
	if err != nil {
		return false, fmt.Errorf("claim AI outage resume: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}
