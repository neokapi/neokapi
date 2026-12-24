package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/core/id"
)

// ReviewItemType classifies review queue items. The queue holds entity
// reviews; name suggestions are kept in the project's context ledger.
type ReviewItemType string

const (
	ReviewItemEntityReview ReviewItemType = "entity_review"
)

// ReviewItemStatus tracks review lifecycle.
type ReviewItemStatus string

const (
	ReviewItemPending  ReviewItemStatus = "pending"
	ReviewItemAssigned ReviewItemStatus = "assigned"
	ReviewItemApproved ReviewItemStatus = "approved"
	ReviewItemRejected ReviewItemStatus = "rejected"
)

// Occurrence records where a term/entity appears.
type Occurrence struct {
	BlockID  string `json:"block_id"`
	FileID   string `json:"file_id,omitempty"`
	FilePath string `json:"file_path,omitempty"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Context  string `json:"context,omitempty"` // surrounding text snippet
}

// ReviewItem is a term candidate or entity awaiting review.
type ReviewItem struct {
	ID          string           `json:"id"`
	ProjectID   string           `json:"project_id"`
	Type        ReviewItemType   `json:"type"`
	Status      ReviewItemStatus `json:"status"`
	PushID      string           `json:"push_id,omitempty"`
	Data        json.RawMessage  `json:"data"` // EntityAnnotation JSON
	Occurrences []Occurrence     `json:"occurrences"`
	AssignedTo  string           `json:"assigned_to,omitempty"`
	DecidedBy   string           `json:"decided_by,omitempty"`
	DecidedAt   *time.Time       `json:"decided_at,omitempty"`
	Comment     string           `json:"comment,omitempty"`
	Edits       json.RawMessage  `json:"edits,omitempty"` // user-applied edits on approval
	Confidence  float64          `json:"confidence"`
	Locale      string           `json:"locale"`
	CreatedAt   time.Time        `json:"created_at"`
}

// ReviewQueueQuery defines filters for listing review items.
type ReviewQueueQuery struct {
	ProjectID  string
	Type       ReviewItemType   // empty = all
	Status     ReviewItemStatus // empty = all
	AssignedTo string           // "me" or user ID; empty = all
	Confidence string           // "high" or "low"; empty = all
	Locale     string           // empty = all
	Limit      int
	Cursor     string // created_at cursor for pagination
}

// ReviewQueueResult is a paginated result set.
type ReviewQueueResult struct {
	Items      []ReviewItem `json:"items"`
	NextCursor string       `json:"next_cursor,omitempty"`
	Total      int          `json:"total"`
	Remaining  int          `json:"remaining"`
}

// DecideRequest captures a review decision.
type DecideRequest struct {
	Decision string          `json:"decision"` // "approve" or "reject"
	Comment  string          `json:"comment,omitempty"`
	Edits    json.RawMessage `json:"edits,omitempty"`
	UserID   string          `json:"user_id"`
}

// ReviewQueueStore persists review queue items.
type ReviewQueueStore struct {
	db *sql.DB
}

// NewReviewQueueStore creates a new review queue store backed by PostgreSQL.
func NewReviewQueueStore(db *sql.DB) *ReviewQueueStore {
	return &ReviewQueueStore{db: db}
}

// CreateItem inserts a new review item. ID and CreatedAt are auto-set if empty/zero.
func (s *ReviewQueueStore) CreateItem(ctx context.Context, item *ReviewItem) error {
	if item.ID == "" {
		item.ID = id.New()
	}
	if item.CreatedAt.IsZero() {
		item.CreatedAt = time.Now().UTC()
	}
	if item.Status == "" {
		item.Status = ReviewItemPending
	}

	occJSON, _ := json.Marshal(item.Occurrences)
	edits := "{}"
	if len(item.Edits) > 0 {
		edits = string(item.Edits)
	}

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO review_items (id, project_id, type, status, push_id, data, occurrences,
		 assigned_to, decided_by, decided_at, comment, edits, confidence, locale, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '', NULL, $9, $10, $11, $12, $13)`,
		item.ID, item.ProjectID, string(item.Type), string(item.Status),
		item.PushID, string(item.Data), string(occJSON),
		item.AssignedTo, item.Comment, edits,
		item.Confidence, item.Locale,
		item.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

// GetItem retrieves a single review item of a project by ID. An item of
// another project is sql.ErrNoRows, the same as an id that does not exist.
func (s *ReviewQueueStore) GetItem(ctx context.Context, projectID, id string) (*ReviewItem, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, type, status, push_id, data, occurrences,
		 assigned_to, decided_by, decided_at, comment, edits, confidence, locale, created_at
		 FROM review_items WHERE id = $1 AND project_id = $2`, id, projectID)
	return s.scanReviewItem(row)
}

// ListItems returns review items matching the query.
func (s *ReviewQueueStore) ListItems(ctx context.Context, q ReviewQueueQuery) (*ReviewQueueResult, error) {
	var wb strings.Builder
	argN := 1
	wb.WriteString(fmt.Sprintf("project_id = $%d", argN))
	argN++
	args := []any{q.ProjectID}

	if q.Type != "" {
		wb.WriteString(fmt.Sprintf(" AND type = $%d", argN))
		argN++
		args = append(args, string(q.Type))
	}
	if q.Status != "" {
		wb.WriteString(fmt.Sprintf(" AND status = $%d", argN))
		argN++
		args = append(args, string(q.Status))
	}
	if q.AssignedTo != "" {
		wb.WriteString(fmt.Sprintf(" AND assigned_to = $%d", argN))
		argN++
		args = append(args, q.AssignedTo)
	}
	if q.Locale != "" {
		wb.WriteString(fmt.Sprintf(" AND locale = $%d", argN))
		argN++
		args = append(args, q.Locale)
	}
	if q.Cursor != "" {
		wb.WriteString(fmt.Sprintf(" AND created_at > $%d", argN))
		argN++
		args = append(args, q.Cursor)
	}
	where := wb.String()

	// Get total count for this query (without pagination).
	var total int
	countQuery := "SELECT COUNT(*) FROM review_items WHERE " + where
	if err := s.db.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, err
	}

	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}

	query := fmt.Sprintf(`SELECT id, project_id, type, status, push_id, data, occurrences,
		 assigned_to, decided_by, decided_at, comment, edits, confidence, locale, created_at
		 FROM review_items WHERE %s ORDER BY created_at ASC LIMIT $%d`, where, argN)
	args = append(args, limit+1)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []ReviewItem
	for rows.Next() {
		item, err := s.scanReviewItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	result := &ReviewQueueResult{Total: total}
	if len(items) > limit {
		result.Items = items[:limit]
		result.NextCursor = items[limit-1].CreatedAt.Format(time.RFC3339Nano)
	} else {
		result.Items = items
	}

	// Count remaining pending items for this project.
	remainQuery := "SELECT COUNT(*) FROM review_items WHERE project_id = $1 AND status = 'pending'"
	if err := s.db.QueryRowContext(ctx, remainQuery, q.ProjectID).Scan(&result.Remaining); err != nil {
		return nil, err
	}

	return result, nil
}

// Decide applies a review decision to an undecided item of a project.
func (s *ReviewQueueStore) Decide(ctx context.Context, projectID, itemID string, req DecideRequest) error {
	status := ReviewItemApproved
	if req.Decision == "reject" {
		status = ReviewItemRejected
	}

	edits := "{}"
	if len(req.Edits) > 0 {
		edits = string(req.Edits)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := s.db.ExecContext(ctx,
		`UPDATE review_items SET status = $1, decided_by = $2, decided_at = $3, comment = $4, edits = $5
		 WHERE id = $6 AND project_id = $7 AND status IN ('pending', 'assigned')`,
		string(status), req.UserID, now, req.Comment, edits, itemID, projectID)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return refusal.Newf("review item %s not found or already decided", itemID)
	}
	return nil
}

// BatchDecide applies the same decision to the undecided items of a project
// among itemIDs, and returns the ids it decided. An id of another project, or
// of an item already decided, is skipped.
func (s *ReviewQueueStore) BatchDecide(ctx context.Context, projectID string, itemIDs []string, req DecideRequest) ([]string, error) {
	if len(itemIDs) == 0 {
		return nil, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	status := ReviewItemApproved
	if req.Decision == "reject" {
		status = ReviewItemRejected
	}

	edits := "{}"
	if len(req.Edits) > 0 {
		edits = string(req.Edits)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	var decided []string
	for _, id := range itemIDs {
		result, err := tx.ExecContext(ctx,
			`UPDATE review_items SET status = $1, decided_by = $2, decided_at = $3, comment = $4, edits = $5
			 WHERE id = $6 AND project_id = $7 AND status IN ('pending', 'assigned')`,
			string(status), req.UserID, now, req.Comment, edits, id, projectID)
		if err != nil {
			return nil, err
		}
		if affected, _ := result.RowsAffected(); affected > 0 {
			decided = append(decided, id)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return decided, nil
}

// Assign assigns an undecided review item of a project to a user.
func (s *ReviewQueueStore) Assign(ctx context.Context, projectID, itemID, userID string) error {
	result, err := s.db.ExecContext(ctx,
		`UPDATE review_items SET assigned_to = $1, status = 'assigned'
		 WHERE id = $2 AND project_id = $3 AND status IN ('pending', 'assigned')`,
		userID, itemID, projectID)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return refusal.Newf("review item %s not found or already decided", itemID)
	}
	return nil
}

// SplitItem removes specified occurrences from an existing item of a project
// and creates a new item in the same project with those occurrences.
func (s *ReviewQueueStore) SplitItem(ctx context.Context, projectID, itemID string, occurrenceBlockIDs []string) (*ReviewItem, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Load existing item.
	row := tx.QueryRowContext(ctx,
		`SELECT id, project_id, type, status, push_id, data, occurrences,
		 assigned_to, decided_by, decided_at, comment, edits, confidence, locale, created_at
		 FROM review_items WHERE id = $1 AND project_id = $2`, itemID, projectID)
	original, err := s.scanReviewItem(row)
	if err != nil {
		return nil, err
	}

	// Split occurrences.
	splitSet := make(map[string]bool, len(occurrenceBlockIDs))
	for _, bid := range occurrenceBlockIDs {
		splitSet[bid] = true
	}

	var keep, split []Occurrence
	for _, occ := range original.Occurrences {
		if splitSet[occ.BlockID] {
			split = append(split, occ)
		} else {
			keep = append(keep, occ)
		}
	}

	if len(split) == 0 || len(keep) == 0 {
		return nil, refusal.New("split must leave occurrences on both items")
	}

	// Update original.
	keepJSON, _ := json.Marshal(keep)
	if _, err := tx.ExecContext(ctx,
		`UPDATE review_items SET occurrences = $1 WHERE id = $2 AND project_id = $3`,
		string(keepJSON), itemID, projectID); err != nil {
		return nil, err
	}

	// Create new item.
	newItem := &ReviewItem{
		ID:          id.New(),
		ProjectID:   original.ProjectID,
		Type:        original.Type,
		Status:      ReviewItemPending,
		PushID:      original.PushID,
		Data:        original.Data,
		Occurrences: split,
		Confidence:  original.Confidence,
		Locale:      original.Locale,
		CreatedAt:   time.Now().UTC(),
	}

	splitJSON, _ := json.Marshal(split)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO review_items (id, project_id, type, status, push_id, data, occurrences,
		 assigned_to, decided_by, decided_at, comment, edits, confidence, locale, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, '', '', NULL, '', '{}', $8, $9, $10)`,
		newItem.ID, newItem.ProjectID, string(newItem.Type), string(newItem.Status),
		newItem.PushID, string(newItem.Data), string(splitJSON),
		newItem.Confidence, newItem.Locale,
		newItem.CreatedAt.UTC().Format(time.RFC3339Nano),
	); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return newItem, nil
}

