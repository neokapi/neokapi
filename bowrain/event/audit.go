package event

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/partjoin"
)

// AuditLogger subscribes to all events and persists them to the append-only,
// hash-chained audit_log table. PostgreSQL-only, the server always uses
// PostgreSQL for the content store.
type AuditLogger struct {
	db  *sql.DB
	bus platev.EventBus
	sub *platev.Subscription
}

// AuditEntry represents a single audit log record.
type AuditEntry struct {
	ID           int64     `json:"id"`
	ChainKey     string    `json:"chain_key"`
	ProjectID    string    `json:"project_id"`
	WorkspaceID  string    `json:"workspace_id"`
	EventType    string    `json:"event_type"`
	Actor        string    `json:"actor"`
	Source       string    `json:"source"`
	ResourceType string    `json:"resource_type,omitempty"`
	ResourceID   string    `json:"resource_id,omitempty"`
	Effect       string    `json:"effect,omitempty"`
	Data         string    `json:"data"` // JSON string
	Before       string    `json:"before,omitempty"`
	After        string    `json:"after,omitempty"`
	RequestID    string    `json:"request_id,omitempty"`
	IP           string    `json:"ip,omitempty"`
	UserAgent    string    `json:"user_agent,omitempty"`
	CausationID  string    `json:"causation_id,omitempty"`
	PrevHash     string    `json:"prev_hash,omitempty"`
	Hash         string    `json:"hash,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// NewAuditLogger creates and starts an audit logger that persists all events.
func NewAuditLogger(db *sql.DB, bus platev.EventBus) *AuditLogger {
	a := &AuditLogger{db: db, bus: bus}
	a.sub = bus.SubscribeGroup("audit-logger", a.handleEvent)
	return a
}

// chainKeyFor partitions the hash chain. Workspace-scoped events chain per
// workspace; project-only (content) events chain per project; everything else
// shares the "system" chain.
func chainKeyFor(ev platev.Event) string {
	if ev.WorkspaceID != "" {
		return ev.WorkspaceID
	}
	if ev.ProjectID != "" {
		return ev.ProjectID
	}
	return "system"
}

// canonicalPayload builds a deterministic serialization of the auditable fields
// for hashing. map[string]string marshals with sorted keys, so the output is
// stable for a given event.
func canonicalPayload(ev platev.Event, dataJSON, beforeJSON, afterJSON string) string {
	var b strings.Builder
	fields := []string{
		// Truncated to microseconds to match PostgreSQL TIMESTAMPTZ precision,
		// so a row's hash can be reproduced from its stored created_at.
		ev.Timestamp.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano),
		string(ev.Type),
		ev.Actor,
		ev.Source,
		ev.ProjectID,
		ev.WorkspaceID,
		ev.ResourceType,
		ev.ResourceID,
		ev.Effect,
		ev.RequestID,
		ev.IP,
		ev.UserAgent,
		ev.CausationID,
		dataJSON,
		beforeJSON,
		afterJSON,
	}
	for i, f := range fields {
		if i > 0 {
			b.WriteByte('\x1f') // unit separator
		}
		b.WriteString(f)
	}
	return b.String()
}

func marshalOrEmpty(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	b, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return string(b)
}

// handleEvent appends one event to the trail, and reports whether it landed.
//
// The error return is what keeps the trail complete. An append that fails is
// not written anywhere else, and because each row links to the previous
// SURVIVING row, a silently dropped record leaves a chain that still verifies,
// a gap no verification can find. Returning the error leaves the event pending
// so a later delivery writes it.
func (a *AuditLogger) handleEvent(ev platev.Event) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	dataJSON, beforeJSON, afterJSON := auditFields(ev)
	if err := a.insertChained(ctx, ev, chainKeyFor(ev), dataJSON, beforeJSON, afterJSON); err != nil {
		slog.Warn("audit logger failed to persist event", "event_id", ev.ID, "event_type", ev.Type, "error", err)
		return err
	}
	return nil
}

// auditFields is the JSON an audit row stores for the event's data, before and
// after maps, in the form its hash is taken over. A row can't be changed later, so it
// has the ids of people and never their names or email addresses.
func auditFields(ev platev.Event) (dataJSON, beforeJSON, afterJSON string) {
	kept := platev.WithoutNames(ev.Data)
	data, err := json.Marshal(kept)
	if err != nil || len(kept) == 0 {
		data = []byte("{}")
	}
	return string(data), marshalOrEmpty(ev.Before), marshalOrEmpty(ev.After)
}

// auditChainInput is what an audit row's hash is taken over: the previous
// row's hash and the row's canonical payload, joined with U+001E.
func auditChainInput(prevHash, payload string) string {
	return partjoin.Join(0x1e, partjoin.NULEscape, prevHash, payload)
}

// insertChained writes one audit row on a transaction of its own, and removes
// the event's outbox intent (auditoutbox) on the same transaction, so a row
// the bus delivered leaves nothing for the relay to append.
//
// The intent is deleted before the chain lock is taken. The relay takes the
// intent's row lock first and the chain lock second, and the two orders must
// agree or a delivery and a relay of the same event could deadlock.
func (a *AuditLogger) insertChained(ctx context.Context, ev platev.Event, chainKey, dataJSON, beforeJSON, afterJSON string) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin audit tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if ev.ID != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM audit_outbox WHERE event_id = $1`, ev.ID); err != nil {
			return fmt.Errorf("settle audit outbox intent: %w", err)
		}
	}
	if _, err := appendChained(ctx, tx, ev, chainKey, dataJSON, beforeJSON, afterJSON); err != nil {
		return err
	}
	return tx.Commit()
}

