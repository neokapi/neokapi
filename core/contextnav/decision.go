package contextnav

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/profile"
)

// DecisionContext answers what governed a decision when it was recorded, and
// what differs now (the block state and the decision record AD, "Decision context"). The venue reconstructs the
// governing context at the decision's instant from its operation log: the
// point its file resolved to then, the voice profile at the revision it held
// then, and the terms the log had written by then. This package folds each
// reconstruction into the fingerprint every producer stamps
// (profile.GovernanceContext), checks it against the fingerprint the decision
// recorded, and compares it with the context in force now.

// GoverningInputs is what governed one point for one locale at one instant:
// the inputs of the governance fingerprint, as a venue reconstructs them.
type GoverningInputs struct {
	// Point is the point the file resolved to, `profile/channel`, empty for
	// the project default.
	Point string
	// Fallback says which binding had stopped governing on a date, and what
	// governed instead.
	Fallback string
	// Voice is the voice profile in force, composed for the point as a
	// producer composes it. Nil when none governed.
	Voice *profile.VoiceProfile
	// VoiceSource names where the voice was read: `store:<id>`, `pack:<name>`.
	VoiceSource string
	// TermStore names the terms store that governed, empty for the project's
	// own terms.
	TermStore string
	// Rules are the term rules in force at the point for the locale.
	Rules []profile.TermRule
	// Limit is the point's constraint resolved for the locale
	// (constraint.Constraint.For), the third input of the fingerprint.
	Limit constraint.Limit
	// Limits name what the venue could not reconstruct and read as it is now
	// instead.
	Limits []string
}

// ContextHistory reconstructs the governing context of a venue at an instant.
type ContextHistory interface {
	// GoverningAt is the governing context at a file's point for one variant
	// of its content, at an instant. The zero instant is now, and is resolved
	// exactly as a decision recorded now resolves it.
	GoverningAt(ctx context.Context, document, variant string, at time.Time) (*GoverningInputs, error)
	// OperationsSince returns a page of the context operations recorded in the
	// project at or after an instant, the newest first, and how many there are.
	OperationsSince(ctx context.Context, since time.Time, limit int) ([]Operation, int, error)
}

// Operation is one context operation, as the decision context lists it.
type Operation struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	Subject string    `json:"subject,omitempty"`
	Actor   string    `json:"actor,omitempty"`
	Status  string    `json:"status,omitempty"`
	At      time.Time `json:"at"`
}

// DecisionContextRequest names the decision, as DecisionRefID writes it, and
// the page size of the changes and the operations listed.
type DecisionContextRequest struct {
	Decision string `json:"decision"`
	Limit    int    `json:"limit,omitempty"`
}

// VoiceState is the voice profile in force in a governing context.
type VoiceState struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Revision int    `json:"revision,omitempty"`
	Source   string `json:"source,omitempty"`
}

// GoverningContext is the governing context at an instant, as the answer
// reports it.
type GoverningContext struct {
	At       time.Time   `json:"at"`
	Point    string      `json:"point"`
	Fallback string      `json:"fallback,omitempty"`
	Voice    *VoiceState `json:"voice,omitempty"`
	// TermStore names a terms store other than the project's own.
	TermStore string `json:"term_store,omitempty"`
	// Terms counts the term rules in force.
	Terms int `json:"terms"`
	// Fingerprint is the governance fingerprint of this context, empty for an
	// ungoverned one.
	Fingerprint string `json:"fingerprint,omitempty"`
	// Limits name what was read as it is now rather than reconstructed.
	Limits []string `json:"limits,omitempty"`
}

// The outcomes of checking a reconstruction against the recorded fingerprint.
const (
	// CheckMatches is a reconstruction whose fingerprint is the recorded one.
	CheckMatches = "matches"
	// CheckDiffers is a reconstruction whose fingerprint is not.
	CheckDiffers = "differs"
	// CheckUnrecorded is a decision that recorded no fingerprint: a rejection,
	// or a record written before the field existed.
	CheckUnrecorded = "unrecorded"
	// CheckUnavailable is a venue that cannot reconstruct the context.
	CheckUnavailable = "unavailable"
)

