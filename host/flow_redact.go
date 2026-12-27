package host

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/tools"
)

// A flow is built in two places: buildFlowTools for a built-in flow over a
// named file, and buildProjectFlowTools for a steps spec. Both apply the
// project's redaction policy with the functions in this file, in one order:
//
//  1. each redact step takes the policies that cover the files the chain
//     reads (redactStepConfig), and the flow is held to them (holdFlow);
//  2. each step is held to the entity rules as it is built
//     (flowRedactionCheck).
//
// Both run before a file is read. When a flow cannot apply a policy, the build
// ends with an error and nothing is sent.

// redactTool is the registry name of the tool that withholds values.
const redactTool = "redact"

// flowPolicies are the redaction policies one chain is built under, and the
// directory their rules files are read from. Every policy in the list applies
// to every file of the chain. The list is empty when no policy covers the
// files.
type flowPolicies struct {
	list []project.ResolvedRedaction
	root string
}

// detecting returns the first policy that uses the detector.
func (p flowPolicies) detecting(detector string) (project.ResolvedRedaction, bool) {
	for _, r := range p.list {
		if hasDetector(policyDetectors(r.Spec), detector) {
			return r, true
		}
	}
	return project.ResolvedRedaction{}, false
}

// withRules returns the first policy that has a rules file and applies it.
func (p flowPolicies) withRules() (project.ResolvedRedaction, bool) {
	for _, r := range p.list {
		if r.Spec.Rules != "" && hasDetector(policyDetectors(r.Spec), tools.DetectRules) {
			return r, true
		}
	}
	return project.ResolvedRedaction{}, false
}

// rulesOnly returns the policies without their entity detection, for a redact
// step that stands ahead of the step that finds the entities. A policy with no
// rules file is left out when another one has one.
func (p flowPolicies) rulesOnly() flowPolicies {
	out := flowPolicies{root: p.root}
	_, haveRules := p.withRules()
	for _, r := range p.list {
		if haveRules && r.Spec.Rules == "" {
			continue
		}
		spec := *r.Spec
		spec.Detectors = []string{tools.DetectRules}
		out.list = append(out.list, project.ResolvedRedaction{Spec: &spec, At: r.At})
	}
	return out
}

// policyDetectors are the detectors a policy uses: the ones it lists, or
// rules when it lists none.
func policyDetectors(spec *project.RedactionSpec) []string {
	if len(spec.Detectors) == 0 {
		return []string{tools.DetectRules}
	}
	return spec.Detectors
}

// filePolicies are the policies for a chain built for the file at inputPath:
// the one that covers the file. A .kpz package holds files of every
// collection under one chain, so all the policies of the project apply to it.
// The same holds for "", a chain built for no file in particular.
func (a *App) filePolicies(inputPath string) flowPolicies {
	pc := a.ProjectContext
	if pc == nil || pc.Project == nil {
		return flowPolicies{}
	}
	if inputPath == "" {
		return flowPolicies{list: pc.Project.DeclaredRedactions(), root: pc.ProjectDir}
	}
	return policiesOver(pc.Project, pc.ProjectDir, inputPath)
}

// policiesOver are the policies over the file at inputPath in the project at
// root: the one that covers it, or for a .kpz package every policy the project
// declares. An inputPath of "" stands for content in no file, which is under
// `defaults.redaction`.
func policiesOver(proj *project.KapiProject, root, inputPath string) flowPolicies {
	p := flowPolicies{root: root}
	if IsKpzPath(inputPath) {
		p.list = proj.DeclaredRedactions()
	} else if r := proj.RedactionForPath(redactionPath(root, inputPath)); r.Spec != nil {
		p.list = []project.ResolvedRedaction{r}
	}
	return p
}

// flowRequiresRedaction reports whether a policy the project declares governs
// the content a flow runs over (filePolicies).
func (a *App) flowRequiresRedaction(inputPath string) bool {
	return len(a.filePolicies(inputPath).list) > 0
}