// AddDNTEntry adds an entry to the do-not-translate list.
func (s *ReviewQueueStore) AddDNTEntry(ctx context.Context, projectID, text, entityType, locale, source string) error {
	return addDNTEntry(ctx, s.db, projectID, text, entityType, locale, source)
}

// addDNTEntry is AddDNTEntry on q, which is the pool or one transaction.
func addDNTEntry(ctx context.Context, q Runner, projectID, text, entityType, locale, source string) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO dnt_entries (project_id, text, entity_type, locale, source) VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
		projectID, text, entityType, locale, source)
	return err
}

// ListDNTEntries returns all DNT entries for a project.
func (s *ReviewQueueStore) ListDNTEntries(ctx context.Context, projectID string) ([]DNTEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT project_id, text, entity_type, locale, source, created_at FROM dnt_entries WHERE project_id = $1 ORDER BY text`,
		projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []DNTEntry
	for rows.Next() {
		var e DNTEntry
		if err := rows.Scan(&e.ProjectID, &e.Text, &e.EntityType, &e.Locale, &e.Source, &e.CreatedAt); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// DNTEntry represents a do-not-translate entry.
type DNTEntry struct {
	ProjectID  string    `json:"project_id"`
	Text       string    `json:"text"`
	EntityType string    `json:"entity_type,omitempty"`
	Locale     string    `json:"locale"`
	Source     string    `json:"source"`
	CreatedAt  time.Time `json:"created_at"`
}

// ---------------------------------------------------------------------------
// Scan helpers
// ---------------------------------------------------------------------------

func (s *ReviewQueueStore) scanReviewItem(row scanner) (*ReviewItem, error) {
	var item ReviewItem
	var typ, status, pushID, occJSON, assignedTo, decidedBy, comment, editsStr, locale string
	var data string
	var decidedAt sql.NullTime

	err := row.Scan(
		&item.ID, &item.ProjectID, &typ, &status, &pushID,
		&data, &occJSON, &assignedTo, &decidedBy, &decidedAt,
		&comment, &editsStr, &item.Confidence, &locale, &item.CreatedAt,
	)
	if err != nil {
		return nil, err
	}

	item.Type = ReviewItemType(typ)
	item.Status = ReviewItemStatus(status)
	item.PushID = pushID
	item.Data = json.RawMessage(data)
	item.AssignedTo = assignedTo
	item.DecidedBy = decidedBy
	item.Comment = comment
	item.Locale = locale

	if decidedAt.Valid {
		t := decidedAt.Time.UTC()
		item.DecidedAt = &t
	}
	if editsStr != "" && editsStr != "{}" {
		item.Edits = json.RawMessage(editsStr)
	}

	// occurrences is NOT NULL DEFAULT '[]', but the column permits an empty
	// string, so a row written before the default arrived is not corruption.
	if occJSON != "" {
		if err := json.Unmarshal([]byte(occJSON), &item.Occurrences); err != nil {
			return nil, fmt.Errorf("review item %s: unmarshal occurrences: %w", item.ID, err)
		}
	}

	return &item, nil
}
