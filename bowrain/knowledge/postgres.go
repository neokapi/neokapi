package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/storage"
	pgterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/core/id"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// PostgresKnowledgeStore implements knowledge.Store using PostgreSQL. The
// platform runs exclusively on PostgreSQL, so this is the only Store backend;
// there is no SQLite or in-memory variant. All methods are workspace-scoped.
//
// IDs and timestamps follow the surrounding store conventions: a store-assigned
// ID is generated with core/id.New when the caller leaves it empty, and zero
// timestamps are stamped with the current time. The change-set state machine is
// enforced by validating every status transition through the pure
// ValidateStatusTransition before any write.
type PostgresKnowledgeStore struct {
	db *storage.PgDB
	// tx is the transition this store was bound into, or nil for the pool. A
	// push proposes governed terminology edits in the same transaction as its
	// content, so the same store runs either way (see Bind).
	tx storage.Runner
}

// Bind returns this store with its statements directed at tx, for a caller
// that owns the transaction and is putting more than one store in it. A write
// through the bound store neither begins nor commits: it runs on tx, and the
// owner commits or rolls back. The receiver is left alone.
func (s *PostgresKnowledgeStore) Bind(tx storage.Runner) *PostgresKnowledgeStore {
	bound := *s
	bound.tx = tx
	return &bound
}

// run is where this store's statements go.
func (s *PostgresKnowledgeStore) run() storage.Runner {
	if s.tx != nil {
		return s.tx
	}
	return s.db
}

// begin opens the transaction one write runs in: the bound transition, which
// its owner commits, or a transaction of its own on the pool.
func (s *PostgresKnowledgeStore) begin(ctx context.Context) (storage.WriteTx, error) {
	if s.tx != nil {
		return storage.Within(s.tx), nil
	}
	return s.db.BeginTx(ctx, nil)
}

// NewPostgresKnowledgeStore creates a PostgreSQL-backed knowledge store and
// applies the baseline schema under the knowledge_schema_migrations namespace.
func NewPostgresKnowledgeStore(db *storage.PgDB) (*PostgresKnowledgeStore, error) {
	if err := storage.MigratePostgresNS(db, "knowledge_schema_migrations", Migrations); err != nil {
		return nil, fmt.Errorf("knowledge migration: %w", err)
	}
	return &PostgresKnowledgeStore{db: db}, nil
}

// Close is a no-op; the caller owns the database connection.
func (s *PostgresKnowledgeStore) Close() error {
	return nil
}

// scanner is an alias for storage.Scanner, satisfied by *sql.Row and *sql.Rows.
type scanner = storage.Scanner

// ---------------------------------------------------------------------------
// Markets
// ---------------------------------------------------------------------------