// chainPolicies are the policies for a project flow's chain: the one that
// governs the group of files the chain is built for (a.flowRedaction), or
// `defaults.redaction` when no group was resolved.
func (a *App) chainPolicies(rCtx *flow.ResourceContext) flowPolicies {
	var (
		p        flowPolicies
		resolved project.ResolvedRedaction
	)
	if pc := a.ProjectContext; pc != nil && pc.Project != nil {
		p.root, resolved = pc.ProjectDir, pc.Project.RedactionForPath("")
	}
	if rCtx != nil && rCtx.ProjectDir != "" {
		p.root = rCtx.ProjectDir
	}
	if a.flowRedaction != nil {
		resolved = *a.flowRedaction
	}
	if resolved.Spec != nil {
		p.list = []project.ResolvedRedaction{resolved}
	}
	return p
}

// applyFlowRedaction is redactStepConfig under the policies of a project
// flow's chain.
func (a *App) applyFlowRedaction(toolName string, config map[string]any, rCtx *flow.ResourceContext) (map[string]any, error) {
	return a.redactStepConfig(a.chainPolicies(rCtx), toolName, config)
}

// redactStepConfig gives a redact step the policies that cover the files its
// chain reads. The step detects with its own detectors and the policies'
// together, with its own rules and the policies' rules together, and for the
// kinds of names it lists and the policies' kinds together. Every
// other step is returned as it is. A step without rules of its own, under a
// policy with no rules file and no entity detection, would withhold nothing,
// so it is refused.
func (a *App) redactStepConfig(policies flowPolicies, toolName string, config map[string]any) (map[string]any, error) {
	if toolName != redactTool {
		return config, nil
	}
	out := make(map[string]any, len(config)+4)
	maps.Copy(out, config)
	// kapi sets the policy's rules files. A flow does not.
	delete(out, "policy_rules")
	if len(policies.list) == 0 {
		return out, nil
	}
	ownRules := stepNamesRedactRules(config)
	detectors := stepDetectors(config)
	if len(detectors) == 0 && ownRules {
		// A step that names rules and no detectors detects by its rules, as
		// the redact tool's default has it.
		detectors = []string{tools.DetectRules}
	}
	var files []string
	for _, resolved := range policies.list {
		if !ownRules {
			if err := checkRedactionRules(resolved.Spec); err != nil {
				return nil, fmt.Errorf("the redact step takes the policy at %s: %w", resolved.At, err)
			}
		}
		rcfg := redactToolConfig(resolved.Spec, policies.root, "", model.LocaleID(a.SourceLocale()))
		for _, d := range rcfg.Detectors {
			if !slices.Contains(detectors, d) {
				detectors = append(detectors, d)
			}
		}
		if rcfg.RulesPath != "" && !slices.Contains(files, rcfg.RulesPath) {
			files = append(files, rcfg.RulesPath)
		}
		if rcfg.Placeholder != "" {
			if _, set := out["placeholder"]; !set {
				out["placeholder"] = rcfg.Placeholder
			}
		}
	}
	out["detectors"] = detectors
	if _, ok := policies.detecting(tools.DetectEntities); ok {
		// A policy lists no kinds of names, so it means the default ones. The
		// step's list would replace them.
		if own := stringList(config["entity_types"]); len(own) > 0 {
			out["entity_types"] = append(own, tools.DefaultEntityTypes()...)
		}
	}
	if !ownRules && len(files) > 0 {
		out["rules_path"], files = files[0], files[1:]
	}
	if len(files) > 0 {
		out["policy_rules"] = files
	}
	return out, nil
}

// stepDetectors returns the detectors a redact step's config names, or nil
// when it names none.
func stepDetectors(config map[string]any) []string { return stringList(config["detectors"]) }

