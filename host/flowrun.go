package host

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/tool"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// Flow-run event types, the vocabulary a RunEventSink receives. It mirrors
// the desktop runner's historical RunEvent stream so the Wails adapter is a
// field-for-field mapping.
const (
	// FlowEventState marks a run-state transition: the initial "running"
	// message, then one "Running for <locale> (<n> files)..." per locale pass.
	FlowEventState = "state"
	// FlowEventProgress carries per-file progress (FileIndex/FileCount/
	// FilePath before each file) and live AI block progress (Message).
	FlowEventProgress = "progress"
	// FlowEventPipelineMetrics carries a per-step throughput snapshot (Steps),
	// emitted on a ticker while the run is live and once at the end.
	FlowEventPipelineMetrics = "pipeline_metrics"
	// FlowEventFileDone reports one written output file (FilePath in,
	// OutputPath out) so a UI can refresh its file listings.
	FlowEventFileDone = "file_done"
	// FlowEventFileTrace carries the recorded trace of one completed file
	// (Trace, with FilePath, OutputPath and Locale), following that file's
	// FlowEventFileDone. Only a run with FlowRunOptions.Trace set emits it.
	FlowEventFileTrace = "file_trace"
	// FlowEventComplete closes the stream with totals (DurationMs,
	// FilesProcessed, Message).
	FlowEventComplete = "complete"
)

// FlowRunEvent is one progress event of a multi-locale flow run
// (RunFlowAllLocales). Errors are not events: a failed run returns a typed
// error (FlowToolBuildError, flowFileError) so the embedding surface renders
// it in its own voice.
type FlowRunEvent struct {
	Type string `json:"type"`
	Flow string `json:"flow"`
	// Locale is the pass's target locale (empty for a source-only pass).
	Locale  string `json:"locale,omitempty"`
	Message string `json:"message,omitempty"`

	// Per-file progress (FlowEventProgress / FlowEventFileDone).
	FileIndex  int    `json:"file_index,omitempty"`
	FileCount  int    `json:"file_count,omitempty"`
	FilePath   string `json:"file_path,omitempty"`
	OutputPath string `json:"output_path,omitempty"`

	// Pipeline metrics snapshot (FlowEventPipelineMetrics).
	Steps []flow.StepSnapshot `json:"steps,omitempty"`

	// Trace is the completed file's recording (FlowEventFileTrace).
	Trace *flow.FlowTrace `json:"trace,omitempty"`

	// Run totals (FlowEventComplete).
	DurationMs     int64 `json:"duration_ms,omitempty"`
	FilesProcessed int   `json:"files_processed,omitempty"`
}

// RunEventSink receives the run's event stream. A nil sink is valid and
// discards everything (callers that only want the returned result). Events
// arrive one at a time, but possibly from different goroutines (the metrics
// ticker, AI progress callbacks); a sink must be safe for that.
type RunEventSink func(FlowRunEvent)

// FlowRunOptions configures one multi-locale flow run.
type FlowRunOptions struct {
	// FlowName names the flow (for events and error messages).
	FlowName string
	// Spec is the flow's steps. When nil it is looked up on the project's
	// `flows:` map under FlowName.
	Spec *flow.StepsSpec
	// Project is the loaded recipe; when nil it is loaded from ProjectPath.
	Project *project.KapiProject
	// ProjectPath is the recipe path. It anchors the project context (content
	// targets, format config) and binds resource resolution (project content memory,
	// terms, voice profile) to this recipe rather than a cwd discovery.
	ProjectPath string
	// InputPaths are the source files to process. Required.
	InputPaths []string
	// TargetLocales overrides the project's defaults.target_languages as the
	// candidate set bilingual tools without a default locale iterate over.
	// Empty → the project's target languages.
	TargetLocales []string
	// MetricsInterval throttles the pipeline-metrics snapshots; <= 0 uses the
	// 200ms default. Snapshots are only produced when a sink is set.
	MetricsInterval time.Duration
	// Trace records each completed file's run (part snapshots at every step,
	// enter/exit events) and delivers it on the sink as a FlowEventFileTrace,
	// under TraceLimits. Nothing is recorded without a sink.
	Trace       bool
	TraceLimits flow.TraceLimits
}

