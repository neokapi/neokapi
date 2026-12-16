package contextnav

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/project"
)

// Explain answers how governance was resolved for a block or a file: for each
// aspect the resolution covers, the layers it checked, the binding that won and
// that binding's validity window (the coordinates and governance AD). It extends what `--explain` reports
// for `kapi context <path>` (the point and the binding) into a trace per
// aspect, read off the one resolution every run takes
// (project.KapiProject.TraceGovernance).

// GovernanceTracer resolves governance at a point and reports the walk.
// *project.KapiProject satisfies it; a venue that holds no recipe offers none.
type GovernanceTracer interface {
	TraceGovernance(pt project.GovernancePoint) (*project.GovernanceTrace, error)
}

// ExplainRequest names what to explain: a block by its content key, or a file
// by its project-relative path. Block wins when both are set.
type ExplainRequest struct {
	Block string `json:"block,omitempty"`
	Path  string `json:"path,omitempty"`
}

// The aspects an explanation covers.
const (
	AspectVoice       = "voice"
	AspectTerms       = "terms"
	AspectConstraints = "constraints"
	AspectSpanRules   = "span_rules"
)

// The status of one aspect of an explanation.
const (
	// AspectResolved is an aspect the venue traced.
	AspectResolved = "resolved"
	// AspectUnavailable is an aspect this venue cannot trace: the answer says
	// why in the aspect's note.
	AspectUnavailable = "unavailable"
	// AspectNotBuilt is an aspect the resolution does not have yet. Its issue
	// tracks the work.
	AspectNotBuilt = "not_built"
)

// The issues that track what explain cannot trace yet.
const (
	// IssueBlockPoints is block-level points: a block resolves through its
	// file until they exist.
	IssueBlockPoints = 4053
)