// ContextChange is one way the governing context differs between the decision and
// now.
type ContextChange struct {
	// Aspect is point, voice, terms or constraints.
	Aspect string `json:"aspect"`
	// Subject is what changed within the aspect: a term, a voice field.
	Subject string `json:"subject,omitempty"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
}

// DecisionContextAnswer is the context a decision was made in, beside the
// context now.
type DecisionContextAnswer struct {
	Subject  Item     `json:"subject"`
	Decision Decision `json:"decision"`
	// Then is the context reconstructed at the decision's instant, and Now the
	// context in force now. Nil when the venue cannot reconstruct either.
	Then *GoverningContext `json:"then,omitempty"`
	Now  *GoverningContext `json:"now,omitempty"`
	// Check is how the reconstruction compares with the fingerprint the
	// decision recorded: matches, differs, unrecorded or unavailable.
	Check string `json:"check"`
	// Changes is a page of what differs between Then and Now, and
	// ChangesTotal how many differences there are.
	Changes      []ContextChange `json:"changes"`
	ChangesTotal int             `json:"changes_total"`
	// Since is a page of the context operations recorded since the decision,
	// and SinceTotal how many there are.
	Since      []Operation `json:"since"`
	SinceTotal int         `json:"since_total"`
	Notes      []string    `json:"notes,omitempty"`
}

// DecisionContext answers what governed a decision and what differs now.
func DecisionContext(ctx context.Context, src Sources, req DecisionContextRequest) (*DecisionContextAnswer, error) {
	document, unit, variant, err := ParseDecisionRefID(strings.TrimSpace(req.Decision))
	if err != nil {
		return nil, fmt.Errorf("contextnav: %w", err)
	}
	d, err := src.decisionOf(ctx, document, unit, variant)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, fmt.Errorf("%w: decision %s", ErrNotFound, req.Decision)
	}
	limit := pageBounds(req.Limit, MaxLimit)
	ans := &DecisionContextAnswer{
		Subject:  decisionItem(*d),
		Decision: *d,
		Changes:  []ContextChange{},
		Since:    []Operation{},
	}
	if src.History == nil {
		ans.Check = CheckUnavailable
		ans.Notes = append(ans.Notes, capitalize(src.venue())+
			" keeps no operation log of its voice profiles and terms, so it cannot reconstruct the context at the decision's instant.")
		return ans, nil
	}

	file := firstNonEmpty(d.Path, d.Document)
	then, err := src.History.GoverningAt(ctx, file, d.Variant, d.At)
	if err != nil {
		return nil, fmt.Errorf("contextnav: reconstruct the context of %s: %w", req.Decision, err)
	}
	now, err := src.History.GoverningAt(ctx, file, d.Variant, time.Time{})
	if err != nil {
		return nil, fmt.Errorf("contextnav: resolve the context now: %w", err)
	}
	ans.Then = governingContext(then, d.At)
	ans.Now = governingContext(now, time.Time{})

	switch {
	case d.GoverningFingerprint == "":
		ans.Check = CheckUnrecorded
		ans.Notes = append(ans.Notes, "The decision recorded no governing fingerprint, so the reconstruction cannot be checked against it.")
	case recordedUnder(then, d.GoverningFingerprint):
		ans.Check = CheckMatches
	default:
		ans.Check = CheckDiffers
		note := "The reconstruction does not match the fingerprint the decision recorded"
		if len(then.Limits) > 0 {
			note += ": " + strings.Join(then.Limits, " ")
		} else {
			note += "."
		}
		ans.Notes = append(ans.Notes, note)
	}

	changes := diffGoverning(then, now)
	ans.ChangesTotal = len(changes)
	// A copy, so no change reads as an empty list rather than null on the wire.
	ans.Changes = append([]ContextChange{}, changes[:min(len(changes), limit)]...)

	ops, total, err := src.History.OperationsSince(ctx, d.At, limit)
	if err != nil {
		return nil, fmt.Errorf("contextnav: operations since the decision: %w", err)
	}
	if ops != nil {
		ans.Since = ops
	}
	ans.SinceTotal = total
	return ans, nil
}

func governingContext(in *GoverningInputs, at time.Time) *GoverningContext {
	_, _, fp := profile.GovernanceContext(in.Voice, in.Rules, in.Limit)
	g := &GoverningContext{
		At: at, Point: in.Point, Fallback: in.Fallback, TermStore: in.TermStore,
		Terms: len(in.Rules), Fingerprint: fp, Limits: in.Limits,
	}
	if in.Voice != nil {
		g.Voice = &VoiceState{ID: in.Voice.ID, Name: in.Voice.Name, Revision: in.Voice.Version, Source: in.VoiceSource}
	}
	return g
}

// recordedUnder reports whether fp is a fingerprint that a decision made under in
// recorded: the one of the whole context, or the one of an earlier version of
// kapi, which left out the words of a language beneath or resolved the voice
// another way for the language (profile.Stamp.Fingerprints). Review feedback is
// no part of the context a decision is compared with here.
func recordedUnder(in *GoverningInputs, fp string) bool {
	for _, voice := range append([]*profile.VoiceProfile{in.Voice}, in.Voice.EarlierReadings()...) {
		for _, rules := range [][]profile.TermRule{in.Rules, profile.OwnTermRules(in.Rules)} {
			if _, _, have := profile.GovernanceContext(voice, rules, in.Limit); have == fp {
				return true
			}
		}
	}
	return false
}

// diffGoverning lists what differs between two governing contexts: the point,
// the voice profile and its guidance, and each term rule.
func diffGoverning(then, now *GoverningInputs) []ContextChange {
	var out []ContextChange
	if then.Point != now.Point {
		out = append(out, ContextChange{Aspect: "point", From: pointLabel(then.Point), To: pointLabel(now.Point)})
	}
	if tl, nl := then.Limit.Fingerprint(), now.Limit.Fingerprint(); tl != nl {
		out = append(out, ContextChange{Aspect: "constraints", From: limitLabel(then.Limit), To: limitLabel(now.Limit)})
	}
	if then.TermStore != now.TermStore {
		out = append(out, ContextChange{Aspect: "terms", Subject: "terms store", From: termStoreLabel(then.TermStore), To: termStoreLabel(now.TermStore)})
	}
	switch tv, nv := voiceLabel(then.Voice), voiceLabel(now.Voice); {
	case tv != nv:
		out = append(out, ContextChange{Aspect: "voice", From: tv, To: nv})
	case profile.VoiceKey(then.Voice) != profile.VoiceKey(now.Voice):
		out = append(out, ContextChange{Aspect: "voice", Subject: "guidance", From: tv, To: nv})
	}

	was, is := ruleIndex(then.Rules), ruleIndex(now.Rules)
	keys := make([]string, 0, len(was)+len(is))
	for k := range was {
		keys = append(keys, k)
	}
	for k := range is {
		if _, ok := was[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		w, wok := was[k]
		n, nok := is[k]
		switch {
		case !nok:
			out = append(out, ContextChange{Aspect: "terms", Subject: w.Term, From: ruleLabel(w)})
		case !wok:
			out = append(out, ContextChange{Aspect: "terms", Subject: n.Term, To: ruleLabel(n)})
		case ruleLabel(w) != ruleLabel(n):
			out = append(out, ContextChange{Aspect: "terms", Subject: n.Term, From: ruleLabel(w), To: ruleLabel(n)})
		}
	}
	return out
}

func ruleIndex(rules []profile.TermRule) map[string]profile.TermRule {
	out := make(map[string]profile.TermRule, len(rules))
	for _, r := range rules {
		if k := strings.ToLower(strings.TrimSpace(r.Term)); k != "" {
			out[k] = r
		}
	}
	return out
}

// ruleLabel is what the fingerprint reads of a rule: its replacement, and
// whether the term is kept as it is.
func ruleLabel(r profile.TermRule) string {
	switch {
	case r.DoNotTranslate:
		return "keep as written"
	case r.Replacement != "":
		return "use " + r.Replacement
	}
	return "avoid"
}

func voiceLabel(v *profile.VoiceProfile) string {
	if v == nil {
		return "none"
	}
	label := firstNonEmpty(v.Name, v.ID)
	if v.Version > 0 {
		label += " revision " + strconv.Itoa(v.Version)
	}
	return label
}

func pointLabel(p string) string {
	if p == "" {
		return "project default"
	}
	return p
}

func termStoreLabel(s string) string {
	if s == "" {
		return "project terms"
	}
	return s
}

// limitLabel summarises a resolved constraint, "none" when nothing binds.
func limitLabel(l constraint.Limit) string {
	var parts []string
	if l.MaxChars > 0 {
		parts = append(parts, fmt.Sprintf("at most %d characters", l.MaxChars))
	}
	if l.MaxLines > 0 {
		parts = append(parts, fmt.Sprintf("at most %d lines", l.MaxLines))
	}
	if l.Kind != "" {
		parts = append(parts, "kind "+l.Kind)
	}
	if l.Modality != "" {
		parts = append(parts, "modality "+l.Modality)
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}