// FlowRunResult is the structured outcome of a completed run.
type FlowRunResult struct {
	Flow string
	// LocalePasses is the resolved pass set (flow.ResolveFlowLocales
	// semantics): each element is one execution pass's locale set. A
	// source-only flow reports one pass holding just the source locale.
	LocalePasses [][]string
	// FilesProcessed counts input×pass executions that completed.
	FilesProcessed int
	// OutputPaths lists the written output files in execution order.
	OutputPaths []string
	// Duration is the wall-clock run time.
	Duration time.Duration
	// Canceled reports that the context was canceled before every input×pass
	// execution ran. RunFlowAllLocales returns no error for a canceled run,
	// so this is how a caller tells it from a finished one.
	Canceled bool
}

// FlowToolBuildError reports a tool that could not be assembled for a locale
// pass. Error() is transparent (the underlying error's text) so CLI wrapping
// stays byte-identical; embedders (the desktop) use the fields to render
// venue-appropriate guidance (e.g. ambiguous-credential hints).
type FlowToolBuildError struct {
	Tool   string
	Locale string
	Err    error
}

func (e *FlowToolBuildError) Error() string { return e.Err.Error() }
func (e *FlowToolBuildError) Unwrap() error { return e.Err }

// flowFileError reports one input file that failed during a locale pass. Its
// text is the run-feed line the desktop shows.
type flowFileError struct {
	Path   string
	Locale string
	Err    error
}

func (e *flowFileError) Error() string {
	return fmt.Sprintf("%s [%s]: %v", filepath.Base(e.Path), e.Locale, e.Err)
}
func (e *flowFileError) Unwrap() error { return e.Err }

// flowMetricsIntervalDefault paces the pipeline-metrics snapshots.
const flowMetricsIntervalDefault = 200 * time.Millisecond

