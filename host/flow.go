package host

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/terms/termtypes"

	"io"

	"github.com/mattn/go-isatty"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/format"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/safeio"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/host/flowdef"
	"github.com/neokapi/neokapi/host/output"
	sqlmemory "github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/leverage"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	sqlterms "github.com/neokapi/neokapi/terms"
	"golang.org/x/sync/errgroup"
)

// RunFlow executes a flow by name with the given input files.
func (a *App) RunFlow(ctx context.Context, cmd Command, flowName string) error {
	inputPaths, _ := cmd.Flags().GetStringSlice("input")
	// Directories and globs expand exactly as the tool runner expands them
	// (recursive, hidden dirs and junk files skipped), so the flow-backed
	// porcelain keeps the old tool commands' ergonomics: `kapi
	// pseudo-translate frontend/i18n` processes the catalog directory.
	if len(inputPaths) > 0 {
		expanded, err := resolveFiles(inputPaths)
		if err != nil {
			return err
		}
		inputPaths = expanded
	}
	concurrency, _ := cmd.Flags().GetInt("concurrency")

	if explain, _ := cmd.Flags().GetBool("explain"); explain {
		sink, err := a.resolveRunSink(cmd, nil, inputPaths)
		if err != nil {
			return err
		}
		return explainBindings(cmd.OutOrStdout(), flowName, inputPaths, sink)
	}

	if err := refusePackWithoutKpz(cmd, inputPaths); err != nil {
		return err
	}
	if len(inputPaths) > 0 {
		if a.TargetLang == "" {
			// The flow's own language, such as qps for pseudo-translate.
			a.TargetLang = a.toolDefaultLocale(flowName)
		}
		outputFlag, _ := cmd.Flags().GetString("output")
		// Running a flow on a .kpz transforms the workspace IN PLACE
		// (appends overlays); output files come later from `kapi merge`. The
		// target locale may come from the workspace recipe, so this runs
		// before the --target-lang requirement below.
		if kpzWorkspaceInput(inputPaths) {
			if outputFlag != "" {
				return errKpzTransformOutput
			}
			doPack, _ := cmd.Flags().GetBool("pack")
			// An ad-hoc flow needs a target language on a plain file too.
			return a.transformKpzInPlace(ctx, inputPaths[0], flowName, func() ([]tool.Tool, func(), error) {
				return a.buildFlowTools(flowName, inputPaths[0], cmd)
			}, a.TargetLang, "", false, doPack)
		}
		if a.TargetLang == "" {
			return errors.New("--target-lang is required")
		}
		sink, err := a.resolveRunSink(cmd, nil, inputPaths)
		if err != nil {
			return err
		}
		// A missing key refuses before any file is written, as `kapi up`
		// refuses before its first pass. These files are named on the command
		// line, so no plan can show the provider goes uncalled.
		if spec := builtInFlowSteps(flowName, runFlagToolConfig(cmd)); spec != nil {
			var proj *project.KapiProject
			if a.ProjectContext != nil {
				proj = a.ProjectContext.Project
			}
			if err := a.RunAISetupRefusal(ctx, cmd, proj, "", flowName, spec,
				[]model.LocaleID{model.LocaleID(a.TargetLang)}, true); err != nil {
				return err
			}
		}
		// A media file whose engine is not loaded gets no target, as in a
		// convergence run: its speech or image text would never be read.
		inputPaths, err = a.setAsideMediaWithoutEngine(cmd.ErrOrStderr(), inputPaths)
		if err != nil {
			return err
		}
		if len(inputPaths) == 1 {
			return a.runSingleFile(ctx, cmd, flowName, inputPaths[0], sink)
		}
		return a.runMultipleFiles(ctx, cmd, flowName, inputPaths, concurrency, sink)
	}

	return errors.New("--input (-i) is required")
}

// AddFlowRunFlags registers the common flow-execution flags (provider/model/
// tm/terms/source-lang/target-lang/parallel-blocks/trace/…) on cmd. The
// built-in `kapi up` gets these via NewUpCmd; the kapi-bowrain plugin, which
// owns the `up` verb when installed, calls this so its up presents the exact
// same flag surface and ExecuteUp stays byte-identical.
func (a *App) AddFlowRunFlags(cmd Command) { a.addFlowRunFlags(cmd) }

// providerFlagUsage describes --provider from the AI provider registry, and
// names the offline demo provider for a first run with no credentials.
func providerFlagUsage() string {
	return fmt.Sprintf("AI provider: %s. %s works offline with no credentials and writes illustrative output, for trying kapi",
		strings.Join(aiprovider.ProviderNames(), ", "), aiprovider.Demo)
}

// addFlowRunFlags registers the common flags for flow execution commands.
func (a *App) addFlowRunFlags(cmd Command) {
	a.AddProcessingFlags(cmd)
	cmd.Flags().StringSliceP("input", "i", nil, "input file path(s); repeat for multiple files")
	cmd.Flags().StringP("output", "o", "", "output path or template (e.g. ./out/{name}_{lang}.{ext})")
	addConcurrencyFlag(cmd)
	AddRunConfigFlags(cmd)
	addTraceFlag(cmd)
	cmd.Flags().Bool("pack", false, "when transforming a .kpz, also eject the result to the .kpz (auto-pack)")
	addParallelBlocksFlag(cmd)
	addStoreFlags(cmd)
	cmd.Flags().Bool("explain", false, "print the resolved source → sink bindings and exit without running")
	// The exec commands have carried this pair since they gained a file list;
	// the flow commands take a file list too and had neither, so there was no
	// way to ask a flow run to be strict about a format it could not read.
	addStrictFlags(cmd)
	cmd.Flags().Bool(printOpsFlag, false, printOpsUsage)
}

// explainBindings prints the source → sink bindings of a flow run without
// executing it (kapi run --explain). With no -i the source is the project store.
// sink is the one the run itself would use (resolveRunSink). See AD-026.
func explainBindings(w io.Writer, flowName string, inputPaths []string, sink runSink) error {
	var src flow.Locator
	if len(inputPaths) > 0 {
		src = flow.ParseLocator(inputPaths[0])
	} else {
		src = flow.Locator{Scheme: flow.SchemeStore}
	}

	_, err := fmt.Fprintf(w, "flow %s: %s → %s\n", flowName, src.Explain(), sink.Explain())
	return err
}

// explainProjectFlowRun renders the plan for a project-defined flow run
// without executing it: the project-path counterpart of explainBindings
// (kapi run <project-flow> --explain), sharing its source → sink rendering.
// One binding line per resolved input (explicit -i or content-derived), then
// the locale pass(es) the run would execute. Plan only: no tool is built, no
// store or content memory is opened, and nothing is written (#1295).
func explainProjectFlowRun(w io.Writer, flowName string, inputPaths []string, sink runSink, locales []string) error {
	for _, in := range inputPaths {
		if err := explainBindings(w, flowName, []string{in}, sink); err != nil {
			return err
		}
	}
	shown := make([]string, 0, len(locales))
	for _, l := range locales {
		if l != "" {
			shown = append(shown, l)
		}
	}
	if len(shown) > 0 {
		if _, err := fmt.Fprintf(w, "locales: %s\n", strings.Join(shown, ", ")); err != nil {
			return err
		}
	}
	return nil
}

// FlowListing returns the flows `kapi flows` lists for the recipe at
// recipePath ("" when none is in scope): the built-in compositions, then the
// project's own flows. A name is listed once, for the flow `kapi run` resolves
// it to (ResolveProjectFlow): a project flow replaces the built-in of its
// name, and carries the path it is declared in. A recipe that does not load
// still lists the built-in flows, with the error saying why the project's are
// missing.
func FlowListing(recipePath string) ([]output.FlowInfo, error) {
	projectFlows, err := projectFlowInfosAt(recipePath)
	declared := make(map[string]bool, len(projectFlows))
	for _, f := range projectFlows {
		declared[f.Name] = true
	}
	var flows []output.FlowInfo
	for _, f := range builtinComposedFlows() {
		if !declared[f.Name] {
			flows = append(flows, f)
		}
	}
	return append(flows, projectFlows...), err
}

// ListFlows outputs the list of available flows: FlowList for the recipe in
// scope.
func (a *App) ListFlows(cmd Command) error {
	recipePath, err := ResolveProjectPath(cmd)
	if err != nil {
		return err
	}
	flows, err := FlowList(recipePath)
	if err != nil {
		// The built-in flows still list; the project's are named as missing
		// rather than silently absent.
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", err)
	}
	return output.Print(cmd, output.FlowsListOutput{Flows: flows, Total: len(flows)})
}

// FlowList is the one list of flows every surface shows (`kapi flows`, the
// MCP list_flows tool, Kapi Desktop): FlowListing for the recipe at
// recipePath. The error is FlowListing's, with the list still filled.
func FlowList(recipePath string) ([]output.FlowInfo, error) {
	return FlowListing(recipePath)
}

// FlowSource names where a listed flow comes from, in the terms
// ResolveProjectFlow uses: FlowSourceInline for a flow the recipe at
// recipePath declares under `flows:`, FlowSourceFile for one from its
// `flows_dir:`, and FlowSourceBuiltin for kapi's own.
func FlowSource(f output.FlowInfo, recipePath string) string {
	switch {
	case f.Path == "":
		return FlowSourceBuiltin
	case f.Path == recipePath:
		return FlowSourceInline
	default:
		return FlowSourceFile
	}
}

// projectFlowInfosAt lists the flows the recipe at path declares: inline under
// `flows:`, then one per file in the recipe's `flows_dir:`, each set ordered by
// name. A file whose name an inline flow already has is left out, since `kapi
// run` resolves that name to the inline flow. A file that does not describe a
// runnable flow is listed with its problem as the description. Nil when path
// is ""; an error when the recipe does not load.
func projectFlowInfosAt(path string) ([]output.FlowInfo, error) {
	if path == "" {
		return nil, nil
	}
	proj, err := project.Load(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w; its flows are not listed", DisplayName(path), err)
	}

	var infos []output.FlowInfo
	inline := proj.FlowNames()
	slices.Sort(inline)
	for _, name := range inline {
		info := output.FlowInfo{Name: name, Path: path}
		if spec := proj.Flow(name); spec != nil {
			info.Steps = len(spec.Steps)
		}
		infos = append(infos, info)
	}
	for _, def := range project.ListDirFlowsIn(filepath.Dir(path), proj.FlowsDirIn(filepath.Dir(path))) {
		if proj.Flow(def.Name) != nil {
			continue
		}
		info := output.FlowInfo{Name: def.Name, Description: def.Description, Path: def.Path}
		if def.Err != nil {
			info.Description = def.Err.Error()
		} else {
			info.Steps = len(def.Spec.Steps)
		}
		infos = append(infos, info)
	}
	return infos, nil
}

// builtinComposedFlows returns the list of built-in composed flows
// (multi-tool pipelines with 2+ tool nodes). Single-tool operations are
// exposed as top-level tool commands instead.
func builtinComposedFlows() []output.FlowInfo {
	var composed []output.FlowInfo
	for _, def := range flowdef.BuiltInFlows() {
		toolCount := 0
		for _, n := range def.Nodes {
			if n.Type == flow.NodeTool {
				toolCount++
			}
		}
		if toolCount >= 2 {
			composed = append(composed, output.FlowInfo{
				Name:        def.ID,
				Description: def.Description,
			})
		}
	}
	return composed
}

// RunSingleFile runs a flow over one file, with the sink that -o or the run's
// place gives it.
func (a *App) RunSingleFile(ctx context.Context, cmd Command, flowName, inputPath string) error {
	sink, err := a.resolveRunSink(cmd, nil, []string{inputPath})
	if err != nil {
		return err
	}
	return a.runSingleFile(ctx, cmd, flowName, inputPath, sink)
}

