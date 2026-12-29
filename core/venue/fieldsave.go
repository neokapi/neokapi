package venue

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// FieldChange is one field a save changes in a record several people can have
// open: what the sender started from, and what it wants there. A venue writes
// it while the record still holds what the sender started from.
//
// Some fields hold several entries. A change of one entry names no other:
// without Was it adds the entry, and without Now it removes it.
type FieldChange struct {
	// Field names the field, one of ConceptField or VoiceField.
	Field string `json:"field"`
	// Key names the entry of a field that holds its entries by name, such as a
	// persona. An entry of a list is found by its content.
	Key string `json:"key,omitempty"`
	// Was is what the field held when the sender read it.
	Was json.RawMessage `json:"was,omitempty"`
	// Now is what it shall hold.
	Now json.RawMessage `json:"now,omitempty"`
	// Before gives the place of an entry that the change adds to a list: in front
	// of the entry of this name. The entry goes to the end of the list without it,
	// and also when the list has no entry of the name.
	Before string `json:"before,omitempty"`
}

// FieldConflict is a field two people changed: the sender, and somebody whose
// save came first.
type FieldConflict struct {
	Change FieldChange `json:"change"`
	// Theirs is what the record holds there, absent when it holds nothing.
	Theirs json.RawMessage `json:"theirs,omitempty"`
}

// FieldSave is the body of a save that names the fields it changes.
type FieldSave struct {
	Changes []FieldChange `json:"changes"`
}

// CodeBothChanged is the code of a BothChanged.
const CodeBothChanged = "both_changed"

// ErrBothChanged is what a client's error of a refusal with CodeBothChanged is.
var ErrBothChanged = errors.New("another member changed the same thing")

// BothChanged answers a save that names a field somebody else changed after
// the sender read it. The venue wrote none of the save.
type BothChanged struct {
	Code  string `json:"code"`
	Error string `json:"error"`
	// Fields are the fields both changed.
	Fields []FieldConflict `json:"fields"`
	// Current is the record as it stands.
	Current any `json:"current"`
}

// ConceptField is a field of a concept that a save can change.
type ConceptField string

// The fields of a concept. A term is an entry of ConceptTerms: a TermInfo,
// with the forms, the status and the validity that go with it.
const (
	ConceptDefinition     ConceptField = "definition"
	ConceptDomain         ConceptField = "domain"
	ConceptDoNotTranslate ConceptField = "do_not_translate"
	ConceptTerms          ConceptField = "terms"
)

// The fields of a concept that only an entry of a project's log changes. A save
// of a person's edit names none of them: the properties say in which project a
// concept applies. They have no ConceptField type, which is what a client
// is offered.
const (
	conceptAdvisory   = "advisory"
	conceptProject    = "project_id"
	conceptSource     = "source"
	conceptProperties = "properties"
)

// VoiceField is a field of a voice profile that a save can change.
type VoiceField string

// The fields of a voice profile. The patterns and the examples are lists, and
// personas, channels and locales hold their entries by name.
const (
	VoiceName               VoiceField = "name"
	VoiceDescription        VoiceField = "description"
	VoiceMinScore           VoiceField = "min_score"
	VoicePersonality        VoiceField = "tone.personality"
	VoiceFormality          VoiceField = "tone.formality"
	VoiceEmotion            VoiceField = "tone.emotion"
	VoiceHumor              VoiceField = "tone.humor"
	VoiceGuidelines         VoiceField = "tone.guidelines"
	VoiceActiveVoice        VoiceField = "style.active_voice"
	VoiceSentenceLength     VoiceField = "style.sentence_length"
	VoicePersonPOV          VoiceField = "style.person_pov"
	VoiceContractions       VoiceField = "style.contractions"
	VoiceProhibitedPatterns VoiceField = "style.prohibited_patterns"
	VoiceRequiredPatterns   VoiceField = "style.required_patterns"
	VoiceComments           VoiceField = "style.comments"
	VoiceExamples           VoiceField = "examples"
	VoicePersonas           VoiceField = "personas"
	VoiceChannels           VoiceField = "channels"
	VoiceLocales            VoiceField = "locales"
)