// RunFlowAllLocales executes each applicable locale pass of a project flow for
// the CLI and desktop. The desktop adapts the sink to Wails run events.
//
// flow.ResolveFlowLocales selects passes from tool cardinality, tool defaults
// and project targets. Unlike convergence's localesNeedingPass, it selects all
// applicable passes without checking whether work remains.
//
// Each pass builds tools with resource references, project bindings, content
// memory and placement validation, then cleans up those tools. Files execute
// sequentially and write to resolved project target paths. The process-only
// binding used by kapi run (AD-026) remains in the Cobra command path.
//
// Events are delivered to sink, or discarded when it is nil. A source-only flow
// runs once without a target. The first failure returns FlowToolBuildError or
// flowFileError. Cancellation completes early with the files processed so far.
func (a *App) RunFlowAllLocales(ctx context.Context, opts FlowRunOptions, sink RunEventSink) (*FlowRunResult, error) {
	ctx = ctxOrBackground(ctx)
	a.InitRegistries()

	if opts.FlowName == "" {
		return nil, errors.New("flow name is required")
	}
	if len(opts.InputPaths) == 0 {
		return nil, errors.New("no input files specified")
	}
	proj := opts.Project
	if proj == nil {
		if opts.ProjectPath == "" {
			return nil, errors.New("a project is required (set Project or ProjectPath)")
		}
		p, err := project.LoadWithOptions(opts.ProjectPath, project.LoadOptions{SkipRequiresCheck: true})
		if err != nil {
			return nil, fmt.Errorf("load project: %w", err)
		}
		proj = p
	}
	spec := opts.Spec
	if spec == nil {
		spec = proj.Flow(opts.FlowName)
	}
	if spec == nil {
		return nil, fmt.Errorf("flow %q not found", opts.FlowName)
	}

	pctx := project.NewProjectContext(proj, opts.ProjectPath)
	source := string(pctx.SourceLocale)
	targets := opts.TargetLocales
	if len(targets) == 0 {
		targets = localeStrings(pctx.TargetLocales)
	}

	// THE locale-pass selection (shared with the CLI's plain project
	// flow-run in RunFromProject). nil → source-only: run once, no target.
	passes := flow.ResolveFlowLocales(spec, flow.BuildToolInfoMap(a.ToolReg), source, targets)
	if passes == nil {
		passes = [][]string{{source}}
	}

	// The tool builders speak cobra (flag lookups, project discovery); an
	// embedded run drives them through a synthetic command bound to this
	// recipe, the RunUp pattern, so resource resolution (project content memory,
	// terms, voice profile) binds to THIS project, never a cwd walk.
	cmd := NewEnvCommand(ctx, "flow-run")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	AddProjectFlag(cmd)
	if opts.ProjectPath != "" {
		if err := cmd.Flags().Set(projectFlagName, opts.ProjectPath); err != nil {
			return nil, err
		}
	}

	// Standing project context + bindings for the run's tool assembly and
	// output-path resolution; restored on exit so an embedding App can be
	// reused.
	savedPctx, savedBindings, savedRedaction := a.ProjectContext, a.ProjectBindings, a.flowRedaction
	savedSource, savedTarget, savedFeedback := a.SourceLang, a.TargetLang, a.flowReviewFeedback
	defer func() {
		a.ProjectContext, a.ProjectBindings, a.flowRedaction = savedPctx, savedBindings, savedRedaction
		a.SourceLang, a.TargetLang, a.flowReviewFeedback = savedSource, savedTarget, savedFeedback
	}()
	endRepeats := a.beginReviewRepeats(ctx)
	defer endRepeats(cmd.ErrOrStderr())
	a.ProjectContext = pctx
	if source != "" {
		a.SourceLang = source
	}

	// The venue caveat goes to the process's own stderr rather than to cmd: the
	// synthetic command above discards its error stream on purpose, because it
	// carries tool-assembly noise an embedder should not see. This is not that:
	// it says the recipe's coordinates govern here and would not govern a server
	// run, so discarding it would be the one thing worse than printing it.
	a.WarnUnsyncedCoordinates(os.Stderr, proj)

	// Governance is per collection: the input set splits into one group per
	// distinct (voice profile, terms) binding, and each group runs the flow with
	// its own bindings and its own tool chain. A recipe where no collection
	// overrides anything yields exactly one group holding every input, so the
	// pass structure, the event stream and the tool assembly are unchanged.
	groups, err := a.groupInputsByBinding(cmd, proj, pctx.ProjectDir, opts.InputPaths)
	if err != nil {
		return nil, err
	}
	// Without a recipe path there is nothing to resolve bindings from, and an
	// embedder's own standing context on the App is left alone.
	//
	// A cancelled run ends early with a terminal event, never an error. The
	// check sits where each pass resolves, so a genuine store fault still
	// surfaces.
	//
	// Each pass resolves its own group's bindings for its own locale: the term
	// rules in them are the wording approved for that target, so one set shared
	// across the passes would carry the rules of none of them.
	groupBindings := a.newLocaleBindings(cmd, proj, opts.ProjectPath)
	bound := opts.ProjectPath != ""

	// The run's own project store: the files it writes are half the deliverable,
	// and the `targets/<locale>` overlays it commits are the half a later merge
	// replays and the status panel counts. A run that records nothing leaves the
	// store reading "never translated" over content that is translated.
	projStore := a.openProjectBlockStore(ctx)

	emit := func(ev FlowRunEvent) {
		if sink == nil {
			return
		}
		ev.Flow = opts.FlowName
		sink(ev)
	}

	start := time.Now()
	totalFiles := len(opts.InputPaths) * len(passes)
	var filesDone atomic.Int64
	var outputs []string
	// leftOut are the files whose target holds another language (isLeftOut).
	var leftOut []error
	// canceled records that cancellation stopped the run before its last file.
	var canceled bool

	// Pipeline metrics from the spec's step names (the labels a UI renders),
	// snapshotted on a ticker while the run is live.
	stepNames := make([]string, len(spec.Steps))
	for i, s := range spec.Steps {
		stepNames[i] = s.Tool
	}
	metrics := flow.NewPipelineMetrics(stepNames)
	if sink != nil {
		interval := opts.MetricsInterval
		if interval <= 0 {
			interval = flowMetricsIntervalDefault
		}
		ticker := time.NewTicker(interval)
		stopTick := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			for {
				select {
				case <-ticker.C:
					emit(FlowRunEvent{Type: FlowEventPipelineMetrics, Steps: metrics.Snapshot()})
				case <-stopTick:
					return
				}
			}
		})
		defer func() {
			ticker.Stop()
			close(stopTick)
			wg.Wait()
		}()
	}

	emit(FlowRunEvent{Type: FlowEventState, Message: "running"})

	// Live block progress from AI tools, forwarded onto the sink.
	var onProgress func(aiprovider.ProgressEvent)
	if sink != nil {
		onProgress = func(e aiprovider.ProgressEvent) {
			var msg string
			if e.TotalBlocks > 0 {
				msg = fmt.Sprintf("[%d/%d]", e.Block, e.TotalBlocks)
			} else {
				msg = fmt.Sprintf("[%d]", e.Block)
			}
			if e.Thinking != "" {
				think := e.Thinking
				if len(think) > 80 {
					think = think[:77] + "..."
				}
				msg += " " + think
			}
			emit(FlowRunEvent{
				Type: FlowEventProgress, Message: msg,
				FileIndex: int(filesDone.Load()), FileCount: totalFiles,
			})
		}
	}

	// Committed source approvals, read once for the whole run and stamped onto
	// each block as it leaves the reader. Without this the in-flow translate-after stage
	// re-derives readiness from the checks alone, so a run would hold a unit
	// `kapi status` reports as approved.
	seedSourceState, seedErr := a.SourceStateSeeder(ctx, pctx.Project, pctx.ProjectDir, string(pctx.SourceLocale))
	if seedErr != nil && !errors.Is(seedErr, context.Canceled) {
		// A real read failure is fatal rather than silent: without the approvals
		// translate_after would hold units the project has already established,
		// and a run that quietly translated nothing would look like a converged
		// one. Cancellation is not that, the run is being torn down, and the
		// same convention governs the feeder's error below.
		return nil, fmt.Errorf("read source approvals: %w", seedErr)
	}

	seedWording, closeWording, werr := a.sourceWordingHook(ctx, spec, pctx.ProjectDir, string(pctx.SourceLocale))
	if werr != nil && !errors.Is(werr, context.Canceled) {
		return nil, werr
	}
	defer closeWording()
	seedSourceState = thenBlockHook(seedSourceState, seedWording)

	runPass := func(pass []string, group bindingGroup) error {
		// Target locale is the second element of the pass (if present).
		lang := ""
		if len(pass) > 1 {
			lang = pass[1]
		}
		emit(FlowRunEvent{
			Type: FlowEventState, Locale: lang,
			Message: fmt.Sprintf("Running for %s (%d files)...", lang, len(group.Inputs)),
		})

		// Tools are rebuilt per pass: the target locale is baked into tool
		// config, and each pass's cleanup releases what its assembly opened.
		// The group's bindings for this locale are on the App before assembly,
		// because that is where they reach the steps (buildProjectFlowTools →
		// applyBindings).
		a.TargetLang = lang
		if bound && ctx.Err() == nil {
			b, berr := groupBindings.at(group.Point, lang)
			if berr != nil {
				return berr
			}
			a.ProjectBindings = b
		}
		a.flowRedaction = &group.Redaction
		fb, ferr := a.reviewFeedbackFor(ctx, pctx.Project, pctx.ProjectDir, lang, group.Inputs)
		if ferr != nil {
			return ferr
		}
		a.flowReviewFeedback = fb
		rCtx := flow.ResourceContext{ProjectDir: pctx.ProjectDir, SourceLocale: source, TargetLocale: lang}
		tools, cleanup, err := a.buildProjectFlowTools(cmd, opts.FlowName, spec, &rCtx, onProgress)
		if err != nil {
			return err
		}
		defer cleanup()
		defer func(built []tool.Tool) {
			for _, line := range leftOutLines(built...) {
				emit(FlowRunEvent{
					Type: FlowEventProgress, Locale: lang, Message: line,
					FileIndex: int(filesDone.Load()), FileCount: totalFiles,
				})
			}
		}(tools)
		tools = flow.WrapWithMetrics(tools, metrics)
		// Outside the metrics wrapper, so the span covers the whole run.
		tools = flow.WrapWithSpans(tools)

		for _, inputPath := range group.Inputs {
			if ctx.Err() != nil {
				canceled = true
				return nil
			}
			metrics.Reset()
			emit(FlowRunEvent{
				Type: FlowEventProgress, Locale: lang,
				FileIndex: int(filesDone.Load()), FileCount: totalFiles, FilePath: inputPath,
			})

			// Canonical output resolution: the matched project content
			// item's target template, else the <base>_<lang><ext> sibling.
			outputPath, oerr := a.resolveOutputPath(inputPath, "")
			if isLeftOut(oerr) {
				leftOut = append(leftOut, oerr)
				continue
			}
			if oerr != nil {
				return oerr
			}
			// The recipe's word on this file: the item whose glob claims it names
			// both the format and the format.config the run must read it under,
			// exactly as every other derivation over the project resolves them.
			item := a.projectItemFor(inputPath)
			detectFormat := func(path string) registry.FormatID {
				if declared := itemFormatName(item); declared != "" {
					return registry.FormatID(declared)
				}
				return registry.FormatID(pctx.DetectFormat(a.FormatReg, path))
			}
			// A traced run records each file on a recorder of its own through
			// a chain wrapped for that file: the pass's chain is shared by every
			// file, and a wrapper bound to one file's recorder must not outlive
			// it.
			fileTools := tools
			var recorder *flow.TraceRecorder
			if opts.Trace && sink != nil {
				recorder = flow.NewTraceRecorder()
				recorder.SetLimits(opts.TraceLimits)
				fileTools = wrapWithTracing(tools, recorder)
			}
			home, docs := a.flowDocuments(ctx, cmd, pctx.ProjectDir)
			runner := flow.NewFileRunner(flow.FileRunnerConfig{
				FormatReg:    a.FormatReg,
				SourceLocale: pctx.SourceLocale,
				Encoding:     pctx.Encoding,
				Store:        projStore,
				ProjectRoot:  pctx.ProjectDir,
				DetectFormat: detectFormat,
				ConfigureReader: func(reader format.DataFormatReader, fmtName registry.FormatID) error {
					return pctx.ConfigureReaderFor(reader, string(fmtName), item)
				},
				ConfigureWriter: func(writer format.DataFormatWriter, fmtName registry.FormatID) error {
					return pctx.ConfigureWriterFor(writer, string(fmtName), item)
				},
				SeedBlockState: thenBlockHook(seedSourceState, keepAsWrittenHook(pctx.Project, pctx.ProjectDir)),

				TargetElsewhere: a.targetElsewhere(inputPath, model.LocaleID(lang)),
				Recorder:        recorder,
				Home:            home,
				Documents:       docs,
			})
			if err := runner.RunFile(ctx, opts.FlowName, fileTools, inputPath, outputPath, lang); err != nil {
				// Final metrics snapshot so a UI preserves counts at failure.
				emit(FlowRunEvent{Type: FlowEventPipelineMetrics, Steps: metrics.Snapshot()})
				return &flowFileError{Path: inputPath, Locale: lang, Err: err}
			}
			filesDone.Add(1)
			outputs = append(outputs, outputPath)
			emit(FlowRunEvent{
				Type: FlowEventFileDone, Locale: lang,
				FilePath: inputPath, OutputPath: outputPath,
			})
			if recorder != nil {
				emit(FlowRunEvent{
					Type: FlowEventFileTrace, Locale: lang,
					FilePath: inputPath, OutputPath: outputPath,
					Trace: newFlowTraceIn(pctx.ProjectDir, opts.FlowName, string(detectFormat(inputPath)), inputPath, outputPath, recorder, stepNames),
				})
			}
		}
		return nil
	}

