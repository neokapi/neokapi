package contextnav

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
)

// RecipeImpact resolves the governing context before and after a proposed
// change to a recipe (GovernanceResolver). The change is applied to an
// in-memory copy of the recipe, or for a term rule to the rules in memory, and
// the copy is discarded. A checkout passes its recipe and a hosted venue the
// recipe's governance document; each supplies Resolve over its own voice
// profiles and terms, so both predict one fingerprint.
type RecipeImpact struct {
	// Before is the recipe as it stands.
	Before *project.KapiProject
	// At is the instant governance resolves at, the run's clock.
	At time.Time
	// Resolve folds the governing context at a point of a recipe for a
	// language, with extra rules after the ones in force, into its
	// fingerprints. shadowed reports an extra rule whose term already had one.
	Resolve func(ctx context.Context, proj *project.KapiProject, point project.GovernancePoint, rc *project.ResolvedGovernance, locale string, extra []coreprofile.TermRule) (stamp coreprofile.Stamp, shadowed bool, err error)
	// VoiceNotHeld reports an error from Resolve as a voice the venue's store
	// does not hold, which a voice change names. Nil reports none.
	VoiceNotHeld func(error) bool
}

// governanceKey is everything the governing context at a point is resolved
// from: the governance the recipe resolves there, the coordinates of the point
// and the language. Two points that agree on it fold to one fingerprint, so a
// project's files are resolved once per distinct governance rather than once
// per file.
type governanceKey struct {
	profile, channel, voice, voiceField, termStore, coordinates, locale string
	// limit is the constraint at the point for the locale, which the
	// fingerprint folds in.
	limit string
	// extra marks the resolution that carries the change's added term rule.
	extra bool
}

// ResolveChange implements GovernanceResolver.
func (r RecipeImpact) ResolveChange(ctx context.Context, change Change, documents []DocumentRef) (*GovernanceDelta, error) {
	if r.Before == nil {
		return nil, ErrNotFound
	}
	after, err := ApplyChange(r.Before, change)
	if err != nil {
		return nil, err
	}
	locales := RecipeTargetLocales(r.Before)
	cache := map[governanceKey]coreprofile.Stamp{}
	ruleShadowed := false

	resolve := func(proj *project.KapiProject, isAfter bool, point project.GovernancePoint, locale string) (coreprofile.Stamp, error) {
		rc, err := proj.ResolveGovernanceFor(point)
		if err != nil {
			return coreprofile.Stamp{}, err
		}
		key := governanceKey{
			profile: rc.Profile, channel: rc.Channel, voice: VoiceName(rc.Voice), voiceField: rc.VoiceField,
			termStore: rc.TermStore, coordinates: coordinatesKey(proj.CoordinatesAt(point, rc)), locale: locale,
			limit: rc.Constraints.For(locale).Fingerprint(),
			extra: isAfter && change.AddsTermRuleAt(rc.Profile, locale),
		}
		if fp, ok := cache[key]; ok {
			return fp, nil
		}
		var extra []coreprofile.TermRule
		if key.extra {
			extra = []coreprofile.TermRule{change.TermRule()}
		}
		fp, shadowed, err := r.Resolve(ctx, proj, point, rc, locale, extra)
		if isAfter && change.Kind == ChangeVoice && r.VoiceNotHeld != nil && r.VoiceNotHeld(err) {
			return coreprofile.Stamp{}, fmt.Errorf("voice %q is not in the project's voice store (`kapi voice profiles` lists what is in it)", change.Voice)
		}
		if err != nil {
			return coreprofile.Stamp{}, err
		}
		ruleShadowed = ruleShadowed || shadowed
		cache[key] = fp
		return fp, nil
	}
	pair := func(point project.GovernancePoint, locale string) (FingerprintPair, error) {
		before, err := resolve(r.Before, false, point, locale)
		if err != nil {
			return FingerprintPair{}, err
		}
		then, err := resolve(after, true, point, locale)
		return FingerprintPair{Before: before.ContextFP, After: then.ContextFP, OwnBefore: before.OwnFP, OwnAfter: then.OwnFP}, err
	}

	delta := &GovernanceDelta{Locales: locales, Documents: map[string]map[string]FingerprintPair{}}
	byCollection := map[string]int{}
	for i, c := range r.Before.Collections {
		point := project.GovernancePoint{Collection: c.Name, At: r.At}
		cd := CollectionDelta{
			Collection:   project.CollectionLabel(c.Name),
			Before:       scopeGovernance(r.Before, point),
			After:        scopeGovernance(after, point),
			Fingerprints: map[string]FingerprintPair{},
		}
		for _, loc := range locales {
			fp, err := pair(point, loc)
			if err != nil {
				return nil, fmt.Errorf("resolve %s: %w", cd.Collection, err)
			}
			cd.Fingerprints[loc] = fp
		}
		byCollection[cd.Collection] = i
		delta.Collections = append(delta.Collections, cd)
	}
	for _, d := range documents {
		i, ok := byCollection[d.Collection]
		if !ok {
			continue
		}
		point := project.GovernancePoint{Path: d.Document, At: r.At}
		for _, loc := range locales {
			fp, err := pair(point, loc)
			if err != nil {
				return nil, fmt.Errorf("resolve %s: %w", d.Document, err)
			}
			if fp != delta.Collections[i].Fingerprints[loc] {
				if delta.Documents[d.Document] == nil {
					delta.Documents[d.Document] = map[string]FingerprintPair{}
				}
				delta.Documents[d.Document][loc] = fp
			}
		}
	}
	if ruleShadowed {
		delta.Notes = append(delta.Notes, fmt.Sprintf(
			"A rule for %q is already in force at some points. The first rule for a term wins, so the addition changes nothing there.", change.Term))
	}
	return delta, nil
}

