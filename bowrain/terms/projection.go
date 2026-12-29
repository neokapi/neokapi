package terms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/storage"
	fw "github.com/neokapi/neokapi/terms"
)

// A workspace's terms are a read model of the logs of its projects. A store
// opened with a recorder (WithRecorder) writes no row itself: each write is
// checked against the rows, recorded as an operation, and the recorder then
// brings the rows to what the logs fold to through Replace, the one writer of
// the terms tables.

// ProjectedConcept is one concept as the logs fold it: the concept, the stream
// it was last put on, and its revision, which names what it was folded from.
type ProjectedConcept struct {
	Concept  termtypes.Concept
	Stream   string
	Revision string
}

// ProjectedRelation is one relation as the logs fold it.
type ProjectedRelation struct {
	Relation termtypes.ConceptRelation
	Stream   string
}

// Projection is a workspace's terms as the logs of its projects fold them.
type Projection struct {
	Concepts  []ProjectedConcept
	Relations []ProjectedRelation
	// Recorded and RecordedRelations hold, by id, every concept and relation
	// the logs give an account of: a write the review gate admitted put or
	// deleted it. Replace deletes the row of nothing else.
	Recorded          map[string]bool
	RecordedRelations map[string]bool
}

// ErrUnrecorded refuses a Replace that would delete a row no log ever
// recorded: the logs give no account of it, so folding them cannot be the
// reason it goes.
var ErrUnrecorded = errors.New("terms: the logs never recorded the rows this would delete")

