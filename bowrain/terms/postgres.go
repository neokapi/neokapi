package terms

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storekey"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	fw "github.com/neokapi/neokapi/terms"
)

// PostgresStore is a persistent terms backed by PostgreSQL.
// All workspace terms stores share the same database, isolated by workspace_id.
type PostgresStore struct {
	db          *storage.PgDB
	workspaceID string
	// tx is the transition this store was bound into, or nil for the pool. A
	// push applies terminology edits in the same transaction as its content,
	// so the same store runs either way (see Bind).
	tx storage.Runner
	// recorder records each write in the operation log of the projects it
	// reaches, on the write's transaction (see WithRecorder). Nil records
	// nothing.
	recorder Recorder
}

// Recorder records writes to a workspace's terms in the operation log of
// every project each write reaches, as the terms.write operation a checkout
// records for the same write (core/projector.TermsWrite), and then brings the
// rows to what the logs fold to through store.Replace, once for all of them. The
// review gate judges each write alone. It runs on tx, the transaction that makes
// the writes, so the record and the rows commit together or not at all. A
// recorder is bound to the one workspace whose store it records, by the
// workspace's id, which the caller resolved.
type Recorder interface {
	RecordTerms(ctx context.Context, tx storage.Runner, store *PostgresStore, writes ...Write) error
}

// Write is one write asked of the store: the change a terms.write operation
// carries, the concepts it puts or deletes as the store held them before
// (Prior), and the concepts at either end of each relation it puts, which say
// the projects a relation reaches.
type Write struct {
	projector.TermsChange
	Prior     []termtypes.Concept
	Endpoints []termtypes.Concept
	// Once is for a write that puts one concept. It is left out where it would wait
	// for a person as a suggestion and the logs have one with the same content.
	Once bool
}

// WithRecorder returns this store with its writes recorded through r: it then
// writes no row itself, and every row is what the logs fold to. The receiver
// is left alone. A store with no recorder writes its rows directly, for a
// caller with no log, as a projector with no log applies writes directly.
func (tb *PostgresStore) WithRecorder(r Recorder) *PostgresStore {
	out := *tb
	out.recorder = r
	return &out
}

// projected reports whether a write goes to the logs alone, its rows folded
// from them: whenever the store records its writes. A store with no recorder
// writes its rows directly.
func (tb *PostgresStore) projected(context.Context) (bool, error) {
	return tb.recorder != nil, nil
}

// Recorded reports whether this store's writes are recorded in a log.
func (tb *PostgresStore) Recorded() bool { return tb.recorder != nil }

// Runner is where this store's statements go: the transaction it was bound
// into, or the pool.
func (tb *PostgresStore) Runner() storage.Runner { return tb.run() }

// RecorderOf is the recorder this store's writes go through, nil for a store
// that writes its rows directly.
func (tb *PostgresStore) RecorderOf() Recorder { return tb.recorder }

// Bind returns this store with its statements directed at tx, for a caller
// that owns the transaction and is putting more than one store in it. A write
// through the bound store neither begins nor commits: it runs on tx, and the
// owner commits or rolls back. The receiver is left alone.
func (tb *PostgresStore) Bind(tx storage.Runner) *PostgresStore {
	bound := *tb
	bound.tx = tx
	return &bound
}

// run is where this store's statements go.
func (tb *PostgresStore) run() storage.Runner {
	if tb.tx != nil {
		return tb.tx
	}
	return tb.db
}

// begin opens the transaction one write runs in: the bound transition, which
// its owner commits, or a transaction of its own on the pool.
func (tb *PostgresStore) begin(ctx context.Context) (storage.WriteTx, error) {
	if tb.tx != nil {
		return storage.Within(tb.tx), nil
	}
	return tb.db.BeginTx(ctx, nil)
}

// NewPostgresStoreFromDB creates a PostgresStore using an existing shared PgDB
// connection. The schema migration runs under storage.DefaultMigrationTimeout.
func NewPostgresStoreFromDB(db *storage.PgDB, key storekey.Key) (*PostgresStore, error) {
	return NewPostgresStoreFromDBContext(context.Background(), db, key)
}

// NewPostgresStoreFromDBContext is NewPostgresStoreFromDB with the schema
// migration bounded by the caller's context.
func NewPostgresStoreFromDBContext(ctx context.Context, db *storage.PgDB, key storekey.Key) (*PostgresStore, error) {
	if err := MigratePostgres(ctx, db); err != nil {
		return nil, err
	}
	return ForWorkspace(db, key), nil
}

// MigratePostgres brings the terms schema of db up to date. Every
// workspace's store shares the one schema, so it is migrated once for all of
// them.
func MigratePostgres(ctx context.Context, db *storage.PgDB) error {
	if err := storage.MigratePostgresNSContext(ctx, db, "tb_schema_migrations", Migrations); err != nil {
		return fmt.Errorf("migrate terms schema: %w", err)
	}
	return nil
}

// ForWorkspace returns the terms store of one workspace on db, whose schema
// the caller has migrated with MigratePostgres. It runs no statement, so a
// caller inside a transaction can open one without reaching the pool.
func ForWorkspace(db *storage.PgDB, key storekey.Key) *PostgresStore {
	return &PostgresStore{db: db, workspaceID: key.String()}
}

//go:embed pilot_upgrade.sql
var migratePilotProjects string

// Migrations defines the PostgreSQL terms schema and upgrades its stored data.
var Migrations = []storage.Migration{
	{
		Version:     5,
		Description: "terms baseline (folds 1-4)",
		SQL:         termsPostgresBaseline,
	},
	{
		Version:     6,
		Description: "declared surface forms on terms",
		SQL:         termsPostgresV6,
	},
	{
		Version:     7,
		Description: "do-not-translate flag on concepts",
		SQL:         termsPostgresV7,
	},
	{
		Version:     8,
		Description: "advisory flag on concepts",
		SQL:         termsPostgresV8,
	},
	{
		Version:     9,
		Description: "the revision of each workspace's terms",
		// One row per workspace that holds terms: a token every write replaces
		// in its own transaction (PostgresStore.Revision). A workspace whose
		// terms were written before the table existed gets a first token here,
		// so a reader can keep what it reads of them from the start.
		SQL: `
CREATE TABLE IF NOT EXISTS tb_revision (
    workspace_id TEXT PRIMARY KEY,
    revision     TEXT NOT NULL
);
INSERT INTO tb_revision (workspace_id, revision)
SELECT w.workspace_id, replace(gen_random_uuid()::text, '-', '')
  FROM (SELECT DISTINCT workspace_id FROM tb_concepts) w
ON CONFLICT (workspace_id) DO NOTHING;`,
	},
	{
		Version:     10,
		Description: "indexed normalized term text",
		SQL:         termsPostgresV10,
	},
	{
		Version:     11,
		Description: "scope stored pilot concepts and relations to their projects",
		SQL:         migratePilotProjects,
	},
	{
		Version:     12,
		Description: "normalized text for terms written before the column",
		Revision:    "1",
		Apply: func(ctx context.Context, tx *sql.Tx) error {
			return fw.BackfillNormalizedText(ctx, tx, true)
		},
	},
	// 13 to 17 give tb_concepts its revision column without rewriting the
	// table (storage.RevisionColumn), frozen as they shipped.
	{Version: 13, Description: "a revision column on tb_concepts", SQL: termsPostgresRevision1},
	{Version: 14, Description: "a revision for each existing row of tb_concepts", SQL: termsPostgresRevision2},
	{Version: 15, Description: "a not-null check on tb_concepts revisions, not yet validated", SQL: termsPostgresRevision3},
	{Version: 16, Description: "validate the tb_concepts revision check", SQL: termsPostgresRevision4},
	{Version: 17, Description: "tb_concepts revisions are not null", SQL: termsPostgresRevision5},
	{
		Version:     18,
		Description: "a record of each terms import",
		// One row per import: the id the server minted, the file it read, who
		// created it and who last updated it, and when. The concepts an import
		// writes carry its id (import.id).
		SQL: termsPostgresImports,
	},
	{
		Version:     19,
		Description: "exact flag on terms",
		SQL:         termsPostgresV19,
	},
}

