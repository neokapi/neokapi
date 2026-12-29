package backend

// AI in review (issue #1077, phase 3): per-unit AI actions (fix findings,
// retranslate with instruction, explain) and the batch AI pre-review. Provider
// calls happen ONLY inside these explicitly-invoked methods; queue listing
// and unit loading never touch a provider. All provider configuration resolves
// exactly like the flow runner's: the shared ai.provider/ai.model defaults plus
// the desktop credential store, so "the model that runs your flows" is the
// model that reviews. The pre-review only annotates: a model's score never
// establishes a unit, which takes a person.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/credentials"
	"github.com/neokapi/neokapi/host/reviewdeck"
)

// Review AI actions.
const (
	ReviewAIFixFindings = "fix-findings"
	ReviewAIRetranslate = "retranslate"
	ReviewAIExplain     = "explain"
)

// ReviewAIActionResult is the outcome of one per-unit AI action. Fix/retranslate
// return a PROPOSED target only. Nothing is written until the reviewer accepts
// the proposal, which the Review page sends as a set_content through Apply;
// explain returns text.
type ReviewAIActionResult struct {
	// ProposedTarget is the proposal as a reader reads it.
	ProposedTarget string `json:"proposed_target,omitempty"`
	// ProposedEdit is the proposal in the placeholder form a read shows, each
	// inline code an <x id="…"/> naming the code the translation holds, so a
	// set_content of it keeps every code the proposal kept.
	ProposedEdit string `json:"proposed_edit,omitempty"`
	// ChangedValues are the numbers and dates of the translation that the
	// proposal changes (check.ChangedValues).
	ChangedValues []check.ValueChange `json:"changed_values,omitzero"`
	Explanation   string              `json:"explanation,omitempty"`
	// Exchanges are the LLM calls this action made: the messages sent, the
	// schema constraining the output, the reply and the token usage. A reviewer
	// asked to accept a proposed translation can see what the model was told
	// before deciding, rather than judging an answer whose question is hidden.
	Exchanges []AIActivityEntry `json:"exchanges,omitempty"`
}

// ReviewAIAction runs one AI action for a review-queue unit, addressed by
// (locale, file, key) exactly as the queue lists it:
//
//   - fix-findings: a one-block translate invocation whose instruction carries
//     the unit's current check findings (and any fresh AI-review findings) as
//     constraints, and the model produces a corrected translation.
//   - retranslate: a one-block translate invocation with the reviewer's
//     instruction verbatim.
//   - explain: a one-block run of the ai review tool; the structured result
//     ({score, findings}) is rendered as explanation text. Read-only.
//
// The provider is the SAME one the desktop flow runner resolves (shared
// ai.provider/ai.model defaults + credential store); with none configured a
// friendly error tells the user to choose one in App settings.
func (a *App) ReviewAIAction(tabID, locale, file, key, action, instruction string) (*ReviewAIActionResult, error) {
	a.actionUsed("ai_help")
	canon, lerr := requireLocale(locale)
	if lerr != nil {
		return nil, lerr
	}
	locale = string(canon)
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil, fmt.Errorf("project tab %q not found", tabID)
	}
	if op.Project == nil || op.Path == "" {
		return nil, errors.New("project has no kapi.yaml loaded")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	rf, tgtPath, err := a.findReviewSource(op, locale, file)
	if err != nil {
		return nil, err
	}
	blocks, byKey, err := a.reviewUnitBlocks(ctx, op, rf, tgtPath, locale)
	if err != nil {
		return nil, err
	}
	b, ok := byKey[key]
	if !ok {
		return nil, fmt.Errorf("block %q not found in %s", key, file)
	}

	loc := model.LocaleID(locale)
	sourceLang := string(project.NewProjectContext(op.Project, op.Path).SourceLocale)

	// Everything below runs under a scope, so the session's activity log can
	// attribute each call to the unit it was about. The mark is taken before the
	// call so this action can collect exactly its own exchanges afterwards.
	ctx = withAIScope(ctx, AIActivityScope{
		Surface: "review", Action: action, Locale: locale, File: file, Key: key,
	})
	mark := a.aiActivity.lastID()

	// The unit's own point: what governs this file sets the voice, the
	// terminology and the tool presets every action below is built with.
	unit := host.UnitRef{Collection: rf.Collection, Path: rf.Relative, TargetLang: locale}

	var res *ReviewAIActionResult
	switch action {
	case ReviewAIExplain:
		res, err = a.reviewAIExplain(ctx, op, unit, b, sourceLang)
	case ReviewAIFixFindings:
		findings := a.currentUnitFindings(ctx, op, rf, blocks, b, loc, sourceLang, key)
		instruction = reviewdeck.FixInstruction(b.TargetText(loc), "", findings, instruction)
		res, err = a.reviewAIPropose(ctx, op, unit, b, sourceLang, instruction)
	case ReviewAIRetranslate:
		if strings.TrimSpace(instruction) == "" {
			return nil, errors.New("retranslate needs an instruction. Tell the model what to change")
		}
		res, err = a.reviewAIPropose(ctx, op, unit, b, sourceLang, instruction)
	default:
		return nil, fmt.Errorf("unknown review AI action %q: expected %s, %s, or %s",
			action, ReviewAIFixFindings, ReviewAIRetranslate, ReviewAIExplain)
	}
	if err != nil {
		// A translate step is built without its key and reports a missing one
		// on its first call, so a run error gets the rewrite a build error does.
		return nil, friendlyAIProviderError(err)
	}
	res.Exchanges = a.aiActivity.since(mark)
	return res, nil
}

