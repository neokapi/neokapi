package host

import (
	"context"
	"errors"
	"fmt"
	"github.com/neokapi/neokapi/core/constraint"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
)

// Impact over the local project (C-05, "Impact: freshness before a change").
// The question is answered by core/contextnav.Impact; this file supplies its
// two local sources: the governing context resolved before and after a
// proposed change, through the resolution the staleness gate compares
// against, and the ledger tallied by governing basis. The change is applied to
// an in-memory copy of the recipe (or, for a term rule, to the rules in
// memory) and the copy is discarded: nothing reaches the recipe file or a
// store.

// ContextImpact answers what a proposed change would do to the local
// project.
func (a *App) ContextImpact(ctx context.Context, cmd Command, change contextnav.Change) (*contextnav.ImpactAnswer, error) {
	src, done, err := a.ContextNavSources(ctx, cmd)
	defer done()
	if err != nil {
		return nil, err
	}
	return contextnav.Impact(ctx, src, change)
}

// impactResolver resolves the local governing context before and after a
// change (contextnav.GovernanceResolver).
type impactResolver struct {
	app    *App
	cmd    Command
	root   string
	before *project.KapiProject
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

func (r impactResolver) ResolveChange(ctx context.Context, change contextnav.Change, documents []contextnav.DocumentRef) (*contextnav.GovernanceDelta, error) {
	after, err := applyChange(r.before, change)
	if err != nil {
		return nil, err
	}
	store, release, err := r.app.VoiceLookupStore(r.cmd)
	if err != nil {
		return nil, err
	}
	defer release()

	a := r.app
	source := ResolveSourceLocale(a.SourceLang, r.before.Defaults.SourceLanguage)
	locales := recipeTargetLocales(r.before)
	cache := map[governanceKey]governingContext{}
	ruleShadowed := false

	// resolve folds the governing context at a point under one recipe.
	resolve := func(proj *project.KapiProject, isAfter bool, point project.GovernancePoint, locale string) (string, error) {
		rc, err := proj.ResolveGovernanceFor(point)
		if err != nil {
			return "", err
		}
		key := governanceKey{
			profile: rc.Profile, channel: rc.Channel, voice: voiceName(rc.Voice), voiceField: rc.VoiceField,
			termStore: rc.TermStore, coordinates: coordinatesKey(proj.CoordinatesAt(point, rc)), locale: locale,
			limit: rc.Constraints.For(locale).Fingerprint(),
			extra: isAfter && change.AddsTermRuleAt(rc.Profile, locale),
		}
		if g, ok := cache[key]; ok {
			return g.fingerprint, nil
		}
		var extra []coreprofile.TermRule
		if key.extra {
			extra = []coreprofile.TermRule{change.TermRule()}
		}
		g, res, err := a.governingContextAt(ctx, r.cmd, proj, r.root, store, source, point, rc, locale, extra)
		if isAfter && change.Kind == contextnav.ChangeVoice && errors.Is(err, ErrVoiceProfileNotFound) {
			return "", fmt.Errorf("voice %q is not in the project's voice store (`kapi voice profiles` lists what it holds)", change.Voice)
		}
		if err != nil {
			return "", err
		}
		ruleShadowed = ruleShadowed || res.extraShadowed
		cache[key] = g
		return g.fingerprint, nil
	}
	pair := func(point project.GovernancePoint, locale string) (contextnav.FingerprintPair, error) {
		before, err := resolve(r.before, false, point, locale)
		if err != nil {
			return contextnav.FingerprintPair{}, err
		}
		afterFP, err := resolve(after, true, point, locale)
		return contextnav.FingerprintPair{Before: before, After: afterFP}, err
	}

	delta := &contextnav.GovernanceDelta{Locales: locales, Documents: map[string]map[string]contextnav.FingerprintPair{}}
	byCollection := map[string]int{}
	for i, c := range r.before.Collections {
		point := a.GovernancePointFor(c.Name, "")
		cd := contextnav.CollectionDelta{
			Collection:   project.CollectionLabel(c.Name),
			Before:       scopeGovernance(r.before, point),
			After:        scopeGovernance(after, point),
			Fingerprints: map[string]contextnav.FingerprintPair{},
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
		point := a.GovernancePointFor("", d.Document)
		for _, loc := range locales {
			fp, err := pair(point, loc)
			if err != nil {
				return nil, fmt.Errorf("resolve %s: %w", d.Document, err)
			}
			if fp != delta.Collections[i].Fingerprints[loc] {
				if delta.Documents[d.Document] == nil {
					delta.Documents[d.Document] = map[string]contextnav.FingerprintPair{}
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

// governingResolution is what resolving a governing context found out on the
// way.
type governingResolution struct {
	// extraShadowed reports that an extra rule's term already had a rule.
	extraShadowed bool
}

// governingContextAt folds the governing context at a point, for a language:
// the voice the resolved governance binds and the term rules that hold there,
// through profile.GovernanceContext, the function every producer stamps with.
// The staleness gate and an impact question both resolve through it, so the
// fingerprint an impact predicts is the one the gate would compute after the
// change. extra rules follow the ones in force, as a newly added rule would.
func (a *App) governingContextAt(ctx context.Context, cmd Command, proj *project.KapiProject, root string, store coreprofile.Store, source string, point project.GovernancePoint, rc *project.ResolvedGovernance, locale string, extra []coreprofile.TermRule) (governingContext, governingResolution, error) {
	var res governingResolution
	p, _, found, err := a.resolveVoiceForGovernance(ctx, root, store, rc, VoiceResolveOptions{Store: store, Point: point})
	if err != nil {
		return governingContext{}, res, err
	}
	if !found {
		p = nil
	}
	var rules []coreprofile.TermRule
	if proj != nil {
		rules, err = a.resolveTermRulesIn(cmd, proj, root, source, locale, point)
	} else {
		// No recipe in hand: the terms resolve the way a command outside a
		// loaded project resolves them.
		rules, err = a.resolveTermRules(cmd, source, locale, point)
	}
	if err != nil {
		return governingContext{}, res, err
	}
	if len(extra) > 0 {
		inForce := coreprofile.TermRuleMap(rules)
		for _, e := range extra {
			if _, ok := inForce[e.Term]; ok {
				res.extraShadowed = true
			}
		}
		rules = append(slices.Clone(rules), extra...)
	}
	// The constraint in force at the point, resolved for the locale, as the
	// flow's bindings hand it to every producer (resolveBindingParts).
	var limit constraint.Limit
	if rc != nil {
		limit = rc.Constraints.For(locale)
	}
	id, version, fingerprint := coreprofile.GovernanceContext(p, rules, limit)
	return governingContext{fingerprint: fingerprint, profileID: id, profileVersion: version}, res, nil
}

// scopeGovernance names the point a collection resolves to under a recipe,
// and the voice bound there.
func scopeGovernance(proj *project.KapiProject, point project.GovernancePoint) contextnav.ScopeGovernance {
	rc, err := proj.ResolveGovernanceFor(point)
	if err != nil {
		return contextnav.ScopeGovernance{}
	}
	ref := rc.Ref()
	return contextnav.ScopeGovernance{Point: contextnav.PointKey(ref.Profile, ref.Channel), Voice: voiceName(rc.Voice)}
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

// recipeTargetLocales is every target language the recipe declares, by
// default or on a collection or an item, in order of first declaration.
func recipeTargetLocales(proj *project.KapiProject) []string {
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

// applyChange returns a copy of the recipe with a move or a voice change
// applied. The recipe it was given is left as it was, and so is the file it
// was read from. A term rule changes no recipe field, and returns the recipe
// itself.
func applyChange(proj *project.KapiProject, change contextnav.Change) (*project.KapiProject, error) {
	switch change.Kind {
	case contextnav.ChangeMove:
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
		return nil, fmt.Errorf("move: the recipe declares no collection %q", change.Collection)
	case contextnav.ChangeVoice:
		binding := &project.VoiceBinding{Profile: change.Voice}
		if pack, ok := strings.CutPrefix(change.Voice, "pack:"); ok {
			binding = &project.VoiceBinding{Pack: pack}
		}
		out := *proj
		if change.Profile == contextnav.DefaultsVoice {
			out.Defaults.Voice = binding
			return &out, nil
		}
		prof, ok := proj.Profiles[change.Profile]
		if !ok {
			return nil, fmt.Errorf("voice: the recipe declares no profile %q (write %s=<voice> for defaults.voice)",
				change.Profile, contextnav.DefaultsVoice)
		}
		prof.Voice = binding
		out.Profiles = maps.Clone(proj.Profiles)
		out.Profiles[change.Profile] = prof
		return &out, nil
	}
	return proj, nil
}

// ledgerTallies tallies the local ledger by governing basis for impact
// (contextnav.ApprovalIndex).
type ledgerTallies struct {
	work *state.WorkStore
	proj *project.KapiProject
}

func (l ledgerTallies) GoverningTallies(ctx context.Context) (contextnav.GoverningTallies, error) {
	rows, err := l.work.GoverningTallies(ctx)
	if err != nil {
		return contextnav.GoverningTallies{}, err
	}
	paths, err := l.work.DocumentPaths(ctx)
	if err != nil {
		return contextnav.GoverningTallies{}, err
	}
	type key struct{ document, locale, basis string }
	index := map[key]int{}
	collections := map[string]string{}
	out := contextnav.GoverningTallies{Drafts: true}
	for _, r := range rows {
		approved := r.ReviewState == ReviewDecisionApproved
		draft := r.ReviewState == "" && r.Basis != ""
		if !approved && !draft {
			// A rejection or another verdict vouches for nothing the gate
			// grades here: the draft that answers it carries its own stamp.
			continue
		}
		document := paths[r.Scope]
		if document == "" {
			document = r.Scope
		}
		k := key{document: document, locale: string(r.Variant.Locale), basis: r.Basis}
		i, ok := index[k]
		if !ok {
			coll, seen := collections[document]
			if !seen {
				coll = project.CollectionLabel(l.proj.CollectionForPath(document))
				collections[document] = coll
			}
			i = len(out.Rows)
			index[k] = i
			out.Rows = append(out.Rows, contextnav.GoverningTally{
				Collection: coll, Document: document, Locale: k.locale, Basis: r.Basis,
			})
		}
		if approved {
			out.Rows[i].Approvals += r.Count
		} else {
			out.Rows[i].Drafts += r.Count
		}
	}
	return out, nil
}
