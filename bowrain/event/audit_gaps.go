package event

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The audit gap report: changes the trail does not record, and chains that no
// longer verify. Every query runs on one read-only, repeatable-read
// transaction that is rolled back, so PostgreSQL refuses a write.
//
// Every read is bounded, so one call holds its snapshot briefly. The outbox
// lists stop at Limit. Change sets come from the newest maxGapChangeLogRows
// change log rows, each checked against the trail through an index. Chain
// verification stops at MaxChainRows and returns a cursor. The call ends
// after gapReportTimeout.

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
	// ChainKey verifies one chain. Empty verifies every chain, in key order.
	ChainKey string
	// MaxChainRows caps the chain rows this call verifies. Default 20000, at
	// most 100000.
	MaxChainRows int
	// Cursor continues chain verification where an earlier call's
	// NextCursor left it.
	Cursor string
}

const (
	defaultGapOlderThan    = 5 * time.Minute
	defaultGapWindow       = 24 * time.Hour
	defaultGapLimit        = 100
	maxGapLimit            = 1000
	defaultGapChainRows    = 20000
	maxGapChainRows        = 100000
	maxGapChangeLogRows    = 50000
	gapReportTimeout       = 30 * time.Second
	gapReportStatementTime = "25s"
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
	q.Limit = min(q.Limit, maxGapLimit)
	if q.MaxChainRows <= 0 {
		q.MaxChainRows = defaultGapChainRows
	}
	// Two rows at least: a resumed walk rereads its anchor, and needs one
	// more to move on.
	q.MaxChainRows = max(min(q.MaxChainRows, maxGapChainRows), 2)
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
	// not appended it yet. Attempts and LastError say whether the relay
	// tried and failed.
	UndeliveredIntents          []UndeliveredAuditIntent `json:"undelivered_intents"`
	UndeliveredIntentsTruncated bool                     `json:"undelivered_intents_truncated"`
	// ParkedIntents are intents the relay stopped retrying after repeated
	// failures. Each needs a person.
	ParkedIntents          []UndeliveredAuditIntent `json:"parked_intents"`
	ParkedIntentsTruncated bool                     `json:"parked_intents_truncated"`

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
	// ChangeLogScanCapped is true when the window holds more change log rows
	// than one call reads; the sets older than those read were not compared.
	ChangeLogScanCapped bool `json:"change_log_scan_capped"`

	// ChainsVerified counts the chains this call walked, whole or in part,
	// and RowsVerified their rows. BrokenChains lists those whose hashes or
	// links do not verify. NextCursor, when set, continues verification
	// where this call stopped: pass it back as cursor.
	ChainsVerified int                 `json:"chains_verified"`
	RowsVerified   int                 `json:"rows_verified"`
	BrokenChains   []ChainVerification `json:"broken_chains"`
	NextCursor     string              `json:"next_cursor,omitempty"`

	// Complete is true when the report found no gap and no broken chain,
	// and verified every chain it was asked to.
	Complete bool `json:"complete"`
}

