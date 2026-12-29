package terms

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/storage"
	fw "github.com/neokapi/neokapi/terms"
)

// WithRevisions gives a store without revisions of its own, such as an
// in-memory one, the write rules of PostgresStore: AddConcept creates and
// never replaces, and a concept changes only through UpdateConcept at the
// revision the writer read. Its checks and writes run under one lock, so they
// refuse exactly what the PostgreSQL statements refuse.
func WithRevisions(inner fw.Store) Store {
	return &revisioned{Store: inner, memoryImports: &memoryImports{}, revs: map[string]string{}}
}

type revisioned struct {
	fw.Store
	*memoryImports
	mu   sync.Mutex
	revs map[string]string
}

// revLocked returns the revision of a stored concept, issuing one for a
// concept written to the inner store directly.
func (r *revisioned) revLocked(id string) string {
	rev, ok := r.revs[id]
	if !ok {
		rev = storage.NewRevision()
		r.revs[id] = rev
	}
	return rev
}

func (r *revisioned) GetConceptAt(ctx context.Context, id string) (termtypes.Concept, string, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok, err := r.Store.GetConcept(ctx, id)
	if err != nil || !ok {
		return termtypes.Concept{}, "", false, err
	}
	return c, r.revLocked(id), true, nil
}

// GetRelation implements Store. An inner store that finds no relation by its
// id is an error, since a list of relations leaves some out.
func (r *revisioned) GetRelation(ctx context.Context, id string) (termtypes.ConceptRelation, bool, error) {
	inner, ok := r.Store.(interface {
		GetRelation(ctx context.Context, id string) (termtypes.ConceptRelation, bool, error)
	})
	if !ok {
		return termtypes.ConceptRelation{}, false, errors.New("terms: this store finds no relation by its id")
	}
	return inner.GetRelation(ctx, id)
}

func (r *revisioned) ConceptRevisions(ctx context.Context, ids []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		_, ok, err := r.Store.GetConcept(ctx, id)
		if err != nil {
			return nil, err
		}
		if ok {
			out[id] = r.revLocked(id)
		}
	}
	return out, nil
}

func (r *revisioned) createLocked(ctx context.Context, concept termtypes.Concept, stream string) (string, error) {
	_, ok, err := r.Store.GetConcept(ctx, concept.ID)
	if err != nil {
		return "", err
	}
	if ok {
		return "", ErrConceptExists
	}
	if err := r.Store.AddConceptWithStream(ctx, concept, stream); err != nil {
		return "", err
	}
	rev := storage.NewRevision()
	r.revs[concept.ID] = rev
	return rev, nil
}

func (r *revisioned) CreateConcept(ctx context.Context, concept termtypes.Concept, stream string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.createLocked(ctx, concept, stream)
}

// CreateConcepts implements ConceptWriter. The concepts are checked before the
// first of them is stored.
func (r *revisioned) CreateConcepts(ctx context.Context, concepts []termtypes.Concept) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	given := map[string]bool{}
	prepared := make([]termtypes.Concept, len(concepts))
	for i, c := range concepts {
		_, stored, err := r.Store.GetConcept(ctx, c.ID)
		if err != nil {
			return err
		}
		if stored || given[c.ID] {
			return ErrConceptExists
		}
		given[c.ID] = true
		if prepared[i], err = preparedConcept(c); err != nil {
			return fmt.Errorf("concept %s: %w", c.ID, err)
		}
	}
	for _, c := range prepared {
		if _, err := r.createLocked(ctx, c, ""); err != nil {
			return err
		}
	}
	return nil
}

func (r *revisioned) UpdateConcept(ctx context.Context, concept termtypes.Concept, stream, base string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, ok, err := r.Store.GetConcept(ctx, concept.ID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrConceptNotFound
	}
	if rev := r.revLocked(concept.ID); rev != base {
		return "", &StaleConceptError{Current: current, Revision: rev}
	}
	if err := r.Store.AddConceptWithStream(ctx, concept, stream); err != nil {
		return "", err
	}
	rev := storage.NewRevision()
	r.revs[concept.ID] = rev
	return rev, nil
}

// WriteImport implements ImportLedger. What the import writes is checked before
// the first of it is stored, under the lock every write takes.
func (r *revisioned) WriteImport(ctx context.Context, src ImportSource, decide DecideImport) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	nothing := func(err error) error { return fmt.Errorf("%w: %w", ErrNothingImported, err) }
	record, err := r.next(src)
	if errors.Is(err, ErrImportNotFound) {
		return err
	}
	if err != nil {
		return nothing(err)
	}
	all, err := r.Store.Concepts(ctx)
	if err != nil {
		return nothing(err)
	}
	slices.SortFunc(all, func(a, b termtypes.Concept) int { return strings.Compare(a.ID, b.ID) })
	held := HeldTerms{Import: r.GetImport}
	for _, c := range all {
		held.Concepts = append(held.Concepts, HeldConcept{Concept: cloneConcept(c), Revision: r.revLocked(c.ID)})
	}
	writes, err := decide(held)
	if err != nil {
		return nothing(err)
	}
	for i := range writes {
		if writes[i].Concept, err = preparedConcept(writes[i].Concept); err != nil {
			return nothing(err)
		}
	}
	for _, w := range writes {
		if err := r.Store.AddConceptWithStream(ctx, w.Concept, ""); err != nil {
			return err
		}
		r.revs[w.Concept.ID] = storage.NewRevision()
	}
	r.put(record)
	return nil
}

func (r *revisioned) AddConcept(ctx context.Context, concept termtypes.Concept) error {
	return r.AddConceptWithStream(ctx, concept, "")
}

func (r *revisioned) AddConceptWithStream(ctx context.Context, concept termtypes.Concept, stream string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err := r.createLocked(ctx, concept, stream)
	return err
}

// DeleteConcept refuses, as the PostgreSQL store's does.
func (r *revisioned) DeleteConcept(context.Context, string) error {
	return ErrDeleteNeedsRevision
}

func (r *revisioned) DeleteConceptAt(ctx context.Context, id, base string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, ok, err := r.Store.GetConcept(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrConceptNotFound
	}
	if rev := r.revLocked(id); rev != base {
		return &StaleConceptError{Current: current, Revision: rev}
	}
	if err := r.Store.DeleteConcept(ctx, id); err != nil {
		return err
	}
	delete(r.revs, id)
	return nil
}

func (r *revisioned) DeleteConceptsAt(ctx context.Context, revs map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := slices.Sorted(maps.Keys(revs))
	var held []string
	for _, id := range ids {
		current, ok, err := r.Store.GetConcept(ctx, id)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if rev := r.revLocked(id); rev != revs[id] {
			return &StaleConceptError{Current: current, Revision: rev}
		}
		held = append(held, id)
	}
	for _, id := range held {
		if err := r.Store.DeleteConcept(ctx, id); err != nil {
			return err
		}
		delete(r.revs, id)
	}
	return nil
}
