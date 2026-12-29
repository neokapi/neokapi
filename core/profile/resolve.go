package profile

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
)

// ResolveProfileFromContext resolves the most specific voice profile
// from the organizational hierarchy and applies locale + channel overrides.
//
// Resolution order (most specific wins):
//  1. ExplicitProfileID (from tool config or MCP parameter)
//  2. Collection-level: CollectionProfile (already loaded — a kapi recipe's
//     `profiles:` match), else CollectionConfig["voice_profile_id"]
//  3. Stream-level: StreamProperties["voice_profile_id"]
//  4. Project-level: ProjectProperties["voice_profile_id"]
//  5. Root-level: RootProfileID
//
// This is the single chain: a recipe-governed project and a server-governed one
// differ in which tiers they populate, never in how the tiers are ranked.
//
// Returns nil if no profile is bound at any level.
func ResolveProfileFromContext(ctx context.Context, rc ResolveContext, store Store) (*VoiceProfile, error) {
	profile, err := resolveBoundProfile(ctx, rc, store)
	if err != nil || profile == nil {
		return nil, err
	}

	if err := constraintError(profile); err != nil {
		return nil, err
	}
	channel := resolveChannel(rc)
	persona := resolvePersona(rc)
	return ResolveProfile(profile, rc.Locale, channel, persona), nil
}

// resolveBoundProfile walks the inheritance chain and returns the profile bound
// at the most specific tier. A tier binds either a store id, fetched here, or,
// at the collection tier, a profile the caller has already loaded from a
// source the store cannot name, such as a profile file or a starter pack.
//
// The most specific tier that binds an id decides. When the store holds no
// profile under that id, or cannot answer, the walk stops with an
// *UnresolvedBindingError naming the tier and the id; it never goes on to a
// broader tier, whose profile was not the one bound here.
func resolveBoundProfile(ctx context.Context, rc ResolveContext, store Store) (*VoiceProfile, error) {
	if rc.ExplicitProfileID != "" {
		return fetchProfile(ctx, store, TierExplicit, rc.ExplicitProfileID)
	}
	if rc.CollectionProfile != nil {
		return rc.CollectionProfile, nil
	}
	for _, tier := range []struct {
		name BindingTier
		id   string
	}{
		{TierCollection, rc.CollectionConfig[PropertyProfileID]},
		{TierStream, rc.StreamProperties[PropertyProfileID]},
		{TierProject, rc.ProjectProperties[PropertyProfileID]},
		{TierRoot, rc.RootProfileID},
	} {
		if tier.id != "" {
			return fetchProfile(ctx, store, tier.name, tier.id)
		}
	}
	return nil, nil
}

// BindingTier names a tier of the resolution chain.
type BindingTier string

// The tiers of the resolution chain, most specific first.
const (
	TierExplicit   BindingTier = "explicit"
	TierCollection BindingTier = "collection"
	TierStream     BindingTier = "stream"
	TierProject    BindingTier = "project"
	TierRoot       BindingTier = "root"
)

// UnresolvedBindingError is a tier that binds a profile id the store gave no
// profile for: it holds none (NotHeld), or it could not be read. Err is what the
// store answered; a store that answered no profile and no error leaves it nil.
// errors.Is sees through it to Err.
type UnresolvedBindingError struct {
	Tier BindingTier
	ID   string
	Err  error
}

func (e *UnresolvedBindingError) Error() string {
	if !e.NotHeld() {
		return fmt.Sprintf("the voice profile %q bound at the %s could not be read: %v", e.ID, e.Tier, e.Err)
	}
	return fmt.Sprintf("the voice profile %q bound at the %s was not found", e.ID, e.Tier)
}

// NotHeld reports that the store holds no profile under the bound id, which
// stays so until somebody binds or adds one. Otherwise the store could not be
// read, and another try may resolve the binding.
func (e *UnresolvedBindingError) NotHeld() bool {
	return e.Err == nil || errors.Is(e.Err, ErrProfileNotFound)
}

func (e *UnresolvedBindingError) Unwrap() error { return e.Err }

// fetchProfile loads a bound profile id from the store. A caller whose every
// tier carries an already-loaded profile passes no store; an id with nowhere to
// resolve it from is a configuration error rather than a silent miss, which
// would leave the content ungoverned and read as if nothing were bound. An id
// the store gives no profile for is an *UnresolvedBindingError.
func fetchProfile(ctx context.Context, store Store, tier BindingTier, id string) (*VoiceProfile, error) {
	if store == nil {
		return nil, fmt.Errorf("voice profile %q is bound but no voice store was supplied to resolve it", id)
	}
	p, err := store.GetProfile(ctx, id)
	if err != nil || p == nil {
		return nil, &UnresolvedBindingError{Tier: tier, ID: id, Err: err}
	}
	return p, nil
}

// resolveChannel walks the inheritance chain to find the most specific channel
// key. An explicit rc.Channel (supplied at check time, e.g. `--channel`) wins,
// mirroring persona resolution.
func resolveChannel(rc ResolveContext) string {
	if rc.Channel != "" {
		return rc.Channel
	}
	if ch := rc.CollectionConfig[PropertyChannel]; ch != "" {
		return ch
	}
	if ch := rc.StreamProperties[PropertyChannel]; ch != "" {
		return ch
	}
	return rc.ProjectProperties[PropertyChannel]
}

