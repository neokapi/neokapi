package projector

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// TermsChange is one write to a terms store, in the form a terms.write
// operation carries it: the concepts and relations it put on a stream, and the
// ids of those it removed.
type TermsChange struct {
	Stream          string
	PutConcepts     []termtypes.Concept
	DeleteConcepts  []string
	PutRelations    []termtypes.ConceptRelation
	DeleteRelations []string
	// held are the concepts as the project's log has them (Over).
	held map[string]termtypes.Concept
}

// Over is the change as an operation says it over the concepts a project's log
// has: which fields each put changes, and that a concept the log lacks is new.
// A put that changes nothing there is left out. TermsWrite of a change without
// Over replaces each concept it puts.
func (c TermsChange) Over(held map[string]termtypes.Concept) (TermsChange, error) {
	out := c
	out.held = make(map[string]termtypes.Concept, len(held))
	maps.Copy(out.held, held)
	out.PutConcepts = nil
	for _, put := range c.PutConcepts {
		if at, ok := held[put.ID]; ok {
			change, err := conceptKind.changeOf(&at, terms.NormalizedConcept(put))
			if err != nil {
				return TermsChange{}, err
			}
			if len(change.Fields) == 0 {
				continue
			}
		}
		out.PutConcepts = append(out.PutConcepts, put)
	}
	return out, nil
}

// replaceUnsaid lets a put replace the concept where the changes it lists don't
// give the concept it puts. A change names a term by its word, so a concept that
// lists one word twice in a language can't be said by changes.
func (s *step) replaceUnsaid(held map[string]termtypes.Concept) {
	for _, put := range s.PutConcepts {
		at, ok := held[put.ID]
		if !ok {
			continue
		}
		merged, err := s.foldConcept(&at, put)
		if err == nil {
			var rest recordChange
			rest, err = conceptKind.changeOf(&merged, terms.NormalizedConcept(put))
			if err == nil && len(rest.Fields) == 0 {
				continue
			}
		}
		delete(s.ConceptChanges, put.ID)
	}
}

// Empty reports a change that writes nothing.
func (c TermsChange) Empty() bool {
	return len(c.PutConcepts) == 0 && len(c.DeleteConcepts) == 0 &&
		len(c.PutRelations) == 0 && len(c.DeleteRelations) == 0
}

// TermsWrite returns the terms.write operation of project key that applies
// change to the project's terms store, as recorded at at.
//
// It is for a writer outside the project's checkouts, which records the
// operation in the log a checkout merges, as VoiceWrite is. A put replaces a
// relation under its id, and a concept too unless the change says what it
// changes there (TermsChange.Over). Removing one the store lacks is not an
// error, so the writer need not know what a checkout holds. The operation has
// no ID; the writer names it when recording it.
func TermsWrite(key workspace.ProjectKey, at time.Time, origin Origin, change TermsChange) (workspace.Op, error) {
	if change.Empty() {
		return workspace.Op{}, errors.New("projector: a terms write puts or removes a concept or a relation")
	}
	s := step{
		Stream:          change.Stream,
		PutConcepts:     append([]termtypes.Concept(nil), change.PutConcepts...),
		DeleteConcepts:  change.DeleteConcepts,
		PutRelations:    append([]termtypes.ConceptRelation(nil), change.PutRelations...),
		DeleteRelations: change.DeleteRelations,
	}
	for _, c := range s.PutConcepts {
		if c.ID == "" {
			return workspace.Op{}, errors.New("projector: a terms write puts a concept with an id")
		}
	}
	if change.held != nil {
		if err := s.noteOver(change.held, nil); err != nil {
			return workspace.Op{}, err
		}
		s.replaceUnsaid(change.held)
	}
	at = at.UTC()
	s.stamp(at)
	body, err := json.Marshal(payload{Origin: origin, Steps: []step{s}})
	if err != nil {
		return workspace.Op{}, fmt.Errorf("projector: encode %s: %w", KindTerms, err)
	}
	return workspace.Op{Project: key, Kind: KindTerms, Payload: body, At: at}, nil
}

// PutConceptOf returns the concept that a terms.write leaves over the concept
// that held has in force under its id, or nil for a new one: what a fold of the
// log makes of the write. ok is false for a write that does anything other than
// put one concept, and for one whose change is in a blob.
func PutConceptOf(op workspace.Op, held func(id string) *termtypes.Concept) (left termtypes.Concept, stream string, ok bool, err error) {
	var body payload
	if err := json.Unmarshal(op.Payload, &body); err != nil {
		return left, "", false, unreadable(op, err)
	}
	if body.Blob != "" || len(body.Steps) != 1 {
		return left, "", false, nil
	}
	s := body.Steps[0]
	if len(s.PutConcepts) != 1 || len(s.DeleteConcepts)+len(s.PutRelations)+len(s.DeleteRelations) > 0 {
		return left, "", false, nil
	}
	s.readable()
	left, err = s.foldConcept(held(s.PutConcepts[0].ID), s.PutConcepts[0])
	return left, s.Stream, err == nil, err
}