func (s *PostgresKnowledgeStore) CreateMarket(ctx context.Context, m *Market) error {
	if m.ID == "" {
		m.ID = id.New()
	}
	now := time.Now().UTC()
	if m.CreatedAt.IsZero() {
		m.CreatedAt = now
	}
	m.UpdatedAt = now
	m.Revision = storage.NewRevision()

	locales, err := json.Marshal(m.Locales)
	if err != nil {
		return fmt.Errorf("marshal locales: %w", err)
	}

	_, err = s.run().ExecContext(ctx,
		`INSERT INTO kg_markets (workspace_id, id, name, description, locales, created_at, updated_at, revision)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		m.WorkspaceID, m.ID, m.Name, m.Description, string(locales), m.CreatedAt, m.UpdatedAt, m.Revision)
	if err != nil {
		return fmt.Errorf("insert market: %w", err)
	}
	return nil
}

func (s *PostgresKnowledgeStore) GetMarket(ctx context.Context, workspaceID, marketID string) (*Market, error) {
	row := s.run().QueryRowContext(ctx,
		`SELECT workspace_id, id, name, description, locales, created_at, updated_at, revision
		 FROM kg_markets WHERE workspace_id = $1 AND id = $2`, workspaceID, marketID)
	return scanMarket(row)
}

func (s *PostgresKnowledgeStore) UpdateMarket(ctx context.Context, m *Market, base string) error {
	locales, err := json.Marshal(m.Locales)
	if err != nil {
		return fmt.Errorf("marshal locales: %w", err)
	}
	now := time.Now().UTC()
	next := storage.NewRevision()

	// The check and the write are one statement, so two writers based on the
	// same revision cannot both succeed.
	res, err := s.run().ExecContext(ctx,
		`UPDATE kg_markets SET name = $1, description = $2, locales = $3, updated_at = $4, revision = $5
		 WHERE workspace_id = $6 AND id = $7 AND revision = $8`,
		m.Name, m.Description, string(locales), now, next, m.WorkspaceID, m.ID, base)
	if err != nil {
		return fmt.Errorf("update market: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update market: %w", err)
	}
	if n == 0 {
		if _, err := s.GetMarket(ctx, m.WorkspaceID, m.ID); err != nil {
			return err
		}
		return storage.ErrStale
	}
	m.UpdatedAt = now
	m.Revision = next
	return nil
}

func (s *PostgresKnowledgeStore) DeleteMarketAt(ctx context.Context, workspaceID, marketID, base string) error {
	res, err := s.run().ExecContext(ctx,
		`DELETE FROM kg_markets WHERE workspace_id = $1 AND id = $2 AND revision = $3`, workspaceID, marketID, base)
	if err != nil {
		return fmt.Errorf("delete market: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete market: %w", err)
	}
	if n > 0 {
		return nil
	}
	if _, err := s.GetMarket(ctx, workspaceID, marketID); err != nil {
		return err
	}
	return storage.ErrStale
}

func (s *PostgresKnowledgeStore) ListMarkets(ctx context.Context, workspaceID string) ([]*Market, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT workspace_id, id, name, description, locales, created_at, updated_at, revision
		 FROM kg_markets WHERE workspace_id = $1 ORDER BY name`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list markets: %w", err)
	}
	defer rows.Close()

	var result []*Market
	for rows.Next() {
		m, err := scanMarket(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

func scanMarket(row scanner) (*Market, error) {
	var m Market
	var localesJSON []byte
	err := row.Scan(&m.WorkspaceID, &m.ID, &m.Name, &m.Description, &localesJSON, &m.CreatedAt, &m.UpdatedAt, &m.Revision)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrMarketNotFound
		}
		return nil, fmt.Errorf("scan market: %w", err)
	}
	if len(localesJSON) > 0 {
		if err := json.Unmarshal(localesJSON, &m.Locales); err != nil {
			return nil, fmt.Errorf("unmarshal locales: %w", err)
		}
	}
	m.CreatedAt = m.CreatedAt.UTC()
	m.UpdatedAt = m.UpdatedAt.UTC()
	return &m, nil
}

// ---------------------------------------------------------------------------
// Observations
// ---------------------------------------------------------------------------

func (s *PostgresKnowledgeStore) AddObservation(ctx context.Context, o *Observation) error {
	if o.ID == "" {
		o.ID = id.New()
	}
	if o.CreatedAt.IsZero() {
		o.CreatedAt = time.Now().UTC()
	}

	_, err := s.run().ExecContext(ctx,
		`INSERT INTO kg_observations (workspace_id, id, concept_id, kind, quote, source, url, locale, market, note, created_by, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		o.WorkspaceID, o.ID, o.ConceptID, string(o.Kind), o.Quote, o.Source, o.URL,
		string(o.Locale), o.Market, o.Note, o.CreatedBy, o.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert observation: %w", err)
	}
	return nil
}

func (s *PostgresKnowledgeStore) DeleteObservation(ctx context.Context, workspaceID, conceptID, observationID string) error {
	res, err := s.run().ExecContext(ctx,
		`DELETE FROM kg_observations WHERE workspace_id = $1 AND concept_id = $2 AND id = $3`,
		workspaceID, conceptID, observationID)
	if err != nil {
		return fmt.Errorf("delete observation: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("observation %s not found: %w", observationID, sql.ErrNoRows)
	}
	return nil
}

func (s *PostgresKnowledgeStore) ListObservationsByConcept(ctx context.Context, workspaceID, conceptID string) ([]*Observation, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT workspace_id, id, concept_id, kind, quote, source, url, locale, market, note, created_by, created_at
		 FROM kg_observations WHERE workspace_id = $1 AND concept_id = $2
		 ORDER BY created_at DESC, id`, workspaceID, conceptID)
	if err != nil {
		return nil, fmt.Errorf("list observations: %w", err)
	}
	defer rows.Close()

	var result []*Observation
	for rows.Next() {
		o, err := scanObservation(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, o)
	}
	return result, rows.Err()
}

func scanObservation(row scanner) (*Observation, error) {
	var o Observation
	var kind string
	err := row.Scan(&o.WorkspaceID, &o.ID, &o.ConceptID, &kind, &o.Quote, &o.Source,
		&o.URL, &o.Locale, &o.Market, &o.Note, &o.CreatedBy, &o.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("observation not found")
		}
		return nil, fmt.Errorf("scan observation: %w", err)
	}
	o.Kind = ObservationKind(kind)
	o.CreatedAt = o.CreatedAt.UTC()
	return &o, nil
}

// ---------------------------------------------------------------------------
// Comments
// ---------------------------------------------------------------------------

func (s *PostgresKnowledgeStore) AddComment(ctx context.Context, c *Comment) error {
	if c.ID == "" {
		c.ID = id.New()
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC()
	}

	_, err := s.run().ExecContext(ctx,
		`INSERT INTO kg_comments (workspace_id, id, concept_id, parent_id, changeset_id, body, author, created_at, resolved)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		c.WorkspaceID, c.ID, c.ConceptID, c.ParentID, c.ChangesetID, c.Body, c.Author, c.CreatedAt, c.Resolved)
	if err != nil {
		return fmt.Errorf("insert comment: %w", err)
	}
	return nil
}

func (s *PostgresKnowledgeStore) DeleteComment(ctx context.Context, workspaceID, conceptID, commentID string) error {
	res, err := s.run().ExecContext(ctx,
		`DELETE FROM kg_comments WHERE workspace_id = $1 AND concept_id = $2 AND id = $3`,
		workspaceID, conceptID, commentID)
	if err != nil {
		return fmt.Errorf("delete comment: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("comment %s not found: %w", commentID, sql.ErrNoRows)
	}
	return nil
}

func (s *PostgresKnowledgeStore) ResolveComment(ctx context.Context, workspaceID, conceptID, commentID string, resolved bool) error {
	res, err := s.run().ExecContext(ctx,
		`UPDATE kg_comments SET resolved = $1 WHERE workspace_id = $2 AND concept_id = $3 AND id = $4`,
		resolved, workspaceID, conceptID, commentID)
	if err != nil {
		return fmt.Errorf("resolve comment: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("comment %s not found: %w", commentID, sql.ErrNoRows)
	}
	return nil
}

func (s *PostgresKnowledgeStore) ListCommentsByConcept(ctx context.Context, workspaceID, conceptID string) ([]*Comment, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT workspace_id, id, concept_id, parent_id, changeset_id, body, author, created_at, resolved
		 FROM kg_comments WHERE workspace_id = $1 AND concept_id = $2
		 ORDER BY created_at, id`, workspaceID, conceptID)
	if err != nil {
		return nil, fmt.Errorf("list comments by concept: %w", err)
	}
	return collectComments(rows)
}