// UndeliveredAuditIntent is one outbox row past its age.
type UndeliveredAuditIntent struct {
	EventID     string     `json:"event_id"`
	EventType   string     `json:"event_type"`
	ProjectID   string     `json:"project_id,omitempty"`
	WorkspaceID string     `json:"workspace_id,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	Attempts    int        `json:"attempts"`
	LastError   string     `json:"last_error,omitempty"`
	ParkedAt    *time.Time `json:"parked_at,omitempty"`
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

// chainCursor is where chain verification continues: the chain, and the id of
// the last row verified, which the next call reads again as its anchor.
type chainCursor struct {
	Chain string `json:"c"`
	ID    int64  `json:"i"`
}

func (c chainCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ErrBadGapCursor is a cursor no earlier report returned.
var ErrBadGapCursor = errors.New("the cursor is not one a gap report returned")

func decodeChainCursor(s string) (chainCursor, error) {
	var c chainCursor
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Chain == "" {
		return c, ErrBadGapCursor
	}
	return c, nil
}

// GapReport reads the gap report. It never writes.
func (a *AuditLogger) GapReport(ctx context.Context, q AuditGapQuery) (AuditGapReport, error) {
	q = q.withDefaults()
	rep := AuditGapReport{
		OlderThanSeconds: int64(q.OlderThan / time.Second),
		WindowSeconds:    int64(q.Window / time.Second),
	}
	var start chainCursor
	if q.Cursor != "" {
		var err error
		if start, err = decodeChainCursor(q.Cursor); err != nil {
			return rep, err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, gapReportTimeout)
	defer cancel()
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return rep, fmt.Errorf("begin audit gap report: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// A session setting, not a write: a read-only transaction accepts it.
	if _, err := tx.ExecContext(ctx, `SET LOCAL statement_timeout = '`+gapReportStatementTime+`'`); err != nil {
		return rep, fmt.Errorf("bound the audit gap report: %w", err)
	}

	if err := tx.QueryRowContext(ctx, `SELECT NOW()`).Scan(&rep.GeneratedAt); err != nil {
		return rep, fmt.Errorf("read report time: %w", err)
	}
	if rep.UndeliveredIntents, rep.UndeliveredIntentsTruncated, err = outboxIntents(ctx, tx, q, false); err != nil {
		return rep, err
	}
	if rep.ParkedIntents, rep.ParkedIntentsTruncated, err = outboxIntents(ctx, tx, q, true); err != nil {
		return rep, err
	}
	if rep.UnrecordedChangeSets, rep.UnrecordedChangeSetsTruncated, rep.ChangeLogScanCapped, err = unrecordedChangeSets(ctx, tx, q); err != nil {
		return rep, err
	}
	if err := verifyChains(ctx, tx, q, start, &rep); err != nil {
		return rep, err
	}

	rep.Complete = len(rep.UndeliveredIntents) == 0 && len(rep.ParkedIntents) == 0 &&
		len(rep.UnrecordedChangeSets) == 0 && !rep.ChangeLogScanCapped &&
		len(rep.BrokenChains) == 0 && rep.NextCursor == ""
	return rep, nil
}

// verifyChains walks chains in key order from start, up to q.MaxChainRows
// rows, and sets the report's chain fields. The next chain is found with an
// index lookup on (chain_key, id), so a call reads only the chains it walks.
func verifyChains(ctx context.Context, tx *sql.Tx, q AuditGapQuery, start chainCursor, rep *AuditGapReport) error {
	rep.BrokenChains = []ChainVerification{}
	key, fromID := start.Chain, start.ID
	if key == "" {
		key = q.ChainKey
		if key == "" {
			var err error
			if key, err = nextChainKey(ctx, tx, ""); err != nil {
				return err
			}
		}
	}
	budget := q.MaxChainRows
	for key != "" {
		v, lastID, err := verifyChainRange(ctx, tx, key, fromID, budget)
		if err != nil {
			return fmt.Errorf("verify chain %q: %w", key, err)
		}
		rep.ChainsVerified++
		rep.RowsVerified += v.Rows
		if !v.Valid {
			rep.BrokenChains = append(rep.BrokenChains, v)
		}
		budget -= v.Rows
		if v.Valid && budget <= 0 && v.Rows > 0 {
			// The budget ran out inside or at the end of this chain:
			// continue from its last verified row.
			rep.NextCursor = chainCursor{Chain: key, ID: lastID}.encode()
			if more, err := chainHasRowsAfter(ctx, tx, key, lastID); err != nil {
				return err
			} else if more {
				return nil
			}
			rep.NextCursor = ""
		}
		if q.ChainKey != "" {
			return nil
		}
		next, err := nextChainKey(ctx, tx, key)
		if err != nil {
			return err
		}
		if budget <= 0 && next != "" {
			rep.NextCursor = chainCursor{Chain: next}.encode()
			return nil
		}
		key, fromID = next, 0
	}
	return nil
}

func nextChainKey(ctx context.Context, tx *sql.Tx, after string) (string, error) {
	var k sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT MIN(chain_key) FROM audit_log WHERE chain_key > $1`, after).Scan(&k); err != nil {
		return "", fmt.Errorf("find the next audit chain: %w", err)
	}
	return k.String, nil
}

