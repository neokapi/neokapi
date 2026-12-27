package host

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/neokapi/neokapi/core/container"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/safeio"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/tool"
	"golang.org/x/sync/errgroup"
)

// FormatMapping maps a glob pattern to a format reference string.
type FormatMapping struct {
	Pattern string // glob pattern (matched against filename)
	Format  string // format reference (e.g. "okf_openxml:wellFormed")
}

// ParseFormatMappings parses "-m" flag values in "pattern=format" form.
func ParseFormatMappings(values []string) ([]FormatMapping, error) {
	mappings := make([]FormatMapping, 0, len(values))
	for _, v := range values {
		i := strings.LastIndex(v, "=")
		if i <= 0 {
			return nil, fmt.Errorf("invalid format mapping %q: expected pattern=format", v)
		}
		mappings = append(mappings, FormatMapping{
			Pattern: v[:i],
			Format:  v[i+1:],
		})
	}
	return mappings, nil
}

// matchFormatMapping returns the format for the first mapping whose pattern
// matches the file's base name. Returns "" if no mapping matches.
func matchFormatMapping(filePath string, mappings []FormatMapping) string {
	base := filepath.Base(filePath)
	for _, m := range mappings {
		if matched, _ := filepath.Match(m.Pattern, base); matched {
			return m.Format
		}
	}
	return ""
}

// ToolRunConfig configures RunToolOnFiles.
type ToolRunConfig struct {
	ToolName string
	// Project is the recipe of the project the command resolved, "" for none.
	// A file the project holds commits under the project's lock and is
	// recorded in its history, as kapi apply in the project would.
	Project        string
	Files          []string
	FormatMappings []FormatMapping
	Concurrency    int
	JSONOutput     bool
	JQ             string // optional jq filter for JSON output
	Colorize       bool   // ANSI-color JSON output
	FailOnUnknown  bool
	NoWarn         bool
	Progress       bool
	OutputTemplate string
	// InPlace: write back to the input file path instead of expanding
	// OutputTemplate. Enabled automatically when all inputs are KBF
	// files and -o was omitted. KBF writers are locale-additive,
	// so in-place accumulates translations rather than clobbering.
	InPlace bool
	// DefaultLayout: no -o/--output-dir was given, so resolve each output
	// path with localeOutputPath: swap the source locale in the input path
	// if present, else write under a {lang}/ directory beside the input.
	DefaultLayout bool
	TargetLang    string
	// Pack: when the input is a .kpz workspace, auto-eject the transform to
	// the .kpz (the --pack flag); otherwise the cache is left dirty.
	Pack bool
	// TargetFile pairs the one file Files names with its translation in
	// TargetLang, for a tool that reads targets (ReadsTargets): each block
	// carries the translation the file holds for it (runToolOnPair).
	TargetFile     string
	TracePath      string // write flow trace JSON to this file
	ParallelBlocks int    // fan out block processing across N goroutines (0 = off)
	// ToolConfig is the tool's parameters as the command sets them. With the
	// tool's contract it settles whether the tool calls a provider, which is
	// what the project's redaction policy applies to.
	ToolConfig   map[string]any
	NewTool      func() (tool.Tool, error)
	NewCollector func() flow.Collector
	AfterTool    func() // called after tool execution completes (e.g. to clear progress)

	// policy is the project's redaction policy as it applies to the file this
	// run reads, settled per file by RunToolOnFiles (filePolicy).
	policy toolRunPolicy
}

// filePolicy returns cfg with the redaction policy the project declares for
// file, so the chain built for that file redacts under the file's own rules.
func (a *App) filePolicy(cfg ToolRunConfig, proj *project.KapiProject, file string) (ToolRunConfig, error) {
	policy, err := a.toolRunPolicyFor(cfg.Project, proj, file, cfg.ToolName, cfg.ToolConfig)
	if err != nil {
		return cfg, err
	}
	cfg.policy = policy
	return cfg, nil
}

// checkPackagePolicy refuses a run of a tool that sends blocks out (to a
// provider, or to a program kapi runs) over a .kpz package in a project that
// declares a redaction policy on a collection or a content item. The run
// builds one chain for every file the package holds, and those files may sit
// in collections under different policies, so no single policy covers them.
//
// A redacted package (kpz.Redaction) whose vault is among the project's batch
// vaults runs. kapi extract --format kpz wrote it in this project and
// withheld each file's values under that file's policy. The package holds
// tokens where the originals were, and the originals stay in the vault until
// kapi merge restores them. Any other redacted package is refused, since
// nothing here says which rules withheld its values.
func (a *App) checkPackagePolicy(cfg ToolRunConfig, proj *project.KapiProject) error {
	if cfg.Project == "" || !a.toolSendsBlocksOut(cfg.ToolName, cfg.ToolConfig) {
		return nil
	}
	var declaredAt string
	for _, declared := range proj.DeclaredRedactions() {
		if declared.At != "defaults.redaction" {
			declaredAt = declared.At
			break
		}
	}
	if declaredAt == "" {
		return nil
	}
	pkgPath := cfg.Files[0]
	if r := packageRedaction(pkgPath); r != nil {
		if packageVaultHere(cfg.Project, r) {
			return nil
		}
		return fmt.Errorf("kapi did not run %s: %s is a redacted package, and its vault is not in this project. The project declares a redaction policy at %s. Run %s on the project's files", cfg.ToolName, DisplayName(pkgPath), declaredAt, cfg.ToolName)
	}
	return fmt.Errorf("the project declares a redaction policy at %s, and %s would run over every file of %s under one policy. Run it on the project's files, so each file is redacted under its own policy", declaredAt, cfg.ToolName, DisplayName(pkgPath))
}

