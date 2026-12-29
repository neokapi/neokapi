package host

import (
	"context"
	"errors"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/governing"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
)

// Impact over the local project (the freshness and the composite ref AD, "Impact: freshness before a change").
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
// change (contextnav.GovernanceResolver), through contextnav.RecipeImpact over
// this project's voice store and terms.
type impactResolver struct {
	app    *App
	cmd    Command
	root   string
	before *project.KapiProject
}

func (r impactResolver) ResolveChange(ctx context.Context, change contextnav.Change, documents []contextnav.DocumentRef) (*contextnav.GovernanceDelta, error) {
	store, release, err := r.app.VoiceLookupStore(r.cmd)
	if err != nil {
		return nil, err
	}
	defer release()
	a := r.app
	source := ResolveSourceLocale(a.SourceLang, r.before.Defaults.SourceLanguage)
	return contextnav.RecipeImpact{
		Before: r.before,
		At:     a.GovernanceInstant(),
		Resolve: func(ctx context.Context, proj *project.KapiProject, point project.GovernancePoint, rc *project.ResolvedGovernance, locale string, extra []coreprofile.TermRule) (coreprofile.Stamp, bool, error) {
			g, res, err := a.governingContextAt(ctx, r.cmd, proj, r.root, store, source, point, rc, locale, extra)
			return coreprofile.Stamp{ContextFP: g.fingerprint, OwnFP: g.own}, res.extraShadowed, err
		},
		VoiceNotHeld: func(err error) bool { return errors.Is(err, ErrVoiceProfileNotFound) },
	}.ResolveChange(ctx, change, documents)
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
	// The constraint in force at the point, resolved for the locale, as the
	// flow's bindings hand it to every producer, folded with the voice and the
	// rules as every venue folds them (governing.Fingerprint).
	stamp, shadowed := governing.Fingerprint(p, rules, extra, rc, locale)
	res.extraShadowed = shadowed
	return governingContext{fingerprint: stamp.ContextFP, own: stamp.OwnFP, profileID: stamp.ProfileID, profileVersion: stamp.ProfileVersion}, res, nil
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
