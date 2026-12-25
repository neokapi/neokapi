// Package contextop records how a project's context came to be.
//
// The context grows out of ordinary work. Someone records a fact or the form
// the project uses for a word, a person keeps it, and checks enforce it. Every
// step is an operation: who did it, what it was about, where the evidence was
// seen, what governed, and what became of it.
//
// # Append only
//
// Operations go into the workspace's operation log (core/workspace) and are
// never edited. Keeping a suggestion writes a `keep` operation naming it,
// dropping writes a `drop` and withdrawing writes a `withdraw`. A `reset`
// sets aside everything after one operation, which stays in the log.
// [Ledger.Records] reports the status each operation ended up with.
//
// # Suggestions report, established rules bind
//
// Everything recorded about a project is a suggestion, and checks report it
// from the moment it is recorded. [Resolve] and [Resolution.RuleSets] project
// the suggestions at a point into advisory rule sets, so a suggestion shows up
// in a check and never fails one. A person keeping it establishes it, and
// keeping writes the rule into the terms store or the content memory. What a
// person imports or edits directly is established from the start.
//
// # Contested
//
// Two suggestions about one word that name different forms are contested:
// checks report both, and neither can be kept until a person chooses. A
// suggestion that contradicts an established rule is contested and the rule
// stays in force. A person's correction that reverses an established rule
// makes the rule report instead of fail.
//
// # Scope
//
// What is learned is scoped to the point where its evidence was seen. Keeping
// is the moment a person may widen a rule to a broader point or the whole
// workspace. [Resolve] puts workspace-wide rules beneath project ones, so the
// most specific rule about a term wins.
package contextop

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
)

// OpKindPrefix marks the operations this package writes into the workspace log.
// The workspace owns the vocabulary of its own kinds (workspace.OpRegisterProject
// and its neighbours); every kind under this prefix belongs here.
const OpKindPrefix = "context."

// Kind says what an operation did.
type Kind string

const (
	// KindObserve records something somebody found in the files: a fact in prose, or the
	// form the project uses for a word with the forms it avoids, which is a
	// term rule. Checks report it from the moment it is recorded.
	KindObserve Kind = "observe"
	// KindCorrect records that someone changed wording from one form to another
	// at a location. It carries both wordings, and it may carry the term rule
	// drawn from them.
	KindCorrect Kind = "correct"
	// KindImport records one context file a person read into the project's
	// stores. What a person imports is established from the start.
	KindImport Kind = "import"
	// KindEdit records a rule or a store a person wrote directly, with `kapi
	// apply` or an editor. It is established from the start.
	KindEdit Kind = "edit"
	// KindKeep establishes an earlier suggestion, optionally with edits to the
	// rule. Only a person keeps.
	KindKeep Kind = "keep"
	// KindDrop is a person setting a suggestion aside. It stops answering.
	KindDrop Kind = "drop"
	// KindWithdraw is the author of a suggestion taking it back, in the session
	// that recorded it. It stops answering.
	KindWithdraw Kind = "withdraw"
	// KindReset rewinds a project's context to how it stood before one
	// operation (Record.Before). Every context operation from that point up to
	// the reset is set aside (workspace.SetAside): it stays in the log and
	// nothing applies it. A later reset before this one sets it aside in turn,
	// which is how a reset is taken back.
	KindReset Kind = "reset"
	// KindWiden moves an established rule to a broader point, or to the whole
	// workspace.
	KindWiden Kind = "widen"
	// KindSignal records evidence about a suggestion that no person recorded
	// by hand: the change that reached the default branch, or how often the
	// project's content writes the preferred and the rejected forms. It names
	// the suggestion it bears on and carries a [Signal].
	KindSignal Kind = "signal"
	// KindEstablish records that settling established a suggestion, naming
	// the operations the establishment rested on (Record.Because). Its id is
	// derived from that evidence, so two machines settling the same thing
	// record one operation. It is applied like a keep.
	KindEstablish Kind = "establish"
	// KindCheck records one run of a project's checks on an assistant's
	// behalf: the Claude Code Stop hook running `kapi check --ship` as a turn
	// ends. It carries a [CheckRun] and no subject, names no other operation,
	// and changes nothing the context holds. Its id is derived from the
	// session and the transcript state the hook ran at (CheckRun.Turn), so
	// the hook running twice for one Stop records one operation.
	KindCheck Kind = "check"
	// KindAttest records that a person read one item at one revision and
	// keeps it (an [Attestation]). It changes nothing in force. It names the
	// operation it attests as its target when the item is an operation of
	// this log; a concept or a voice rule lives in another store and is named
	// by the attestation alone.
	KindAttest Kind = "attest"
)

