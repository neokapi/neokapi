package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"

	"github.com/neokapi/neokapi/host/flowdef"
)

// RunCmdOptions configures the run command.
type RunCmdOptions struct {
	// Builtin runs the built-in flow of the name, whatever the recipe
	// declares. The porcelain verbs set it: `kapi translate` is kapi's own
	// verb, and a recipe's `translate` flow does not change what it does.
	Builtin bool

	// OnFindings, when set, receives what the run's check steps reported: the
	// report the run prints, once per locale pass and binding group. A flow
	// with no check step reports nothing. A surface that gates on a project
	// run (a pre-push automation) sets it; it fires under --quiet too, where
	// the run prints no report. The run itself reports and never gates.
	OnFindings func(FlowFindings)
}

// BuiltinComposedFlowNames returns the set of composed (multi-tool) flow names.
// Derived from flowdef.BuiltInFlows() rather than hardcoded.
func BuiltinComposedFlowNames() map[string]bool {
	names := make(map[string]bool)
	for _, fi := range builtinComposedFlows() {
		names[fi.Name] = true
	}
	return names
}

// BuiltinFlowNames returns every built-in catalog flow ID, single-node flows
// included: the resolution set for `kapi run <flow>` and the flow-backed
// porcelain. (BuiltinComposedFlowNames stays the ≥2-tool subset used by
// listings that present "composed" pipelines.)
func BuiltinFlowNames() map[string]bool {
	names := make(map[string]bool)
	for _, def := range flowdef.BuiltInFlows() {
		names[def.ID] = true
	}
	return names
}

