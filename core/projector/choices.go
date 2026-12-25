package projector

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Two people can change one term or one voice, neither having seen what the
// other wrote. Changes of different fields both stand. For a field both
// changed, the log lets the later version stand, and somebody has to choose
// (OpenChoices): a push that holds such a choice is refused, by the checkout
// that sends it and by the venue that takes it in.
//
// The answer is a write like any other (Projector.Choose). It starts from what
// the others have, which is how every reader sees that its writer knew both.

// Side says who wrote something: the writer whose entries are asked about, or
// everybody else.
type Side string

const (
	SideNone   Side = ""
	SideYours  Side = "yours"
	SideTheirs Side = "theirs"
)

// OpenChoice is a term or a voice for which somebody has to choose.
type OpenChoice struct {
	// Log is the kind of the entries the choice is about, KindTerms or
	// KindVoice.
	Log string
	// ID and Name are the concept's or the profile's.
	ID   string
	Name string
	// Removed names the side that removed the record, while the other one
	// changed it. Fields are then what that other side changed.
	Removed Side
	Fields  []ChoiceField
	// theirs is the record as the others have it (*T of the kind), nil where
	// they removed it, and kept the one that stays when the removal is not
	// what somebody chooses.
	theirs, kept any
}

// ChoiceField is one field of an OpenChoice. Its Change holds the writer's
// version and Theirs what the others have.
type ChoiceField struct {
	venue.OpenField
	// TheirEntry is the entry that made the others' version, empty where the
	// log holds none. TheirAuthor is who that entry says appended it, empty
	// where it names nobody.
	TheirEntry  string
	TheirAuthor string
	// Unsaid says that the writer's entry puts the whole record and doesn't say
	// which fields it changed, so nobody can tell whether it changed this one.
	Unsaid bool
}