// Kinds is every operation kind, in the order a reader meets them.
var Kinds = []Kind{KindObserve, KindCorrect, KindImport, KindEdit, KindKeep, KindDrop, KindWithdraw, KindReset, KindWiden, KindSignal, KindEstablish, KindCheck, KindAttest}

// Valid reports whether k is one of the declared kinds.
func (k Kind) Valid() bool { return slices.Contains(Kinds, k) }

// Bears reports whether an operation of this kind carries a subject of its own.
// The kinds that do are what a status is folded onto; the rest act on them.
func (k Kind) Bears() bool {
	return k == KindObserve || k == KindCorrect || k == KindImport || k == KindEdit
}

// Correction is the wording someone changed, carried by a correct operation.
type Correction struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Basis is the governance in force when the operation was recorded. A rule
// suggested under one voice profile and kept under another is a rule that
// deserves a second look, and the basis is what makes that visible.
type Basis struct {
	// Profile and Channel are the point the project resolved.
	Profile string `json:"profile,omitempty"`
	Channel string `json:"channel,omitempty"`
	// ProfileID and ProfileVersion identify the voice profile that governed.
	ProfileID      string `json:"profile_id,omitempty"`
	ProfileVersion string `json:"profile_version,omitempty"`
	// Fingerprint is the governing context fingerprint
	// (profile.GovernanceContext), so a staleness gate can tell whether the
	// basis still holds.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// Level says how far a subject's answer reaches.
type Level string

const (
	// LevelProject keeps a rule in the project whose evidence produced it. It
	// is where everything starts.
	LevelProject Level = "project"
	// LevelWorkspace puts a rule in every project of the workspace. Only a
	// person widens to it.
	LevelWorkspace Level = "workspace"
)

// Scope is where a subject answers: how far it reaches, and the coordinates of
// the point its evidence was seen at.
//
// Widening to a broader point drops the axes the rule should stop being
// specific about, so a rule seen in one product's reference pages can be
// widened to the brand by dropping product and mode. Widening to the project
// drops the profile the evidence was seen under, and widening to the workspace
// drops the project too.
type Scope struct {
	Level Level `json:"level,omitempty"`
	// Coordinates are the axes of the point (project.CoordinatesAt), omitted
	// where the rule answers regardless of them.
	Coordinates map[string]string `json:"coordinates,omitempty"`
	// AllProfiles says a project-level rule holds under every profile of the
	// project, rather than under the profile its evidence was seen under
	// (Basis.Profile). A person sets it by widening the rule to the project.
	AllProfiles bool `json:"all_profiles,omitempty"`
	// ValidFrom and ValidTo bound the subject's lifetime: it answers from
	// ValidFrom (inclusive) until ValidTo (exclusive), the half-open window
	// profiles, terms and graph edges carry (graph.Validity). Nil is unbounded.
	ValidFrom *time.Time `json:"valid_from,omitempty"`
	ValidTo   *time.Time `json:"valid_to,omitempty"`
}

// Covers reports whether a subject at this scope answers at the point given,
// comparing every axis by equality. A coordinate the scope names must match;
// an axis the scope leaves out is one the rule does not care about.
func (s Scope) Covers(point map[string]string) bool { return s.CoversIn(axis.Space{}, point) }

// CoversIn reports whether a subject at this scope answers at the point given,
// reading each axis the way the project's axis space types it: the point's
// value must sit within the scope's (axis.Space.Contains). A rule scoped to a
// market of nordics answers at no, and one scoped to an age of 13-17 answers
// at 14-16. An axis the space does not type compares by equality, as Covers
// does.
func (s Scope) CoversIn(space axis.Space, point map[string]string) bool {
	for name, want := range s.Coordinates {
		got := point[name]
		if got == want {
			continue
		}
		if got == "" || !space.Contains(name, want, got) {
			return false
		}
	}
	return true
}

// InForce reports whether the scope's lifetime window holds at an instant. The
// zero instant is the as-declared view, where every window holds.
func (s Scope) InForce(at time.Time) bool {
	if at.IsZero() {
		return true
	}
	if s.ValidFrom != nil && at.Before(*s.ValidFrom) {
		return false
	}
	if s.ValidTo != nil && !at.Before(*s.ValidTo) {
		return false
	}
	return true
}

// Windowed reports whether the scope bounds its lifetime at all.
func (s Scope) Windowed() bool { return s.ValidFrom != nil || s.ValidTo != nil }

// Describe renders a scope for a log line.
func (s Scope) Describe() string {
	level := s.Level
	if level == "" {
		level = LevelProject
	}
	if s.AllProfiles && level == LevelProject {
		level += " (every profile)"
	}
	out := string(level)
	if len(s.Coordinates) > 0 {
		axes := make([]string, 0, len(s.Coordinates))
		for name, value := range s.Coordinates {
			axes = append(axes, name+"="+value)
		}
		sortStrings(axes)
		out += " " + strings.Join(axes, ",")
	}
	if s.ValidFrom != nil {
		out += " from " + describeInstant(*s.ValidFrom)
	}
	if s.ValidTo != nil {
		out += " until " + describeInstant(*s.ValidTo)
	}
	return out
}

// describeInstant renders a window bound as a person wrote it: a bare date for
// midnight UTC, an RFC3339 instant otherwise.
func describeInstant(t time.Time) string {
	t = t.UTC()
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0 {
		return t.Format(time.DateOnly)
	}
	return t.Format(time.RFC3339)
}

// Record is one operation as the log holds it.
type Record struct {
	// ID names the operation in every log that holds it (workspace.NewOpID):
	// time-ordered, so a merged log folds in one order on every machine.
	ID string `json:"id"`
	// Short is the id as a log line shows it and a person types it: its first
	// characters (workspace.ShortOpID). Every verb that takes an id resolves
	// an unambiguous prefix, so the short form is enough.
	Short string `json:"short,omitempty"`
	// Seq is the operation's position in the folded log, for ordering inside
	// one reading. It is not stored and not stable across readings.
	Seq int64 `json:"-"`
	// Project is the project whose work produced the operation. A widened rule
	// keeps it, because provenance survives widening.
	Project workspace.ProjectKey `json:"project,omitempty"`
	// Actor is who did it.
	Actor optypes.Actor `json:"actor"`
	// RecordedBy is who recorded the operation, when that is not who
	// decided it: a hosted venue that reinstates a suggestion because a
	// member who may make it pushed it again shows that member as Actor,
	// and the first pusher here. It is set when the log is read, never
	// stored.
	RecordedBy *optypes.Actor `json:"recorded_by,omitempty"`
	// Kind is what was done.
	Kind Kind `json:"kind"`
	// Subject is what it was about, empty for an operation that acts on another.
	Subject optypes.Subject `json:"subject,omitzero"`
	// Correction is the wording a correct operation changed.
	Correction *Correction `json:"correction,omitempty"`
	// Evidence is where the subject was seen.
	Evidence []optypes.Evidence `json:"evidence,omitempty"`
	// Basis is what governed when it was recorded.
	Basis Basis `json:"basis,omitzero"`
	// Scope is how far the subject answers.
	Scope Scope `json:"scope,omitzero"`
	// Target is the operation this one acts on, empty for a subject-bearing
	// operation.
	Target string `json:"target,omitempty"`
	// Before is the first operation a reset sets aside.
	Before string `json:"before,omitempty"`
	// Note is whatever the actor said about the operation.
	Note string `json:"note,omitempty"`
	// At is Go's clock at the moment the log accepted it, in UTC.
	At time.Time `json:"at"`
	// Status is what became of the operation, folded from the operations that
	// name it. An operation that acts on another carries StatusEstablished
	// unless a reset set it aside.
	Status optypes.Status `json:"status"`
	// ContestedBy names the operations on the other side of a disagreement,
	// for a record at StatusContested.
	ContestedBy []string `json:"contested_by,omitempty"`
	// Established reports that the subject is established: a person kept it,
	// imported it or wrote it, or settling established it on evidence that
	// includes a person's signal. It stays true while a correction contests
	// the rule, which is what tells a contested rule from a contested
	// suggestion.
	Established bool `json:"established,omitempty"`
	// Demoted reports that a hosted venue's review gate refused the
	// operation (workspace.OpGateVerdict): its recorded actor may not make
	// it there. It is folded, not stored. A demoted operation that carries a
	// subject is a suggestion, and one that acts on another applies nothing.
	Demoted bool `json:"demoted,omitempty"`
	// Signal is the evidence a signal operation carries.
	Signal *Signal `json:"signal,omitempty"`
	// Because names the operations an establish operation rested on. On a
	// drop it names the suggestion a person answered, for one that said the
	// same thing again and is settled by that answer.
	Because []string `json:"because,omitempty"`
	// Check is what a check operation found.
	Check *CheckRun `json:"check,omitempty"`
	// Voice is what a whole-profile write did, for the edit operation that
	// records one.
	Voice *VoiceEdit `json:"voice,omitempty"`
	// Import is the context file an import operation read: what kind of
	// source it was, its path and how many items it carried.
	Import *ImportSource `json:"import,omitempty"`
	// Standing counts the evidence for and against a suggestion, folded from
	// the log. It is set on a term rule that settling considers.
	Standing *Standing `json:"standing,omitempty"`
	// Attest is what an attest operation carries.
	Attest *Attestation `json:"attest,omitempty"`
	// Revision names the subject as it reads now: the id of the operation
	// that last changed its rule or its scope, which is the operation itself
	// until a keep edits it or a widening moves it. It is folded, not stored,
	// and an attestation names it.
	Revision string `json:"revision,omitempty"`

	// pending names the person signals a suggestion would be established on,
	// when the log supports establishing it and no establish operation has
	// recorded that yet. Ledger.Settle records it.
	pending []string
	// decidedBy names the operations that kept, dropped or withdrew the
	// suggestion, in the order the fold applied them (Rehearsal.Replies).
	decidedBy []string
	// space types the axes of the record's project, as the reading ledger
	// knows them (Ledger.WithAxes), so the fold compares a region with a
	// country inside it. The zero Space compares values exactly.
	space axis.Space
}

// Rule is the term rule this operation states, with the scope it answers at,
// and whether it states one.
func (r Record) Rule() (profile.TermRule, bool) { return r.Subject.Rule() }

// CheckedRule returns the rule the operation holds texts to from the log, and
// whether it holds them to one (optypes.Subject.CheckedRule).
func (r Record) CheckedRule() (profile.TermRule, bool) { return r.Subject.CheckedRule() }

// payload is the part of a Record that is written into the workspace log. The
// id, the sequence, the project, the timestamp and the folded status are the
// log's own and are not repeated here.
type payload struct {
	Actor      optypes.Actor      `json:"actor"`
	Subject    optypes.Subject    `json:"subject,omitzero"`
	Correction *Correction        `json:"correction,omitempty"`
	Evidence   []optypes.Evidence `json:"evidence,omitempty"`
	Basis      Basis              `json:"basis,omitzero"`
	Scope      Scope              `json:"scope,omitzero"`
	Target     string             `json:"target,omitempty"`
	Before     string             `json:"before,omitempty"`
	Note       string             `json:"note,omitempty"`
	Signal     *Signal            `json:"signal,omitempty"`
	Because    []string           `json:"because,omitempty"`
	Check      *CheckRun          `json:"check,omitempty"`
	Voice      *VoiceEdit         `json:"voice,omitempty"`
	Import     *ImportSource      `json:"import,omitempty"`
	Attest     *Attestation       `json:"attest,omitempty"`
	// RecordedBy is set only by a venue's reader (see Record.RecordedBy);
	// encode never writes it.
	RecordedBy *optypes.Actor `json:"recorded_by,omitempty"`
}

// encode renders a record as the workspace operation that carries it.
func encode(r Record) (workspace.Op, error) {
	body, err := json.Marshal(payload{
		Actor:      r.Actor,
		Subject:    r.Subject,
		Correction: r.Correction,
		Evidence:   r.Evidence,
		Basis:      r.Basis,
		Scope:      r.Scope,
		Target:     r.Target,
		Before:     r.Before,
		Note:       r.Note,
		Signal:     r.Signal,
		Because:    r.Because,
		Check:      r.Check,
		Voice:      r.Voice,
		Import:     r.Import,
		Attest:     r.Attest,
	})
	if err != nil {
		return workspace.Op{}, fmt.Errorf("contextop: encode %s operation: %w", r.Kind, err)
	}
	return workspace.Op{
		Address: address(r),
		Project: r.Project,
		Kind:    OpKindPrefix + string(r.Kind),
		Payload: body,
		At:      r.At,
	}, nil
}

// decode reads a workspace operation back as a record. ok is false for an
// operation this package did not write.
func decode(op workspace.Op) (Record, bool, error) {
	kind, found := strings.CutPrefix(op.Kind, OpKindPrefix)
	if !found {
		return Record{}, false, nil
	}
	var body payload
	if len(op.Payload) > 0 {
		if err := json.Unmarshal(op.Payload, &body); err != nil {
			return Record{}, false, fmt.Errorf("contextop: read operation %s: %w", op.ID, err)
		}
	}
	if body.Import == nil {
		body.Import = arrivalOf(Kind(kind), recorder(body.Actor, body.RecordedBy), body.Subject)
	}
	return Record{
		ID:         op.ID,
		Short:      workspace.ShortOpID(op.ID),
		Project:    op.Project,
		Actor:      body.Actor,
		Kind:       Kind(kind),
		Subject:    body.Subject,
		Correction: body.Correction,
		Evidence:   body.Evidence,
		Basis:      body.Basis,
		Scope:      body.Scope,
		Target:     body.Target,
		Before:     body.Before,
		Note:       body.Note,
		Signal:     body.Signal,
		Because:    body.Because,
		Check:      body.Check,
		Voice:      body.Voice,
		Import:     body.Import,
		Attest:     body.Attest,
		RecordedBy: body.RecordedBy,
		At:         op.At.UTC(),
	}, true, nil
}

// ShortID renders an operation id the way a log line shows it.
func ShortID(id string) string { return workspace.ShortOpID(id) }

// ShortIDs renders operation ids the way a log line shows them.
func ShortIDs(ids []string) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = workspace.ShortOpID(id)
	}
	return out
}

// sortStrings sorts in place without pulling the sort package into a hot path
// that only ever orders a handful of axis names.
func sortStrings(in []string) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j] < in[j-1]; j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}

// Said is the operation's note as the person typed it, and the agent host
// they recorded it from. A record a released client wrote carries the host
// inside its note, and is read the same way (change.SplitNote).
func (r Record) Said() (note, host string) {
	if r.Actor.AgentHost != "" {
		return r.Note, r.Actor.AgentHost
	}
	return change.SplitNote(r.Note)
}
