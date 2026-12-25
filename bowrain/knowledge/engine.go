package knowledge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"

	"github.com/neokapi/neokapi/bowrain/core/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/venue"
)

// ---------------------------------------------------------------------------
// Engine dependencies (small interfaces the engine defines for itself)
//
// Following "accept interfaces, return structs", the blast-radius engine depends
// only on the narrow slices of the platform stores it actually calls. The real
// PostgreSQL ContentStore and the framework terms store satisfy these directly
// (or via thin adapters); tests inject in-memory fakes and the framework
// in-memory terms so the whole read side runs without a database.
// ---------------------------------------------------------------------------

// BlockSource is the slice of the content store the engine walks to gather the
// stored blocks a change-set or concept is evaluated against. The real bowrain
// ContentStore satisfies it directly.
type BlockSource interface {
	// ListWorkspaceProjects returns the workspace's active projects.
	ListWorkspaceProjects(ctx context.Context, workspaceID string) ([]*store.Project, error)
	// ListStreams returns a project's streams, used to confirm a pilot stream
	// exists before querying it (the walk always includes "main").
	ListStreams(ctx context.Context, projectID string, includeArchived bool) ([]*store.Stream, error)
	// GetBlocks returns the blocks matching the query (project + stream scoped).
	GetBlocks(ctx context.Context, query store.BlockQuery) ([]*venue.StoredBlock, error)
}

// CollectionResolver is an optional capability of a BlockSource: it maps a
// stored block's item to its collection so the blast radius can group by
// collection. When a BlockSource does not implement it (or a lookup fails), the
// engine falls back to grouping blocks by their item name. The real
// ContentStore implements it.
type CollectionResolver interface {
	GetItem(ctx context.Context, projectID, stream, itemName string) (*store.Item, error)
	GetCollection(ctx context.Context, projectID, collectionID string) (*store.Collection, error)
}

// ConceptStore is the slice of the framework terms the engine reads to build
// the before/after candidate terms stores. The framework terms (in-memory and
// SQLite Store) satisfies it.
type ConceptStore interface {
	// GetConcept returns a concept by ID; ok is false when it is absent.
	GetConcept(ctx context.Context, id string) (termtypes.Concept, bool, error)
	// RelationsOf returns every relation touching the concept (either
	// direction); a nil scope means no validity filtering.
	RelationsOf(ctx context.Context, conceptID string, scope *graph.Scope) ([]termtypes.ConceptRelation, error)
}

// Compile-time proof that the production stores satisfy the engine's interfaces,
// so the read side runs against the real platform without adapters: the bowrain
// ContentStore is a BlockSource and a CollectionResolver, the framework terms
// store is a ConceptStore.
var (
	_ BlockSource        = (store.ContentStore)(nil)
	_ CollectionResolver = (store.ContentStore)(nil)
	_ ConceptStore       = (terms.Store)(nil)
)

// Engine computes the read-side analytics of the brand knowledge graph: the
// blast radius of a change-set over stored content (EvaluateChangeSet) and the
// where-used footprint of a concept (ConceptUsage). It holds no state of its
// own beyond its store dependencies, so a single engine is safe to reuse across
// requests. The governance Store is retained for the mutation paths (merge,
// pilots) that build on the same engine; the read methods do not require it and
// tolerate a nil store.
type Engine struct {
	blocks   BlockSource
	concepts ConceptStore
	store    Store
	applied  func() error
	released *released
}

// NewEngine constructs an Engine over the given store slices. store (the
// governance Store) may be nil for read-only use.
func NewEngine(blocks BlockSource, concepts ConceptStore, store Store) *Engine {
	return &Engine{blocks: blocks, concepts: concepts, store: store}
}

// WithApplied returns the engine with a check that a merge makes when it has
// applied its operations and before it records the change-set as merged. The
// check's error ends the merge.
func (e *Engine) WithApplied(check func() error) *Engine {
	out := *e
	out.applied = check
	return &out
}