// The fields of a voice profile that only an entry of a project's log changes.
const (
	voiceConstraints = "constraints"
	voiceAutonomy    = "autonomy"
)

// FieldMerge is what became of the changes of a save.
type FieldMerge struct {
	// Changed says that the record is another one now. A save whose every
	// field somebody already set has nothing to write.
	Changed bool
	// Conflicts are the fields that held something else than the sender
	// started from. With any, the caller writes nothing: the sender decides,
	// and saves again.
	Conflicts []FieldConflict
}

// ErrFieldChange is a change no record can take: a field it does not have, a
// value of another kind, or an entry that is neither added nor removed.
var ErrFieldChange = errors.New("the change cannot be read")

// MergeConcept returns held with the changes made in it, and what became of
// them.
//
// It judges nobody. What an ordinary edit may not do (a status that needs a
// decision, the do-not-translate flag, where a term applies or that it is a
// rival's name) the caller asks of the merged concept: two changes that are each
// ordinary can add up to one that is not.
func MergeConcept(held termtypes.Concept, changes []FieldChange) (termtypes.Concept, FieldMerge, error) {
	c := openConcept(held)
	merge, err := mergeFields(changes, c.savedField)
	if err != nil {
		return termtypes.Concept{}, merge, err
	}
	return c.concept(), merge, nil
}

// conceptFields is a concept with its fields open for changes.
type conceptFields struct {
	held  termtypes.Concept
	terms []TermInfo
}

func openConcept(held termtypes.Concept) *conceptFields {
	return &conceptFields{held: held, terms: TermInfos(held.Terms)}
}

// sourceOf is a concept's source as the stores hold it: they write
// TermSourceTerminology for one that has none.
func sourceOf(c termtypes.Concept) termtypes.TermSource {
	return cmp.Or(c.Source, termtypes.TermSourceTerminology)
}

func (f *conceptFields) concept() termtypes.Concept {
	c := f.held
	c.Terms = make([]termtypes.Term, len(f.terms))
	for i, t := range f.terms {
		c.Terms[i] = t.Term()
	}
	return c
}

// savedField is a field a person's save may change.
func (f *conceptFields) savedField(c FieldChange) (field, bool) {
	switch ConceptField(c.Field) {
	case ConceptDefinition:
		return single[string]{&f.held.Definition}, true
	case ConceptDomain:
		return single[string]{&f.held.Domain}, true
	case ConceptDoNotTranslate:
		return single[bool]{&f.held.DoNotTranslate}, true
	case ConceptTerms:
		return entries[TermInfo]{list: &f.terms, name: termName, unique: true, check: checkTerm}, true
	}
	return nil, false
}

// loggedField is a field an entry of a project's log may change: every field
// of the concept, with any value a term can hold.
func (f *conceptFields) loggedField(c FieldChange) (field, bool) {
	switch ConceptField(c.Field) {
	case ConceptTerms:
		return entries[TermInfo]{list: &f.terms, name: termName, unique: true}, true
	case conceptAdvisory:
		return single[bool]{&f.held.Advisory}, true
	case conceptProject:
		return single[string]{&f.held.ProjectID}, true
	case conceptSource:
		f.held.Source = sourceOf(f.held)
		return single[termtypes.TermSource]{&f.held.Source}, true
	case conceptProperties:
		return named[string, string]{&f.held.Properties}, true
	}
	return f.savedField(c)
}

// MergeVoice is MergeConcept for a voice profile.
func MergeVoice(held profile.VoiceProfile, changes []FieldChange) (profile.VoiceProfile, FieldMerge, error) {
	merge, err := mergeFields(changes, savedVoiceField(&held))
	if err != nil {
		return profile.VoiceProfile{}, merge, err
	}
	return held, merge, nil
}