// Replace brings the workspace's terms rows to p: a concept whose revision
// differs is written again with its terms, one p does not hold is deleted, and
// the relations are written as p holds them. The workspace's terms revision
// moves when anything changed. It is the one writer of the terms tables for a
// store whose writes are recorded.
//
// It refuses with ErrUnrecorded, and changes nothing, when it would delete a
// concept or a relation that p.Recorded or p.RecordedRelations does not name.
func (tb *PostgresStore) Replace(ctx context.Context, p Projection) error {
	tx, err := tb.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	held := map[string]string{}
	rows, err := tx.QueryContext(ctx, `SELECT id, revision FROM tb_concepts WHERE workspace_id = $1`, tb.workspaceID)
	if err != nil {
		return fmt.Errorf("read the concepts held: %w", err)
	}
	for rows.Next() {
		var id, rev string
		if err := rows.Scan(&id, &rev); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read the concepts held: %w", err)
		}
		held[id] = rev
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}

	var write []ProjectedConcept
	want := map[string]bool{}
	for _, pc := range p.Concepts {
		want[pc.Concept.ID] = true
		if rev, ok := held[pc.Concept.ID]; !ok || rev != pc.Revision {
			write = append(write, pc)
		}
	}
	if err := tb.putConceptRows(ctx, tx, write); err != nil {
		return err
	}
	changed := len(write) > 0
	var gone, unrecorded []string
	for id := range held {
		if !want[id] {
			gone = append(gone, id)
			if !p.Recorded[id] {
				unrecorded = append(unrecorded, id)
			}
		}
	}
	if len(unrecorded) > 0 {
		slices.Sort(unrecorded)
		return fmt.Errorf("%w: concepts %s", ErrUnrecorded, strings.Join(unrecorded, ", "))
	}
	if len(gone) > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tb_concepts WHERE workspace_id = $1 AND id = ANY($2)`, tb.workspaceID, gone); err != nil {
			return fmt.Errorf("delete concepts: %w", err)
		}
		changed = true
	}
	relChanged, err := tb.replaceRelations(ctx, tx, p.Relations, p.RecordedRelations)
	if err != nil {
		return err
	}
	if !changed && !relChanged {
		return tx.Commit()
	}
	if err := tb.bumpRevision(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// putConceptRows writes the rows of projected concepts, and replaces their terms.
func (tb *PostgresStore) putConceptRows(ctx context.Context, tx storage.Runner, concepts []ProjectedConcept) error {
	if len(concepts) == 0 {
		return nil
	}
	var ids []string
	var rows, terms [][]any
	for _, pc := range concepts {
		concept := fw.NormalizedConcept(pc.Concept)
		var propsJSON []byte
		if len(concept.Properties) > 0 {
			propsJSON, _ = json.Marshal(concept.Properties)
		}
		source := concept.Source
		if source == "" {
			source = termtypes.TermSourceTerminology
		}
		ids = append(ids, concept.ID)
		rows = append(rows, []any{concept.ID, tb.workspaceID, pc.Stream, concept.Domain, concept.Definition,
			nullableString(propsJSON), string(source), concept.DoNotTranslate, concept.Advisory,
			concept.CreatedAt, concept.UpdatedAt, pc.Revision})
		terms = append(terms, tb.termRows(concept)...)
	}
	if err := insertRows(ctx, tx, `
		INSERT INTO tb_concepts (id, workspace_id, stream, domain, definition, properties, source, do_not_translate, advisory, created_at, updated_at, revision)`,
		rows, `
		ON CONFLICT (workspace_id, id) DO UPDATE SET
			stream = EXCLUDED.stream, domain = EXCLUDED.domain, definition = EXCLUDED.definition,
			properties = EXCLUDED.properties, source = EXCLUDED.source, do_not_translate = EXCLUDED.do_not_translate,
			advisory = EXCLUDED.advisory, created_at = EXCLUDED.created_at, updated_at = EXCLUDED.updated_at,
			revision = EXCLUDED.revision`); err != nil {
		return fmt.Errorf("write concepts: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM tb_terms WHERE workspace_id = $1 AND concept_id = ANY($2)", tb.workspaceID, ids); err != nil {
		return fmt.Errorf("delete old terms: %w", err)
	}
	if err := insertRows(ctx, tx, `
		INSERT INTO tb_terms (workspace_id, concept_id, text, text_lower, text_normalized, locale, status, part_of_speech, gender, note, competitor_term, valid_from, valid_to, tags, forms, exact)`,
		terms, ""); err != nil {
		return fmt.Errorf("insert terms: %w", err)
	}
	return nil
}

// termRows are the values of a concept's terms rows, in the order of the columns
// that putConceptRows lists.
func (tb *PostgresStore) termRows(concept termtypes.Concept) [][]any {
	var rows [][]any
	for _, term := range concept.Terms {
		validFrom, validTo, tags := pgValidityColumns(term.Validity)
		rows = append(rows, []any{tb.workspaceID, concept.ID, term.Text, strings.ToLower(term.Text), fw.NormalizeTerm(term.Text),
			string(term.Locale), string(term.Status),
			term.PartOfSpeech, term.Gender, term.Note, term.CompetitorTerm,
			validFrom, validTo, tags, fw.FormsColumn(term.Forms), term.Exact})
	}
	return rows
}

// rowsPerInsert is how many rows insertRows writes with one statement. A
// statement of PostgreSQL has at most 65,535 parameters.
const rowsPerInsert = 500

// insertRows inserts rows, several in one statement, so that a write of many
// concepts doesn't wait for the database at each of them. insert is the statement
// up to its values, and after what follows them.
func insertRows(ctx context.Context, tx storage.Runner, insert string, rows [][]any, after string) error {
	for some := range slices.Chunk(rows, rowsPerInsert) {
		var q strings.Builder
		q.WriteString(insert)
		q.WriteString(" VALUES ")
		var args []any
		for i, row := range some {
			if i > 0 {
				q.WriteString(", ")
			}
			for j, v := range row {
				args = append(args, v)
				q.WriteString([]string{"(", ", "}[min(j, 1)])
				q.WriteString("$" + strconv.Itoa(len(args)))
			}
			q.WriteString(")")
		}
		q.WriteString(after)
		if _, err := tx.ExecContext(ctx, q.String(), args...); err != nil {
			return err
		}
	}
	return nil
}

// replaceRelations writes the workspace's relations as want holds them and
// reports whether any row changed. A relation held that want leaves out and
// recorded does not name is ErrUnrecorded.
func (tb *PostgresStore) replaceRelations(ctx context.Context, tx storage.Runner, want []ProjectedRelation, recorded map[string]bool) (bool, error) {
	held, err := tb.Bind(tx).ListRelations(ctx, nil)
	if err != nil {
		return false, err
	}
	wanted := map[string]bool{}
	for _, w := range want {
		wanted[w.Relation.ID] = true
	}
	var unrecorded []string
	for _, r := range held {
		if !wanted[r.ID] && !recorded[r.ID] {
			unrecorded = append(unrecorded, r.ID)
		}
	}
	if len(unrecorded) > 0 {
		slices.Sort(unrecorded)
		return false, fmt.Errorf("%w: relations %s", ErrUnrecorded, strings.Join(unrecorded, ", "))
	}
	streams := map[string]string{}
	rows, err := tx.QueryContext(ctx, `SELECT id, stream FROM tb_relations WHERE workspace_id = $1`, tb.workspaceID)
	if err != nil {
		return false, fmt.Errorf("read the relations held: %w", err)
	}
	for rows.Next() {
		var id, stream string
		if err := rows.Scan(&id, &stream); err != nil {
			_ = rows.Close()
			return false, err
		}
		streams[id] = stream
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	same := len(held) == len(want)
	if same {
		byID := map[string]termtypes.ConceptRelation{}
		for _, r := range held {
			byID[r.ID] = r
		}
		for _, w := range want {
			h, ok := byID[w.Relation.ID]
			if !ok || streams[w.Relation.ID] != w.Stream || !SameRelation(h, w.Relation) {
				same = false
				break
			}
		}
	}
	if same {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tb_relations WHERE workspace_id = $1`, tb.workspaceID); err != nil {
		return false, fmt.Errorf("delete relations: %w", err)
	}
	for _, w := range want {
		rel := w.Relation
		validFrom, validTo, tags := pgValidityColumns(rel.Validity)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO tb_relations (id, workspace_id, source_id, target_id, relation, note, stream, valid_from, valid_to, tags, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			rel.ID, tb.workspaceID, rel.SourceID, rel.TargetID, rel.RelationType, rel.Note, w.Stream,
			validFrom, validTo, tags, rel.CreatedAt); err != nil {
			return false, fmt.Errorf("write relation %s: %w", rel.ID, err)
		}
	}
	return true, nil
}