// errExecRedactWithoutRules replaces tools.ErrNoRedactRules for `kapi exec redact`, with
// the flags of the command.
var errExecRedactWithoutRules = errors.New("redact has no rules, so it would withhold nothing. Nothing was written. " +
	"Give it a rules file with --rules-path <file>, or set defaults.redaction in " + project.RecipeFileName + ", with enabled: true and rules: <file>")

// newToolChain builds the run's tool and the steps its redaction policy puts
// around it.
func (a *App) newToolChain(cfg ToolRunConfig) (toolChain, error) {
	newTool := cfg.NewTool
	if len(cfg.policy.own.list) > 0 {
		// redact in a project: the policy that covers the file applies beside
		// the rules the command gives.
		newTool = func() (tool.Tool, error) {
			config, err := a.redactStepConfig(cfg.policy.own, cfg.ToolName, cfg.ToolConfig)
			if err != nil {
				return nil, err
			}
			return a.ToolReg.NewToolWithConfig(registry.ToolID(cfg.ToolName), config, cfg.TargetLang)
		}
	}
	t, err := newTool()
	if withholdsNothing(err) {
		return toolChain{}, errExecRedactWithoutRules
	}
	if err != nil {
		return toolChain{}, fmt.Errorf("create tool: %w", err)
	}
	return a.chainFor(cfg.policy, cfg.ToolName, cfg.ToolConfig, t)
}

