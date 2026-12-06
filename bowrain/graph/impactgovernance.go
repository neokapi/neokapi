package graph

import (
	"context"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	fwproject "github.com/neokapi/neokapi/core/project"
)

// ImpactGovernance resolves the server's governing context before and after a
// proposed change, for an impact question (core/contextnav.Impact). It folds
// each collection's context through jobs.TranslateBinding, the binding an
// approval records its governing fingerprint through, so the fingerprint it
// predicts is the one an approval made after the change would record.
//
// It answers a project whose stream holds no governance document, or whose
// context holds no operation log; ProjectContext.Impact answers the rest. It
// evaluates an added term rule, and answers a move or a voice change as not
// evaluable rather than guessing what a recipe it has not received would
// resolve to.
type ImpactGovernance struct {
	Content platstore.ContentStore
	// Binding carries the project-wide half of the binding: the stores, the
	// project and the stream. The resolver sets the target language.
	Binding jobs.TranslateBinding
}

// ResolveChange implements contextnav.GovernanceResolver.
func (g ImpactGovernance) ResolveChange(ctx context.Context, change contextnav.Change, _ []contextnav.DocumentRef) (*contextnav.GovernanceDelta, error) {
	switch change.Kind {
	case contextnav.ChangeTermRule:
	case contextnav.ChangeMove, contextnav.ChangeVoice:
		return &contextnav.GovernanceDelta{Unsupported: fmt.Sprintf(
			"the server holds no governance document and operation log for this project, so it cannot apply a %s; push from a checkout of the project, or run `kapi context impact` there", change.Kind)}, nil
	default:
		return &contextnav.GovernanceDelta{Unsupported: fmt.Sprintf("the server cannot evaluate a %s change", change.Kind)}, nil
	}
	proj := g.Binding.Project
	if proj == nil {
		return nil, contextnav.ErrNotFound
	}
	stream := g.Binding.Stream
	if stream == "" {
		stream = "main"
	}
	collections, err := g.Content.ListCollections(ctx, g.Binding.ProjectID, stream)
	if err != nil {
		return nil, fmt.Errorf("impact: list collections: %w", err)
	}

	delta := &contextnav.GovernanceDelta{Locales: []string{}}
	seen := map[model.LocaleID]bool{}
	for _, l := range proj.TargetLanguages {
		if n := model.NormalizeLocale(l); n != "" && !seen[n] {
			seen[n] = true
			delta.Locales = append(delta.Locales, string(n))
		}
	}
	shadowed := false
	for _, col := range collections {
		if col == nil || col.Name == "" {
			continue
		}
		product := col.Context[fwproject.ProductAxis]
		point := contextnav.PointKey(product, col.Context[fwproject.ChannelAxis])
		cd := contextnav.CollectionDelta{
			Collection:   col.Name,
			Before:       contextnav.ScopeGovernance{Point: point},
			After:        contextnav.ScopeGovernance{Point: point},
			Fingerprints: map[string]contextnav.FingerprintPair{},
		}
		for _, loc := range delta.Locales {
			b := g.Binding
			b.Stream = stream
			b.TargetLocale = model.LocaleID(loc)
			fp := contextnav.FingerprintPair{Before: b.GoverningFingerprintAt(ctx, col, nil)}
			fp.After = fp.Before
			if change.AddsTermRuleAt(product, loc) {
				fp.After = b.GoverningFingerprintAt(ctx, col, []coreprofile.TermRule{change.TermRule()})
				shadowed = shadowed || !fp.Changed()
			}
			cd.Fingerprints[loc] = fp
		}
		delta.Collections = append(delta.Collections, cd)
	}
	if shadowed {
		delta.Notes = append(delta.Notes, fmt.Sprintf(
			"A rule for %q is already in force at some points. The first rule for a term wins, so the addition changes nothing there.", change.Term))
	}
	return delta, nil
}
