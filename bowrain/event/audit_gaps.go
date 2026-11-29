package event

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// The audit gap report: changes the trail does not record, and chains that no
// longer verify. It reads and never writes: every query runs on one read-only,
// repeatable-read transaction that is rolled back, so PostgreSQL refuses a
// write even from a bug in this file, and every section reads the same
// snapshot.

// AuditGapQuery bounds the report.
type AuditGapQuery struct {
	// OlderThan is the age past which an undelivered intent or an unrecorded
	// change set is a gap rather than work in flight. Default 5 minutes.
	OlderThan time.Duration
	// Window is how far back change sets are compared with the trail.
	// Default 24 hours.
	Window time.Duration
	// Limit caps each list. Default 100, at most 1000.
	Limit int
	// ChainKey verifies one chain. Empty verifies every chain.
	ChainKey string
}

const (
	defaultGapOlderThan = 5 * time.Minute
	defaultGapWindow    = 24 * time.Hour
	defaultGapLimit     = 100
	maxGapLimit         = 1000
)

func (q AuditGapQuery) withDefaults() AuditGapQuery {
	if q.OlderThan <= 0 {
		q.OlderThan = defaultGapOlderThan
	}
	if q.Window <= 0 {
		q.Window = defaultGapWindow
	}
	if q.Limit <= 0 {
		q.Limit = defaultGapLimit
	}
	if q.Limit > maxGapLimit {
		q.Limit = maxGapLimit
	}
	return q
}

// AuditGapReport is what the trail is missing.
type AuditGapReport struct {
	// GeneratedAt is the database's time when the report's snapshot was read.
	GeneratedAt      time.Time `json:"generated_at"`
	OlderThanSeconds int64     `json:"older_than_seconds"`
	WindowSeconds    int64     `json:"window_seconds"`

	// UndeliveredIntents are audit intents a change committed and nothing
	// appended within OlderThan: the bus lost the event and the relay has
	// not appended it, or cannot.
	UndeliveredIntents          []UndeliveredAuditIntent `json:"undelivered_intents"`
	UndeliveredIntentsTruncated bool                     `json:"undelivered_intents_truncated"`

	// UnrecordedChangeSets are change_log correlation ids, logged within
	// Window and older than OlderThan, that no audit row names: no row has
	// it as its request id, its causation id, or its data's correlation_id.
	// A content write records its correlation id in the change log, and
	// the events of the request that made it carry the same id, so a set
	// listed here is content that changed with no audit row naming the
	// change. Writes made outside a request with no correlation id of their
	// own log none, and cannot be listed.
	UnrecordedChangeSets          []UnrecordedChangeSet `json:"unrecorded_change_sets"`
	UnrecordedChangeSetsTruncated bool                  `json:"unrecorded_change_sets_truncated"`

	// ChainsVerified counts the chains walked; BrokenChains lists those
	// whose hashes or links do not verify.
	ChainsVerified int                 `json:"chains_verified"`
	BrokenChains   []ChainVerification `json:"broken_chains"`

	// Complete is true when the report found no gap and no broken chain.
	Complete bool `json:"complete"`
}