func (a *App) runSingleFile(ctx context.Context, cmd Command, flowName, inputPath string, dest runSink) error {
	// A check step in the chain needs somewhere to report, and the chain is
	// built below, so the collector is armed first and read at the run's own
	// output.
	defer a.beginFlowFindings(flowName)()

	// Resolve format with optional preset syntax (e.g., "okf_html:strict").
	fmtName := a.FormatFlag
	var mergedConfig map[string]any
	if fmtName != "" {
		var err error
		fmtName, mergedConfig, err = a.resolveFormatRef(fmtName)
		if err != nil {
			return err
		}
	}

	// Build tools.
	flowTools, cleanup, err := a.buildFlowTools(flowName, inputPath, cmd)
	if err != nil {
		return err
	}
	defer cleanup()

	// Wrap IO-bound tools with ParallelBlockTool.
	if parallelBlocks := a.parallelBlocksFor(cmd, flowName); parallelBlocks > 1 {
		for i, ft := range flowTools {
			flowTools[i] = tool.NewParallelBlockTool(ft, parallelBlocks)
		}
	}

	// Wrap with TracingTool if --trace is set.
	tracePath, _ := cmd.Flags().GetString("trace")
	var recorder *flow.TraceRecorder
	if tracePath != "" {
		recorder = flow.NewTraceRecorder()
		flowTools = wrapWithTracing(flowTools, recorder)
	}

	// Wrap with pipeline metrics (outermost wrapper).
	stepNames := make([]string, len(flowTools))
	for i, t := range flowTools {
		stepNames[i] = t.Name()
	}
	metrics := flow.NewPipelineMetrics(stepNames)
	flowTools = flow.WrapWithMetrics(flowTools, metrics)
	// Outside the metrics wrapper, so the span covers the whole run.
	flowTools = flow.WrapWithSpans(flowTools)

	// Start TTY progress ticker (200ms) if interactive.
	jsonOut, _ := cmd.Flags().GetBool("json")
	showStepProgress := !a.Quiet && !jsonOut && isatty.IsTerminal(os.Stderr.Fd())
	var stopProgress func()
	if showStepProgress {
		stopProgress = startStepProgress(os.Stderr, metrics)
	}

	// NDJSON progress (--progress jsonl): the flow-run event vocabulary on
	// stderr, so machine consumers get the same event stream the desktop
	// run sink receives.
	sink, progressReport := progressSink(cmd)
	emit := func(ev FlowRunEvent) {
		if sink != nil {
			ev.Flow = flowName
			ev.Locale = a.TargetLang
			sink(ev)
		}
	}
	runStart := time.Now()
	emit(FlowRunEvent{Type: FlowEventState, Message: "running"})
	emit(FlowRunEvent{Type: FlowEventProgress, FileIndex: 0, FileCount: 1, FilePath: inputPath})

	// In project mode, run against the project's block cache so SessionTools
	// cache per-block work as overlays. A later run then skips already-done
	// steps, and the project's working state is packable (AD-025 §5). Project
	// mode also opens the document cache (L1): the runner parses each source
	// once and replays it on a later run. Both caches rebuild from the files,
	// and the output is identical either way.
	//
	// The block store is a view on the App's project store, and the App owns
	// that handle for as long as it lives, so it stays open here.
	var projStore blockstore.Store
	var runnerCache flow.PartCache
	var runnerCacheKey string
	if a.ProjectContext != nil {
		// A run that keeps nothing takes no project store: its steps would
		// commit their work there.
		if !dest.writesNothing() {
			if s := a.openProjectBlockStore(ctx); s != nil {
				projStore = s
			}
		}
		closeCache, err := a.openParseCache(a.ProjectContext.ProjectDir)
		if err != nil {
			return err
		}
		defer closeCache()
		runnerCache, runnerCacheKey = a.runnerPartCache(a.ProjectContext.ProjectDir, mergedConfig)
	}

	// A store sink (AD-026 §3/§5), the default in a project: the run commits its
	// `targets/<locale>` overlays to the project store and emits no file.
	// Materializing the translated files is then a separate `kapi merge`. A
	// `none` sink emits no file either, and commits nothing.
	processOnly := dest.commits() && projStore != nil
	if dest.commits() && dest.declared && projStore == nil {
		return errSinkNeedsStore
	}
	if processOnly {
		// A merge writes nothing into a target in another language, so
		// nothing is drafted for it.
		if _, _, err := a.projectItemTargetPath(inputPath, a.TargetLang); isLeftOut(err) {
			return err
		}
	}
	if (processOnly || dest.writesNothing()) && a.printOps != nil {
		// Such a run writes no file, so it has no change set to print, and a
		// run that prints writes nothing into the store either.
		a.notePrintsNoFile(inputPath)
		return nil
	}

	// The recipe's word on this file: the project's format defaults overlaid by
	// the claiming item's own format.config, which is where the extraction rules
	// that separate content from identifiers are declared.
	item := a.projectItemFor(inputPath)

	// Build reader configuration callback: applies preset config + the recipe's
	// configuration for this item.
	// The runner builds the reader, and this callback is where it passes
	// through, so it is also the only place to catch the instance whose
	// diagnostics say what the run could not translate.
	var readReader format.DataFormatReader
	defer func() { a.reportReaderDiagnostics(cmd, inputPath, readReader) }()

	configureReader := func(reader format.DataFormatReader, detectedFmt registry.FormatID) error {
		readReader = reader
		if err := applyFormatConfig(reader, mergedConfig); err != nil {
			return fmt.Errorf("apply format config: %w", err)
		}
		if a.ProjectContext != nil {
			if err := a.ProjectContext.ConfigureReaderFor(reader, string(detectedFmt), item); err != nil {
				return fmt.Errorf("apply project format config: %w", err)
			}
		}
		return nil
	}

	// Build writer configuration callback: applies the shared output options
	// (output.bom / output.newline / output.encoding) plus the format's own
	// serialization keys, from preset config + the recipe's configuration for
	// this item.
	configureWriter := func(writer format.DataFormatWriter, fmtName registry.FormatID) error {
		if err := applyWriterOutputConfig(writer, mergedConfig); err != nil {
			return fmt.Errorf("apply writer output config: %w", err)
		}
		if a.ProjectContext != nil {
			if err := a.ProjectContext.ConfigureWriterFor(writer, string(fmtName), item); err != nil {
				return fmt.Errorf("apply project writer config: %w", err)
			}
		}
		return nil
	}

	// Project root so a process-only run keys its target overlays uniquely per
	// source file (blockstore.StoreKey) rather than by the collision-prone
	// file-local block id. Empty for ad-hoc (non-project) runs.
	projRoot := ""
	if a.ProjectContext != nil {
		projRoot = a.ProjectContext.ProjectDir
	}
	// The format the run reads this file with: the --format flag, else the one
	// the recipe's matching item declares, else registry detection. Declared
	// beats detected because every other derivation over this project (the
	// block store, coverage, checks, extract) resolves it that way, and a run
	// that detects differently numbers the document's blocks differently from
	// the store it writes into.
	declaredFormat := fmtName
	if declaredFormat == "" {
		declaredFormat = itemFormatName(item)
	}
	// With nothing declared, a project run detects within the recipe's
	// sources and engine preference, as the batch path (processFlowFile)
	// does; the runner falls back to the registry for a file those do not
	// read.
	detectFormat := a.projectDetectFormat()
	if declaredFormat != "" {
		detectFormat = func(string) registry.FormatID { return registry.FormatID(declaredFormat) }
	}

	home, docs := a.flowDocuments(ctx, cmd, projRoot)
	runner := flow.NewFileRunner(flow.FileRunnerConfig{
		FormatReg:       a.FormatReg,
		SourceLocale:    model.LocaleID(a.SourceLocale()),
		Encoding:        a.InputEncoding(),
		Recorder:        recorder,
		Store:           projStore,
		ProjectRoot:     projRoot,
		DetectFormat:    detectFormat,
		WriterFormat:    dest.writerFormat(),
		ConfigureReader: configureReader,
		ConfigureWriter: configureWriter,
		SeedBlockState:  a.readHook(projRoot),
		PartCache:       runnerCache,
		PartCacheKey:    runnerCacheKey,
		FormatProducer:  a.parseProducer,
		TargetElsewhere: a.targetElsewhere(inputPath, model.LocaleID(a.TargetLang)),
		Home:            home,
		Documents:       docs,
		LeftOut:         warnKeptTexts(cmd.ErrOrStderr()),
	})

	if processOnly || dest.writesNothing() {
		run := runner.RunFileProcessOnly
		if !processOnly {
			run = runner.RunFileDiscard
		}
		if err := run(ctx, flowName, flowTools, inputPath, a.TargetLang); err != nil {
			if stopProgress != nil {
				stopProgress()
			}
			return err
		}
		if stopProgress != nil {
			stopProgress()
		}
		// The trace covers the run, whether or not it writes a file.
		if tracePath != "" && recorder != nil {
			if err := a.writeTraceFile(tracePath, flowName, fmtName, inputPath, "", recorder, stepNames); err != nil {
				return err
			}
		}
		emit(FlowRunEvent{Type: FlowEventFileDone, FilePath: inputPath})
		emit(FlowRunEvent{
			Type:       FlowEventComplete,
			DurationMs: time.Since(runStart).Milliseconds(), FilesProcessed: 1,
		})
		if !a.Quiet {
			return a.printFlowRun(cmd, output.FlowRunOutput{
				FlowName:    flowName,
				InputPath:   inputPath,
				ProcessOnly: processOnly,
				NoTargetIn:  a.languageWithoutTarget(dest),
				Discarded:   !processOnly,
			})
		}
		return nil
	}

	// Resolve output path through the unified resolver: a matched project
	// content-item target (via core's ResolveTargetPath) when a .kapi project is
	// in scope and no explicit -o was given, otherwise the ad-hoc template or
	// the <basename>_<lang><ext> default.
	outputPath, err := a.resolveOutputPath(inputPath, dest.Path)
	if err != nil {
		if stopProgress != nil {
			stopProgress()
		}
		return err
	}
	if dest.Path != "" {
		// A destination the person named with -o may lie outside the project.
		home.PermitOutside(outputPath)
	}

	// Whole-image (target-asset) replacement: when the source is a binary asset
	// and a target variant already exists, it is authoritative. kapi can't
	// regenerate a real image variant, so it keeps that file rather than
	// reprocessing the source over it.
	srcFmt := fmtName
	if srcFmt == "" {
		if det, derr := a.FormatReg.Detect(inputPath, registry.DetectOptions{ExtensionOnly: true}); derr == nil {
			srcFmt = string(det)
		}
	}
	if preserveAssetVariantIn(a.projectRoot(), srcFmt, inputPath, outputPath) {
		if stopProgress != nil {
			stopProgress()
		}
		if !a.Quiet {
			out := output.FlowRunOutput{FlowName: flowName, InputPath: inputPath, OutputPath: outputPath}
			if err := a.printFlowRun(cmd, out); err != nil {
				return err
			}
		}
		return progressReport()
	}

	if err := runner.RunFile(ctx, flowName, flowTools, inputPath, outputPath, a.TargetLang); err != nil {
		if stopProgress != nil {
			stopProgress()
		}
		return err
	}
	if stopProgress != nil {
		stopProgress()
	}
	emit(FlowRunEvent{Type: FlowEventFileDone, FilePath: inputPath, OutputPath: outputPath})
	emit(FlowRunEvent{
		Type:       FlowEventComplete,
		DurationMs: time.Since(runStart).Milliseconds(), FilesProcessed: 1,
	})

	// Write trace JSON if --trace was set.
	if tracePath != "" && recorder != nil {
		detectedFmt := fmtName
		if detectedFmt == "" {
			detected, _ := a.FormatReg.Detect(inputPath, registry.DetectOptions{ExtensionOnly: true})
			detectedFmt = string(detected)
		}
		if err := a.writeTraceFile(tracePath, flowName, detectedFmt, inputPath, outputPath, recorder, stepNames); err != nil {
			return err
		}
	}

	if !a.Quiet {
		out := output.FlowRunOutput{
			FlowName:   flowName,
			InputPath:  inputPath,
			OutputPath: outputPath,
		}
		if err := a.printFlowRun(cmd, out); err != nil {
			return err
		}
	}
	// A truncated progress feed is reported after the result, so the deliverable
	// still lands and the consumer still learns its feed was incomplete.
	return progressReport()
}

// writeTraceFile serializes a trace to JSON and writes it to disk. toolNames is
// the ordered list of tool names (one per "tool-N" node) that labels the
// graph nodes; without it a node shows its bare "tool-N" id.
//
// Every failure is RETURNED: `--trace` is an explicit request for a file, so a
// run that writes none must not exit 0 (the user would open a visualizer on
// nothing). The batch path (runMultipleFiles) returns the same errors.
func (a *App) writeTraceFile(tracePath, flowName, fmtName, inputPath, outputPath string, recorder *flow.TraceRecorder, toolNames []string) error {
	trace := newFlowTraceIn(a.projectRoot(), flowName, fmtName, inputPath, outputPath, recorder, toolNames)
	traceJSON, err := json.MarshalIndent(trace, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal trace: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(tracePath), 0o755); err != nil {
		return fmt.Errorf("create trace dir %s: %w", filepath.Dir(tracePath), err)
	}
	if err := os.WriteFile(tracePath, traceJSON, 0o644); err != nil {
		return fmt.Errorf("write trace %s: %w", tracePath, err)
	}
	return nil
}

// writeBatchTrace writes a batch run's trace to tracePath, the file --trace
// names.
func writeBatchTrace(tracePath string, batchTrace *flow.BatchFlowTrace) error {
	traceJSON, err := json.MarshalIndent(batchTrace, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal batch trace: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(tracePath), 0o755); err != nil {
		return fmt.Errorf("create trace dir: %w", err)
	}
	if err := os.WriteFile(tracePath, traceJSON, 0o644); err != nil {
		return fmt.Errorf("write batch trace: %w", err)
	}
	return nil
}

// wrapWithTracing wraps each tool in a TracingTool recording to recorder, the
// i-th as node "tool-<i>" (the id newFlowTrace labels). Returns a new slice;
// the original is not modified, so a chain shared across files can be traced
// per file.
func wrapWithTracing(tools []tool.Tool, recorder *flow.TraceRecorder) []tool.Tool {
	wrapped := make([]tool.Tool, len(tools))
	for i, t := range tools {
		wrapped[i] = flow.NewTracingTool(t, fmt.Sprintf("tool-%d", i), recorder)
	}
	return wrapped
}

// newFlowTraceIn assembles the trace of one finished file run: the reader →
// tool-N → writer node list (toolNames label the tool nodes, in order), the
// recorder's events and part snapshots, and a clipped preview of the input
// and output files, read through the project at root (filePreviewIn).
func newFlowTraceIn(root, flowName, fmtName, inputPath, outputPath string, recorder *flow.TraceRecorder, toolNames []string) *flow.FlowTrace {
	traceNodes := []flow.TraceNode{
		{ID: "reader", Type: flow.NodeReader, Name: fmtName, Label: fmtName + " reader"},
	}
	for i, name := range toolNames {
		traceNodes = append(traceNodes, flow.TraceNode{
			ID: fmt.Sprintf("tool-%d", i), Type: flow.NodeTool, Name: name, Label: name,
		})
	}
	traceNodes = append(traceNodes, flow.TraceNode{
		ID: "writer", Type: flow.NodeWriter, Name: fmtName, Label: fmtName + " writer",
	})
	return &flow.FlowTrace{
		Name:        flowName,
		Description: fmt.Sprintf("%s flow on %s", flowName, filepath.Base(inputPath)),
		Nodes:       traceNodes,
		ChannelSize: 64,
		Events:      recorder.Events(),
		Parts:       recorder.Snapshots(),
		InputFile:   flow.TraceFile{Name: filepath.Base(inputPath), Format: fmtName, Preview: filePreviewIn(root, inputPath)},
		OutputFile:  flow.TraceFile{Name: filepath.Base(outputPath), Preview: filePreviewIn(root, outputPath)},
		DurationUs:  recorder.DurationUs(),
		Truncated:   recorder.Truncated(),
	}
}

// tracePreviewBytes is how much of a file a trace carries as its preview.
const tracePreviewBytes = 2000

// filePreview returns the head of a file for a trace, marked when clipped. It
// reads only what it shows, so a large input costs the preview and no more; a
// file that cannot be read previews as empty.
func filePreview(path string) string { return filePreviewIn("", path) }

// filePreviewIn is filePreview for a file of the project at root. A file
// beneath root is read through it, so one reached through a link out of the
// project previews as empty.
func filePreviewIn(root, path string) string {
	f, err := rootpath.Open(root, path)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, tracePreviewBytes+1)
	n, _ := io.ReadFull(f, buf)
	if n <= tracePreviewBytes {
		return string(buf[:n])
	}
	head := buf[:tracePreviewBytes]
	// Drop a rune the byte budget split; an invalid byte earlier in the file
	// is the file's own and stays.
	for i := len(head) - 1; i >= 0 && i >= len(head)-utf8.UTFMax; i-- {
		if utf8.RuneStart(head[i]) {
			if !utf8.FullRune(head[i:]) {
				head = head[:i]
			}
			break
		}
	}
	return string(head) + "\n... (truncated)"
}

// languageWithoutTarget is the run's language when the run leaves its result in
// the project store and no collection has a target in that language, so that
// `kapi merge` writes no file of it. It is "" for every other run.
func (a *App) languageWithoutTarget(dest runSink) string {
	if !dest.commits() || a.ProjectContext == nil || a.ProjectContext.Project == nil {
		return ""
	}
	proj := a.ProjectContext.Project
	same := func(l model.LocaleID) bool { return format.SameLanguage(l, model.LocaleID(a.TargetLang)) }
	for i := range proj.Collections {
		for _, item := range proj.Collections[i].EffectiveItems() {
			if slices.ContainsFunc(item.ResolvedTargetLanguages(nil, proj.Defaults), same) {
				return ""
			}
		}
	}
	return a.TargetLang
}