func (s *PostgresKnowledgeStore) ListCommentsByChangeset(ctx context.Context, workspaceID, changesetID string) ([]*Comment, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT workspace_id, id, concept_id, parent_id, changeset_id, body, author, created_at, resolved
		 FROM kg_comments WHERE workspace_id = $1 AND changeset_id = $2
		 ORDER BY created_at, id`, workspaceID, changesetID)
	if err != nil {
		return nil, fmt.Errorf("list comments by changeset: %w", err)
	}
	return collectComments(rows)
}

func collectComments(rows *sql.Rows) ([]*Comment, error) {
	defer rows.Close()
	var result []*Comment
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

func scanComment(row scanner) (*Comment, error) {
	var c Comment
	err := row.Scan(&c.WorkspaceID, &c.ID, &c.ConceptID, &c.ParentID, &c.ChangesetID,
		&c.Body, &c.Author, &c.CreatedAt, &c.Resolved)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("comment not found")
		}
		return nil, fmt.Errorf("scan comment: %w", err)
	}
	c.CreatedAt = c.CreatedAt.UTC()
	return &c, nil
}

// ---------------------------------------------------------------------------
// Concept revisions
// ---------------------------------------------------------------------------

// AddRevision appends an immutable revision snapshot. When the caller supplies a
// positive Rev it is honored and the (workspace_id, concept_id, rev) primary key
// guards against duplicates; when Rev is zero the next revision is assigned as
// MAX(rev)+1 under a per-concept advisory lock, which serializes concurrent
// auto-numbered inserts so two writers cannot both read the same MAX and collide
// on the primary key. (concept_id has no parent row to lock FOR UPDATE — it is
// plain TEXT, not a foreign key — so the lock is taken on a hash of the concept,
// matching the audit-chain pattern in event/audit.go.)
func (s *PostgresKnowledgeStore) AddRevision(ctx context.Context, r *ConceptRevision) error {
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	snapshot := string(r.Snapshot)
	if snapshot == "" {
		snapshot = "null"
	}

	if r.Rev > 0 {
		_, err := s.run().ExecContext(ctx,
			`INSERT INTO kg_concept_revisions (workspace_id, concept_id, rev, snapshot, summary, actor, changeset_id, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			r.WorkspaceID, r.ConceptID, r.Rev, snapshot, r.Summary, r.Actor, r.ChangesetID, r.CreatedAt)
		if err != nil {
			return fmt.Errorf("insert concept revision: %w", err)
		}
		return nil
	}

	tx, err := s.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin revision tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Serialize concurrent auto-numbered inserts for this concept so the
	// MAX(rev)+1 read-then-insert below cannot race into a duplicate rev.
	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('kg_concept_revisions'), hashtext($1))`,
		r.WorkspaceID+"\x1e"+r.ConceptID); err != nil {
		return fmt.Errorf("acquire revision lock: %w", err)
	}

	var next int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(rev), 0) + 1 FROM kg_concept_revisions WHERE workspace_id = $1 AND concept_id = $2`,
		r.WorkspaceID, r.ConceptID).Scan(&next); err != nil {
		return fmt.Errorf("compute next revision: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO kg_concept_revisions (workspace_id, concept_id, rev, snapshot, summary, actor, changeset_id, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		r.WorkspaceID, r.ConceptID, next, snapshot, r.Summary, r.Actor, r.ChangesetID, r.CreatedAt); err != nil {
		return fmt.Errorf("insert concept revision: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit revision: %w", err)
	}
	r.Rev = next
	return nil
}

func (s *PostgresKnowledgeStore) ListRevisions(ctx context.Context, workspaceID, conceptID string) ([]*ConceptRevision, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT workspace_id, concept_id, rev, snapshot, summary, actor, changeset_id, created_at
		 FROM kg_concept_revisions WHERE workspace_id = $1 AND concept_id = $2
		 ORDER BY rev`, workspaceID, conceptID)
	if err != nil {
		return nil, fmt.Errorf("list revisions: %w", err)
	}
	defer rows.Close()

	var result []*ConceptRevision
	for rows.Next() {
		r, err := scanRevision(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

// RevisionsOf implements Store.
func (s *PostgresKnowledgeStore) RevisionsOf(ctx context.Context, workspaceID string, conceptIDs []string) (map[string][]*ConceptRevision, error) {
	out := make(map[string][]*ConceptRevision, len(conceptIDs))
	if len(conceptIDs) == 0 {
		return out, nil
	}
	rows, err := s.run().QueryContext(ctx,
		`SELECT workspace_id, concept_id, rev, snapshot, summary, actor, changeset_id, created_at
		 FROM kg_concept_revisions WHERE workspace_id = $1 AND concept_id = ANY($2)
		 ORDER BY concept_id, rev`, workspaceID, conceptIDs)
	if err != nil {
		return nil, fmt.Errorf("list the revisions of concepts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRevision(rows)
		if err != nil {
			return nil, err
		}
		out[r.ConceptID] = append(out[r.ConceptID], r)
	}
	return out, rows.Err()
}

func (s *PostgresKnowledgeStore) LatestRev(ctx context.Context, workspaceID, conceptID string) (int64, error) {
	var rev int64
	err := s.run().QueryRowContext(ctx,
		`SELECT COALESCE(MAX(rev), 0) FROM kg_concept_revisions WHERE workspace_id = $1 AND concept_id = $2`,
		workspaceID, conceptID).Scan(&rev)
	if err != nil {
		return 0, fmt.Errorf("latest revision: %w", err)
	}
	return rev, nil
}

func (s *PostgresKnowledgeStore) LatestRevisions(ctx context.Context, workspaceID string) (map[string]*ConceptRevision, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT DISTINCT ON (concept_id) workspace_id, concept_id, rev, snapshot, summary, actor, changeset_id, created_at
		 FROM kg_concept_revisions WHERE workspace_id = $1
		 ORDER BY concept_id, rev DESC`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("latest revisions: %w", err)
	}
	defer rows.Close()
	out := map[string]*ConceptRevision{}
	for rows.Next() {
		r, err := scanRevision(rows)
		if err != nil {
			return nil, err
		}
		out[r.ConceptID] = r
	}
	return out, rows.Err()
}

