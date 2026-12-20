// Package termsinput checks what a client names when it writes terms: the ids
// of concepts and relations, and the dates they carry. The push's terminology
// edits, the operations of its context log and a change-set's operations all
// pass it, so none of them is a way around the others.
package termsinput

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// ErrReservedID refuses an id in the namespace of the copies a pilot keeps
// (terms.ShadowIDPrefix). The reads that list terms leave those copies out,
// so a write there would be out of sight.
var ErrReservedID = errors.New("an id that starts with " + terms.ShadowIDPrefix + " is reserved for the server")

// ErrDate refuses a date that some reader's time zone cannot write down. JSON
// carries the years 0 to 9999, and a zone moves a date by up to a day.
var ErrDate = errors.New("a date must fall in the years 1 to 9998 in UTC")

// IDs refuses a reserved id among ids.
func IDs(ids ...string) error {
	if slices.ContainsFunc(ids, terms.IsShadowID) {
		return ErrReservedID
	}
	return nil
}

// Date refuses a date outside the years 1 to 9998 in UTC.
func Date(t time.Time) error {
	if y := t.UTC().Year(); y < 1 || y > 9998 {
		return ErrDate
	}
	return nil
}

// Validity checks both ends of a validity window.
func Validity(v *graph.Validity) error {
	if v == nil {
		return nil
	}
	for _, t := range []*time.Time{v.ValidFrom, v.ValidTo} {
		if t == nil {
			continue
		}
		if err := Date(*t); err != nil {
			return err
		}
	}
	return nil
}

// Concept checks a whole concept.
func Concept(c termtypes.Concept) error {
	err := errors.Join(IDs(c.ID), Date(c.CreatedAt), Date(c.UpdatedAt))
	for _, t := range c.Terms {
		err = errors.Join(err, Validity(t.Validity))
	}
	if err != nil {
		return fmt.Errorf("concept %q: %w", c.ID, err)
	}
	return nil
}

// Relation checks a whole relation, both of its ends included.
func Relation(r termtypes.ConceptRelation) error {
	if err := errors.Join(IDs(r.ID, r.SourceID, r.TargetID), Validity(r.Validity), Date(r.CreatedAt)); err != nil {
		return fmt.Errorf("relation %q: %w", r.ID, err)
	}
	return nil
}

// Change checks everything a terms write names.
func Change(c projector.TermsChange) error {
	for _, concept := range c.PutConcepts {
		if err := Concept(concept); err != nil {
			return err
		}
	}
	for _, r := range c.PutRelations {
		if err := Relation(r); err != nil {
			return err
		}
	}
	return errors.Join(IDs(c.DeleteConcepts...), IDs(c.DeleteRelations...))
}
