package projector

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// An operation that writes a concept or a voice profile carries the whole
// record and what the write changed in it (recordChange). Every reader makes
// that change in the record as the operations before it left it, so two writes
// of different fields both stand, and of two writes of one field the later one
// does. An operation without a recordChange replaces the record, and so does
// one whose recordChange nobody can read (step.readable). A venue takes no such
// operation in (CheckWrite).

// recordChange is what a write changed in a record it puts.
type recordChange struct {
	// New says that the writer's store held no such record.
	New bool `json:"new,omitempty"`
	// Fields are the changes, none for a record that was written as it was.
	Fields []venue.FieldChange `json:"fields,omitempty"`
}

// recordKind is how the records of one kind are compared and changed.
type recordKind[T any] struct {
	changes func(was, now T) ([]venue.FieldChange, error)
	replay  func(held T, changes []venue.FieldChange) (T, error)
	open    func(theirs T) *venue.OpenFields[T]
	// check refuses changes that no reader can make, or that say something
	// else than the record they come with. The checks of the content look at
	// that record, and a fold makes the changes.
	check func(put T, changes []venue.FieldChange) error
	// keep carries over what belongs to the record rather than to the write
	// that puts it: when it was created.
	keep func(held, put T) T
	// blank is the record of an id before anything is written in it.
	blank func(of T) T
	// name is what a person calls the record.
	name func(T) string
	// stamp takes the time of the write put over.
	stamp func(merged, put T) T
}

var conceptKind = recordKind[termtypes.Concept]{
	changes: venue.ConceptChanges,
	replay:  venue.ReplayConcept,
	open:    venue.OpenConcept,
	check:   venue.CheckConceptChanges,
	keep: func(held, put termtypes.Concept) termtypes.Concept {
		if !held.CreatedAt.IsZero() {
			put.CreatedAt = held.CreatedAt
		}
		return put
	},
	blank: func(of termtypes.Concept) termtypes.Concept { return termtypes.Concept{ID: of.ID} },
	name: func(c termtypes.Concept) string {
		if len(c.Terms) == 0 {
			return c.ID
		}
		// The term in use, where the first one of the list is a deprecated one.
		return c.HeadTerm(c.Terms[0].Locale).Text
	},
	stamp: func(merged, put termtypes.Concept) termtypes.Concept {
		merged.UpdatedAt = put.UpdatedAt
		return merged
	},
}

var voiceKind = recordKind[coreprofile.VoiceProfile]{
	changes: venue.VoiceChanges,
	replay:  venue.ReplayVoice,
	open:    venue.OpenVoice,
	check:   venue.CheckVoiceChanges,
	keep: func(held, put coreprofile.VoiceProfile) coreprofile.VoiceProfile {
		// An update that omits the constraints keeps the held ones.
		if put.Constraints == nil {
			put.Constraints = held.Constraints
		}
		return put
	},
	blank: func(of coreprofile.VoiceProfile) coreprofile.VoiceProfile {
		return coreprofile.VoiceProfile{ID: of.ID}
	},
	name: func(p coreprofile.VoiceProfile) string { return cmp.Or(p.Name, p.ID) },
	stamp: func(merged, put coreprofile.VoiceProfile) coreprofile.VoiceProfile {
		merged.UpdatedAt, merged.UpdatedBy, merged.VersionNote = put.UpdatedAt, put.UpdatedBy, put.VersionNote
		return merged
	},
}

// fold returns the record that a write leaves: held with the write's changes
// made in it. Held is nil for a record that isn't there, which the write puts
// whole. Change is nil for a write that doesn't say what it changed, which
// replaces the record.
func (k recordKind[T]) fold(held *T, put T, change *recordChange) (T, error) {
	if held == nil {
		return put, nil
	}
	if change == nil {
		return k.keep(*held, put), nil
	}
	fields, err := k.fieldsOf(put, *change)
	if err != nil {
		return put, err
	}
	merged, err := k.replay(*held, fields)
	if err != nil {
		return put, err
	}
	return k.stamp(merged, put), nil
}

// fieldsOf are the fields a write sets. One of a new record sets every field it
// gives a value.
func (k recordKind[T]) fieldsOf(put T, change recordChange) ([]venue.FieldChange, error) {
	if !change.New {
		return change.Fields, nil
	}
	fields, err := k.changes(k.blank(put), put)
	return append(fields, change.Fields...), err
}

// changeOf is what a write that turns held into put changed. Held is nil when
// the writer's store has no such record.
func (k recordKind[T]) changeOf(held *T, put T) (recordChange, error) {
	if held == nil {
		return recordChange{New: true}, nil
	}
	fields, err := k.changes(*held, k.keep(*held, put))
	return recordChange{Fields: fields}, err
}