// RunFromProject loads a .kapi project file and runs the named flow.
// Project settings (source/target language, content patterns) are used as
// defaults; CLI flags override everything.
func (a *App) RunFromProject(cmd Command, flowName, projectPath string, opts RunCmdOptions) error {
	proj, err := a.LoadProjectInteractive(cmd.Context(), projectPath, LoadProjectInteractiveOptions{
		AssumeYes: a.AssumeYes,
	})
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}

	// Check that declared plugin requirements are met.
	if status := project.CheckPlugins(proj, a.InstalledPluginList()); !status.Satisfied {
		for _, issue := range status.Issues {
			switch issue.Type {
			case "missing":
				fmt.Fprintf(os.Stderr, "Warning: plugin %q required by project but not installed\n", issue.Plugin)
			case "version_mismatch":
				fmt.Fprintf(os.Stderr, "Warning: plugin %q version mismatch: requires %s, installed %s\n",
					issue.Plugin, issue.Required, issue.InstalledVersion)
			}
		}
		return fmt.Errorf("project plugin requirements not met. Install missing plugins or adjust version constraints in %s", projectPath)
	}

	// Create project context to resolve all defaults.
	ctx := project.NewProjectContext(proj, projectPath)
	// Set here, above the built-in-flow return below, because that path leaves
	// this function directly. Downstream reader/writer configuration resolves
	// each file's declared format through this context; without it a
	// project-bound built-in flow falls back to extension detection and
	// silently ignores the recipe's `format:` binding. The standing context is
	// restored on exit so an embedding App (a plugin command that runs a flow
	// mid-command) keeps its own.
	savedPctx := a.ProjectContext
	a.ProjectContext = ctx
	defer func() { a.ProjectContext = savedPctx }()

	// The findings sink for the span of this run, when the caller gates on it.
	if opts.OnFindings != nil {
		savedSink := a.flowFindingsSink
		a.flowFindingsSink = opts.OnFindings
		defer func() { a.flowFindingsSink = savedSink }()
	}

	// Apply project defaults where CLI flags weren't explicitly set.
	a.ResolveSourceLang(ctx.SourceLocale)
	a.ResolveEncoding(ctx.Encoding)
	if !cmd.Flags().Changed("target-lang") && len(ctx.TargetLocales) > 0 {
		a.TargetLang = string(ctx.TargetLocales[0])
	}

	inputPaths, _ := cmd.Flags().GetStringSlice("input")
	namedFiles := len(inputPaths) > 0
	explain, _ := cmd.Flags().GetBool("explain")
	if err := refusePackWithoutKpz(cmd, inputPaths); err != nil {
		return err
	}

	// A built-in flow given files (or asked to explain itself) runs them as it
	// does outside a project. Given none, it runs over the project's
	// collections the way a recipe flow does: its tool chain is a steps spec,
	// so it takes the same content resolution, locale passes, standing bindings
	// and process-only store commit, and the run flags it honours over files
	// (--provider, --credential, --model, …) seed every step.
	var pf *ProjectFlow
	if opts.Builtin {
		if spec := builtInFlowSteps(flowName, runFlagToolConfig(cmd)); spec != nil {
			pf = &ProjectFlow{Name: flowName, Source: FlowSourceBuiltin, Spec: spec}
		}
	} else if pf, err = ResolveProjectFlow(proj, ctx.ProjectDir, flowName, runFlagToolConfig(cmd)); err != nil {
		return err
	}
	if pf != nil {
		PrintRunConfigNotes(cmd, pf.Notes)
	}
	if pf != nil && pf.Source == FlowSourceBuiltin && (len(inputPaths) > 0 || explain) {
		// A flow with a language of its own runs for that one, not for a language
		// of the project: test text for qps must not be stored as French.
		if own := a.toolDefaultLocale(flowName); own != "" && !cmd.Flags().Changed("target-lang") {
			a.TargetLang = own
		}
		return a.RunFlow(cmd.Context(), cmd, flowName)
	}
	var spec *flow.StepsSpec
	if pf != nil {
		spec = pf.Spec
	}
	if spec == nil {
		return fmt.Errorf("flow %q not found in project manifest %s", flowName, projectPath)
	}

	if len(inputPaths) > 0 {
		expanded, ferr := resolveFiles(inputPaths)
		if ferr != nil {
			return ferr
		}
		inputPaths = expanded
	}

	// Resolve content patterns if no --input flag was provided. The resolved
	// set is passed explicitly to runProjectStepsOver below (re-reading the
	// flag there would silently drop the content-derived inputs and run over
	// zero files).
	if len(inputPaths) == 0 {
		resolved, err := ctx.ResolveContent(a.FormatReg)
		if err != nil {
			return fmt.Errorf("resolve content: %w", err)
		}
		for _, rf := range resolved {
			// A file declared for its comments alone has nothing a flow reads.
			if rf.CommentsOnly() {
				continue
			}
			inputPaths = append(inputPaths, rf.Path)
		}
		if len(inputPaths) == 0 {
			return errors.New("no input files found. Specify --input (-i) or add content patterns to kapi.yaml")
		}
	}

	// --explain is a plan, never a run: render the resolved bindings and
	// locale passes and return before any tool is built, store or content memory opened,
	// or file written. The built-in path gates this inside RunFlow; without
	// this gate the project-flow path fell through to execution and wrote
	// outputs project-wide (#1295).
	if explain {
		sink, err := a.resolveRunSink(cmd, spec, inputPaths)
		if err != nil {
			return err
		}
		locales := []string{a.TargetLang}
		if !cmd.Flags().Changed("target-lang") {
			if passes := flow.ResolveFlowLocales(spec, flow.BuildToolInfoMap(a.ToolReg), a.SourceLocale(), localeStrings(ctx.TargetLocales)); len(passes) > 0 {
				locales = locales[:0]
				for _, pass := range passes {
					if len(pass) > 1 {
						locales = append(locales, pass[1])
					}
				}
			}
		}
		return explainProjectFlowRun(cmd.OutOrStdout(), flowName, inputPaths, sink, locales)
	}

	// A missing key refuses before any file is written, as `kapi up` refuses
	// before its first pass, so the run never stops with some files done.
	setupLocales := ctx.TargetLocales
	if cmd.Flags().Changed("target-lang") {
		setupLocales = []model.LocaleID{model.LocaleID(a.TargetLang)}
	}
	if err := a.RunAISetupRefusal(cmd.Context(), cmd, proj, projectPath, flowName, spec, setupLocales, namedFiles); err != nil {
		return err
	}

	// This run resolves the recipe's coordinates; a run at the server venue
	// would not, until they are synced there.
	a.WarnUnsyncedCoordinates(cmd.ErrOrStderr(), proj)

	// Resolve standing voice + terminology bindings so project-flow steps
	// honor them with no flags (defaults.voice and the project's terms), per
	// content collection: the input set splits into one group per distinct
	// binding, and each group runs the flow with its own. A recipe where no
	// collection overrides anything yields one group over every input: a
	// single run with a single tool chain.
	groups, err := a.groupInputsByBinding(cmd, proj, ctx.ProjectDir, inputPaths)
	if err != nil {
		return err
	}
	// Resolved per (group, locale) inside the pass below: the term rules a
	// binding set carries are the wording approved for one target locale, and a
	// flow whose locales come from the recipe runs several of them.
	groupBindings := a.newLocaleBindings(cmd, proj, projectPath)
	savedBindings, savedRedaction, savedFeedback := a.ProjectBindings, a.flowRedaction, a.flowReviewFeedback
	defer func() {
		a.ProjectBindings, a.flowRedaction, a.flowReviewFeedback = savedBindings, savedRedaction, savedFeedback
	}()
	// The rules that hold a text back are read once, for every language.
	letGo, err := a.holdSource(cmd.Context(), spec, proj, projectPath, a.SourceLocale())
	if err != nil {
		return err
	}
	defer letGo()
	endRepeats := a.beginReviewRepeats(cmd.Context())
	defer endRepeats(cmd.ErrOrStderr())

	// Build resource context from project file location.
	absProjectPath, _ := filepath.Abs(projectPath)
	rCtx := flow.ResourceContext{
		ProjectDir:   filepath.Dir(absProjectPath),
		SourceLocale: a.SourceLocale(),
		TargetLocale: a.TargetLang,
	}

	// One run per binding group: the group's bindings go on the App before the
	// run, because that is where the tool chain reads them (buildFlowTools →
	// applyBindings). One group (no collection naming a context) is one run
	// over every input.
	runGroups := func() error {
		for _, group := range groups {
			b, berr := groupBindings.at(group.Point, a.TargetLang)
			if berr != nil {
				return berr
			}
			a.ProjectBindings = b
			a.flowRedaction = &group.Redaction
			fb, ferr := a.chainFeedback(cmd.Context(), spec, proj, ctx.ProjectDir, a.TargetLang, group.Inputs)
			if ferr != nil {
				return ferr
			}
			a.flowReviewFeedback = fb
			if err := a.runProjectStepsOver(cmd.Context(), cmd, flowName, spec, &rCtx, group.Inputs); err != nil {
				return err
			}
		}
		return nil
	}

	// Locale selection: an explicit --target-lang wins (one pass with it);
	// otherwise the flow's locale passes come from flow.ResolveFlowLocales,
	// the SAME applicability-based selection the desktop runner and the
	// shared orchestrator (RunFlowAllLocales) use, so the CLI and the desktop
	// agree about which locales a flow runs for. (Convergence answers a
	// different question, "which locales still need work", via
	// localesNeedingPass in converge.go.) A source-only flow
	// (nil passes) keeps the single default-target run.
	if !cmd.Flags().Changed("target-lang") {
		passes := flow.ResolveFlowLocales(spec, flow.BuildToolInfoMap(a.ToolReg), a.SourceLocale(), localeStrings(ctx.TargetLocales))
		if len(passes) > 0 {
			savedTarget := a.TargetLang
			defer func() { a.TargetLang = savedTarget }()
			for _, pass := range passes {
				// Target locale is the second element of the pass (if
				// present). A one-element multilingual pass (no project
				// targets) leaves it empty so runProjectStepsOver returns
				// its "--target-lang is required" error instead of the
				// run silently doing nothing.
				lang := ""
				if len(pass) > 1 {
					lang = pass[1]
				}
				a.TargetLang = lang
				rCtx.TargetLocale = lang
				if err := runGroups(); err != nil {
					return err
				}
			}
			return nil
		}
	}

	return runGroups()
}

