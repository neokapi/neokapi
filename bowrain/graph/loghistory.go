package graph

import (
	"context"
	"errors"
	"fmt"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/governing"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	fwproject "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// ProjectContext is what the server resolves a project's governing context
// from: the recipe's governance document the last push carried, and the
// project's operation log, which the machines sharing the project pushed and
// the server's ledger writer recorded. The voice profiles and terms are folded
// out of the log at an instant (core/projector), as a checkout's stores are a
// projection of the same log, so the server and a checkout holding the same
// operations resolve one fingerprint.
type ProjectContext struct {
	Project *fwproject.KapiProject
	Log     projector.LogReader
	Key     workspace.ProjectKey
	// Source is the project's source language.
	Source model.LocaleID
	// Ledger reads the project's context operations, for the decision
	// context's list of what happened since.
	Ledger *contextop.Ledger
}

// Ready reports that the server holds both halves: a governance document and a
// log bound to a project key.
func (p ProjectContext) Ready() bool {
	return p.Project != nil && p.Log != nil && p.Key != ""
}

// resolver folds the log at an instant (the whole log for the zero instant)
// into the voice profiles, concepts, surface profiles and allowance a
// checkout's stores held then. The surface assets are attached to a copy of
// the project, since the decoded document is shared between requests.
func (p ProjectContext) resolver(ctx context.Context, at time.Time) (governing.Resolver, error) {
	assets, err := platstore.ContextAssetsAsOf(ctx, p.Log, p.Key, at)
	if err != nil {
		return governing.Resolver{}, err
	}
	voices, err := projector.VoiceProfilesAsOf(ctx, p.Log, p.Key, at)
	if err != nil {
		return governing.Resolver{}, fmt.Errorf("fold the voice writes: %w", err)
	}
	concepts, err := projector.ConceptsAsOf(ctx, p.Log, p.Key, at)
	if err != nil {
		return governing.Resolver{}, fmt.Errorf("fold the terms writes: %w", err)
	}
	return governing.Resolver{Project: p.Project.WithContextAssets(assets), Voices: governing.Profiles(voices), Concepts: concepts, Source: p.Source}, nil
}

// Fingerprint is the governing fingerprint in force now for a document's
// variant, folded from the whole log as the decision context folds it at a
// decision's instant (contextnav.DecisionContext). A decision that records it
// is reconstructed as made under the context it names, as long as the log has
// not moved since.
func (p ProjectContext) Fingerprint(ctx context.Context, document, variant string) (string, error) {
	in, err := logHistory{p}.GoverningAt(ctx, document, variant, time.Time{})
	if err != nil {
		return "", err
	}
	_, _, fingerprint := coreprofile.GovernanceContext(in.Voice, in.Rules, in.Limit)
	return fingerprint, nil
}

// Stamps is the stamp in force now for each block of a document's variant:
// the governance a block is drafted and judged under at its own points
// (governing.Resolver.Stamps), folded from the whole log as Fingerprint folds
// it. A block a recipe selector places at a point of its own is judged under
// that point's governance, as the checkout stamped it.
func (p ProjectContext) Stamps(ctx context.Context, document, variant string) (*coreprofile.PlacedStamps, error) {
	key, err := model.ParseEditionKey(variant)
	if err != nil {
		return nil, fmt.Errorf("read the variant %q: %w", variant, err)
	}
	r, err := p.resolver(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	return r.Stamps(ctx, fwproject.GovernancePoint{Path: document, At: time.Now().UTC()}, string(key.Locale))
}

// History reconstructs the governing context at an instant for the decision
// context (contextnav.ContextHistory).
func (p ProjectContext) History() contextnav.ContextHistory { return logHistory{p} }

type logHistory struct{ p ProjectContext }

func (h logHistory) GoverningAt(ctx context.Context, document, variant string, at time.Time) (*contextnav.GoverningInputs, error) {
	key, err := model.ParseEditionKey(variant)
	if err != nil {
		return nil, fmt.Errorf("read the decision's variant %q: %w", variant, err)
	}
	fold := at
	if at.IsZero() {
		at = time.Now().UTC()
	}
	r, err := h.p.resolver(ctx, fold)
	if err != nil {
		return nil, err
	}
	r.Past = !fold.IsZero()
	gc, err := r.At(ctx, fwproject.GovernancePoint{Path: document, At: at}, string(key.Locale), nil)
	if err != nil {
		return nil, err
	}
	rc := gc.Governance
	in := &contextnav.GoverningInputs{
		Point:       contextnav.PointKey(rc.Profile, rc.Channel),
		TermStore:   rc.TermStore,
		Voice:       gc.Voice,
		VoiceSource: gc.VoiceSource,
		Rules:       gc.Rules,
		Limit:       rc.Constraints.For(string(key.Locale)),
		Limits:      gc.Limits,
	}
	if rc.Fallback != nil {
		in.Fallback = rc.Fallback.String()
	}
	if !fold.IsZero() {
		in.Limits = append(in.Limits, "kapi.yaml is read as it was in the last push: its history is in version control, not the operation log.")
	}
	return in, nil
}

func (h logHistory) OperationsSince(ctx context.Context, since time.Time, limit int) ([]contextnav.Operation, int, error) {
	if h.p.Ledger == nil {
		return nil, 0, errors.New("navigation: no context ledger")
	}
	space := h.p.Project.AxisSpace()
	records, err := h.p.Ledger.WithAxes(func(workspace.ProjectKey) axis.Space { return space }).Records(ctx, contextop.Filter{
		Project: h.p.Key, Since: since, Subjects: true,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]contextnav.Operation, 0, min(len(records), limit))
	for _, r := range records[:min(len(records), limit)] {
		out = append(out, contextnav.Operation{
			ID: r.ID, Kind: string(r.Kind), Subject: r.Subject.Describe(),
			Actor: r.Actor.String(), Status: string(r.Status), At: r.At,
		})
	}
	return out, len(records), nil
}

// ConceptOperations lists the context operations on a concept's term rules,
// the newest first (contextnav.ConceptDecisionReader).
func (h logHistory) ConceptOperations(ctx context.Context, conceptID string, limit int) ([]contextnav.Operation, int, error) {
	if h.p.Ledger == nil {
		return nil, 0, errors.New("navigation: no context ledger")
	}
	space := h.p.Project.AxisSpace()
	records, err := h.p.Ledger.WithAxes(func(workspace.ProjectKey) axis.Space { return space }).Records(ctx, contextop.Filter{
		Project: h.p.Key, Subjects: true,
	})
	if err != nil {
		return nil, 0, err
	}
	concepts, err := projector.ConceptsAsOf(ctx, h.p.Log, h.p.Key, time.Time{})
	if err != nil {
		return nil, 0, fmt.Errorf("fold the terms writes: %w", err)
	}
	ops, total := contextnav.OperationsOnConcept(records, contextnav.ConceptOf(concepts, conceptID), limit)
	return ops, total, nil
}

// Impact resolves the governing context before and after a proposed change
// to the recipe (contextnav.GovernanceResolver), through the resolution a
// checkout's impact runs (contextnav.RecipeImpact), over the voice profiles
// and terms the whole log holds.
func (p ProjectContext) Impact(at time.Time) contextnav.GovernanceResolver {
	var memo *governing.Resolver
	return contextnav.RecipeImpact{
		Before: p.Project,
		At:     at,
		Resolve: func(ctx context.Context, proj *fwproject.KapiProject, point fwproject.GovernancePoint, _ *fwproject.ResolvedGovernance, locale string, extra []coreprofile.TermRule) (coreprofile.Stamp, bool, error) {
			if memo == nil {
				r, err := p.resolver(ctx, time.Time{})
				if err != nil {
					return coreprofile.Stamp{}, false, err
				}
				memo = &r
			}
			r := *memo
			r.Project = proj
			gc, err := r.At(ctx, point, locale, extra)
			if err != nil {
				return coreprofile.Stamp{}, false, err
			}
			return coreprofile.Stamp{ContextFP: gc.Fingerprint, OwnFP: gc.OwnFingerprint}, gc.Shadowed, nil
		},
		VoiceNotHeld: func(err error) bool { return errors.Is(err, governing.ErrVoiceProfileNotFound) },
	}
}