// appendChained writes one audit row on tx, linking it to the previous row in
// the same chain via a SHA-256 hash chain. A per-chain advisory lock, held
// until tx ends, serializes writers so the chain stays consistent under
// concurrency: every path that appends (the bus consumer and the outbox relay)
// comes through here, so the chain has one writer at a time and rows link in
// the order they commit.
//
// The insert is keyed on the event id, so a redelivered event does not append a
// second row for the same fact, which would break the chain's meaning as much
// as a missing one. A conflicted insert commits as a no-op: the row is already
// there, linked to whatever preceded it then, and appendChained reports false.
func appendChained(ctx context.Context, tx *sql.Tx, ev platev.Event, chainKey, dataJSON, beforeJSON, afterJSON string) (bool, error) {
	// Serialize concurrent appends to this chain.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('bowrain_audit'), hashtext($1))`, chainKey); err != nil {
		return false, fmt.Errorf("acquire audit chain lock: %w", err)
	}

	var prevHash string
	err := tx.QueryRowContext(ctx,
		`SELECT hash FROM audit_log WHERE chain_key = $1 ORDER BY id DESC LIMIT 1`, chainKey).Scan(&prevHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("read prev hash: %w", err)
	}

	sum := sha256.Sum256([]byte(auditChainInput(prevHash, canonicalPayload(ev, dataJSON, beforeJSON, afterJSON))))
	hash := hex.EncodeToString(sum[:])

	res, err := tx.ExecContext(ctx,
		`INSERT INTO audit_log
			(event_id, chain_key, project_id, workspace_id, event_type, actor, source,
			 resource_type, resource_id, effect, data, before_state, after_state,
			 request_id, ip, user_agent, causation_id, prev_hash, hash, created_at)
		 VALUES ($1, $2, NULLIF($3,''), $4, $5, $6, $7, $8, $9, $10, $11,
			 NULLIF($12,'')::jsonb, NULLIF($13,'')::jsonb, $14, $15, $16, $17, $18, $19, $20)
		 ON CONFLICT DO NOTHING`,
		ev.ID, chainKey, ev.ProjectID, ev.WorkspaceID, string(ev.Type), ev.Actor, ev.Source,
		ev.ResourceType, ev.ResourceID, ev.Effect, dataJSON, beforeJSON, afterJSON,
		ev.RequestID, ev.IP, ev.UserAgent, ev.CausationID, prevHash, hash, ev.Timestamp)
	if err != nil {
		return false, fmt.Errorf("insert audit row: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("insert audit row: %w", err)
	}
	return n > 0, nil
}

// Close unsubscribes from the event bus.
func (a *AuditLogger) Close() {
	if a.sub != nil {
		a.bus.Unsubscribe(a.sub)
	}
}

// AuditQuery specifies filters for querying audit log entries.
type AuditQuery struct {
	ProjectID    string // Filter by project ID
	WorkspaceID  string // Filter by workspace (matches workspace_id or the project's workspace)
	EventType    string // Filter by event type prefix (e.g. "member" matches "member.added")
	Actor        string // Filter by actor
	ResourceType string // Filter by resource type
	Effect       string // Filter by effect ("deny" to see denials)
	Search       string // Free-text search in event data
	Limit        int
	Offset       int
}

const auditSelectCols = `id, chain_key, COALESCE(project_id, ''), workspace_id, event_type, actor, source,
	resource_type, resource_id, effect, data,
	COALESCE(before_state::text, ''), COALESCE(after_state::text, ''),
	request_id, ip, user_agent, causation_id, prev_hash, hash, created_at`

// ListAuditLog returns audit entries for a project, optionally filtered by event type.
func (a *AuditLogger) ListAuditLog(ctx context.Context, projectID, eventType string, limit, offset int) ([]AuditEntry, error) {
	return a.QueryAuditLog(ctx, AuditQuery{ProjectID: projectID, EventType: eventType, Limit: limit, Offset: offset})
}