func scanRevision(row scanner) (*ConceptRevision, error) {
	var r ConceptRevision
	var snapshot []byte
	err := row.Scan(&r.WorkspaceID, &r.ConceptID, &r.Rev, &snapshot, &r.Summary, &r.Actor, &r.ChangesetID, &r.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("concept revision not found")
		}
		return nil, fmt.Errorf("scan concept revision: %w", err)
	}
	if len(snapshot) > 0 {
		r.Snapshot = json.RawMessage(snapshot)
	}
	r.CreatedAt = r.CreatedAt.UTC()
	return &r, nil
}

// ---------------------------------------------------------------------------
// Change-sets
// ---------------------------------------------------------------------------

func (s *PostgresKnowledgeStore) CreateChangeSet(ctx context.Context, cs *ChangeSet) error {
	if err := cs.CheckOrigin(); err != nil {
		return err
	}
	if cs.ID == "" {
		cs.ID = id.New()
	}
	now := time.Now().UTC()
	if cs.CreatedAt.IsZero() {
		cs.CreatedAt = now
	}
	cs.UpdatedAt = now
	if cs.Status == "" {
		cs.Status = ChangeSetDraft
	}

	_, err := s.run().ExecContext(ctx,
		`INSERT INTO kg_changesets (workspace_id, id, name, description, status, origin, created_by, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		cs.WorkspaceID, cs.ID, cs.Name, cs.Description, string(cs.Status), cs.Origin, cs.CreatedBy, cs.CreatedAt, cs.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert change-set: %w", err)
	}
	return nil
}

func (s *PostgresKnowledgeStore) GetChangeSet(ctx context.Context, workspaceID, changesetID string) (*ChangeSet, error) {
	row := s.run().QueryRowContext(ctx,
		`SELECT `+changeSetColumns+`
		 FROM kg_changesets WHERE workspace_id = $1 AND id = $2`, workspaceID, changesetID)
	return scanChangeSet(row)
}

func (s *PostgresKnowledgeStore) ListChangeSets(ctx context.Context, workspaceID string, status ChangeSetStatus) ([]*ChangeSet, error) {
	const cols = changeSetColumns

	var rows *sql.Rows
	var err error
	if status == "" {
		rows, err = s.run().QueryContext(ctx,
			`SELECT `+cols+` FROM kg_changesets WHERE workspace_id = $1 ORDER BY created_at DESC, id`, workspaceID)
	} else {
		rows, err = s.run().QueryContext(ctx,
			`SELECT `+cols+` FROM kg_changesets WHERE workspace_id = $1 AND status = $2 ORDER BY created_at DESC, id`,
			workspaceID, string(status))
	}
	if err != nil {
		return nil, fmt.Errorf("list change-sets: %w", err)
	}
	defer rows.Close()

	var result []*ChangeSet
	for rows.Next() {
		cs, err := scanChangeSet(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, cs)
	}
	return result, rows.Err()
}

func (s *PostgresKnowledgeStore) UpdateChangeSet(ctx context.Context, cs *ChangeSet) error {
	cs.UpdatedAt = time.Now().UTC()
	res, err := s.run().ExecContext(ctx,
		`UPDATE kg_changesets SET name = $1, description = $2, updated_at = $3
		 WHERE workspace_id = $4 AND id = $5`,
		cs.Name, cs.Description, cs.UpdatedAt, cs.WorkspaceID, cs.ID)
	if err != nil {
		return fmt.Errorf("update change-set: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update change-set rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("change-set %s not found", cs.ID)
	}
	return nil
}

func (s *PostgresKnowledgeStore) SetChangeSetStatus(ctx context.Context, workspaceID, changesetID string, to ChangeSetStatus) error {
	if to == ChangeSetMerged {
		return errors.New("use SetMergeResult to merge a change-set, not SetChangeSetStatus")
	}

	tx, err := s.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin status tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var fromStr string
	err = tx.QueryRowContext(ctx,
		`SELECT status FROM kg_changesets WHERE workspace_id = $1 AND id = $2 FOR UPDATE`,
		workspaceID, changesetID).Scan(&fromStr)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("change-set %s not found: %w", changesetID, err)
	}
	if err != nil {
		return fmt.Errorf("load change-set status: %w", err)
	}

	from := ChangeSetStatus(fromStr)
	if err := ValidateStatusTransition(from, to); err != nil {
		return err
	}

	now := time.Now().UTC()
	if from == ChangeSetDraft && to == ChangeSetInReview {
		_, err = tx.ExecContext(ctx,
			`UPDATE kg_changesets SET status = $1, submitted_at = $2, updated_at = $2
			 WHERE workspace_id = $3 AND id = $4`,
			string(to), now, workspaceID, changesetID)
	} else {
		_, err = tx.ExecContext(ctx,
			`UPDATE kg_changesets SET status = $1, updated_at = $2
			 WHERE workspace_id = $3 AND id = $4`,
			string(to), now, workspaceID, changesetID)
	}
	if err != nil {
		return fmt.Errorf("update change-set status: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit change-set status: %w", err)
	}
	return nil
}

func (s *PostgresKnowledgeStore) SetMergeResult(ctx context.Context, workspaceID, changesetID, mergedBy string, mergedAt time.Time) error {
	if mergedAt.IsZero() {
		mergedAt = time.Now().UTC()
	} else {
		mergedAt = mergedAt.UTC()
	}

	tx, err := s.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin merge tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var fromStr string
	err = tx.QueryRowContext(ctx,
		`SELECT status FROM kg_changesets WHERE workspace_id = $1 AND id = $2 FOR UPDATE`,
		workspaceID, changesetID).Scan(&fromStr)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("change-set %s not found", changesetID)
	}
	if err != nil {
		return fmt.Errorf("load change-set status: %w", err)
	}

	if err := ValidateStatusTransition(ChangeSetStatus(fromStr), ChangeSetMerged); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE kg_changesets SET status = $1, merged_by = $2, merged_at = $3, updated_at = $3
		 WHERE workspace_id = $4 AND id = $5`,
		string(ChangeSetMerged), mergedBy, mergedAt, workspaceID, changesetID); err != nil {
		return fmt.Errorf("update merge result: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit merge result: %w", err)
	}
	return nil
}