// scopeGovernance names the point a collection resolves to under a recipe,
// and the voice bound there.
func scopeGovernance(proj *project.KapiProject, point project.GovernancePoint) ScopeGovernance {
	rc, err := proj.ResolveGovernanceFor(point)
	if err != nil {
		return ScopeGovernance{}
	}
	ref := rc.Ref()
	return ScopeGovernance{Point: PointKey(ref.Profile, ref.Channel), Voice: VoiceName(rc.Voice)}
}

// The separator and escape of a coordinates key (core/partjoin).
const (
	coordinatesSep byte = '|'
	coordinatesEsc byte = '~'
)

// coordinatesKey writes a point's coordinates as one comparable value, axis
// by axis in order.
func coordinatesKey(coords map[string]string) string {
	parts := make([]string, 0, 2*len(coords))
	for _, k := range slices.Sorted(maps.Keys(coords)) {
		parts = append(parts, k, coords[k])
	}
	return partjoin.Join(coordinatesSep, coordinatesEsc, parts...)
}

// RecipeTargetLocales is every target language a recipe declares, by default
// or on a collection or an item, in order of first declaration.
func RecipeTargetLocales(proj *project.KapiProject) []string {
	seen := map[model.LocaleID]bool{}
	out := []string{}
	add := func(locs []model.LocaleID) {
		for _, l := range locs {
			n := model.NormalizeLocale(l)
			if n == "" || seen[n] {
				continue
			}
			seen[n] = true
			out = append(out, string(n))
		}
	}
	add(proj.Defaults.TargetLanguages)
	for _, c := range proj.Collections {
		add(c.TargetLanguages)
		for _, item := range c.Content {
			add(item.TargetLanguages)
		}
	}
	return out
}

// ApplyChange applies a proposed move or voice change to an in-memory copy
// of a recipe. A term rule changes no recipe, and the recipe comes back as it
// is.
func ApplyChange(proj *project.KapiProject, change Change) (*project.KapiProject, error) {
	switch change.Kind {
	case ChangeMove:
		if _, err := proj.ResolveChannel(change.To); err != nil {
			return nil, fmt.Errorf("move %s: %w", change.Collection, err)
		}
		out := *proj
		out.Collections = slices.Clone(proj.Collections)
		for i, c := range out.Collections {
			if c.Name == change.Collection || project.CollectionLabel(c.Name) == change.Collection {
				out.Collections[i].Channel = change.To
				return &out, nil
			}
		}
		return nil, fmt.Errorf("move: kapi.yaml declares no collection %q", change.Collection)
	case ChangeVoice:
		binding := &project.VoiceBinding{Profile: change.Voice}
		if pack, ok := strings.CutPrefix(change.Voice, "pack:"); ok {
			binding = &project.VoiceBinding{Pack: pack}
		}
		out := *proj
		if change.Profile == DefaultsVoice {
			out.Defaults.Voice = binding
			return &out, nil
		}
		prof, ok := proj.Profiles[change.Profile]
		if !ok {
			return nil, fmt.Errorf("voice: kapi.yaml declares no profile %q (write %s=<voice> for defaults.voice)",
				change.Profile, DefaultsVoice)
		}
		prof.Voice = binding
		out.Profiles = maps.Clone(proj.Profiles)
		out.Profiles[change.Profile] = prof
		return &out, nil
	}
	return proj, nil
}