// QueryAuditLog returns audit entries matching the given query filters.
func (a *AuditLogger) QueryAuditLog(ctx context.Context, q AuditQuery) ([]AuditEntry, error) {
	if q.Limit <= 0 {
		q.Limit = 50
	}

	var where []string
	var args []any
	argIdx := 0
	ph := func() string {
		argIdx++
		return fmt.Sprintf("$%d", argIdx)
	}

	if q.WorkspaceID != "" {
		// Match workspace-scoped events directly, and project events whose
		// project belongs to the workspace.
		p1 := ph()
		args = append(args, q.WorkspaceID)
		p2 := ph()
		args = append(args, q.WorkspaceID)
		where = append(where, fmt.Sprintf(
			"(a.workspace_id = %s OR EXISTS (SELECT 1 FROM projects p WHERE p.id = a.project_id AND p.workspace_id = %s))", p1, p2))
	}
	if q.ProjectID != "" {
		where = append(where, "a.project_id = "+ph())
		args = append(args, q.ProjectID)
	}
	if q.EventType != "" {
		where = append(where, "a.event_type LIKE "+ph())
		args = append(args, q.EventType+"%")
	}
	if q.Actor != "" {
		where = append(where, "a.actor = "+ph())
		args = append(args, q.Actor)
	}
	if q.ResourceType != "" {
		where = append(where, "a.resource_type = "+ph())
		args = append(args, q.ResourceType)
	}
	if q.Effect != "" {
		where = append(where, "a.effect = "+ph())
		args = append(args, q.Effect)
	}
	if q.Search != "" {
		where = append(where, "a.data::text ILIKE "+ph())
		args = append(args, "%"+q.Search+"%")
	}

	var qb strings.Builder
	qb.WriteString("SELECT " + auditSelectCols + " FROM audit_log a")
	if len(where) > 0 {
		qb.WriteString(" WHERE ")
		qb.WriteString(strings.Join(where, " AND "))
	}
	fmt.Fprintf(&qb, " ORDER BY a.created_at DESC, a.id DESC LIMIT %s OFFSET %s", ph(), ph())
	args = append(args, q.Limit, q.Offset)

	return a.scanEntries(ctx, qb.String(), args)
}

// rollupEntriesQuery reads audit entries by event id. The index on an entry's
// event id, audit_log_event_id, covers only entries with one, so the query
// states that the event id is not empty; without that a generic plan cannot
// take the index.
const rollupEntriesQuery = `SELECT ` + auditSelectCols + ` FROM audit_log a
	WHERE a.event_id <> ''
	  AND a.event_id IN (SELECT event_id FROM activity_rollup_events WHERE activity_id = $1)
	ORDER BY a.created_at DESC, a.id DESC LIMIT $2`

// RollupEntries returns the audit entries of the events filed into one feed
// roll-up row (activity_rollup_events), newest first.
func (a *AuditLogger) RollupEntries(ctx context.Context, activityID string, limit int) ([]AuditEntry, error) {
	return a.scanEntries(ctx, rollupEntriesQuery, []any{activityID, limit})
}

// LatestBlockDecisions returns the newest review decision recorded on each
// of the blocks' translations into locale, keyed by block id.
func (a *AuditLogger) LatestBlockDecisions(ctx context.Context, projectID, locale string, blockIDs []string) (map[string]AuditEntry, error) {
	out := make(map[string]AuditEntry, len(blockIDs))
	if len(blockIDs) == 0 {
		return out, nil
	}
	args := []any{projectID, string(platev.EventReviewDecided), locale}
	marks := make([]string, len(blockIDs))
	for i, id := range blockIDs {
		args = append(args, id)
		marks[i] = fmt.Sprintf("$%d", len(args))
	}
	entries, err := a.scanEntries(ctx,
		`SELECT DISTINCT ON (a.resource_id) `+auditSelectCols+` FROM audit_log a
		 WHERE a.project_id = $1 AND a.event_type = $2 AND a.resource_type = 'block'
		   AND a.data->>'locale' = $3 AND a.resource_id IN (`+strings.Join(marks, ", ")+`)
		 ORDER BY a.resource_id, a.created_at DESC, a.id DESC`, args)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		out[e.ResourceID] = e
	}
	return out, nil
}

func (a *AuditLogger) scanEntries(ctx context.Context, query string, args []any) ([]AuditEntry, error) {
	rows, err := a.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []AuditEntry
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.ChainKey, &e.ProjectID, &e.WorkspaceID, &e.EventType, &e.Actor, &e.Source,
			&e.ResourceType, &e.ResourceID, &e.Effect, &e.Data, &e.Before, &e.After,
			&e.RequestID, &e.IP, &e.UserAgent, &e.CausationID, &e.PrevHash, &e.Hash, &e.CreatedAt); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}
