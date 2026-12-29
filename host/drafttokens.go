package host

import (
	"context"
	"path/filepath"
	"slices"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/tool"
)

// draftTokens counts the tokens that the requests of a flow's AI translation
// bill, for a surface that prices a run without making one. The translation
// step counts them itself (aitools.RequestTokens), built with the settings and
// the voice a run gives it.
type draftTokens struct {
	app        *App
	cmd        Command
	pctx       *project.ProjectContext
	recipe     string
	projectDir string
	step       flow.FlowStep
	redacted   bool // a step before it redacts the blocks
	bindings   *localeBindings
	// steps has the step built for each locale at each governance point. A nil
	// entry is a step that calls no AI, or one that a run cannot build either.
	steps map[draftPlace]*aitools.AITranslateTool
}

type draftPlace struct {
	point  project.GovernancePoint
	locale string
}

// newDraftTokens prepares the count for a flow. It returns nil for a flow with
// no translation step.
func (a *App) newDraftTokens(ctx context.Context, proj *project.KapiProject, recipe string, fl upPlanFlow) *draftTokens {
	if !fl.Drafts || fl.Spec == nil || recipe == "" {
		return nil
	}
	i := slices.IndexFunc(fl.Spec.Steps, func(s flow.FlowStep) bool {
		return isTranslateTool(s.Tool, a.ToolReg.Schema(registry.ToolID(s.Tool)))
	})
	if i < 0 {
		return nil
	}
	// The count is a read: a project without a store stays without one.
	cmd, err := a.unitCommand(withExistingStoresOnly(ctx), recipe)
	if err != nil {
		return nil
	}
	abs, err := filepath.Abs(recipe)
	if err != nil {
		abs = recipe
	}
	return &draftTokens{
		app: a, cmd: cmd, recipe: recipe, projectDir: filepath.Dir(abs), step: fl.Spec.Steps[i],
		redacted: slices.ContainsFunc(fl.Spec.Steps[:i], func(s flow.FlowStep) bool { return s.Tool == redactTool }),
		pctx:     project.NewProjectContext(proj, recipe),
		bindings: a.newLocaleBindings(cmd, proj, recipe),
		steps:    map[draftPlace]*aitools.AITranslateTool{},
	}
}

// translateStep returns the flow's AI translation as a run builds it for the
// locale at the point, or nil when the step calls no AI.
func (d *draftTokens) translateStep(point project.GovernancePoint, locale string) *aitools.AITranslateTool {
	at := draftPlace{point: point, locale: locale}
	step, ok := d.steps[at]
	if !ok {
		step = d.build(point, locale)
		d.steps[at] = step
	}
	return step
}

// count returns a counter for the requests of the step at the point, or nil
// when it calls no AI.
func (d *draftTokens) count(point project.GovernancePoint, locale string) *aitools.RequestTokens {
	step := d.translateStep(point, locale)
	if step == nil {
		return nil
	}
	requests := step.CountRequests(0)
	requests.Redacted = d.redacted
	return requests
}

func (d *draftTokens) build(point project.GovernancePoint, locale string) *aitools.AITranslateTool {
	b, err := d.bindings.at(point, locale)
	if err != nil {
		// A project without a store has no terms to read. The count leaves the
		// terms out, so the rest of the bindings is enough.
		if b, err = d.app.resolveBindingParts(d.cmd, d.pctx.Project, d.recipe, point, locale); err != nil {
			return nil
		}
		if b != nil {
			// The run warns about a voice or terms it goes ahead without.
			b.warnings = nil
		}
	}
	worker := d.app.convergeWorker(locale, nil)
	worker.ProjectContext = d.pctx
	worker.ProjectBindings = b
	rCtx := flow.ResourceContext{ProjectDir: d.projectDir, SourceLocale: worker.SourceLang, TargetLocale: locale}
	// Without a command the step gets no content memory, which the count does
	// not read and which only a project with a store has.
	t, cleanup, err := worker.toolFromStep(d.step, nil, &rCtx, flowPolicies{})
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return nil
	}
	ai, _ := t.(*aitools.AITranslateTool)
	return ai
}

// navDrafting counts the tokens of the requests that the project's flow drafts a
// collection with (contextnav.Sources.Drafting). It reads the flow on the first
// call, since most navigation never prices anything.
func (a *App) navDrafting(proj *project.KapiProject, recipe string) func(context.Context, string, string) (contextnav.DraftCounter, error) {
	var d *draftTokens
	read := false
	return func(ctx context.Context, collection, locale string) (contextnav.DraftCounter, error) {
		if !read {
			read = true
			// A run cannot use a flow that does not resolve either, so there is
			// nothing to count for it.
			if fl, err := a.resolveUpPlanFlow(proj, filepath.Dir(recipe), nil, nil); err == nil {
				d = a.newDraftTokens(ctx, proj, recipe, fl)
			}
		}
		if d == nil {
			return nil, nil
		}
		if requests := d.count(a.GovernancePointFor(collection, ""), locale); requests != nil {
			return requests, nil
		}
		return nil, nil
	}
}

// forUnit counts the blocks of one file in one language. blocks is the file in
// its order.
func (d *draftTokens) forUnit(u VerifyUnit, blocks []*model.Block) *unitTokens {
	return &unitTokens{of: d, unit: u, blocks: blocks, drafts: map[*model.Block]bool{}}
}

// unitTokens counts the tokens that drafting texts of one unit bills. Where the
// step calls no AI, as with machine translation, it counts the source alone.
type unitTokens struct {
	of     *draftTokens
	unit   VerifyUnit
	blocks []*model.Block
	drafts map[*model.Block]bool
}

// add counts the draft of one block of the file.
func (c *unitTokens) add(b *model.Block) { c.drafts[b] = true }

// total builds the step only for a unit with a block to draft, so the others cost
// nothing.
func (c *unitTokens) total() int {
	if len(c.drafts) == 0 {
		return 0
	}
	if c.of != nil {
		if requests := c.of.count(c.of.app.unitGovernancePoint(c.of.projectDir, c.unit), c.unit.Locale); requests != nil {
			for _, b := range c.blocks {
				if c.drafts[b] {
					requests.Add(c.unit.SourcePath, b)
				} else {
					// The run has a translation of it: the file's, or one from the
					// content memory or the block store.
					requests.Pass(c.unit.SourcePath, b, true)
				}
			}
			return requests.Total()
		}
	}
	source := 0
	for b := range c.drafts {
		source += tool.EstimateTokens(b.SourceText())
	}
	return source
}