// stringList returns a list setting of a step as strings, however the config
// holds it, in a slice of its own.
func stringList(setting any) []string {
	var out []string
	switch list := setting.(type) {
	case []string:
		out = append(out, list...)
	case []any:
		for _, d := range list {
			if s, ok := d.(string); ok && s != "" {
				out = append(out, s)
			}
		}
	case string:
		if list != "" {
			out = append(out, list)
		}
	}
	return out
}

// stepNamesRedactRules reports whether a redact step's config names rules of
// its own: a rules_path or inline rules.
func stepNamesRedactRules(config map[string]any) bool {
	if p, ok := config["rules_path"].(string); ok && p != "" {
		return true
	}
	switch rules := config["rules"].(type) {
	case nil:
		return false
	case []any:
		return len(rules) > 0
	case []redaction.Rule:
		return len(rules) > 0
	default:
		return true
	}
}

// policiesByStep returns the policies each step of a flow takes: the chain's
// for every step, and their rules alone for a redact step ahead of the step
// that finds the entities (findsEntitiesLater).
func (a *App) policiesByStep(policies flowPolicies, steps []flow.FlowStep) []flowPolicies {
	out := make([]flowPolicies, len(steps))
	for i, s := range steps {
		out[i] = policies
		if s.Tool == redactTool && a.findsEntitiesLater(steps, i) {
			out[i] = policies.rulesOnly()
		}
	}
	return out
}

// findsEntitiesLater reports whether the redact step at i stands ahead of the
// step that finds entities, with another redact step after that one. The later
// step then withholds the entities, and the step at i applies rules alone: it
// has no entity to read.
func (a *App) findsEntitiesLater(steps []flow.FlowStep, i int) bool {
	if slices.ContainsFunc(steps[:i], a.findsEntities) {
		return false
	}
	at := slices.IndexFunc(steps[i+1:], a.findsEntities)
	return at >= 0 && slices.ContainsFunc(steps[i+1+at:], isRedactStep)
}

func isRedactStep(s flow.FlowStep) bool { return s.Tool == redactTool }

// findsEntities reports whether a step produces the entities a redact step
// reads.
func (a *App) findsEntities(s flow.FlowStep) bool {
	info := a.ToolReg.ResolveToolInfo(registry.ToolID(s.Tool), s.Config)
	return info != nil && slices.ContainsFunc(info.Produces, func(p schema.IOPort) bool {
		return p.Type == string(model.OverlayEntity)
	})
}

// rulesFirst puts a redact step ahead of a built-in flow's steps when one of
// them sends the text out before the flow's own redact step, as entity-extract
// does in redact-pii. The added step applies the rules of the policies, so the
// model looks for names in a text the rules have been applied to. Steps under
// no rules are returned as they are.
//
// A project's own flow gets no step added, since its author put the steps in
// order (checkRulesFirst).
func (a *App) rulesFirst(policies flowPolicies, steps []flow.FlowStep) []flow.FlowStep {
	if _, ok := policies.withRules(); !ok {
		return steps
	}
	redacts := slices.IndexFunc(steps, isRedactStep)
	sends := slices.IndexFunc(steps, func(s flow.FlowStep) bool { return a.toolSendsBlocksOut(s.Tool, s.Config) })
	if redacts < 0 || sends < 0 || redacts < sends {
		return steps
	}
	return append([]flow.FlowStep{{Tool: redactTool, Label: "Redact"}}, steps...)
}

// rulesFirstSpec is rulesFirst for a built-in flow that runs over the
// project's files. The step is added when any policy of the project has rules,
// so every group of files runs the same steps.
func (a *App) rulesFirstSpec(spec *flow.StepsSpec) *flow.StepsSpec {
	out := *spec
	out.Steps = a.rulesFirst(a.filePolicies(""), spec.Steps)
	return &out
}

