// Package contextchange builds the event of a change to a project's context
// (event.ContextChange) from what admission decided about its operations. An
// operation in force counts under its own verb, and one that waits for a
// decision counts as proposed. The server's routes and the push worker both
// count here, so the feed says the same thing whichever of them stored an
// operation.
package contextchange

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/workspace"
)

// The sources a context change names (event.ContextChange.Source).
const (
	SourcePush   = "push"
	SourceDecide = "decide"
	SourceVoice  = "voice"
)

// ResourceType is the audit resource type of a context change.
const ResourceType = "context"

// verbs maps each ledger operation kind to the operation a context change
// counts it under once it is in force. A signal and a check record evidence
// about other operations and change no item, so they are absent and go
// uncounted.
var verbs = map[contextop.Kind]event.ContextOperation{
	contextop.KindObserve:   event.ContextOpAdd,
	contextop.KindImport:    event.ContextOpAdd,
	contextop.KindCorrect:   event.ContextOpEdit,
	contextop.KindEdit:      event.ContextOpEdit,
	contextop.KindWiden:     event.ContextOpEdit,
	contextop.KindKeep:      event.ContextOpKeep,
	contextop.KindEstablish: event.ContextOpKeep,
	contextop.KindDrop:      event.ContextOpDrop,
	contextop.KindWithdraw:  event.ContextOpRetire,
	contextop.KindReset:     event.ContextOpRetire,
	contextop.KindAttest:    event.ContextOpAttest,
}

// subjectItems maps a ledger subject kind to the item kind a context change
// counts it under. An operation whose subject cannot be read is a decision.
var subjectItems = map[optypes.SubjectKind]event.ContextItemKind{
	optypes.SubjectTerm:   event.ContextItemTermRule,
	optypes.SubjectNote:   event.ContextItemNote,
	optypes.SubjectMemory: event.ContextItemMemory,
}

// attestedItems maps an attested item in another store to the item kind a
// context change counts it under.
var attestedItems = map[contextop.ItemKind]event.ContextItemKind{
	contextop.ItemConcept:   event.ContextItemTerm,
	contextop.ItemVoiceRule: event.ContextItemVoiceRule,
}

// Subjects returns what the operation with an id is about, and false for an
// id it does not know.
type Subjects func(id string) (optypes.Subject, bool)

// maxHops bounds how far SubjectsIn follows operations that act on others.
const maxHops = 8

// SubjectsIn reads subjects from operations: those of a push, and those of
// the log it lands in. An operation that states no subject and acts on another
// is about what that one is about.
func SubjectsIn(logs ...[]workspace.Op) Subjects {
	ops := map[string]workspace.Op{}
	for _, log := range logs {
		for _, op := range log {
			ops[op.ID] = op
		}
	}
	return func(id string) (optypes.Subject, bool) {
		for range maxHops {
			op, ok := ops[id]
			if !ok {
				return optypes.Subject{}, false
			}
			b := bodyOf(op)
			if b.Subject.Kind != optypes.SubjectNone || b.Target == "" {
				return b.Subject, true
			}
			id = b.Target
		}
		return optypes.Subject{}, false
	}
}

// ActsOnHeld reports whether an operation of batch acts on one the batch does
// not carry, so naming what it is about takes the project's log.
func ActsOnHeld(batch []workspace.Op) bool {
	carried := make(map[string]bool, len(batch))
	for _, op := range batch {
		carried[op.ID] = true
	}
	return slices.ContainsFunc(batch, func(op workspace.Op) bool {
		if _, ok := verbOf(op); !ok {
			return false
		}
		b := bodyOf(op)
		return b.Subject.Kind == optypes.SubjectNone && b.Target != "" && !carried[b.Target]
	})
}

// Pushed is the change a push makes: what admission decided about the batch it
// carried, and the binding when the push bound the project's context to its
// key. The change is attributed to the actors its operations record, and says so
// when some of it took effect because nobody else could approve it.
func Pushed(judged contextop.Judged, batch []workspace.Op, subjects Subjects, bound bool) event.ContextChange {
	change := build(counted(judged, batch), subjects)
	change.Source = SourcePush
	if len(judged.Alone) > 0 {
		change.ReviewBasis = string(contextop.BasisSoloOwner)
	}
	if bound {
		change.Counts.Add(event.ContextItemBinding, event.ContextOpAdd, 1)
	}
	return change
}

