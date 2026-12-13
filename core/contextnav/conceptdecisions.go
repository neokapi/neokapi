package contextnav

import (
	"context"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/contextop"
)

// ConceptOf returns the concept with the given id from a list, and a concept
// carrying only the id when the list holds none.
func ConceptOf(concepts []termtypes.Concept, id string) termtypes.Concept {
	for _, c := range concepts {
		if c.ID == id {
			return c
		}
	}
	return termtypes.Concept{ID: id}
}

// ConceptDecisionReader is the optional capability of a ContextHistory that
// lists the context operations on a concept's term rules: who proposed,
// kept, rejected or changed a rule tied to the concept, the newest first, and
// how many there are in all.
type ConceptDecisionReader interface {
	ConceptOperations(ctx context.Context, conceptID string, limit int) ([]Operation, int, error)
}

// OperationsOnConcept keeps the records whose subject is a term rule on the
// concept, in the order given (Ledger.Records gives the newest first), and
// returns a page of them and how many there are. A rule is on the concept
// when it names the concept, or when it names none and its term or its
// replacement is one of the concept's terms (case-insensitive). Both venues
// read their ledger and select through it, so they list one history.
func OperationsOnConcept(records []contextop.Record, concept termtypes.Concept, limit int) ([]Operation, int) {
	spelled := map[string]bool{}
	for _, t := range concept.Terms {
		spelled[strings.ToLower(strings.TrimSpace(t.Text))] = true
	}
	out := []Operation{}
	total := 0
	for _, r := range records {
		rule, ok := r.Subject.Rule()
		if !ok {
			continue
		}
		named := spelled[strings.ToLower(strings.TrimSpace(rule.Term))] ||
			spelled[strings.ToLower(strings.TrimSpace(rule.Replacement))]
		if rule.ConceptID != concept.ID && (rule.ConceptID != "" || !named) {
			continue
		}
		total++
		if len(out) < limit {
			out = append(out, Operation{
				ID: r.ID, Kind: string(r.Kind), Subject: r.Subject.Describe(),
				Actor: actorName(r.Actor), Status: string(r.Status), At: r.At,
			})
		}
	}
	return out, total
}

// actorName names an actor as a person reference does: a person by name, any
// other actor by its kind and name.
func actorName(a optypes.Actor) string {
	if a.Kind == optypes.ActorPerson || a.Kind == "" {
		return a.Name
	}
	return a.String()
}

// conceptDecidedBy lists who decided on the concept's term rules, from the
// project's context operations, the newest first.
func (n *nav) conceptDecidedBy(ctx context.Context, id string) (Shelf, error) {
	shelf := Shelf{Relation: "decided_by", Kind: KindPerson, Items: []Item{}}
	reader, ok := n.src.History.(ConceptDecisionReader)
	if !ok {
		shelf.Note = capitalize(n.src.venue()) + " does not read its context operations here."
		return shelf, nil
	}
	ops, total, err := reader.ConceptOperations(ctx, id, n.limit)
	if err != nil {
		return shelf, fmt.Errorf("contextnav: decisions on concept %s: %w", id, err)
	}
	for _, op := range ops {
		at := op.At
		it := Item{Ref: personRef(op.Actor), Status: op.Status, Text: op.Subject, Kind: op.Kind}
		if it.Ref.Label == "" {
			it.Ref.Label = op.Actor
		}
		if !at.IsZero() {
			it.At = &at
		}
		shelf.Items = append(shelf.Items, it)
	}
	shelf.Total = total
	shelf.Note = "Who proposed, kept, rejected or changed a rule on this term, the newest first."
	return shelf, nil
}