func (a *App) runMultipleFiles(ctx context.Context, cmd Command, flowName string, inputPaths []string, concurrency int, dest runSink) error {
	// One collector for the batch: the report covers the files this run's own
	// output line covers.
	defer a.beginFlowFindings(flowName)()

	// Mirror a directory-style -o against the batch's common input root (not
	// each file's own dir), so nested inputs keep their relative structure.
	// The exec tool runner uses the same base.
	outputBase := commonDirPrefix(inputPaths)
	if concurrency <= 0 {
		if a.ProjectContext != nil && a.ProjectContext.Concurrency > 0 {
			concurrency = a.ProjectContext.Concurrency
		} else {
			concurrency = runtime.NumCPU()
		}
	}

	// Check if batch tracing is enabled.
	tracePath, _ := cmd.Flags().GetString("trace")
	var batchStart time.Time
	var lanes chan int
	type fileTraceInfo struct {
		file     string
		format   string
		recorder *flow.TraceRecorder
		nodes    []flow.TraceNode
		startUs  int64
		endUs    int64
		lane     int
	}
	var traceInfos []*fileTraceInfo
	// Files passed over rather than processed. Reported once after the run: a
	// silent skip is how a batch comes to look complete while a format nobody
	// registered went by untouched.
	var skipped []string
	// unnamed holds the files passed over because their name cannot fill the
	// target template, each with the reason.
	var unnamed []string
	// Files that failed for a real reason. Collected rather than returned, so
	// one bad file does not take the readable ones down with it, and so the
	// report names every failure instead of whichever lost the race.
	var failures []error

	if tracePath != "" {
		batchStart = time.Now()
		// Lane allocator: goroutines acquire/release lane IDs.
		lanes = make(chan int, concurrency)
		for i := range concurrency {
			lanes <- i
		}
	}

	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(concurrency)

	// Global byte admission: SetLimit caps the number of concurrent files,
	// but the memory envelope is concurrency × per-file peak. The shared
	// Admission additionally caps total in-flight bytes, so a batch of huge
	// files serializes while small files still run wide. A file larger than
	// the whole budget acquires the full budget and runs alone (its
	// per-document safeio budget still bounds the read).
	admission := newFanoutAdmission()

	var mu sync.Mutex
	var processed int

	// NDJSON progress (--progress jsonl); the sink is mutex-guarded, so the
	// concurrent per-file goroutines may emit directly.
	sink, progressReport := progressSink(cmd)
	emit := func(ev FlowRunEvent) {
		if sink != nil {
			ev.Flow = flowName
			ev.Locale = a.TargetLang
			sink(ev)
		}
	}
	runStart := time.Now()
	emit(FlowRunEvent{Type: FlowEventState, Message: "running"})

	for fileIndex, inputPath := range inputPaths {
		g.Go(func() error {
			releaseAdmission, admErr := admission.Acquire(ctx, safeio.FileWeight(inputPath))
			if admErr != nil {
				return admErr
			}
			defer releaseAdmission()

			emit(FlowRunEvent{
				Type: FlowEventProgress, FileIndex: fileIndex, FileCount: len(inputPaths), FilePath: inputPath,
			})

			var recorder *flow.TraceRecorder
			var info *fileTraceInfo
			var lane int

			if tracePath != "" {
				lane = <-lanes
				recorder = flow.NewTraceRecorderWithStart(batchStart)
				info = &fileTraceInfo{
					file:     filepath.Base(inputPath),
					recorder: recorder,
					startUs:  time.Since(batchStart).Microseconds(),
					lane:     lane,
				}
			}

			fmtName, nodes, err := a.processFlowFile(ctx, cmd, flowName, inputPath, dest, outputBase, recorder)

			if tracePath != "" {
				info.endUs = time.Since(batchStart).Microseconds()
				info.format = fmtName
				info.nodes = nodes
				mu.Lock()
				traceInfos = append(traceInfos, info)
				mu.Unlock()
				lanes <- lane
			}

			if errors.Is(err, errSkippedFile) {
				mu.Lock()
				if use := unnamedTarget(err); use != nil {
					unnamed = append(unnamed, fmt.Sprintf("%s (%v)", inputPath, use))
				} else {
					skipped = append(skipped, inputPath)
				}
				mu.Unlock()
				return nil
			}
			if err != nil {
				// Recorded, not returned. Returning here cancelled the group's
				// context, and with it every sibling still in flight: the same
				// 25 files produced 0 outputs with the unreadable one first and
				// 20 with it last. A batch's result must not depend on the
				// order the files were listed in.
				mu.Lock()
				failures = append(failures, fmt.Errorf("%s: %w", inputPath, err))
				mu.Unlock()
				return nil
			}
			mu.Lock()
			processed++
			mu.Unlock()
			emit(FlowRunEvent{Type: FlowEventFileDone, FilePath: inputPath})
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return fmt.Errorf("flow execution error: %w", err)
	}
	// Deliberately after the per-file work and before the outputs are reported:
	// the files that did succeed have been written, and the caller learns about
	// every file that did not rather than about one of them.
	if len(failures) > 0 {
		return fmt.Errorf("flow execution error: %d of %d file(s) failed:\n  %w",
			len(failures), len(inputPaths), errors.Join(failures...))
	}

	// Write batch trace JSON if --trace was set.
	if tracePath != "" && len(traceInfos) > 0 {
		batchTrace := &flow.BatchFlowTrace{
			Name:        flowName,
			Concurrency: concurrency,
			DurationUs:  time.Since(batchStart).Microseconds(),
		}
		for _, info := range traceInfos {
			ft := flow.FileFlowTrace{
				File:       info.file,
				Format:     info.format,
				StartUs:    info.startUs,
				EndUs:      info.endUs,
				Lane:       info.lane,
				Nodes:      info.nodes,
				Events:     info.recorder.Events(),
				DurationUs: info.endUs - info.startUs,
			}
			batchTrace.FileTraces = append(batchTrace.FileTraces, ft)
		}

		if err := writeBatchTrace(tracePath, batchTrace); err != nil {
			return err
		}
	}

	emit(FlowRunEvent{
		Type:       FlowEventComplete,
		DurationMs: time.Since(runStart).Milliseconds(), FilesProcessed: processed,
	})

	if !a.Quiet {
		if err := a.printFlowRun(cmd, output.FlowRunOutput{
			FlowName:       flowName,
			FilesProcessed: processed,
			NoTargetIn:     a.languageWithoutTarget(dest),
		}); err != nil {
			return err
		}
	}
	if len(skipped) > 0 {
		warnf(nil, "Warning: skipped %d file(s) with no registered format: %s\n",
			len(skipped), strings.Join(plainPaths(shortList(skipped, 3)), ", "))
	}
	for _, u := range unnamed {
		warnf(nil, "Warning: no target was written for %s. Rename the file to give it one\n", termtext.Path(u))
	}
	// A truncated progress feed is reported after the result, so the deliverable
	// still lands and the consumer still learns its feed was incomplete.
	return progressReport()
}

// failOnUnknown reads the strictness flag, under either of its two spellings.
// An absent flag means the default, which is to skip.
func failOnUnknown(cmd Command) bool {
	if v, err := cmd.Flags().GetBool("fail-on-unknown"); err == nil && v {
		return true
	}
	v, err := cmd.Flags().GetBool("strict")
	return err == nil && v
}

// wrapSkip marks a file as passed over, naming it and why. Both halves matter:
// the batch runner matches the sentinel with errors.Is, and a warning that says
// only "skipped 1 file" leaves a reader unable to tell an unreadable format
// from a file that was never there.
func wrapSkip(path string, cause error) error {
	return fmt.Errorf("%w: %s: %w", errSkippedFile, termtext.Path(path), cause)
}

// shortList keeps a warning readable when a batch skips many files.
func shortList(xs []string, n int) []string {
	if len(xs) <= n {
		return xs
	}
	return append(append([]string{}, xs[:n]...), fmt.Sprintf("and %d more", len(xs)-n))
}

// plainPaths writes each of paths as termtext.Path writes it, for a line of
// terminal output.
func plainPaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = termtext.Path(p)
	}
	return out
}

// errSkippedFile reports that a file was passed over rather than processed, and
// that passing it over was the requested behaviour.
//
// It exists because --fail-on-unknown was honoured on one code path and ignored
// on the other. The flag documents itself as "exit with error if any file
// cannot be processed (default: skip with warning)", and host/toolrun.go does
// exactly that; this path hard-errored regardless. The batch runner is an
// errgroup, so one unreadable file cancelled every sibling: a directory holding
// a single .h file among 843 readable ones produced no output at all and one
// error message. The engine benchmark ran into it and went three months without
// a refresh.
var errSkippedFile = errors.New("skipped")

// processFlowFile performs the full read → process → write cycle for a single file.
// Safe for concurrent use: each call uses its own reader, writer, and tool instances.
// When recorder is non-nil, tools are wrapped with TracingTool for batch tracing.
// Returns the detected format name and trace nodes (both empty when recorder is nil).
//
// All formats, built-in and Mode-C plugin-backed, use the standard
// read → process → write pipeline. Plugin-backed formats are routed
// through their daemon transparently by the registered factories.
func (a *App) processFlowFile(ctx context.Context, cmd Command, flowName, inputPath string, dest runSink, outputBase string, recorder *flow.TraceRecorder) (string, []flow.TraceNode, error) {
	// The recipe's word on this file: the item whose glob claims it names the
	// format to read it with and carries the format.config that says which of
	// its leaves are content. Both are needed here, and the item is resolved
	// once for both.
	item := a.projectItemFor(inputPath)

	fmtName := a.FormatFlag
	if fmtName == "" {
		fmtName = itemFormatName(item)
	}
	if fmtName == "" {
		// Use project-scoped detection when running in project mode.
		if a.ProjectContext != nil {
			fmtName = a.ProjectContext.DetectFormat(a.FormatReg, inputPath)
		}
		if fmtName == "" {
			// Content-aware: disambiguates extensions claimed by several formats
			// (e.g. .xliff 1.x vs 2.x) by the file head, not extension alone.
			detected, err := a.FormatReg.Detect(inputPath, registry.DetectOptions{})
			if err != nil {
				if !failOnUnknown(cmd) {
					return "", nil, wrapSkip(inputPath, err)
				}
				return "", nil, fmt.Errorf("unable to detect format: %w", err)
			}
			fmtName = string(detected)
		}
	}

	registryName, mergedConfig, err := a.resolveFormatRef(fmtName)
	if err != nil {
		return "", nil, err
	}

	reader, err := a.FormatReg.NewReader(registry.FormatID(registryName))
	if err != nil {
		return "", nil, fmt.Errorf("no reader for format %q: %w", fmtName, err)
	}

	if err := applyFormatConfig(reader, mergedConfig); err != nil {
		return "", nil, fmt.Errorf("apply format config: %w", err)
	}

	// The project's format defaults overlaid by the claiming item's own
	// format.config. Both halves, or the run reads the document under a
	// configuration the recipe never described and extracts identifiers and
	// slugs as prose.
	if a.ProjectContext != nil {
		if err := a.ProjectContext.ConfigureReaderFor(reader, fmtName, item); err != nil {
			return "", nil, fmt.Errorf("apply project format config: %w", err)
		}
	}

	// All formats use the standard read → process → write pipeline.
	// Plugin-backed formats are routed through their Mode-C daemon
	// transparently by the registered factories.
	nodes, err := a.processFlowFileNative(ctx, cmd, flowName, inputPath, dest, outputBase, registryName, reader, mergedConfig, item, recorder)
	return fmtName, nodes, err
}

// processFlowFileNative uses the standard read → process → write pipeline.
// When recorder is non-nil, tools are wrapped with TracingTool and reader/writer
// events are recorded. Returns trace nodes (nil when recorder is nil).
func (a *App) processFlowFileNative(ctx context.Context, cmd Command, flowName, inputPath string, dest runSink, outputBase, registryName string, reader format.DataFormatReader, mergedConfig map[string]any, item *project.ContentItem, recorder *flow.TraceRecorder) ([]flow.TraceNode, error) {
	// A project run hands back the pass's assembled chain: ONE slice, shared by
	// every file in the batch, which runs its files concurrently. So the wrapping
	// below builds this file's own slice rather than writing into that one: an
	// in-place wrap is a write to shared memory from each goroutine, and the
	// wrapper another goroutine happens to be reading is not the one it created.
	shared, cleanup, err := a.buildFlowTools(flowName, inputPath, cmd)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	flowTools := make([]tool.Tool, len(shared))
	copy(flowTools, shared)

	// Auto-wrap IO-bound tools with ParallelBlockTool.
	if n := a.parallelBlocksFor(cmd, flowName); n > 1 {
		for i, ft := range flowTools {
			flowTools[i] = tool.NewParallelBlockTool(ft, n)
		}
	}

	// In project mode this file's run belongs to the same project block store the
	// single-file path uses, keyed by the same project root, so a batch run commits
	// the same `targets/<locale>` overlays and a later merge finds them. A run with
	// no store leaves the project holding files it cannot account for, and
	// materializing then writes the source back over them. Autocommit sessions make
	// the store safe for the concurrent per-file goroutines (host/workspace.go).
	var projStore blockstore.Store
	projRoot := ""
	if a.ProjectContext != nil {
		if !dest.writesNothing() {
			projStore = a.openProjectBlockStore(ctx)
		}
		projRoot = a.ProjectContext.ProjectDir
	}

	// A store sink, the default in a project (AD-026 §3/§5), as in
	// runSingleFile: the run commits its
	// `targets/<locale>` overlays and emits no file, and `kapi merge`
	// materializes afterwards. It is also what stops a run feeding itself. The
	// ad-hoc destination below is a SIBLING of the input, which the collection
	// glob that supplied that input re-tracks as source on the next run, so a
	// writing batch inside a project doubles its own content every time.
	processOnly := dest.commits() && projStore != nil
	if dest.commits() && dest.declared && projStore == nil {
		return nil, errSinkNeedsStore
	}
	if processOnly {
		// As in RunSingleFile.
		if _, _, err := a.projectItemTargetPath(inputPath, a.TargetLang); isLeftOut(err) {
			return nil, err
		}
	}
	if (processOnly || dest.writesNothing()) && a.printOps != nil {
		// As in RunSingleFile: nothing to print, and nothing written.
		a.notePrintsNoFile(inputPath)
		return nil, nil
	}

	// Wrap tools with TracingTool if recorder is set.
	var traceNodes []flow.TraceNode
	if recorder != nil {
		traceNodes = append(traceNodes, flow.TraceNode{
			ID: "reader", Type: flow.NodeReader, Name: registryName, Label: registryName + " reader",
		})
		for i, t := range flowTools {
			nodeID := fmt.Sprintf("tool-%d", i)
			traceNodes = append(traceNodes, flow.TraceNode{
				ID: nodeID, Type: flow.NodeTool, Name: t.Name(), Label: t.Name(),
			})
			flowTools[i] = flow.NewTracingTool(t, nodeID, recorder)
		}
		if !processOnly && !dest.writesNothing() {
			traceNodes = append(traceNodes, flow.TraceNode{
				ID: "writer", Type: flow.NodeWriter, Name: registryName, Label: registryName + " writer",
			})
		}
	}

	home, docs := a.flowDocuments(ctx, cmd, projRoot)
	runner := flow.NewFileRunner(flow.FileRunnerConfig{
		FormatReg:      a.FormatReg,
		SourceLocale:   model.LocaleID(a.SourceLocale()),
		Encoding:       a.InputEncoding(),
		Store:          projStore,
		ProjectRoot:    projRoot,
		DetectFormat:   a.projectDetectFormat(),
		SeedBlockState: a.readHook(projRoot),
		Home:           home,
		Documents:      docs,
		LeftOut:        warnKeptTexts(cmd.ErrOrStderr()),

		TargetElsewhere: a.targetElsewhere(inputPath, model.LocaleID(a.TargetLang)),
	})

	if processOnly {
		if err := runner.RunFileToStore(ctx, flowName, flowTools, inputPath, a.TargetLang, reader); err != nil {
			return traceNodes, err
		}
		return traceNodes, nil
	}
	if dest.writesNothing() {
		return traceNodes, runner.RunReaderDiscard(ctx, flowName, flowTools, inputPath, a.TargetLang, reader)
	}

	outputPath, err := a.resolveOutputPathFrom(inputPath, dest.Path, outputBase)
	if unnamedTarget(err) != nil {
		// The file's name cannot fill the target template, or its target is a
		// link out of the project. The batch passes over it and names it, and
		// writes every other file.
		return traceNodes, wrapSkip(inputPath, err)
	}
	if err != nil {
		return traceNodes, err
	}
	if dest.Path != "" {
		// A destination the person named with -o may lie outside the project.
		home.PermitOutside(outputPath)
	}

	// Writer format defaults to the reader's format but a different output
	// extension selects a different writer. See registry.WriterFormatFor,
	// shared with the pull so both project cross-format targets identically.
	writerFormatName := string(dest.writerFormat())
	if writerFormatName == "" {
		writerFormatName = string(a.FormatReg.WriterFormatFor(registry.FormatID(registryName), inputPath, outputPath))
	}
	// Reader is pre-created and pre-configured by processFlowFile.
	// Pass it via RunFileWithReaderWriter since format detection already happened.
	writer, err := a.FormatReg.NewWriter(registry.FormatID(writerFormatName))
	if err != nil {
		return traceNodes, fmt.Errorf("no writer for %q: %w", writerFormatName, err)
	}

	// Apply the shared output options (preset config + project defaults).
	if err := applyWriterOutputConfig(writer, mergedConfig); err != nil {
		return traceNodes, fmt.Errorf("apply writer output config: %w", err)
	}
	if a.ProjectContext != nil {
		if err := a.ProjectContext.ConfigureWriterFor(writer, writerFormatName, item); err != nil {
			return traceNodes, fmt.Errorf("apply project writer config: %w", err)
		}
	}

	if err := runner.RunFileWithReaderWriter(ctx, flowName, flowTools, inputPath, outputPath, a.TargetLang, reader, writer); err != nil {
		return traceNodes, err
	}

	// The reader may have skipped content it could not handle faithfully. The
	// run succeeds and the file is written with that region still in the
	// source language, so the ordinary run reports it here, without a
	// validation flag.
	a.reportReaderDiagnostics(cmd, inputPath, reader)

	return traceNodes, nil
}