// changeSetColumns is the SELECT list scanChangeSet expects, in order.
const changeSetColumns = `workspace_id, id, name, description, status, origin, superseded_by, created_by, created_at, updated_at, submitted_at, merged_at, merged_by, impact_summary`

// changeSetColumnsC is changeSetColumns qualified with the "c" alias, for the
// joined queries. Derived rather than spelled twice so the two cannot drift.
var changeSetColumnsC = qualifyColumns("c", changeSetColumns)

// qualifyColumns prefixes every column in a comma-separated list with alias.
func qualifyColumns(alias, cols string) string {
	parts := strings.Split(cols, ", ")
	for i, p := range parts {
		parts[i] = alias + "." + p
	}
	return strings.Join(parts, ", ")
}

// ListChangeSetSummaries returns the workspace's change-sets with each one's op
// count, from a single grouped join.
func (s *PostgresKnowledgeStore) ListChangeSetSummaries(ctx context.Context, workspaceID string, status ChangeSetStatus) ([]*ChangeSetSummary, error) {
	// Constant skeleton + $N placeholders only; every value binds through args.
	const skeleton = `SELECT %s, COALESCE(o.n, 0)
		FROM kg_changesets c
		LEFT JOIN (
			SELECT changeset_id, COUNT(*) AS n FROM kg_changeset_ops
			WHERE workspace_id = $1 GROUP BY changeset_id
		) o ON o.changeset_id = c.id
		WHERE c.workspace_id = $1%s
		ORDER BY c.created_at DESC, c.id`

	args := []any{workspaceID}
	statusFilter := ""
	if status != "" {
		statusFilter = " AND c.status = $2"
		args = append(args, string(status))
	}

	rows, err := s.run().QueryContext(ctx, fmt.Sprintf(skeleton, changeSetColumnsC, statusFilter), args...)
	if err != nil {
		return nil, fmt.Errorf("list change-set summaries: %w", err)
	}
	defer rows.Close()

	var result []*ChangeSetSummary
	for rows.Next() {
		var opsCount int
		cs, err := scanChangeSet(rows, &opsCount)
		if err != nil {
			return nil, err
		}
		result = append(result, &ChangeSetSummary{ChangeSet: cs, OpsCount: opsCount})
	}
	return result, rows.Err()
}

// ListOpenChanges reads the open change-sets with their authors. See
// Store.ListOpenChanges.
func (s *PostgresKnowledgeStore) ListOpenChanges(ctx context.Context, workspaceID string) ([]OpenChange, error) {
	rows, err := s.run().QueryContext(ctx, `SELECT `+changeSetColumnsC+`, COALESCE(o.n, 0), COALESCE(o.authors, ''), COALESCE(o.releases, FALSE)
		FROM kg_changesets c
		LEFT JOIN (
			SELECT changeset_id, COUNT(*) AS n,
			       string_agg(DISTINCT created_by, ',' ORDER BY created_by) FILTER (WHERE created_by <> '') AS authors,
			       bool_or(op = $5) AS releases
			FROM kg_changeset_ops WHERE workspace_id = $1 GROUP BY changeset_id
		) o ON o.changeset_id = c.id
		WHERE c.workspace_id = $1 AND c.status IN ($2, $3, $4)
		ORDER BY COALESCE(c.submitted_at, c.created_at), c.id`,
		workspaceID, string(ChangeSetDraft), string(ChangeSetInReview), string(ChangeSetApproved), string(OpLogRelease))
	if err != nil {
		return nil, fmt.Errorf("list open changes: %w", err)
	}
	defer rows.Close()
	var out []OpenChange
	for rows.Next() {
		var n int
		var authors string
		var releases bool
		cs, err := scanChangeSet(rows, &n, &authors, &releases)
		if err != nil {
			return nil, err
		}
		by := coreprofile.SplitMembers(authors)
		if cs.CreatedBy != "" && !slices.Contains(by, cs.CreatedBy) {
			by = append(by, cs.CreatedBy)
		}
		out = append(out, OpenChange{ChangeSet: cs, OpsCount: n, Authors: by, Releases: releases})
	}
	return out, rows.Err()
}