// savedVoiceField finds the fields of held that a person's save may change.
func savedVoiceField(held *profile.VoiceProfile) func(FieldChange) (field, bool) {
	tone, style := &held.Tone, &held.Style
	patterns := func(list *[]profile.Pattern) field {
		return entries[profile.Pattern]{list: list, name: patternName}
	}
	return func(c FieldChange) (field, bool) {
		switch VoiceField(c.Field) {
		case VoiceName:
			return single[string]{&held.Name}, true
		case VoiceDescription:
			return single[string]{&held.Description}, true
		case VoiceMinScore:
			return single[int]{&held.MinScore}, true
		case VoicePersonality:
			return single[[]string]{&tone.Personality}, true
		case VoiceFormality:
			return single[string]{&tone.Formality}, true
		case VoiceEmotion:
			return single[string]{&tone.Emotion}, true
		case VoiceHumor:
			return single[string]{&tone.Humor}, true
		case VoiceGuidelines:
			return single[string]{&tone.Guidelines}, true
		case VoiceActiveVoice:
			return single[bool]{&style.ActiveVoice}, true
		case VoiceSentenceLength:
			return single[string]{&style.SentenceLength}, true
		case VoicePersonPOV:
			return single[string]{&style.PersonPOV}, true
		case VoiceContractions:
			return single[string]{&style.Contractions}, true
		case VoiceProhibitedPatterns:
			return patterns(&style.ProhibitedPatterns), true
		case VoiceRequiredPatterns:
			return patterns(&style.RequiredPatterns), true
		case VoiceComments:
			return single[*profile.CommentRules]{&style.Comments}, true
		case VoiceExamples:
			return entries[profile.VoiceExample]{list: &held.Examples, name: exampleName}, true
		case VoicePersonas:
			return named[string, profile.PersonaOverride]{&held.Personas}, true
		case VoiceChannels:
			return named[string, profile.ChannelOverride]{&held.Channels}, true
		case VoiceLocales:
			return named[model.LocaleID, profile.LocaleOverride]{&held.Locales}, true
		}
		return nil, false
	}
}

// loggedVoiceField finds the fields of held that an entry of a project's log
// may change: every field of the profile.
func loggedVoiceField(held *profile.VoiceProfile) func(FieldChange) (field, bool) {
	saved := savedVoiceField(held)
	return func(c FieldChange) (field, bool) {
		switch c.Field {
		case voiceConstraints:
			return entries[profile.Constraint]{list: &held.Constraints, name: constraintName, unique: true}, true
		case voiceAutonomy:
			return single[profile.AutonomyConfig]{&held.Autonomy}, true
		}
		return saved(c)
	}
}

// ConceptChanges are the changes that take a concept from was to now, in every
// field that an entry of a project's log can change. A save refuses four of
// them: advisory, project_id, source and properties. A term is matched by its
// language and its text, in any case.
func ConceptChanges(was, now termtypes.Concept) ([]FieldChange, error) {
	d := &fieldDiff{}
	diffSingle(d, string(ConceptDefinition), was.Definition, now.Definition)
	diffSingle(d, string(ConceptDomain), was.Domain, now.Domain)
	diffSingle(d, string(ConceptDoNotTranslate), was.DoNotTranslate, now.DoNotTranslate)
	diffEntries(d, string(ConceptTerms), TermInfos(was.Terms), TermInfos(now.Terms), termName)
	diffSingle(d, conceptAdvisory, was.Advisory, now.Advisory)
	diffSingle(d, conceptProject, was.ProjectID, now.ProjectID)
	diffSingle(d, conceptSource, sourceOf(was), sourceOf(now))
	diffNamed(d, conceptProperties, was.Properties, now.Properties)
	return d.changes, d.err
}

