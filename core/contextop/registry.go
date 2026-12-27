package contextop

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/workspace"
)

// The kind registry: every operation kind a project's log can hold, with what
// it does to what governs content, the permission it needs and how far its
// effect reaches. Every writer that admits an operation asks it (RuleOf), and
// a kind it does not list is refused. Kinds and needs live here, below the
// licence line, so kapi and the server read one table; each venue maps a Need
// to a permission of its own.

// Effect is what an operation of a kind does to what governs content.
type Effect string

const (
	// EffectNone changes nothing that governs content: what somebody did, a
	// run, evidence, or the project's working state.
	EffectNone Effect = "none"
	// EffectSuggestion records something that stands as a suggestion whoever
	// records it, until a person decides about it.
	EffectSuggestion Effect = "suggestion"
	// EffectGoverns establishes, changes or sets aside what governs content.
	// PersonDecides applies to it, and the author needs the kind's permission.
	EffectGoverns Effect = "governs"
)

// Need names the permission an operation needs in the framework's own words.
// A venue maps each to a permission of its own; the zero Need refuses.
type Need string

const (
	// NeedRefused is what no writer may record.
	NeedRefused Need = ""
	// NeedNothing is what any writer allowed to write to the log may record.
	NeedNothing Need = "nothing"
	// NeedTerms is the permission to manage the terms.
	NeedTerms Need = "terms"
	// NeedVoice is the permission to manage the voice.
	NeedVoice Need = "voice"
	// NeedMemory is the permission to manage the content memory.
	NeedMemory Need = "memory"
	// NeedProject is the permission to manage the project.
	NeedProject Need = "project"
	// NeedSubject is the need of what the operation is about (SubjectNeed),
	// read from its subject or from the operation it acts on. NeedOf resolves
	// it.
	NeedSubject Need = "subject"
	// NeedSetting is each setting name's need (SettingRuleOf). Reading the
	// names may need the operation's blob, so the caller resolves it.
	NeedSetting Need = "setting"
)

// Reach is how far an operation's effect lands.
type Reach string

const (
	// ReachProject lands in the project whose log holds the operation.
	ReachProject Reach = "project"
	// ReachShared lands in every project that holds the concept it writes.
	ReachShared Reach = "shared"
	// ReachWorkspace lands in every project of the workspace: a widening, or
	// a voice profile.
	ReachWorkspace Reach = "workspace"
)

// KindRule is one entry of the kind registry.
type KindRule struct {
	// Kind is the operation kind as the log stores it.
	Kind string
	// Effect is what the operation does to what governs content.
	Effect Effect
	// Need is the permission its author needs.
	Need Need
	// NoSubject is what an operation of a NeedSubject kind needs when its
	// subject reads as none: a reset, a correction that carries no rule, a
	// check run. Refused when unset.
	NoSubject Need
	// Targets reports a kind that acts on another operation. One that names
	// neither a target nor a subject is unreadable, and refused.
	Targets bool
	// Reach is how far its effect lands.
	Reach Reach
	// Suggests reports that a write its author may not make stands as a
	// suggestion, which the fold of its store applies. A governing kind
	// without it refuses such a write.
	Suggests bool
	// System reports a kind only the venue itself records. A writer that
	// pushes one is refused.
	System bool
	// Chained reports a kind whose operation names, as its base, the
	// operation of the kind that was the head when its author read it.
	// Admission appends one only over the head: the newest operation of the
	// kind the log holds that no verdict demotes (RefusedStale).
	Chained bool
}

// Operation kinds outside this package that the registry lists. They are
// spelled here because the packages that write them import this one; a test
// in each asserts the spelling matches.
const (
	opTerms      = "terms.write"
	opMemory     = "memory.write"
	opVoice      = "voice.write"
	opRules      = "rules.write"
	opSettings   = "settings.write"
	opGovernance = "governance.write"
	opSurface    = "surface.write"
	opDecision   = "decision.record"
	opAdopt      = "document.adopt"
	opEdit       = "content.edit"
	opCheckpoint = "checkpoint.write"
)

const opAttest = OpKindPrefix + string(KindAttest)