// reportReaderDiagnostics prints what the reader could not translate. Discovery
// is by assertion, so a reader that records nothing costs nothing.
func (a *App) reportReaderDiagnostics(cmd Command, inputPath string, reader format.DataFormatReader) {
	if a.Quiet || cmd == nil || reader == nil {
		return
	}
	dr, ok := reader.(format.DiagnosticReader)
	if !ok {
		return
	}
	diags := dr.Diagnostics()
	if len(diags) == 0 {
		return
	}
	w := cmd.ErrOrStderr()
	for _, d := range diags {
		where := filepath.Base(inputPath)
		if d.Line > 0 {
			where = fmt.Sprintf("%s:%d:%d", where, d.Line, d.Column)
		}
		fmt.Fprintf(w, "%s: %s: %s\n", where, d.Category, d.Message)
	}
}

// resolveOutputPath computes the output file path for one input file in a flow
// run. Resolution, in precedence order:
//
//  1. No explicit -o (outputTemplate == "") and a .kapi project is in scope
//     whose matched content item carries a target template → the per-file output
//     comes from core's project.ResolveTargetPath (the single canonical
//     resolver, shared with merge and the desktop). This honours {lang}, the
//     full path-token set, the legacy bare `*`, and directory targets.
//  2. No explicit -o and no project target → the ad-hoc default: a bundle
//     document in place (writesInPlace), any other file as
//     <basename>_<lang><ext> beside the source. The run is refused when the
//     destination would land inside a collection the project already tracks as
//     source (see collectionTracking): then there is no safe destination.
//  3. An explicit -o template/path → the shared ad-hoc token vocabulary
//     (project.ResolvePathPattern + project.ExpandTemplate); a template ending
//     in a separator or naming a directory mirrors the input beneath it. An
//     explicit -o always wins over the project target (user override).
func (a *App) resolveOutputPath(inputPath, outputTemplate string) (string, error) {
	return a.resolveOutputPathFrom(inputPath, outputTemplate, filepath.Dir(inputPath))
}

// resolveOutputPathFrom is resolveOutputPath with an explicit mirror base: a
// directory-style -o mirrors the input beneath it relative to base. Batch runs
// pass the files' common root so nested inputs keep their structure; single
// runs pass the file's own dir (via resolveOutputPath).
func (a *App) resolveOutputPathFrom(inputPath, outputTemplate, base string) (string, error) {
	if outputTemplate == "" {
		out, ok, err := a.projectItemTargetPath(inputPath, a.TargetLang)
		if err != nil {
			return "", err
		}
		if ok {
			// A convergence pass under a gating policy drafts into the run's own
			// tree; delivery to this destination happens once, at the end, for
			// the locales that cleared their gate (host/convergedrafts.go).
			// The file home creates its directory when the document commits,
			// through the project root, so none is made here by path.
			out, _ = a.draftPathFor(a.TargetLang, out)
			return out, nil
		}
		if a.TargetLang == "" {
			return "", fmt.Errorf("%s: no output destination. Give the collection a target: template, or pass -o",
				filepath.Base(inputPath))
		}
		ext := format.Ext(inputPath)
		name := filepath.Base(inputPath[:len(inputPath)-len(ext)])
		sibling := filepath.Join(filepath.Dir(inputPath), fmt.Sprintf("%s_%s%s", name, a.TargetLang, ext))
		if pattern, tracked := a.collectionTracking(sibling); tracked {
			return "", fmt.Errorf("%s: writing %s beside its source would land inside the collection %q, which tracks it as source on the next run. Give the collection a target: template, or pass -o",
				filepath.Base(inputPath), filepath.Base(sibling), pattern)
		}
		if writesInPlace(inputPath) {
			return inputPath, nil
		}
		return sibling, nil
	}

	if base == "" {
		base = filepath.Dir(inputPath)
	}
	// The file home creates the destination's directory when the document
	// commits, after its containment is checked, so none is made here.
	return expandAdhocOutputTemplate(outputTemplate, inputPath, base, a.TargetLang)
}

// collectionTracking reports the first collection pattern in the active project
// that matches outPath, and so would pick it up as SOURCE on the next run.
//
// A destination inside the collection that supplied the input is self-feeding
// by construction: whatever the run writes, the glob reads back, and the
// project doubles on every pass. Callers refuse rather than write there.
// Returns ("", false) outside a project, or for a path the project does not
// track.
func (a *App) collectionTracking(outPath string) (string, bool) {
	if a.ProjectContext == nil || a.ProjectContext.Project == nil {
		return "", false
	}
	rel, ok := projectRelPath(a.ProjectContext.ProjectDir, outPath)
	if !ok {
		return "", false
	}
	for _, coll := range a.ProjectContext.Project.Collections {
		for _, item := range coll.EffectiveItems() {
			if item.Path == "" {
				continue
			}
			if project.MatchGlob(item.Path, rel) {
				return item.Path, true
			}
		}
	}
	return "", false
}

// itemFormatName is the format a content item declares, or "" when it declares
// none (or declares `$auto`, the explicit ask for detection). It is the same
// "explicit > auto-detected" precedence ProjectContext.ResolveContent applies,
// so a run reads with the reader every other derivation used. A path that
// detects instead splits the document into a different set of blocks. The
// file-local block ids that address the store would then name different
// content on the two sides of one convergence.
func itemFormatName(item *project.ContentItem) string {
	if item == nil || item.Format == nil {
		return ""
	}
	return project.ResolveFormat(item.Format.Name)
}

// projectDetectFormat is the project's format detection for a file runner,
// nil outside a project. The runner falls back to the registry's detection
// for a file the project's sources do not read.
func (a *App) projectDetectFormat() func(string) registry.FormatID {
	if a.ProjectContext == nil {
		return nil
	}
	pctx := a.ProjectContext
	return func(path string) registry.FormatID {
		return registry.FormatID(pctx.DetectFormat(a.FormatReg, path))
	}
}

// projectItemFor returns the recipe content item that claims inputPath: the
// item whose `format.config` says which leaves of that file are content and
// how the writer serializes them. The claim is project.KapiProject.ItemForPath,
// the same rule content resolution applies. A file is therefore read and
// written under one item's rules. nil when no recipe is in scope, the input
// lies outside the project root, or no item claims it.
func (a *App) projectItemFor(inputPath string) *project.ContentItem {
	if a.ProjectContext == nil || a.ProjectContext.Project == nil {
		return nil
	}
	relSlash, ok := projectRelPath(a.ProjectContext.ProjectDir, inputPath)
	if !ok {
		return nil
	}
	item, _, ok := a.ProjectContext.Project.ItemForPath(relSlash)
	if !ok {
		return nil
	}
	return &item
}

// unnamedTarget returns the reason a source has no target a batch can write:
// an unsafe name, or a target that is a link out of the project. It returns
// nil for any other error.
func unnamedTarget(err error) error {
	if use := (*project.UnsafeSegmentError)(nil); errors.As(err, &use) {
		return use
	}
	if out := (*project.TargetOutsideError)(nil); errors.As(err, &out) {
		return out
	}
	return nil
}

// projectItemTargetPath resolves inputPath to its output path via the claiming
// content item's target template, using the one core resolver
// (project.ResolveTargetPath). Returns ("", false) when no kapi project is in
// scope, the input is outside the project root, no item claims it, or the
// claiming item declares no target: a file listed under a source-only item
// before a targeted glob is source-only, and the glob's target is never
// borrowed for it. A target that is a link out of the project is refused with
// a *project.TargetOutsideError, and one in another language with a
// *targetLanguageError.
func (a *App) projectItemTargetPath(inputPath, lang string) (string, bool, error) {
	item := a.projectItemFor(inputPath)
	if item == nil || item.Target == "" {
		return "", false, nil
	}
	root := a.ProjectContext.ProjectDir
	relSlash, _ := projectRelPath(root, inputPath)
	out, err := project.ResolveTargetPathIn(item.Path, item.Base, item.Target, relSlash, lang, a.ProjectContext.Project.Defaults.LocaleFormat)
	if err != nil {
		return "", false, fmt.Errorf("%s: %w", relSlash, err)
	}
	if !filepath.IsAbs(out) {
		out = filepath.Join(root, out)
	}
	if err := project.CheckTargetInside(root, out); err != nil {
		return "", false, fmt.Errorf("%s: %w", relSlash, err)
	}
	if err := a.CheckTargetLanguage(a.ProjectContext, item, relSlash, out, model.LocaleID(lang)); err != nil {
		return "", false, err
	}
	return out, true, nil
}

// expandAdhocOutputTemplate expands an explicit -o template/path for one input
// file using the shared core path-token vocabulary: project.ResolvePathPattern
// for {lang} and project.ExpandTemplate for the path tokens ({name} {basename}
// {ext} {dir} {path} {relpath} {filename}), plus the legacy bare `*` == {name}.
// When the template (after {lang} expansion) denotes a directory (it ends in a
// separator, or its last segment has no extension and no wildcard or token),
// the input is mirrored beneath it (relative to base). This keeps the ad-hoc -o
// vocabulary identical to the project content-item target vocabulary.
func expandAdhocOutputTemplate(tmpl, inputPath, base, lang string) (string, error) {
	resolved := project.ResolvePathPattern(tmpl, lang)
	if isDirTemplate(resolved) {
		rel := filepath.Base(inputPath)
		if base != "" {
			if r, err := filepath.Rel(base, inputPath); err == nil && !strings.HasPrefix(filepath.ToSlash(r), "../") {
				rel = r
			}
		}
		return filepath.Join(resolved, rel), nil
	}
	out, err := project.ExpandTemplate(resolved, inputPath)
	if err != nil {
		return "", fmt.Errorf("-o %s: %w", tmpl, err)
	}
	if strings.Contains(out, "*") {
		name := format.Stem(inputPath)
		if err := project.CheckSegment("*", name); err != nil {
			return "", fmt.Errorf("-o %s: %w", tmpl, err)
		}
		out = strings.ReplaceAll(out, "*", name)
	}
	return filepath.FromSlash(out), nil
}

// isDirTemplate reports whether an output template (after {lang} expansion)
// denotes a directory to mirror into rather than a filename template. Mirrors
// core's isDirectoryTarget: true when it ends in a separator, is empty, or its
// final segment carries no file extension and no wildcard/template token.
func isDirTemplate(s string) bool {
	if s == "" || strings.HasSuffix(s, "/") || strings.HasSuffix(s, string(filepath.Separator)) {
		return true
	}
	last := s
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		last = s[i+1:]
	}
	if strings.ContainsAny(last, "*?[{") {
		return false
	}
	return format.Ext(last) == ""
}

// expandOutputTemplate replaces {name}, {lang}, {ext}, and {dir} placeholders
// in a path template. ext should be without the leading dot. Retained for the
// .kpz workspace merge path (kpzworkspace.go); flow/tool runs now route their
// explicit-template expansion through expandAdhocOutputTemplate.
func expandOutputTemplate(tmpl, name, lang, ext, dir string) string {
	r := strings.NewReplacer(
		"{name}", name,
		"{lang}", lang,
		"{ext}", ext,
		"{dir}", dir,
	)
	return r.Replace(tmpl)
}

// buildFlowTools creates the tool chain for the given flow. The returned cleanup
// function releases any resources opened during tool creation (e.g. SQLite content memory).
// Callers must defer cleanup() after checking err.
//
// inputPath is the file the chain will process. A built-in flow builds fresh
// tools per file, so the path is what tells the standing bindings which content
// collection governs this run: the voice profile and terms of the collection the
// file belongs to, not necessarily the project-wide ones. Empty when there is no
// single file in view; the bindings are then the project-wide ones.
func (a *App) buildFlowTools(flowName, inputPath string, cmd ...Command) ([]tool.Tool, func(), error) {
	noop := func() {}

	// If project flow tools are set (via runProjectSteps), use them directly.
	if a.projectFlowTools != nil {
		return a.tapFindings(a.projectFlowTools, inputPath), noop, nil
	}

	// Look up the flow definition from the built-in registry.
	flowDef := builtInFlow(flowName)
	if flowDef == nil {
		return nil, nil, fmt.Errorf("unknown flow: %q", flowName)
	}

	// Hard data-flow validation (tool/data-model redesign, phase 4): reject a
	// flow whose tool requires a port that no upstream tool or the source
	// binding produces.
	if err := flowDef.ValidateDataFlow(a.ToolReg); err != nil {
		return nil, nil, err
	}
	// Transformer placement gate (AD-006): errors (a transformer after a
	// target producer, a redactor after remote egress) reject the flow;
	// warnings (avoidable overlay rebasing) are surfaced but don't block.
	if err := a.checkFlowPlacement(flowDef); err != nil {
		return nil, nil, err
	}

	// The flow's steps as they are written, with a redact step ahead of one that
	// sends the text out under a policy.
	policies := a.filePolicies(inputPath)
	var written []flow.FlowStep
	for _, tn := range orderedToolNodes(flowDef) {
		written = append(written, flow.FlowStep{Tool: tn.Name, Label: tn.Label, Config: tn.Config})
	}
	written = a.rulesFirst(policies, written)

	// Build the tool chain from tool definitions.
	var builtTools []tool.Tool
	cleanups := []func(){}
	cleanup := func() {
		for _, fn := range cleanups {
			fn()
		}
	}

	config := map[string]any{
		"source_locale": a.SourceLocale(),
		"target_locale": a.TargetLang,
	}

	// The standing context a built-in flow runs under. Project-defined flows get
	// this via toolFromStep. A built-in flow gets the same tool presets and
	// terms here, so `kapi translate` inside a project behaves as `kapi up`
	// does over the same recipe.
	bindings := a.resolveRunBindings(inputPath, cmd...)

	// The run flags reach each node by the rule every flow run applies
	// (seedRunConfig): a node's own config, then the flag.
	steps := slices.Clone(written)
	if len(cmd) > 0 && cmd[0] != nil {
		var notes []string
		steps, notes = seedRunConfig(steps, runFlagToolConfig(cmd[0]))
		PrintRunConfigNotes(cmd[0], notes)
	}

	for i, step := range steps {
		// A graph/built-in node may carry per-tool config (e.g. redact's detectors
		// and entityTypes); it sits over the shared run config for this node only.
		toolConfig := mergeFlowNodeConfig(config, step.Config)
		steps[i].Config = a.applyBindings(bindings, step.Tool, a.ToolReg.Schema(registry.ToolID(step.Tool)), toolConfig)
	}

	// A redact step takes the redaction policies that cover the file, and the
	// flow is held to them, before any tool is built.
	built, err := a.holdFlow(flowName, policies, written, steps)
	if err != nil {
		return nil, nil, builtInRedactionError(err, flowName, inputPath, a.TargetLang, policies)
	}
	redaction := a.newFlowRedactionCheck(flowName, policies)

	for _, step := range built {
		t, toolCleanup, err := a.buildToolByName(step.Tool, step.Config, cmd...)
		if err != nil {
			cleanup()
			if withholdsNothing(err) {
				return nil, nil, a.builtInWithoutRulesError(flowName, inputPath)
			}
			return nil, nil, fmt.Errorf("tool %q in flow %q: %w", step.Tool, flowName, err)
		}
		builtTools = append(builtTools, t...)
		if toolCleanup != nil {
			cleanups = append(cleanups, toolCleanup)
		}
		for i := range t {
			if err := cmp.Or(redaction.step(step.Tool, step.Config, t[i]), refuseTypedInstruction(flowName, t[i], cmd...)); err != nil {
				cleanup()
				return nil, nil, err
			}
		}
	}

	return a.tapFindings(builtTools, inputPath), cleanup, nil
}

// builtInFlow returns a copy of the named built-in flow definition, or nil
// when no built-in flow has that id.
func builtInFlow(flowName string) *flow.FlowDefinition {
	for _, def := range flowdef.BuiltInFlows() {
		if def.ID == flowName {
			d := def
			return &d
		}
	}
	return nil
}

// orderedToolNodes returns a definition's tool nodes in execution order. A
// built-in definition lays its chain out left to right, so the canvas X
// position is the order.
func orderedToolNodes(def *flow.FlowDefinition) []flow.FlowNode {
	var nodes []flow.FlowNode
	for _, n := range def.Nodes {
		if n.Type == flow.NodeTool {
			nodes = append(nodes, n)
		}
	}
	slices.SortStableFunc(nodes, func(a, b flow.FlowNode) int {
		return cmp.Compare(a.Position.X, b.Position.X)
	})
	return nodes
}