// RunToolOnFiles processes each file through a single-tool flow and
// aggregates results via the collector. Files are processed in parallel.
func (a *App) RunToolOnFiles(ctx context.Context, cfg ToolRunConfig) error {
	ctx = observeEmptyReads(ctx)
	var proj *project.KapiProject
	if cfg.Project != "" {
		var perr error
		proj, perr = project.LoadWithOptions(cfg.Project, project.LoadOptions{SkipRequiresCheck: true})
		if perr != nil {
			return fmt.Errorf("load project %s: %w", cfg.Project, perr)
		}
	}

	if cfg.TargetFile != "" {
		if len(cfg.Files) == 1 {
			var err error
			if cfg, err = a.filePolicy(cfg, proj, cfg.Files[0]); err != nil {
				return err
			}
		}
		return a.runToolOnPair(ctx, cfg)
	}
	// A tool run on a single .kpz transforms the workspace IN PLACE; output
	// files come later from `kapi merge`.
	if kpzWorkspaceInput(cfg.Files) {
		if cfg.OutputTemplate != "" {
			return errKpzTransformOutput
		}
		if err := a.checkPackagePolicy(cfg, proj); err != nil {
			return err
		}
		var err error
		if cfg, err = a.filePolicy(cfg, proj, cfg.Files[0]); err != nil {
			return err
		}
		// A package run under a policy reports the placeholder findings it
		// meets after the line the transform prints, as a run over a file
		// reports them, "No findings." included.
		var found *flowFindings
		if a.checksRedactionTokens(cfg.ToolName, map[string]ToolRunConfig{cfg.Files[0]: cfg}) {
			found = &flowFindings{}
		}
		if err := a.transformKpzInPlace(ctx, cfg.Files[0], cfg.ToolName, func() ([]tool.Tool, func(), error) {
			c, cerr := a.newToolChain(cfg)
			if cerr != nil {
				return nil, nil, cerr
			}
			chain := c.tools(c.main)
			if found != nil {
				last := len(chain) - 1
				chain[last] = flow.NewTappingTool(chain[last], &flowFindingsTap{shared: found, file: DisplayName(cfg.Files[0])})
			}
			return chain, nil, nil
		}, cfg.TargetLang, a.toolDefaultLocale(cfg.ToolName), a.toolIsMonolingual(cfg.ToolName), cfg.Pack); err != nil {
			return err
		}
		if found == nil {
			return nil
		}
		return printToolResult(cfg, *found.report())
	}
	if IsKpzPath(cfg.OutputTemplate) {
		return errKpzCreateWithExtract
	}

	files, err := resolveFiles(cfg.Files)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("no files to process")
	}
	// Each file is read under the policy that governs it. A policy a run of
	// one tool cannot apply refuses the run before any file is read.
	runCfgs := make(map[string]ToolRunConfig, len(files))
	for _, file := range files {
		fileCfg, perr := a.filePolicy(cfg, proj, file)
		if perr != nil {
			return perr
		}
		runCfgs[file] = fileCfg
	}

	// In a project the recipe's defaults.encoding is the charset the run reads
	// and writes in unless --encoding named one. The exec verb resolves no
	// ProjectContext, so the recipe is read here for that one default.
	if proj != nil {
		defer a.scopeEncoding()()
		a.ResolveEncoding(proj.Defaults.Encoding)
	}

	concurrency := cfg.Concurrency
	if concurrency <= 0 {
		concurrency = runtime.NumCPU()
	}

	var collector flow.Collector
	switch {
	case cfg.NewCollector != nil:
		collector = cfg.NewCollector()
	case a.checksRedactionTokens(cfg.ToolName, runCfgs):
		// The tool records a failing finding on each block whose program
		// output changes a redaction placeholder, so the run reports them.
		collector = &findingsCollector{}
	}

	var commonDir string
	if cfg.OutputTemplate != "" {
		commonDir = commonDirPrefix(files)
	}

	// Auto-enable the progress bar on a TTY (unless JSON output or --quiet):
	// translating even one file routinely runs for seconds, which is exactly
	// what the progress convention covers. It stays on stderr, so a redirected
	// stdout is unaffected.
	showProgress := cfg.Progress
	if !showProgress && !cfg.JSONOutput && !a.Quiet && len(files) > 0 && isatty.IsTerminal(os.Stderr.Fd()) {
		showProgress = true
	}

	var bar progressBar
	var progress progressGroup
	var active atomic.Int64
	if showProgress {
		progress, bar = newProgress(len(files), &active)
	}

	// Batch trace mode: when --trace is set without a {name} placeholder
	// and the run covers >1 files, capture per-file lane + timing into a
	// single BatchFlowTrace and write it once at the end. The pseudobench
	// concurrency view consumes this exact shape; without it that chart
	// renders empty even though kapi processed everything in parallel.
	// Per-file trace mode (with {name}) keeps its existing behaviour:
	// the placeholder signals the user wants individual flow traces.
	batchTrace := cfg.TracePath != "" && !strings.Contains(cfg.TracePath, "{name}") && len(files) > 1
	var batchStart time.Time
	var lanes chan int
	var traceMu sync.Mutex
	var traceInfos []*batchTraceInfo
	if batchTrace {
		batchStart = time.Now()
		lanes = make(chan int, concurrency)
		for i := range concurrency {
			lanes <- i
		}
	}

	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(concurrency) // Go blocks until a slot frees

	// Global byte admission: SetLimit caps the number of concurrent files,
	// but the memory envelope is concurrency × per-file peak. The shared
	// Admission additionally caps total in-flight bytes, so a batch of huge
	// files serializes while small files still run wide. A file larger than
	// the whole budget acquires the full budget and runs alone (its
	// per-document safeio budget still bounds the read).
	admission := newFanoutAdmission()

	// refused are the files whose target holds another language. One of them
	// does not stop the others.
	var refusedMu sync.Mutex
	var refused []error

	for _, file := range files {
		g.Go(func() error {
			releaseAdmission, admErr := admission.Acquire(ctx, safeio.FileWeight(file))
			if admErr != nil {
				return admErr
			}
			defer releaseAdmission()

			active.Add(1)

			var info *batchTraceInfo
			if batchTrace {
				lane := <-lanes
				info = &batchTraceInfo{
					file:    filepath.Base(file),
					startUs: time.Since(batchStart).Microseconds(),
					lane:    lane,
				}
				defer func() {
					info.endUs = time.Since(batchStart).Microseconds()
					traceMu.Lock()
					traceInfos = append(traceInfos, info)
					traceMu.Unlock()
					lanes <- lane
				}()
			}

			// Suppress per-file trace writes in batch mode. The path has no
			// {name} placeholder so every file would clobber the same target.
			runCfg := runCfgs[file]
			if batchTrace {
				runCfg.TracePath = ""
			}
			err := a.processOneFile(ctx, runCfg, file, collector, commonDir, progress, info)
			active.Add(-1)
			if bar != nil {
				bar.Increment()
			}
			if isLeftOut(err) {
				refusedMu.Lock()
				refused = append(refused, err)
				refusedMu.Unlock()
				return nil
			}
			return err
		})
	}

	if err := g.Wait(); err != nil {
		if progress != nil {
			progress.Wait()
		}
		return err
	}

	if progress != nil {
		progress.Wait()
	}

	if batchTrace {
		bt := &flow.BatchFlowTrace{
			Name:        cfg.ToolName,
			Concurrency: concurrency,
			DurationUs:  time.Since(batchStart).Microseconds(),
		}
		for _, info := range traceInfos {
			bt.FileTraces = append(bt.FileTraces, flow.FileFlowTrace{
				File:       info.file,
				Format:     info.format,
				StartUs:    info.startUs,
				EndUs:      info.endUs,
				Lane:       info.lane,
				DurationUs: info.endUs - info.startUs,
			})
		}
		traceJSON, err := json.MarshalIndent(bt, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal batch trace: %w", err)
		}
		if err := writeTraceFile(cfg.TracePath, traceJSON); err != nil {
			return err
		}
	}

	if collector != nil {
		result, err := collector.Result()
		if err != nil {
			return fmt.Errorf("collector result: %w", err)
		}
		if err := printToolResult(cfg, result.Data); err != nil {
			return errors.Join(err, leftOutFiles(refused))
		}
	}
	return leftOutFiles(refused)
}

// batchTraceInfo holds per-file timing for the batch-trace assembler in
// RunToolOnFiles. Lane is allocated before processOneFile runs; format is
// filled in once the reader resolves it.
type batchTraceInfo struct {
	file    string
	format  string
	startUs int64
	endUs   int64
	lane    int
}