// checkFlowPlacement runs the AD-006 transformer placement pass over a flow
// definition: error-severity diagnostics reject the flow (the unconditional
// build gate beside ValidateDataFlow), warnings are printed to stderr.
func (a *App) checkFlowPlacement(def *flow.FlowDefinition) error {
	diags, err := def.ValidatePlacement(a.ToolReg)
	if err != nil {
		return err
	}
	for _, d := range diags {
		if d.Severity == flow.PlacementWarning {
			fmt.Fprintf(os.Stderr, "warning: flow %q: %s\n", def.Name, d.Message)
		}
	}
	return def.CheckPlacement(a.ToolReg)
}

// holdFlow gives each redact step of a flow the policies that cover the files
// the chain reads, and holds the flow to them:
//
//   - a flow that sends source out of kapi needs a redact step that withholds
//     something (CheckRedactionCoverage);
//   - the rules of the policies apply before the first step that sends the
//     text out (checkRulesFirst).
//
// It returns steps with the config each redact step is built with. written are
// the same steps as the coverage check reads them: for a built-in flow over a
// named file, without the flags of the run and the project's settings, so a
// provider set there does not lift the requirement.
//
// A project flow needs its redact step for the files a policy covers, and runs
// over the others too. For those the step has to be there and needs no rules.
func (a *App) holdFlow(flowName string, policies flowPolicies, written, steps []flow.FlowStep) ([]flow.FlowStep, error) {
	built := slices.Clone(steps)
	for i, p := range a.policiesByStep(policies, steps) {
		config, err := a.redactStepConfig(p, steps[i].Tool, steps[i].Config)
		if err != nil {
			return nil, fmt.Errorf("flow %q: %w", flowName, &FlowToolBuildError{Tool: redactTool, Locale: a.TargetLang, Err: err})
		}
		built[i].Config = config
	}
	elsewhere := a.redactionElsewhere(policies)
	if len(policies.list) == 0 && !elsewhere {
		return built, nil
	}

	def := flow.FlowDefinition{ID: flowName, Name: flowName}
	for i, s := range written {
		if s.Tool == redactTool {
			s.Config = built[i].Config
		}
		id := "step-" + strconv.Itoa(i)
		def.Nodes = append(def.Nodes, flow.FlowNode{ID: id, Type: flow.NodeTool, Name: s.Tool, Config: s.Config})
		if i > 0 {
			def.Edges = append(def.Edges, flow.FlowEdge{ID: "to-" + id, Source: def.Nodes[i-1].ID, Target: id})
		}
	}
	err := def.CheckRedactionCoverage(a.ToolReg, true)
	var coverage *flow.RedactionCoverageError
	if elsewhere && errors.As(err, &coverage) && coverage.NoRules {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	return built, a.checkRulesFirst(flowName, policies, built)
}

// checkRulesFirst refuses a flow in which a step sends the text to a remote
// provider, or to a program, before a redact step has applied the rules of the
// project's policy. The placement pass lets one such order through: a step
// that finds entities for a later redact step (ValidatePlacement). That step
// would read the values the rules withhold.
func (a *App) checkRulesFirst(flowName string, policies flowPolicies, built []flow.FlowStep) error {
	resolved, ok := policies.withRules()
	if !ok {
		return nil
	}
	for _, s := range built {
		if s.Tool == redactTool {
			return nil
		}
		info := a.ToolReg.ResolveToolInfo(registry.ToolID(s.Tool), s.Config)
		if info == nil || (!slices.Contains(info.SideEffects, schema.SideEffectRemoteSourceEgress) &&
			!slices.Contains(info.SideEffects, schema.SideEffectProcessExec)) {
			continue
		}
		return fmt.Errorf("flow %q: %s would send the text out before the redaction rules at %s are applied to it. "+
			"Put a redact step ahead of %s as well, and set detectors: [entities] on the redact step after it. "+
			"Or let %s use a model on this machine", flowName, s.Tool, resolved.At, s.Tool, s.Tool)
	}
	return nil
}

// builtInRedactionError words a coverage error for a built-in flow. Nobody can
// add a step to a built-in flow, so the error gives the command that withholds
// the values and does the same work.
func builtInRedactionError(err error, flowName, inputPath, targetLang string, policies flowPolicies) error {
	var coverage *flow.RedactionCoverageError
	if !errors.As(err, &coverage) || coverage.NoRules || len(policies.list) == 0 {
		return err
	}
	command := "kapi run secure-translate"
	if inputPath != "" {
		command += " -i " + termtext.ShellArg(DisplayName(inputPath))
	}
	if targetLang != "" {
		command += " --target-lang " + termtext.ShellArg(targetLang)
	}
	return fmt.Errorf("nothing was sent. %s withholds values from models (%s), and flow %q has no redact step. "+
		"To translate with the values withheld, run: %s", project.RecipeFileName, policies.list[0].At, flowName, command)
}

// builtInWithoutRulesError is the error for a built-in flow whose redact step
// has no rules for the file, or for the project's files when inputPath is
// empty. The step takes them from the project alone.
func (a *App) builtInWithoutRulesError(flowName, inputPath string) error {
	const set = "defaults.redaction, with enabled: true and rules: <rules file>"
	files := "the project's files"
	if inputPath != "" {
		files = DisplayName(inputPath)
	}
	none := fmt.Sprintf("nothing was sent. Flow %q withholds values by redaction rules, and there are none for %s. ", flowName, files)
	if a.ProjectContext == nil || a.ProjectContext.Project == nil {
		return fmt.Errorf("%sThe rules come from a project: set %s in its %s, and run the flow there", none, set, project.RecipeFileName)
	}
	if r := a.ProjectContext.Project.RedactionForPath(redactionPath(a.ProjectContext.ProjectDir, inputPath)); r.At != "" {
		return fmt.Errorf("%s%s turns them off there (%s)", none, project.RecipeFileName, r.At)
	}
	return fmt.Errorf("%sSet %s in %s, or a redaction: on a collection", none, set, project.RecipeFileName)
}

// withholdsNothing reports whether err is about a redact step with neither
// rules nor entity detection.
func withholdsNothing(err error) bool { return errors.Is(err, tools.ErrNoRedactRules) }

// redactionElsewhere reports whether the project has a redaction policy for
// other files, and none for the files a chain reads.
func (a *App) redactionElsewhere(policies flowPolicies) bool {
	return len(policies.list) == 0 && len(a.filePolicies("").list) > 0
}

// newIdleRedactStep is the redact step of a project flow over files that no
// policy covers, in a project that has a policy for others. It passes each
// block on.
func newIdleRedactStep() (tool.Tool, error) {
	return tools.NewRedactTool(&tools.RedactConfig{Detectors: []string{tools.DetectRules}})
}

// flowRedactionCheck holds each step of a chain to the entity rules as the
// step is built.
type flowRedactionCheck struct {
	app      *App
	flowName string
	policies flowPolicies
	produced bool // an earlier step produces the entity port
	redacted bool // an earlier step redacts the entities found
}

func (a *App) newFlowRedactionCheck(flowName string, policies flowPolicies) *flowRedactionCheck {
	return &flowRedactionCheck{app: a, flowName: flowName, policies: policies}
}

// step checks the next step of the chain, t, built with config.
func (c *flowRedactionCheck) step(toolName string, config map[string]any, t tool.Tool) error {
	if err := checkRedactEntities(c.flowName, c.policies, t, c.produced); err != nil {
		return err
	}
	if c.redacted {
		if err := c.app.refuseUnreadTranslations(c.flowName, c.policies, toolName, config, t); err != nil {
			return err
		}
	}
	c.redacted = c.redacted || redactsEntities(t)
	c.produced = c.produced || c.app.findsEntities(flow.FlowStep{Tool: toolName, Config: config})
	return nil
}