// registry holds every kind. A store write that governs nothing and is not a
// governed store (content memory, decisions, edits, checkpoints) is carried
// only in the push of somebody who may manage the terms, since a blob or a
// checkpoint can hold terms as well as anything else.
var registry = func() map[string]KindRule {
	rules := []KindRule{
		{Kind: OpKindPrefix + string(KindObserve), Effect: EffectSuggestion, Need: NeedNothing, Reach: ReachProject},
		{Kind: OpKindPrefix + string(KindCorrect), Effect: EffectSuggestion, Need: NeedSubject, NoSubject: NeedTerms, Reach: ReachProject},
		{Kind: OpKindPrefix + string(KindImport), Effect: EffectGoverns, Need: NeedSubject, Reach: ReachProject, Suggests: true},
		{Kind: OpKindPrefix + string(KindEdit), Effect: EffectGoverns, Need: NeedSubject, Reach: ReachProject, Suggests: true},
		{Kind: OpKindPrefix + string(KindKeep), Effect: EffectGoverns, Need: NeedSubject, NoSubject: NeedTerms, Targets: true, Reach: ReachProject, Suggests: true},
		{Kind: OpKindPrefix + string(KindDrop), Effect: EffectGoverns, Need: NeedSubject, NoSubject: NeedTerms, Targets: true, Reach: ReachProject, Suggests: true},
		{Kind: OpKindPrefix + string(KindWithdraw), Effect: EffectNone, Need: NeedSubject, NoSubject: NeedTerms, Targets: true, Reach: ReachProject},
		{Kind: OpKindPrefix + string(KindReset), Effect: EffectGoverns, Need: NeedSubject, NoSubject: NeedTerms, Reach: ReachProject, Suggests: true},
		{Kind: OpKindPrefix + string(KindWiden), Effect: EffectGoverns, Need: NeedSubject, NoSubject: NeedTerms, Targets: true, Reach: ReachWorkspace, Suggests: true},
		{Kind: OpKindPrefix + string(KindSignal), Effect: EffectNone, Need: NeedSubject, NoSubject: NeedTerms, Targets: true, Reach: ReachProject},
		// Settling follows from the log, so an establishment its writer may not
		// record is refused rather than kept as a suggestion of a suggestion.
		{Kind: OpKindPrefix + string(KindEstablish), Effect: EffectGoverns, Need: NeedSubject, NoSubject: NeedTerms, Targets: true, Reach: ReachProject},
		{Kind: OpKindPrefix + string(KindCheck), Effect: EffectNone, Need: NeedSubject, NoSubject: NeedTerms, Reach: ReachProject},
		{Kind: opAttest, Effect: EffectNone, Need: NeedSubject, NoSubject: NeedTerms, Reach: ReachProject},

		{Kind: opTerms, Effect: EffectGoverns, Need: NeedTerms, Reach: ReachShared, Suggests: true},
		{Kind: opVoice, Effect: EffectGoverns, Need: NeedVoice, Reach: ReachWorkspace, Suggests: true},
		{Kind: opRules, Effect: EffectGoverns, Need: NeedTerms, Reach: ReachWorkspace, Suggests: true},
		{Kind: opSettings, Effect: EffectGoverns, Need: NeedSetting, Reach: ReachProject, Suggests: true},
		{Kind: opGovernance, Effect: EffectGoverns, Need: NeedProject, Reach: ReachProject, Suggests: true, Chained: true},

		{Kind: opMemory, Effect: EffectNone, Need: NeedTerms, Reach: ReachProject},
		{Kind: opSurface, Effect: EffectNone, Need: NeedTerms, Reach: ReachProject},
		{Kind: opDecision, Effect: EffectNone, Need: NeedTerms, Reach: ReachProject},
		{Kind: opAdopt, Effect: EffectNone, Need: NeedTerms, Reach: ReachProject},
		{Kind: opEdit, Effect: EffectNone, Need: NeedTerms, Reach: ReachProject},
		{Kind: opCheckpoint, Effect: EffectNone, Need: NeedTerms, Reach: ReachProject},
		{Kind: workspace.OpRegisterProject, Effect: EffectNone, Need: NeedTerms, Reach: ReachProject},
		{Kind: workspace.OpForgetProject, Effect: EffectNone, Need: NeedTerms, Reach: ReachProject},

		{Kind: workspace.OpGateVerdict, Effect: EffectGoverns, Need: NeedRefused, Reach: ReachProject, System: true},
		// The venue opens a project's log with it when it creates the project.
		{Kind: workspace.OpCreateProject, Effect: EffectNone, Need: NeedRefused, Reach: ReachProject, System: true},
	}
	out := make(map[string]KindRule, len(rules))
	for _, r := range rules {
		if _, dup := out[r.Kind]; dup {
			panic("contextop: kind " + r.Kind + " is registered twice")
		}
		out[r.Kind] = r
	}
	return out
}()

// ErrUnknownKind is what RuleOf wraps for a kind the registry does not list.
var ErrUnknownKind = errors.New("the operation kind is not one the log can contain")

// RuleOf returns the registry entry of an operation kind. A kind it does not
// list is refused with ErrUnknownKind.
func RuleOf(kind string) (KindRule, error) {
	r, ok := registry[kind]
	if !ok {
		return KindRule{}, fmt.Errorf("%w: %q", ErrUnknownKind, kind)
	}
	return r, nil
}