// runFlagToolConfig reads the AI-related flow-run flags off the command into
// the config keys the tools decode, so a built-in flow honours them whether it
// is given files or runs over the project's collections.
func runFlagToolConfig(cmd Command) map[string]any {
	config := map[string]any{}
	if v, _ := cmd.Flags().GetString("credential"); v != "" {
		config["credential"] = v
	}
	// Only inject --provider when the user explicitly passed it; the flag
	// has a default of "anthropic" which must not shadow a named
	// credential's provider_type (fixes #637).
	if cmd.Flags().Changed("provider") {
		if v, _ := cmd.Flags().GetString("provider"); v != "" {
			config["provider"] = v
		}
	}
	if v, _ := cmd.Flags().GetString("api-key"); v != "" {
		config["api_key"] = v
	}
	if v, _ := cmd.Flags().GetString("model"); v != "" {
		config["model"] = v
	}
	// --instruction steers the translation without replacing the prompt: it
	// is rendered into the prompt's Instruction section. Tools that don't
	// recognise the key ignore it.
	if v, _ := cmd.Flags().GetString("instruction"); v != "" {
		config["instruction"] = v
	}
	// --context decides what the model is told about a block besides the
	// block: its key, its neighbours. A bare "Save" is a coin flip between a
	// verb and a noun; its key settles it.
	if v, _ := cmd.Flags().GetString("context"); v != "" {
		config["context"] = v
	}
	// --batching is an intent (auto | single), not a block count: the right
	// count depends on the model's output ceiling and the length of these
	// particular segments, which is not something a user can be asked to know.
	if v, _ := cmd.Flags().GetString("batching"); v != "" {
		config["batching"] = v
	}
	return config
}

// BuildFlowTools assembles the tool chain for a built-in flow for one
// (source, target) pass. It runs the same data-flow validation, AD-006
// placement gate, per-node config merge and standing bindings as a CLI flow
// run, so an embedding surface (the MCP run_flow porcelain) routes through it
// rather than reimplementing the loop. The returned cleanup releases
// resources the assembly opened (e.g. SQLite content memory handles) and must
// run after the pass.
func (a *App) BuildFlowTools(flowName, inputPath, src, tgt string, cmd ...Command) ([]tool.Tool, func(), error) {
	return a.passApp(a.ProjectContext, a.ProjectBindings, src, tgt).buildFlowTools(flowName, inputPath, cmd...)
}

// passApp is the App that the tools of one (source, target) pass are built on,
// for a file of the project pctx. The assembly reads the project, the bindings,
// the languages and the redaction policy from the App's fields. A server
// answers several calls at once, so each call builds on an App of its own and
// leaves a as it is. The two share what a converge worker shares.
func (a *App) passApp(pctx *project.ProjectContext, bindings *ProjectBindings, src, tgt string) *App {
	pass := a.convergeWorker(tgt, nil)
	pass.Quiet = a.Quiet
	pass.ProjectContext, pass.ProjectBindings = pctx, bindings
	pass.SourceLang = src
	return pass
}

// BuildFlowToolsIn is BuildFlowTools for a file of the project pctx: the
// redaction policy and the tool settings (defaults.tools, defaults.locales)
// are that project's. A server that answers for several projects (kapi mcp)
// builds a built-in flow with it, since the App's own project is the one the
// server started in.
func (a *App) BuildFlowToolsIn(pctx *project.ProjectContext, flowName, inputPath, src, tgt string) ([]tool.Tool, func(), error) {
	return a.passApp(pctx, recipePresets(pctx.Project), src, tgt).buildFlowTools(flowName, inputPath)
}

// mergeFlowNodeConfig overlays a flow node's per-tool config onto the shared run
// config, returning a new map (the node values win). The shared config is left
// untouched so sibling nodes don't see each other's overrides.
func mergeFlowNodeConfig(base, over map[string]any) map[string]any {
	m := make(map[string]any, len(base)+len(over))
	maps.Copy(m, base)
	maps.Copy(m, over)
	return m
}

// buildToolByName creates tool(s) for a named tool, returning any resource
// cleanup function. Uses ToolInfo.Requires to drive resource setup (terms,
// content memory) rather than hardcoding tool names.
func (a *App) buildToolByName(toolName string, config map[string]any, cmd ...Command) ([]tool.Tool, func(), error) {
	if err := registry.RenamedToolError(registry.ToolID(toolName)); err != nil {
		return nil, nil, err
	}
	if a.ToolReg == nil || !a.ToolReg.Has(registry.ToolID(toolName)) {
		return nil, nil, fmt.Errorf("tool %q not found in registry", toolName)
	}

	// Same gate as toolFromStep: a flow-driven exec-class tool needs an
	// established trust decision (host/exectrust.go).
	if err := a.checkExecToolAllowed(toolName); err != nil {
		return nil, nil, err
	}
	config, err := a.recipeCommandConfig(toolName, config)
	if err != nil {
		return nil, nil, err
	}
	if err := refuseConfiguredReviewFeedback(toolName, config); err != nil {
		return nil, nil, err
	}

	info := a.ToolReg.ToolInfo(registry.ToolID(toolName))

	// Resource setup driven by Requires metadata.
	if info != nil {
		for _, req := range info.Requires {
			switch req {
			case schema.RequiresTerms:
				// Tools requiring a terms store get term lookup/enforce tools appended.
				t, err := a.newStepTool(registry.ToolID(toolName), config)
				if err != nil {
					return nil, nil, err
				}
				checkTools := []tool.Tool{t}
				var cleanup func()
				if tb, tbCleanup, err := a.openTerms(cmd...); err != nil {
					return nil, nil, err
				} else if tb != nil {
					checkTools = append(checkTools,
						sqlterms.NewTermLookupTool(tb, sqlterms.TermLookupConfig{
							SourceLocale: model.LocaleID(a.SourceLocale()),
							TargetLocale: model.LocaleID(a.TargetLang),
						}),
						sqlterms.NewTermEnforceTool(tb, sqlterms.TermEnforceConfig{
							SourceLocale: model.LocaleID(a.SourceLocale()),
							TargetLocale: model.LocaleID(a.TargetLang),
						}),
					)
					cleanup = tbCleanup
				}
				return checkTools, cleanup, nil

			}
		}
	}

	// A content memory reaches a tool as a live handle in the config map, the
	// way a voice profile does: neither survives the JSON round trip the rest of
	// the config takes.
	//
	// One route serves every tool that wants one, whether it REQUIRES a corpus
	// (recycle, which is a no-op without one) or merely ACCEPTS one (translate,
	// which reads a block's previously approved answer as prompt reference and
	// translates fine without it).
	config, corpusCleanup, err := a.grantMemory(toolName, config, cmd...)
	if err != nil {
		return nil, nil, err
	}

	// Default: create from registry.
	t, err := a.newStepTool(registry.ToolID(toolName), config)
	if err != nil {
		corpusCleanup()
		return nil, nil, err
	}
	return []tool.Tool{t}, corpusCleanup, nil
}

// MemoryGrantFor opens a content memory once and returns a function that grants
// it to each of a tool's config maps.
//
// It exists for the CLI, which builds one tool per input file and must not open
// a store per file. The grant itself is grantMemory, so a corpus reaches a tool
// the same way whether it came from a flow step, a direct build, or a command
// run over twenty files. The returned cleanup is always safe to call.
//
// A tool that requires a content memory writes the file back as it was without
// one, so a run that has none is an error (ErrNoContentMemory), as is a content
// memory that does not open. A tool that merely accepts one runs without it.
func (a *App) MemoryGrantFor(toolName string, cmd Command) (func(map[string]any) map[string]any, func(), error) {
	noop := func() {}
	identity := func(c map[string]any) map[string]any { return c }
	required := ToolRequires(a.ToolReg.Schema(registry.ToolID(toolName)), schema.RequiresMemory)

	// Asked once, with an empty config, purely to resolve the store.
	probe, cleanup, err := a.grantMemory(toolName, map[string]any{}, cmd)
	if cleanup == nil {
		cleanup = noop
	}
	if err != nil {
		cleanup()
		if required {
			return nil, noop, fmt.Errorf("%s: %w", toolName, err)
		}
		return identity, noop, nil
	}
	if required && probe[corememory.ConfigKey] == nil {
		cleanup()
		return nil, noop, fmt.Errorf("%s: %w", toolName, ErrNoContentMemory)
	}

	granted := make(map[string]any, len(probe))
	maps.Copy(granted, probe)
	return func(config map[string]any) map[string]any {
		if len(granted) == 0 {
			return config
		}
		next := make(map[string]any, len(config)+len(granted))
		maps.Copy(next, config)
		// The resolved values fill gaps; anything the caller set explicitly
		// wins, which is the same precedence the flow path applies.
		for k, v := range granted {
			if _, ok := next[k]; !ok {
				next[k] = v
			}
		}
		return next
	}, cleanup, nil
}

// ErrNoContentMemory is the error of a command whose tool only reuses
// translations, in a place that has none to reuse.
var ErrNoContentMemory = errors.New("there is no content memory here, so nothing was written. Import translations with `kapi memory import <file>`, which keeps them in ./memory.db outside a project, or pass --memory <name or file>")

// grantMemory puts a content memory in a tool's config when the tool asked for
// one, and returns the config unchanged when it did not.
//
// Requires and Accepts are both honoured and mean different things. A tool that
// REQUIRES a corpus cannot do its job without one; a tool that ACCEPTS one does
// more with it. Neither is failed here for the absence of a store: a project
// with no content memory should still build every step, and recycle with no
// corpus is a no-op rather than an error. What would be wrong is silently
// leaving the handle out of a tool that asked, which is what three separate
// injection routes made easy.
//
// The returned cleanup is always safe to call.
func (a *App) grantMemory(toolName string, config map[string]any, cmd ...Command) (map[string]any, func(), error) {
	noop := func() {}
	s := a.ToolReg.Schema(registry.ToolID(toolName))
	if !ToolRequires(s, schema.RequiresMemory) && !ToolAccepts(s, schema.AcceptsMemory) {
		return config, noop, nil
	}
	if len(cmd) == 0 || cmd[0] == nil {
		return config, noop, nil
	}

	provider, cleanup, err := a.OpenToolMemory(cmd[0])
	if err != nil {
		return nil, noop, err
	}
	if provider == nil {
		if cleanup != nil {
			cleanup()
		}
		return config, noop, nil
	}
	if cleanup == nil {
		cleanup = noop
	}

	// Cloned rather than mutated: the recipe's in-memory step config is shared,
	// and a run must not leave a live store handle in it.
	next := make(map[string]any, len(config)+3)
	maps.Copy(next, config)
	next[corememory.ConfigKey] = provider

	// The source locale is schema-hidden, so a config factory cannot read it
	// from the map, and without it a SQLite lookup (WHERE locale = ?) matches
	// nothing. It is set in the config so every tool that takes a corpus gets
	// it.
	if _, ok := next[corememory.SourceLocaleKey]; !ok {
		next[corememory.SourceLocaleKey] = a.SourceLocale()
	}
	return next, cleanup, nil
}

// resolveParallelBlocks returns the parallel block concurrency to use.
// Prefers project context setting, then falls back to flow/tool defaults.
// parallelBlocksFor is the block fan-out a file of this run gets: --parallel-blocks
// when set, else resolveParallelBlocks. A single file and a batch read it the
// same way.
func (a *App) parallelBlocksFor(cmd Command, flowName string) int {
	if n, _ := cmd.Flags().GetInt("parallel-blocks"); n > 0 {
		return n
	}
	return a.resolveParallelBlocks(flowName)
}

func (a *App) resolveParallelBlocks(flowName string) int {
	if a.ProjectContext != nil && a.ProjectContext.ParallelBlocks > 0 {
		return a.ProjectContext.ParallelBlocks
	}
	return a.defaultParallelBlocks(flowName)
}

// defaultParallelBlocks returns the default parallel block concurrency for a
// flow. Looks up each tool in the flow and returns the max DefaultParallelBlocks
// from the tool registry. Returns 0 (sequential) if no tool specifies it.
func (a *App) defaultParallelBlocks(flowName string) int {
	if a.ToolReg == nil {
		return 0
	}
	for _, def := range flowdef.BuiltInFlows() {
		if def.ID == flowName {
			maxPB := 0
			for _, n := range def.Nodes {
				if n.Type != "tool" {
					continue
				}
				if info := a.ToolReg.ToolInfo(registry.ToolID(n.Name)); info != nil && info.DefaultParallelBlocks > maxPB {
					maxPB = info.DefaultParallelBlocks
				}
			}
			return maxPB
		}
	}
	return 0
}

// openTerms opens the terms store the term tools in built-in flows enforce
// against: an explicit --termstore (a named resource or a file path), a
// profile's standalone `terms:`, else the project's own store. Those tools are
// project-aware with no flag.
//
// Returns (nil, noop, nil) when nothing is bound, and also when the project
// store holds NO concepts. The vocabulary tables exist from the store's first
// open, so an empty store is what "there is nothing to enforce" looks like.
func (a *App) openTerms(cmd ...Command) (sqlterms.Store, func(), error) {
	noop := func() {}
	if len(cmd) == 0 || cmd[0] == nil {
		return nil, noop, nil
	}
	sel, err := a.ResolveTermsStore(cmd[0], project.GovernancePoint{})
	if err != nil {
		return nil, nil, err
	}
	if sel.InProject() {
		ctx := CmdContext(cmd[0])
		db, err := a.ProjectDB(ctx, sel.Root)
		if err != nil {
			return nil, nil, err
		}
		has, err := db.HasTerms(ctx)
		if err != nil || !has {
			return nil, noop, err
		}
		return projector.TermsView(db), noop, nil
	}
	if sel.Path == "" {
		return nil, noop, nil
	}
	if err := requireNamedTermsStore(cmd[0], sel); err != nil {
		return nil, nil, err
	}
	if !sel.Explicit {
		if held, _ := storage.Exists(sel.Path); !held {
			// A standalone store the recipe names but nothing has created yet.
			return nil, noop, nil
		}
	}
	tb, err := sqlterms.NewSQLiteStore(sel.Path)
	if err != nil {
		return nil, nil, fmt.Errorf("open terms %q: %w", sel.Path, err)
	}
	return tb, func() { tb.Close() }, nil
}

// OpenToolMemory resolves the content memory a `memory`-requiring tool (e.g.
// recycle) should leverage and opens it as a MemoryProvider. The --memory flag
// wins: a named resource (no path separators) resolves via KAPI_HOME, an
// explicit file path is opened directly. When no flag is given but a project is
// in scope, the project's own store is used, so `kapi recycle fr.json` leverages
// the same content memory `kapi extract`/`kapi merge` use, with no flag. Outside
// a project it is ./memory.db, the file `kapi memory import` writes there, when
// that file exists.
//
// Returns (nil, noop, nil) when no content memory is in scope. This mirrors
// openTerms and shares the project resolution with the `kapi memory`
// subcommands (ResolveMemoryStore).
//
// In a project, what a text said before comes from the project's record of it
// (recordedMemory), whichever memory holds the words.
func (a *App) OpenToolMemory(cmd Command) (corememory.Provider, func(), error) {
	noop := func() {}
	if cmd == nil {
		return nil, noop, nil
	}
	memoryValue, _ := cmd.Flags().GetString("memory")

	var memoryPath string
	switch {
	case memoryValue == "":
		// No flag: the project's own store, or the one of the folder.
		sel, err := a.ResolveMemoryStore(cmd)
		if err != nil {
			return nil, nil, err
		}
		if !sel.InProject() {
			held, err := storage.Exists(sel.Path)
			if err != nil {
				return nil, nil, fmt.Errorf("open content memory %q: %w", sel.Path, err)
			}
			if !held {
				return nil, noop, nil
			}
			memoryPath = sel.Path
			a.noteFolderStore(cmd, "content memory", folderMemoryFile)
			break
		}
		db, err := a.ProjectDB(CmdContext(cmd), sel.Root)
		if err != nil {
			return nil, nil, err
		}
		tm := projector.MemoryView(db)
		if tm == nil {
			return nil, noop, nil
		}
		return a.recorded(cmd, tm), noop, nil
	case strings.ContainsAny(memoryValue, "/\\") || strings.HasSuffix(memoryValue, ".db"):
		// Explicit file path.
		memoryPath = memoryValue
	default:
		// Named resource.
		var err error
		memoryPath, err = resolveNamedResource("memory", memoryValue)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve content memory %q: %w", memoryValue, err)
		}
	}
	if memoryValue != "" {
		held, err := storage.Exists(memoryPath)
		if err != nil {
			return nil, nil, fmt.Errorf("open content memory %q: %w", memoryPath, err)
		}
		if !held {
			// Opening it would create an empty one, and the run would reuse nothing.
			return nil, nil, missingContentMemory(memoryValue)
		}
	}

	tm, err := sqlmemory.NewSQLiteStore(memoryPath)
	if err != nil {
		return nil, nil, fmt.Errorf("open content memory %q: %w", memoryPath, err)
	}
	return a.recorded(cmd, tm), func() { tm.Close() }, nil
}