// resolveOutputPath computes a run's destination path and whether it produces a
// file at all, from the output template / in-place / default-layout settings.
// For the default project layout it also ensures the parent directory exists.
func (a *App) resolveRunOutputPath(cfg ToolRunConfig, filePath, commonDir string) (outputPath string, producesOutput bool, err error) {
	producesOutput = cfg.OutputTemplate != "" || cfg.InPlace || cfg.DefaultLayout
	switch {
	case !producesOutput:
		// Tool produces no output file (e.g. an analysis tool).
	case cfg.InPlace:
		outputPath = filePath
	case cfg.OutputTemplate != "":
		if outputPath, err = expandOutputPath(cfg.OutputTemplate, filePath, commonDir, cfg.TargetLang); err != nil {
			return "", false, err
		}
	case cfg.TargetLang == "":
		// The default layout places a target-language file by swapping the
		// source locale in the input path for the target's. A run that names
		// no target language rewrites the input's own content (search-replace
		// over the source, redact), so the input is the file it updates.
		outputPath = filePath
	default: // cfg.DefaultLayout
		// Project mode: a matched content-item target (the one core resolver)
		// wins over the locale-swap heuristic, so tool runs honour the recipe's
		// declared layout too. Outside a project this is a no-op and the ad-hoc
		// locale-swap default applies.
		p, ok, perr := a.projectItemTargetPath(filePath, cfg.TargetLang)
		switch {
		case perr != nil:
			return "", false, perr
		case ok:
			outputPath = p
		default:
			outputPath = localeOutputPath(filePath, a.SourceLocale(), cfg.TargetLang)
		}
		// The file home creates the directory when the document commits,
		// through the project root, so none is made here by path.
	}
	return outputPath, producesOutput, nil
}

