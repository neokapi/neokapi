package venue

import (
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/terms/termtypes"
)

// A checkout records what it changed in a concept in the project's log, and
// others change the concept meanwhile. ReplayConcept and OpenConcept make those
// changes in a record that is not the one they started from.

// ReplayConcept returns held with changes made in it, whatever each field holds
// by now.
func ReplayConcept(held termtypes.Concept, changes []FieldChange) (termtypes.Concept, error) {
	f := openConcept(held)
	for _, c := range changes {
		at, ok := f.loggedField(c)
		if !ok {
			return termtypes.Concept{}, fmt.Errorf("%w: %q is no field of a concept", ErrFieldChange, c.Field)
		}
		if err := at.set(c); err != nil {
			return termtypes.Concept{}, fmt.Errorf("%w: %s: %w", ErrFieldChange, c.Field, err)
		}
	}
	return f.concept(), nil
}

// OpenChanges makes a writer's changes in a record as everybody else has it,
// and keeps the fields that others changed as well.
type OpenChanges struct {
	// Open are the changes that met another one. A later change of the writer
	// that starts from what the others have settles its field: the writer had
	// seen it.
	Open   []FieldConflict
	theirs *conceptFields
}

// OpenConcept opens a concept as everybody else has it.
func OpenConcept(theirs termtypes.Concept) *OpenChanges {
	return &OpenChanges{theirs: openConcept(theirs)}
}

// Concept is the others' concept with every change made in it that met none of
// theirs. An open field holds what the others have.
func (o *OpenChanges) Concept() termtypes.Concept { return o.theirs.concept() }

// Make makes changes, the next the writer made.
func (o *OpenChanges) Make(changes []FieldChange) error {
	for _, c := range changes {
		f, ok := o.theirs.loggedField(c)
		if !ok {
			return fmt.Errorf("%w: %q is no field of a concept", ErrFieldChange, c.Field)
		}
		got, err := f.take(c)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrFieldChange, c.Field, err)
		}
		o.Open = slices.DeleteFunc(o.Open, func(open FieldConflict) bool {
			return open.Change.Field == c.Field && f.about(open.Change, c)
		})
		if got.conflict {
			theirs, err := raw(got.theirs)
			if err != nil {
				return err
			}
			o.Open = append(o.Open, FieldConflict{Change: c, Theirs: theirs})
		}
	}
	return nil
}