// foldConcept is fold for a concept a terms.write puts.
func (s step) foldConcept(held *termtypes.Concept, put termtypes.Concept) (termtypes.Concept, error) {
	return conceptKind.fold(held, terms.NormalizedConcept(put), changeIn(s.ConceptChanges, put.ID))
}

// foldVoice is fold for a profile a voice.write puts.
func (s step) foldVoice(held *coreprofile.VoiceProfile, put coreprofile.VoiceProfile) (coreprofile.VoiceProfile, error) {
	return voiceKind.fold(held, put, changeIn(s.VoiceChanges, put.ID))
}

func changeIn(changes map[string]recordChange, id string) *recordChange {
	c, ok := changes[id]
	if !ok {
		return nil
	}
	return &c
}

// eachChange calls fn for each record of a step that says what it changed, with
// the change's own error: the change can't be read, or strictly isn't what the
// record holds, or names a record the step doesn't put.
func (s step) eachChange(strictly bool, fn func(changes map[string]recordChange, id string, err error)) {
	concepts := make(map[string]termtypes.Concept, len(s.PutConcepts))
	for _, c := range s.PutConcepts {
		concepts[c.ID] = terms.NormalizedConcept(c)
	}
	voices := make(map[string]coreprofile.VoiceProfile)
	for _, prof := range s.profiles() {
		voices[prof.ID] = *prof
	}
	eachChangeOf(conceptKind, concepts, s.ConceptChanges, strictly, fn)
	eachChangeOf(voiceKind, voices, s.VoiceChanges, strictly, fn)
}

func eachChangeOf[T any](kind recordKind[T], put map[string]T, changes map[string]recordChange, strictly bool, fn func(map[string]recordChange, string, error)) {
	for _, id := range slices.Sorted(maps.Keys(changes)) {
		record, ok := put[id]
		var err error
		switch {
		case !ok:
			err = fmt.Errorf("%w: it writes no record %q", venue.ErrFieldChange, id)
		case strictly:
			err = kind.check(record, changes[id].Fields)
		default:
			err = kind.open(record).Make("", changes[id].Fields)
		}
		fn(changes, id, err)
	}
}

// readable takes out what the step says it changed where nobody can read it. A
// log can hold such an entry from a kapi that knows more fields, or from a
// remote that checks nothing. Its record then stands whole, which is what an
// entry that says nothing about its changes means.
func (s step) readable() bool {
	all := true
	s.eachChange(false, func(changes map[string]recordChange, id string, err error) {
		if err != nil {
			delete(changes, id)
			all = false
		}
	})
	return all
}

// errOtherKind is a write of terms that holds voices, or the reverse.
var errOtherKind = errors.New("it holds what an operation of another kind writes")

// CheckWrite reads an operation that writes terms or voices as every reader of
// the log will, and refuses one that a reader would have to leave out in whole
// or in part. It also refuses one that says it changed something it does not
// write: a record it does not put, a field no record has, or a value other than
// the one in the record it puts. A venue asks it of every such operation that
// is pushed to it, whether it takes effect or stands as a suggestion.
func CheckWrite(ctx context.Context, log LogReader, op workspace.Op) error {
	steps, _, err := readSteps(ctx, log, op)
	if err != nil {
		return err
	}
	for _, s := range steps {
		concepts := len(s.PutConcepts) + len(s.DeleteConcepts) + len(s.PutRelations) + len(s.DeleteRelations) + len(s.ConceptChanges) + len(s.RemovedConcepts)
		voices := len(s.CreateProfiles) + len(s.UpdateProfiles) + len(s.DeleteProfiles) + len(s.VoiceChanges) + len(s.RemovedProfiles)
		switch {
		case s.unread:
			return unreadable(op, errors.New("it lists a voice profile that is not there"))
		case op.Kind == KindTerms && voices > 0, op.Kind == KindVoice && concepts > 0:
			return unreadable(op, errOtherKind)
		}
		s.eachChange(true, func(_ map[string]recordChange, id string, fault error) {
			if err == nil && fault != nil {
				err = fmt.Errorf("projector: read what %s %s changed in %s: %w", op.Kind, workspace.ShortOpID(op.ID), id, fault)
			}
		})
	}
	return err
}

// overlay is what a checkout's stores hold of the records a commit writes, with
// the writes before each step made in it.
type overlay[T any] struct {
	kind recordKind[T]
	read func(id string) (*T, error)
	held map[string]*T
	// before is the record a step started from, for one it puts twice. It is
	// the first put for one the store lacks.
	before map[string]T
}

func (o *overlay[T]) get(id string) (*T, error) {
	if held, ok := o.held[id]; ok {
		return held, nil
	}
	held, err := o.read(id)
	if err != nil {
		return nil, err
	}
	o.held[id] = held
	return held, nil
}