passLoop:
	for _, pass := range passes {
		if ctx.Err() != nil {
			canceled = true
			break
		}
		for _, group := range groups {
			if err := runPass(pass, group); err != nil {
				// Cancellation mid-file surfaces as a wrapped context error from
				// the runner; per the documented contract it is not a run error:
				// stop the loop so the complete event and totals still emit.
				if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
					canceled = true
					break passLoop
				}
				return nil, err
			}
		}
	}

	duration := time.Since(start)
	done := int(filesDone.Load())
	emit(FlowRunEvent{Type: FlowEventPipelineMetrics, Steps: metrics.Snapshot()})
	emit(FlowRunEvent{
		Type:       FlowEventComplete,
		DurationMs: duration.Milliseconds(), FilesProcessed: done,
		Message: fmt.Sprintf("Completed %d files for %d locale passes in %s",
			done, len(passes), duration.Round(time.Millisecond)),
	})

	if err := leftOutFiles(leftOut); err != nil {
		return nil, err
	}
	return &FlowRunResult{
		Flow:           opts.FlowName,
		LocalePasses:   passes,
		FilesProcessed: done,
		OutputPaths:    outputs,
		Duration:       duration,
		Canceled:       canceled,
	}, nil
}

// buildProjectFlowTools assembles the tool chain for one locale pass of a
// project flow spec, the single implementation behind both the CLI's project
// flow-run (runProjectStepsOver) and the multi-locale orchestrator
// (RunFlowAllLocales). It runs the AD-006 placement gate over the compiled
// steps graph, resolves each step's config (resource references + project
// bindings/presets, via toolFromStep), injects the project content memory into
// content memory-requiring steps, and optionally wires a live AI progress callback into
// every step. The returned cleanup releases every resource the assembly
// opened (e.g. SQLite content memory handles); callers must run it after the pass, the
// desktop's former hand-rolled copy leaked exactly this contract.
//
// Step failures are returned wrapped in a *FlowToolBuildError (transparent
// Error(), so CLI messages are unchanged) carrying the step's tool name and
// the pass's target locale for venue-specific rendering.
func (a *App) buildProjectFlowTools(cmd Command, flowName string, spec *flow.StepsSpec, rCtx *flow.ResourceContext, onProgress func(aiprovider.ProgressEvent)) ([]tool.Tool, func(), error) {
	if len(spec.SourceTransforms) > 0 {
		return nil, nil, fmt.Errorf("flow %q uses the removed source_transforms stage (AD-006): list transformers as ordered steps", flowName)
	}
	// A parallel: step is parsed with the recipe but no host runs one, so the
	// flow is refused here, before any step is built or any file is read.
	if err := flow.CheckSequential(spec.Steps); err != nil {
		return nil, nil, fmt.Errorf("flow %q: %w", flowName, err)
	}
	// Transformer placement gate (AD-006) over the compiled steps graph:
	// unconditional at load, like the built-in flow path. The gate sees each
	// node's preset-merged config (defaults.tools), so a preset that enables
	// entity detection drives the same contract resolution the runtime uses.
	if nodes, edges, err := flow.StepsToGraph(spec); err == nil {
		if b := a.ProjectBindings; b != nil && len(b.ToolPresets) > 0 {
			for i := range nodes {
				nodes[i].Config = MergeToolPreset(b.ToolPresets[nodes[i].Name], nodes[i].Config)
			}
		}
		def := &flow.FlowDefinition{ID: flowName, Name: flowName, Nodes: nodes, Edges: edges}
		// The tools are built once for every file of the pass, so a policy
		// declared for any of them holds the flow to the coverage check.
		if err := a.checkFlowPlacement(def, a.flowRequiresRedaction("")); err != nil {
			return nil, nil, err
		}
	}

	var cleanups []func()
	cleanup := func() {
		for _, fn := range cleanups {
			fn()
		}
	}

	var tools []tool.Tool
	entitiesProduced := false // an earlier step produces the entity port
	for _, step := range spec.Steps {
		if onProgress != nil {
			// Live progress for AI tools; non-marshalable config values are
			// skipped by schema decoding, so tools that don't read the key
			// ignore it (the desktop runner's historical injection).
			step.Config = mergeFlowNodeConfig(step.Config, map[string]any{"onProgress": onProgress})
		}
		t, stepCleanup, err := a.toolFromStep(step, cmd, rCtx)
		if stepCleanup != nil {
			cleanups = append(cleanups, stepCleanup)
		}
		if err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("flow %q: %w", flowName, &FlowToolBuildError{Tool: step.Tool, Locale: a.TargetLang, Err: err})
		}
		if err := cmp.Or(a.checkRedactEntities(flowName, t, entitiesProduced), refuseTypedInstruction(flowName, t, cmd)); err != nil {
			cleanup()
			return nil, nil, err
		}
		if info := a.ToolReg.ResolveToolInfo(registry.ToolID(step.Tool), step.Config); info != nil {
			for _, p := range info.Produces {
				if p.Type == string(model.OverlayEntity) {
					entitiesProduced = true
				}
			}
		}
		tools = append(tools, t)
	}
	return tools, cleanup, nil
}