// CountChangeSetsByStatus groups the workspace's change-sets by status.
func (s *PostgresKnowledgeStore) CountChangeSetsByStatus(ctx context.Context, workspaceID string) (map[ChangeSetStatus]int, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT status, COUNT(*) FROM kg_changesets WHERE workspace_id = $1 GROUP BY status`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("count change-sets by status: %w", err)
	}
	defer rows.Close()

	out := map[ChangeSetStatus]int{}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, fmt.Errorf("scan change-set status count: %w", err)
		}
		out[ChangeSetStatus(status)] = n
	}
	return out, rows.Err()
}

// SetChangeSetImpact writes the blast-radius summary onto a change-set, leaving
// every other column — UpdatedAt included — untouched.
func (s *PostgresKnowledgeStore) SetChangeSetImpact(ctx context.Context, workspaceID, changesetID string, summary *ImpactSummary) error {
	var payload any
	if summary != nil {
		b, err := json.Marshal(storedSummary{ImpactSummary: *summary, Places: summary.Places})
		if err != nil {
			return fmt.Errorf("marshal impact summary: %w", err)
		}
		payload = string(b)
	}
	res, err := s.run().ExecContext(ctx,
		`UPDATE kg_changesets SET impact_summary = $1 WHERE workspace_id = $2 AND id = $3`,
		payload, workspaceID, changesetID)
	if err != nil {
		return fmt.Errorf("set change-set impact: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set change-set impact rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("change-set %s not found", changesetID)
	}
	return nil
}

// ListOpenChangeSetsByOrigin returns the workspace's undecided (draft or
// in-review) change-sets carrying the given origin, oldest first.
func (s *PostgresKnowledgeStore) ListOpenChangeSetsByOrigin(ctx context.Context, workspaceID, origin string) ([]*ChangeSet, error) {
	if origin == "" {
		return nil, nil
	}
	rows, err := s.run().QueryContext(ctx,
		`SELECT `+changeSetColumns+` FROM kg_changesets
		 WHERE workspace_id = $1 AND origin = $2 AND status IN ('draft', 'in_review')
		 ORDER BY created_at, id`, workspaceID, origin)
	if err != nil {
		return nil, fmt.Errorf("list change-sets by origin: %w", err)
	}
	defer rows.Close()
	var result []*ChangeSet
	for rows.Next() {
		cs, err := scanChangeSet(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, cs)
	}
	return result, rows.Err()
}

// SupersedeChangeSet moves an undecided change-set to superseded and records
// its successor, atomically and transition-checked.
func (s *PostgresKnowledgeStore) SupersedeChangeSet(ctx context.Context, workspaceID, changesetID, successorID string) error {
	tx, err := s.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin supersede: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var current string
	if err := tx.QueryRowContext(ctx,
		`SELECT status FROM kg_changesets WHERE workspace_id = $1 AND id = $2 FOR UPDATE`,
		workspaceID, changesetID).Scan(&current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("change-set not found")
		}
		return fmt.Errorf("lock change-set: %w", err)
	}
	if err := ValidateStatusTransition(ChangeSetStatus(current), ChangeSetSuperseded); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE kg_changesets SET status = $3, superseded_by = $4, updated_at = NOW()
		 WHERE workspace_id = $1 AND id = $2`,
		workspaceID, changesetID, string(ChangeSetSuperseded), successorID); err != nil {
		return fmt.Errorf("supersede change-set: %w", err)
	}
	return tx.Commit()
}

// scanChangeSet reads one changeSetColumns row. extra receives any trailing
// columns a joined query selected beyond the change-set itself.
func scanChangeSet(row scanner, extra ...any) (*ChangeSet, error) {
	var cs ChangeSet
	var status string
	var submittedAt, mergedAt sql.NullTime
	var impact []byte
	dest := []any{&cs.WorkspaceID, &cs.ID, &cs.Name, &cs.Description, &status,
		&cs.Origin, &cs.SupersededBy,
		&cs.CreatedBy, &cs.CreatedAt, &cs.UpdatedAt, &submittedAt, &mergedAt, &cs.MergedBy, &impact}
	err := row.Scan(append(dest, extra...)...)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("change-set not found: %w", err)
		}
		return nil, fmt.Errorf("scan change-set: %w", err)
	}
	if len(impact) > 0 {
		var sum storedSummary
		if err := json.Unmarshal(impact, &sum); err != nil {
			return nil, fmt.Errorf("decode change-set impact summary: %w", err)
		}
		cs.Impact = &sum.ImpactSummary
		cs.Impact.Places = sum.Places
	}
	cs.Status = ChangeSetStatus(status)
	cs.CreatedAt = cs.CreatedAt.UTC()
	cs.UpdatedAt = cs.UpdatedAt.UTC()
	if submittedAt.Valid {
		t := submittedAt.Time.UTC()
		cs.SubmittedAt = &t
	}
	if mergedAt.Valid {
		t := mergedAt.Time.UTC()
		cs.MergedAt = &t
	}
	return &cs, nil
}

// ---------------------------------------------------------------------------
// Change-set ops
// ---------------------------------------------------------------------------