// put notes a write of a record in changes, and what it leaves in the overlay.
func (o *overlay[T]) put(id string, put T, changes map[string]recordChange) error {
	held, err := o.get(id)
	if err != nil {
		return err
	}
	from := held
	first, twice := changes[id]
	if twice {
		// One step puts the record twice. The changes are those of both puts.
		was := o.before[id]
		from = &was
	}
	change, err := o.kind.changeOf(from, put)
	if err != nil {
		return err
	}
	change.New = change.New || first.New
	changes[id] = change
	if held != nil {
		put = o.kind.keep(*held, put)
	}
	if !twice {
		if o.before == nil {
			o.before = map[string]T{}
		}
		o.before[id] = put
		if held != nil {
			o.before[id] = *held
		}
	}
	o.held[id] = &put
	return nil
}

// remove notes the removal of a record, and returns what it removes: nil for
// one the store lacks.
func (o *overlay[T]) remove(id string) (*T, error) {
	held, err := o.get(id)
	o.held[id] = nil
	return held, err
}

// noteChanges writes into each step of parts what it changes in the concepts
// and profiles it puts, and which it removes, compared with what the stores
// hold. A step that says so already keeps what it says (Choose). The caller
// holds the projector's lock.
func (p *Projector) noteChanges(ctx context.Context, parts []pending) error {
	concepts := &overlay[termtypes.Concept]{kind: conceptKind, held: map[string]*termtypes.Concept{}, read: func(id string) (*termtypes.Concept, error) {
		return p.heldConcept(ctx, id)
	}}
	voices := &overlay[coreprofile.VoiceProfile]{kind: voiceKind, held: map[string]*coreprofile.VoiceProfile{}, read: func(id string) (*coreprofile.VoiceProfile, error) {
		return p.heldVoice(ctx, id)
	}}
	for _, part := range parts {
		for i := range part.steps {
			if err := part.steps[i].note(concepts, voices); err != nil {
				return err
			}
		}
	}
	return p.answersOpen(ctx, parts)
}

func (s *step) note(concepts *overlay[termtypes.Concept], voices *overlay[coreprofile.VoiceProfile]) error {
	if len(s.PutConcepts) > 0 && s.ConceptChanges == nil {
		s.ConceptChanges = map[string]recordChange{}
		for _, c := range s.PutConcepts {
			if err := concepts.put(c.ID, terms.NormalizedConcept(c), s.ConceptChanges); err != nil {
				return err
			}
		}
	}
	saysRemoved := s.RemovedConcepts != nil || s.RemovedProfiles != nil
	for _, id := range s.DeleteConcepts {
		held, err := concepts.remove(id)
		if err != nil {
			return err
		}
		if held != nil && !saysRemoved {
			s.RemovedConcepts = append(s.RemovedConcepts, *held)
		}
	}
	if profiles := s.profiles(); len(profiles) > 0 && s.VoiceChanges == nil {
		s.VoiceChanges = map[string]recordChange{}
		for _, prof := range profiles {
			if err := voices.put(prof.ID, *prof, s.VoiceChanges); err != nil {
				return err
			}
		}
	}
	for _, id := range s.DeleteProfiles {
		held, err := voices.remove(id)
		if err != nil {
			return err
		}
		if held != nil && !saysRemoved {
			s.RemovedProfiles = append(s.RemovedProfiles, coreprofile.Authored(held))
		}
	}
	return nil
}

// noteOver is note for a writer that holds the records itself.
func (s *step) noteOver(concepts map[string]termtypes.Concept, voices map[string]*coreprofile.VoiceProfile) error {
	return s.note(
		&overlay[termtypes.Concept]{kind: conceptKind, held: map[string]*termtypes.Concept{}, read: func(id string) (*termtypes.Concept, error) {
			if c, ok := concepts[id]; ok {
				return &c, nil
			}
			return nil, nil
		}},
		&overlay[coreprofile.VoiceProfile]{kind: voiceKind, held: map[string]*coreprofile.VoiceProfile{}, read: func(id string) (*coreprofile.VoiceProfile, error) {
			return voices[id], nil
		}})
}

func (p *Projector) heldConcept(ctx context.Context, id string) (*termtypes.Concept, error) {
	if p.st.Terms == nil {
		return nil, nil
	}
	c, ok, err := p.st.Terms.GetConcept(ctx, id)
	if err != nil || !ok {
		return nil, err
	}
	return &c, nil
}

func (p *Projector) heldVoice(ctx context.Context, id string) (*coreprofile.VoiceProfile, error) {
	if p.st.Voice == nil {
		return nil, nil
	}
	prof, err := p.st.Voice.GetProfile(ctx, id)
	if notFound(err) {
		return nil, nil
	}
	return prof, err
}
