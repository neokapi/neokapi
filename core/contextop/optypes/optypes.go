// Package optypes holds the context-operation types that cross the wire: who
// acted, what an operation was about, where it was seen and what became of
// it. It imports no store, so a client that only decodes them links no
// SQLite. The operations themselves are in core/contextop.
package optypes

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
)

// ActorKind says what sort of actor performed an operation. It is what the
// policy reads, so the rights an actor class has are decided in one place.
type ActorKind string

const (
	// ActorPerson is a human working in the project.
	ActorPerson ActorKind = "person"
	// ActorAgent is a coding agent acting under a session of its own.
	ActorAgent ActorKind = "agent"
	// ActorTool is an automated pass with no session: a convergence run, an
	// importer.
	ActorTool ActorKind = "tool"
)

// Actor is who performed an operation.
type Actor struct {
	// Kind is the class of actor, which decides what it may do.
	Kind ActorKind `json:"kind"`
	// Name identifies the actor within its kind: a person's name or handle, an
	// agent's client name, a tool's name. It may be empty for a person working
	// alone.
	Name string `json:"name,omitempty"`
	// Session groups the operations one agent run recorded, so a whole session
	// can be reviewed together, or the context reset to before it. Empty for a
	// person and for a tool.
	Session string `json:"session,omitempty"`
	// OnBehalfOf names the member an agent or a tool ran for, when the server
	// that records the operation knows it: the member who issued the token a
	// tool pushed with. Empty for a person.
	OnBehalfOf string `json:"on_behalf_of,omitempty"`
	// AgentHost is the agent host whose shell a person declared themselves in
	// (KAPI_ACTOR=person), such as "claude-code". Empty for anyone else. It
	// is recorded here and never inside the operation's note.
	AgentHost string `json:"agent_host,omitempty"`
}

// String renders an actor for a log line: "agent claude/abc123", "person asgeir",
// or the bare kind when it carries no name.
func (a Actor) String() string {
	out := string(a.Kind)
	if out == "" {
		out = string(ActorPerson)
	}
	if a.Name != "" {
		out += " " + a.Name
	}
	if a.Session != "" {
		out += "/" + a.Session
	}
	return out
}

// Status is what became of a subject-bearing operation. It is folded from the
// log rather than stored, because the log is never edited.
type Status string

const (
	// StatusSuggested is an operation nothing has acted on. Checks report its
	// rule and never fail on it.
	StatusSuggested Status = "suggested"
	// StatusEstablished is a rule a person kept, imported or wrote. It is in
	// force at the severity it carries.
	StatusEstablished Status = "established"
	// StatusContested is a rule that disagrees with another: two suggestions
	// naming different forms for one word, a suggestion that contradicts an
	// established rule, or an established rule a person's own correction
	// reversed. Checks report it and fail on none until a person chooses.
	// Record.ContestedBy names the other side.
	StatusContested Status = "contested"
	// StatusWithdrawn is a suggestion its author took back in the session that
	// recorded it. It stops answering.
	StatusWithdrawn Status = "withdrawn"
	// StatusDropped is a suggestion or a rule a person set aside. It stops
	// answering.
	StatusDropped Status = "dropped"
	// StatusReset is an operation a reset set aside. It stops answering, and a
	// later reset before that one brings it back.
	StatusReset Status = "reset"
)

// Statuses is every status a subject-bearing operation can hold.
var Statuses = []Status{StatusSuggested, StatusEstablished, StatusContested, StatusWithdrawn, StatusDropped, StatusReset}

// Valid reports whether s is one of the declared statuses.
func (s Status) Valid() bool { return slices.Contains(Statuses, s) }

// Answers reports whether a subject at this status still says anything: a
// suggestion and a contested rule are reported, an established rule binds, and the
// other three are silent.
func (s Status) Answers() bool {
	return s == StatusSuggested || s == StatusEstablished || s == StatusContested
}

// Advisory reports whether checks report a subject at this status without it
// binding.
func (s Status) Advisory() bool {
	return s == StatusSuggested || s == StatusContested
}

// SubjectKind names what an operation is about.
type SubjectKind string

const (
	// SubjectNone is an operation that acts on another rather than carrying a
	// subject of its own.
	SubjectNone SubjectKind = ""
	// SubjectTerm is a term rule: the form to avoid (and its other forms), what
	// to write instead, how hard it bites. A rule with a replacement and no
	// form to avoid states a word the project writes, and one with a form and
	// no replacement states a word it avoids.
	SubjectTerm SubjectKind = "term"
	// SubjectMemory is a source and target pair for the content memory.
	SubjectMemory SubjectKind = "memory"
	// SubjectNote is prose: a fact worth recording that states no rule.
	SubjectNote SubjectKind = "note"
)

// MemoryPair is a source and its translation, for the content memory.
type MemoryPair struct {
	Source       string `json:"source"`
	Target       string `json:"target"`
	SourceLocale string `json:"source_locale,omitempty"`
	TargetLocale string `json:"target_locale"`
}