// AppendOp assigns the next Seq within the change-set and persists the op; any
// Seq the caller set is ignored. It locks the parent change-set row FOR UPDATE
// before reading MAX(seq)+1, so concurrent appends to the same change-set
// serialize and cannot both read the same MAX and collide on the
// (workspace_id, changeset_id, seq) primary key.
func (s *PostgresKnowledgeStore) AppendOp(ctx context.Context, op *ChangeSetOp) error {
	if op.CreatedAt.IsZero() {
		op.CreatedAt = time.Now().UTC()
	}
	payload := string(op.Payload)
	if payload == "" {
		payload = "null"
	}

	tx, err := s.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin op tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockDraft(ctx, tx, op.WorkspaceID, op.ChangesetID); err != nil {
		return err
	}

	var next int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) + 1 FROM kg_changeset_ops WHERE workspace_id = $1 AND changeset_id = $2`,
		op.WorkspaceID, op.ChangesetID).Scan(&next); err != nil {
		return fmt.Errorf("compute next op seq: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO kg_changeset_ops (workspace_id, changeset_id, seq, op, payload, base_rev, created_by, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		op.WorkspaceID, op.ChangesetID, next, string(op.Op), payload, op.BaseRev, op.CreatedBy, op.CreatedAt); err != nil {
		return fmt.Errorf("insert changeset op: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit changeset op: %w", err)
	}
	op.Seq = next
	return nil
}

// RenewRelease replaces what the release at seq of an open change-set says it
// changes with what the server works out now. The operations it releases stay
// the same. An approval names what it was shown, so none covers the new text by
// accident.
func (s *PostgresKnowledgeStore) RenewRelease(ctx context.Context, workspaceID, changesetID string, seq int64, r LogReleasePayload) error {
	payload, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("render a release: %w", err)
	}
	if _, err := s.run().ExecContext(ctx,
		`UPDATE kg_changeset_ops o SET payload = $4
		 FROM kg_changesets c
		 WHERE o.workspace_id = $1 AND o.changeset_id = $2 AND o.seq = $3 AND o.op = $5
		   AND c.workspace_id = o.workspace_id AND c.id = o.changeset_id AND c.status IN ($6, $7, $8)`,
		workspaceID, changesetID, seq, string(payload), string(OpLogRelease),
		string(ChangeSetDraft), string(ChangeSetInReview), string(ChangeSetApproved)); err != nil {
		return fmt.Errorf("renew a release: %w", err)
	}
	return nil
}

// lockDraft locks a change-set for an edit of its operations, which only a
// draft takes: what a reviewer reads and approves stays as it is.
func lockDraft(ctx context.Context, tx storage.Runner, workspaceID, changesetID string) error {
	status, err := lockChangeSet(ctx, tx, workspaceID, changesetID)
	if err == nil && status != ChangeSetDraft {
		err = refusal.Newf("the edits of a change are changed while it is a draft only (it is %q)", status)
	}
	return err
}

func lockChangeSet(ctx context.Context, tx storage.Runner, workspaceID, changesetID string) (ChangeSetStatus, error) {
	var status ChangeSetStatus
	err := tx.QueryRowContext(ctx,
		`SELECT status FROM kg_changesets WHERE workspace_id = $1 AND id = $2 FOR UPDATE`,
		workspaceID, changesetID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("change-set %s not found", changesetID)
	}
	if err != nil {
		return "", fmt.Errorf("lock change-set: %w", err)
	}
	return status, nil
}

func (s *PostgresKnowledgeStore) RemoveOp(ctx context.Context, workspaceID, changesetID string, seq int64) error {
	tx, err := s.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin op tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockDraft(ctx, tx, workspaceID, changesetID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`DELETE FROM kg_changeset_ops WHERE workspace_id = $1 AND changeset_id = $2 AND seq = $3`,
		workspaceID, changesetID, seq)
	if err != nil {
		return fmt.Errorf("delete changeset op: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("change-set op %s/%d not found: %w", changesetID, seq, sql.ErrNoRows)
	}
	return tx.Commit()
}

func (s *PostgresKnowledgeStore) ListOps(ctx context.Context, workspaceID, changesetID string) ([]*ChangeSetOp, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT workspace_id, changeset_id, seq, op, payload, base_rev, created_by, created_at
		 FROM kg_changeset_ops WHERE workspace_id = $1 AND changeset_id = $2
		 ORDER BY seq`, workspaceID, changesetID)
	if err != nil {
		return nil, fmt.Errorf("list changeset ops: %w", err)
	}
	defer rows.Close()

	var result []*ChangeSetOp
	for rows.Next() {
		op, err := scanOp(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, op)
	}
	return result, rows.Err()
}

// OpsOf implements Store.
func (s *PostgresKnowledgeStore) OpsOf(ctx context.Context, workspaceID string, changesetIDs []string) (map[string][]*ChangeSetOp, error) {
	out := make(map[string][]*ChangeSetOp, len(changesetIDs))
	if len(changesetIDs) == 0 {
		return out, nil
	}
	rows, err := s.run().QueryContext(ctx,
		`SELECT workspace_id, changeset_id, seq, op, payload, base_rev, created_by, created_at
		 FROM kg_changeset_ops WHERE workspace_id = $1 AND changeset_id = ANY($2)
		 ORDER BY changeset_id, seq`, workspaceID, changesetIDs)
	if err != nil {
		return nil, fmt.Errorf("list the ops of change-sets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		op, err := scanOp(rows)
		if err != nil {
			return nil, err
		}
		out[op.ChangesetID] = append(out[op.ChangesetID], op)
	}
	return out, rows.Err()
}

func scanOp(row scanner) (*ChangeSetOp, error) {
	var op ChangeSetOp
	var opType string
	var payload []byte
	err := row.Scan(&op.WorkspaceID, &op.ChangesetID, &op.Seq, &opType, &payload, &op.BaseRev, &op.CreatedBy, &op.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("change-set op not found")
		}
		return nil, fmt.Errorf("scan changeset op: %w", err)
	}
	op.Op = OpType(opType)
	if len(payload) > 0 {
		op.Payload = json.RawMessage(payload)
	}
	op.CreatedAt = op.CreatedAt.UTC()
	return &op, nil
}

// ---------------------------------------------------------------------------
// Reviews
// ---------------------------------------------------------------------------

// AddReview upserts a reviewer's verdict, keyed by (workspace_id, changeset_id,
// reviewer): a reviewer changing their mind replaces their prior verdict.
func (s *PostgresKnowledgeStore) AddReview(ctx context.Context, r *ChangeSetReview) error {
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	// An unset basis stores as "peer" — the ordinary rule, and the one that
	// grants nothing. A caller that forgot to set it gets the strict reading
	// rather than a row the merge gate would have to interpret.
	basis := r.Basis
	if !basis.IsValid() {
		basis = BasisPeer
	}
	r.Basis = basis

	_, err := s.run().ExecContext(ctx,
		`INSERT INTO kg_changeset_reviews (workspace_id, changeset_id, reviewer, verdict, comment, review_basis, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 ON CONFLICT (workspace_id, changeset_id, reviewer) DO UPDATE SET
		   verdict = EXCLUDED.verdict,
		   comment = EXCLUDED.comment,
		   review_basis = EXCLUDED.review_basis,
		   created_at = EXCLUDED.created_at`,
		r.WorkspaceID, r.ChangesetID, r.Reviewer, string(r.Verdict), r.Comment, string(basis), r.CreatedAt)
	if err != nil {
		return fmt.Errorf("upsert review: %w", err)
	}
	return nil
}