// recorded is the memory tm for a run of cmd.
func (a *App) recorded(cmd Command, tm sqlmemory.ContentMemory) corememory.Provider {
	p := leverage.NewProvider(tm)
	recipe, err := ResolveProjectPath(cmd)
	if err != nil || recipe == "" {
		return p
	}
	return recordedMemory{Provider: p, versions: a.newTextVersions(recipe, tm)}
}

// ProjectBindings holds the standing voice + terminology context resolved
// from a .kapi project, applied to project-flow steps that can honor them.
type ProjectBindings struct {
	// profile is the resolved voice profile (defaults.voice),
	// injected into translate steps as config["profile"]. nil when unbound.
	profile *coreprofile.VoiceProfile
	// termRules are the terminology constraints built from the terms store
	// governing the point, injected into the steps governed by
	// terminology as config["term_rules"]. nil when unbound.
	termRules []coreprofile.TermRule
	// constraints are the length and modality constraints in force at the
	// point (project.ResolvedGovernance.Constraints), injected into the
	// producers as config["constraints"]: translate fits its drafts to them,
	// and every producer folds them into the governance stamp.
	constraints constraint.Constraint
	// ToolPresets holds the project-level tool presets (defaults.tools):
	// per-tool config defaults merged under each step's own config wherever
	// that tool runs in a project flow (the step wins per key). nil when the
	// recipe declares none.
	ToolPresets map[string]map[string]any
	// localePresets holds per-target-locale tool presets (defaults.locales.<lang>.tools).
	// For a run whose target locale has an entry, these merge on top of
	// ToolPresets (per-locale wins) and under the step's own config (the step
	// still wins). nil when the recipe declares none.
	localePresets map[string]project.LocaleDefaults
	// point is where this group's content sits in the context space, rendered
	// for the content memory (memory.NewPoint). It is injected into recycle as
	// config["point"]. That is how a fill asks the corpus for the answer
	// approved nearest here rather than the one it repeats most.
	//
	// It is resolved to the group's channel. A project flow bakes its
	// governance into the tool chain before any content is read, and every file
	// in the group shares the chain, so the channel is the finest place a fill
	// can name.
	point string

	// placed is the governance at each point a selector of the content item
	// places some of its blocks at (project.BlockPlacements), injected into the
	// producers as config["placements"]: each drafts, recycles and stamps a
	// placed block under its point's governance (coreprofile.PlacedAt).
	placed []placedBindings

	// voiceErr and termsErr say why the voice or the term rules the recipe
	// binds could not be resolved for a run that went ahead without them. A
	// step whose tool would have taken the missing binding warns, once, on
	// warn; a run whose tools take neither says nothing.
	voiceErr, termsErr error
	warnings           *bindingWarnings
}

// placedBindings is the governance at one point a content item's selectors
// place blocks at, with the selectors that place them there.
type placedBindings struct {
	rules []constraint.BlockRule
	at    *ProjectBindings
}

// placements projects the placed bindings for the producers.
func (b *ProjectBindings) placements() []coreprofile.Placement {
	if b == nil || len(b.placed) == 0 {
		return nil
	}
	out := make([]coreprofile.Placement, 0, len(b.placed))
	for _, p := range b.placed {
		g := coreprofile.Governance{}
		if p.at != nil {
			g = coreprofile.Governance{Profile: p.at.profile, TermRules: p.at.termRules, Constraints: p.at.constraints, Point: p.at.point}
		}
		out = append(out, coreprofile.Placement{Rules: p.rules, Governance: g})
	}
	return out
}

// bindingWarnings is where a run says which bindings it went ahead without,
// each once, however many steps and workers apply the set.
type bindingWarnings struct {
	mu   sync.Mutex
	to   io.Writer
	said map[string]bool
}

// unresolved warns, once per binding, that a tool ran without the voice or
// term rules the recipe binds.
func (b *ProjectBindings) unresolved(what string, err error) {
	ws := b.warnings
	if err == nil || ws == nil {
		return
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.said[what] {
		return
	}
	if ws.said == nil {
		ws.said = map[string]bool{}
	}
	ws.said[what] = true
	w := ws.to
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprintf(w, "Warning: this run goes ahead without the project's %s: %v\n", what, err)
}

// resolveProjectBindings resolves the standing voice + terminology context
// for one point of a project flow run: the governance in force there. The
// voice comes from the profile matching that point, else defaults.voice, else a
// convention voice.yaml, with the point's channel selecting the override inside
// it; the term rules come from that profile's standalone terms, else the
// project's own store. Returns nil when the project carries neither, so ad-hoc
// behavior is unchanged.
//
// point is the zero value for a run that is not split by governance. Every
// caller outside the grouping (groupInputsByBinding) passes it, which resolves
// the project-wide bindings.
func (a *App) resolveProjectBindings(cmd Command, proj *project.KapiProject, projectPath string, point project.GovernancePoint) (*ProjectBindings, error) {
	return a.resolveBindingsFor(cmd, proj, projectPath, point, a.TargetLang)
}

// resolveBindingsFor is resolveProjectBindings for a named target locale rather
// than the App's current one. Term rules are resolved per locale (a rule is a
// source term and the wording approved for THIS target), so a caller assembling
// the context for one unit says which locale it is asking about instead of
// setting a field on the App and hoping nothing else reads it meanwhile.
func (a *App) resolveBindingsFor(cmd Command, proj *project.KapiProject, projectPath string, point project.GovernancePoint, targetLang string) (*ProjectBindings, error) {
	b, err := a.resolveBindingParts(cmd, proj, projectPath, point, targetLang)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, nil
	}
	if b.voiceErr != nil {
		return nil, b.voiceErr
	}
	if b.termsErr != nil {
		return nil, b.termsErr
	}
	return b, nil
}

// resolveBindingParts is resolveBindingsFor with the voice and the term rules
// resolved independently: a binding that fails is left out of the set and its
// error kept on it (voiceErr, termsErr), so a caller can go ahead with the
// rest. The error it returns is one no part of the set survives.
func (a *App) resolveBindingParts(cmd Command, proj *project.KapiProject, projectPath string, point project.GovernancePoint, targetLang string) (*ProjectBindings, error) {
	root := filepath.Dir(projectPath)

	var profile *coreprofile.VoiceProfile
	store, release, voiceErr := a.VoiceLookupStore(cmd)
	if voiceErr == nil {
		profile, _, _, voiceErr = a.ResolveVoiceProfile(CmdContext(cmd), proj, root, VoiceResolveOptions{
			Store: store,
			Point: point,
		})
		release()
	}

	termRules, termsErr := a.ResolveTermRulesFor(cmd, targetLang, point)

	// Resolved directly rather than through ResolveGovernanceAtPoint: this is a
	// second read of a resolution the run has already reported, and reporting a
	// closing governance window twice would read as two events.
	a.attachRecipeAssets(CmdContext(cmd), proj)
	gov, err := proj.ResolveGovernanceFor(point)
	if err != nil {
		return nil, err
	}
	at := fillPoint(gov)

	// A selector of the content item may place some of its blocks at points of
	// their own, each resolved as the item's point with the selector's channel.
	var placed []placedBindings
	for _, place := range proj.BlockPlacements(point) {
		sub, err := a.resolveBindingParts(cmd, proj, projectPath, place.At(point), targetLang)
		if err != nil {
			return nil, err
		}
		if sub != nil && voiceErr == nil {
			voiceErr = sub.voiceErr
		}
		if sub != nil && termsErr == nil {
			termsErr = sub.termsErr
		}
		placed = append(placed, placedBindings{rules: place.Rules, at: sub})
	}

	if profile == nil && len(termRules) == 0 && at == "" && voiceErr == nil && termsErr == nil &&
		gov.Constraints.IsZero() && len(proj.Defaults.Tools) == 0 && len(proj.Defaults.Locales) == 0 && len(placed) == 0 {
		return nil, nil
	}
	return &ProjectBindings{
		placed:        placed,
		profile:       profile,
		termRules:     termRules,
		constraints:   gov.Constraints,
		ToolPresets:   proj.Defaults.Tools,
		localePresets: proj.Defaults.Locales,
		point:         at,
		voiceErr:      voiceErr,
		termsErr:      termsErr,
		warnings:      &bindingWarnings{},
	}, nil
}

// ToolRequires reports whether the tool schema declares the named requirement.
func ToolRequires(s *schema.ComponentSchema, req string) bool {
	if s == nil || s.ToolMeta == nil {
		return false
	}
	return slices.Contains(s.ToolMeta.Requires, req)
}

// ToolAccepts reports whether the tool schema declares the named optional
// capability: something the tool uses when the run has it and runs without.
func ToolAccepts(s *schema.ComponentSchema, cap string) bool {
	if s == nil || s.ToolMeta == nil {
		return false
	}
	return slices.Contains(s.ToolMeta.Accepts, cap)
}

// ResolveTermsStore returns the terms store a project-aware tool command should
// use, with no flag. Resolution order:
//
//  1. An explicit --termstore flag (named resource or path): a standalone store.
//  2. The `termstore:` of the profile governing the point
//     (project.ResolveGovernanceFor): a store named the way --termstore names
//     one. It binds a vocabulary to a region of the context space, and there is
//     nothing on the wire for it, so it names a store on this machine.
//  3. The project's own store.
//  4. Outside a project, the ./terms.db of the folder (folderTermsStore).
//
// The zero point resolves the project-wide binding, which is what every caller
// outside a partitioned flow run wants.
//
// Returns the zero selection (with nil error) when none of these exists, so
// callers fall through to the tool's default (no vocabulary).
func (a *App) ResolveTermsStore(cmd Command, point project.GovernancePoint) (StoreSelection, error) {
	if sel, ok, err := explicitTermsStore(cmd); ok || err != nil {
		return sel, err
	}

	projectPath, err := ResolveProjectPath(cmd)
	if err != nil {
		return StoreSelection{}, err
	}
	if projectPath == "" {
		return a.folderTermsStore(cmd)
	}
	root := filepath.Dir(projectPath)

	// The store follows the profile governing the point, and a context file's
	// channel or coordinates can place the point under another profile, so
	// the context files load with the recipe.
	proj, lerr := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if lerr != nil {
		return StoreSelection{}, fmt.Errorf("load project for terms: %w", lerr)
	}
	return termsStoreAt(proj, root, point)
}

// folderTermsStore returns the ./terms.db of the folder a command runs in: the
// store `kapi terms import` writes there outside a project. It returns the zero
// selection when the file does not exist, and for a command with no --termstore
// flag, which takes no terms store of its own.
func (a *App) folderTermsStore(cmd Command) (StoreSelection, error) {
	if cmd == nil || cmd.Flags().Lookup("termstore") == nil {
		return StoreSelection{}, nil
	}
	held, err := storage.Exists(folderTermsFile)
	if err != nil {
		return StoreSelection{}, fmt.Errorf("open terms %q: %w", folderTermsFile, err)
	}
	if !held {
		return StoreSelection{}, nil
	}
	a.noteFolderStore(cmd, "terms", folderTermsFile)
	return StoreSelection{Path: folderTermsFile}, nil
}

// noteFolderStore prints, once in a run and on stderr, that a command uses a
// store of the folder, which no flag and no kapi.yaml sets.
func (a *App) noteFolderStore(cmd Command, what, file string) {
	msg := fmt.Sprintf("Using the %s in ./%s", what, file)
	if a.Quiet || !a.firstNote(msg) {
		return
	}
	fmt.Fprintln(cmd.ErrOrStderr(), msg)
}

// termsStoreIn is ResolveTermsStore over a recipe the caller already holds,
// which may be an in-memory copy that differs from the file.
func termsStoreIn(cmd Command, proj *project.KapiProject, root string, point project.GovernancePoint) (StoreSelection, error) {
	if sel, ok, err := explicitTermsStore(cmd); ok || err != nil {
		return sel, err
	}
	return termsStoreAt(proj, root, point)
}

// explicitTermsStore is the store an explicit --termstore names, and whether
// the command names one.
func explicitTermsStore(cmd Command) (StoreSelection, bool, error) {
	if cmd == nil {
		return StoreSelection{}, false, nil
	}
	tbValue, _ := cmd.Flags().GetString("termstore")
	if tbValue == "" {
		return StoreSelection{}, false, nil
	}
	if strings.ContainsAny(tbValue, "/\\") || strings.HasSuffix(tbValue, ".db") {
		return StoreSelection{Path: tbValue, Explicit: true}, true, nil
	}
	path, err := resolveNamedResource("terms", tbValue)
	if err != nil {
		return StoreSelection{}, true, fmt.Errorf("resolve terms %q: %w", tbValue, err)
	}
	return StoreSelection{Path: path, Explicit: true}, true, nil
}

// termsStoreAt is the recipe's half of ResolveTermsStore: the `termstore:` of
// the profile governing the point, else the project's own store.
func termsStoreAt(proj *project.KapiProject, root string, point project.GovernancePoint) (StoreSelection, error) {
	rc, rerr := proj.ResolveGovernanceFor(point)
	if rerr != nil {
		return StoreSelection{}, rerr
	}
	bound, err := governedTermsPath(rc)
	if err != nil {
		return StoreSelection{}, err
	}
	coordinates := proj.CoordinatesAt(point, rc)
	if bound != "" {
		return StoreSelection{Path: bound, Profile: rc.Profile, Coordinates: coordinates, Axes: proj.AxisSpace(), At: point.At}, nil
	}
	return StoreSelection{Root: root, Profile: rc.Profile, Coordinates: coordinates, Axes: proj.AxisSpace(), At: point.At}, nil
}

// requireNamedTermsStore refuses a terms store the caller named with
// --termstore that does not exist. A run that read no vocabulary from a store
// it was told to read would report every term as kept.
func requireNamedTermsStore(cmd Command, sel StoreSelection) error {
	if !sel.Explicit || sel.Path == "" {
		return nil
	}
	held, err := storage.Exists(sel.Path)
	if err != nil {
		return fmt.Errorf("open terms %q: %w", sel.Path, err)
	}
	if held {
		return nil
	}
	given := sel.Path
	if cmd != nil {
		if v, _ := cmd.Flags().GetString("termstore"); v != "" {
			given = v
		}
	}
	return missingTermsStore(given)
}

// missingTermsStore is the error for a terms store that does not exist, named
// as the caller gave it, with the command that creates it.
func missingTermsStore(given string) error {
	if strings.ContainsAny(given, "/\\") || strings.HasSuffix(given, ".db") {
		return fmt.Errorf("terms store %q does not exist; import terms into it with `kapi terms import <file> --file %s`", given, termtext.ShellArg(given))
	}
	return fmt.Errorf("terms store %q does not exist; import terms into it with `kapi terms import <file> --name %s`, or list the named stores with `kapi terms list`", given, termtext.ShellArg(given))
}