// ---------------------------------------------------------------------------
// Candidate builders
//
// A preview compares the live graph with a private copy after applying the
// proposed changes in order. It writes nothing to the workspace.
// ---------------------------------------------------------------------------

// ApplyOpsToTerms applies the operations to a deep copy of base. An edit must
// name an existing concept, and a status change must start at the status
// the term has at that step in the sequence.
func ApplyOpsToTerms(ctx context.Context, base *terms.InMemoryStore, ops []ChangeSetOp) (*terms.InMemoryStore, error) {
	after, err := cloneInMemoryTerms(ctx, base)
	if err != nil {
		return nil, fmt.Errorf("clone base terms: %w", err)
	}
	for _, op := range ops {
		if err := applyTermsOp(ctx, after, op); err != nil {
			return nil, err
		}
	}
	return after, nil
}

// applyTermsOp applies a single concept/term/relation op to tb. tb is the minimal
// Terminology write surface (GetConcept/AddConcept/DeleteConcept/AddRelation/
// DeleteRelation), so the same op-application logic drives both the in-memory
// candidate snapshot (ApplyOpsToTerms) and the live workspace terms at
// merge time (MergeChangeSet).
func applyTermsOp(ctx context.Context, tb terms.Terminology, op ChangeSetOp) error {
	switch op.Op {
	case OpLogRelease:
		// The server puts the log's operations in force around the merge;
		// the terms store has nothing to apply.
		return nil

	case OpConceptCreate:
		var p ConceptCreatePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		return createConcept(ctx, tb, op, p.Concept)

	case OpConceptUpdate:
		var p ConceptUpdatePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		return editConcept(ctx, tb, op.Op, p.ConceptID, func(c *termtypes.Concept) error {
			*c = p.appliedTo(*c)
			return nil
		})

	case OpConceptDelete:
		var p ConceptDeletePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		w, ok := tb.(sqlterms.ConceptWriter)
		if ok && p.Revision == "" {
			return &staleOpError{OpConflict{Seq: op.Seq, ConceptID: p.ConceptID, Reason: deleteNamesNoRevision}}
		}
		if done, err := takeFromProject(ctx, tb, op, p); done || err != nil {
			return err
		}
		if !ok {
			// A private in-memory copy: the preview's "after" graph.
			if err := tb.DeleteConcept(ctx, p.ConceptID); err != nil && !isNotFound(err) {
				return fmt.Errorf("%s: %w", op.Op, err)
			}
			return nil
		}
		err := w.DeleteConceptAt(ctx, p.ConceptID, p.Revision)
		var stale *sqlterms.StaleConceptError
		switch {
		case err == nil, errors.Is(err, sqlterms.ErrConceptNotFound):
			return nil
		case errors.As(err, &stale):
			current := stale.Current
			return &staleOpError{OpConflict{Seq: op.Seq, ConceptID: p.ConceptID, Reason: deleteChanged, Current: &current}}
		default:
			return fmt.Errorf("%s: %w", op.Op, err)
		}

	case OpTermAdd:
		var p TermAddPayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		return editConcept(ctx, tb, op.Op, p.ConceptID, func(c *termtypes.Concept) error {
			if idx := findTerm(c.Terms, p.Term.Locale, p.Term.Text); idx >= 0 {
				held := c.Terms[idx]
				if sameTerm(held, p.Term) {
					return nil
				}
				return &staleOpError{OpConflict{Seq: op.Seq, ConceptID: c.ID, Reason: fmt.Sprintf(
					"term %q (%s) was added already, with status %q. Change its status with term.status", held.Text, held.Locale, held.Status)}}
			}
			c.Terms = append(copyTerms(c.Terms), p.Term)
			return nil
		})

	case OpTermUpdate:
		var p TermUpdatePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		return editConcept(ctx, tb, op.Op, p.ConceptID, func(c *termtypes.Concept) error {
			idx, err := checkedTerm(c, op, p.Locale, p.Text, p.Term.Status)
			if err != nil {
				return err
			}
			if terms.IsGovernedStatus(p.Term.Status) && termtypes.TermIdentity(c.Terms[idx]) != termtypes.TermIdentity(p.Term) {
				return fmt.Errorf("%s: rename a %s term with term.remove and term.add", op.Op, p.Term.Status)
			}
			list := copyTerms(c.Terms)
			list[idx] = p.Term
			c.Terms = list
			return nil
		})

	case OpTermRemove:
		var p TermRemovePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		return editConcept(ctx, tb, op.Op, p.ConceptID, func(c *termtypes.Concept) error {
			idx, err := checkedTerm(c, op, p.Locale, p.Text, p.From)
			if err != nil {
				return err
			}
			list := copyTerms(c.Terms)
			c.Terms = slices.Delete(list, idx, idx+1)
			return nil
		})

	case OpTermStatus:
		var p TermStatusPayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		return editConcept(ctx, tb, op.Op, p.ConceptID, func(c *termtypes.Concept) error {
			idx, err := checkedTerm(c, op, p.Locale, p.Text, p.From)
			if err != nil {
				return err
			}
			list := copyTerms(c.Terms)
			list[idx].Status = p.To
			if p.Validity != nil {
				list[idx].Validity = p.Validity
			}
			c.Terms = list
			return nil
		})

	case OpRelationAdd:
		var p RelationAddPayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		if _, ok := tb.(sqlterms.ConceptWriter); ok {
			held, err := storedRelation(ctx, tb, p.Relation.ID)
			if err != nil {
				return fmt.Errorf("%s: %w", op.Op, err)
			}
			if conflict := relationConflict(op, p, held); conflict != nil {
				return &staleOpError{*conflict}
			}
		}
		if err := tb.AddRelation(ctx, p.Relation); err != nil {
			return fmt.Errorf("%s: %w", op.Op, err)
		}
		return nil

	case OpRelationRemove:
		var p RelationRemovePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		if _, ok := tb.(sqlterms.ConceptWriter); ok && p.Relation != nil {
			held, err := storedRelation(ctx, tb, p.RelationID)
			if err != nil {
				return fmt.Errorf("%s: %w", op.Op, err)
			}
			if conflict := removalConflict(op, p, held); conflict != nil {
				return &staleOpError{*conflict}
			}
		}
		if err := tb.DeleteRelation(ctx, p.RelationID); err != nil && !isNotFound(err) {
			return fmt.Errorf("%s: %w", op.Op, err)
		}
		return nil

	default:
		return unknownOpError(op.Op)
	}
}

