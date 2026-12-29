package governing

import (
	"context"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/terms"
)

// Resolver resolves the governing context of a venue that holds a recipe, a
// voice store and the project's own terms in memory: a hosted venue, over the
// recipe's governance document and the profiles and concepts it folded out of
// the project's operation log at one instant.
type Resolver struct {
	Project *project.KapiProject
	// Voices holds the project's voice profiles.
	Voices ProfileReader
	// Concepts are the concepts of the project's own terms store.
	Concepts []termtypes.Concept
	// Source is the project's source language.
	Source model.LocaleID
	// Past marks a resolver over the log as it stood at an earlier instant.
	// A bound voice the log did not hold then governed nothing, and the
	// context says so (VoiceNotHeldThen) rather than failing.
	Past bool
}

// VoiceNotHeldThen is the limit a reconstruction reports for a bound voice
// the operation log did not hold at the instant.
func VoiceNotHeldThen(name string) string {
	return fmt.Sprintf("The voice profile %q was not in the operation log at that instant, so no voice governed then.", name)
}

// Context is the governing context at one point for one language.
type Context struct {
	Governance *project.ResolvedGovernance
	// Voice is the voice profile in force, composed for the point; nil when
	// none is bound. VoiceSource names where it was read.
	Voice       *coreprofile.VoiceProfile
	VoiceSource string
	// Rules are the term rules in force at the point for the language.
	Rules []coreprofile.TermRule

	// Stamp is what a producer at the point records for the language. Its
	// ContextFP is Fingerprint.
	Stamp                                  coreprofile.Stamp
	ProfileID, ProfileVersion, Fingerprint string
	// Shadowed reports an extra rule whose term already had one.
	Shadowed bool
	// Limits name what the resolver read differently from a checkout.
	Limits []string
}

// voiceBindingName is the name a resolved governance binds its voice by.
func voiceBindingName(rc *project.ResolvedGovernance) string {
	if rc.Voice == nil {
		return rc.Profile
	}
	if rc.Voice.Pack != "" {
		return "pack:" + rc.Voice.Pack
	}
	return rc.Voice.Profile
}

// At resolves the governing context at a point for a language, with extra
// rules after the ones in force.
func (r Resolver) At(ctx context.Context, point project.GovernancePoint, locale string, extra []coreprofile.TermRule) (*Context, error) {
	if r.Project == nil {
		return nil, errors.New("governing: no kapi.yaml to resolve from")
	}
	rc, err := r.Project.ResolveGovernanceFor(point)
	if err != nil {
		return nil, err
	}
	out := &Context{Governance: rc}
	voice, source, found, err := LoadVoice(ctx, r.Voices, rc, VoiceOptions{})
	switch {
	case err != nil && r.Past && errors.Is(err, ErrVoiceProfileNotFound):
		out.Limits = append(out.Limits, VoiceNotHeldThen(voiceBindingName(rc)))
	case err != nil:
		return nil, fmt.Errorf("resolve the voice profile: %w", err)
	}
	if found {
		if out.Voice, err = ComposeVoice(ctx, voice, rc, VoiceLanguage(string(r.Source), locale), "", ""); err != nil {
			return nil, err
		}
		out.VoiceSource = source
	}
	if rc.TermStore != "" {
		out.Limits = append(out.Limits, fmt.Sprintf(
			"The terms come from the terms store %q, which lives on the machine that keeps it, so no term rules are read here.", rc.TermStore))
	} else if held := Holding(r.Concepts, r.Project, point, rc); len(held) > 0 {
		out.Rules = terms.RulesFromConcepts(held, r.Source, model.LocaleID(locale))
	}
	stamp, shadowed := Fingerprint(out.Voice, out.Rules, extra, rc, locale)
	out.ProfileID, out.ProfileVersion, out.Shadowed = stamp.ProfileID, stamp.ProfileVersion, shadowed
	out.Fingerprint, out.Stamp = stamp.ContextFP, stamp
	return out, nil
}

// Placements resolves the governance of a document's own point and of each
// point its content item's selectors place blocks at (project.BlockPlacements),
// for a language: the voice, the term rules and the constraint at each, which
// profile.PlacedAt combines for a block. A document whose item places nothing
// has no placements, and its blocks are governed as At answers. A checkout
// resolves the same points from its stores, so a hosted venue holding the same
// operations stamps and judges a placed block as the checkout does.
func (r Resolver) Placements(ctx context.Context, point project.GovernancePoint, locale string) (own coreprofile.Governance, placements []coreprofile.Placement, err error) {
	governance := func(at project.GovernancePoint, marker string) (coreprofile.Governance, error) {
		gc, err := r.At(ctx, at, locale, nil)
		if err != nil {
			return coreprofile.Governance{}, err
		}
		return coreprofile.Governance{Profile: gc.Voice, TermRules: gc.Rules, Constraints: gc.Governance.Constraints, Point: marker}, nil
	}
	if own, err = governance(point, ""); err != nil {
		return coreprofile.Governance{}, nil, err
	}
	for _, place := range r.Project.BlockPlacements(point) {
		g, err := governance(place.At(point), place.Channel)
		if err != nil {
			return coreprofile.Governance{}, nil, err
		}
		placements = append(placements, coreprofile.Placement{Rules: place.Rules, Governance: g})
	}
	return own, placements, nil
}

// Stamps is the stamp of each block of a document for a language: the
// governance the block is drafted and judged under (profile.PlacedAt), over
// the placements that Placements resolves.
func (r Resolver) Stamps(ctx context.Context, point project.GovernancePoint, locale string) (*coreprofile.PlacedStamps, error) {
	own, placements, err := r.Placements(ctx, point, locale)
	if err != nil {
		return nil, err
	}
	return coreprofile.NewPlacedStamps(own, placements, locale), nil
}