func (a *App) processOneFile(ctx context.Context, cfg ToolRunConfig, filePath string, collector flow.Collector, commonDir string, progress progressGroup, batchInfo *batchTraceInfo) error {
	// Container binding (AD-026 §6): a ZIP/TAR/TAR.GZ is a namespace of inner
	// documents, not a single document. Handle it before single-document format
	// detection (which can't classify e.g. ".tar.gz"). When the run produces
	// output, localize each entry as its own file run (real reader/writer +
	// skeleton round-trip, so a DOCX/EPUB *inside* the archive round-trips
	// faithfully) and repack. Analysis-only runs (no output) fall through to the
	// read-only archive reader, which surfaces each entry's content.
	if container.IsContainerPath(filePath) {
		outputPath, producesOutput, err := a.resolveRunOutputPath(cfg, filePath, commonDir)
		if err != nil {
			return err
		}
		if producesOutput {
			return a.runContainer(ctx, cfg, filePath, outputPath, progress)
		}
	}

	// Resolve format: mapping > global -f flag > detection. Detection is
	// the project's when a recipe is in scope (its sources, engine and
	// per-format pins), and the registry's otherwise; the two rank the
	// engines the same way, so the file reads with the same format from
	// every entry point.
	fmtName := matchFormatMapping(filePath, cfg.FormatMappings)
	if fmtName == "" {
		fmtName = a.FormatFlag
	}
	if fmtName == "" && a.ProjectContext != nil {
		fmtName = a.ProjectContext.DetectFormat(a.FormatReg, filePath)
	}
	if fmtName == "" {
		// Content-aware: an extension claimed by several formats (.xliff 1.x/2.x,
		// .xml, …) is disambiguated by the file head, not extension alone.
		detected, err := a.FormatReg.Detect(filePath, registry.DetectOptions{})
		if err != nil {
			if !cfg.FailOnUnknown {
				if !cfg.NoWarn {
					warnf(progress, "Warning: skipping %q: %v\n", filePath, err)
				}
				return nil
			}
			return fmt.Errorf("unable to detect format for %q: %w", filePath, err)
		}
		fmtName = string(detected)
	}

	registryName, mergedConfig, err := a.resolveFormatRef(fmtName)
	if err != nil {
		return err
	}

	if batchInfo != nil {
		batchInfo.format = registryName
	}

	reader, err := a.FormatReg.NewReader(registry.FormatID(registryName))
	if err != nil {
		if !cfg.FailOnUnknown {
			if !cfg.NoWarn {
				warnf(progress, "Warning: skipping %q: %v\n", filePath, err)
			}
			return nil
		}
		return fmt.Errorf("no reader for format %q: %w", fmtName, err)
	}

	if err := applyFormatConfig(reader, mergedConfig); err != nil {
		return fmt.Errorf("apply format config: %w", err)
	}

	// Resolve the output path once, before creating the writer, so the
	// writer-format probe and the final write agree on the destination.
	outputPath, producesOutput, oerr := a.resolveRunOutputPath(cfg, filePath, commonDir)
	if oerr != nil {
		return oerr
	}

	// Create writer early so we can wire skeleton store before reading.
	// Writer format defaults to the reader's format (same-in / same-out
	// round-trip) but a different output extension selects a different
	// writer. That's how "convert .json → .kbf.json → .mo" works without a
	// dedicated --writer flag. The output path's extension IS the user's
	// intent declaration.
	var writer format.DataFormatWriter
	if producesOutput {
		writerFormatName := registryName
		// The writer comes from the reader's engine (WriterFormatFor), so a
		// format named with -f pins the reader and the writer to one engine.
		if !cfg.InPlace {
			writerFormatName = string(a.FormatReg.WriterFormatFor(registry.FormatID(registryName), filePath, outputPath))
		}
		var err error
		writer, err = a.FormatReg.NewWriter(registry.FormatID(writerFormatName))
		if err != nil {
			if !cfg.FailOnUnknown {
				if !cfg.NoWarn {
					warnf(progress, "Warning: skipping %q: %v\n", filePath, err)
				}
				return nil
			}
			return fmt.Errorf("no writer for format %q: %w", writerFormatName, err)
		}
		// Apply the shared output options from the preset config, if any.
		if err := applyWriterOutputConfig(writer, mergedConfig); err != nil {
			return fmt.Errorf("apply writer output config: %w", err)
		}
	}

	// The destination as the run found it, before anything is read: the
	// document commits only while the destination still holds this.
	var out *toolOutput
	var document flow.Document
	if producesOutput && writer != nil {
		document = flow.Document{
			Flow: cfg.ToolName, InputPath: filePath, OutputPath: outputPath,
			TargetLocale: model.LocaleID(cfg.TargetLang), Format: registryName, OutputFormat: writer.Name(),
		}
		out, err = a.openToolOutput(ctx, cfg, document)
		if err != nil {
			return err
		}
		defer out.abort()
	}

	// A file of the project is read through its root; a file a person named
	// outside it is read as named (rootpath.ReadFile).
	var projectRoot string
	if cfg.Project != "" {
		projectRoot = filepath.Dir(cfg.Project)
	}
	content, err := rootpath.ReadFile(projectRoot, filePath)
	if err != nil {
		return fmt.Errorf("read %s: %w", filePath, err)
	}
	emptyReadsFrom(ctx).read(filePath, content)

	// Prefer passing the file path over loading content bytes when the writer
	// supports it. This avoids duplicating the file in memory for gRPC transfer.
	// As with the skeleton store below, only hand the source to the writer for a
	// same-format round trip. For a cross-format conversion the source bytes
	// are in the reader's format and would be echoed/re-parsed by a foreign
	// writer, so the writer reconstructs from the content model instead.
	//
	// layout says that the writer writes over the layout of the input, from the
	// source it gets here or from the skeleton below.
	layout := false
	if producesOutput && writer != nil && reader.Name() == writer.Name() {
		if sps, ok := writer.(format.SourcePathSetter); ok && filepath.IsAbs(filePath) {
			sps.SetSourcePath(filePath)
			layout = true
		} else if ocs, ok := writer.(format.OriginalContentSetter); ok {
			ocs.SetOriginalContent(content)
			layout = true
		}
		// Asked before a tool runs, so a refusal costs nothing.
		if document.Edits() {
			if err := format.CheckEdit(writer); err != nil {
				reader.Close()
				return fmt.Errorf("edit %s: %w", filePath, err)
			}
		}
	}

	// Wire skeleton store ONLY for a same-format round trip. The skeleton holds
	// opaque, format-specific bytes; handing a reader's skeleton to a
	// different-format writer (a cross-format conversion like DocLang → .md)
	// would make the writer emit foreign markup, or fail outright. For a
	// conversion we leave it unwired so the writer reconstructs from the content
	// model + structural layer (role-driven semantic export). The same-format
	// gate lives in format.NewWiredSkeleton, shared with
	// core/flow.FileRunner.RunFileWithReaderWriter.

	// A store that cannot be created fails the file. `--fail-on-unknown` governs
	// *unreadable* input, not a fault in our own scaffolding: a skeleton we
	// promised and cannot deliver would silently reconstruct the document from
	// the content model, so it is never skipped or warned past.
	if writer != nil {
		store, skelErr := format.NewWiredSkeleton(reader, writer)
		if skelErr != nil {
			reader.Close()
			return fmt.Errorf("cannot process %s: %w", filePath, skelErr)
		}
		if store != nil {
			defer store.Close()
			layout = true
		}
	}
	var kept *flow.LeftOut
	if layout {
		kept = &flow.LeftOut{}
	}

	doc := &model.RawDocument{
		URI:             filePath,
		SourceLocale:    model.LocaleID(a.SourceLocale()),
		TargetLocale:    model.LocaleID(cfg.TargetLang),
		TargetElsewhere: a.targetElsewhere(filePath, model.LocaleID(cfg.TargetLang)),
		Encoding:        a.InputEncoding(),
		Reader:          io.NopCloser(bytes.NewReader(content)),
	}

	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		if !cfg.FailOnUnknown {
			if !cfg.NoWarn {
				warnf(progress, "Warning: skipping %q: %v\n", filePath, err)
			}
			return nil
		}
		return fmt.Errorf("open %s: %w", filePath, err)
	}

	var parts []*model.Part
	for result := range reader.Read(ctx) {
		if result.Error != nil {
			reader.Close()
			if !cfg.FailOnUnknown {
				if !cfg.NoWarn {
					warnf(progress, "Warning: skipping %q: %v\n", filePath, result.Error)
				}
				return nil
			}
			return fmt.Errorf("read %s: %w", filePath, result.Error)
		}
		parts = append(parts, result.Part)
	}
	reader.Close()
	out.enter(parts)

	chain, err := a.newToolChain(cfg)
	if err != nil {
		return err
	}
	t := chain.main

	// Wrap with ParallelBlockTool if requested.
	if cfg.ParallelBlocks > 1 {
		t = tool.NewParallelBlockTool(t, cfg.ParallelBlocks)
	}

	// If the collector supports streaming, set document context and wrap the
	// tool with TappingTool so word counts (etc.) accumulate inline as parts
	// flow through, without buffering the entire stream for post-hoc counting.
	var streamingCollector flow.StreamingCollector
	if collector != nil {
		if sc, ok := collector.(flow.StreamingCollector); ok {
			streamingCollector = sc
			// Set document context before processing.
			item := &flow.Item{
				Input:        doc,
				TargetLocale: model.LocaleID(cfg.TargetLang),
			}
			if err := sc.Collect(ctx, item, nil); err != nil {
				return fmt.Errorf("collector context for %s: %w", filePath, err)
			}
			t = flow.NewTappingTool(t, sc)
		}
	}

	// If --trace is set, wrap the tool with TracingTool.
	// The trace path supports {name} and {ext} placeholders for multi-file runs.
	var recorder *flow.TraceRecorder
	var traceNodes []flow.TraceNode
	resolvedTracePath := cfg.TracePath
	if resolvedTracePath != "" {
		ext := format.Ext(filePath)
		name := strings.TrimSuffix(filepath.Base(filePath), ext)
		extNoDot := strings.TrimPrefix(ext, ".")
		resolvedTracePath = strings.ReplaceAll(resolvedTracePath, "{name}", name)
		resolvedTracePath = strings.ReplaceAll(resolvedTracePath, "{ext}", extNoDot)
		recorder = flow.NewTraceRecorder()
		traceNodes = []flow.TraceNode{
			{ID: "reader", Type: flow.NodeReader, Name: fmtName, Label: fmtName + " reader"},
			{ID: "tool-0", Type: flow.NodeTool, Name: t.Name(), Label: t.Name()},
			{ID: "writer", Type: flow.NodeWriter, Name: fmtName, Label: fmtName + " writer"},
		}
		t = flow.NewTracingTool(t, "tool-0", recorder)
	}

	fb := flow.NewFlow(cfg.ToolName)
	for _, step := range chain.tools(t) {
		fb.AddTool(step)
	}
	f, err := fb.Build()
	if err != nil {
		return fmt.Errorf("build flow: %w", err)
	}

	executor := flow.NewExecutor()

	// Derive a cancellable context for the feeder so a tool error (which
	// cancels the executor's own internal context and stops the tools) can
	// also unblock the feeder if it's parked on an inCh send. Without this
	// the feeder goroutine would leak once more than a channel's worth of
	// parts (default 64) remain unsent. feedDone lets us join it.
	feedCtx, feedCancel := context.WithCancel(ctx)
	defer feedCancel()

	inCh, outCh, wait := executor.ExecuteWithChannels(kept.Context(ctx), f)

	feedDone := make(chan struct{})
	go func() {
		defer close(feedDone)
		defer close(inCh)
		for _, p := range parts {
			if recorder != nil && p.Resource != nil {
				recorder.SnapshotPart(p, "reader", "initial")
				recorder.Record("exit", "reader", flow.PartKey(p), nil)
			}
			select {
			case inCh <- p:
			case <-feedCtx.Done():
				return
			}
		}
	}()

	var outputParts []*model.Part
	for p := range outCh {
		if recorder != nil && p.Resource != nil {
			key := flow.PartKey(p)
			recorder.Record("enter", "writer", key, nil)
			recorder.Record("exit", "writer", key, nil)
		}
		outputParts = append(outputParts, p)
	}
	// The writer also gets the parts a step left out. The collector does not.
	writtenParts := slices.Collect(kept.Restored(slices.Values(outputParts)))
	for _, p := range writtenParts {
		out.leave(p)
	}

	waitErr := wait()
	for _, line := range leftOutLines(chain.main) {
		warnf(progress, "warning: %s: %s\n", termtext.Path(filePath), line)
	}
	// The executor has finished draining; cancel and join the feeder so it
	// never leaks. On a tool error the tools stop early and the feeder may
	// still be parked on an inCh send for the parts past the channel buffer.
	feedCancel()
	<-feedDone

	if waitErr != nil {
		if cfg.AfterTool != nil {
			cfg.AfterTool()
		}
		return fmt.Errorf("tool execution on %s: %w", filePath, waitErr)
	}
	if err := kept.Err(); err != nil {
		return fmt.Errorf("tool execution on %s: %w", filePath, err)
	}

	if cfg.AfterTool != nil {
		cfg.AfterTool()
	}

	// Write trace JSON if --trace was set.
	if resolvedTracePath != "" && recorder != nil {
		inputPreview := string(content)
		if len(inputPreview) > 2000 {
			inputPreview = inputPreview[:2000] + "\n... (truncated)"
		}
		traceData := &flow.FlowTrace{
			Name:        cfg.ToolName,
			Description: fmt.Sprintf("%s on %s", cfg.ToolName, filepath.Base(filePath)),
			Nodes:       traceNodes,
			ChannelSize: 64,
			Events:      recorder.Events(),
			Parts:       recorder.Snapshots(),
			InputFile:   flow.TraceFile{Name: filepath.Base(filePath), Format: fmtName, Preview: inputPreview},
			OutputFile:  flow.TraceFile{Name: filepath.Base(filePath)},
			DurationUs:  recorder.DurationUs(),
		}
		traceJSON, err := json.MarshalIndent(traceData, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal trace: %w", err)
		}
		if err := writeTraceFile(resolvedTracePath, traceJSON); err != nil {
			return err
		}
	}

	// Feed the collector before the writer branch, and whether or not this run
	// writes a file: a check tool's findings are its result, and a tool that
	// also writes output (qa declares WritesOutput) must still be able to report
	// them. The old placement was after an early `return nil` in the writer
	// branch, so any run that produced a file reported nothing.
	// Skip if a streaming collector already observed the parts inline.
	if collector != nil && streamingCollector == nil {
		item := &flow.Item{
			Input:        doc,
			TargetLocale: model.LocaleID(cfg.TargetLang),
		}
		if err := collector.Collect(ctx, item, outputParts); err != nil {
			return fmt.Errorf("collect %s: %w", filePath, err)
		}
	}

	if producesOutput && writer != nil {
		locale := model.LocaleID(cfg.TargetLang)
		format.WriteInLanguage(writer, locale, out.spelled)
		writer.SetEncoding(a.InputEncoding())

		// The writer renders into a file staged beside the destination, which
		// commits through the file home a change set commits through.
		err := out.write(ctx, outputPath, func(dst io.Writer) error {
			bw := bufio.NewWriterSize(dst, 64*1024)
			if err := writer.SetOutputWriter(bw); err != nil {
				return fmt.Errorf("set output %s: %w", outputPath, err)
			}
			ch := make(chan *model.Part, len(writtenParts))
			for _, p := range writtenParts {
				ch <- p
			}
			close(ch)
			if err := writer.Write(ctx, ch); err != nil {
				return fmt.Errorf("write output %s: %w", outputPath, err)
			}
			if err := writer.Close(); err != nil {
				return fmt.Errorf("close writer %s: %w", outputPath, err)
			}
			return bw.Flush()
		})
		if err != nil {
			return err
		}
		for _, line := range keptTextLines(kept.Texts()) {
			warnf(progress, "warning: %s: %s\n", termtext.Path(filePath), line)
		}

		// Print the destination only when stderr is an interactive terminal:
		// a TTY-only nicety, silent when piped or scripted (matching the flow
		// path's progress gating). The result file is the artifact; this line
		// is a diagnostic. --quiet and the progress bar suppress it too.
		if !a.Quiet && progress == nil && isatty.IsTerminal(os.Stderr.Fd()) {
			fmt.Fprintf(os.Stderr, "%s → %s\n", termtext.Path(filePath), termtext.Path(outputPath))
		}
		return nil
	}

	return nil
}