// UndeliveredAuditIntent is one outbox row past its age.
type UndeliveredAuditIntent struct {
	EventID     string    `json:"event_id"`
	EventType   string    `json:"event_type"`
	ProjectID   string    `json:"project_id,omitempty"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// UnrecordedChangeSet is one correlation id of the change log that no audit
// row names.
type UnrecordedChangeSet struct {
	CorrelationID string    `json:"correlation_id"`
	ProjectID     string    `json:"project_id"`
	Stream        string    `json:"stream"`
	Changes       int       `json:"changes"`
	FirstLoggedAt time.Time `json:"first_logged_at"`
	LastLoggedAt  time.Time `json:"last_logged_at"`
}

// GapReport reads the gap report. It never writes.
func (a *AuditLogger) GapReport(ctx context.Context, q AuditGapQuery) (AuditGapReport, error) {
	q = q.withDefaults()
	rep := AuditGapReport{
		OlderThanSeconds: int64(q.OlderThan / time.Second),
		WindowSeconds:    int64(q.Window / time.Second),
	}

	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return rep, fmt.Errorf("begin audit gap report: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := tx.QueryRowContext(ctx, `SELECT NOW()`).Scan(&rep.GeneratedAt); err != nil {
		return rep, fmt.Errorf("read report time: %w", err)
	}
	if rep.UndeliveredIntents, rep.UndeliveredIntentsTruncated, err = undeliveredIntents(ctx, tx, q); err != nil {
		return rep, err
	}
	if rep.UnrecordedChangeSets, rep.UnrecordedChangeSetsTruncated, err = unrecordedChangeSets(ctx, tx, q); err != nil {
		return rep, err
	}

	keys := []string{q.ChainKey}
	if q.ChainKey == "" {
		if keys, err = listChainKeys(ctx, tx); err != nil {
			return rep, fmt.Errorf("list audit chains: %w", err)
		}
	}
	rep.BrokenChains = []ChainVerification{}
	for _, k := range keys {
		v, err := verifyChain(ctx, tx, k)
		if err != nil {
			return rep, fmt.Errorf("verify chain %q: %w", k, err)
		}
		rep.ChainsVerified++
		if !v.Valid {
			rep.BrokenChains = append(rep.BrokenChains, v)
		}
	}

	rep.Complete = len(rep.UndeliveredIntents) == 0 && len(rep.UnrecordedChangeSets) == 0 && len(rep.BrokenChains) == 0
	return rep, nil
}

// undeliveredIntents lists outbox rows older than q.OlderThan whose event the
// trail does not hold. A row whose event the trail holds was appended by a
// consumer that settled no intent; it is no gap.
func undeliveredIntents(ctx context.Context, tx *sql.Tx, q AuditGapQuery) ([]UndeliveredAuditIntent, bool, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT o.event_id, o.event_type, o.project_id, o.workspace_id, o.created_at
		 FROM audit_outbox o
		 WHERE o.created_at < NOW() - make_interval(secs => $1)
		   AND NOT EXISTS (SELECT 1 FROM audit_log a WHERE a.event_id <> '' AND a.event_id = o.event_id)
		 ORDER BY o.created_at, o.event_id
		 LIMIT $2`,
		q.OlderThan.Seconds(), q.Limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("list undelivered audit intents: %w", err)
	}
	defer rows.Close()
	out := []UndeliveredAuditIntent{}
	for rows.Next() {
		var in UndeliveredAuditIntent
		if err := rows.Scan(&in.EventID, &in.EventType, &in.ProjectID, &in.WorkspaceID, &in.CreatedAt); err != nil {
			return nil, false, err
		}
		out = append(out, in)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > q.Limit {
		return out[:q.Limit], true, nil
	}
	return out, false, nil
}

// unrecordedChangeSets lists the change log's correlation ids in the window
// that no audit row names.
//
// Both tables are stamped by the server process: change_log.logged_at by the
// store's write, audit_log.created_at by the event. So the window is measured
// on the process clock too, never on the database's NOW(). The audit side is
// read from a day before the window, which covers an event stamped earlier
// than the rows it names. The read is bounded by the window on both tables.
func unrecordedChangeSets(ctx context.Context, tx *sql.Tx, q AuditGapQuery) ([]UnrecordedChangeSet, bool, error) {
	now := time.Now().UTC()
	since := now.Add(-q.Window)
	rows, err := tx.QueryContext(ctx,
		`WITH sets AS (
			SELECT correlation_id, project_id, stream,
			       COUNT(*) AS changes, MIN(logged_at) AS first_at, MAX(logged_at) AS last_at
			FROM change_log
			WHERE correlation_id <> '' AND logged_at >= $1 AND logged_at < $2
			GROUP BY correlation_id, project_id, stream
		), named AS (
			SELECT request_id AS cid FROM audit_log WHERE created_at >= $3 AND request_id <> ''
			UNION
			SELECT causation_id FROM audit_log WHERE created_at >= $3 AND causation_id <> ''
			UNION
			SELECT data->>'correlation_id' FROM audit_log WHERE created_at >= $3 AND data ? 'correlation_id'
		)
		SELECT s.correlation_id, s.project_id, s.stream, s.changes, s.first_at, s.last_at
		FROM sets s
		WHERE NOT EXISTS (SELECT 1 FROM named n WHERE n.cid = s.correlation_id)
		ORDER BY s.first_at DESC, s.correlation_id
		LIMIT $4`,
		since, now.Add(-q.OlderThan), since.Add(-24*time.Hour), q.Limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("list unrecorded change sets: %w", err)
	}
	defer rows.Close()
	out := []UnrecordedChangeSet{}
	for rows.Next() {
		var cs UnrecordedChangeSet
		if err := rows.Scan(&cs.CorrelationID, &cs.ProjectID, &cs.Stream, &cs.Changes, &cs.FirstLoggedAt, &cs.LastLoggedAt); err != nil {
			return nil, false, err
		}
		out = append(out, cs)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > q.Limit {
		return out[:q.Limit], true, nil
	}
	return out, false, nil
}