// Window is a validity window, each bound written as a date or an RFC 3339
// instant, empty when open on that side.
type Window struct {
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// The state of one layer, as project.RungState names it.
const (
	LayerGoverns     = string(project.RungGoverns)
	LayerOutOfWindow = string(project.RungOutOfWindow)
	LayerNotReached  = string(project.RungNotReached)
)

// Layer is one binding resolution checked for an aspect.
type Layer struct {
	// Field is the recipe key that declared the layer, `defaults` for the
	// project's default point.
	Field string `json:"field"`
	// Point is the point the layer names, `profile/channel`, empty for the
	// project default.
	Point string `json:"point"`
	// Binding is what the layer binds for the aspect: a voice profile's name,
	// a terms store's name. Empty when it binds nothing for the aspect.
	Binding string `json:"binding,omitempty"`
	// BindingField is the recipe key the binding is written under.
	BindingField string `json:"binding_field,omitempty"`
	// Window is the layer's profile's validity window, nil when it bounds
	// nothing.
	Window *Window `json:"window,omitempty"`
	// State is governs, out_of_window or not_reached.
	State string `json:"state"`
}

// Aspect is the resolution of one aspect of governance.
type Aspect struct {
	Aspect string `json:"aspect"`
	// Status is resolved, unavailable or not_built.
	Status string `json:"status"`
	// Issue tracks an aspect that is not built.
	Issue int `json:"issue,omitempty"`
	// Layers are the bindings checked, finest first.
	Layers []Layer `json:"layers,omitempty"`
	// Binding, BindingField and Window are the winning layer's.
	Binding string `json:"binding,omitempty"`
	// Constraint is the length and modality constraint in force, for the
	// constraints aspect: each layer's constraint over the coarser ones.
	Constraint   *constraint.Constraint `json:"constraint,omitempty"`
	BindingField string                 `json:"binding_field,omitempty"`
	Window       *Window                `json:"window,omitempty"`
	Note         string                 `json:"note,omitempty"`
}

// ExplainAnswer is how governance resolved for one block or file.
type ExplainAnswer struct {
	// Subject is the block or document explained.
	Subject Item `json:"subject"`
	// Document is the file the resolution ran for.
	Document string `json:"document,omitempty"`
	// ResolvesThrough is the finest location resolution reads: "file" until
	// block-level points exist.
	ResolvesThrough string `json:"resolves_through"`
	// Point is the point the resolution reached, `profile/channel`, empty for
	// the project default.
	Point string `json:"point"`
	// At is the instant governance resolved at.
	At *time.Time `json:"at,omitempty"`
	// Fallback says which binding stopped governing on a date, and what
	// governs instead.
	Fallback string   `json:"fallback,omitempty"`
	Aspects  []Aspect `json:"aspects"`
	Notes    []string `json:"notes,omitempty"`
}

// Explain answers how governance resolved for a block or a file.
func Explain(ctx context.Context, src Sources, req ExplainRequest) (*ExplainAnswer, error) {
	ans := &ExplainAnswer{ResolvesThrough: "file"}
	document := strings.TrimSpace(req.Path)
	collection := ""
	switch {
	case req.Block != "":
		cat := src.catalog()
		if cat == nil {
			return nil, fmt.Errorf("contextnav: %s cannot read a block by its key", src.venue())
		}
		b, coll, err := blockByKey(ctx, cat, req.Block)
		if err != nil {
			return nil, err
		}
		ans.Subject = src.blockItem(b, coll)
		document, collection = b.Properties.File, coll
		ans.Notes = append(ans.Notes, fmt.Sprintf(
			"A block resolves through its file: points finer than the file are not built yet (#%d).", IssueBlockPoints))
	case document != "":
		ans.Subject = Item{Ref: Ref{Kind: KindDocument, ID: document}, Document: document}
	default:
		return nil, errors.New("contextnav: name a block or a file to explain")
	}
	ans.Document = document

	if src.Trace == nil {
		// The venue holds no recipe and no governance document. A block's
		// collection still records the point it was pushed at.
		if collection != "" {
			ans.Point = src.placementOf(collection).Point()
		}
		why := capitalize(src.venue()) + " holds the point each collection was recorded at and no governance document to trace the layers from. The next push from a checkout of the project carries one."
		ans.Aspects = []Aspect{
			{Aspect: AspectVoice, Status: AspectUnavailable, Note: why},
			{Aspect: AspectTerms, Status: AspectUnavailable, Note: why},
			{Aspect: AspectConstraints, Status: AspectUnavailable, Note: why},
			{Aspect: AspectSpanRules, Status: AspectUnavailable, Note: why},
		}
		return ans, nil
	}

	at := src.At
	trace, err := src.Trace.TraceGovernance(project.GovernancePoint{Path: document, At: at})
	if err != nil {
		return nil, err
	}
	if !at.IsZero() {
		ans.At = &at
	}
	ans.Point = PointKey(trace.Resolved.Profile, trace.Resolved.Channel)
	if f := trace.Resolved.Fallback; f != nil {
		ans.Fallback = f.String()
	}
	ans.Aspects = []Aspect{
		traceAspect(AspectVoice, trace, voiceBinding),
		traceAspect(AspectTerms, trace, termsBinding),
		constraintsAspect(trace.Resolved),
		spanRulesAspect(trace),
	}
	return ans, nil
}

// voiceBinding is what a rung binds for the voice: the voice profile its
// recipe key names. A profile that binds no voice of its own inherits
// defaults.voice, unless the voice store holds a profile of its name.
func voiceBinding(rc *project.ResolvedGovernance) (string, string) {
	switch {
	case rc.Voice == nil:
		return "", ""
	case rc.Voice.Profile != "":
		return rc.Voice.Profile, rc.VoiceField
	case rc.Voice.Pack != "":
		return "pack:" + rc.Voice.Pack, rc.VoiceField
	}
	return "", rc.VoiceField
}

// termsBinding is what a rung binds for the terms: the named terms store of
// its profile, or the project's own terms.
func termsBinding(rc *project.ResolvedGovernance) (string, string) {
	if rc.TermStore != "" {
		return rc.TermStore, "profiles." + rc.Profile + ".termstore"
	}
	return "project terms", ""
}

func traceAspect(name string, trace *project.GovernanceTrace, bind func(*project.ResolvedGovernance) (string, string)) Aspect {
	a := Aspect{Aspect: name, Status: AspectResolved, Layers: make([]Layer, 0, len(trace.Rungs))}
	for _, r := range trace.Rungs {
		binding, field := bind(r.Governance)
		l := Layer{
			Field:        r.Field,
			Point:        PointKey(r.Ref.Profile, r.Ref.Channel),
			Binding:      binding,
			BindingField: field,
			Window:       windowOf(r.Governance),
			State:        string(r.State),
		}
		a.Layers = append(a.Layers, l)
		if r.State == project.RungGoverns {
			a.Binding, a.BindingField, a.Window = l.Binding, l.BindingField, l.Window
		}
	}
	if name == AspectVoice && a.Binding == "" {
		a.Note = "No voice profile is bound at this point."
	}
	return a
}

// spanRulesAspect traces the span rules: the keep_span constraints of the
// voice profile that governs, so they resolve through the voice's layers. The
// answer reads no profile, so it cannot say whether that profile holds any:
// the aspect names no binding of its own, and its note names the profile to
// read.
func spanRulesAspect(trace *project.GovernanceTrace) Aspect {
	a := traceAspect(AspectSpanRules, trace, voiceBinding)
	voice := a.Binding
	a.Binding, a.BindingField, a.Window = "", "", nil
	if voice == "" {
		a.Note = "No voice profile is bound at this point, so no span rule applies."
	} else {
		a.Note = "Span rules are the keep_span constraints of the voice profile " + voice + ", if it holds any."
	}
	return a
}

func windowOf(rc *project.ResolvedGovernance) *Window {
	if rc == nil || rc.Validity == nil || (rc.Validity.ValidFrom == nil && rc.Validity.ValidTo == nil) {
		return nil
	}
	return &Window{
		From: project.FormatValidityBound(rc.Validity.ValidFrom),
		To:   project.FormatValidityBound(rc.Validity.ValidTo),
	}
}

// The state of a constraints layer: every recipe key that sets a constraint
// at the point contributes, the finer over the coarser.
const LayerLayered = "layered"

// constraintsAspect reports the length and modality constraint in force at the
// resolved point (ResolvedGovernance.Constraints) and the recipe keys it was
// layered from, coarsest first. Unlike the voice and the terms, no single
// layer wins: each finer key overrides the fields it sets.
func constraintsAspect(rc *project.ResolvedGovernance) Aspect {
	a := Aspect{Aspect: AspectConstraints, Status: AspectResolved}
	for _, f := range rc.ConstraintFields {
		a.Layers = append(a.Layers, Layer{Field: f, State: LayerLayered})
	}
	if rc.Constraints.IsZero() {
		a.Note = "No surface, allowance or slot limit binds at this point."
		return a
	}
	c := rc.Constraints
	a.Constraint = &c
	a.Binding = constraintText(c)
	if n := len(rc.ConstraintFields); n > 0 {
		a.BindingField = rc.ConstraintFields[n-1]
	}
	return a
}

// constraintText summarises a constraint on one line.
func constraintText(c constraint.Constraint) string {
	var parts []string
	if c.MaxChars > 0 {
		parts = append(parts, fmt.Sprintf("at most %d characters", c.MaxChars))
	}
	if c.MaxLines > 0 {
		parts = append(parts, fmt.Sprintf("at most %d lines", c.MaxLines))
	}
	if c.Kind != "" {
		parts = append(parts, "kind "+c.Kind)
	}
	if c.Surface != "" {
		s := "surface " + c.Surface
		if c.HasGuidance() {
			s += fmt.Sprintf(" (guidance for %d slot kinds)", len(c.Profile.Slots))
		}
		parts = append(parts, s)
	}
	if c.Modality != "" {
		parts = append(parts, "modality "+c.Modality)
	}
	if len(c.Allowance) > 0 {
		parts = append(parts, fmt.Sprintf("allowance for %d languages", len(c.Allowance)))
	}
	return strings.Join(parts, ", ")
}
