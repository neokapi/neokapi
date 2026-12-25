package venue

import (
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// An entry of a project's log that writes a concept or a voice profile says
// which fields it changed (FieldChange). Two questions are asked of such
// entries. Everybody who reads the log asks what the record is
// (ReplayConcept). Whoever adds entries to a log others write to asks whether
// they changed what somebody else changed as well (OpenFields).

// ReplayConcept returns held with the changes of one entry of a log made in
// it. Entries are replayed in the log's order, and of two that change one field
// the later one stands, so a change is made whatever the field holds.
func ReplayConcept(held termtypes.Concept, changes []FieldChange) (termtypes.Concept, error) {
	c := openConcept(held)
	if err := replay(changes, c.loggedField); err != nil {
		return termtypes.Concept{}, err
	}
	return c.concept(), nil
}

// ReplayVoice is ReplayConcept for a voice profile.
func ReplayVoice(held profile.VoiceProfile, changes []FieldChange) (profile.VoiceProfile, error) {
	if err := replay(changes, loggedVoiceField(&held)); err != nil {
		return profile.VoiceProfile{}, err
	}
	return held, nil
}

func replay(changes []FieldChange, of func(FieldChange) (field, bool)) error {
	for _, c := range changes {
		f, ok := of(c)
		if !ok {
			return fmt.Errorf("%w: %q is no field of the record", ErrFieldChange, c.Field)
		}
		if err := f.set(c); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrFieldChange, c.Field, err)
		}
	}
	return nil
}

// CheckConceptChanges refuses changes of an entry that a reader can't make in a
// concept, or whose values are not in the concept the entry writes. Whether a
// change can be made depends on the change alone, so changes that pass can be
// made in any concept.
func CheckConceptChanges(written termtypes.Concept, changes []FieldChange) error {
	return checkChanges(changes, openConcept(written).loggedField, OpenConcept(written))
}

// CheckVoiceChanges is CheckConceptChanges for a voice profile.
func CheckVoiceChanges(written profile.VoiceProfile, changes []FieldChange) error {
	return checkChanges(changes, loggedVoiceField(&written), OpenVoice(written))
}

func checkChanges[T any](changes []FieldChange, of func(FieldChange) (field, bool), open *OpenFields[T]) error {
	if err := open.Make("", changes); err != nil {
		return err
	}
	for _, c := range changes {
		f, _ := of(c)
		holds, err := f.holds(c)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrFieldChange, c.Field, err)
		}
		if !holds {
			return fmt.Errorf("%w: %s: the record it writes holds another value", ErrFieldChange, c.Field)
		}
	}
	return nil
}

// OpenField is a field that a writer changed and that others changed as well,
// neither having seen the other's change.
type OpenField struct {
	FieldConflict
	// Entry is the writer's entry that changed it last.
	Entry string
}

// OpenFields makes a writer's own entries in a record as everybody else has it,
// and keeps the fields somebody has to choose for. A later entry that starts
// from what the others have answers for its field: its writer had seen it.
type OpenFields[T any] struct {
	Open   []OpenField
	of     func(FieldChange) (field, bool)
	record func() T
}

// OpenConcept opens a concept as everybody else has it.
func OpenConcept(theirs termtypes.Concept) *OpenFields[termtypes.Concept] {
	c := openConcept(theirs)
	return &OpenFields[termtypes.Concept]{of: c.loggedField, record: c.concept}
}

// OpenVoice is OpenConcept for a voice profile.
func OpenVoice(theirs profile.VoiceProfile) *OpenFields[profile.VoiceProfile] {
	return &OpenFields[profile.VoiceProfile]{of: loggedVoiceField(&theirs), record: func() profile.VoiceProfile { return theirs }}
}

// Record is the others' record with every change made in it that met none of
// theirs. An open field holds what the others have.
func (o *OpenFields[T]) Record() T { return o.record() }

// SameField reports whether two changes are about one field, and in a list or a
// map about one entry of it.
func (o *OpenFields[T]) SameField(a, b FieldChange) bool {
	if a.Field != b.Field {
		return false
	}
	f, ok := o.of(a)
	return ok && f.about(a, b)
}

// Make makes the changes of entry.
func (o *OpenFields[T]) Make(entry string, changes []FieldChange) error {
	return o.each(entry, changes, false)
}

// Ask opens every field changes names. It is for an entry that doesn't say what
// its writer started from: changes are then where it differs from the others'
// record, and nobody can say who made the difference.
func (o *OpenFields[T]) Ask(entry string, changes []FieldChange) error {
	return o.each(entry, changes, true)
}

func (o *OpenFields[T]) each(entry string, changes []FieldChange, ask bool) error {
	for _, c := range changes {
		f, ok := o.of(c)
		if !ok {
			return fmt.Errorf("%w: %q is no field of the record", ErrFieldChange, c.Field)
		}
		got := taken{conflict: true}
		if !ask {
			var err error
			if got, err = f.take(c); err != nil {
				return fmt.Errorf("%w: %s: %w", ErrFieldChange, c.Field, err)
			}
		}
		at := slices.IndexFunc(o.Open, func(open OpenField) bool { return o.SameField(open.Change, c) })
		if !got.conflict {
			if at >= 0 {
				o.Open = slices.Delete(o.Open, at, at+1)
			}
			continue
		}
		open := OpenField{Entry: entry, Change: c, Theirs: c.Was}
		if !ask {
			var err error
			if open.Theirs, err = raw(got.theirs); err != nil {
				return err
			}
		}
		if at < 0 {
			o.Open = append(o.Open, open)
			continue
		}
		// The writer changed the field again without having seen theirs.
		open.Change.Was, open.Theirs = o.Open[at].Change.Was, o.Open[at].Theirs
		o.Open[at] = open
	}
	return nil
}

// Choose is the change that answers an open field: with the writer's own
// version, or with what the others have. It starts from the others' version,
// so whoever takes it in finds nothing left to ask.
func (o OpenField) Choose(own bool) FieldChange {
	c := FieldChange{Field: o.Change.Field, Key: o.Change.Key, Was: o.Theirs, Now: o.Theirs}
	switch {
	case own:
		c.Now = o.Change.Now
	case len(o.Theirs) == 0:
		// They took the entry out. So does the answer, where it stands.
		c.Was, c.Now = o.Change.Now, nil
	}
	return c
}
