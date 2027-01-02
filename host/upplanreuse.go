package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/tool"
)

// planReuse puts the drafting step's reuse question to the plan (#2369).
//
// A pass serves a block from the project block store instead of a provider
// when the store holds a translation of that exact source, made under the
// producer's current configuration fingerprint and the governing context in
// force (blockstore.TargetOverlay.ReusableFor). The configuration fingerprint
// is assembled inside the producer from everything it was built with, so the
// plan does not reconstruct it: it builds the flow's producers the way a pass
// builds them, for the locale and governance point each unit sits at, and asks
// each producer directly (tool.StoredTargetReuser). One function answers for
// the run and for the plan, so the two cannot drift.
//
// The chain is built once per (locale, point) and reads nothing but the store
// and the content memory. Building it calls no provider: a producer resolves
// its configuration at construction and calls out only when handed a block.
type planReuse struct {
	app        *App
	cmd        Command
	pctx       *project.ProjectContext
	projectDir string
	fl         upPlanFlow
	store      blockstore.Store
	bindings   *localeBindings
	// producers caches each (locale, point)'s reusers, and the ones of each file
	// with rejected translations by its path as well. A nil entry is a chain that
	// could not be built, whose units stay priced as provider work.
	producers map[[6]string][]tool.StoredTargetReuser
	cleanups  []func()
}

// newPlanReuse prepares the reuse question for a plan, or returns nil when
// there is nothing to ask: no store on disk (a dry run creates none, and an
// absent store holds no drafts), or a flow with no drafting step.
func (a *App) newPlanReuse(ctx context.Context, basis upPlanBasis, proj *project.KapiProject, fl upPlanFlow) *planReuse {
	if basis.store == nil || !fl.Drafts || fl.Spec == nil || basis.projectPath == "" {
		return nil
	}
	cmd, err := a.unitCommand(ctx, basis.projectPath)
	if err != nil {
		return nil
	}
	abs, err := filepath.Abs(basis.projectPath)
	if err != nil {
		abs = basis.projectPath
	}
	return &planReuse{
		app:        a,
		cmd:        cmd,
		pctx:       project.NewProjectContext(proj, basis.projectPath),
		projectDir: filepath.Dir(abs),
		fl:         fl,
		store:      basis.store,
		bindings:   a.newLocaleBindings(cmd, proj, basis.projectPath),
		producers:  map[[6]string][]tool.StoredTargetReuser{},
	}
}

// reuses reports whether a drafting producer of the flow would serve the stored
// target for b rather than call a provider. It is false for a chain that could not
// be built. A store that cannot be read is an error.
//
// older reports that the stored target is an AI translation made with an older
// prompt contract that a producer would serve if it were kept, whatever the
// run's policy for those is (tool.OlderPromptReuser).
//
// replaced is the translation the run replaces, where the file has one that
// needs a new one. A stored copy of it is not reused.
//
// feedback is the review feedback on the unit's file, as the producers get it. A draft made after a rejection is
// stored with it, so a producer without it would serve the rejected draft.
//
// wording is the stamp of the stored translation (blockstore.TranslationStamp),
// set where a producer would serve it.
func (p *planReuse) reuses(ctx context.Context, u VerifyUnit, b *model.Block, feedback tool.ReviewFeedback, replaced []model.Run) (reused, older bool, wording string, err error) {
	if p == nil {
		return false, false, "", nil
	}
	// A run binds the source file to each call, and a producer reads the text's
	// earlier version and its rejections by that file.
	ctx = blockstore.WithSourceRel(ctx, blockstore.SourceNamespace(u.ProjectRoot, u.SourcePath))
	stored, ok, err := p.storedTarget(ctx, u, b)
	if err != nil || !ok || len(replaced) > 0 && stored.CopiedFrom(replaced) {
		return false, false, "", err
	}
	for _, r := range p.producersFor(u, feedback) {
		if o, ok := r.(tool.OlderPromptReuser); ok && !older {
			_, older = o.OlderPromptContract(ctx, b, stored)
		}
		reused = reused || r.ReusesStoredTarget(ctx, b, stored)
	}
	if reused {
		wording = blockstore.SourceStamp(stored.TargetText())
	}
	return reused, older, wording, nil
}