// VoiceChanges is ConceptChanges for a voice profile. A pattern is matched by
// its expression, an example by the sentence it corrects, and a constraint by
// its id. A profile that names no constraints (nil) changes none.
func VoiceChanges(was, now profile.VoiceProfile) ([]FieldChange, error) {
	d := &fieldDiff{}
	diffSingle(d, string(VoiceName), was.Name, now.Name)
	diffSingle(d, string(VoiceDescription), was.Description, now.Description)
	diffSingle(d, string(VoiceMinScore), was.MinScore, now.MinScore)
	diffSingle(d, string(VoicePersonality), was.Tone.Personality, now.Tone.Personality)
	diffSingle(d, string(VoiceFormality), was.Tone.Formality, now.Tone.Formality)
	diffSingle(d, string(VoiceEmotion), was.Tone.Emotion, now.Tone.Emotion)
	diffSingle(d, string(VoiceHumor), was.Tone.Humor, now.Tone.Humor)
	diffSingle(d, string(VoiceGuidelines), was.Tone.Guidelines, now.Tone.Guidelines)
	diffSingle(d, string(VoiceActiveVoice), was.Style.ActiveVoice, now.Style.ActiveVoice)
	diffSingle(d, string(VoiceSentenceLength), was.Style.SentenceLength, now.Style.SentenceLength)
	diffSingle(d, string(VoicePersonPOV), was.Style.PersonPOV, now.Style.PersonPOV)
	diffSingle(d, string(VoiceContractions), was.Style.Contractions, now.Style.Contractions)
	diffPlaced(d, string(VoiceProhibitedPatterns), was.Style.ProhibitedPatterns, now.Style.ProhibitedPatterns, patternName)
	diffPlaced(d, string(VoiceRequiredPatterns), was.Style.RequiredPatterns, now.Style.RequiredPatterns, patternName)
	diffSingle(d, string(VoiceComments), was.Style.Comments, now.Style.Comments)
	diffPlaced(d, string(VoiceExamples), was.Examples, now.Examples, exampleName)
	diffNamed(d, string(VoicePersonas), was.Personas, now.Personas)
	diffNamed(d, string(VoiceChannels), was.Channels, now.Channels)
	diffNamed(d, string(VoiceLocales), was.Locales, now.Locales)
	if now.Constraints != nil {
		diffPlaced(d, voiceConstraints, was.Constraints, now.Constraints, constraintName)
	}
	diffSingle(d, voiceAutonomy, was.Autonomy, now.Autonomy)
	return d.changes, d.err
}

// fieldDiff collects the changes between two versions of a record.
type fieldDiff struct {
	changes []FieldChange
	err     error
}

func (d *fieldDiff) add(field, key string, was, now any) {
	c := FieldChange{Field: field, Key: key}
	var wasErr, nowErr error
	c.Was, wasErr = raw(was)
	c.Now, nowErr = raw(now)
	d.err = errors.Join(d.err, wasErr, nowErr)
	d.changes = append(d.changes, c)
}

func diffSingle[T any](d *fieldDiff, field string, was, now T) {
	if !same(was, now) {
		d.add(field, "", was, now)
	}
}

// diffEntries pairs the entries both lists hold, then those of one name, and
// takes the rest as removed or added.
func diffEntries[E any](d *fieldDiff, field string, was, now []E, name func(E) string) {
	for _, i := range pairEntries(d, field, was, now, name) {
		d.add(field, "", nil, now[i])
	}
}

// diffPlaced is diffEntries for a list whose order counts. An entry added in
// front of one that is in both lists is recorded with that place.
func diffPlaced[E any](d *fieldDiff, field string, was, now []E, name func(E) string) {
	added := pairEntries(d, field, was, now, name)
	for _, i := range added {
		d.add(field, "", nil, now[i])
		for next := i + 1; next < len(now); next++ {
			if !slices.Contains(added, next) {
				d.changes[len(d.changes)-1].Before = name(now[next])
				break
			}
		}
	}
}

// pairEntries records what became of the entries of was, and returns the positions
// in now of the entries that are new.
func pairEntries[E any](d *fieldDiff, field string, was, now []E, name func(E) string) (added []int) {
	for i := range now {
		added = append(added, i)
	}
	take := func(match func(E) bool) (E, bool) {
		if at := slices.IndexFunc(added, func(i int) bool { return match(now[i]) }); at >= 0 {
			e := now[added[at]]
			added = slices.Delete(added, at, at+1)
			return e, true
		}
		var none E
		return none, false
	}
	var changed []E
	for _, e := range was {
		if _, kept := take(func(n E) bool { return same(e, n) }); !kept {
			changed = append(changed, e)
		}
	}
	for _, e := range changed {
		if to, ok := take(func(n E) bool { return name(e) == name(n) }); ok {
			d.add(field, "", e, to)
		} else {
			d.add(field, "", e, nil)
		}
	}
	return added
}