// Rules returns every registry entry, sorted by kind.
func Rules() []KindRule {
	out := slices.Collect(maps.Values(registry))
	slices.SortFunc(out, func(a, b KindRule) int { return strings.Compare(a.Kind, b.Kind) })
	return out
}

// Governs reports whether an operation of the kind establishes, changes or
// sets aside what governs content.
func (r KindRule) Governs() bool { return r.Effect == EffectGoverns }

// Context reports whether the kind is one this package writes.
func (r KindRule) Context() bool { return strings.HasPrefix(r.Kind, OpKindPrefix) }

// Judged reports whether the review gate decides an operation of the kind:
// a governing kind whose refused write stands as a suggestion.
func (r KindRule) Judged() bool { return r.Governs() && r.Suggests && !r.System }

// SubjectNeed is the need of a decision about a subject of kind: a note is
// voice guidance, a memory pair is content memory and a term rule is terms.
// ok is false for SubjectNone and for a kind this package does not declare.
func SubjectNeed(kind optypes.SubjectKind) (Need, bool) {
	switch kind {
	case optypes.SubjectTerm:
		return NeedTerms, true
	case optypes.SubjectNote:
		return NeedVoice, true
	case optypes.SubjectMemory:
		return NeedMemory, true
	}
	return NeedRefused, false
}

// ErrUnreadable is what an UnreadableError wraps.
var ErrUnreadable = errors.New("what the operation is about cannot be read")

// UnreadableError names an operation whose subject cannot be read, and why.
type UnreadableError struct {
	ID   string
	Kind string
	// Target is set when the operation acts on one the log does not hold.
	Target string
	// Declared and Held are set when the operation declares a subject kind
	// other than the one the operation it acts on holds.
	Declared, Held optypes.SubjectKind
	// Why is set for any other reason: an undecodable payload, a subject
	// kind this package does not declare, or no target where one is needed.
	Why string
}

func (e *UnreadableError) Error() string {
	id := workspace.ShortOpID(e.ID)
	switch {
	case e.Target != "":
		return fmt.Sprintf("operation %s (%s) acts on operation %s, which the project's context does not contain",
			id, e.Kind, workspace.ShortOpID(e.Target))
	case e.Declared != "" || e.Held != "":
		held := string(e.Held)
		if held == "" {
			held = "unreadable"
		}
		return fmt.Sprintf("operation %s (%s) declares a %s subject, and the operation it acts on has a %s subject",
			id, e.Kind, e.Declared, held)
	}
	return fmt.Sprintf("operation %s (%s): %s", id, e.Kind, e.Why)
}

// Is reports ErrUnreadable.
func (e *UnreadableError) Is(target error) bool { return target == ErrUnreadable }

// maxTargetHops bounds how far aboutOf follows a chain of operations that
// act on others.
const maxTargetHops = 8

// about is what an operation is about: a subject, or for a review of an item
// that another store holds, the kind of that item.
type about struct {
	subject optypes.SubjectKind
	item    ItemKind
}

// aboutOf returns what a context operation is about. An operation that acts on
// another (a keep, a drop, a widening) is about what its target holds, followed
// through any operation that itself acts on another; when it also declares a
// subject of its own, that kind must be the target's. An operation with no
// target is about its own subject, and a review of a concept or of a voice's
// rule about that item.
//
// It refuses each of these with an *UnreadableError: a payload that does not
// decode, a subject kind this package does not declare, and a target the log
// (byID) does not hold. It also refuses a declared kind other than the target's,
// an operation that acts on another but names neither, and a review whose target
// or subject is not its item's.
func aboutOf(op workspace.Op, byID map[string]workspace.Op) (about, error) {
	own, target, err := aboutFields(op)
	if err != nil {
		return about{}, err
	}
	if target == "" {
		if own == (about{}) {
			if r, err := RuleOf(op.Kind); err == nil && r.Targets {
				return about{}, &UnreadableError{ID: op.ID, Kind: op.Kind, Why: "it has neither the operation it acts on nor a subject"}
			}
		}
		return own, nil
	}
	var resolved about
	at := target
	for hop := 0; ; hop++ {
		if hop == maxTargetHops {
			return about{}, &UnreadableError{ID: op.ID, Kind: op.Kind, Why: "the chain of operations it acts on is too long to follow"}
		}
		t, ok := byID[at]
		if !ok {
			return about{}, &UnreadableError{ID: op.ID, Kind: op.Kind, Target: at}
		}
		held, next, err := aboutFields(t)
		if err != nil {
			return about{}, err
		}
		// A review is about what the operation it reviews is about, whatever
		// subject it declares.
		if next == "" || held != (about{}) && t.Kind != opAttest {
			resolved = held
			break
		}
		at = next
	}
	if own.subject != "" && own != resolved {
		return about{}, &UnreadableError{ID: op.ID, Kind: op.Kind, Declared: own.subject, Held: resolved.subject}
	}
	return resolved, nil
}