// storedTarget reads the overlay the store holds for one block of a unit, as
// the producer will read it. A payload the producer cannot decode is one it
// re-drafts over, so it reads as no stored target here too.
func (p *planReuse) storedTarget(ctx context.Context, u VerifyUnit, b *model.Block) (blockstore.TargetOverlay, bool, error) {
	var none blockstore.TargetOverlay
	kind, key, ok := storedTargetKey(u, b)
	if !ok {
		return none, false, nil
	}
	sess, err := p.store.Begin(ctx)
	if err != nil {
		return none, false, fmt.Errorf("read the stored targets for %s: %w", u.Locale, err)
	}
	defer sess.Close()
	o, err := sess.GetOverlay(kind, key)
	if err != nil {
		if errors.Is(err, blockstore.ErrNotFound) {
			return none, false, nil
		}
		return none, false, fmt.Errorf("read %s overlay for block %s of %s: %w", kind, blockKey(b), u.DisplayPath, err)
	}
	if len(o.Payload) == 0 {
		return none, false, nil
	}
	var stored blockstore.TargetOverlay
	if err := json.Unmarshal(o.Payload, &stored); err != nil {
		return none, false, nil
	}
	return stored, true, nil
}

// producersFor returns the drafting producers built for the unit's locale at
// its governance point, under the redaction policy that governs its file and
// with the review feedback on it, building them on first ask.
func (p *planReuse) producersFor(u VerifyUnit, feedback tool.ReviewFeedback) []tool.StoredTargetReuser {
	point := p.app.unitGovernancePoint(p.projectDir, u)
	redaction := p.pctx.Project.RedactionForPath(redactionPath(p.projectDir, u.SourcePath))
	key := [6]string{u.Locale, point.Profile, point.Collection, point.Path, redaction.At}
	if len(feedback) > 0 {
		key[5] = u.SourcePath
	}
	if r, ok := p.producers[key]; ok {
		return r
	}
	r := p.build(u.Locale, point, redaction, feedback)
	p.producers[key] = r
	return r
}

// build assembles the flow's tool chain for one locale at one governance point as
// a pass does, with buildProjectFlowTools over the same spec. The worker has the
// bindings of the point for that locale, and the redaction policy and the review
// feedback of the unit's file. build returns the producers that can reuse a stored
// target.
//
// A chain that cannot be built answers nothing, and the units it would have
// served stay priced as provider work. The run could not start there either,
// and the ceiling is the honest figure until it can.
func (p *planReuse) build(locale string, point project.GovernancePoint, redaction project.ResolvedRedaction, feedback tool.ReviewFeedback) []tool.StoredTargetReuser {
	b, err := p.bindings.at(point, locale)
	if err != nil {
		return nil
	}
	worker := p.app.convergeWorker(locale, nil)
	worker.ProjectContext = p.pctx
	worker.ProjectBindings = b
	worker.flowRedaction = &redaction
	worker.flowReviewFeedback = tool.ReviewFeedbackGrant{Units: feedback}
	rCtx := flow.ResourceContext{ProjectDir: p.projectDir, SourceLocale: worker.SourceLang, TargetLocale: locale}
	tools, cleanup, err := worker.buildProjectFlowTools(p.cmd, p.fl.Name, p.fl.Spec, &rCtx, nil)
	if cleanup != nil {
		p.cleanups = append(p.cleanups, cleanup)
	}
	if err != nil {
		return nil
	}
	var out []tool.StoredTargetReuser
	for _, t := range tools {
		if r, ok := t.(tool.StoredTargetReuser); ok {
			out = append(out, r)
		}
	}
	return out
}

// close releases what building the chains opened. Safe on a nil receiver, so a
// plan with nothing to ask defers it all the same.
func (p *planReuse) close() {
	if p == nil {
		return
	}
	for _, fn := range p.cleanups {
		fn()
	}
	p.cleanups = nil
}