// BuildProjectFlowTools assembles the placement-gated tool chain for one
// (source, target) pass of a project flow spec, scoped to the given project
// context. It owns the synthetic command and resource context the assembly
// needs. An embedding surface (the MCP run_flow porcelain) gets the same AD-006
// gate and binding resolution as the CLI without reproducing them.
//
// The inputPath argument names the one file the chain will process. A redact
// step that names no rules of its own redacts under the policy that governs
// that file, as a `kapi run` over the file does. The returned cleanup
// releases resources the assembly opened and must run after the pass.
func (a *App) BuildProjectFlowTools(ctx context.Context, flowName string, spec *flow.StepsSpec, pctx *project.ProjectContext, projectPath, inputPath, src, tgt string) ([]tool.Tool, func(), error) {
	cmd := NewEnvCommand(ctx, "mcp-flow")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	AddProjectFlag(cmd)
	if projectPath != "" {
		if err := cmd.Flags().Set(projectFlagName, projectPath); err != nil {
			return nil, nil, err
		}
	}
	savedPctx, savedRedaction, savedFeedback := a.ProjectContext, a.flowRedaction, a.flowReviewFeedback
	savedSrc, savedTgt := a.SourceLang, a.TargetLang
	a.ProjectContext = pctx
	a.SourceLang, a.TargetLang = src, tgt
	resolved := pctx.Project.RedactionForPath(redactionPath(pctx.ProjectDir, inputPath))
	a.flowRedaction = &resolved
	defer func() {
		a.ProjectContext, a.flowRedaction, a.flowReviewFeedback = savedPctx, savedRedaction, savedFeedback
		a.SourceLang, a.TargetLang = savedSrc, savedTgt
	}()
	fb, err := a.reviewFeedbackFor(ctx, pctx.Project, pctx.ProjectDir, tgt, []string{inputPath})
	if err != nil {
		return nil, nil, err
	}
	a.flowReviewFeedback = fb
	rCtx := &flow.ResourceContext{ProjectDir: pctx.ProjectDir, SourceLocale: src, TargetLocale: tgt}
	return a.buildProjectFlowTools(cmd, flowName, spec, rCtx, nil)
}