func (s *PostgresKnowledgeStore) ListReviews(ctx context.Context, workspaceID, changesetID string) ([]*ChangeSetReview, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT workspace_id, changeset_id, reviewer, verdict, comment, review_basis, created_at
		 FROM kg_changeset_reviews WHERE workspace_id = $1 AND changeset_id = $2
		 ORDER BY created_at, reviewer`, workspaceID, changesetID)
	if err != nil {
		return nil, fmt.Errorf("list reviews: %w", err)
	}
	defer rows.Close()

	var result []*ChangeSetReview
	for rows.Next() {
		rv, err := scanReview(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, rv)
	}
	return result, rows.Err()
}

func scanReview(row scanner) (*ChangeSetReview, error) {
	var r ChangeSetReview
	var verdict, basis string
	err := row.Scan(&r.WorkspaceID, &r.ChangesetID, &r.Reviewer, &verdict, &r.Comment, &basis, &r.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("review not found")
		}
		return nil, fmt.Errorf("scan review: %w", err)
	}
	r.Verdict = ReviewVerdict(verdict)
	// An unrecognized basis reads as "peer": a value this build does not know
	// must not be taken to waive separation of duties.
	r.Basis = ReviewBasis(basis)
	if !r.Basis.IsValid() {
		r.Basis = BasisPeer
	}
	r.CreatedAt = r.CreatedAt.UTC()
	return &r, nil
}

// ---------------------------------------------------------------------------
// Pilots
// ---------------------------------------------------------------------------

func (e *Engine) withGovernanceTransaction(ctx context.Context, store Store, apply func(*Engine, Store) error) error {
	if store == nil {
		return errors.New("knowledge: change set requires a governance store")
	}
	kg, ok := store.(*PostgresKnowledgeStore)
	if !ok {
		return apply(e, store)
	}
	tx, err := kg.begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	concepts := e.concepts
	if tb, ok := concepts.(*pgterms.PostgresStore); ok {
		concepts = tb.Bind(tx)
	}
	bound := kg.Bind(tx)
	if err := apply(NewEngine(e.blocks, concepts, bound), bound); err != nil {
		return err
	}
	return tx.Commit()
}

func (e *Engine) withLockedChangeSet(ctx context.Context, store Store, workspaceID, changesetID string, apply func(*Engine, Store, ChangeSetStatus) error) error {
	return e.withLockedProposal(ctx, store, workspaceID, changesetID, "", apply)
}

func (e *Engine) withLockedProposal(ctx context.Context, store Store, workspaceID, changesetID, origin string, apply func(*Engine, Store, ChangeSetStatus) error) error {
	return e.withGovernanceTransaction(ctx, store, func(engine *Engine, store Store) error {
		if kg, ok := store.(*PostgresKnowledgeStore); ok {
			if origin != "" {
				if err := kg.lockProposalOrigin(ctx, workspaceID, origin); err != nil {
					return err
				}
			}
			status, err := lockChangeSet(ctx, kg.run(), workspaceID, changesetID)
			if err != nil {
				return err
			}
			return apply(engine, store, status)
		}
		cs, err := store.GetChangeSet(ctx, workspaceID, changesetID)
		if err != nil {
			return err
		}
		return apply(engine, store, cs.Status)
	})
}

func (s *PostgresKnowledgeStore) lockProposalOrigin(ctx context.Context, workspaceID, origin string) error {
	_, err := s.run().ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('kg_changeset_origin'), hashtext($1::text || ':' || $2::text))`,
		workspaceID, origin)
	if err != nil {
		return fmt.Errorf("lock change-set origin: %w", err)
	}
	return nil
}

// AddPilot binds a change-set to a project stream. The binding is idempotent: a
// re-bind of the same (change-set, project, stream) leaves the existing row.
func (s *PostgresKnowledgeStore) AddPilot(ctx context.Context, p *Pilot) error {
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}

	err := s.run().QueryRowContext(ctx,
		`INSERT INTO kg_pilots (workspace_id, changeset_id, project_id, stream, created_by, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (workspace_id, changeset_id, project_id, stream)
		 DO UPDATE SET project_id = EXCLUDED.project_id
		 RETURNING created_by, created_at`,
		p.WorkspaceID, p.ChangesetID, p.ProjectID, p.Stream, p.CreatedBy, p.CreatedAt).Scan(&p.CreatedBy, &p.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert pilot: %w", err)
	}
	return nil
}

func (s *PostgresKnowledgeStore) RemovePilot(ctx context.Context, workspaceID, changesetID, projectID, stream string) error {
	res, err := s.run().ExecContext(ctx,
		`DELETE FROM kg_pilots
		 WHERE workspace_id = $1 AND changeset_id = $2 AND project_id = $3 AND stream = $4`,
		workspaceID, changesetID, projectID, stream)
	if err != nil {
		return fmt.Errorf("delete pilot: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("pilot %s/%s/%s not found", changesetID, projectID, stream)
	}
	return nil
}

func (s *PostgresKnowledgeStore) ListPilots(ctx context.Context, workspaceID, changesetID string) ([]*Pilot, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT workspace_id, changeset_id, project_id, stream, created_by, created_at
		 FROM kg_pilots WHERE workspace_id = $1 AND changeset_id = $2
		 ORDER BY created_at, project_id, stream`, workspaceID, changesetID)
	if err != nil {
		return nil, fmt.Errorf("list pilots: %w", err)
	}
	return collectPilots(rows)
}

func (s *PostgresKnowledgeStore) ListPilotsForStream(ctx context.Context, workspaceID, projectID, stream string) ([]*Pilot, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT workspace_id, changeset_id, project_id, stream, created_by, created_at
		 FROM kg_pilots WHERE workspace_id = $1 AND project_id = $2 AND stream = $3
		 ORDER BY created_at, changeset_id`, workspaceID, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list pilots for stream: %w", err)
	}
	return collectPilots(rows)
}

func collectPilots(rows *sql.Rows) ([]*Pilot, error) {
	defer rows.Close()
	var result []*Pilot
	for rows.Next() {
		p, err := scanPilot(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func scanPilot(row scanner) (*Pilot, error) {
	var p Pilot
	err := row.Scan(&p.WorkspaceID, &p.ChangesetID, &p.ProjectID, &p.Stream, &p.CreatedBy, &p.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("pilot not found")
		}
		return nil, fmt.Errorf("scan pilot: %w", err)
	}
	p.CreatedAt = p.CreatedAt.UTC()
	return &p, nil
}