func chainHasRowsAfter(ctx context.Context, tx *sql.Tx, key string, id int64) (bool, error) {
	var more bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM audit_log WHERE chain_key = $1 AND id > $2)`, key, id).Scan(&more); err != nil {
		return false, fmt.Errorf("read audit chain %q: %w", key, err)
	}
	return more, nil
}

// outboxIntents lists outbox rows older than q.OlderThan whose event the trail
// does not hold: the parked ones, or the rest. A row whose event the trail
// holds was appended by a consumer that settled no intent; it is no gap.
func outboxIntents(ctx context.Context, tx *sql.Tx, q AuditGapQuery, parked bool) ([]UndeliveredAuditIntent, bool, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT o.event_id, o.event_type, o.project_id, o.workspace_id, o.created_at,
		        o.attempts, o.last_error, o.parked_at
		 FROM audit_outbox o
		 WHERE o.created_at < NOW() - make_interval(secs => $1)
		   AND (o.parked_at IS NOT NULL) = $3
		   AND NOT EXISTS (SELECT 1 FROM audit_log a WHERE a.event_id <> '' AND a.event_id = o.event_id)
		 ORDER BY o.created_at, o.event_id
		 LIMIT $2`,
		q.OlderThan.Seconds(), q.Limit+1, parked)
	if err != nil {
		return nil, false, fmt.Errorf("list undelivered audit intents: %w", err)
	}
	defer rows.Close()
	out := []UndeliveredAuditIntent{}
	for rows.Next() {
		var in UndeliveredAuditIntent
		var parkedAt sql.NullTime
		if err := rows.Scan(&in.EventID, &in.EventType, &in.ProjectID, &in.WorkspaceID, &in.CreatedAt,
			&in.Attempts, &in.LastError, &parkedAt); err != nil {
			return nil, false, err
		}
		if parkedAt.Valid {
			in.ParkedAt = &parkedAt.Time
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
// The change log is read newest first by seq, its primary key, up to
// maxGapChangeLogRows rows, and the window filters those. Each correlation id
// found is then looked up in the trail through the request, causation and
// correlation indexes on audit_log, so the trail is never scanned.
//
// change_log.logged_at is stamped by the server process, so the window is
// measured on the process clock, never on the database's NOW().
func unrecordedChangeSets(ctx context.Context, tx *sql.Tx, q AuditGapQuery) ([]UnrecordedChangeSet, bool, bool, error) {
	now := time.Now().UTC()
	since := now.Add(-q.Window)
	before := now.Add(-q.OlderThan)

	var scanned int
	var oldest sql.NullTime
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*), MIN(logged_at) FROM (
			SELECT logged_at FROM change_log ORDER BY seq DESC LIMIT $1) r`,
		maxGapChangeLogRows).Scan(&scanned, &oldest); err != nil {
		return nil, false, false, fmt.Errorf("read the change log: %w", err)
	}
	// The cap cut the window short when the read filled it and its oldest
	// row is still inside the window.
	capped := scanned == maxGapChangeLogRows && oldest.Valid && !oldest.Time.Before(since)

	rows, err := tx.QueryContext(ctx,
		`WITH recent AS (
			SELECT correlation_id, project_id, stream, logged_at
			FROM change_log ORDER BY seq DESC LIMIT $1
		), sets AS (
			SELECT correlation_id, project_id, stream,
			       COUNT(*) AS changes, MIN(logged_at) AS first_at, MAX(logged_at) AS last_at
			FROM recent
			WHERE correlation_id <> '' AND logged_at >= $2 AND logged_at < $3
			GROUP BY correlation_id, project_id, stream
		)
		SELECT s.correlation_id, s.project_id, s.stream, s.changes, s.first_at, s.last_at
		FROM sets s
		WHERE NOT EXISTS (SELECT 1 FROM audit_log a WHERE a.request_id <> '' AND a.request_id = s.correlation_id)
		  AND NOT EXISTS (SELECT 1 FROM audit_log a WHERE a.causation_id <> '' AND a.causation_id = s.correlation_id)
		  AND NOT EXISTS (SELECT 1 FROM audit_log a WHERE a.data ? 'correlation_id' AND a.data->>'correlation_id' = s.correlation_id)
		ORDER BY s.first_at DESC, s.correlation_id
		LIMIT $4`,
		maxGapChangeLogRows, since, before, q.Limit+1)
	if err != nil {
		return nil, false, false, fmt.Errorf("list unrecorded change sets: %w", err)
	}
	defer rows.Close()
	out := []UnrecordedChangeSet{}
	for rows.Next() {
		var cs UnrecordedChangeSet
		if err := rows.Scan(&cs.CorrelationID, &cs.ProjectID, &cs.Stream, &cs.Changes, &cs.FirstLoggedAt, &cs.LastLoggedAt); err != nil {
			return nil, false, false, err
		}
		out = append(out, cs)
	}
	if err := rows.Err(); err != nil {
		return nil, false, false, err
	}
	if len(out) > q.Limit {
		return out[:q.Limit], true, capped, nil
	}
	return out, false, capped, nil
}