// SameRelation reports whether two relations say the same thing.
func SameRelation(a, b termtypes.ConceptRelation) bool {
	ja, _ := json.Marshal(struct {
		S, T, R, N string
		V          any
	}{a.SourceID, a.TargetID, a.RelationType, a.Note, StoredValidity(a.Validity)})
	jb, _ := json.Marshal(struct {
		S, T, R, N string
		V          any
	}{b.SourceID, b.TargetID, b.RelationType, b.Note, StoredValidity(b.Validity)})
	return string(ja) == string(jb)
}

// StoredValidity is v as the terms store gives it back: in one time zone, to
// the microsecond, and nil when it limits nothing.
func StoredValidity(v *graph.Validity) *graph.Validity {
	if v == nil || (v.ValidFrom == nil && v.ValidTo == nil && len(v.Tags) == 0) {
		return nil
	}
	at := func(t *time.Time) *time.Time {
		if t == nil {
			return nil
		}
		u := t.UTC().Truncate(time.Microsecond)
		return &u
	}
	return &graph.Validity{ValidFrom: at(v.ValidFrom), ValidTo: at(v.ValidTo), Tags: v.Tags}
}

// Locked runs fn on a transaction that holds the workspace's terms lock, with
// this store bound to it, and commits when fn returns nil. It is how a write
// recorded straight in a log, by a push or a review decision, reaches the rows
// without crossing a recorded write.
func (tb *PostgresStore) Locked(ctx context.Context, fn func(bound *PostgresStore) error) error {
	tx, err := tb.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tb.lockWorkspace(ctx, tx); err != nil {
		return err
	}
	if err := fn(tb.Bind(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

// LockFirst is a recorder that locks something of its own before the
// store's lock, on the same transaction: the logs it records in, which every
// writer of them locks before the terms store, so two transactions never
// wait on each other in opposite orders.
type LockFirst interface {
	LockFirst(ctx context.Context, tx storage.Runner) error
}

// lockWorkspace serializes the recorded writes of one workspace's terms, on
// tx, so each write folds the logs as the one before it left them. A
// recorder's own lock comes first (LockFirst).
func (tb *PostgresStore) lockWorkspace(ctx context.Context, tx storage.Runner) error {
	if first, ok := tb.recorder.(LockFirst); ok {
		if err := first.LockFirst(ctx, tx); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('tb_projection:' || $1))`, tb.workspaceID); err != nil {
		return fmt.Errorf("lock the workspace's terms: %w", err)
	}
	return nil
}

// Held is the workspace's terms as the rows hold them, the shadow namespace
// included: every concept with its stream and revision, and every relation
// with its stream. It is what a fold of the logs is checked against before it
// replaces the rows.
func (tb *PostgresStore) Held(ctx context.Context) (Projection, error) {
	var out Projection
	type held struct{ stream, revision string }
	byID := map[string]held{}
	rows, err := tb.run().QueryContext(ctx, `SELECT id, stream, revision FROM tb_concepts WHERE workspace_id = $1 ORDER BY id`, tb.workspaceID)
	if err != nil {
		return out, fmt.Errorf("read the concepts held: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		var h held
		if err := rows.Scan(&id, &h.stream, &h.revision); err != nil {
			_ = rows.Close()
			return out, fmt.Errorf("read the concepts held: %w", err)
		}
		ids = append(ids, id)
		byID[id] = h
	}
	if err := rows.Close(); err != nil {
		return out, err
	}
	concepts, err := tb.scanConcepts(ctx, ids)
	if err != nil {
		return out, err
	}
	for _, c := range concepts {
		h := byID[c.ID]
		out.Concepts = append(out.Concepts, ProjectedConcept{Concept: c, Stream: h.stream, Revision: h.revision})
	}
	relRows, err := tb.run().QueryContext(ctx, `
		SELECT id, source_id, target_id, relation, note, valid_from, valid_to, tags, created_at
		FROM tb_relations WHERE workspace_id = $1 ORDER BY id`, tb.workspaceID)
	if err != nil {
		return out, fmt.Errorf("read the relations held: %w", err)
	}
	rels, err := pgScanRelations(relRows, nil)
	_ = relRows.Close()
	if err != nil {
		return out, err
	}
	streams := map[string]string{}
	srows, err := tb.run().QueryContext(ctx, `SELECT id, stream FROM tb_relations WHERE workspace_id = $1`, tb.workspaceID)
	if err != nil {
		return out, fmt.Errorf("read the relations held: %w", err)
	}
	for srows.Next() {
		var id, stream string
		if err := srows.Scan(&id, &stream); err != nil {
			_ = srows.Close()
			return out, err
		}
		streams[id] = stream
	}
	if err := srows.Close(); err != nil {
		return out, err
	}
	for _, r := range rels {
		out.Relations = append(out.Relations, ProjectedRelation{Relation: r, Stream: streams[r.ID]})
	}
	return out, nil
}