// resolvePersona finds the most specific author persona key. An explicit
// rc.Persona (supplied at check time) wins; otherwise the collection, stream,
// and project scope maps are consulted in specificity order, mirroring channel
// resolution.
func resolvePersona(rc ResolveContext) string {
	if rc.Persona != "" {
		return rc.Persona
	}
	if p := rc.CollectionConfig[PropertyPersona]; p != "" {
		return p
	}
	if p := rc.StreamProperties[PropertyPersona]; p != "" {
		return p
	}
	return rc.ProjectProperties[PropertyPersona]
}

// ResolveProfile returns the most specific profile configuration for a given
// scope. It layers, in order, locale → channel → persona overrides on the base
// profile. A channel's or persona's tone and style replace the resolved ones,
// so a persona's win over a channel's.
func ResolveProfile(profile *VoiceProfile, loc model.LocaleID, channel, persona string) *VoiceProfile {
	if profile == nil {
		return nil
	}
	// Create a shallow copy
	resolved := *profile
	resolved.constraintScope = ConstraintScope{Locale: loc, Channel: channel, Persona: persona}
	resolved.plain, resolved.unnoted = nil, nil

	// Apply locale override
	if loc != "" {
		resolved.plain = ResolveProfile(profile, "", channel, persona)
		if override, ok := matchLocaleOverride(profile.Locales, loc); ok {
			override.apply(&resolved)
		}
	}

	// Apply channel override. Tone and style replace.
	if channel != "" {
		if override, ok := profile.Channels[channel]; ok {
			if override.Tone != nil {
				resolved.Tone = *override.Tone
			}
			if override.Style != nil {
				resolved.Style = *override.Style
			}
		}
	}

	// Apply persona override last. Tone/Style replace what a channel set
	// (persona wins over channel).
	if persona != "" {
		if override, ok := profile.Personas[persona]; ok {
			if override.Tone != nil {
				resolved.Tone = *override.Tone
			}
			if override.Style != nil {
				resolved.Style = *override.Style
			}
		}
	}

	if loc != "" {
		resolved.unnoted = withoutNotes(profile, loc, channel, persona)
	}
	return &resolved
}

// withoutNotes is the profile resolved as ResolveProfile resolves it, except for
// the cultural notes of the language, or nil when the language has none.
func withoutNotes(profile *VoiceProfile, loc model.LocaleID, channel, persona string) *VoiceProfile {
	override, ok := matchLocaleOverride(profile.Locales, loc)
	if !ok || strings.TrimSpace(override.CulturalNotes) == "" {
		return nil
	}
	override.CulturalNotes = ""
	c := *profile
	c.Locales = map[model.LocaleID]LocaleOverride{loc: override}
	resolved := ResolveProfile(&c, loc, channel, persona)
	resolved.Locales = profile.Locales
	return resolved
}

// apply puts what the override sets in place of the profile's own values.
func (o LocaleOverride) apply(p *VoiceProfile) {
	for _, f := range []struct {
		value string
		into  *string
	}{
		{o.Formality, &p.Tone.Formality},
		{o.Humor, &p.Tone.Humor},
		{o.PersonPOV, &p.Style.PersonPOV},
		{o.SentenceLength, &p.Style.SentenceLength},
		{o.Contractions, &p.Style.Contractions},
	} {
		if f.value != "" {
			*f.into = f.value
		}
	}
	if o.ActiveVoice != nil {
		p.Style.ActiveVoice = *o.ActiveVoice
	}
	if o.ProhibitedPatterns != nil {
		p.Style.ProhibitedPatterns = o.ProhibitedPatterns
	}
	if o.RequiredPatterns != nil {
		p.Style.RequiredPatterns = o.RequiredPatterns
	}
	if notes := strings.TrimSpace(o.CulturalNotes); notes != "" {
		p.Tone.Guidelines = joinSentences(p.Tone.Guidelines, notes)
	}
	if len(o.ExampleOverrides) > 0 {
		p.Examples = slices.Concat(p.Examples, o.ExampleOverrides)
	}
}

// joinSentences puts next after text, with a full stop between them where text
// has no closing punctuation.
func joinSentences(text, next string) string {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return next
	case strings.ContainsAny(text[len(text)-1:], ".!?:"):
		return text + " " + next
	default:
		return text + ". " + next
	}
}

// matchLocaleOverride finds the override whose key matches loc, tolerating
// BCP-47 formatting differences between the profile's keys and the requested
// locale. An exact key match wins first (cheap, and preserves any tag the
// author wrote verbatim); otherwise keys are compared in canonical form, so a
// profile keyed "pt-BR" still matches a "pt-br" lookup and "EN" matches "en".
// Region specificity is preserved — "en" never matches "en-US" — because
// canonicalization normalizes form, not granularity.
func matchLocaleOverride(overrides map[model.LocaleID]LocaleOverride, loc model.LocaleID) (LocaleOverride, bool) {
	if override, ok := overrides[loc]; ok {
		return override, true
	}
	want := locale.Normalize(loc)
	for key, override := range overrides {
		if locale.Normalize(key) == want {
			return override, true
		}
	}
	return LocaleOverride{}, false
}