// Revision is the revision of the workspace's terms: a token every write
// through this store replaces, in the transaction that makes the write, with
// one never issued before. A reader that keeps what it read under the
// revision it read first, before reading the terms, reads them again once the
// revision moves. Empty for a workspace that has never held terms, which such
// a reader treats as a revision it cannot keep anything under.
func (tb *PostgresStore) Revision(ctx context.Context) (string, error) {
	var rev string
	err := tb.run().QueryRowContext(ctx, "SELECT revision FROM tb_revision WHERE workspace_id = $1", tb.workspaceID).Scan(&rev)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("read the terms revision: %w", err)
	}
	return rev, nil
}

// bumpRevision gives the workspace's terms a new revision inside tx, the
// transaction of the write that changes them.
func (tb *PostgresStore) bumpRevision(ctx context.Context, tx storage.Runner) error {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return fmt.Errorf("new terms revision: %w", err)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO tb_revision (workspace_id, revision) VALUES ($1, $2)
		ON CONFLICT (workspace_id) DO UPDATE SET revision = EXCLUDED.revision`,
		tb.workspaceID, hex.EncodeToString(token[:]))
	if err != nil {
		return fmt.Errorf("bump the terms revision: %w", err)
	}
	return nil
}

// write runs fn in a transaction that also bumps the workspace's terms
// revision, and commits both or neither.
func (tb *PostgresStore) write(ctx context.Context, fn func(tx storage.Runner) error) error {
	tx, err := tb.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tb.bumpRevision(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// pgValidityColumns flattens a validity into its three column values:
// nullable TIMESTAMPTZ bounds and a JSON object of tags ('{}' when empty).
func pgValidityColumns(v *graph.Validity) (validFrom, validTo *time.Time, tags string) {
	tags = "{}"
	if v == nil {
		return nil, nil, tags
	}
	validFrom = v.ValidFrom
	validTo = v.ValidTo
	if len(v.Tags) > 0 {
		if b, err := json.Marshal(v.Tags); err == nil {
			tags = string(b)
		}
	}
	return validFrom, validTo, tags
}

// pgValidityFromColumns rebuilds a validity from its column values. An entirely
// unbounded, tagless validity round-trips to nil (semantically identical:
// it matches every scope).
func pgValidityFromColumns(validFrom, validTo sql.NullTime, tags string) *graph.Validity {
	var v graph.Validity
	if validFrom.Valid {
		t := validFrom.Time
		v.ValidFrom = &t
	}
	if validTo.Valid {
		t := validTo.Time
		v.ValidTo = &t
	}
	if tags != "" && tags != "{}" {
		// Best-effort, matching the annotated SQLite original in
		// terms/sqlite.go: validity tags are optional relation metadata, so a
		// malformed blob degrades to no tags rather than failing the read.
		// This function returns no error by design; mandatory columns
		// (properties, created_at, updated_at) are propagated by the row
		// scanners instead.
		_ = json.Unmarshal([]byte(tags), &v.Tags)
	}
	if v.ValidFrom == nil && v.ValidTo == nil && len(v.Tags) == 0 {
		return nil
	}
	return &v
}

// AddConcept stores a new concept with all its terms, on the default stream.
// A concept already stored under the id is ErrConceptExists and is left as
// it was: a stored concept changes only through UpdateConcept, at the
// revision the writer read.
func (tb *PostgresStore) AddConcept(ctx context.Context, concept termtypes.Concept) error {
	return tb.AddConceptWithStream(ctx, concept, "")
}

// AddConceptWithStream stores a new concept on a stream, under the rules of
// AddConcept.
func (tb *PostgresStore) AddConceptWithStream(ctx context.Context, concept termtypes.Concept, stream string) error {
	concept, err := preparedConcept(concept)
	if err != nil {
		return err
	}
	_, err = tb.writeConcept(ctx, concept, stream, conceptCreate, "")
	return err
}

// preparedConcept checks concept and fills what a write needs: normalized
// text and the creation and update times.
func preparedConcept(concept termtypes.Concept) (termtypes.Concept, error) {
	if concept.ID == "" {
		return concept, errors.New("concept ID is required")
	}
	// Mirror the framework backends: each term status must be a known
	// lifecycle value. An empty status is allowed; callers may leave it unset.
	for _, t := range concept.Terms {
		if t.Status != "" && !fw.KnownTermStatus(t.Status) {
			return concept, fmt.Errorf("term %q (%s): unknown status %q", t.Text, t.Locale, t.Status)
		}
	}
	concept = fw.NormalizedConcept(concept)
	now := time.Now()
	if concept.CreatedAt.IsZero() {
		concept.CreatedAt = now
	}
	if concept.UpdatedAt.IsZero() {
		concept.UpdatedAt = now
	}
	return concept, nil
}

// ErrConceptNotFound is returned by UpdateConcept when no concept is stored
// under the id.
var ErrConceptNotFound = errors.New("concept not found")

// ErrConceptExists is returned by CreateConcept when a concept is already
// stored under the id.
var ErrConceptExists = errors.New("concept already exists")

// CreateConcept stores a new concept and returns its revision. A concept
// already stored under the id is ErrConceptExists, and is left as it was.
func (tb *PostgresStore) CreateConcept(ctx context.Context, concept termtypes.Concept, stream string) (string, error) {
	concept, err := preparedConcept(concept)
	if err != nil {
		return "", err
	}
	return tb.writeConcept(ctx, concept, stream, conceptCreate, "")
}

// UpdateConcept replaces the stored concept when it is still at base, the
// revision the writer read, and returns the new revision. A concept that
// has moved on since is storage.ErrStale; a concept that is gone is
// ErrConceptNotFound. Either way nothing is written.
func (tb *PostgresStore) UpdateConcept(ctx context.Context, concept termtypes.Concept, stream, base string) (string, error) {
	if base == "" {
		return "", errors.New("update concept: a base revision is required")
	}
	concept, err := preparedConcept(concept)
	if err != nil {
		return "", err
	}
	return tb.writeConcept(ctx, concept, stream, conceptUpdate, base)
}

// StaleConceptError is UpdateConcept's answer when the stored concept is no
// longer at the base revision. It carries what the concept holds now and its
// revision, read in the transaction that refused the write. errors.Is
// matches it against storage.ErrStale.
type StaleConceptError struct {
	Current  termtypes.Concept
	Revision string
}

func (e *StaleConceptError) Error() string {
	return "concept " + e.Current.ID + " changed since it was read"
}

func (e *StaleConceptError) Unwrap() error { return storage.ErrStale }

// GetConceptAt returns a concept with its revision, read from one row: the
// revision a writer names as its base to change this concept.
func (tb *PostgresStore) GetConceptAt(ctx context.Context, id string) (termtypes.Concept, string, bool, error) {
	concept, rev, err := tb.scanConceptAt(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return termtypes.Concept{}, "", false, nil
	}
	if err != nil {
		return termtypes.Concept{}, "", false, err
	}
	return concept, rev, true, nil
}

// ConceptRevisions returns the revision of each listed concept that exists,
// by id, for a view that lists concepts and lets a person change one.
func (tb *PostgresStore) ConceptRevisions(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tb.run().QueryContext(ctx,
		`SELECT id, revision FROM tb_concepts WHERE workspace_id = $1 AND id = ANY($2)`,
		tb.workspaceID, ids)
	if err != nil {
		return nil, fmt.Errorf("read concept revisions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, rev string
		if err := rows.Scan(&id, &rev); err != nil {
			return nil, fmt.Errorf("scan concept revision: %w", err)
		}
		out[id] = rev
	}
	return out, rows.Err()
}

// The ways writeConcept writes a concept's row.
type conceptWrite int

const (
	conceptCreate conceptWrite = iota // insert; a concept under the id is ErrConceptExists
	conceptUpdate                     // replace the stored concept when it is at the base revision
)

// writeConcept writes concept's row the way mode says, then its terms, and
// moves the workspace's terms revision, in one transaction. It returns the
// concept's new revision.
func (tb *PostgresStore) writeConcept(ctx context.Context, concept termtypes.Concept, stream string, mode conceptWrite, base string) (string, error) {
	if projected, err := tb.projected(ctx); err != nil {
		return "", err
	} else if projected {
		return tb.recordConcept(ctx, concept, stream, mode, base)
	}
	var propsJSON []byte
	if len(concept.Properties) > 0 {
		propsJSON, _ = json.Marshal(concept.Properties)
	}

	tx, err := tb.begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	source := concept.Source
	if source == "" {
		source = termtypes.TermSourceTerminology
	}
	next := storage.NewRevision()

	switch mode {
	case conceptUpdate:
		// The check and the write are one statement.
		res, err := tx.ExecContext(ctx, `
			UPDATE tb_concepts SET stream = $3, domain = $4, definition = $5, properties = $6, source = $7,
				do_not_translate = $8, advisory = $9, updated_at = $10, revision = $11
			WHERE workspace_id = $1 AND id = $2 AND revision = $12`,
			tb.workspaceID, concept.ID, stream, concept.Domain, concept.Definition,
			nullableString(propsJSON), string(source), concept.DoNotTranslate, concept.Advisory,
			concept.UpdatedAt, next, base)
		if err != nil {
			return "", fmt.Errorf("update concept: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return "", fmt.Errorf("update concept: %w", err)
		}
		if n == 0 {
			var one int
			err := tx.QueryRowContext(ctx, `SELECT 1 FROM tb_concepts WHERE workspace_id = $1 AND id = $2`,
				tb.workspaceID, concept.ID).Scan(&one)
			if errors.Is(err, sql.ErrNoRows) {
				return "", ErrConceptNotFound
			}
			if err != nil {
				return "", fmt.Errorf("read concept %s: %w", concept.ID, err)
			}
			// The concept moved on since base. What it holds now is read on
			// this transaction's connection, for the writer's conflict answer.
			current, rev, err := tb.Bind(tx).scanConceptAt(ctx, concept.ID)
			if errors.Is(err, sql.ErrNoRows) {
				return "", ErrConceptNotFound
			}
			if err != nil {
				return "", err
			}
			return "", &StaleConceptError{Current: current, Revision: rev}
		}
	default:
		const conflict = `ON CONFLICT (workspace_id, id) DO NOTHING`
		res, err := tx.ExecContext(ctx, `
			INSERT INTO tb_concepts (id, workspace_id, stream, domain, definition, properties, source, do_not_translate, advisory, created_at, updated_at, revision)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) `+conflict,
			concept.ID, tb.workspaceID, stream, concept.Domain, concept.Definition,
			nullableString(propsJSON), string(source), concept.DoNotTranslate, concept.Advisory,
			concept.CreatedAt, concept.UpdatedAt, next)
		if err != nil {
			return "", fmt.Errorf("write concept: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return "", fmt.Errorf("create concept: %w", err)
		}
		if n == 0 {
			return "", ErrConceptExists
		}
	}

	// Replace all terms for this concept.
	_, err = tx.ExecContext(ctx, "DELETE FROM tb_terms WHERE workspace_id = $1 AND concept_id = $2", tb.workspaceID, concept.ID)
	if err != nil {
		return "", fmt.Errorf("delete old terms: %w", err)
	}

	for _, term := range concept.Terms {
		validFrom, validTo, tags := pgValidityColumns(term.Validity)
		_, err = tx.ExecContext(ctx, `
			INSERT INTO tb_terms (workspace_id, concept_id, text, text_lower, text_normalized, locale, status, part_of_speech, gender, note, competitor_term, valid_from, valid_to, tags, forms, exact)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		`, tb.workspaceID, concept.ID, term.Text, strings.ToLower(term.Text), fw.NormalizeTerm(term.Text),
			string(term.Locale), string(term.Status),
			term.PartOfSpeech, term.Gender, term.Note, term.CompetitorTerm,
			validFrom, validTo, tags, fw.FormsColumn(term.Forms), term.Exact)
		if err != nil {
			return "", fmt.Errorf("insert term: %w", err)
		}
	}
	if err := tb.bumpRevision(ctx, tx); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return next, nil
}

// GetConcept retrieves a concept by ID.
func (tb *PostgresStore) GetConcept(ctx context.Context, id string) (termtypes.Concept, bool, error) {
	concept, err := tb.scanConcept(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return termtypes.Concept{}, false, nil
	}
	if err != nil {
		return termtypes.Concept{}, false, err
	}
	return concept, true, nil
}

// ErrDeleteNeedsRevision is DeleteConcept's answer: a stored concept is
// deleted only at the revision its caller read (DeleteConceptAt).
var ErrDeleteNeedsRevision = errors.New("a concept is deleted at the revision its caller read; use DeleteConceptAt")

// DeleteConcept refuses: a delete that names no revision could remove an
// edit its caller never saw. DeleteConceptAt is the delete.
func (tb *PostgresStore) DeleteConcept(context.Context, string) error {
	return ErrDeleteNeedsRevision
}

// DeleteConceptAt removes the concept when it is still at base, the revision
// its caller read, deciding in the statement that deletes. A concept that
// moved since is a *StaleConceptError carrying what it holds now; one that
// is gone is ErrConceptNotFound. Either way nothing is deleted.
func (tb *PostgresStore) DeleteConceptAt(ctx context.Context, id, base string) error {
	if base == "" {
		return errors.New("delete concept: a base revision is required")
	}
	if projected, err := tb.projected(ctx); err != nil {
		return err
	} else if projected {
		return tb.recordDeletes(ctx, map[string]string{id: base}, true)
	}
	return tb.write(ctx, func(tx storage.Runner) error {
		result, err := tx.ExecContext(ctx,
			"DELETE FROM tb_concepts WHERE workspace_id = $1 AND id = $2 AND revision = $3", tb.workspaceID, id, base)
		if err != nil {
			return fmt.Errorf("delete concept: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("rows affected: %w", err)
		}
		if rows > 0 {
			return nil
		}
		current, rev, err := tb.Bind(tx).scanConceptAt(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConceptNotFound
		}
		if err != nil {
			return err
		}
		return &StaleConceptError{Current: current, Revision: rev}
	})
}

// DeleteConceptsAt removes each listed concept at the revision its caller
// read (id to revision), deciding in the statement that deletes. A listed
// concept that is gone already is skipped. When one has moved, nothing is
// deleted and the answer is a *StaleConceptError carrying what it holds now.
func (tb *PostgresStore) DeleteConceptsAt(ctx context.Context, revs map[string]string) error {
	if len(revs) == 0 {
		return nil
	}
	if projected, err := tb.projected(ctx); err != nil {
		return err
	} else if projected {
		return tb.recordDeletes(ctx, revs, false)
	}
	ids := slices.Sorted(maps.Keys(revs))
	bases := make([]string, len(ids))
	for i, id := range ids {
		bases[i] = revs[id]
	}
	return tb.write(ctx, func(tx storage.Runner) error {
		rows, err := tx.QueryContext(ctx, `
			DELETE FROM tb_concepts
			WHERE workspace_id = $1 AND (id, revision) IN (SELECT * FROM unnest($2::text[], $3::text[]))
			RETURNING id`, tb.workspaceID, ids, bases)
		if err != nil {
			return fmt.Errorf("delete concepts: %w", err)
		}
		deleted := map[string]bool{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan deleted concept: %w", err)
			}
			deleted[id] = true
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			if deleted[id] {
				continue
			}
			current, rev, err := tb.Bind(tx).scanConceptAt(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			// Returning the error rolls the transaction back, and with it
			// every row this statement deleted.
			return &StaleConceptError{Current: current, Revision: rev}
		}
		return nil
	})
}

// AddRelation inserts or updates (by ID) a relation between two concepts
// using an empty stream.
func (tb *PostgresStore) AddRelation(ctx context.Context, rel termtypes.ConceptRelation) error {
	return tb.AddRelationWithStream(ctx, rel, "")
}

// AddRelationWithStream inserts or updates a relation associated with a stream.
func (tb *PostgresStore) AddRelationWithStream(ctx context.Context, rel termtypes.ConceptRelation, stream string) error {
	if err := fw.ValidateRelation(rel); err != nil {
		return refusal.From(err)
	}
	if projected, err := tb.projected(ctx); err != nil {
		return err
	} else if projected {
		return tb.recordRelation(ctx, rel, stream)
	}
	if err := tb.requireConcept(ctx, "source", rel.SourceID); err != nil {
		return err
	}
	if err := tb.requireConcept(ctx, "target", rel.TargetID); err != nil {
		return err
	}

	if rel.CreatedAt.IsZero() {
		rel.CreatedAt = time.Now()
	}
	validFrom, validTo, tags := pgValidityColumns(rel.Validity)

	// created_at is deliberately not updated on conflict: an upsert preserves
	// the original creation time, like AddConcept does for concepts.
	return tb.write(ctx, func(tx storage.Runner) error {
		_, err := tx.ExecContext(ctx, `
		INSERT INTO tb_relations (id, workspace_id, source_id, target_id, relation, note, stream, valid_from, valid_to, tags, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (workspace_id, id) DO UPDATE SET
			source_id = EXCLUDED.source_id,
			target_id = EXCLUDED.target_id,
			relation = EXCLUDED.relation,
			note = EXCLUDED.note,
			stream = EXCLUDED.stream,
			valid_from = EXCLUDED.valid_from,
			valid_to = EXCLUDED.valid_to,
			tags = EXCLUDED.tags
	`, rel.ID, tb.workspaceID, rel.SourceID, rel.TargetID, rel.RelationType, rel.Note, stream,
			validFrom, validTo, tags, rel.CreatedAt)
		if err != nil {
			return fmt.Errorf("upsert relation: %w", err)
		}
		return nil
	})
}

// requireConcept returns an error if the concept does not exist.
func (tb *PostgresStore) requireConcept(ctx context.Context, role, id string) error {
	var n int
	if err := tb.run().QueryRowContext(ctx, "SELECT COUNT(*) FROM tb_concepts WHERE workspace_id = $1 AND id = $2", tb.workspaceID, id).Scan(&n); err != nil {
		return fmt.Errorf("check %s concept: %w", role, err)
	}
	if n == 0 {
		return refusal.Newf("%s concept not found: %s", role, id)
	}
	return nil
}

// DeleteRelation removes a relation by ID.
func (tb *PostgresStore) DeleteRelation(ctx context.Context, id string) error {
	if projected, err := tb.projected(ctx); err != nil {
		return err
	} else if projected {
		return tb.recordRelationDelete(ctx, id)
	}
	return tb.write(ctx, func(tx storage.Runner) error {
		result, err := tx.ExecContext(ctx, "DELETE FROM tb_relations WHERE workspace_id = $1 AND id = $2", tb.workspaceID, id)
		if err != nil {
			return fmt.Errorf("delete relation: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("rows affected: %w", err)
		}
		if rows == 0 {
			return fmt.Errorf("relation not found: %s: %w", id, sql.ErrNoRows)
		}
		return nil
	})
}

// RelationsOf returns all relations touching the concept, in either direction,
// filtered by the validity scope when one is given.
func (tb *PostgresStore) RelationsOf(ctx context.Context, conceptID string, scope *graph.Scope) ([]termtypes.ConceptRelation, error) {
	notShadow, arg := fw.NotShadowSQL("id", "$3")
	rows, err := tb.run().QueryContext(ctx, `
		SELECT id, source_id, target_id, relation, note, valid_from, valid_to, tags, created_at
		FROM tb_relations WHERE workspace_id = $1 AND (source_id = $2 OR target_id = $2) AND `+notShadow+` ORDER BY id
	`, tb.workspaceID, conceptID, arg)
	if err != nil {
		return nil, fmt.Errorf("query relations: %w", err)
	}
	defer rows.Close()
	return pgScanRelations(rows, scope)
}

// ListRelations returns all relations, filtered by the validity scope when one
// is given.
func (tb *PostgresStore) ListRelations(ctx context.Context, scope *graph.Scope) ([]termtypes.ConceptRelation, error) {
	notShadow, shadowArg := fw.NotShadowSQL("id", "$2")
	rows, err := tb.run().QueryContext(ctx, `
		SELECT id, source_id, target_id, relation, note, valid_from, valid_to, tags, created_at
		FROM tb_relations WHERE workspace_id = $1 AND `+notShadow+` ORDER BY id
	`, tb.workspaceID, shadowArg)
	if err != nil {
		return nil, fmt.Errorf("list relations: %w", err)
	}
	defer rows.Close()
	return pgScanRelations(rows, scope)
}

// GetRelation returns the relation stored under id, whatever namespace the id
// sits in, so a writer sees what its write would replace.
func (tb *PostgresStore) GetRelation(ctx context.Context, id string) (termtypes.ConceptRelation, bool, error) {
	rows, err := tb.run().QueryContext(ctx, `
		SELECT id, source_id, target_id, relation, note, valid_from, valid_to, tags, created_at
		FROM tb_relations WHERE workspace_id = $1 AND id = $2`, tb.workspaceID, id)
	if err != nil {
		return termtypes.ConceptRelation{}, false, fmt.Errorf("read relation %s: %w", id, err)
	}
	defer rows.Close()
	rels, err := pgScanRelations(rows, nil)
	if err != nil || len(rels) == 0 {
		return termtypes.ConceptRelation{}, false, err
	}
	return rels[0], true, nil
}

// RelationsForStream returns the relations touching the concept (either
// direction) whose stream is the given stream or one of its ancestors, with
// the same chain semantics as SearchForStream: relations from earlier streams
// in the chain sort first. When scope is non-nil, relations whose validity
// does not match the scope are filtered out.
func (tb *PostgresStore) RelationsForStream(ctx context.Context, conceptID string, stream string, streamChain []string, scope *graph.Scope) ([]termtypes.ConceptRelation, error) {
	streams := []string{stream}
	streams = append(streams, streamChain...)

	args := []any{tb.workspaceID, conceptID}
	argN := 3

	placeholders := make([]string, len(streams))
	for i, s := range streams {
		placeholders[i] = fmt.Sprintf("$%d", argN)
		args = append(args, s)
		argN++
	}

	var caseExpr strings.Builder
	caseExpr.WriteString("CASE stream")
	for i, s := range streams {
		caseExpr.WriteString(fmt.Sprintf(" WHEN $%d THEN %d", argN, i))
		args = append(args, s)
		argN++
	}
	caseExpr.WriteString(fmt.Sprintf(" ELSE %d END", len(streams)))

	q := fmt.Sprintf(`
		SELECT id, source_id, target_id, relation, note, valid_from, valid_to, tags, created_at
		FROM tb_relations
		WHERE workspace_id = $1 AND (source_id = $2 OR target_id = $2) AND stream IN (%s)
		ORDER BY %s, id
	`, strings.Join(placeholders, ","), caseExpr.String())
	rows, err := tb.run().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query relations for stream: %w", err)
	}
	defer rows.Close()
	return pgScanRelations(rows, scope)
}

// pgScanRelations reads relation rows, rebuilding validity and applying the
// optional scope filter.
func pgScanRelations(rows *sql.Rows, scope *graph.Scope) ([]termtypes.ConceptRelation, error) {
	var out []termtypes.ConceptRelation
	for rows.Next() {
		var rel termtypes.ConceptRelation
		var tags string
		var validFrom, validTo sql.NullTime
		if err := rows.Scan(&rel.ID, &rel.SourceID, &rel.TargetID, &rel.RelationType, &rel.Note, &validFrom, &validTo, &tags, &rel.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan relation: %w", err)
		}
		rel.Validity = pgValidityFromColumns(validFrom, validTo, tags)
		if !fw.MatchesScope(rel.Validity, scope) {
			continue
		}
		out = append(out, rel)
	}
	return out, rows.Err()
}

// Lookup finds terms matching the source text. The tier gating, validity-scope
// filter, status filter, Levenshtein scoring and sort live in the shared
// fw.LookupTiered, so the Postgres and SQLite backends rank identically and both
// honor term validity (valid_from/valid_to) by construction.
func (tb *PostgresStore) Lookup(ctx context.Context, sourceText string, opts fw.LookupOptions) ([]fw.TermMatch, error) {
	return fw.LookupTiered(ctx, sourceText, opts, fw.TermCandidateSource{
		Exact:           tb.queryExactTerms,
		Forms:           tb.queryFormTerms,
		Normalized:      tb.queryNormalizedTerms,
		FuzzyCandidates: tb.queryFuzzyTerms,
		Concept:         tb.scanConcept,
	})
}

// LookupAll finds all terms appearing in the given text. The position scan,
// validity-scope filter and (text, position) de-duplication live in the shared
// fw.LookupAllTiered. Each match carries its whole concept.
func (tb *PostgresStore) LookupAll(ctx context.Context, sourceText string, opts fw.LookupOptions) ([]fw.TermMatch, error) {
	if sourceText == "" {
		return nil, nil
	}
	opts = fw.ApplyLookupDefaults(opts)
	terms, err := tb.queryTermsByLocale(ctx, opts.SourceLocale, opts.StatusFilter)
	if err != nil {
		return nil, err
	}
	matches := fw.LookupAllTiered(sourceText, opts, terms)
	if len(matches) == 0 {
		return matches, nil
	}
	// The scan reads source-locale rows only. The matched concepts are read
	// whole, by the IDs the scan kept, so a match carries the concept's wording
	// in the target locale and its properties. The status filter and the shadow
	// exclusion have already decided which concepts match.
	concepts, err := tb.scanConcepts(ctx, fw.MatchedConceptIDs(matches))
	if err != nil {
		return nil, err
	}
	fw.HydrateMatchConcepts(matches, concepts)
	return matches, nil
}

// Search performs a ranked full-text search across concepts and terms.
// Uses pg_trgm for term matching when a query is provided, falls back to LIKE.
func (tb *PostgresStore) Search(ctx context.Context, query string, sourceLocale, targetLocale model.LocaleID, offset, limit int) ([]termtypes.Concept, int, error) {
	sourceLocale, targetLocale = model.NormalizeLocale(sourceLocale), model.NormalizeLocale(targetLocale)
	if query != "" {
		concepts, total, err := tb.pgSearchTrgm(ctx, query, sourceLocale, targetLocale, offset, limit)
		if err == nil {
			return concepts, total, nil
		}
	}
	return tb.pgSearchLike(ctx, query, sourceLocale, targetLocale, offset, limit)
}

func (tb *PostgresStore) pgSearchTrgm(ctx context.Context, query string, sourceLocale, targetLocale model.LocaleID, offset, limit int) ([]termtypes.Concept, int, error) {
	notShadow, arg := fw.NotShadowSQL("t.concept_id", "$3")
	where := "t.workspace_id = $1 AND t.text_lower % $2 AND " + notShadow
	args := []any{tb.workspaceID, strings.ToLower(query), arg}
	argN := 4

	if sourceLocale != "" {
		where += fmt.Sprintf(" AND t.locale = $%d", argN)
		args = append(args, string(sourceLocale))
		argN++
	}
	if targetLocale != "" {
		// Need to check that concept has a term in target locale too.
		where += fmt.Sprintf(` AND t.concept_id IN (
			SELECT concept_id FROM tb_terms WHERE workspace_id = $1 AND locale = $%d)`, argN)
		args = append(args, string(targetLocale))
		argN++
	}

	countQ := `SELECT COUNT(DISTINCT t.concept_id)
		FROM tb_terms t WHERE ` + where
	countArgs := make([]any, len(args))
	copy(countArgs, args)
	var total int
	if err := tb.run().QueryRowContext(ctx, countQ, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}

	// GROUP BY (not DISTINCT) so the ORDER BY similarity() expression is legal:
	// Postgres rejects "SELECT DISTINCT … ORDER BY <expr not in select list>".
	q := fmt.Sprintf(`SELECT t.concept_id
		FROM tb_terms t
		JOIN tb_concepts c ON t.workspace_id = c.workspace_id AND t.concept_id = c.id
		WHERE %s
		GROUP BY t.concept_id
		ORDER BY MAX(similarity(t.text_lower, $2)) DESC
		LIMIT $%d OFFSET $%d`, where, argN, argN+1)
	args = append(args, limit, offset)

	rows, err := tb.run().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	ids, err := fw.ScanConceptIDs(rows)
	if err != nil {
		return nil, 0, err
	}
	concepts, err := tb.scanConcepts(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	return concepts, total, nil
}

func (tb *PostgresStore) pgSearchLike(ctx context.Context, query string, sourceLocale, targetLocale model.LocaleID, offset, limit int) ([]termtypes.Concept, int, error) {
	notShadow, arg := fw.NotShadowSQL("c.id", "$2")
	where := "workspace_id = $1 AND " + notShadow
	args := []any{tb.workspaceID, arg}
	argN := 3

	if query != "" {
		where += fmt.Sprintf(` AND (LOWER(c.definition) LIKE $%d OR LOWER(c.domain) LIKE $%d
			OR c.id IN (SELECT concept_id FROM tb_terms WHERE workspace_id = $1 AND text_lower LIKE $%d))`, argN, argN+1, argN+2)
		pattern := "%" + strings.ToLower(query) + "%"
		args = append(args, pattern, pattern, pattern)
		argN += 3
	}

	if sourceLocale != "" {
		where += fmt.Sprintf(" AND c.id IN (SELECT concept_id FROM tb_terms WHERE workspace_id = $1 AND locale = $%d)", argN)
		args = append(args, string(sourceLocale))
		argN++
	}
	if targetLocale != "" {
		where += fmt.Sprintf(" AND c.id IN (SELECT concept_id FROM tb_terms WHERE workspace_id = $1 AND locale = $%d)", argN)
		args = append(args, string(targetLocale))
		argN++
	}

	var total int
	countArgs := make([]any, len(args))
	copy(countArgs, args)
	if err := tb.run().QueryRowContext(ctx, "SELECT COUNT(DISTINCT c.id) FROM tb_concepts c WHERE "+where, countArgs...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count concepts: %w", err)
	}

	// No DISTINCT: c.id is the table PK (single-table query), so rows are already
	// unique, and DISTINCT would make ORDER BY c.updated_at illegal in Postgres.
	q := fmt.Sprintf(`SELECT c.id FROM tb_concepts c WHERE %s ORDER BY c.updated_at DESC LIMIT $%d OFFSET $%d`, where, argN, argN+1)
	args = append(args, limit, offset)
	rows, err := tb.run().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, total, fmt.Errorf("search concepts: %w", err)
	}
	defer rows.Close()

	ids, err := fw.ScanConceptIDs(rows)
	if err != nil {
		return nil, total, fmt.Errorf("iterate concepts: %w", err)
	}

	concepts, err := tb.scanConcepts(ctx, ids)
	if err != nil {
		return nil, total, err
	}
	return concepts, total, nil
}

// SearchForStream performs a ranked full-text search with stream inheritance.
// Uses pg_trgm when a query is provided, falls back to LIKE.
// The streamChain is an ordered list of ancestor streams to search.
// Concepts from earlier streams take priority.
func (tb *PostgresStore) SearchForStream(ctx context.Context, query string, sourceLocale, targetLocale model.LocaleID, stream string, streamChain []string, offset, limit int) ([]termtypes.Concept, int, error) {
	sourceLocale, targetLocale = model.NormalizeLocale(sourceLocale), model.NormalizeLocale(targetLocale)
	if query != "" {
		concepts, total, err := tb.pgSearchTrgmForStream(ctx, query, sourceLocale, targetLocale, stream, streamChain, offset, limit)
		if err == nil {
			return concepts, total, nil
		}
	}
	return tb.pgSearchLikeForStream(ctx, query, sourceLocale, targetLocale, stream, streamChain, offset, limit)
}

func (tb *PostgresStore) pgSearchTrgmForStream(ctx context.Context, query string, sourceLocale, targetLocale model.LocaleID, stream string, streamChain []string, offset, limit int) ([]termtypes.Concept, int, error) {
	streams := []string{stream}
	streams = append(streams, streamChain...)

	where := "c.workspace_id = $1"
	args := []any{tb.workspaceID}
	argN := 2

	// Stream filter.
	placeholders := make([]string, len(streams))
	for i, s := range streams {
		placeholders[i] = fmt.Sprintf("$%d", argN)
		args = append(args, s)
		argN++
	}
	where += " AND c.stream IN (" + strings.Join(placeholders, ",") + ")"

	where += fmt.Sprintf(` AND c.id IN (SELECT concept_id FROM tb_terms
		WHERE workspace_id = $1 AND text_lower %% $%d)`, argN)
	args = append(args, strings.ToLower(query))
	argN++

	if sourceLocale != "" {
		where += fmt.Sprintf(" AND c.id IN (SELECT concept_id FROM tb_terms WHERE workspace_id = $1 AND locale = $%d)", argN)
		args = append(args, string(sourceLocale))
		argN++
	}
	if targetLocale != "" {
		where += fmt.Sprintf(" AND c.id IN (SELECT concept_id FROM tb_terms WHERE workspace_id = $1 AND locale = $%d)", argN)
		args = append(args, string(targetLocale))
		argN++
	}

	var total int
	countArgs := make([]any, len(args))
	copy(countArgs, args)
	if err := tb.run().QueryRowContext(ctx, "SELECT COUNT(DISTINCT c.id) FROM tb_concepts c WHERE "+where, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}

	// Build CASE expression for stream priority ordering.
	var caseExpr strings.Builder
	caseExpr.WriteString("CASE c.stream")
	for i, s := range streams {
		caseExpr.WriteString(fmt.Sprintf(" WHEN $%d THEN %d", argN, i))
		args = append(args, s)
		argN++
	}
	caseExpr.WriteString(fmt.Sprintf(" ELSE %d END", len(streams)))

	// No DISTINCT: single-table query (c.id is the PK), and DISTINCT would make the
	// status/updated_at ORDER BY illegal in Postgres.
	q := fmt.Sprintf(`SELECT c.id FROM tb_concepts c WHERE %s ORDER BY %s, c.updated_at DESC LIMIT $%d OFFSET $%d`, where, caseExpr.String(), argN, argN+1)
	args = append(args, limit, offset)
	rows, err := tb.run().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	ids, err := fw.ScanConceptIDs(rows)
	if err != nil {
		return nil, 0, err
	}

	concepts, err := tb.scanConcepts(ctx, ids)
	if err != nil {
		return nil, total, err
	}
	return concepts, total, nil
}

func (tb *PostgresStore) pgSearchLikeForStream(ctx context.Context, query string, sourceLocale, targetLocale model.LocaleID, stream string, streamChain []string, offset, limit int) ([]termtypes.Concept, int, error) {
	streams := []string{stream}
	streams = append(streams, streamChain...)

	where := "c.workspace_id = $1"
	args := []any{tb.workspaceID}
	argN := 2

	// Stream filter.
	placeholders := make([]string, len(streams))
	for i, s := range streams {
		placeholders[i] = fmt.Sprintf("$%d", argN)
		args = append(args, s)
		argN++
	}
	where += " AND c.stream IN (" + strings.Join(placeholders, ",") + ")"

	if query != "" {
		where += fmt.Sprintf(` AND (LOWER(c.definition) LIKE $%d OR LOWER(c.domain) LIKE $%d
			OR c.id IN (SELECT concept_id FROM tb_terms WHERE workspace_id = $1 AND text_lower LIKE $%d))`, argN, argN+1, argN+2)
		pattern := "%" + strings.ToLower(query) + "%"
		args = append(args, pattern, pattern, pattern)
		argN += 3
	}

	if sourceLocale != "" {
		where += fmt.Sprintf(" AND c.id IN (SELECT concept_id FROM tb_terms WHERE workspace_id = $1 AND locale = $%d)", argN)
		args = append(args, string(sourceLocale))
		argN++
	}
	if targetLocale != "" {
		where += fmt.Sprintf(" AND c.id IN (SELECT concept_id FROM tb_terms WHERE workspace_id = $1 AND locale = $%d)", argN)
		args = append(args, string(targetLocale))
		argN++
	}

	var total int
	countArgs := make([]any, len(args))
	copy(countArgs, args)
	if err := tb.run().QueryRowContext(ctx, "SELECT COUNT(DISTINCT c.id) FROM tb_concepts c WHERE "+where, countArgs...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count concepts: %w", err)
	}

	// Build CASE expression for stream priority ordering.
	var caseExpr strings.Builder
	caseExpr.WriteString("CASE c.stream")
	for i, s := range streams {
		caseExpr.WriteString(fmt.Sprintf(" WHEN $%d THEN %d", argN, i))
		args = append(args, s)
		argN++
	}
	caseExpr.WriteString(fmt.Sprintf(" ELSE %d END", len(streams)))

	// No DISTINCT: single-table query (c.id is the PK), and DISTINCT would make the
	// status/updated_at ORDER BY illegal in Postgres.
	q := fmt.Sprintf(`SELECT c.id FROM tb_concepts c WHERE %s ORDER BY %s, c.updated_at DESC LIMIT $%d OFFSET $%d`, where, caseExpr.String(), argN, argN+1)
	args = append(args, limit, offset)
	rows, err := tb.run().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, total, fmt.Errorf("search concepts: %w", err)
	}
	defer rows.Close()

	ids, err := fw.ScanConceptIDs(rows)
	if err != nil {
		return nil, total, fmt.Errorf("iterate concepts: %w", err)
	}

	concepts, err := tb.scanConcepts(ctx, ids)
	if err != nil {
		return nil, total, err
	}
	return concepts, total, nil
}

// Count returns the total number of concepts for this workspace.
func (tb *PostgresStore) Count(ctx context.Context) (int, error) {
	notShadow, arg := fw.NotShadowSQL("id", "$2")
	var count int
	if err := tb.run().QueryRowContext(ctx, "SELECT COUNT(*) FROM tb_concepts WHERE workspace_id = $1 AND "+notShadow, tb.workspaceID, arg).Scan(&count); err != nil {
		return 0, fmt.Errorf("count concepts: %w", err)
	}
	return count, nil
}

// Concepts returns the workspace's concepts. The shadow namespace is not among
// them: a stream-scoped shadow belongs to the branch it was written for, and
// this list is what the sync carries into a project's own terms.
func (tb *PostgresStore) Concepts(ctx context.Context) ([]termtypes.Concept, error) {
	notShadow, shadowArg := fw.NotShadowSQL("id", "$2")
	rows, err := tb.run().QueryContext(ctx,
		"SELECT id FROM tb_concepts WHERE workspace_id = $1 AND "+notShadow+" ORDER BY id",
		tb.workspaceID, shadowArg)
	if err != nil {
		return nil, fmt.Errorf("list concepts: %w", err)
	}
	defer rows.Close()

	ids, err := fw.ScanConceptIDs(rows)
	if err != nil {
		return nil, fmt.Errorf("iterate concepts: %w", err)
	}

	concepts, err := tb.scanConcepts(ctx, ids)
	if err != nil {
		return nil, err
	}
	return concepts, nil
}

// ConceptsSpelled returns the workspace's concepts with a term or a listed form
// spelled as one of words, which are in lower case, in any language. The shadow
// namespace is not among them, as in Concepts.
func (tb *PostgresStore) ConceptsSpelled(ctx context.Context, words []string) ([]termtypes.Concept, error) {
	if len(words) == 0 {
		return nil, nil
	}
	notShadow, shadowArg := fw.NotShadowSQL("t.concept_id", "$2")
	rows, err := tb.run().QueryContext(ctx,
		`SELECT DISTINCT t.concept_id FROM tb_terms t WHERE t.workspace_id = $1 AND `+notShadow+`
		 AND (t.text_lower = ANY($3)
		   OR EXISTS (SELECT 1 FROM jsonb_array_elements_text(t.forms) f WHERE lower(f) = ANY($3)))
		 ORDER BY t.concept_id`,
		tb.workspaceID, shadowArg, words)
	if err != nil {
		return nil, fmt.Errorf("list concepts by spelling: %w", err)
	}
	defer rows.Close()
	found, err := fw.ScanConceptIDs(rows)
	if err != nil {
		return nil, fmt.Errorf("iterate concepts: %w", err)
	}
	return tb.scanConcepts(ctx, found)
}

// ConceptsWith returns the workspace's concepts that hold a term of status,
// and those among ids. The shadow namespace is not among them, as in Concepts.
func (tb *PostgresStore) ConceptsWith(ctx context.Context, status model.TermStatus, ids []string) ([]termtypes.Concept, error) {
	notShadow, shadowArg := fw.NotShadowSQL("c.id", "$2")
	rows, err := tb.run().QueryContext(ctx,
		`SELECT c.id FROM tb_concepts c WHERE c.workspace_id = $1 AND `+notShadow+`
		 AND (EXISTS (SELECT 1 FROM tb_terms t WHERE t.workspace_id = c.workspace_id AND t.concept_id = c.id AND t.status = $3)
		   OR c.id = ANY($4))
		 ORDER BY c.id`,
		tb.workspaceID, shadowArg, string(status), ids)
	if err != nil {
		return nil, fmt.Errorf("list concepts with a %s term: %w", status, err)
	}
	defer rows.Close()
	found, err := fw.ScanConceptIDs(rows)
	if err != nil {
		return nil, fmt.Errorf("iterate concepts: %w", err)
	}
	return tb.scanConcepts(ctx, found)
}

// ConceptsByID returns the concepts of ids that exist, in the order of ids.
func (tb *PostgresStore) ConceptsByID(ctx context.Context, ids []string) ([]termtypes.Concept, error) {
	return tb.scanConcepts(ctx, ids)
}

// Close is a no-op for PostgresStore since the connection is shared.
func (tb *PostgresStore) Close() error {
	return nil
}

// --- internal helpers ---

// scanConcepts hydrates several concepts and all their terms in two queries
// rather than the 1+2N round trips a per-id scanConcept loop runs, the term
// check hydrates the whole store on every request. The result preserves the
// caller's id order and drops ids with no concept row. A concept whose
// properties JSON is corrupt is an error, not a silently dropped row.
func (tb *PostgresStore) scanConcepts(ctx context.Context, ids []string) ([]termtypes.Concept, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	// $1 is workspace; $2..$N are the ids.
	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, tb.workspaceID)
	for i, id := range ids {
		placeholders[i] = fmt.Sprintf("$%d", i+2)
		args = append(args, id)
	}
	inClause := strings.Join(placeholders, ",")

	conceptRows, err := tb.run().QueryContext(ctx, `
		SELECT id, domain, definition, properties, source, do_not_translate, advisory, created_at, updated_at
		FROM tb_concepts WHERE workspace_id = $1 AND id IN (`+inClause+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("load concepts: %w", err)
	}
	defer conceptRows.Close()

	byID := make(map[string]*termtypes.Concept, len(ids))
	for conceptRows.Next() {
		var c termtypes.Concept
		var propsJSON *string
		var source string
		if err := conceptRows.Scan(&c.ID, &c.Domain, &c.Definition, &propsJSON, &source, &c.DoNotTranslate, &c.Advisory, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan concept: %w", err)
		}
		c.Source = termtypes.TermSource(source)
		if propsJSON != nil && *propsJSON != "" {
			if err := json.Unmarshal([]byte(*propsJSON), &c.Properties); err != nil {
				return nil, fmt.Errorf("concept %s: unmarshal properties: %w", c.ID, err)
			}
		}
		byID[c.ID] = &c
	}
	if err := conceptRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate concepts: %w", err)
	}

	termRows, err := tb.run().QueryContext(ctx, `
		SELECT concept_id, text, locale, status, part_of_speech, gender, note, competitor_term, valid_from, valid_to, tags, forms, exact
		FROM tb_terms WHERE workspace_id = $1 AND concept_id IN (`+inClause+`)
		ORDER BY concept_id, text`, args...)
	if err != nil {
		return nil, fmt.Errorf("load terms: %w", err)
	}
	defer termRows.Close()

	for termRows.Next() {
		var conceptID string
		var t termtypes.Term
		var locale, status, tags, forms string
		var validFrom, validTo sql.NullTime
		if err := termRows.Scan(&conceptID, &t.Text, &locale, &status, &t.PartOfSpeech, &t.Gender, &t.Note, &t.CompetitorTerm, &validFrom, &validTo, &tags, &forms, &t.Exact); err != nil {
			return nil, fmt.Errorf("scan term: %w", err)
		}
		c, ok := byID[conceptID]
		if !ok {
			continue
		}
		t.Locale = model.LocaleID(locale)
		t.Status = model.TermStatus(status)
		t.Validity = pgValidityFromColumns(validFrom, validTo, tags)
		decoded, ferr := fw.FormsFromColumn(forms)
		if ferr != nil {
			return nil, fmt.Errorf("concept %s: term %q: %w", conceptID, t.Text, ferr)
		}
		t.Forms = decoded
		c.Terms = append(c.Terms, t)
	}
	if err := termRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate terms: %w", err)
	}

	concepts := make([]termtypes.Concept, 0, len(ids))
	for _, id := range ids {
		if c, ok := byID[id]; ok {
			concepts = append(concepts, *c)
		}
	}
	return concepts, nil
}

func (tb *PostgresStore) scanConcept(ctx context.Context, id string) (termtypes.Concept, error) {
	c, _, err := tb.scanConceptAt(ctx, id)
	return c, err
}

// scanConceptAt reads one concept and the revision of the row it read. The
// terms are a second statement: outside a transaction they can belong to a
// later write than the revision, which only makes a base that names the
// revision stale, never a write over unseen content.
func (tb *PostgresStore) scanConceptAt(ctx context.Context, id string) (termtypes.Concept, string, error) {
	var c termtypes.Concept
	var propsJSON *string
	var source, rev string

	err := tb.run().QueryRowContext(ctx, `
		SELECT id, domain, definition, properties, source, do_not_translate, advisory, created_at, updated_at, revision
		FROM tb_concepts WHERE workspace_id = $1 AND id = $2
	`, tb.workspaceID, id).Scan(&c.ID, &c.Domain, &c.Definition, &propsJSON, &source, &c.DoNotTranslate, &c.Advisory, &c.CreatedAt, &c.UpdatedAt, &rev)
	if err != nil {
		return termtypes.Concept{}, "", err
	}

	c.Source = termtypes.TermSource(source)

	// tb_concepts.properties is plain TEXT with no NOT NULL, so a row that
	// never had properties reads as nil, not as a corrupt one.
	if propsJSON != nil && *propsJSON != "" {
		if err := json.Unmarshal([]byte(*propsJSON), &c.Properties); err != nil {
			return c, "", fmt.Errorf("concept %s: unmarshal properties: %w", c.ID, err)
		}
	}

	rows, err := tb.run().QueryContext(ctx, `
		SELECT text, locale, status, part_of_speech, gender, note, competitor_term, valid_from, valid_to, tags, forms, exact
		FROM tb_terms WHERE workspace_id = $1 AND concept_id = $2
		ORDER BY id
	`, tb.workspaceID, id)
	if err != nil {
		return c, "", fmt.Errorf("query terms for concept %s: %w", id, err)
	}
	defer rows.Close()

	for rows.Next() {
		var t termtypes.Term
		var locale, status, tags, forms string
		var validFrom, validTo sql.NullTime
		if err := rows.Scan(&t.Text, &locale, &status, &t.PartOfSpeech, &t.Gender, &t.Note, &t.CompetitorTerm, &validFrom, &validTo, &tags, &forms, &t.Exact); err != nil {
			return c, "", fmt.Errorf("concept %s: scan term: %w", id, err)
		}
		t.Locale = model.LocaleID(locale)
		t.Status = model.TermStatus(status)
		t.Validity = pgValidityFromColumns(validFrom, validTo, tags)
		decoded, ferr := fw.FormsFromColumn(forms)
		if ferr != nil {
			return c, "", fmt.Errorf("concept %s: term %q: %w", id, t.Text, ferr)
		}
		t.Forms = decoded
		c.Terms = append(c.Terms, t)
	}
	if err := rows.Err(); err != nil {
		return c, "", fmt.Errorf("iterate terms: %w", err)
	}

	return c, rev, nil
}

// pgTermSelectCols is the term projection every candidate
// query selects, including the validity columns the shared lookup filters on.
const pgTermSelectCols = "t.concept_id, t.text, t.locale, t.status, t.part_of_speech, t.gender, t.note, t.competitor_term, t.valid_from, t.valid_to, t.tags, t.forms, t.exact"

func (tb *PostgresStore) queryExactTerms(ctx context.Context, sourceText string, opts fw.LookupOptions) ([]fw.TermCandidate, error) {
	searchText := sourceText
	column := "t.text"
	if !opts.CaseSensitive {
		searchText = strings.ToLower(sourceText)
		column = "t.text_lower"
	}

	q := fmt.Sprintf(`
		SELECT `+pgTermSelectCols+`
		FROM tb_terms t
		WHERE t.workspace_id = $1 AND %s = $2 AND t.locale = $3
	`, column)

	rows, err := tb.run().QueryContext(ctx, q, tb.workspaceID, searchText, string(opts.SourceLocale))
	if err != nil {
		return nil, fmt.Errorf("query exact terms: %w", err)
	}
	defer rows.Close()

	return pgScanTermCandidates(rows)
}

func (tb *PostgresStore) queryNormalizedTerms(ctx context.Context, normalizedSource string, opts fw.LookupOptions) ([]fw.TermCandidate, error) {
	rows, err := tb.run().QueryContext(ctx, `
		SELECT `+pgTermSelectCols+`
		FROM tb_terms t
		WHERE t.workspace_id = $1 AND t.text_normalized = $2 AND t.locale = $3
	`, tb.workspaceID, normalizedSource, string(opts.SourceLocale))
	if err != nil {
		return nil, fmt.Errorf("query normalized terms: %w", err)
	}
	defer rows.Close()

	return pgScanTermCandidates(rows)
}

// queryFormTerms returns the source-locale terms that declare forms. Which of
// their forms names the query is decided in the shared fw.LookupTiered.
func (tb *PostgresStore) queryFormTerms(ctx context.Context, opts fw.LookupOptions) ([]fw.TermCandidate, error) {
	rows, err := tb.run().QueryContext(ctx, `
		SELECT `+pgTermSelectCols+`
		FROM tb_terms t
		WHERE t.workspace_id = $1 AND t.locale = $2 AND jsonb_array_length(t.forms) > 0
	`, tb.workspaceID, string(opts.SourceLocale))
	if err != nil {
		return nil, fmt.Errorf("query terms with forms: %w", err)
	}
	defer rows.Close()

	return pgScanTermCandidates(rows)
}

func (tb *PostgresStore) queryFuzzyTerms(ctx context.Context, normalizedSource string, opts fw.LookupOptions) ([]fw.TermCandidate, error) {
	queryLen := len([]rune(normalizedSource))
	minLen, maxLen := fw.FuzzyLengthWindow(queryLen, opts.MinScore)
	notShadow, shadowArg := fw.NotShadowSQL("t.concept_id", "$5")
	where := "t.workspace_id = $1 AND t.locale = $2 AND LENGTH(t.text_normalized) BETWEEN $3 AND $4 AND " + notShadow
	args := []any{tb.workspaceID, string(opts.SourceLocale), minLen, maxLen, shadowArg}
	ph := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if len(opts.StatusFilter) > 0 {
		marks := make([]string, len(opts.StatusFilter))
		for i, st := range opts.StatusFilter {
			marks[i] = ph(string(st))
		}
		where += " AND t.status IN (" + strings.Join(marks, ", ") + ")"
	}
	if opts.ConceptIDs != nil {
		ids, err := json.Marshal(slices.Collect(maps.Keys(opts.ConceptIDs)))
		if err != nil {
			return nil, fmt.Errorf("query fuzzy terms: %w", err)
		}
		where += " AND t.concept_id IN (SELECT jsonb_array_elements_text(" + ph(string(ids)) + "::jsonb))"
	}
	// The order and limit fw.FuzzyCandidateLimit describes. The "C" collation
	// is byte order, as the shared lookup compares.
	q := `SELECT ` + pgTermSelectCols + `
		FROM tb_terms t
		WHERE ` + where + `
		ORDER BY ABS(LENGTH(t.text_normalized) - ` + ph(queryLen) + `), t.concept_id COLLATE "C", t.text COLLATE "C"
		LIMIT ` + ph(fw.FuzzyCandidateLimit)
	rows, err := tb.run().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query fuzzy terms: %w", err)
	}
	defer rows.Close()
	return pgScanTermCandidates(rows)
}

func (tb *PostgresStore) queryTermsByLocale(ctx context.Context, locale model.LocaleID, statusFilter []model.TermStatus) ([]fw.LocaleTerm, error) {
	// This query is the terms half of every check. It names no stream, so it
	// must exclude the shadow namespace: a shadow written for one branch would
	// otherwise decide what the checks flag everywhere.
	notShadow, shadowArg := fw.NotShadowSQL("c.id", "$3")
	where := "t.workspace_id = $1 AND t.locale = $2 AND " + notShadow
	args := []any{tb.workspaceID, string(locale), shadowArg}
	argN := 4

	if len(statusFilter) > 0 {
		placeholders := make([]string, len(statusFilter))
		for i, s := range statusFilter {
			placeholders[i] = fmt.Sprintf("$%d", argN)
			args = append(args, string(s))
			argN++
		}
		where += " AND t.status IN (" + strings.Join(placeholders, ",") + ")"
	}

	rows, err := tb.run().QueryContext(ctx, fmt.Sprintf(`
		SELECT c.id, c.domain, c.definition, c.source, c.do_not_translate, c.advisory, t.text, t.locale, t.status, t.part_of_speech, t.gender, t.note, t.competitor_term, t.valid_from, t.valid_to, t.tags, t.forms, t.exact
		FROM tb_terms t JOIN tb_concepts c ON t.workspace_id = c.workspace_id AND t.concept_id = c.id
		WHERE %s
		ORDER BY c.id, t.text
	`, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []fw.LocaleTerm
	for rows.Next() {
		var cID, domain, definition, source, text, loc, status, pos, gender, note, tags, forms string
		var doNotTranslate, advisory, competitor, exact bool
		var validFrom, validTo sql.NullTime
		if err := rows.Scan(&cID, &domain, &definition, &source, &doNotTranslate, &advisory, &text, &loc, &status, &pos, &gender, &note, &competitor, &validFrom, &validTo, &tags, &forms, &exact); err != nil {
			return nil, fmt.Errorf("scan locale term: %w", err)
		}
		// A malformed forms column keeps the term, unexpanded: dropping the row
		// would hide a forbidden term from every check that reads it.
		formList, _ := fw.FormsFromColumn(forms)
		results = append(results, fw.LocaleTerm{
			Concept: &termtypes.Concept{ID: cID, Domain: domain, Definition: definition, Source: termtypes.TermSource(source), DoNotTranslate: doNotTranslate, Advisory: advisory},
			Term: &termtypes.Term{
				Text:           text,
				Locale:         model.LocaleID(loc),
				Status:         model.TermStatus(status),
				PartOfSpeech:   pos,
				Gender:         gender,
				Note:           note,
				CompetitorTerm: competitor,
				Validity:       pgValidityFromColumns(validFrom, validTo, tags),
				Forms:          formList,
				Exact:          exact,
			},
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

type pgScanTermRow struct {
	competitor, exact                                  bool
	conceptID, text, locale, status, pos, gender, note string
	validFrom, validTo                                 sql.NullTime
	tags, forms                                        string
}

// validity rebuilds the term validity from the scanned columns (Postgres
// TIMESTAMPTZ codec).
func (r pgScanTermRow) validity() *graph.Validity {
	return pgValidityFromColumns(r.validFrom, r.validTo, r.tags)
}

// formList decodes the scanned forms column. A malformed column keeps the
// term, unexpanded.
func (r pgScanTermRow) formList() []string {
	forms, _ := fw.FormsFromColumn(r.forms)
	return forms
}

// pgScanTermCandidates scans the term projection into raw
// candidates. Validity is reconstructed here; the shared fw.LookupTiered
// applies the scope/status/score filters and hydrates the owning concept.
//
// It reports scan and iteration errors: a truncated candidate set is a term
// silently not matching, which lets a term/DNT check pass over violating
// content, so the rows interface must expose Err() and callers must propagate.
func pgScanTermCandidates(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]fw.TermCandidate, error) {
	var out []fw.TermCandidate
	for rows.Next() {
		var r pgScanTermRow
		if err := rows.Scan(&r.conceptID, &r.text, &r.locale, &r.status, &r.pos, &r.gender, &r.note, &r.competitor, &r.validFrom, &r.validTo, &r.tags, &r.forms, &r.exact); err != nil {
			return nil, fmt.Errorf("scan term candidate: %w", err)
		}
		out = append(out, fw.TermCandidate{
			ConceptID: r.conceptID,
			Term: termtypes.Term{
				Text:           r.text,
				Locale:         model.LocaleID(r.locale),
				Status:         model.TermStatus(r.status),
				PartOfSpeech:   r.pos,
				Gender:         r.gender,
				Note:           r.note,
				CompetitorTerm: r.competitor,
				Validity:       r.validity(),
				Forms:          r.formList(),
				Exact:          r.exact,
			},
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate term candidates: %w", err)
	}
	return out, nil
}

func nullableString(b []byte) *string {
	if len(b) == 0 {
		return nil
	}
	s := string(b)
	return &s
}
