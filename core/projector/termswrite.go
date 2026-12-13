package projector

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/workspace"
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
// operation in the log a checkout merges, as VoiceWrite is. A put replaces the
// concept or relation under its id, and removing one the store lacks is not an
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
	at = at.UTC()
	s.stamp(at)
	body, err := json.Marshal(payload{Origin: origin, Steps: []step{s}})
	if err != nil {
		return workspace.Op{}, fmt.Errorf("projector: encode %s: %w", KindTerms, err)
	}
	return workspace.Op{Project: key, Kind: KindTerms, Payload: body, At: at}, nil
}