// reviewAIPropose runs a one-block translate invocation and returns the
// produced target as a proposal, through reviewdeck.ProposeRewrite, which the fix
// candidates of every surface run. Nothing touches the target file.
func (a *App) reviewAIPropose(ctx context.Context, op *openProject, unit host.UnitRef, b *model.Block, sourceLang, instruction string) (*ReviewAIActionResult, error) {
	tl, release, err := a.newReviewAITool(ctx, op, "translate", unit, map[string]any{
		"source_locale": sourceLang,
		"instruction":   instruction,
		// One block, one call: the single-block path renders the instruction
		// via TranslateRequest.Directives.
		"batch_size": 1,
	})
	if err != nil {
		return nil, err
	}
	defer release()
	target := model.LocaleID(unit.TargetLang)
	runs, err := reviewdeck.ProposeRewrite(ctx, tl, b, target)
	if err != nil {
		return nil, err
	}
	res := &ReviewAIActionResult{
		ProposedTarget: model.RunsText(runs),
		ProposedEdit:   model.RunsEditText(runs),
	}
	if draft := b.TargetRuns(target); len(draft) > 0 {
		res.ChangedValues = check.ChangedValues(draft, runs, target)
	}
	return res, nil
}

// reviewAIExplain runs the ai review tool over the block and renders its
// structured result as explanation text (score + findings). Read-only: the
// review lands in block properties on an in-memory copy.
func (a *App) reviewAIExplain(ctx context.Context, op *openProject, unit host.UnitRef, b *model.Block, sourceLang string) (*ReviewAIActionResult, error) {
	tl, release, err := a.newReviewAITool(ctx, op, "review", unit, map[string]any{"source_locale": sourceLang})
	if err != nil {
		return nil, err
	}
	defer release()
	if err := runReviewAITool(ctx, tl, b); err != nil {
		return nil, fmt.Errorf("ai explain: %w", err)
	}
	payload := b.Properties["review"]
	if payload == "" {
		return nil, errors.New("the model returned no review for this block")
	}
	if res, perr := aitools.ParseReviewResult(payload); perr == nil {
		return &ReviewAIActionResult{Explanation: renderReviewExplanation(res)}, nil
	}
	// Lenient fallback: prose-style model output is the explanation.
	return &ReviewAIActionResult{Explanation: payload}, nil
}