// resolveFiles turns explicit `-i` patterns into a concrete file list. It is
// the strict spelling of the shared expander in inputs.go: same glob (`**`
// recursive) and directory semantics everywhere, but an argument that matches
// nothing is an error rather than a skip. A flow told to process a file it
// cannot find must not silently process zero files.
func resolveFiles(patterns []string) ([]string, error) {
	var firstMiss error
	files, err := expandArgs(patterns, InputOptions{
		OnSkip: func(path string, serr error) {
			if firstMiss == nil {
				firstMiss = fmt.Errorf("%s: %w", path, serr)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	if firstMiss != nil {
		return nil, firstMiss
	}
	return files, nil
}

// walkDirFiles recursively collects regular files under root, skipping
// hidden directories, junk files, and the files and directories that a
// .gitignore or .kapiignore ignores (walkIgnores). Order is lexicographic for
// determinism.
//
// The walk lists the tree through an os.Root opened on root, and a symbolic
// link whose file lies outside root is left out (rootpath.Contain), so a
// file the walk returns is one beneath the directory it was asked to walk.
func walkDirFiles(root string) ([]string, error) {
	var files []string
	rules := newWalkIgnores(root)
	absRoot, aerr := filepath.Abs(root)
	if aerr != nil {
		return nil, fmt.Errorf("walk %q: %w", root, aerr)
	}
	r, oerr := os.OpenRoot(root)
	if oerr != nil {
		return nil, fmt.Errorf("walk %q: %w", root, oerr)
	}
	defer r.Close()
	err := fs.WalkDir(r.FS(), ".", func(slashRel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if slashRel == "." {
			return nil
		}
		name := d.Name()
		rel := filepath.FromSlash(slashRel)
		path := filepath.Join(root, rel)
		abs := filepath.Join(absRoot, rel)
		if d.Type()&fs.ModeSymlink != 0 {
			if _, cerr := rootpath.Contain(absRoot, abs); cerr != nil {
				return nil
			}
		}
		if d.IsDir() {
			// Skip hidden directories (e.g. .git) but never the root itself.
			if strings.HasPrefix(name, ".") || rules.ignored(abs, true) {
				return filepath.SkipDir
			}
			rules.load(abs)
			return nil
		}
		if isJunkFile(name) || rules.ignored(abs, false) {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %q: %w", root, err)
	}
	return files, nil
}

// writeTraceFile writes a flow trace to the file the --trace flag names,
// creating its directory.
func writeTraceFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create trace dir: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write trace: %w", err)
	}
	return nil
}

func isJunkFile(name string) bool {
	return strings.HasPrefix(name, "~$") || strings.HasPrefix(name, "._")
}

func commonDirPrefix(files []string) string {
	if len(files) == 0 {
		return ""
	}
	if len(files) == 1 {
		return filepath.Dir(files[0]) + string(filepath.Separator)
	}

	prefix := filepath.Dir(files[0])
	for _, f := range files[1:] {
		dir := filepath.Dir(f)
		prefix = commonPath(prefix, dir)
		if prefix == "" {
			return ""
		}
	}
	if prefix != "" && !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return prefix
}

func commonPath(a, b string) string {
	aParts := strings.Split(filepath.ToSlash(a), "/")
	bParts := strings.Split(filepath.ToSlash(b), "/")
	n := min(len(bParts), len(aParts))
	var common []string
	for i := range n {
		if aParts[i] != bParts[i] {
			break
		}
		common = append(common, aParts[i])
	}
	if len(common) == 0 {
		return ""
	}
	return filepath.FromSlash(strings.Join(common, "/"))
}

// expandOutputPath expands an explicit -o template for one tool-run input
// file. The file home creates the parent directory at commit. Token expansion and directory-mirror
// handling are delegated to the shared ad-hoc resolver (expandAdhocOutputTemplate)
// so the -o vocabulary matches flow runs and project content-item targets. A
// directory target mirrors the file relative to commonDir.
func expandOutputPath(tmpl, filePath, commonDir, lang string) (string, error) {
	return expandAdhocOutputTemplate(tmpl, filePath, commonDir, lang)
}

// localeOutputPath computes the default output path for an input file when no
// -o template or --output-dir was given. The aim is to land translated files
// where the project's own localization layout expects them:
//
//   - If the source locale appears in the input path, as a directory segment
//     (locales/en/app.json) or a filename token (app.en.json, app_en.arb,
//     en.json), it is swapped for the target locale, writing beside the
//     source. A directory match is preferred over a filename match.
//   - Otherwise the file is placed under a {lang}/ directory beside the input
//     (messages.json → fr/messages.json).
//
// The source locale matches case-insensitively against a whole path segment or
// filename token, by either its full tag or its primary subtag (so en-US dirs
// match a source of "en", and vice versa). It performs no filesystem access;
// callers create the parent directory.
func localeOutputPath(filePath, sourceLang, targetLang string) string {
	if swapped, ok := swapLocaleSegment(filePath, sourceLang, targetLang); ok {
		return swapped
	}
	base := filepath.Base(filePath)
	if swapped, ok := swapLocaleToken(base, sourceLang, targetLang); ok {
		return filepath.Join(filepath.Dir(filePath), swapped)
	}
	return filepath.Join(filepath.Dir(filePath), targetLang, base)
}

// localeSubtags returns the lower-cased forms a locale tag may be matched by:
// its full tag and, when region-qualified, its primary language subtag.
func localeSubtags(lang string) []string {
	lang = strings.TrimSpace(lang)
	if lang == "" {
		return nil
	}
	full := strings.ToLower(lang)
	out := []string{full}
	if i := strings.IndexAny(lang, "-_"); i > 0 {
		if primary := strings.ToLower(lang[:i]); primary != full {
			out = append(out, primary)
		}
	}
	return out
}

// localeMatches reports whether candidate is the source locale, compared as a
// whole token (case-insensitive) against the source's full tag or primary
// subtag.
func localeMatches(candidate, sourceLang string) bool {
	c := strings.ToLower(candidate)
	return slices.Contains(localeSubtags(sourceLang), c)
}

// swapLocaleSegment replaces the deepest directory segment that matches the
// source locale with the target locale. The filename is left untouched.
func swapLocaleSegment(filePath, sourceLang, targetLang string) (string, bool) {
	dir := filepath.Dir(filePath)
	if dir == "." || dir == string(filepath.Separator) {
		return "", false
	}
	parts := strings.Split(filepath.ToSlash(dir), "/")
	idx := -1
	for i, p := range parts {
		if localeMatches(p, sourceLang) {
			idx = i // prefer the deepest match (closest to the file)
		}
	}
	if idx < 0 {
		return "", false
	}
	parts[idx] = targetLang
	newDir := filepath.FromSlash(strings.Join(parts, "/"))
	return filepath.Join(newDir, filepath.Base(filePath)), true
}

// swapLocaleToken replaces a locale token within a filename (split on '.', '_',
// or '-') with the target locale, preserving the extension and separators.
// "app.en.json" → "app.fr.json", "en.json" → "fr.json", "app_en.arb" →
// "app_fr.arb".
func swapLocaleToken(base, sourceLang, targetLang string) (string, bool) {
	ext := format.Ext(base)
	name := strings.TrimSuffix(base, ext)
	if name == "" {
		return "", false
	}

	type token struct {
		text string
		sep  byte // trailing separator, 0 for the final token
	}
	var toks []token
	start := 0
	for i := range len(name) {
		if c := name[i]; c == '.' || c == '_' || c == '-' {
			toks = append(toks, token{name[start:i], c})
			start = i + 1
		}
	}
	toks = append(toks, token{name[start:], 0})

	idx := -1
	for i, t := range toks {
		if localeMatches(t.text, sourceLang) {
			idx = i // prefer the last matching token (e.g. app.en → en)
		}
	}
	if idx < 0 {
		return "", false
	}
	toks[idx].text = targetLang

	var b strings.Builder
	for _, t := range toks {
		b.WriteString(t.text)
		if t.sep != 0 {
			b.WriteByte(t.sep)
		}
	}
	return b.String() + ext, true
}

func warnf(progress progressGroup, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if progress != nil {
		fmt.Fprint(progress, msg)
	} else {
		fmt.Fprint(os.Stderr, msg)
	}
}