// missingContentMemory is the error for a content memory that does not exist,
// named as the caller gave it, with the command that creates it.
func missingContentMemory(given string) error {
	if strings.ContainsAny(given, "/\\") || strings.HasSuffix(given, ".db") {
		return fmt.Errorf("content memory %q does not exist; import translations into it with `kapi memory import <file> --file %s`", given, termtext.ShellArg(given))
	}
	return fmt.Errorf("content memory %q does not exist; import translations into it with `kapi memory import <file> --name %s`, or list the named ones with `kapi memory list`", given, termtext.ShellArg(given))
}

// governedTermsPath returns the file behind the terms store a resolved
// governance names, or "" when the project's own terms govern.
//
// One rung: the matched profile's `termstore:`, a store name resolved the way
// `--termstore <name>` resolves one. It binds a vocabulary to a region of the
// context space and is the one place a recipe names a store of its own.
func governedTermsPath(rc *project.ResolvedGovernance) (string, error) {
	if rc == nil || rc.TermStore == "" {
		return "", nil
	}
	path, err := recipeNamedStore("terms", rc.TermStore)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("resolve termstore: %w", missingTermsStore(rc.TermStore))
	}
	if err != nil {
		return "", fmt.Errorf("resolve termstore %q: %w", rc.TermStore, err)
	}
	return path, nil
}

// ResolveTermRules builds the term rules governing the project for the active
// source and target locales: for each concept, the source term and the
// translation approved for the target locale. It reads the project's terms store
// in the workspace (see projectConcepts for the precedence). Returns nil when
// no terms store is in scope or it has no terms for the locale pair. The result
// is what every governed step takes under the "term_rules" key.
func (a *App) ResolveTermRules(cmd Command, targetLang string) ([]coreprofile.TermRule, error) {
	return a.ResolveTermRulesFor(cmd, targetLang, project.GovernancePoint{})
}

// ResolveTermRulesFor is ResolveTermRules scoped to one point in the
// context space: it reads the terms governing there (the profile's own
// `termstore:`, else the project's own terms), so a recipe governing two brands
// enforces each brand's vocabulary over its own content. The zero point is the
// project-wide resolution.
func (a *App) ResolveTermRulesFor(cmd Command, targetLang string, point project.GovernancePoint) ([]coreprofile.TermRule, error) {
	return a.resolveTermRules(cmd, a.SourceLocale(), targetLang, point)
}

// resolveTermRules is ResolveTermRulesFor for content written in source, for a
// caller that resolved the source language of its own project rather than
// reading the App's, which a long-lived App holds for whichever project
// resolved one last.
func (a *App) resolveTermRules(cmd Command, source, targetLang string, point project.GovernancePoint) ([]coreprofile.TermRule, error) {
	sel, err := a.ResolveTermsStore(cmd, point)
	if err != nil {
		return nil, err
	}
	return a.termRulesFor(cmd, sel, source, targetLang, point)
}

// resolveTermRulesIn is resolveTermRules over a recipe the caller already
// holds, which may be an in-memory copy that differs from the file (an impact
// question applies a proposed change to one and discards it).
func (a *App) resolveTermRulesIn(cmd Command, proj *project.KapiProject, root, source, targetLang string, point project.GovernancePoint) ([]coreprofile.TermRule, error) {
	sel, err := termsStoreIn(cmd, proj, root, point)
	if err != nil {
		return nil, err
	}
	return a.termRulesFor(cmd, sel, source, targetLang, point)
}

// termRulesFor derives the term rules from the concepts that hold at a point
// in the store a selection names.
func (a *App) termRulesFor(cmd Command, sel StoreSelection, source, targetLang string, point project.GovernancePoint) ([]coreprofile.TermRule, error) {
	concepts, _, err := a.selectionConcepts(cmd, sel)
	if err != nil {
		return nil, err
	}
	if !zeroPoint(point) {
		concepts = sel.Holding(concepts)
	}
	if len(concepts) == 0 {
		return nil, nil
	}

	target := model.LocaleID(targetLang)
	if target == "" {
		target = model.LocaleID(a.TargetLang)
	}
	// One derivation for every surface (sqlterms.RulesFromConcepts): each
	// concept's head term with its forms, its preferred target term as the
	// replacement, and its admitted and approved terms as accepted renderings. A
	// do-not-translate concept is answered by the source term alone, including in
	// a locale the store has never heard of, such as the pseudo locale.
	return sqlterms.RulesFromConcepts(concepts, model.LocaleID(source), target), nil
}

// projectConcepts loads the terms concepts governing a point, for the
// read-only check gates.
//
// The project's terms live in its store in the user's workspace, and every
// surface reads that store: a gate, `kapi terms lookup`, `kapi context search`
// and the MCP tools. `kapi store import` reads a `.terms.json` from the
// checkout into the store.
//
// Two rungs. An explicit --termstore or the `termstore:` of the profile
// governing the point selects that store by name. Otherwise the project's own
// terms answer.
//
// point scopes the resolution to the terms binding governing there, and to the
// concepts that hold at that point. A concept scoped to one profile
// (termtypes.PropProfile) holds only where that profile governs. One scoped to
// coordinates (termtypes.PropCoordinates) holds only where the point sits at them,
// so a rule kept from the app's strings says nothing about the docs. The zero
// point lists every concept.
func (a *App) projectConcepts(cmd Command, point project.GovernancePoint) ([]termtypes.Concept, error) {
	concepts, sel, err := a.storeConcepts(cmd, point)
	if err != nil || zeroPoint(point) {
		return concepts, err
	}
	// A concept scoped to one profile (termtypes.PropProfile) holds only where that
	// profile governs. One scoped to coordinates (termtypes.PropCoordinates) holds
	// only where the point sits at them, so a rule kept from the app's strings
	// says nothing about the docs.
	return sel.Holding(concepts), nil
}

// zeroPoint reports the point that names no location, which asks for the
// project-wide answer.
func zeroPoint(point project.GovernancePoint) bool {
	return point.Profile == "" && point.Collection == "" && point.Path == ""
}

// storeConcepts reads every concept in the terms store governing a point, with
// the selection that names the profile and the coordinates there.
func (a *App) storeConcepts(cmd Command, point project.GovernancePoint) ([]termtypes.Concept, StoreSelection, error) {
	sel, err := a.ResolveTermsStore(cmd, point)
	if err != nil {
		return nil, StoreSelection{}, err
	}
	return a.selectionConcepts(cmd, sel)
}

// selectionConcepts reads every concept in the terms store a selection names,
// and returns the selection beside them.
func (a *App) selectionConcepts(cmd Command, sel StoreSelection) ([]termtypes.Concept, StoreSelection, error) {
	ctx := CmdContext(cmd)
	memo := conceptMemoOf(ctx)
	if sel.InProject() {
		db, err := a.ProjectDB(ctx, sel.Root)
		if errors.Is(err, errNoProjectStore) {
			return nil, sel, nil
		}
		if err != nil {
			return nil, sel, err
		}
		if db.Terms() == nil {
			return nil, sel, nil
		}
		key := "project\x00" + sel.Root
		if concepts, ok := memo.get(key); ok {
			return concepts, sel, nil
		}
		concepts, err := db.Terms().Concepts(ctx)
		if err != nil {
			return nil, sel, fmt.Errorf("list terms concepts: %w", err)
		}
		memo.put(key, concepts)
		return concepts, sel, nil
	}
	if err := requireNamedTermsStore(cmd, sel); err != nil {
		return nil, sel, err
	}
	if sel.Path != "" {
		if held, _ := storage.Exists(sel.Path); held {
			key := "path\x00" + sel.Path
			if concepts, ok := memo.get(key); ok {
				return concepts, sel, nil
			}
			tb, err := sqlterms.NewSQLiteStore(sel.Path)
			if err != nil {
				return nil, sel, fmt.Errorf("open terms %q: %w", sel.Path, err)
			}
			defer tb.Close()
			concepts, err := tb.Concepts(ctx)
			if err != nil {
				return nil, sel, fmt.Errorf("list terms concepts: %w", err)
			}
			memo.put(key, concepts)
			return concepts, sel, nil
		}
	}
	return nil, sel, nil
}

// conceptMemoKey is the context key of a conceptMemo.
type conceptMemoKey struct{}

// conceptMemo holds the concepts each terms store answered within one read
// of a project, such as a check run or an Overview rule count. Those reads
// ask for the concepts once per file, language and point, and a store does not
// change while they run, so each store is loaded once and its concepts are
// shared. The concepts are read-only to every holder.
type conceptMemo struct {
	mu      sync.Mutex
	byStore map[string][]termtypes.Concept
}

// withConceptMemo returns ctx carrying a conceptMemo, keeping one ctx already
// carries. Mark only an operation that writes no terms while it runs.
func withConceptMemo(ctx context.Context) context.Context {
	if conceptMemoOf(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, conceptMemoKey{}, &conceptMemo{byStore: map[string][]termtypes.Concept{}})
}

// conceptMemoOf returns the conceptMemo ctx carries, nil when it carries none.
func conceptMemoOf(ctx context.Context) *conceptMemo {
	m, _ := ctx.Value(conceptMemoKey{}).(*conceptMemo)
	return m
}

// get returns the concepts recorded for the store key names. A nil memo
// records nothing.
func (m *conceptMemo) get(key string) ([]termtypes.Concept, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	concepts, ok := m.byStore[key]
	return concepts, ok
}

// put records the concepts of the store key names. A nil memo drops them.
func (m *conceptMemo) put(key string, concepts []termtypes.Concept) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.byStore[key] = concepts
}

// runProjectStepsOver runs a project flow's steps over an explicit input set.
// The convergence loop uses it to drive the default flow over a chosen
// (locale, pending-files) slice per pass; RunFromProject drives it once per
// resolved locale pass.
func (a *App) runProjectStepsOver(ctx context.Context, cmd Command, flowName string, spec *flow.StepsSpec, rCtx *flow.ResourceContext, inputPaths []string) error {
	if err := refuseProjectFlowOverKpz(inputPaths); err != nil {
		return err
	}
	sink, err := a.resolveRunSink(cmd, spec, inputPaths)
	if err != nil {
		return err
	}
	concurrency, _ := cmd.Flags().GetInt("concurrency")

	// A flow whose every tool is monolingual reconciles the source alone, so it
	// runs on a project that declares no target languages. Only a chain that
	// crosses a language pair needs the locale.
	if a.TargetLang == "" && flow.FlowNeedsTargetLanguage(spec, flow.BuildToolInfoMap(a.ToolReg)) {
		return errors.New("--target-lang is required")
	}

	// Assemble the pass's tool chain through the shared builder (placement
	// gate, per-step config resolution, project content memory injection). The
	// multi-locale orchestrator (RunFlowAllLocales) uses the same implementation.
	projectTools, cleanup, err := a.buildProjectFlowTools(cmd, flowName, spec, rCtx, nil)
	if err != nil {
		return err
	}
	defer cleanup()
	defer reportFailedDrafts(cmd, projectTools)
	defer func() {
		for _, line := range leftOutLines(projectTools...) {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", line)
		}
	}()

	// A convergence worker appends its progress tap as a trailing read-only
	// step: it observes blocks leaving the pipeline and feeds the run's live
	// unit_progress events. Never set outside converge workers.
	if a.convergeProgressTap != nil {
		// The tap reads the chain's producers for what they served from the
		// block store: a reused draft carries the provenance of the engine that
		// made it, so only the tool that skipped the call can say it skipped one.
		if tap, ok := a.convergeProgressTap.(*convergeTap); ok {
			tap.countReuse(projectTools)
		}
		projectTools = append(projectTools, a.convergeProgressTap)
	}

	// Store original buildFlowTools and temporarily replace it.
	origBuild := a.projectFlowTools
	a.projectFlowTools = projectTools
	defer func() { a.projectFlowTools = origBuild }()

	if len(inputPaths) == 1 {
		return a.runSingleFile(ctx, cmd, flowName, inputPaths[0], sink)
	}
	return a.runMultipleFiles(ctx, cmd, flowName, inputPaths, concurrency, sink)
}

// refuseProjectFlowOverKpz refuses a project flow given a .kpz package. A
// project flow reads the project's files with their recipe configuration and
// writes its work to the project store. A package holds files of its own with
// a store of its own. kapi exec runs one tool on the package itself, and
// kapi merge brings the package's work into the project.
func refuseProjectFlowOverKpz(inputPaths []string) error {
	for _, p := range inputPaths {
		if IsKpzPath(p) {
			//nolint:staticcheck // ST1005: two sentences a person reads, the second ending in a full stop.
			return WithExitCode(ExitUsage, fmt.Errorf("%s is a package, and a project flow runs over the project's files. "+
				"Run `kapi exec <tool> %s` to run one tool on the package, or `kapi merge %s` to bring it into the project first.", p, termtext.ShellArg(p), termtext.ShellArg(p)))
		}
	}
	return nil
}

// newStepTool builds the tool of a flow step in the languages of a. The
// registry's preprocessor supplies the source language of the App that made the
// registry, and passApp gives a pass an App with a language of its own.
func (a *App) newStepTool(id registry.ToolID, config map[string]any) (tool.Tool, error) {
	return a.ToolReg.NewToolWithConfig(id, ApplySourceLocale(a.SourceLocale(), maps.Clone(config)), a.TargetLang)
}

// toolFromStep creates a tool.Tool from a flow step definition.
// Uses the tool registry as the single source of truth. If rCtx is non-nil,
// resource references in the step config are resolved before applying.
//
// policies are the redaction policies a redact step takes (applyFlowRedaction).
func (a *App) toolFromStep(step flow.FlowStep, cmd Command, rCtx *flow.ResourceContext, policies flowPolicies) (tool.Tool, func(), error) {
	toolID := registry.ToolID(step.Tool)

	// A step's argv comes from a file, which is not necessarily written by
	// whoever is running kapi. Building an exec-class tool needs an
	// established trust decision for the project (host/exectrust.go).
	noop := func() {}
	if err := a.checkExecToolAllowed(step.Tool); err != nil {
		return nil, noop, err
	}

	// Try config factory first (schema-driven tools).
	if a.ToolReg.Has(toolID) {
		config, cleanup, err := a.stepToolConfigUnder(step, cmd, rCtx, policies)
		if err != nil {
			return nil, noop, err
		}
		config, err = a.recipeCommandConfig(step.Tool, config)
		if err != nil {
			cleanup()
			return nil, noop, err
		}

		t, err := a.newStepTool(toolID, config)
		if withholdsNothing(err) && a.redactionElsewhere(policies) {
			t, err = newIdleRedactStep()
		}
		if err != nil {
			cleanup()
			// Return the real failure (a credential-resolution or config
			// error). NewToolWithConfig already falls back to the zero-arg
			// factory for tools with no ConfigFactory, so retrying NewTool
			// here could only mask the cause (or silently swap in a
			// mock-provider default for AI tools).
			return nil, noop, fmt.Errorf("tool %q: %w", step.Tool, err)
		}
		return t, cleanup, nil
	}

	// Unregistered name: fall back to the zero-arg factory for its error text.
	t, err := a.ToolReg.NewTool(toolID)
	if err != nil {
		return nil, noop, fmt.Errorf("tool %q: %w", step.Tool, err)
	}
	return t, noop, nil
}

// stepToolConfig assembles the config a project flow step's tool is built with:
// the step's own config with resource references resolved, the project's
// standing bindings applied (tool preset, locale preset, voice profile, point,
// term rules), and the content memory granted.
//
// It is the config half of toolFromStep, split out so a surface that runs one
// tool over one unit outside a flow (ToolConfigForUnit) reaches the same
// assembly rather than writing a second one. The returned cleanup releases any
// store the memory grant opened and is always safe to call.
func (a *App) stepToolConfig(step flow.FlowStep, cmd Command, rCtx *flow.ResourceContext) (map[string]any, func(), error) {
	return a.stepToolConfigUnder(step, cmd, rCtx, a.chainPolicies(rCtx))
}