// Decided is the change a person's answer makes: what admission decided about
// the operations the answer recorded. It says so when the answer keeps an item of
// the person's own, or one without a known author, beside other reviewers.
func Decided(judged contextop.Judged, recorded []workspace.Op, subjects Subjects) event.ContextChange {
	change := byPerson(build(counted(judged, recorded), subjects))
	for _, op := range recorded {
		if a := bodyOf(op).Attest; a != nil && (a.Basis == contextop.BasisSelfWarned || a.Basis == contextop.BasisUnknownAuthor) {
			change.ReviewBasis = string(a.Basis)
		}
	}
	return change
}

// OnVoice counts an answer to a suggested edit of a voice under the voice, and
// names it by what the edit does. The operations of the answer act on the
// edit, whose own subject is a note that may name the voice by an id.
func OnVoice(change event.ContextChange, what string) event.ContextChange {
	counts := event.ContextCounts{}
	for _, verbs := range change.Counts {
		for verb, n := range verbs {
			counts.Add(event.ContextItemVoiceProfile, verb, n)
		}
	}
	change.Counts = counts
	samples := change.Samples
	change.Samples = nil
	for _, s := range samples {
		change.AddSample(event.ContextSample{Kind: event.ContextItemVoiceProfile, Operation: s.Operation, Text: what})
	}
	return change
}

// Approved is the change an approval makes: the operations it put in force,
// each under its own verb. The person who approved them made the change, not
// the one whose push proposed them.
func Approved(ops []workspace.Op, subjects Subjects) event.ContextChange {
	entries := make([]entry, 0, len(ops))
	for _, op := range ops {
		if verb, ok := verbOf(op); ok {
			entries = append(entries, entry{op: op, verb: verb})
		}
	}
	return byPerson(build(entries, subjects))
}

// byPerson attributes change to the person who decided it.
func byPerson(change event.ContextChange) event.ContextChange {
	change.ActorKind, change.ActorName, change.Session = event.ContextActorPerson, "", ""
	change.Source = SourceDecide
	return change
}

// entry is one operation and the verb it counts under.
type entry struct {
	op   workspace.Op
	verb event.ContextOperation
}

// counted lists the operations a write changed: those admission judged, in
// order, and those of batch the log held as suggestions that the write put in
// force. An operation the log held already and one admission refused change
// nothing.
func counted(judged contextop.Judged, batch []workspace.Op) []entry {
	var out []entry
	for _, j := range judged.Ops {
		verb, ok := verbOf(j.Op)
		if !ok || (verb == event.ContextOpDrop && len(bodyOf(j.Op).Because) > 0) {
			// A drop that names the suggestion a person answered settles one
			// that said the same again, and the answer counts once.
			continue
		}
		switch j.Outcome {
		case contextop.Admitted:
			out = append(out, entry{op: j.Op, verb: verb})
		case contextop.Suggested:
			out = append(out, entry{op: j.Op, verb: event.ContextOpPropose})
		}
	}
	for _, id := range judged.Reinstated {
		i := slices.IndexFunc(batch, func(op workspace.Op) bool { return op.ID == id })
		if i < 0 {
			continue
		}
		if verb, ok := verbOf(batch[i]); ok {
			out = append(out, entry{op: batch[i], verb: verb})
		}
	}
	return out
}

// verbOf is the operation a context operation counts under once it is in
// force, and false for one outside the context vocabulary.
func verbOf(op workspace.Op) (event.ContextOperation, bool) {
	name, ok := strings.CutPrefix(op.Kind, contextop.OpKindPrefix)
	if !ok {
		return "", false
	}
	if contextop.IsArrival(op) {
		// A note that a pull brought terms from here decides nothing.
		return "", false
	}
	verb, ok := verbs[contextop.Kind(name)]
	return verb, ok
}