// appliedTo is c with the edit made.
func (p ConceptUpdatePayload) appliedTo(c termtypes.Concept) termtypes.Concept {
	if p.Domain != nil {
		c.Domain = *p.Domain
	}
	if p.Definition != nil {
		c.Definition = *p.Definition
	}
	if p.Properties != nil {
		props := make(map[string]string, len(p.Properties))
		maps.Copy(props, p.Properties)
		c.Properties = props
	}
	if p.DoNotTranslate != nil {
		c.DoNotTranslate = *p.DoNotTranslate
	}
	return c
}

// createConcept stores a proposed concept. On the workspace's store a concept
// already held under the id is left as it is when it says the same, and is a
// conflict otherwise: whoever wrote it did so after this one was proposed. A
// concept that a push proposes applies in the project it was pushed from.
func createConcept(ctx context.Context, tb terms.Terminology, op ChangeSetOp, concept termtypes.Concept) error {
	w, ok := tb.(sqlterms.ConceptWriter)
	if !ok {
		held, exists, err := tb.GetConcept(ctx, concept.ID)
		if err != nil {
			return err
		}
		if !exists {
			return tb.AddConcept(ctx, addedFrom(concept, nil, op.from))
		}
		return tb.AddConcept(ctx, addedFrom(concept, &held, op.from))
	}
	_, _, err := sqlterms.Rederive(ctx, w, concept.ID, "", func(held termtypes.Concept, exists bool) (termtypes.Concept, bool, error) {
		switch {
		case !exists:
			return addedFrom(concept, nil, op.from), true, nil
		case sameConcept(held, concept):
			return held, false, nil
		case op.from != "" && sameWhereverItApplies(held, concept):
			// Another project holds it as proposed. It applies here too.
			at := addedFrom(concept, &held, op.from)
			held.ProjectID, held.Properties = at.ProjectID, at.Properties
			return held, true, nil
		default:
			return held, false, &staleOpError{OpConflict{Seq: op.Seq, ConceptID: concept.ID, Reason: createHeld, Current: &held}}
		}
	})
	return err
}

