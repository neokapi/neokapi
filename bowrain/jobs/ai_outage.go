package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
)

// The platform's AI outage: the state the platform is in while its AI account
// refuses work (an exhausted quota or spend limit, rate limiting past the
// retries, refused credentials). See resilience.FailurePlatformAI.
//
// The state is one row of ai_outage, and every transition is a conditional
// UPDATE on it, so it holds across any number of server and worker processes:
//
//   - Suspect records that a job met an account-level refusal. One job is one
//     tenant's request, so it opens nothing: it asks for a probe.
//   - ClaimConfirm hands the probe that confirms or clears a suspicion to one
//     process. Only a probe the service refuses the same way opens the
//     outage, through Enter, so no tenant's request or content can pause the
//     platform on its own.
//   - Enter opens the outage.
//   - ClaimAlert hands the one operator alert to one process.
//   - ClaimProbe hands each recovery probe to one process, and backs the next
//     one off.
//   - Recover closes the outage, once.
//   - ClaimRelease paces the release of the work the outage held across the
//     platform.
//
// The columns paused_runs and next_resume_at keep the names they were
// created with: they count the holds the outage caused and pace releases.

// AIOutage is the outage as a transition read it.
type AIOutage struct {
	StartedAt time.Time
	LastError string
	// Holds counts the runs whose work the outage held.
	Holds  int
	Probes int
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

// Suspect records rawErr, an account-level refusal one job met, as a reason
// to probe the service. It opens nothing; ClaimConfirm and the probe decide.
func (s *AIOutageStore) Suspect(ctx context.Context, rawErr string) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE ai_outage
		 SET suspected_at = COALESCE(suspected_at, NOW()), last_error = $1
		 WHERE id = 1 AND started_at IS NULL`, rawErr); err != nil {
		return fmt.Errorf("suspect AI outage: %w", err)
	}
	return nil
}

// ClaimConfirm claims the probe that confirms or clears a suspected outage,
// when one is due, and holds the next for every. It returns the refusal the
// suspicion recorded and true for exactly one caller per suspicion; the
// suspicion is cleared either way, and the caller opens the outage (Enter)
// when its probe is refused.
func (s *AIOutageStore) ClaimConfirm(ctx context.Context, every time.Duration) (string, bool, error) {
	var rawErr string
	err := s.db.QueryRowContext(ctx,
		`UPDATE ai_outage
		 SET suspected_at = NULL, next_probe_at = NOW() + make_interval(secs => $1)
		 WHERE id = 1 AND started_at IS NULL AND suspected_at IS NOT NULL AND next_probe_at <= NOW()
		 RETURNING last_error`, every.Seconds()).Scan(&rawErr)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("claim AI outage confirmation: %w", err)
	}
	return rawErr, true, nil
}

// Enter opens an outage with rawErr as its cause, and reports whether this
// call opened it. During an open outage it records rawErr as the latest cause
// and reports false. Holds made while the outage was suspected stay counted.
func (s *AIOutageStore) Enter(ctx context.Context, rawErr string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE ai_outage
		 SET started_at = NOW(), suspected_at = NULL, last_error = $1, alerted_at = NULL,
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

// AddHold counts one more run whose work the outage held, open or suspected.
// Recover resets the count.
func (s *AIOutageStore) AddHold(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE ai_outage SET paused_runs = paused_runs + 1 WHERE id = 1`); err != nil {
		return fmt.Errorf("count held run: %w", err)
	}
	return nil
}

// ClaimAlert claims the operator alert for the open outage once it has been
// open for at least after, so the alert can say how many runs it held
// meanwhile. It returns the outage and true for exactly one caller per outage.
func (s *AIOutageStore) ClaimAlert(ctx context.Context, after time.Duration) (AIOutage, bool, error) {
	var o AIOutage
	err := s.db.QueryRowContext(ctx,
		`UPDATE ai_outage SET alerted_at = NOW()
		 WHERE id = 1 AND started_at IS NOT NULL AND alerted_at IS NULL
		   AND started_at <= NOW() - make_interval(secs => $1)
		 RETURNING started_at, last_error, paused_runs, probes`, after.Seconds()).
		Scan(&o.StartedAt, &o.LastError, &o.Holds, &o.Probes)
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
		Scan(&o.StartedAt, &o.LastError, &o.Holds, &o.Probes)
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
		 SET started_at = NULL, suspected_at = NULL, alerted_at = NULL, paused_runs = 0, next_resume_at = NOW()
		 FROM (SELECT started_at, last_error, paused_runs, probes FROM ai_outage WHERE id = 1 FOR UPDATE) AS prev
		 WHERE o.id = 1 AND o.started_at IS NOT NULL
		 RETURNING prev.started_at, prev.last_error, prev.paused_runs, prev.probes`).
		Scan(&o.StartedAt, &o.LastError, &o.Holds, &o.Probes)
	if errors.Is(err, sql.ErrNoRows) {
		return AIOutage{}, false, nil
	}
	if err != nil {
		return AIOutage{}, false, fmt.Errorf("recover from AI outage: %w", err)
	}
	return o, true, nil
}

// ClaimRelease claims the next slot to release a stream's held work while no
// outage is open or awaits its confirming probe, and holds the following one
// for interval. Every process asks, and one gets each slot, so streams start
// again at one per interval across the platform rather than one per interval
// per process.
func (s *AIOutageStore) ClaimRelease(ctx context.Context, interval time.Duration) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE ai_outage SET next_resume_at = NOW() + make_interval(secs => $1)
		 WHERE id = 1 AND started_at IS NULL AND suspected_at IS NULL AND next_resume_at <= NOW()`, interval.Seconds())
	if err != nil {
		return false, fmt.Errorf("claim AI outage release: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}