// Entries are the operations of one side that the choice is about.
func (c OpenChoice) Entries(side Side) []string {
	var out []string
	for _, f := range c.Fields {
		id := f.Entry
		if side == SideTheirs {
			id = f.TheirEntry
		}
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// Mine reports whether an operation is one of the writer's own that nobody else
// has seen.
type Mine func(workspace.Op) bool

// Unsent is Mine for a checkout: a write that was made here and that no remote
// holds. known are the operations a remote holds (workspace.Workspace.RemoteOps).
// A copy that a pull made of what the venue holds is the venue's.
func Unsent(known map[string]bool) Mine {
	return func(op workspace.Op) bool {
		if op.Received || known[op.ID] {
			return false
		}
		origin, err := OriginOf(op)
		return err == nil && origin.By != OriginPull
	}
}

// OpenChoices returns the terms and the voices of a project that mine and the
// rest of its log both changed in one field, terms first, each kind by id. A
// write that a verdict left standing as a suggestion changes nothing, on either
// side.
func OpenChoices(ctx context.Context, log LogReader, key workspace.ProjectKey, mine Mine) ([]OpenChoice, error) {
	concepts, err := readConcepts(ctx, log, key, mine, true, nil)
	if err != nil {
		return nil, err
	}
	out, err := openIn(concepts, conceptKind, KindTerms)
	if err != nil {
		return nil, err
	}
	voices, err := readVoices(ctx, log, key, mine)
	if err != nil {
		return nil, err
	}
	more, err := openIn(voices, voiceKind, KindVoice)
	return append(out, more...), err
}

// Theirs is a project's terms as everybody else has them: what the log holds
// without the writer's own entries.
type Theirs struct {
	concepts  records[termtypes.Concept]
	relations map[string]*relationSides
}

// relationSides is one relation of a log: what the others wrote last, nil where
// that removed it, and whether the writer's own entries wrote it too.
type relationSides struct {
	theirs *termtypes.ConceptRelation
	last   source
	mine   bool
}

// source is where an entry of a log comes from.
type source struct {
	op  string
	seq int64
	// copied says that a pull copied it from the venue's stores.
	copied bool
	author string
}

// TheirTerms reads Theirs from a project's log.
func TheirTerms(ctx context.Context, log LogReader, key workspace.ProjectKey, mine Mine) (*Theirs, error) {
	out := &Theirs{relations: map[string]*relationSides{}}
	var err error
	out.concepts, err = readConcepts(ctx, log, key, mine, false, func(from source, own bool, s step) {
		put := func(id string, r *termtypes.ConceptRelation) {
			at := out.relations[id]
			if at == nil {
				at = &relationSides{}
				out.relations[id] = at
			}
			if own {
				at.mine = true
				return
			}
			at.theirs, at.last = r, from
		}
		for i := range s.PutRelations {
			put(s.PutRelations[i].ID, &s.PutRelations[i])
		}
		for _, id := range s.DeleteRelations {
			put(id, nil)
		}
	})
	return out, err
}

// Concept returns a concept as the others have it, nil for one they don't.
func (t *Theirs) Concept(id string) *termtypes.Concept {
	if t == nil || t.concepts[id] == nil {
		return nil
	}
	return t.concepts[id].theirs
}

// KeepsRelation reports whether the writer changed or removed a relation that
// the venue holds as the others last wrote it.
func (t *Theirs) KeepsRelation(venues termtypes.ConceptRelation, same func(a, b termtypes.ConceptRelation) bool) bool {
	if t == nil || t.relations[venues.ID] == nil {
		return false
	}
	r := t.relations[venues.ID]
	return r.mine && r.theirs != nil && same(*r.theirs, venues)
}

// ArrivedTerms is what others wrote to a project's terms.
type ArrivedTerms struct {
	// Concepts holds each concept as the others have it, nil where they
	// removed it.
	Concepts map[string]*termtypes.Concept
	// Relations is the same for relations.
	Relations map[string]*termtypes.ConceptRelation
}

// Arrived returns the concepts and relations somebody else wrote after the
// local position after. pulled names the operations a pull read
// (workspace.Workspace.PulledOps); what a pull copied from the venue's stores
// counts as well.
func (t *Theirs) Arrived(after int64, pulled map[string]bool) ArrivedTerms {
	out := ArrivedTerms{Concepts: map[string]*termtypes.Concept{}, Relations: map[string]*termtypes.ConceptRelation{}}
	arrived := func(from source) bool { return from.seq > after && (from.copied || pulled[from.op]) }
	for id, s := range t.concepts {
		if slices.ContainsFunc(s.wrote, func(e entry[termtypes.Concept]) bool { return arrived(e.source) }) {
			out.Concepts[id] = s.theirs
		}
	}
	for id, r := range t.relations {
		if arrived(r.last) {
			out.Relations[id] = r.theirs
		}
	}
	return out
}

// Take returns the concept a store holds once a copy of the venue's record is
// taken in: held with what the venue changed since its last entry in the log.
// Changed is false where that is nothing. Held is nil for a concept the store
// lacks. Nil Theirs, of a project without a log, takes the venue's record.
func (t *Theirs) Take(held *termtypes.Concept, venues termtypes.Concept) (c termtypes.Concept, changed bool, err error) {
	if t == nil {
		return venues, true, nil
	}
	venues = terms.NormalizedConcept(venues)
	last := t.Concept(venues.ID)
	if last == nil {
		if held == nil {
			return venues, true, nil
		}
		last = &termtypes.Concept{ID: venues.ID}
	}
	fields, err := venue.ConceptChanges(*last, venues)
	if err != nil || len(fields) == 0 {
		return termtypes.Concept{}, false, err
	}
	if held == nil {
		return venues, true, nil
	}
	c, err = venue.ReplayConcept(*held, fields)
	return c, true, err
}

// sides is one record of a log, taken apart.
type sides[T any] struct {
	// theirs is the record without the writer's own entries, nil where the
	// others hold none, and wrote are the entries that made it.
	theirs *T
	wrote  []entry[T]
	// mine are the writer's own entries.
	mine []entry[T]
}

// entry is one operation's write of a record: put, or a removal of removed.
type entry[T any] struct {
	source
	put     *T
	removed *T
	change  *recordChange
}

type records[T any] map[string]*sides[T]

func (r records[T]) add(kind recordKind[T], id string, own bool, e entry[T]) error {
	s := r[id]
	if s == nil {
		s = &sides[T]{}
		r[id] = s
	}
	if own {
		s.mine = append(s.mine, e)
		return nil
	}
	s.wrote = append(s.wrote, e)
	if e.put == nil {
		s.theirs = nil
		return nil
	}
	merged, err := kind.fold(s.theirs, *e.put, e.change)
	s.theirs = &merged
	return err
}

func readConcepts(ctx context.Context, log LogReader, key workspace.ProjectKey, mine Mine, both bool, also func(from source, own bool, s step)) (records[termtypes.Concept], error) {
	out := records[termtypes.Concept]{}
	return out, eachStep(ctx, log, key, KindTerms, mine, both, func(from source, own bool, s step) error {
		if also != nil {
			also(from, own, s)
		}
		for _, c := range s.PutConcepts {
			c = terms.NormalizedConcept(c)
			if err := out.add(conceptKind, c.ID, own, entry[termtypes.Concept]{source: from, put: &c, change: changeIn(s.ConceptChanges, c.ID)}); err != nil {
				return err
			}
		}
		for _, id := range s.DeleteConcepts {
			e := entry[termtypes.Concept]{source: from}
			if at := slices.IndexFunc(s.RemovedConcepts, func(c termtypes.Concept) bool { return c.ID == id }); at >= 0 {
				e.removed = &s.RemovedConcepts[at]
			}
			if err := out.add(conceptKind, id, own, e); err != nil {
				return err
			}
		}
		return nil
	})
}

func readVoices(ctx context.Context, log LogReader, key workspace.ProjectKey, mine Mine) (records[coreprofile.VoiceProfile], error) {
	out := records[coreprofile.VoiceProfile]{}
	return out, eachStep(ctx, log, key, KindVoice, mine, true, func(from source, own bool, s step) error {
		for _, prof := range s.profiles() {
			if err := out.add(voiceKind, prof.ID, own, entry[coreprofile.VoiceProfile]{source: from, put: prof, change: changeIn(s.VoiceChanges, prof.ID)}); err != nil {
				return err
			}
		}
		for _, id := range s.DeleteProfiles {
			e := entry[coreprofile.VoiceProfile]{source: from}
			if at := slices.IndexFunc(s.RemovedProfiles, func(p *coreprofile.VoiceProfile) bool { return p.ID == id }); at >= 0 {
				e.removed = s.RemovedProfiles[at]
			}
			if err := out.add(voiceKind, id, own, e); err != nil {
				return err
			}
		}
		return nil
	})
}

// eachStep calls fn with each step a rebuild of the project replays, in log
// order, and whether it is one of the writer's own. With both, a log that holds
// none of the writer's own is not read further: nobody has to choose there.
func eachStep(ctx context.Context, log LogReader, key workspace.ProjectKey, kind string, mine Mine, both bool, fn func(from source, own bool, s step) error) error {
	ops, err := projectOps(ctx, log, key, kind, time.Time{})
	if err != nil || (both && !slices.ContainsFunc(ops, mine)) {
		return err
	}
	for _, op := range ops {
		steps, origin, err := decodeSteps(ctx, log, op)
		if Unreadable(err) {
			continue
		}
		if err != nil {
			return err
		}
		from, own := source{op: op.ID, seq: op.Seq, copied: origin.By == OriginPull, author: recordedActor(op).Name}, mine(op)
		for _, s := range steps {
			s.stamp(op.At)
			if err := fn(from, own, s); err != nil {
				return err
			}
		}
	}
	return nil
}

func openIn[T any](in records[T], kind recordKind[T], logKind string) ([]OpenChoice, error) {
	var out []OpenChoice
	for _, id := range slices.Sorted(maps.Keys(in)) {
		s := in[id]
		if len(s.mine) == 0 || len(s.wrote) == 0 {
			continue
		}
		choice, err := s.open(kind)
		if err != nil {
			return nil, err
		}
		if len(choice.Fields) == 0 {
			continue
		}
		choice.Log, choice.ID = logKind, id
		kept := s.theirs
		for i := len(s.mine) - 1; i >= 0 && kept == nil; i-- {
			kept = s.mine[i].put
		}
		choice.Name = kind.name(*kept)
		choice.theirs, choice.kept = s.theirs, kept
		out = append(out, choice)
	}
	return out, nil
}

// open makes the writer's own entries in the record as the others have it, and
// returns what somebody has to choose.
func (s *sides[T]) open(kind recordKind[T]) (OpenChoice, error) {
	var (
		out   OpenChoice
		blank T
		// removal holds the fields of a record that one side removed.
		removal []venue.OpenField
		fields  = kind.open(blank)
		// now is the others' record with every one of the writer's entries
		// made in it, nil once the writer removed it.
		now = s.theirs
		// alone says that the writer put the record again, or first.
		alone bool
		// unsaid holds the entries that don't say what they changed.
		unsaid = map[string]bool{}
	)
	if s.theirs != nil {
		fields = kind.open(*s.theirs)
	}
	for _, e := range s.mine {
		if e.put == nil {
			out.Removed, removal, alone = SideNone, nil, false
			left, from := fields.Open, now
			fields, now = kind.open(blank), nil
			if s.theirs == nil {
				continue
			}
			var was T
			if e.removed != nil {
				was = *e.removed
			}
			if since, err := kind.changes(was, *s.theirs); err != nil || len(since) == 0 {
				// The writer removed what the others have.
				if err != nil {
					return OpenChoice{}, err
				}
				continue
			}
			if from == nil {
				from = s.theirs
			}
			since, err := kind.changes(was, *from)
			if err != nil {
				return OpenChoice{}, err
			}
			for _, c := range since {
				removal = append(removal, venue.OpenField{
					Entry: e.op, Change: venue.FieldChange{Field: c.Field, Key: c.Key, Was: c.Was}, Theirs: c.Now,
				})
			}
			for _, f := range left {
				f.Entry, f.Change.Now = e.op, nil
				removal = append(removal, f)
			}
			if len(removal) > 0 {
				out.Removed = SideYours
			}
			continue
		}
		change := e.change
		unsaid[e.op] = change == nil
		if s.theirs == nil {
			if !alone && change != nil && !change.New {
				// They removed what this entry changes.
				out.Removed = SideTheirs
				for _, c := range change.Fields {
					next := venue.OpenField{Entry: e.op, Change: c}
					if at := slices.IndexFunc(removal, func(f venue.OpenField) bool { return fields.SameField(f.Change, c) }); at >= 0 {
						next.Change.Was = removal[at].Change.Was
						removal[at] = next
						continue
					}
					removal = append(removal, next)
				}
				continue
			}
			out.Removed, removal, alone = SideNone, nil, true
			continue
		}
		if now == nil {
			// The writer puts back what they removed. A field the others changed
			// meanwhile stays open, unless it holds their version now.
			still, err := kind.changes(*e.put, *s.theirs)
			if err != nil {
				return OpenChoice{}, err
			}
			fields, now = kind.open(*s.theirs), s.theirs
			for _, f := range removal {
				if at := slices.IndexFunc(still, func(c venue.FieldChange) bool { return fields.SameField(f.Change, c) }); at >= 0 {
					f.Entry, f.Change.Now, f.Theirs = e.op, still[at].Was, still[at].Now
					fields.Open = append(fields.Open, f)
				}
			}
			out.Removed, removal = SideNone, nil
		}
		if change == nil {
			since, err := kind.changes(*s.theirs, *e.put)
			if err != nil {
				return OpenChoice{}, err
			}
			if err := fields.Ask(e.op, since); err != nil {
				return OpenChoice{}, err
			}
			now = e.put
			continue
		}
		made, err := kind.fieldsOf(*e.put, *change)
		if err != nil {
			return OpenChoice{}, err
		}
		if err := fields.Make(e.op, made); err != nil {
			return OpenChoice{}, err
		}
		next, err := kind.replay(*now, made)
		if err != nil {
			return OpenChoice{}, err
		}
		now = &next
	}
	open := fields.Open
	if out.Removed != SideNone {
		open = removal
	}
	for _, f := range open {
		by := s.author(fields, f.Change, out.Removed)
		out.Fields = append(out.Fields, ChoiceField{OpenField: f, TheirEntry: by.op, TheirAuthor: by.author, Unsaid: unsaid[f.Entry]})
	}
	return out, nil
}

// author is the others' entry that last wrote the field c names, or that
// removed the record.
func (s *sides[T]) author(fields *venue.OpenFields[T], c venue.FieldChange, removed Side) source {
	for _, e := range slices.Backward(s.wrote) {
		if removed == SideTheirs {
			return e.source
		}
		if e.change == nil || e.change.New || slices.ContainsFunc(e.change.Fields, func(d venue.FieldChange) bool { return fields.SameField(d, c) }) {
			return e.source
		}
	}
	return source{}
}

// ErrNoChoice reports a choice that is no longer open.
var ErrNoChoice = errors.New("projector: nobody has to choose there")

// Choose answers an open choice with one side's version of everything it asks.
// The answer is a write of its own, so the others receive it with the next push
// and are not asked again.
func (p *Projector) Choose(ctx context.Context, choice OpenChoice, side Side) error {
	if p.log == nil || len(choice.Fields) == 0 || (side != SideYours && side != SideTheirs) {
		return ErrNoChoice
	}
	if choice.Log == KindVoice {
		put, change, err := answer(ctx, choice, side, voiceKind, p.heldVoice)
		if err != nil {
			return err
		}
		if put == nil {
			theirs, _ := choice.theirs.(*coreprofile.VoiceProfile)
			return p.put(ctx, KindVoice, step{DeleteProfiles: []string{choice.ID}, RemovedProfiles: listed(theirs)})
		}
		return p.put(ctx, KindVoice, step{UpdateProfiles: []*coreprofile.VoiceProfile{put}, VoiceChanges: map[string]recordChange{choice.ID: change}})
	}
	put, change, err := answer(ctx, choice, side, conceptKind, p.heldConcept)
	if err != nil {
		return err
	}
	if put == nil {
		out := step{DeleteConcepts: []string{choice.ID}}
		if theirs, _ := choice.theirs.(*termtypes.Concept); theirs != nil {
			out.RemovedConcepts = []termtypes.Concept{*theirs}
		}
		return p.put(ctx, KindTerms, out)
	}
	return p.put(ctx, KindTerms, step{PutConcepts: []termtypes.Concept{*put}, ConceptChanges: map[string]recordChange{choice.ID: change}})
}

func listed[T any](v *T) []*T {
	if v == nil {
		return nil
	}
	return []*T{v}
}

// answer is the record that choosing one side writes, nil for a removal, and
// what the write changes in it. The write says so itself: where the store holds
// the chosen version already, a comparison would find nothing.
func answer[T any](ctx context.Context, choice OpenChoice, side Side, kind recordKind[T], read func(context.Context, string) (*T, error)) (*T, recordChange, error) {
	if choice.Removed == side {
		return nil, recordChange{}, nil
	}
	kept, _ := choice.kept.(*T)
	if choice.Removed != SideNone {
		if kept == nil {
			return nil, recordChange{}, ErrNoChoice
		}
		return kept, recordChange{New: true}, nil
	}
	held, err := read(ctx, choice.ID)
	if err != nil {
		return nil, recordChange{}, err
	}
	if held == nil {
		held = kept
	}
	var change recordChange
	for _, f := range choice.Fields {
		change.Fields = append(change.Fields, f.Choose(side == SideYours))
	}
	put, err := kind.replay(*held, change.Fields)
	return &put, change, err
}

// openCache holds the open choices of a project at one position of its log.
type openCache struct {
	read    bool
	head    int64
	choices []OpenChoice
}

// remoteReader is a log that knows which operations a remote holds.
type remoteReader interface {
	RemoteOps(ctx context.Context, key workspace.ProjectKey) (map[string]bool, error)
}

// OpenChoices returns the terms and the voices of the project that this
// checkout and somebody else both changed in one field, for a person to choose.
// A project that has never exchanged its log with a remote has none.
func (p *Projector) OpenChoices(ctx context.Context) ([]OpenChoice, error) {
	p.lock.Lock()
	defer p.lock.Unlock()
	return p.openChoices(ctx)
}

// openChoices are the choices open in the project's log now. They are read
// again once the log moved by more than this projector's own writes of other
// records. The caller holds the projector's lock.
func (p *Projector) openChoices(ctx context.Context) ([]OpenChoice, error) {
	log, ok := p.log.(remoteReader)
	if !ok {
		return nil, nil
	}
	head, err := p.log.SubjectHead(ctx, p.key, "")
	if err != nil {
		return nil, err
	}
	if p.open.read && p.open.head == head {
		return p.open.choices, nil
	}
	known, err := log.RemoteOps(ctx, p.key)
	if err != nil {
		return nil, err
	}
	var choices []OpenChoice
	if len(known) > 0 {
		if choices, err = OpenChoices(ctx, p.log, p.key, Unsent(known)); err != nil {
			return nil, err
		}
	}
	*p.open = openCache{read: true, head: head, choices: choices}
	return choices, nil
}

// answersOpen makes a write of a field that somebody has to choose the answer:
// it starts from what the others have. Whoever writes the field once the log
// holds both versions has seen them. The caller holds the projector's lock.
func (p *Projector) answersOpen(ctx context.Context, parts []pending) error {
	if p.origin.By == OriginPull {
		return nil
	}
	changes := false
	for _, part := range parts {
		for _, s := range part.steps {
			changes = changes || changesHeld(s.ConceptChanges) || changesHeld(s.VoiceChanges) || len(s.RemovedConcepts)+len(s.RemovedProfiles) > 0
		}
	}
	if !changes {
		return nil
	}
	choices, err := p.openChoices(ctx)
	if err != nil {
		return err
	}
	for _, choice := range choices {
		for _, part := range parts {
			for i := range part.steps {
				if part.steps[i].answers(choice) {
					p.open.read = false
				}
			}
		}
	}
	return nil
}

func changesHeld(changes map[string]recordChange) bool {
	for _, c := range changes {
		if !c.New && len(c.Fields) > 0 {
			return true
		}
	}
	return false
}

// answers starts the step's writes of a record from what the others have, and
// reports whether it writes the record.
func (s *step) answers(choice OpenChoice) bool {
	changes := s.ConceptChanges
	if choice.Log == KindVoice {
		changes = s.VoiceChanges
	}
	change, writes := changes[choice.ID]
	switch {
	case writes && choice.Removed == SideTheirs:
		changes[choice.ID] = recordChange{New: true, Fields: change.Fields}
	case writes:
		for _, f := range choice.Fields {
			if at := slices.IndexFunc(change.Fields, func(c venue.FieldChange) bool { return choice.sameField(f.Change, c) }); at >= 0 {
				change.Fields[at].Was = f.Theirs
			}
		}
	}
	if theirs, ok := choice.theirs.(*termtypes.Concept); ok && theirs != nil && choice.Log == KindTerms {
		if at := slices.IndexFunc(s.RemovedConcepts, func(c termtypes.Concept) bool { return c.ID == choice.ID }); at >= 0 {
			s.RemovedConcepts[at], writes = *theirs, true
		}
	}
	if theirs, ok := choice.theirs.(*coreprofile.VoiceProfile); ok && theirs != nil && choice.Log == KindVoice {
		if at := slices.IndexFunc(s.RemovedProfiles, func(p *coreprofile.VoiceProfile) bool { return p.ID == choice.ID }); at >= 0 {
			s.RemovedProfiles[at], writes = coreprofile.Authored(theirs), true
		}
	}
	return writes
}

// sameField reports whether two changes of the choice's record are about one
// field.
func (c OpenChoice) sameField(a, b venue.FieldChange) bool {
	if c.Log == KindVoice {
		return venue.OpenVoice(coreprofile.VoiceProfile{}).SameField(a, b)
	}
	return venue.OpenConcept(termtypes.Concept{}).SameField(a, b)
}
