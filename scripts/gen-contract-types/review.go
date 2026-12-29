package main

// review.go emits packages/contract-types/src/review.gen.ts: the review model
// (core/review) as every review client reads it. Kapi Desktop reads the shape
// straight from the Wails bindings, the platform's REST review context is the
// same shape with a few platform-only rows beside it, and the shared review
// cards in @neokapi/ui-primitives take these types as their props. One set of
// Go structs, one generated contract, so a field added to the model reaches
// every surface or fails to compile in the one that ignores it.

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/review"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
)

// reviewTypes is the ordered set of review-model structs rendered into TS. The
// Go names are short inside their package (review.Context, review.Point); the
// TS names carry the Review prefix, because the generated file is re-exported
// beside the content-model and IO-contract types and a bare `Context` or
// `Point` names nothing there.
var reviewTypes = []emitType{
	{"ReviewContext", reflect.TypeFor[review.Context](),
		"The review model: one decision bound to the context it is made in, in\nthe five layers a reviewer reads them. Mirrors core/review.Context.\n\nEvery review client renders this object: Kapi Desktop and the MCP tools\nread it from the host, the platform's review surfaces read it as the\nbody of the REST review context. The bar it exists for is that a\nreviewer sees at least what the model was told."},
	{"ReviewPoint", reflect.TypeFor[review.Point](),
		"Where the unit's file sits and what governs it there.\nMirrors core/review.Point."},
	{"ReviewLength", reflect.TypeFor[review.Length](),
		"The constraint on the unit's slot, resolved for the language under\nreview, with the counts of its source and translation.\nMirrors core/review.Length."},
	{"ReviewVoice", reflect.TypeFor[review.Voice](),
		"The voice profile in force, with the guidance it renders: the same\nprose the translate prompt carried. Mirrors core/review.Voice."},
	{"ReviewProfileValidity", reflect.TypeFor[review.ProfileValidity](),
		"One governance profile's validity window, read against now.\nMirrors core/review.ProfileValidity."},
	{"Rendering", reflect.TypeFor[profile.Rendering](),
		"One wording that satisfies a term rule, with the forms it takes. Mirrors\ncore/profile.Rendering."},
	{"FormOffer", reflect.TypeFor[profile.FormOffer](),
		"A form of a word to avoid that a person accepted for its rule, with the\nmatching form of the word to use. Mirrors core/profile.FormOffer."},
	{"TermRule", reflect.TypeFor[profile.TermRule](),
		"One constraint on wording: a term, what to say instead, and how hard it\nbites. Mirrors core/profile.TermRule."},
	{"ReviewNeighbourhood", reflect.TypeFor[review.Neighbourhood](),
		"The unit in its document: its key, the developer's note, and the blocks\neither side of it in document order. The neighbours travel as run\nsequences; render them through the declared run projection, never a\ntext-only loop.\nMirrors core/review.Neighbourhood."},
	{"ReviewNeighbour", reflect.TypeFor[review.Neighbour](),
		"One neighbouring block. Mirrors core/review.Neighbour."},
	{"ReviewHistory", reflect.TypeFor[review.History](),
		"What has already been approved for this unit, and the earlier drafts a\nreviewer rejected. Mirrors core/review.History."},
	{"ReviewRejection", reflect.TypeFor[review.Rejection](),
		"One rejected draft of the unit's current source: its wording while the\ntarget still holds it, the reasons as words, and the reviewer's note.\nMirrors core/review.Rejection."},
	{"ReviewPriorVersion", reflect.TypeFor[review.PriorVersion](),
		"The unit's previous source and the target approved for it, with whether\nthe context it was approved under still governs.\nMirrors core/review.PriorVersion."},
	{"ReviewMemoryMatch", reflect.TypeFor[review.MemoryMatch](),
		"An answer the content memory holds approved for this unit's words.\nMirrors core/review.MemoryMatch."},
	{"ReviewJudgement", reflect.TypeFor[review.Judgement](),
		"What the checks and the AI pre-review found.\nMirrors core/review.Judgement."},
	{"CheckFinding", reflect.TypeFor[check.Finding](),
		"One finding a checker raised over a unit, anchored to the run range it\napplies to. Mirrors core/check.Finding."},
	{"ValueChange", reflect.TypeFor[check.ValueChange](),
		"A number, a date, a version or an address that a proposed wording changes.\n`was` is absent for a new value, and `now` for one that is gone.\nMirrors core/check.ValueChange."},
	{"AIReviewFinding", reflect.TypeFor[state.AIReviewFinding](),
		"One remark from the AI pre-review. Mirrors core/state.AIReviewFinding."},
	{"ReviewProvenance", reflect.TypeFor[review.Provenance](),
		"Where the target came from and who decided on it: the decision in\nforce, which a new decision overwrites. Mirrors core/review.Provenance."},
	{"Origin", reflect.TypeFor[model.Origin](),
		"How a target was produced: by whom or what, when, and under which\ngoverning context. Mirrors core/model.Origin."},
}

// reviewTypeNames maps each review-model struct to the TS name it renders as,
// so a field referring to one (History.prior, Judgement.findings) resolves to
// the interface this file emits rather than to the bare Go name.
var reviewTypeNames = func() map[reflect.Type]string {
	names := make(map[reflect.Type]string, len(reviewTypes))
	for _, e := range reviewTypes {
		names[e.typ] = e.name
	}
	return names
}()

// emitReview renders review.gen.ts as a string.
func emitReview() (string, error) {
	var b strings.Builder
	b.WriteString("// GENERATED by scripts/gen-contract-types. DO NOT EDIT.\n")
	b.WriteString("// Regenerate with `make generate-contract-types`; the drift gate is\n")
	b.WriteString("// `make check-contract-types` (mirrors check-reference-docs).\n")
	b.WriteString("//\n")
	b.WriteString("// The review model AD, reflected from core/review and the structs it\n")
	b.WriteString("// carries (core/check, core/profile, core/state, core/model). Every review\n")
	b.WriteString("// client reads this shape: Kapi Desktop from the host, the platform's review\n")
	b.WriteString("// surfaces as the body of the REST review context, and the shared review\n")
	b.WriteString("// cards in @neokapi/ui-primitives as their props.\n\n")
	b.WriteString("import type { Anchor, Run } from \"./content.gen.ts\";\n")

	for _, e := range reviewTypes {
		iface, err := renderInterface(e)
		if err != nil {
			return "", fmt.Errorf("render %s: %w", e.name, err)
		}
		b.WriteString("\n")
		b.WriteString(iface)
	}

	var reasons []unionMember
	for _, r := range venue.DecisionReasons {
		reasons = append(reasons, unionMember{value: r})
	}
	b.WriteString(renderUnion("PersonReason",
		"A reason code a person may give a rejection or a correction, in the order\na reason sheet offers them. Mirrors core/venue.DecisionReasons.",
		reasons, "PERSON_REASONS"))
	reasons = append(reasons, unionMember{value: venue.ReasonReviewPolicy})
	b.WriteString(renderUnion("DecisionReason",
		"A reason code a decision may carry: a person's reason, or review_policy on an\napproval a review plan's settle pass made (core/venue.ReasonReviewPolicy).\nEvery client shows each code as a phrase.",
		reasons, "DECISION_REASONS"))
	b.WriteString("\n/** The longest note, in characters, a decision keeps (core/venue.MaxDecisionNote). */\n")
	fmt.Fprintf(&b, "export const MAX_DECISION_NOTE = %d;\n", venue.MaxDecisionNote)
	return b.String(), nil
}