// takeFromProject carries out a deletion that a push proposed for its own
// project, where that takes less than deleting the concept: a concept that
// other projects hold leaves only this one, and one that does not apply in it
// stays as it is. It reports false for a deletion that is left to do. Like the
// deletion, it changes the concept only at the revision it was proposed
// against.
func takeFromProject(ctx context.Context, tb terms.Terminology, op ChangeSetOp, p ConceptDeletePayload) (bool, error) {
	held, exists, err := tb.GetConcept(ctx, p.ConceptID)
	if err != nil {
		return false, fmt.Errorf("%s: %w", op.Op, err)
	}
	if !exists || !termscope.AppliesIn(held, op.from) {
		return true, nil
	}
	if _, stays := removedFrom(held, op.from); !stays {
		return false, nil
	}
	return true, editConcept(ctx, tb, op.Op, p.ConceptID, func(c *termtypes.Concept) error {
		if w, ok := tb.(sqlterms.ConceptWriter); ok {
			current, revision, _, err := w.GetConceptAt(ctx, p.ConceptID)
			if err != nil {
				return fmt.Errorf("%s: %w", op.Op, err)
			}
			if revision != p.Revision {
				return &staleOpError{OpConflict{Seq: op.Seq, ConceptID: p.ConceptID, Reason: deleteChanged, Current: &current}}
			}
		}
		*c, _ = removedFrom(*c, op.from)
		return nil
	})
}

// storedRelation is the relation a workspace store holds under id, nil when it
// holds none. An in-memory candidate snapshot answers nil for every id.
func storedRelation(ctx context.Context, tb any, id string) (*termtypes.ConceptRelation, error) {
	st, ok := tb.(interface {
		sqlterms.ConceptWriter
		GetRelation(ctx context.Context, id string) (termtypes.ConceptRelation, bool, error)
	})
	if !ok {
		return nil, nil
	}
	held, exists, err := st.GetRelation(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read relation %q: %w", id, err)
	}
	if !exists {
		return nil, nil
	}
	return &held, nil
}

// relationConflict is the conflict of storing what p says over what the
// workspace holds under the relation's id, or nil when there is none. An op
// that says what the workspace holds changes nothing. An op that changes a
// relation names the content it replaces, and any other content is a conflict.
func relationConflict(op ChangeSetOp, p RelationAddPayload, held *termtypes.ConceptRelation) *OpConflict {
	reason := ""
	switch {
	case held != nil && sqlterms.SameRelation(*held, p.Relation):
	case p.Replaces == nil && held != nil:
		reason = relationHeld
	case p.Replaces != nil && held == nil:
		reason = relationGone
	case p.Replaces != nil && !sqlterms.SameRelation(*held, *p.Replaces):
		reason = relationChanged
	}
	if reason == "" {
		return nil
	}
	return &OpConflict{Seq: op.Seq, ConceptID: p.Relation.SourceID, Reason: reason}
}

// removalConflict is the conflict of removing a relation the workspace holds
// with other content than the op names, or nil when there is none.
func removalConflict(op ChangeSetOp, p RelationRemovePayload, held *termtypes.ConceptRelation) *OpConflict {
	if p.Relation == nil || held == nil || sqlterms.SameRelation(*held, *p.Relation) {
		return nil
	}
	return &OpConflict{Seq: op.Seq, ConceptID: held.SourceID, Reason: relationChanged}
}

// sameTerm reports whether two terms say the same thing.
func sameTerm(a, b termtypes.Term) bool {
	return sameConcept(termtypes.Concept{Terms: []termtypes.Term{a}}, termtypes.Concept{Terms: []termtypes.Term{b}})
}