// TermEntry is the standing and the language of a term entry of a change set,
// which its rule cannot hold. A suggestion carries both, so keeping it writes
// the entry that was suggested. A surface that offers to keep a suggestion
// with one prints its sentence (rulesview.Sentence), which says them.
type TermEntry struct {
	// Status is approved or admitted for a word the project accepts, and
	// deprecated for a word to avoid that is retired. Empty is preferred for a
	// word to write and forbidden for a word to avoid (Subject.TermStatus).
	Status model.TermStatus `json:"status,omitempty"`
	// Locale is the term's language when it is not the language the project is
	// written in.
	Locale model.LocaleID `json:"locale,omitempty"`
}

// Subject is what an operation is about. Kind says which of Term, Memory and
// Text states it.
type Subject struct {
	Kind SubjectKind       `json:"kind,omitempty"`
	Term *profile.TermRule `json:"term,omitempty"`
	// Entry is the standing and the language of a term rule, nil when they
	// are the usual ones.
	Entry  *TermEntry  `json:"entry,omitempty"`
	Memory *MemoryPair `json:"memory,omitempty"`
	// Text is the prose of a note, or what the observer said about a term rule
	// in their own words.
	Text string `json:"text,omitempty"`
}

// Rule returns the term rule this subject states, and whether it states one. A
// content-memory pair and a note answer with nothing.
func (s Subject) Rule() (profile.TermRule, bool) {
	if s.Kind == SubjectTerm && s.Term != nil {
		return *s.Term, true
	}
	return profile.TermRule{}, false
}

// TermStatus is the standing the terms store gives the subject's term: a word
// to avoid is forbidden or deprecated, and a word to write is preferred,
// approved or admitted. What the entry says decides within those, so an entry
// cannot turn a rule into its opposite.
func (s Subject) TermStatus() model.TermStatus {
	rule, _ := s.Rule()
	stands := []model.TermStatus{model.TermForbidden, model.TermDeprecated}
	if len(rule.AllForms()) == 0 {
		stands = []model.TermStatus{model.TermPreferred, model.TermApproved, model.TermAdmitted}
	}
	if s.Entry != nil && slices.Contains(stands, s.Entry.Status) {
		return s.Entry.Status
	}
	return stands[0]
}

// Language is the language of a term rule's words, empty for the language the
// project is written in.
func (s Subject) Language() model.LocaleID {
	if s.Entry == nil {
		return ""
	}
	return s.Entry.Locale
}

// CheckedRule returns the rule a check can hold a text to from the operation
// log, and whether the subject states one. A word to write avoids nothing, so
// no text breaks it. A rule in a language of its own answers from the terms
// store, which knows the language of a text.
func (s Subject) CheckedRule() (profile.TermRule, bool) {
	rule, ok := s.Rule()
	return rule, ok && len(rule.AllForms()) > 0 && s.Language() == ""
}

// Describe renders the subject as the one line a log prints for it.
func (s Subject) Describe() string {
	if s.Kind == SubjectNone {
		return ""
	}
	if phrase := s.Phrase(); phrase != "" {
		return string(s.Kind) + " " + phrase
	}
	return string(s.Kind)
}

// Phrase renders what the subject says without naming its kind, for a line
// that names the kind elsewhere: `"Quickcast", not "Quick cast"` for a term
// rule, `"Quickcast"` for a word to write, `not "Quick cast"` for a word to
// avoid, the quoted prose of a note. The standing and the language of a term
// follow when they are not the usual ones: `"logg på" (admitted, nb)`.
func (s Subject) Phrase() string {
	switch s.Kind {
	case SubjectTerm:
		rule, ok := s.Rule()
		if !ok {
			return ""
		}
		avoid := rule.AllForms()
		for i, form := range avoid {
			avoid[i] = strconv.Quote(form)
		}
		var phrase string
		switch {
		case len(avoid) == 0:
			phrase = strconv.Quote(rule.Replacement)
		case rule.Replacement == "":
			phrase = "not " + strings.Join(avoid, ", ")
		default:
			phrase = fmt.Sprintf("%q, not %s", rule.Replacement, strings.Join(avoid, ", "))
		}
		var beside []string
		if status := s.TermStatus(); status == model.TermAdmitted || status == model.TermDeprecated {
			beside = append(beside, string(status))
		}
		if language := s.Language(); language != "" {
			beside = append(beside, string(language))
		}
		if len(beside) > 0 {
			phrase += " (" + strings.Join(beside, ", ") + ")"
		}
		return phrase
	case SubjectMemory:
		if s.Memory == nil {
			return ""
		}
		return fmt.Sprintf("%q into %s", s.Memory.Source, s.Memory.TargetLocale)
	case SubjectNote:
		return strconv.Quote(s.Text)
	}
	return ""
}

// Evidence is where the subject was seen: a file in the project, a unit inside
// it, and the wording as it stood. A rule with no evidence behind it is a
// preference somebody typed; a rule with evidence can be argued with.
type Evidence struct {
	// Path is project-relative and slash-separated.
	Path string `json:"path,omitempty"`
	// Unit is the block or unit key inside the file.
	Unit string `json:"unit,omitempty"`
	// Quote is the text the subject was seen in.
	Quote string `json:"quote,omitempty"`
	// URL is a web page the subject was seen on.
	URL string `json:"url,omitempty"`
}
