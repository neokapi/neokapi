package screentypes

import (
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/profile"
)

// ContextActorDTO is who performed an operation.
type ContextActorDTO struct {
	// Kind is "person", "agent" or "tool".
	Kind string `json:"kind"`
	// Name is the person's handle, the agent's client name, or the tool's
	// name. A person working alone has none.
	Name string `json:"name,omitempty"`
	// Session groups one agent run's operations.
	Session string `json:"session,omitempty"`
	// Host is the machine or client the agent ran under, when the actor's name
	// carries one as "<client>@<host>".
	Host string `json:"host,omitempty"`
	// AgentHost is the agent host whose shell a person declared themselves
	// in, such as "claude-code" (contextop.Record.Said).
	AgentHost string `json:"agent_host,omitempty"`
}

// ContextEvidenceDTO is where a subject was seen.
type ContextEvidenceDTO struct {
	Path  string `json:"path,omitempty"`
	Unit  string `json:"unit,omitempty"`
	Quote string `json:"quote,omitempty"`
}

// DigestItem is one rule, suggestion or fact as the digest shows it.
type DigestItem struct {
	// ID names the operation every action on the item passes back, and Short
	// is the form a person types.
	ID    string `json:"id"`
	Short string `json:"short"`
	// Status is the operation's folded status.
	Status optypes.Status `json:"status"`
	// Theme is which suggestion theme the item belongs to.
	Theme string `json:"theme"`
	// Sentence is the rule as a sentence: "Write Quickcast, not Quick cast or
	// QuickCast."
	Sentence string `json:"sentence"`
	// Subject is the rule itself, for a surface that renders its parts.
	Subject optypes.Subject `json:"subject"`
	// Also is the other forms of the rule's words that a person is asked about
	// with a suggestion, for a digest that reads them
	// (host.ContextDigestRequest.WithForms).
	Also []profile.FormOffer `json:"also,omitempty"`
	// Quote is the evidence the item was seen in, with the file it links to.
	Quote *optypes.Evidence `json:"quote,omitempty"`
	// Collection is the collection the evidence sits in, empty when the
	// project declares none or the recipe is not on this machine.
	Collection string `json:"collection,omitempty"`
	// Standing is the evidence as plain counts: "seen in 3 sessions · 14 of
	// 15 uses in docs/ · merged in #412".
	Standing string `json:"standing,omitempty"`
	// Usage is the project's own words back to it, from the latest usage
	// count, for a rule a check has counted.
	Usage *DigestUsage `json:"usage,omitempty"`
	// RecordedBy is who recorded it.
	RecordedBy optypes.Actor `json:"recorded_by"`
	// At is when it was recorded.
	At time.Time `json:"at"`
	// Others are the later records in which the same author suggested it
	// again, oldest first, and LastAt when they last did. One answer settles
	// all of them.
	Others []string  `json:"others,omitempty"`
	LastAt time.Time `json:"last_at,omitzero"`
	// Voice is what accepting it does to a voice, for a suggested edit of one.
	Voice *VoiceQuestionDTO `json:"voice,omitempty"`
	// New reports an item recorded (or, for an established rule, established)
	// after the marker.
	New bool `json:"new"`
	// Scope is how far the rule answers, as the log prints it.
	Scope string `json:"scope"`
	// Keepable reports a suggestion a person can keep as it stands. A
	// contested suggestion with a rival waits until the rival is dropped.
	Keepable bool `json:"keepable"`
	// Droppable reports a suggestion or a rule a person can set aside. A rule
	// in force is taken back out of the stores as it is dropped.
	Droppable bool `json:"droppable"`
	// Widenable reports a rule in force a person can apply more widely.
	Widenable bool `json:"widenable"`
	// WidenTo are the widenings open to a widenable rule: "workspace", and
	// each axis of its point (ContextWidenOptions).
	WidenTo []string `json:"widen_to,omitempty"`
	// EstablishedAt and How say, for an established rule, when it came into
	// force and on what: "merged in #412", "your correction in billing.md",
	// "kept by you".
	EstablishedAt time.Time `json:"established_at,omitzero"`
	How           []string  `json:"how,omitempty"`
}

// Established reports an item that is a rule in force.
func (it DigestItem) Established() bool { return !it.EstablishedAt.IsZero() }

// VoiceQuestionDTO is what accepting a suggested edit of a voice does now.
type VoiceQuestionDTO struct {
	// Name is the voice's name, empty for a voice nothing names.
	Name string `json:"name,omitempty"`
	// Creates and Removes report an edit that adds the voice or takes it
	// away, and Missing one of a voice the project does not hold.
	Creates bool `json:"creates,omitempty"`
	Removes bool `json:"removes,omitempty"`
	Missing bool `json:"missing,omitempty"`
	// Changes are the fields accepting it changes, each value whole, as the
	// voice reads now and as it then does. Of a change that cannot be accepted
	// they can be fewer and shorter, and Omitted counts the ones left out.
	Changes []VoiceChangeDTO `json:"changes"`
	Omitted int              `json:"omitted,omitempty"`
	// Refused says why the change cannot be accepted, and is empty for one
	// that can.
	Refused string `json:"refused,omitempty"`
	// Revision names what the question says. Accepting the change sends it
	// back, and is refused when the question says something else by then.
	Revision string `json:"revision"`
}

// VoiceChangeDTO is one field of a voice before and after. From is empty for
// a field the change adds, and To for one it removes.
type VoiceChangeDTO struct {
	// Field is the field's path in the voice's document: "tone.formality".
	Field string `json:"field"`
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
}

// DigestUsage is how often the project's content writes a rule's forms.
type DigestUsage struct {
	// Preferred is the form the rule says to write, and PreferredCount its
	// uses.
	Preferred      string `json:"preferred"`
	PreferredCount int    `json:"preferred_count"`
	// Rejected are the forms the rule avoids, and RejectedCount their uses
	// together.
	Rejected      []string `json:"rejected"`
	RejectedCount int      `json:"rejected_count"`
	// Within is the part of the project counted, as a path prefix; empty for
	// the whole project.
	Within string `json:"within,omitempty"`
	// Line says it in a sentence: `docs/ uses "studio" 41 times and
	// "business" twice`.
	Line string `json:"line"`
}

// DigestConflict is a disagreement a person settles: two or more rules saying
// different things about one word, or one rule the evidence turned against.
type DigestConflict struct {
	// Sides are the rules that disagree. Choosing one keeps it and drops the
	// others.
	Sides []DigestItem `json:"sides"`
	// ByEvidence reports a rule contested by evidence alone, with no rival
	// rule: keeping it again is the choice, and so is dropping it.
	ByEvidence bool `json:"by_evidence"`
	// Reason says what the disagreement is, in a sentence.
	Reason string `json:"reason"`
}