// sameConcept reports whether two concepts say the same thing. The workspace
// keeps no order of a concept's terms, and the window of a term as
// sqlterms.StoredValidity gives it.
func sameConcept(a, b termtypes.Concept) bool {
	return terms.SameConcept(asStored(a), asStored(b))
}

func asStored(c termtypes.Concept) termtypes.Concept {
	c = terms.NormalizedConcept(c)
	c.Terms = copyTerms(c.Terms)
	for i := range c.Terms {
		c.Terms[i].Validity = sqlterms.StoredValidity(c.Terms[i].Validity)
	}
	slices.SortStableFunc(c.Terms, func(a, b termtypes.Term) int {
		return cmp.Or(strings.Compare(string(a.Locale), string(b.Locale)), strings.Compare(a.Text, b.Text), strings.Compare(string(a.Status), string(b.Status)))
	})
	return c
}

// editConcept applies edit to the concept stored under conceptID. Each op is
// a change to make, not a value to write, so on a store whose writes name a
// revision (sqlterms.ConceptWriter) the edit is derived again from what the
// concept holds whenever another write lands first, and an edit saved in
// between stays. On an in-memory candidate snapshot it is read and written
// once.
func editConcept(ctx context.Context, tb terms.Terminology, op OpType, conceptID string, edit func(*termtypes.Concept) error) error {
	if w, ok := tb.(sqlterms.ConceptWriter); ok {
		_, _, err := sqlterms.Rederive(ctx, w, conceptID, "", func(c termtypes.Concept, exists bool) (termtypes.Concept, bool, error) {
			if !exists {
				return c, false, fmt.Errorf("%s: concept %q not found", op, conceptID)
			}
			if err := edit(&c); err != nil {
				return c, false, err
			}
			return c, true, nil
		})
		return err
	}
	c, err := getConceptForEdit(ctx, tb, op, conceptID)
	if err != nil {
		return err
	}
	if err := edit(&c); err != nil {
		return err
	}
	return tb.AddConcept(ctx, c)
}

func getConceptForEdit(ctx context.Context, tb terms.Terminology, op OpType, conceptID string) (termtypes.Concept, error) {
	c, ok, err := tb.GetConcept(ctx, conceptID)
	if err != nil {
		return termtypes.Concept{}, err
	}
	if !ok {
		return termtypes.Concept{}, fmt.Errorf("%s: concept %q not found", op, conceptID)
	}
	return c, nil
}

// checkedTerm checks the status inside the edit callback. A concurrent
// write triggers a fresh check on the retried concept.
func checkedTerm(c *termtypes.Concept, op ChangeSetOp, locale model.LocaleID, text string, expected model.TermStatus) (int, error) {
	idx := findTerm(c.Terms, locale, text)
	if idx < 0 {
		return -1, fmt.Errorf("%s: term %q (%s) not found on concept %q", op.Op, text, locale, c.ID)
	}
	if status := c.Terms[idx].Status; status != expected {
		reason := fmt.Sprintf("term %q (%s) has status %q, expected %q", text, locale, status, expected)
		switch op.Op {
		case OpTermUpdate:
			reason += ". Change status with term.status"
		case OpTermRemove:
			reason += ". Propose the removal again with the current status in from"
		}
		return -1, &staleOpError{OpConflict{Seq: op.Seq, ConceptID: c.ID, Reason: reason}}
	}
	return idx, nil
}

// findTerm returns the index of the term identified by (locale, text) in list,
// matched case-insensitively on text, or -1 when absent.
func findTerm(list []termtypes.Term, locale model.LocaleID, text string) int {
	for i := range list {
		if list[i].Locale == locale && strings.EqualFold(list[i].Text, text) {
			return i
		}
	}
	return -1
}

// copyTerms returns an independent copy of a term slice so an "after" concept
// can be mutated without touching the "before" snapshot's backing array.
func copyTerms(list []termtypes.Term) []termtypes.Term {
	return append([]termtypes.Term(nil), list...)
}