// renderReviewExplanation formats a structured review result as reviewer-facing
// text.
func renderReviewExplanation(res *aitools.ReviewResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Score: %d/100\n", res.Score)
	if len(res.Findings) == 0 {
		sb.WriteString("No issues found.")
		return sb.String()
	}
	for _, f := range res.Findings {
		fmt.Fprintf(&sb, "• [%s] %s", f.Severity, f.Message)
		if f.Suggestion != "" {
			fmt.Fprintf(&sb, " (suggestion: %s)", f.Suggestion)
		}
		sb.WriteString("\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// currentUnitFindings gathers the unit's current findings for the fix-findings
// instruction: the deterministic check findings (the ChecksPanel checkset) plus
// any fresh AI-review findings recorded in the state store.
func (a *App) currentUnitFindings(ctx context.Context, op *openProject, rf project.ResolvedFile, blocks []*model.Block, b *model.Block, loc model.LocaleID, sourceLang, key string) []string {
	var lines []string
	collection, relPath := rf.Collection, rf.Relative
	// The findings a fix is asked to address are the ones this unit's own
	// point produces, so the voice is resolved there.
	for _, f := range a.blockCheckFindings(ctx, a.reviewPoints(ctx, op), blocks, b, collection, rf.Path, filepath.ToSlash(relPath), sourceLang, loc) {
		outcome := "reports"
		if f.Fails {
			outcome = "fails"
		}
		line := fmt.Sprintf("[%s] %s", outcome, f.Message)
		if f.Suggestion != "" {
			line += " (suggestion: " + f.Suggestion + ")"
		}
		lines = append(lines, line)
	}
	if rev := a.freshAIReview(ctx, op, rf, blocks, key, loc, b); rev != nil {
		for _, f := range rev.Findings {
			line := fmt.Sprintf("[%s] %s", f.Severity, f.Message)
			if f.Suggestion != "" {
				line += " (suggestion: " + f.Suggestion + ")"
			}
			lines = append(lines, line)
		}
	}
	return lines
}

// freshAIReview returns the unit's AI pre-review annotation from the state
// store when it still judges the translation of b in loc, else nil.
//
// blocks are the document of b with its translation overlaid.
func (a *App) freshAIReview(ctx context.Context, op *openProject, rf project.ResolvedFile, blocks []*model.Block, key string, loc model.LocaleID, b *model.Block) *state.AIReview {
	// The engine shares the project's one store with the window's own, which
	// owns it, so there is nothing to close.
	root, engine := filepath.Dir(op.Path), a.newProjectEngine(op)
	records, err := engine.DocumentRecords(ctx, root, engine.DocumentScope(ctx, root, rf.Path), blocks, loc)
	if err != nil {
		return nil
	}
	us, found := records.Of(key)
	if !found {
		return nil
	}
	// A pre-review judges a translation, so only the translation's half of
	// the reading is asked.
	if !us.AIReview.Fresh(state.ReadTarget(b, loc, "")) {
		return nil
	}
	return us.AIReview
}

// newReviewAITool builds the AI tool an action uses the way a run builds it.
// host.ToolConfigForUnit assembles the config a flow run would hand this tool
// for this unit (the voice profile, the term rules, the point, the tool and
// locale presets, the content memory). The action's own keys layer on top. The
// tool comes from the registry path the flow runner takes (shared AI defaults
// plus credential resolution).
//
// A Review proposal is therefore steered by the same governance the checks card
// above it judges the unit against.
//
// The returned release frees whatever the assembly opened and is always safe to
// call. Tests inject aiToolFactory with a MockProvider-backed tool; it still
// receives the assembled config.
//
// Under the redaction policy that covers the unit's file, the tool runs
// between redact and unredact, as `kapi exec` runs it (host.RedactionChain),
// so the returned chain is the tool alone or the three steps.
func (a *App) newReviewAITool(ctx context.Context, op *openProject, name string, unit host.UnitRef, base map[string]any) ([]tool.Tool, func(), error) {
	noop := func() {}
	cfg, release, err := a.reviewToolConfig(ctx, op, name, unit, base)
	if err != nil {
		return nil, noop, err
	}
	if release == nil {
		release = noop
	}

	build := func() (tool.Tool, error) {
		if a.aiToolFactory != nil {
			return a.aiToolFactory(name, cfg, unit.TargetLang)
		}
		// The decision a run makes, asked of this tool's own config: a
		// provider with no key, or no model chosen, says so up front.
		if need := a.newProjectEngine(op).ToolAISetup(name, cfg); need.Kind != host.AISetupNone {
			return nil, errors.New(desktopAISetupMessage(need))
		}
		tl, terr := a.toolReg.NewToolWithConfig(registry.ToolID(name), cfg, unit.TargetLang)
		if terr != nil {
			return nil, friendlyAIProviderError(terr)
		}
		return tl, nil
	}
	tl, err := build()
	if err != nil {
		release()
		return nil, noop, err
	}
	var proj *project.KapiProject
	recipe, file := "", ""
	if op != nil {
		proj, recipe = op.Project, op.Path
		if recipe != "" && unit.Path != "" {
			file = filepath.Join(filepath.Dir(recipe), filepath.FromSlash(unit.Path))
		}
	}
	chain, err := a.hostEngine().RedactionChain(recipe, proj, file, name, cfg, tl)
	if err != nil {
		release()
		return nil, noop, err
	}
	return chain, release, nil
}

// reviewToolConfig assembles one tool's config for one unit through the host,
// under checksMu. That is the lock every other per-unit resolution on this path
// takes, so a review action and a checks run cannot read the project's stores
// at once.
func (a *App) reviewToolConfig(ctx context.Context, op *openProject, name string, unit host.UnitRef, base map[string]any) (map[string]any, func(), error) {
	a.checksMu.Lock()
	defer a.checksMu.Unlock()
	var proj *project.KapiProject
	recipe := ""
	if op != nil {
		proj, recipe = op.Project, op.Path
	}
	return a.checksCLI().ToolConfigForUnit(ctx, proj, recipe, name, unit, base)
}

// friendlyAIProviderError rewrites credential-resolution failures into the
// message the review UI surfaces; other errors pass through.
func friendlyAIProviderError(err error) error {
	if amb, ok := errors.AsType[*credentials.AmbiguousCredentialError](err); ok {
		return fmt.Errorf("multiple AI credentials are configured (%s). Set a default in App settings › AI Models",
			strings.Join(amb.Candidates, ", "))
	}
	if m, ok := errors.AsType[*credentials.MissingCredentialError](err); ok {
		return errors.New(desktopAISetupMessage(host.AISetupNeed{Kind: host.AISetupMissingCredential, Provider: m.Provider}))
	}
	if strings.Contains(err.Error(), "no saved credentials") {
		return errors.New(desktopAISetupMessage(host.AISetupNeed{Kind: host.AISetupMissingCredential}))
	}
	return err
}

// runReviewAITool drives one block through each tool of the chain
// newReviewAITool built, in turn.
func runReviewAITool(ctx context.Context, chain []tool.Tool, b *model.Block) error {
	return host.RunTools(ctx, chain, b)
}

// --- AI pre-review -----------------------------------------------------------

// PreReviewScope narrows the pre-review to one content collection (empty = the
// whole queue for the locale).
type PreReviewScope struct {
	Collection string `json:"collection,omitempty"`
}

// PreReviewResult summarizes a pre-review run.
type PreReviewResult struct {
	// Model is the reviewer model id the annotations carry.
	Model string `json:"model"`
	// Reviewed counts units annotated with a score.
	Reviewed int `json:"reviewed"`
	// Skipped counts units whose model response carried no usable score.
	Skipped int `json:"skipped,omitempty"`
}

// RunAIPreReview runs the AI pre-review over the pending review queue for a
// locale (host.App.RunAIPreReview, which `kapi up --pre-review`
// also runs). Every block gets an advisory annotation (score and findings) in
// the project state store, bound to the translation it judged, and stays in
// the queue for a person to decide. The judge is built from the desktop's
// tool registry and credential store, and each model call runs under the
// block's activity scope.
func (a *App) RunAIPreReview(tabID, locale string, scope PreReviewScope) (*PreReviewResult, error) {
	a.actionUsed("ai_pre_review")
	canon, lerr := canonicalLocale(locale)
	if lerr != nil {
		return nil, lerr
	}
	locale = string(canon)
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil, fmt.Errorf("project tab %q not found", tabID)
	}
	if op.Project == nil || op.Path == "" {
		return nil, errors.New("project has no kapi.yaml loaded")
	}
	modelID, err := a.reviewerModelID()
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	opts := host.PreReviewOptions{
		Collection: scope.Collection,
		Model:      modelID,
		NewTool: func(name string, cfg map[string]any, targetLang string) (tool.Tool, error) {
			if a.aiToolFactory != nil {
				return a.aiToolFactory(name, cfg, targetLang)
			}
			tl, terr := a.toolReg.NewToolWithConfig(registry.ToolID(name), cfg, targetLang)
			if terr != nil {
				return nil, friendlyAIProviderError(terr)
			}
			return tl, nil
		},
		UnitContext: func(ctx context.Context, it host.ReviewQueueItem) context.Context {
			return withAIScope(ctx, AIActivityScope{Surface: "pre-review", Locale: it.Locale, File: it.File, Key: it.Key})
		},
		Progress: func(done, total int, it host.ReviewQueueItem) {
			a.emitEvent("prereview:progress", map[string]any{"done": done, "total": total, "file": it.File, "key": it.Key})
		},
	}
	if locale != "" {
		opts.Languages = []string{locale}
	}
	src := string(op.Project.Defaults.SourceLanguage)
	res, err := a.newProjectEngine(op).RunAIPreReview(ctx, op.Path, src, opts)
	if err != nil {
		return nil, err
	}
	return &PreReviewResult{Model: res.Model, Reviewed: res.Reviewed, Skipped: res.Skipped}, nil
}

// reviewerModelID resolves the reviewer a pre-review records
// (host.ReviewerModel) from the desktop's AI config and credential store. In
// tests (aiToolFactory injected) the credential store is not consulted, and a
// run with no AI default records "mock".
func (a *App) reviewerModelID() (string, error) {
	store := a.credentials
	if a.aiToolFactory != nil {
		store = nil
	}
	id, err := host.ReviewerModel(a.aiConfig, store, nil)
	if err != nil {
		return "", friendlyAIProviderError(err)
	}
	if id == "" {
		if a.aiToolFactory != nil {
			return "mock", nil
		}
		return "", errors.New(desktopAISetupMessage(host.AISetupNeed{Kind: host.AISetupChooseModel}))
	}
	return id, nil
}