// Where a flow a project runs by name comes from.
const (
	FlowSourceBuiltin = "builtin" // kapi's own catalog (host/flowdef)
	FlowSourceInline  = "inline"  // the recipe's `flows:` map
	FlowSourceFile    = "file"    // a file in the recipe's `flows_dir:`
)

// ProjectFlow is a flow name resolved against a project.
type ProjectFlow struct {
	Name   string
	Source string // one of the FlowSource constants
	Spec   *flow.StepsSpec
	// Path is the flow file, for a flow from `flows_dir:`.
	Path string
	// Notes names each run flag a step keeps its own value over
	// (seedRunConfig). PrintRunConfigNotes writes them.
	Notes []string
}

// ResolveProjectFlow resolves a flow name against the recipe in projectDir,
// the one rule every project surface runs a flow by (`kapi run`, `kapi up`'s
// defaults.flow, `kapi flows`, the MCP run_flow tool): the most specific
// definition wins. The recipe's inline `flows:` entry comes first, then the
// file of that name in its `flows_dir:`, then kapi's built-in flow of that
// name, so a project that declares `translate` runs its own. The porcelain
// verbs (`kapi translate`, `kapi pseudo-translate`) are kapi's own and always
// run the built-in they are named for (RunCmdOptions.Builtin).
//
// runConfig is the run flags' tool config (RunFlagToolConfig), nil for none.
// It seeds every step of the resolved flow, wherever the flow is defined, by
// the rule seedRunConfig states. Nil, nil when nothing declares the name; an
// error when the flow file of that name does not load.
func ResolveProjectFlow(proj *project.KapiProject, projectDir, name string, runConfig map[string]any) (*ProjectFlow, error) {
	if spec := proj.Flow(name); spec != nil {
		seeded, notes := seedRunConfigSpec(spec, runConfig)
		return &ProjectFlow{Name: name, Source: FlowSourceInline, Spec: seeded, Notes: notes}, nil
	}
	dirFlow, err := project.LoadDirFlowIn(projectDir, proj.FlowsDirIn(projectDir), name)
	switch {
	case err == nil:
		seeded, notes := seedRunConfigSpec(dirFlow.Spec, runConfig)
		return &ProjectFlow{Name: name, Source: FlowSourceFile, Spec: seeded, Path: dirFlow.Path, Notes: notes}, nil
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	if spec := builtInFlowSteps(name, runConfig); spec != nil {
		return &ProjectFlow{Name: name, Source: FlowSourceBuiltin, Spec: spec}, nil
	}
	return nil, nil
}

// PrintRunConfigNotes writes each note seedRunConfig returned to stderr, so a
// run flag a step overrides is said rather than dropped.
func PrintRunConfigNotes(cmd Command, notes []string) {
	for _, n := range notes {
		fmt.Fprintf(cmd.ErrOrStderr(), "Note: %s\n", n)
	}
}

// builtInFlowSteps renders a built-in flow's tool chain as the steps spec the
// project runner takes, tools in the order buildFlowTools assembles them, each
// step's config the run flags overlaid by the node's own. Nil when no built-in
// flow has the name.
func builtInFlowSteps(flowName string, runConfig map[string]any) *flow.StepsSpec {
	def := builtInFlow(flowName)
	if def == nil {
		return nil
	}
	nodes := orderedToolNodes(def)
	steps := make([]flow.FlowStep, 0, len(nodes))
	for _, n := range nodes {
		steps = append(steps, flow.FlowStep{Tool: n.Name, Label: n.Label, Config: n.Config})
	}
	steps, _ = seedRunConfig(steps, runConfig)
	return &flow.StepsSpec{Steps: steps}
}
