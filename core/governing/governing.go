// Package governing resolves the governing context at a point: the voice
// profile the recipe binds there, the term rules that hold there for a
// language, and the constraint in force, folded into the governance
// fingerprint every producer stamps (profile.GovernanceContext).
//
// A checkout resolves from its own voice store and terms store; a hosted venue
// resolves from the voice profiles and concepts it folds out of the project's
// operation log, over the recipe's governance document. Both call this
// package, so both compute one fingerprint for one project.
package governing

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/profile/packs"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/terms"
)

// ErrVoiceProfileNotFound reports a voice profile a store does not hold
// (profile.ErrProfileNotFound).
var ErrVoiceProfileNotFound = coreprofile.ErrProfileNotFound

// LookupProfile finds a profile in a voice store by id, by its slugged name,
// then by name ignoring case. A nil store holds nothing. A store that cannot be
// read is an error of its own: nothing says that it holds no such profile.
func LookupProfile(ctx context.Context, store ProfileReader, name string) (*coreprofile.VoiceProfile, error) {
	notFound := fmt.Errorf("%w: %q", ErrVoiceProfileNotFound, name)
	if store == nil {
		return nil, notFound
	}
	for _, id := range []string{name, coreprofile.Slug(name)} {
		p, err := store.GetProfile(ctx, id)
		if err != nil && !errors.Is(err, ErrVoiceProfileNotFound) {
			return nil, err
		}
		if err == nil && p != nil {
			return p, nil
		}
	}
	profiles, err := store.ListProfiles(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, p := range profiles {
		if strings.EqualFold(p.Name, name) {
			return p, nil
		}
	}
	return nil, notFound
}

// VoiceOptions configure LoadVoice.
type VoiceOptions struct {
	// Lookup finds a profile by name. Nil uses LookupProfile.
	Lookup func(ctx context.Context, store ProfileReader, name string) (*coreprofile.VoiceProfile, error)
	// NotHeld words the error for a binding the store does not hold: field is
	// the recipe key and name the profile it binds. Nil returns the lookup's
	// error.
	NotHeld func(field, name string, err error) error
}

// LoadVoice loads the voice profile a resolved governance binds, as authored:
// for a profile that binds no voice of its own, the stored profile of the
// profile's name; otherwise the binding, a stored profile by name or a starter
// pack. found is false, with no error, when nothing is bound. source names
// where the voice was read: `store:<id>` or `pack:<name>`.
func LoadVoice(ctx context.Context, store ProfileReader, rc *project.ResolvedGovernance, opts VoiceOptions) (p *coreprofile.VoiceProfile, source string, found bool, err error) {
	if rc == nil {
		return nil, "", false, nil
	}
	lookup := opts.Lookup
	if lookup == nil {
		lookup = LookupProfile
	}
	if rc.Profile != "" && rc.VoiceField == project.DefaultVoiceField {
		p, err := lookup(ctx, store, rc.Profile)
		if err == nil {
			return p, "store:" + p.ID, true, nil
		}
		if !errors.Is(err, ErrVoiceProfileNotFound) {
			return nil, "", false, err
		}
	}
	bv := rc.Voice
	switch {
	case bv == nil:
		return nil, "", false, nil
	case bv.Pack != "":
		p, err := packs.Load(bv.Pack)
		if err != nil {
			return nil, "", false, err
		}
		return p, "pack:" + bv.Pack, true, nil
	case bv.Profile != "":
		p, err := lookup(ctx, store, bv.Profile)
		if err != nil {
			if opts.NotHeld != nil {
				return nil, "", false, opts.NotHeld(rc.VoiceField, bv.Profile, err)
			}
			return nil, "", false, err
		}
		return p, "store:" + bv.Profile, true, nil
	}
	return nil, "", false, nil
}

// ComposeVoice layers the point's channel, and the locale, channel and persona
// a caller asks for, onto a profile through the framework's one resolution
// chain (profile.ResolveProfileFromContext), at the collection tier where a
// recipe's binding sits.
func ComposeVoice(ctx context.Context, p *coreprofile.VoiceProfile, rc *project.ResolvedGovernance, locale, channel, persona string) (*coreprofile.VoiceProfile, error) {
	pointChannel := ""
	if rc != nil {
		pointChannel = rc.Channel
	}
	return coreprofile.ResolveProfileFromContext(ctx, coreprofile.ResolveContext{
		CollectionProfile: p,
		CollectionConfig:  map[string]string{coreprofile.PropertyChannel: pointChannel},
		Locale:            model.LocaleID(locale),
		Channel:           channel,
		Persona:           persona,
	}, nil)
}

// VoiceLanguage is the language to compose a voice for (ComposeVoice) where it
// governs content in locale: locale for a translation, and none for text in the
// source language, which is held to the voice's own values.
func VoiceLanguage(source, locale string) string {
	if model.NormalizeLocale(model.LocaleID(source)) == model.NormalizeLocale(model.LocaleID(locale)) {
		return ""
	}
	return locale
}

// Holding keeps the concepts that hold at a point: scoped to the profile
// governing it and to its coordinates, read through the project's axes, and in
// force at the point's instant. The zero point, which names no location,
// keeps every concept.
func Holding(concepts []termtypes.Concept, proj *project.KapiProject, point project.GovernancePoint, rc *project.ResolvedGovernance) []termtypes.Concept {
	if ZeroPoint(point) || rc == nil {
		return concepts
	}
	return terms.InForceAt(terms.AtPointIn(concepts, rc.Profile, proj.CoordinatesAt(point, rc), proj.AxisSpace()), point.At)
}

// ZeroPoint reports a point that names no location, which asks for the
// project-wide answer.
func ZeroPoint(point project.GovernancePoint) bool {
	return point.Profile == "" && point.Collection == "" && point.Path == ""
}

// Fingerprint folds a governing context into the fingerprint every producer
// stamps: the voice, the term rules, with extra rules after them, and the
// point's constraint resolved for the locale. shadowed reports an extra rule
// whose term already had one, which the first rule for a term outranks.
func Fingerprint(voice *coreprofile.VoiceProfile, rules, extra []coreprofile.TermRule, rc *project.ResolvedGovernance, locale string) (stamp coreprofile.Stamp, shadowed bool) {
	if len(extra) > 0 {
		inForce := coreprofile.TermRuleMap(rules)
		for _, e := range extra {
			if _, ok := inForce[e.Term]; ok {
				shadowed = true
			}
		}
		rules = append(slices.Clone(rules), extra...)
	}
	g := coreprofile.Governance{Profile: voice, TermRules: rules}
	if rc != nil {
		g.Constraints = rc.Constraints
	}
	return coreprofile.StampOf(g, locale), shadowed
}