// body is the part of a context operation's payload a change reads: who
// recorded it, the subject it states, and the operation it acts on.
type body struct {
	Actor   optypes.Actor          `json:"actor"`
	Voice   json.RawMessage        `json:"voice"`
	Attest  *contextop.Attestation `json:"attest"`
	Subject optypes.Subject        `json:"subject"`
	Target  string                 `json:"target"`
	Because []string               `json:"because"`
}

// bodyOf reads a payload, and the zero body from one that does not decode.
func bodyOf(op workspace.Op) body {
	var b body
	if len(op.Payload) > 0 {
		_ = json.Unmarshal(op.Payload, &b)
	}
	return b
}

// build counts entries by item kind and verb, names the first few items they
// touch, and names the one item when there is only one.
func build(entries []entry, subjects Subjects) event.ContextChange {
	change := event.ContextChange{Counts: event.ContextCounts{}}
	var actors []optypes.Actor
	for _, e := range entries {
		b := bodyOf(e.op)
		subject := b.Subject
		if subject.Kind == optypes.SubjectNone && b.Target != "" && subjects != nil {
			subject, _ = subjects(b.Target)
		}
		change.Counts.Add(itemOf(b, subject), e.verb, 1)
		change.AddSample(sampleOf(subject, e.verb))
		if !slices.Contains(actors, b.Actor) {
			actors = append(actors, b.Actor)
		}
		if len(entries) == 1 {
			change.ItemID = e.op.ID
			if b.Target != "" {
				change.ItemID = b.Target
			}
		}
	}
	change.ActorKind, change.ActorName, change.Session = attributed(actors)
	return change
}

// itemOf is the kind of item an operation with payload b is about.
func itemOf(b body, subject optypes.Subject) event.ContextItemKind {
	if b.Attest != nil {
		if item, ok := attestedItems[b.Attest.Item.Kind]; ok {
			return item
		}
	}
	if len(b.Voice) > 0 && string(b.Voice) != "null" {
		return event.ContextItemVoiceProfile
	}
	if item, ok := subjectItems[subject.Kind]; ok {
		return item
	}
	return event.ContextItemDecision
}

// sampleOf is the sample a ledger subject gives: a term rule's term and
// replacement, or a note's text. Other subjects give an empty sample, which
// AddSample skips.
func sampleOf(subject optypes.Subject, verb event.ContextOperation) event.ContextSample {
	switch subject.Kind {
	case optypes.SubjectTerm:
		if rule, ok := subject.Rule(); ok && subject.Entry != nil {
			// The fields of a term sample have no place for a standing or a
			// language. A note's text does, and every client shows it.
			return event.ContextSample{Kind: event.ContextItemNote, Operation: verb, Text: rulesview.Sentence(subject)}
		} else if ok {
			return event.ContextSample{
				Kind: event.ContextItemTermRule, Operation: verb,
				Term: rule.Term, Replacement: rule.Replacement,
			}
		}
	case optypes.SubjectNote:
		return event.ContextSample{Kind: event.ContextItemNote, Operation: verb, Text: subject.Text}
	}
	return event.ContextSample{}
}

// attributed is the actor a set of operations is attributed to: a kind, a name
// and a session. Operations that share one kind have it; a set of mixed kinds
// that holds an agent's operations is an agent's, so a reviewer sees an agent
// touched it. The name is the one all operations of that kind record, for an
// agent or a tool. A person gets no name here: the member who made the change
// is shown under the name of their account. The session is the one present,
// when there is exactly one.
func attributed(actors []optypes.Actor) (event.ContextActorKind, string, string) {
	kind := event.ContextActorPerson
	names := map[event.ContextActorKind][]string{}
	var sessions []string
	for i, a := range actors {
		k := cmp.Or(event.ContextActorKind(a.Kind), event.ContextActorPerson)
		if i == 0 || k == event.ContextActorAgent {
			kind = k
		}
		if !slices.Contains(names[k], a.Name) {
			names[k] = append(names[k], a.Name)
		}
		if a.Session != "" && !slices.Contains(sessions, a.Session) {
			sessions = append(sessions, a.Session)
		}
	}
	name, session := "", ""
	if kind != event.ContextActorPerson && len(names[kind]) == 1 {
		name = names[kind][0]
	}
	if len(sessions) == 1 {
		session = sessions[0]
	}
	return kind, name, session
}
