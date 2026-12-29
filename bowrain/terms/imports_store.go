package terms

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/storage"
)

// ImportRecord is one terms import: the id the server minted for it, the
// file it last read, who created it and who last updated it, and when.
type ImportRecord struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedBy string    `json:"updated_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ErrImportNotFound is an import the workspace holds no record of.
var ErrImportNotFound = errors.New("no such import")

// ErrNothingImported is an import that ended with an error before any of it was
// stored: no concept of its file is in the workspace, and the import has no
// record. The cause is wrapped beside it.
var ErrNothingImported = errors.New("nothing was imported")

// ImportLedger writes imports and keeps the record of each, so the list a
// person picks an earlier import from is a bounded read and shows an import that
// wrote nothing.
type ImportLedger interface {
	// WriteImport writes one import: the record of src, and the concepts decide
	// returns. All of it is stored, or none of it. decide reads the workspace's
	// terms as they are when the import is written, and no other write of them
	// is stored in between. A store whose writes are not recorded may call
	// decide again, with what another writer stored first.
	//
	// It is ErrImportNotFound when src updates an import that has no record, and
	// ErrNothingImported with the cause for any other error that ended the
	// import before it was stored.
	WriteImport(ctx context.Context, src ImportSource, decide DecideImport) error
	// GetImport reads one import. ok is false when there is none.
	GetImport(ctx context.Context, id string) (ImportRecord, bool, error)
	// Imports lists up to limit imports, the latest updated first.
	Imports(ctx context.Context, limit int) ([]ImportRecord, error)
}

// DecideImport returns what an import writes, given what the workspace holds.
type DecideImport func(held HeldTerms) ([]ImportedConcept, error)

// HeldTerms are a workspace's terms as an import finds them.
type HeldTerms struct {
	// Concepts are the workspace's concepts ordered by id, the shadow namespace
	// included.
	Concepts []HeldConcept
	// Import reads the record of an import (ImportLedger.GetImport).
	Import func(ctx context.Context, id string) (ImportRecord, bool, error)
}

// HeldConcept is a stored concept with its revision.
type HeldConcept struct {
	Concept  termtypes.Concept
	Revision string
}

// ImportedConcept is one concept an import writes.
type ImportedConcept struct {
	Concept termtypes.Concept
	// Prior is the stored concept it replaces, at Revision, and nil for a new
	// one.
	Prior    *termtypes.Concept
	Revision string
}

// WriteImport implements ImportLedger. The import is one transaction that
// takes the workspace's lock first, so a person's edit waits until it is stored
// and is then checked against what it wrote. A store with a recorder hands it
// all of the concepts at once, one write each.
func (tb *PostgresStore) WriteImport(ctx context.Context, src ImportSource, decide DecideImport) error {
	for range rederiveAttempts {
		stored, err := tb.writeImport(ctx, src, decide)
		switch {
		case err == nil, stored, errors.Is(err, ErrImportNotFound):
			return err
		case tb.tx == nil && (errors.Is(err, storage.ErrStale) || errors.Is(err, ErrConceptExists) || errors.Is(err, ErrConceptNotFound)):
			// A store with no recorder takes no lock when it writes a concept, so
			// another write can come first. This one is rolled back, and decided
			// again.
			continue
		default:
			return fmt.Errorf("%w: %w", ErrNothingImported, err)
		}
	}
	return fmt.Errorf("%w: %w", ErrNothingImported, ErrKeptChanging)
}

// writeImport is one attempt of WriteImport. stored reports that the import was
// handed to the database to commit: whether an error then left it stored cannot
// be told.
func (tb *PostgresStore) writeImport(ctx context.Context, src ImportSource, decide DecideImport) (stored bool, err error) {
	tx, err := tb.begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tb.lockWorkspace(ctx, tx); err != nil {
		return false, err
	}
	bound := tb.Bind(tx)
	if src.Update {
		if err := bound.touchImport(ctx, src); err != nil {
			return false, err
		}
	} else if err := bound.createImport(ctx, src); err != nil {
		return false, err
	}
	rows, err := bound.Held(ctx)
	if err != nil {
		return false, err
	}
	held := HeldTerms{Concepts: make([]HeldConcept, len(rows.Concepts)), Import: bound.GetImport}
	for i, c := range rows.Concepts {
		held.Concepts[i] = HeldConcept{Concept: c.Concept, Revision: c.Revision}
	}
	concepts, err := decide(held)
	if err != nil {
		return false, err
	}
	if err := tb.writeAll(ctx, tx, bound, concepts); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// CreateConcepts implements ConceptWriter. The concepts are one transaction. A
// store with a recorder hands it all of them at once, one write each, so the logs
// are read once for all of them.
func (tb *PostgresStore) CreateConcepts(ctx context.Context, concepts []termtypes.Concept) error {
	if len(concepts) == 0 {
		return nil
	}
	tx, err := tb.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tb.lockWorkspace(ctx, tx); err != nil {
		return err
	}
	bound := tb.Bind(tx)
	ids, writes := make([]string, len(concepts)), make([]ImportedConcept, len(concepts))
	for i, c := range concepts {
		ids[i], writes[i].Concept = c.ID, c
	}
	stored, err := bound.ConceptRevisions(ctx, ids)
	if err != nil {
		return err
	}
	if slices.Sort(ids); len(stored) > 0 || len(slices.Compact(ids)) < len(concepts) {
		return ErrConceptExists
	}
	if err := tb.writeAll(ctx, tx, bound, writes); err != nil {
		return err
	}
	return tx.Commit()
}

// writeAll writes concepts on tx, which has the workspace's lock: through the
// recorder, or into the rows of bound for a store without one.
func (tb *PostgresStore) writeAll(ctx context.Context, tx storage.Runner, bound *PostgresStore, concepts []ImportedConcept) error {
	writes := make([]Write, len(concepts))
	for i, c := range concepts {
		var err error
		if c.Concept, err = preparedConcept(c.Concept); err != nil {
			return fmt.Errorf("concept %s: %w", concepts[i].Concept.ID, err)
		}
		if tb.recorder == nil {
			mode := conceptCreate
			if c.Prior != nil {
				mode = conceptUpdate
			}
			if _, err := bound.writeConcept(ctx, c.Concept, "", mode, c.Revision); err != nil {
				return err
			}
			continue
		}
		writes[i].PutConcepts, writes[i].Once = []termtypes.Concept{c.Concept}, true
		if c.Prior != nil {
			writes[i].Prior = []termtypes.Concept{*c.Prior}
		}
	}
	if tb.recorder != nil && len(writes) > 0 {
		if err := tb.recorder.RecordTerms(ctx, tx, bound, writes...); err != nil {
			return fmt.Errorf("record the terms write: %w", err)
		}
	}
	return nil
}

// createImport records a new import.
func (tb *PostgresStore) createImport(ctx context.Context, src ImportSource) error {
	_, err := tb.run().ExecContext(ctx, `
		INSERT INTO tb_imports (workspace_id, id, name, created_by, created_at, updated_by, updated_at)
		VALUES ($1, $2, $3, $4, $5, '', $5)`, tb.workspaceID, src.ID, src.Name, src.By, src.At)
	if err != nil {
		return fmt.Errorf("record import: %w", err)
	}
	return nil
}

// touchImport records that src runs an earlier import again, and is
// ErrImportNotFound when there is no such import.
func (tb *PostgresStore) touchImport(ctx context.Context, src ImportSource) error {
	res, err := tb.run().ExecContext(ctx, `
		UPDATE tb_imports SET name = $3, updated_by = $4, updated_at = $5
		WHERE workspace_id = $1 AND id = $2`, tb.workspaceID, src.ID, src.Name, src.By, src.At)
	if err != nil {
		return fmt.Errorf("update import record: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("update import record: %w", err)
	} else if n == 0 {
		return ErrImportNotFound
	}
	return nil
}

func (tb *PostgresStore) GetImport(ctx context.Context, id string) (ImportRecord, bool, error) {
	var r ImportRecord
	err := tb.run().QueryRowContext(ctx, `
		SELECT id, name, created_by, created_at, updated_by, updated_at
		FROM tb_imports WHERE workspace_id = $1 AND id = $2`, tb.workspaceID, id).
		Scan(&r.ID, &r.Name, &r.CreatedBy, &r.CreatedAt, &r.UpdatedBy, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("read import record: %w", err)
	}
	return r, true, nil
}

func (tb *PostgresStore) Imports(ctx context.Context, limit int) ([]ImportRecord, error) {
	rows, err := tb.run().QueryContext(ctx, `
		SELECT id, name, created_by, created_at, updated_by, updated_at
		FROM tb_imports WHERE workspace_id = $1
		ORDER BY updated_at DESC, id LIMIT $2`, tb.workspaceID, limit)
	if err != nil {
		return nil, fmt.Errorf("list imports: %w", err)
	}
	defer rows.Close()
	out := []ImportRecord{}
	for rows.Next() {
		var r ImportRecord
		if err := rows.Scan(&r.ID, &r.Name, &r.CreatedBy, &r.CreatedAt, &r.UpdatedBy, &r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan import record: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// memoryImports are the in-memory import records the revisioned wrapper keeps.
type memoryImports struct {
	mu      sync.Mutex
	records map[string]ImportRecord
}

// next is the record that src leaves: a new one, or the earlier import's with
// who runs it now.
func (m *memoryImports) next(src ImportSource) (ImportRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[src.ID]
	switch {
	case src.Update && !ok:
		return r, ErrImportNotFound
	case src.Update:
		r.Name, r.UpdatedBy, r.UpdatedAt = src.Name, src.By, src.At
		return r, nil
	case ok:
		return r, fmt.Errorf("record import: %s exists", src.ID)
	}
	return ImportRecord{ID: src.ID, Name: src.Name, CreatedBy: src.By, CreatedAt: src.At, UpdatedAt: src.At}, nil
}

func (m *memoryImports) put(r ImportRecord) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.records == nil {
		m.records = map[string]ImportRecord{}
	}
	m.records[r.ID] = r
}

func (m *memoryImports) GetImport(_ context.Context, id string) (ImportRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[id]
	return r, ok, nil
}

func (m *memoryImports) Imports(_ context.Context, limit int) ([]ImportRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ImportRecord, 0, len(m.records))
	for _, r := range m.records {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b ImportRecord) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