// stepToolConfigUnder is stepToolConfig with the redaction policies a redact
// step takes given by the caller.
func (a *App) stepToolConfigUnder(step flow.FlowStep, cmd Command, rCtx *flow.ResourceContext, policies flowPolicies) (map[string]any, func(), error) {
	noop := func() {}
	toolSchema := a.ToolReg.Schema(registry.ToolID(step.Tool))
	config := step.Config
	if rCtx != nil && toolSchema != nil {
		var err error
		config, err = flow.ResolveToolConfig(config, toolSchema, *rCtx)
		if err != nil {
			return nil, noop, fmt.Errorf("resolve config for %q: %w", step.Tool, err)
		}
	}
	config = a.ApplyProjectBindings(step.Tool, toolSchema, config)
	config, err := a.redactStepConfig(policies, step.Tool, config)
	if err != nil {
		return nil, noop, err
	}
	config, err = a.applyReviewFeedback(step.Tool, config, cmd)
	if err != nil {
		return nil, noop, err
	}
	config = a.applyOlderPrompt(step.Tool, config)

	// The grant happens here, on the config map, at the one place a flow step
	// becomes a tool. The map takes the handle for any tool that declared it
	// wants one, whatever that tool's concrete config type.
	return a.grantMemory(step.Tool, config, cmd)
}

// resolveRunBindings returns the standing context a flow run should carry.
//
// The project path (RunFromProject, converge) resolves bindings up front. A
// built-in flow given explicit files (`kapi translate messages.json` in a
// project) resolves them here, so it carries the recipe's tools and terms.
//
// Outside a project, `--termstore`, or the ./terms.db of the folder, gives the
// run a binding set holding just those terms, so they reach the translate
// prompt as well as term-check.
//
// inputPath is the file this chain will process; the collection that claims it
// decides the voice and terms. Empty resolves the project-wide bindings.
//
// Nothing here is fatal. A voice or terms binding that cannot be resolved
// leaves the run without it, and the recipe's tool settings (defaults.tools,
// defaults.locales) still apply. The first step whose tool would have taken a
// missing binding says so on stderr (applyBindingsFor). A -p that names no
// project is warned of here.
func (a *App) resolveRunBindings(inputPath string, cmd ...Command) *ProjectBindings {
	if a.ProjectBindings != nil {
		return a.ProjectBindings
	}
	if len(cmd) == 0 || cmd[0] == nil {
		return nil
	}
	c := cmd[0]

	projectPath, rerr := ResolveProjectPath(c)
	if rerr != nil {
		fmt.Fprintf(c.ErrOrStderr(), "Warning: this run applies no kapi.yaml: %v\n", rerr)
	}
	if rerr == nil && projectPath != "" {
		proj, err := project.Load(projectPath)
		if err != nil {
			fmt.Fprintf(c.ErrOrStderr(), "Warning: %s does not load, so this run applies none of it: %v\n", projectPath, err)
		} else {
			point := a.GovernancePointFor("", "")
			if inputPath != "" {
				root, aerr := filepath.Abs(filepath.Dir(projectPath))
				if rel, ok := projectRelPath(root, inputPath); aerr == nil && ok && !ProjectIgnores(root, rel) {
					point = a.GovernancePointFor("", rel)
				}
			}
			if rc, rerr := proj.ResolveGovernanceFor(point); rerr == nil {
				a.NoteGovernance(c, rc)
			}
			// The recipe's tool settings (defaults.tools, defaults.locales) come
			// from the recipe alone, so the run keeps them either way. A binding
			// that was left out is said on stderr, whether or not the run is
			// quiet, by the first step whose tool would have taken it
			// (applyBindingsFor). A run whose tools take no voice, such as a
			// pseudo-translation, has nothing to say about one.
			b, err := a.resolveBindingParts(c, proj, projectPath, point, a.TargetLang)
			if err != nil {
				fmt.Fprintf(c.ErrOrStderr(), "Warning: this run applies the tool settings in kapi.yaml without its voice and terms: %v\n", err)
				return recipePresets(proj)
			}
			if b != nil {
				b.warnings.to = c.ErrOrStderr()
			}
			return b
		}
	}

	// No project: the run carries a binding set holding just the terms of
	// --termstore or of the folder, so they reach translate's prompt as well as
	// term-check. A project that did not load, reported above, gets neither.
	named, _ := c.Flags().GetString("termstore")
	if named == "" && (rerr != nil || projectPath != "") {
		return nil
	}
	termRules, err := a.ResolveTermRules(c, a.TargetLang)
	if err != nil {
		if !a.Quiet {
			from := "--termstore"
			if named == "" {
				from = "./" + folderTermsFile
			}
			fmt.Fprintf(c.ErrOrStderr(), "Warning: %s: %v\n", from, err)
		}
		return nil
	}
	if len(termRules) == 0 {
		return nil
	}
	return &ProjectBindings{termRules: termRules}
}

// recipePresets is the part of a project's bindings the recipe holds on its
// own: the tool presets, project-wide and per locale. nil when it declares none.
func recipePresets(proj *project.KapiProject) *ProjectBindings {
	if len(proj.Defaults.Tools) == 0 && len(proj.Defaults.Locales) == 0 {
		return nil
	}
	return &ProjectBindings{ToolPresets: proj.Defaults.Tools, localePresets: proj.Defaults.Locales}
}

// ApplyProjectBindings injects the project's standing context into a step's
// config: the tool's project preset (defaults.tools, applied under the step's
// own keys, so the step wins), then the voice and terminology bindings when
// the tool can honor them and the step did not set them explicitly. Returns
// the (possibly cloned) config so the recipe's in-memory step config is never
// mutated.
func (a *App) ApplyProjectBindings(toolName string, s *schema.ComponentSchema, config map[string]any) map[string]any {
	return a.applyBindings(a.ProjectBindings, toolName, s, config)
}

// applyBindings is ApplyProjectBindings over an explicit binding set, so a run
// with no project (an ad-hoc `kapi translate --termstore …`) can still carry the
// terminology the user asked for.
func (a *App) applyBindings(b *ProjectBindings, toolName string, s *schema.ComponentSchema, config map[string]any) map[string]any {
	return a.applyBindingsFor(b, toolName, s, config, a.TargetLang)
}

// withToolPresets is config under the project's preset for the tool and the preset
// of the current target language, as a step of the tool gets it.
func (a *App) withToolPresets(toolName string, config map[string]any) map[string]any {
	if a.ProjectBindings == nil {
		return config
	}
	return a.ProjectBindings.withToolPresets(toolName, config, a.TargetLang)
}

// withToolPresets merges the presets for a tool under config. The step wins over the
// preset of the language, and that one over the project's.
func (b *ProjectBindings) withToolPresets(toolName string, config map[string]any, targetLang string) map[string]any {
	preset := b.ToolPresets[toolName]
	if lp, ok := b.localePresets[targetLang]; ok && len(lp.Tools) > 0 {
		preset = MergeToolPreset(preset, lp.Tools[toolName])
	}
	return MergeToolPreset(preset, config)
}

// applyBindingsFor is applyBindings for a named target locale rather than the
// App's current one, so the per-locale tool preset resolves for the locale the
// caller is asking about.
func (a *App) applyBindingsFor(b *ProjectBindings, toolName string, s *schema.ComponentSchema, config map[string]any, targetLang string) map[string]any {
	if b == nil {
		return config
	}

	config = b.withToolPresets(toolName, config, targetLang)

	clone := func() {
		next := make(map[string]any, len(config)+1)
		maps.Copy(next, config)
		config = next
	}

	// Voice profile → translate steps, recycle and the AI review. Translate
	// consumes it as prompt guidance. Recycle stamps it onto every target it
	// fills, so a recycled target is as attributable to the governing context
	// as a translated one. Review judges against it, so the score answers the
	// question the voice checks ask.
	takesVoice := isTranslateTool(toolName, s) || isMemoryRecycleTool(toolName, s) || isAIReviewTool(toolName, s)
	if takesVoice {
		b.unresolved("voice", b.voiceErr)
	}
	if b.profile != nil && takesVoice {
		if _, ok := config["profile"]; !ok {
			clone()
			config["profile"] = b.profile
		}
	}

	// Context point → recycle and translate. A fill asks the content memory from
	// where it is, so a source string the record answers more than one way is
	// answered by the approval nearest this point rather than by whichever
	// wording the corpus happens to repeat most.

	// Translate needs it for a different reason: it reads the block's own
	// history as reference, and a wording approved for one surface must not
	// steer another.
	if b.point != "" && (isMemoryRecycleTool(toolName, s) || isTranslateTool(toolName, s)) {
		if _, ok := config["point"]; !ok {
			clone()
			config["point"] = b.point
		}
	}

	// Term rules → the steps governed by terminology: term-check, which declares
	// RequiresTerms, and the producers, which do not.
	//
	// Translate renders the rules straight into its prompt, but it declares
	// Requires{TargetLanguage, Credentials} without Terms. The rules are wired
	// here the way the voice profile is above, so the terms are enforced at
	// generation as well as checked afterwards. Adding Terms to translate's
	// Requires would gate nothing else and imply a terms store is mandatory.
	//
	// Every tool below takes the rule list under one key and projects it for
	// itself (a prompt line, a check, a fill recycle refuses).
	takesTerms := ToolRequires(s, schema.RequiresTerms) ||
		isTranslateTool(toolName, s) || isMemoryRecycleTool(toolName, s) ||
		isPseudoTranslateTool(toolName, s) || isDNTCheckTool(toolName, s) ||
		isAIReviewTool(toolName, s)
	if takesTerms {
		b.unresolved("term rules", b.termsErr)
	}
	if len(b.termRules) > 0 && takesTerms {
		if _, ok := config["term_rules"]; !ok {
			clone()
			config["term_rules"] = b.termRules
		}
	}

	// Placements → the producers. A block a recipe selector places at a point
	// of its own is drafted, recycled and stamped under that point's
	// governance, and the staleness gate recomputes it the same way
	// (verify_staleness.go).
	if placements := b.placements(); len(placements) > 0 && isProducerTool(toolName, s) {
		if _, ok := config[coreprofile.PlacementsConfigKey]; !ok {
			clone()
			config[coreprofile.PlacementsConfigKey] = placements
		}
	}

	// Constraints → the producers. Translate renders each block's limit into
	// its prompt; translate and recycle fold the point's constraint into the
	// governance stamp the staleness gate recomputes (verify_staleness.go).
	if !b.constraints.IsZero() && (isTranslateTool(toolName, s) || isMemoryRecycleTool(toolName, s)) {
		if _, ok := config["constraints"]; !ok {
			clone()
			config["constraints"] = b.constraints
		}
	}

	return config
}

// MergeToolPreset overlays a step's config onto its project-level tool preset
// (defaults.tools): the preset supplies defaults, the step's own keys win.
// Returns config unchanged when there is no preset, and never mutates either
// input map.
func MergeToolPreset(preset, config map[string]any) map[string]any {
	if len(preset) == 0 {
		return config
	}
	merged := make(map[string]any, len(preset)+len(config))
	maps.Copy(merged, preset)
	maps.Copy(merged, config)
	return merged
}

// isTranslateTool reports whether a step's tool is the translate tool, which
// accepts a voice profile via config["profile"].
func isTranslateTool(toolName string, s *schema.ComponentSchema) bool {
	if toolName == "translate" {
		return true
	}
	return s != nil && s.ToolMeta != nil && s.ToolMeta.ID == "translate"
}

// isProducerTool reports whether a step's tool writes targets it stamps with
// the governing context: translate (an AI or an MT engine) and recycle.
func isProducerTool(toolName string, s *schema.ComponentSchema) bool {
	return isTranslateTool(toolName, s) || isMemoryRecycleTool(toolName, s)
}

// isAIReviewTool reports whether a step's tool is the AI review tool, which
// takes the governing voice profile via config["profile"] and the terminology
// via config["term_rules"] and scores the translation against both.
func isAIReviewTool(toolName string, s *schema.ComponentSchema) bool {
	if toolName == "review" {
		return true
	}
	return s != nil && s.ToolMeta != nil && s.ToolMeta.ID == "review"
}

// isDNTCheckTool reports whether a step is the do-not-translate check.
//
// It is listed here rather than given schema.RequiresTerms because the check is
// valid with no store bound: the recipe may name its terms directly. What it
// must not be is a check with nothing to check: with an empty list it passes
// everything, which is the reassurance a guardrail should never give.
func isDNTCheckTool(toolName string, s *schema.ComponentSchema) bool {
	if toolName == "dnt-check" {
		return true
	}
	return s != nil && s.ToolMeta != nil && s.ToolMeta.ID == "dnt-check"
}

// isPseudoTranslateTool reports whether a step is the pseudo-translate tool.
//
// It takes the rules for the do-not-translate ones alone: a product name has to
// survive the probe, or the probe reports a bug in every string that mentions
// one. Listed here rather than given schema.RequiresTerms, which would make a
// terms store mandatory for a tool that runs offline with nothing bound.
func isPseudoTranslateTool(toolName string, s *schema.ComponentSchema) bool {
	if toolName == "pseudo-translate" {
		return true
	}
	return s != nil && s.ToolMeta != nil && s.ToolMeta.ID == "pseudo-translate"
}

// isMemoryRecycleTool reports whether a step's tool is the memory recycle tool,
// which accepts the governing context via config["profile"] and config["term_rules"]
// to stamp onto the targets it fills.
func isMemoryRecycleTool(toolName string, s *schema.ComponentSchema) bool {
	if toolName == "recycle" {
		return true
	}
	return s != nil && s.ToolMeta != nil && s.ToolMeta.ID == "recycle"
}

// startStepProgress starts a 200ms ticker that renders a single-line pipeline
// progress status to w using \r overwrite. Returns a stop function that clears
// the line and stops the ticker.
//
// Output format:
//
//	[2.3s] ● translate [47/120] → ○ qa [32/120] → ◌ term-enforce
func startStepProgress(w io.Writer, metrics *flow.PipelineMetrics) func() {
	start := time.Now()
	ticker := time.NewTicker(200 * time.Millisecond)
	stop := make(chan struct{})
	stopped := make(chan struct{})

	go func() {
		defer close(stopped)
		for {
			select {
			case <-ticker.C:
				renderStepProgress(w, metrics, start)
			case <-stop:
				return
			}
		}
	}()

	return func() {
		ticker.Stop()
		close(stop)
		<-stopped
		// Clear the line.
		fmt.Fprintf(w, "\r\033[K")
	}
}

func renderStepProgress(w io.Writer, metrics *flow.PipelineMetrics, start time.Time) {
	snap := metrics.Snapshot()
	elapsed := time.Since(start).Truncate(100 * time.Millisecond)

	var b strings.Builder
	b.WriteString(fmt.Sprintf("\r\033[K[%s]", elapsed))

	for i, s := range snap {
		if i > 0 {
			b.WriteString(" → ")
		} else {
			b.WriteByte(' ')
		}

		switch {
		case s.PartsIn == 0:
			// Pending
			b.WriteString("◌ ")
			b.WriteString(s.Name)
		case s.PartsIn > s.PartsOut:
			// Active
			b.WriteString("● ")
			b.WriteString(s.Name)
			b.WriteString(fmt.Sprintf(" [%d/%d]", s.PartsOut, s.PartsIn))
		default:
			// Done
			b.WriteString("○ ")
			b.WriteString(s.Name)
			b.WriteString(fmt.Sprintf(" [%d/%d]", s.PartsOut, s.PartsIn))
		}
	}

	fmt.Fprint(w, b.String())
}

// failedDraftReporter is a producer that can name the units whose reply failed
// draft validation (core/ai/tools).
type failedDraftReporter interface {
	FailedDrafts() []aitools.FailedDraft
}

// reportFailedDrafts tells the person which units got no draft because the
// model's reply failed validation twice. Each unit stays owed, so the next run
// drafts it again.
func reportFailedDrafts(cmd Command, tools []tool.Tool) {
	for _, tl := range tools {
		r, ok := tl.(failedDraftReporter)
		if !ok {
			continue
		}
		for _, f := range r.FailedDrafts() {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: no draft for %s: the model's reply was rejected (%s)\n", termtext.Plain(f.Label(), maxReason), termtext.Plain(f.Reason, maxReason))
		}
	}
}