// isNotFound reports whether err looks like a "not found" error from the
// in-memory terms (used to make delete ops idempotent against a pruned
// candidate snapshot).
func isNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not found")
}

// ---------------------------------------------------------------------------
// Terms snapshot helpers
// ---------------------------------------------------------------------------

// cloneInMemoryTerms returns a deep, independent copy of src: every concept's
// terms and properties are copied so the clone can be mutated without affecting
// src, and every relation is carried over.
func cloneInMemoryTerms(ctx context.Context, src *terms.InMemoryStore) (*terms.InMemoryStore, error) {
	dst := terms.NewInMemoryStore()
	if src == nil {
		return dst, nil
	}
	concepts, err := src.Concepts(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range concepts {
		if err := dst.AddConcept(ctx, deepCopyConcept(c)); err != nil {
			return nil, err
		}
	}
	rels, err := src.ListRelations(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, r := range rels {
		if err := dst.AddRelation(ctx, r); err != nil {
			return nil, err
		}
	}
	return dst, nil
}

// deepCopyConcept copies a concept's mutable collection fields (terms,
// properties) so it can be edited independently of any shared backing array.
func deepCopyConcept(c termtypes.Concept) termtypes.Concept {
	c.Terms = copyTerms(c.Terms)
	if c.Properties != nil {
		props := make(map[string]string, len(c.Properties))
		maps.Copy(props, c.Properties)
		c.Properties = props
	}
	return c
}

// buildBeforeTerms seeds an in-memory terms with the current state of
// every concept an op touches (and the endpoints of every relation those
// concepts carry), so a before/after diff can be computed without pulling the
// whole workspace graph into memory. Concepts absent from the store are
// not seeded (a concept.create op introduces them only on the "after" side).
func (e *Engine) buildBeforeTerms(ctx context.Context, ops []ChangeSetOp) (*terms.InMemoryStore, error) {
	tb := terms.NewInMemoryStore()
	if e.concepts == nil {
		return tb, nil
	}
	seeded := map[string]bool{}
	for _, id := range touchedConceptIDs(ops) {
		if err := e.seedConcept(ctx, tb, id, seeded); err != nil {
			return nil, err
		}
	}
	// Seed the relations of each seeded concept, pulling in any endpoint
	// concepts they reference so USE_INSTEAD/REPLACED_BY guidance resolves.
	for id := range seeded {
		rels, err := e.concepts.RelationsOf(ctx, id, nil)
		if err != nil {
			return nil, err
		}
		for _, r := range rels {
			if err := e.seedConcept(ctx, tb, r.SourceID, seeded); err != nil {
				return nil, err
			}
			if err := e.seedConcept(ctx, tb, r.TargetID, seeded); err != nil {
				return nil, err
			}
			if err := tb.AddRelation(ctx, r); err != nil {
				return nil, err
			}
		}
	}
	return tb, nil
}

// seedConcept loads a concept by ID into tb once. A missing or empty ID, or a
// concept absent from the store, leaves tb unchanged (but still marks the ID
// seeded so it is not queried again).
func (e *Engine) seedConcept(ctx context.Context, tb *terms.InMemoryStore, id string, seeded map[string]bool) error {
	if id == "" || seeded[id] {
		return nil
	}
	seeded[id] = true
	c, ok, err := e.concepts.GetConcept(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	return tb.AddConcept(ctx, deepCopyConcept(c))
}

// touchedConceptIDs returns the concept IDs an op list references: the concept
// of every concept/term/status op, plus both endpoints of every relation.add.
// relation.remove is not included (it names only a relation ID); such relations
// are pulled in via the seeded concepts' RelationsOf.
func touchedConceptIDs(ops []ChangeSetOp) []string {
	var ids []string
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, op := range ops {
		add(conceptIDOf(op))
		// Both operations spell the relation the same way.
		if op.Op == OpRelationAdd || op.Op == OpRelationRemove {
			var p RelationAddPayload
			if decodePayload(op, &p) == nil {
				add(p.Relation.SourceID)
				add(p.Relation.TargetID)
			}
		}
	}
	return ids
}