func diffNamed[K ~string, V any](d *fieldDiff, field string, was, now map[K]V) {
	for _, k := range slices.Sorted(maps.Keys(was)) {
		if to, ok := now[k]; !ok {
			d.add(field, string(k), was[k], nil)
		} else if !same(was[k], to) {
			d.add(field, string(k), was[k], to)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(now)) {
		if _, ok := was[k]; !ok {
			d.add(field, string(k), nil, now[k])
		}
	}
}

func patternName(p profile.Pattern) string       { return p.Regex }
func exampleName(e profile.VoiceExample) string  { return e.Before }
func constraintName(c profile.Constraint) string { return c.ID }

func termName(t TermInfo) string {
	key := termtypes.TermIdentity(t.Term())
	return key.Locale + "\x00" + key.Text
}

// checkTerm reads a term an edit writes.
func checkTerm(now *TermInfo) error {
	if strings.TrimSpace(now.Text) == "" || now.Locale == "" {
		return errors.New("a term needs its text and its language")
	}
	if now.Status == "" {
		now.Status = string(model.TermApproved)
	}
	return nil
}

// A field makes one change in the record it belongs to.
type field interface {
	// take makes the change if the record still holds what the sender started
	// from.
	take(c FieldChange) (taken, error)
	// set makes the change whatever the record holds.
	set(c FieldChange) error
	// holds reports whether the record holds what the change leaves there. An
	// entry of a list that the change takes out is not looked for: another one
	// can have its name.
	holds(c FieldChange) (bool, error)
	// about reports whether two changes of the field are about one entry of it.
	about(a, b FieldChange) bool
}

// taken is what became of one change.
type taken struct {
	changed bool
	// conflict says that the record holds theirs there, and not what the
	// sender started from. The record stays as it is.
	conflict bool
	theirs   any
}

func mergeFields(changes []FieldChange, of func(FieldChange) (field, bool)) (FieldMerge, error) {
	var out FieldMerge
	if len(changes) == 0 {
		return out, fmt.Errorf("%w: it has no field", ErrFieldChange)
	}
	for _, c := range changes {
		f, ok := of(c)
		if !ok {
			return out, fmt.Errorf("%w: %q is no field a save changes", ErrFieldChange, c.Field)
		}
		got, err := f.take(c)
		if err != nil {
			return out, fmt.Errorf("%w: %s: %w", ErrFieldChange, c.Field, err)
		}
		out.Changed = out.Changed || got.changed
		if !got.conflict {
			continue
		}
		held := FieldConflict{Change: c}
		if held.Theirs, err = raw(got.theirs); err != nil {
			return out, err
		}
		out.Conflicts = append(out.Conflicts, held)
	}
	return out, nil
}

// single is a field with one value. A value left out is the empty one.
type single[T any] struct{ at *T }

func (f single[T]) take(c FieldChange) (taken, error) {
	was, _, err := value[T](c.Was)
	if err != nil {
		return taken{}, err
	}
	now, _, err := value[T](c.Now)
	if err != nil {
		return taken{}, err
	}
	switch held := *f.at; {
	case same(held, now):
		return taken{}, nil
	case !same(held, was):
		return taken{conflict: true, theirs: held}, nil
	}
	*f.at = now
	return taken{changed: true}, nil
}

func (f single[T]) set(c FieldChange) error {
	now, _, err := value[T](c.Now)
	if err == nil {
		*f.at = now
	}
	return err
}

func (f single[T]) holds(c FieldChange) (bool, error) {
	now, _, err := value[T](c.Now)
	return err == nil && same(*f.at, now), err
}

func (f single[T]) about(a, b FieldChange) bool { return true }

// entries is a field that holds a list. An entry is found by its content, so a
// changed one keeps its place, and two that share a name stay apart.
type entries[E any] struct {
	list *[]E
	// name is what a person calls an entry. It finds the entry somebody else
	// changed meanwhile.
	name func(E) string
	// unique says that the list never holds two entries of one name.
	unique bool
	// check refuses an entry no edit may write.
	check func(now *E) error
}

func (f entries[E]) take(c FieldChange) (taken, error) {
	was, had, now, wants, err := sides[E](c)
	if err != nil {
		return taken{}, err
	}
	if wants && f.check != nil {
		if err := f.check(&now); err != nil {
			return taken{}, err
		}
	}
	list := *f.list
	at := slices.IndexFunc(list, func(e E) bool { return had && same(e, was) })
	called := func(e E) int {
		return slices.IndexFunc(list, func(held E) bool { return f.name(held) == f.name(e) })
	}
	there := wants && slices.ContainsFunc(list, func(e E) bool { return same(e, now) })
	if wants && !there && f.unique {
		// Somebody else can have given the name to another entry by now.
		if i := called(now); i >= 0 && i != at {
			return taken{conflict: true, theirs: list[i]}, nil
		}
	}
	switch {
	case at >= 0 && wants && !there:
		list = slices.Clone(list)
		list[at] = now
	case at >= 0 && (!wants || f.unique && !same(was, now)):
		list = slices.Delete(slices.Clone(list), at, at+1)
	case there:
		return taken{}, nil
	case !had:
		list = f.insert(list, now, c.Before)
	default:
		// The entry the sender started from is gone, or it is another one now.
		if i := called(was); i >= 0 {
			return taken{conflict: true, theirs: list[i]}, nil
		}
		return taken{conflict: wants}, nil
	}
	*f.list = list
	return taken{changed: true}, nil
}

// insert returns list with a new entry in front of the one with the name before
// (FieldChange.Before).
func (f entries[E]) insert(list []E, now E, before string) []E {
	at := len(list)
	if before != "" {
		if i := slices.IndexFunc(list, func(e E) bool { return f.name(e) == before }); i >= 0 {
			at = i
		}
	}
	return slices.Insert(slices.Clone(list), at, now)
}

// set puts the new entry where the one it replaces stands, whether that is
// still the one the writer started from or another one of its name by now.
func (f entries[E]) set(c FieldChange) error {
	was, had, now, wants, err := sides[E](c)
	if err != nil {
		return err
	}
	list := slices.Clone(*f.list)
	there := wants && slices.ContainsFunc(list, func(e E) bool { return same(e, now) })
	at := -1
	if had {
		at = slices.IndexFunc(list, func(e E) bool { return same(e, was) })
		if at < 0 && there && f.name(was) == f.name(now) {
			// Somebody made this change already. Another entry of the name is
			// not the one they changed.
			return nil
		}
		if at < 0 {
			at = slices.IndexFunc(list, func(e E) bool { return f.name(e) == f.name(was) })
		}
	}
	if wants {
		// The name belongs to one entry, or this entry is there already.
		twin := slices.IndexFunc(list, func(e E) bool {
			return same(e, now) || f.unique && f.name(e) == f.name(now)
		})
		switch {
		case at < 0 && twin < 0:
			list = f.insert(list, now, c.Before)
		case at < 0:
			list[twin] = now
		default:
			list[at] = now
			if twin >= 0 && twin != at {
				list = slices.Delete(list, twin, twin+1)
			}
		}
	} else if at >= 0 {
		list = slices.Delete(list, at, at+1)
	}
	*f.list = list
	return nil
}

func (f entries[E]) holds(c FieldChange) (bool, error) {
	_, _, now, wants, err := sides[E](c)
	return err == nil && (!wants || slices.ContainsFunc(*f.list, func(e E) bool { return same(e, now) })), err
}

func (f entries[E]) about(a, b FieldChange) bool {
	names := func(c FieldChange) (out []string) {
		was, had, now, wants, err := sides[E](c)
		if err != nil {
			return nil
		}
		if had {
			out = append(out, f.name(was))
		}
		if wants {
			out = append(out, f.name(now))
		}
		return out
	}
	of := names(b)
	return slices.ContainsFunc(names(a), func(n string) bool { return slices.Contains(of, n) })
}

// named is a field that holds its entries by name.
type named[K ~string, V any] struct{ at *map[K]V }

func (f named[K, V]) take(c FieldChange) (taken, error) {
	if c.Key == "" {
		return taken{}, errors.New("an entry is named by its key")
	}
	was, had, now, wants, err := sides[V](c)
	if err != nil {
		return taken{}, err
	}
	key := K(c.Key)
	held, holds := (*f.at)[key]
	switch {
	case holds == wants && (!wants || same(held, now)):
		return taken{}, nil
	case !holds && had:
		return taken{conflict: true}, nil
	case holds && (!had || !same(held, was)):
		return taken{conflict: true, theirs: held}, nil
	}
	next := maps.Clone(*f.at)
	if next == nil {
		next = map[K]V{}
	}
	if wants {
		next[key] = now
	} else {
		delete(next, key)
	}
	*f.at = next
	return taken{changed: true}, nil
}

func (f named[K, V]) set(c FieldChange) error {
	if c.Key == "" {
		return errors.New("an entry is named by its key")
	}
	_, _, now, wants, err := sides[V](c)
	if err != nil {
		return err
	}
	next := maps.Clone(*f.at)
	if wants {
		if next == nil {
			next = map[K]V{}
		}
		next[K(c.Key)] = now
	} else {
		delete(next, K(c.Key))
	}
	*f.at = next
	return nil
}

func (f named[K, V]) holds(c FieldChange) (bool, error) {
	_, _, now, wants, err := sides[V](c)
	held, there := (*f.at)[K(c.Key)]
	return err == nil && there == wants && (!wants || same(held, now)), err
}

func (f named[K, V]) about(a, b FieldChange) bool { return a.Key == b.Key }

// sides reads the change of an entry: what it was, and what it shall be.
func sides[T any](c FieldChange) (was T, had bool, now T, wants bool, err error) {
	if was, had, err = value[T](c.Was); err != nil {
		return
	}
	if now, wants, err = value[T](c.Now); err != nil {
		return
	}
	if !had && !wants {
		err = errors.New("an entry is added, changed or removed")
	}
	return
}

// value reads one side of a change. It reports whether the side is there.
func value[T any](b json.RawMessage) (v T, there bool, err error) {
	if len(b) == 0 || string(b) == "null" {
		return v, false, nil
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return v, false, err
	}
	return v, true, nil
}

func raw(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

// same reports whether two values say the same. A record read over the wire
// has an empty list where a stored one has none, and a date in the time zone
// of whoever wrote it. In what a voice sets for a language, an empty list and a
// false are values of their own: they turn off what the voice sets elsewhere.
func same(a, b any) bool { return reflect.DeepEqual(plain(a), plain(b)) }

func plain(v any) any {
	switch t := v.(type) {
	case TermInfo:
		t.Validity = inUTC(t.Validity)
		v = t
	case *graph.Validity:
		v = inUTC(t)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return v
	}
	if _, ok := v.(profile.LocaleOverride); ok {
		return out
	}
	return withoutEmpties(out)
}

func withoutEmpties(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, inner := range t {
			if inner = withoutEmpties(inner); inner == nil {
				delete(t, k)
			} else {
				t[k] = inner
			}
		}
		if len(t) == 0 {
			return nil
		}
	case []any:
		if len(t) == 0 {
			return nil
		}
		for i := range t {
			t[i] = withoutEmpties(t[i])
		}
	}
	return v
}

func inUTC(v *graph.Validity) *graph.Validity {
	if v == nil {
		return nil
	}
	out := *v
	if v.ValidFrom != nil {
		from := v.ValidFrom.UTC()
		out.ValidFrom = &from
	}
	if v.ValidTo != nil {
		to := v.ValidTo.UTC()
		out.ValidTo = &to
	}
	return &out
}
