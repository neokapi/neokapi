package terms

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The writes of a store whose writes are recorded. Each runs in one
// transaction: it takes the workspace's lock, checks the write against the
// rows the way the direct write does (the same errors, the same revisions),
// and hands the write to the recorder, which records it and brings the rows to
// what the logs fold to. A write the review gate refuses is recorded as a
// suggestion and leaves the rows as they were.

// recordConcept is writeConcept for a recorded store. It returns the concept's
// revision after the write, empty when the write stands as a suggestion.
func (tb *PostgresStore) recordConcept(ctx context.Context, concept termtypes.Concept, stream string, mode conceptWrite, base string) (string, error) {
	tx, err := tb.begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tb.lockWorkspace(ctx, tx); err != nil {
		return "", err
	}
	bound := tb.Bind(tx)
	current, rev, err := bound.scanConceptAt(ctx, concept.ID)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	switch mode {
	case conceptUpdate:
		if !exists {
			return "", ErrConceptNotFound
		}
		if rev != base {
			return "", &StaleConceptError{Current: current, Revision: rev}
		}
	default:
		if exists {
			return "", ErrConceptExists
		}
	}
	w := Write{Stream: stream, PutConcepts: []termtypes.Concept{concept}}
	if exists {
		w.Prior = []termtypes.Concept{current}
	}
	if err := tb.recorder.RecordTerms(ctx, tx, bound, w); err != nil {
		return "", fmt.Errorf("record the terms write: %w", err)
	}
	_, next, err := bound.scanConceptAt(ctx, concept.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return next, nil
}

// recordDeletes deletes concepts at the revisions their caller read (id to
// revision). With strict, a concept that is gone is ErrConceptNotFound;
// otherwise it is skipped. A concept that moved is a *StaleConceptError, and
// nothing is deleted.
func (tb *PostgresStore) recordDeletes(ctx context.Context, revs map[string]string, strict bool) error {
	tx, err := tb.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tb.lockWorkspace(ctx, tx); err != nil {
		return err
	}
	bound := tb.Bind(tx)
	var w Write
	for _, id := range slices.Sorted(maps.Keys(revs)) {
		current, rev, err := bound.scanConceptAt(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			if strict {
				return ErrConceptNotFound
			}
			continue
		}
		if err != nil {
			return err
		}
		if rev != revs[id] {
			return &StaleConceptError{Current: current, Revision: rev}
		}
		w.DeleteConcepts = append(w.DeleteConcepts, id)
		w.Prior = append(w.Prior, current)
	}
	if len(w.DeleteConcepts) > 0 {
		if err := tb.recorder.RecordTerms(ctx, tx, bound, w); err != nil {
			return fmt.Errorf("record the terms write: %w", err)
		}
	}
	return tx.Commit()
}

// recordRelation is AddRelationWithStream for a recorded store.
func (tb *PostgresStore) recordRelation(ctx context.Context, rel termtypes.ConceptRelation, stream string) error {
	tx, err := tb.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tb.lockWorkspace(ctx, tx); err != nil {
		return err
	}
	bound := tb.Bind(tx)
	w := Write{Stream: stream}
	for _, end := range []struct{ role, id string }{{"source", rel.SourceID}, {"target", rel.TargetID}} {
		c, err := bound.scanConcept(ctx, end.id)
		if errors.Is(err, sql.ErrNoRows) {
			return refusal.Newf("%s concept not found: %s", end.role, end.id)
		}
		if err != nil {
			return err
		}
		w.Endpoints = append(w.Endpoints, c)
	}
	if rel.CreatedAt.IsZero() {
		rel.CreatedAt = time.Now()
	}
	w.PutRelations = []termtypes.ConceptRelation{rel}
	if err := tb.recorder.RecordTerms(ctx, tx, bound, w); err != nil {
		return fmt.Errorf("record the terms write: %w", err)
	}
	return tx.Commit()
}

// recordRelationDelete is DeleteRelation for a recorded store.
func (tb *PostgresStore) recordRelationDelete(ctx context.Context, id string) error {
	tx, err := tb.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tb.lockWorkspace(ctx, tx); err != nil {
		return err
	}
	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM tb_relations WHERE workspace_id = $1 AND id = $2`, tb.workspaceID, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("relation not found: %s", id)
	}
	if err != nil {
		return fmt.Errorf("read relation %s: %w", id, err)
	}
	w := Write{DeleteRelations: []string{id}}
	if err := tb.recorder.RecordTerms(ctx, tx, tb.Bind(tx), w); err != nil {
		return fmt.Errorf("record the terms write: %w", err)
	}
	return tx.Commit()
}