// aboutFields reads what a context operation's payload declares it is about,
// and the target it carries.
func aboutFields(op workspace.Op) (about, string, error) {
	var body struct {
		Subject struct {
			Kind optypes.SubjectKind `json:"kind"`
		} `json:"subject"`
		Target string `json:"target"`
		Attest struct {
			Item ItemRef `json:"item"`
		} `json:"attest"`
	}
	unreadable := func(why string) (about, string, error) {
		return about{}, "", &UnreadableError{ID: op.ID, Kind: op.Kind, Why: why}
	}
	if len(op.Payload) > 0 {
		if err := json.Unmarshal(op.Payload, &body); err != nil {
			return unreadable("its payload does not decode: " + err.Error())
		}
	}
	if body.Subject.Kind != optypes.SubjectNone {
		if _, ok := SubjectNeed(body.Subject.Kind); !ok {
			return unreadable(fmt.Sprintf("%q is not a subject kind", body.Subject.Kind))
		}
	}
	if op.Kind != opAttest {
		return about{subject: body.Subject.Kind}, body.Target, nil
	}
	// A review names its item. A target or a subject beside it says the same or
	// the review cannot be read.
	switch item := body.Attest.Item; item.Kind {
	case ItemOp:
		if item.ID == "" || body.Target != item.ID {
			return unreadable("it does not act on the operation it reviews")
		}
		return about{subject: body.Subject.Kind}, body.Target, nil
	case ItemConcept, ItemVoiceRule:
		if body.Target != "" || body.Subject.Kind != optypes.SubjectNone {
			return unreadable(fmt.Sprintf("it reviews a %s and has another subject", item.Kind))
		}
		return about{item: item.Kind}, "", nil
	default:
		return unreadable(fmt.Sprintf("it reviews %q, which is not a kind of item", item.Kind))
	}
}

// NeedOf returns what an operation's author needs to record it, as the log
// holding byID reads: the kind's Need, with NeedSubject resolved through
// aboutOf. A kind the registry does not list, and a context operation whose
// subject cannot be read, are refused with an error. NeedSetting is returned
// as it is: the caller reads the setting names (SettingRuleOf).
func NeedOf(op workspace.Op, byID map[string]workspace.Op) (Need, error) {
	r, err := RuleOf(op.Kind)
	if err != nil {
		return NeedRefused, err
	}
	if !r.Context() {
		return r.Need, nil
	}
	is, err := aboutOf(op, byID)
	if err != nil {
		return NeedRefused, err
	}
	if r.Need != NeedSubject {
		return r.Need, nil
	}
	switch is.item {
	case ItemConcept:
		return NeedTerms, nil
	case ItemVoiceRule:
		return NeedVoice, nil
	}
	if need, ok := SubjectNeed(is.subject); ok {
		return need, nil
	}
	if r.NoSubject == NeedRefused {
		return NeedRefused, &UnreadableError{ID: op.ID, Kind: op.Kind, Why: "it has no subject"}
	}
	return r.NoSubject, nil
}

// SettingRule is the registry entry of a group of project settings, by name
// prefix.
type SettingRule struct {
	// Prefix is the setting-name prefix the rule covers; the longest matching
	// prefix wins, and the empty prefix covers every other name.
	Prefix string
	// Need is the permission writing such a setting needs.
	Need Need
	// Routed reports settings that change only through the venue's own
	// routes, which record the author of each write. A pushed write to one is
	// refused, since it could claim any author.
	Routed bool
}

// pinnedPrefix is core/pinned.Prefix, spelled here because that package's
// writers import this one; a test asserts the two agree.
const pinnedPrefix = "pinned."

// settingRules covers every setting name. Pinned collections belong to the
// members who pin; every other setting, a recipe-owned one (converge_policy,
// translate_after, term_rules) included, is the project's to decide.
var settingRules = []SettingRule{
	{Prefix: pinnedPrefix, Need: NeedNothing, Routed: true},
	{Prefix: "", Need: NeedProject},
}

// SettingRuleOf returns the rule that governs a setting name.
func SettingRuleOf(name string) SettingRule {
	best := SettingRule{Need: NeedRefused}
	found := false
	for _, r := range settingRules {
		if strings.HasPrefix(name, r.Prefix) && (!found || len(r.Prefix) > len(best.Prefix)) {
			best, found = r, true
		}
	}
	return best
}

// SettingRules returns every setting rule.
func SettingRules() []SettingRule { return slices.Clone(settingRules) }
