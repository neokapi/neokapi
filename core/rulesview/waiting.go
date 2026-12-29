package rulesview

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/workspace"
)

// What waits for a person.
//
// The log keeps every suggestion as it was recorded. A person is asked about
// fewer: the same thing said twice by the same author is one question, and a
// suggestion that would change nothing is none, such as a rule that is in force
// already or an edit of a voice that reads that way. Waiting says which, once,
// for every surface that lists, counts or answers suggestions.

// Waiting is the suggestions of one project a person is asked about.
type Waiting struct {
	// asked are the suggestions, by the id of every record that makes them.
	asked map[string]*Suggestion
	// quiet are the suggestions with nothing left to decide.
	quiet map[string]bool
}

// Suggestion is one thing somebody suggested, however often they said it.
type Suggestion struct {
	// ID is the first record that says it, which names the suggestion however
	// often it is said again, and Others the later ones, oldest first. One
	// answer settles all of them.
	ID     string
	Others []string
	// LastAt is when it was last said.
	LastAt time.Time
	// Voice is what accepting it does to a voice, for an edit of one.
	Voice *VoiceQuestion
}

// Times is how often it was said.
func (s *Suggestion) Times() int { return 1 + len(s.Others) }

// Answers reports whether the suggestion is the one a record belongs to.
func (s *Suggestion) Answers(id string) bool {
	return id != "" && (s.ID == id || slices.Contains(s.Others, id))
}

// WaitingIn reads which suggestions of a project a person is asked about.
// records are the folded log, newest first as contextop.Ledger.Records returns
// it, and voices the profiles suggested voice edits are read against.
func WaitingIn(records []contextop.Record, project workspace.ProjectKey, voices Voices) Waiting {
	out := Waiting{asked: map[string]*Suggestion{}, quiet: map[string]bool{}}
	said := map[string]*Suggestion{}
	inForce := map[string]bool{}
	for _, r := range records {
		if r.Project == project && r.Kind.Bears() && r.Established && r.Status.Answers() && !r.Provenance() && !r.VoiceWrite() {
			inForce[statedKey(r)] = true
			// A rule in force can have a word and its plural as two words, and a
			// suggestion of it has the plural as a form (AsAsked).
			if r.Subject.Kind == optypes.SubjectTerm && r.Subject.Term != nil {
				if rule, ok := r.Subject.Term.WithListedForms(); ok {
					r.Subject.Term = &rule
					inForce[statedKey(r)] = true
				}
			}
		}
	}
	for _, r := range records {
		if !waits(r, project) {
			continue
		}
		if !r.VoiceWrite() && inForce[statedKey(r)] {
			out.quiet[r.ID] = true
			continue
		}
		var voice *VoiceQuestion
		if r.VoiceWrite() {
			q, ok := voices.question(r, records)
			if !ok {
				out.quiet[r.ID] = true
				continue
			}
			voice = &q
		}
		key := saidKey(r)
		s := said[key]
		if s == nil {
			s = &Suggestion{ID: r.ID, LastAt: r.At, Voice: voice}
			said[key] = s
		} else {
			// Records are newest first, so this one was said before.
			s.Others = append([]string{s.ID}, s.Others...)
			s.ID = r.ID
			if voice != nil {
				s.Voice.Writes = append(s.Voice.Writes, voice.Writes...)
			}
		}
		out.asked[r.ID] = s
	}
	for _, s := range said {
		if s.Voice != nil {
			s.Voice.revise(append([]string{s.ID}, s.Others...))
		}
	}
	return out
}

// waits reports a record that suggests something nobody has decided.
func waits(r contextop.Record, project workspace.ProjectKey) bool {
	return r.Project == project && r.Kind.Bears() && !r.Provenance() && !r.Established &&
		r.Status.Advisory() && r.Subject.Kind != optypes.SubjectNone
}

// Of is the suggestion a record makes, nil for a record that waits for nobody.
func (w Waiting) Of(id string) *Suggestion { return w.asked[id] }

// ID is the id the suggestion a record makes is asked under, and id itself
// for a record that makes none.
func (w Waiting) ID(id string) string {
	if s := w.asked[id]; s != nil {
		return s.ID
	}
	return id
}

// Hides reports a record no surface asks about on its own: a suggestion said
// before, or one with nothing left to decide.
func (w Waiting) Hides(id string) bool {
	s := w.asked[id]
	return w.quiet[id] || (s != nil && s.ID != id)
}

// Others are the records that say the same as a suggestion's first, which an
// answer to it settles too.
func (w Waiting) Others(id string) []string {
	if s := w.asked[id]; s != nil {
		return s.Others
	}
	return nil
}

// IDs are the ids of every record of the suggestion a record makes, the first
// one first, and id alone for a record that makes none.
func (w Waiting) IDs(id string) []string {
	if s := w.asked[id]; s != nil {
		return append([]string{s.ID}, s.Others...)
	}
	return []string{id}
}

// Count is how many suggestions wait.
func (w Waiting) Count() int {
	n := 0
	for id, s := range w.asked {
		if id == s.ID {
			n++
		}
	}
	return n
}

// saidKey is equal for records in which the same author suggests the same
// thing for the same place. The agent session is left out: an agent that
// starts again says what it said before.
func saidKey(r contextop.Record) string {
	actor := r.Actor.Kind
	if actor == "" {
		actor = optypes.ActorPerson
	}
	return partjoin.NUL(statedKey(r), string(actor), r.Actor.Name)
}

// statedKey is equal for records that state the same thing for the same place,
// whoever says it.
func statedKey(r contextop.Record) string {
	what := subjectKey(r.Subject)
	if r.Voice != nil {
		what = partjoin.NUL("voice", r.Voice.Profile, foundKey(r.Voice), r.Voice.Wrote)
	}
	scope, _ := json.Marshal(r.Scope)
	return partjoin.NUL(what, string(scope))
}

// foundKey is equal for edits made from the same voice, whatever version the
// store gave it: two edits that leave the same voice change different things
// when they were made from different ones.
func foundKey(edit *contextop.VoiceEdit) string {
	if base, ok := previousOf(edit); ok && base != nil {
		if found, err := contextop.VoiceFingerprint(base); err == nil {
			return found
		}
	}
	return edit.Previous
}

// subjectKey is equal for subjects that state the same thing. What the
// observer said beside a term rule is not part of the rule, and the wordings
// it avoids have no order. The forms a person accepted with a rule are left
// out: a suggestion of the rule without them says nothing new.
func subjectKey(s optypes.Subject) string {
	if rule, ok := s.Rule(); ok {
		avoided := append([]string{rule.Term}, rule.Forms...)
		slices.Sort(avoided)
		rule.Term, rule.Note, rule.Forms = "", "", slices.Compact(avoided)
		rule.WordForms, rule.Exact = nil, false
		s.Term, s.Text = &rule, ""
	}
	s.Text = strings.TrimSpace(s.Text)
	data, _ := json.Marshal(s)
	return string(data)
}
