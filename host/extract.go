package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"encoding/json"

	"github.com/google/uuid"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/xliff2"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/core/version"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/kpz"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/kmb"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/ktb"
)

// ExtractCmdOptions lets callers (like the bowrain binary) inject extra
// hooks into the extract command. None are required today.
type ExtractCmdOptions struct{}

// resolveRedaction determines the effective redaction spec for the file at
// relPath in an extract run, combining the policy the recipe declares for it
// (RedactionFor) with the --redact / --redact-rules flags. Returns nil when
// redaction is off for the file.
func resolveRedaction(cmd Command, ctx *project.ProjectContext, rootDir, relPath string) (*project.RedactionSpec, error) {
	redactFlag, _ := cmd.Flags().GetBool("redact")
	redactRules, _ := cmd.Flags().GetString("redact-rules")

	base := RedactionFor(ctx.Project, relPath)
	enabled := redactFlag || redactRules != "" || base != nil
	if !enabled {
		return nil, nil
	}

	eff := project.RedactionSpec{}
	if base != nil {
		eff = *base
	}
	eff.Enabled = true
	if redactRules != "" {
		eff.Rules = redactRules
	}
	if len(eff.Detectors) == 0 {
		eff.Detectors = []string{"rules"}
	}
	if eff.Rules == "" {
		return nil, fmt.Errorf("extract: redaction is enabled for %s but no rules file is set. Set rules: on the redaction policy that covers it in kapi.yaml (defaults.redaction, or its collection's or item's redaction:) or pass --redact-rules", relPath)
	}
	if !filepath.IsAbs(eff.Rules) {
		eff.Rules = filepath.Join(rootDir, eff.Rules)
	}
	return &eff, nil
}

// redactionInForce returns a hash of the redaction policy a source is extracted
// under and of the rules file it names, or "" when spec is nil. An earlier
// extract is used again only when this is unchanged for its source, so a new rule
// reaches every file it governs.
func redactionInForce(rootDir string, spec *project.RedactionSpec) (string, error) {
	if spec == nil {
		return "", nil
	}
	rules, err := rootpath.ReadFile(rootDir, spec.Rules)
	if err != nil {
		return "", fmt.Errorf("redaction: read rules %s: %w", spec.Rules, err)
	}
	policy, err := json.Marshal(struct {
		Spec  *project.RedactionSpec
		Rules string
	}{spec, project.HashBytes(rules)})
	if err != nil {
		return "", err
	}
	return project.HashBytes(policy), nil
}

// Supported extract output formats (AD-017). PO is tracked as a
// follow-up and will land behind the same flag surface.
const (
	ExtractFormatXLIFF2 = project.ExtractionFormatXLIFF2
	extractFormatPO     = project.ExtractionFormatPO
	// ExtractFormatKPZ selects the bilingual interchange .kpz output
	// (kind=kapi-interchange), neokapi's lossless interchange format for a
	// translator or reviewer (AD-025 §7).
	ExtractFormatKPZ = "kpz"
)

func (a *App) RunExtract(cmd Command) error {
	projectPath, err := RequireProjectPath(cmd)
	if err != nil {
		return err
	}
	proj, err := a.LoadProjectInteractive(cmd.Context(), projectPath, LoadProjectInteractiveOptions{
		AssumeYes: a.AssumeYes,
	})
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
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
	// pctx is a *project.ProjectContext (not context.Context); renamed to avoid
	// shadowing the cancellation context (cmd.Context()) used later in this function.
	pctx := project.NewProjectContext(proj, projectPath)

	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return fmt.Errorf("resolve project layout: %w", err)
	}
	if err := project.EnsureLayout(layout); err != nil {
		return err
	}

	format, _ := cmd.Flags().GetString("format")
	switch format {
	case ExtractFormatXLIFF2, extractFormatPO:
		// ok
	default:
		return fmt.Errorf("extract: unknown --format %q (supported: %s, %s)", format, ExtractFormatXLIFF2, extractFormatPO)
	}
	xliffVersion, _ := cmd.Flags().GetString("xliff-version")
	if xliffVersion != "" && !xliff2.IsSupportedVersion(xliffVersion) {
		return fmt.Errorf("extract: unsupported --xliff-version %q (expected %v)", xliffVersion, xliff2.SupportedXLIFFVersions)
	}

	noMemory := BoolFlag(cmd, "no-memory")
	only, _ := cmd.Flags().GetString("only")
	pattern, _ := cmd.Flags().GetString("pattern")

	targets, err := resolveTargetLocales(cmd, pctx)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("extract: no target locales. Set defaults.target_languages in %s or pass --target-lang", projectPath)
	}

	files, err := pctx.ResolveContent(a.FormatReg)
	if err != nil {
		return fmt.Errorf("extract: resolve content: %w", err)
	}
	files = filterFiles(withValues(files), only, pattern, layout.Root)
	if len(files) == 0 {
		return errors.New("extract: no source files matched. Check content patterns / --only / --pattern")
	}
	if err := refuseSharedOutputs(files); err != nil {
		return err
	}

	outDir, _ := cmd.Flags().GetString("out-dir")
	if outDir == "" {
		outDir = "out"
	}
	absOut := outDir
	if !filepath.IsAbs(absOut) {
		absOut = filepath.Join(layout.Root, absOut)
	}
	// The output goes through the project root unless the person named the
	// directory with --out-dir, which is theirs to choose. The default out/
	// is a directory the repository may hold, so a link there cannot move
	// the files out of the project.
	outRoot := layout.Root
	if cmd.Flags().Changed("out-dir") {
		outRoot = ""
		if err := makeNamedOutDir(absOut); err != nil {
			return fmt.Errorf("extract: create out dir: %w", err)
		}
	}

	batchID := uuid.NewString()
	batchDir, err := project.EnsureExtractionDir(layout, batchID)
	if err != nil {
		return err
	}

	// Each source is redacted under the policy that governs it, settled for
	// every source before any is read.
	redactionSpecs := make(map[string]*project.RedactionSpec, len(files))
	inForce := make(map[string]string, len(files))
	var redactionRules []string
	for _, src := range files {
		spec, err := resolveRedaction(cmd, pctx, layout.Root, filepath.ToSlash(src.Relative))
		if err != nil {
			return err
		}
		redactionSpecs[src.Relative] = spec
		if inForce[src.Relative], err = redactionInForce(layout.Root, spec); err != nil {
			return fmt.Errorf("extract: %w", err)
		}
		if spec != nil && !slices.Contains(redactionRules, spec.Rules) {
			redactionRules = append(redactionRules, spec.Rules)
		}
	}
	redactionVault := ""
	if len(redactionRules) > 0 {
		if err := layout.PrepareVault(); err != nil {
			return fmt.Errorf("extract: %w", err)
		}
		redactionVault = layout.RedactionSidecarPath(batchID)
	}

	var tm memory.ContentMemory
	if !noMemory {
		if db, derr := a.ProjectDB(cmd.Context(), layout.Root); derr != nil {
			fmt.Fprintf(os.Stderr, "Warning: extract: open project store: %v (continuing with no content memory)\n", derr)
		} else if mem := projector.MemoryView(db); mem != nil {
			tm = mem
		}
	}

	manifest := &project.ExtractionManifest{
		SchemaVersion: project.ExtractionSchemaVersion,
		Kind:          project.ExtractionManifestKind,
		BatchID:       batchID,
		Generator: project.ExtractionGenerator{
			ID:      "kapi",
			Version: version.Version,
		},
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
		SourceLocale: pctx.SourceLocale,
		Options: project.ExtractionOptions{
			Format:       format,
			XLIFFVersion: effectiveXLIFFVersion(xliffVersion),
			NoMemory:     noMemory,
			Only:         only,
			Pattern:      pattern,
			Segmentation: pctx.Project != nil && pctx.Project.Defaults.Segmentation.Source,
		},
	}

	manifest.InputsHash = project.ExtractionInputsHash(layout, manifest.Options)

	// Incremental: reuse a prior batch's result for any source whose bytes AND
	// inputs (recipe, redaction, options) are unchanged, so a re-extract only
	// re-parses what actually changed. --force re-extracts everything.
	force, _ := cmd.Flags().GetBool("force")
	prior := loadReusablePrior(layout, manifest.InputsHash, force)

	// The structured result (output.ExtractOutput): its FormatText renders the
	// historical human report byte-for-byte, so text mode is unchanged while
	// --json gets a documented document on stdout.
	res := output.ExtractOutput{
		BatchID: batchID,
		Format:  format,
		Targets: localeStrings(targets),
		Sources: len(files),
	}
	if redactionVault != "" {
		res.RedactionRules = strings.Join(redactionRules, ", ")
		res.RedactionVault = redactionVault
	}

	sink, progressReport := progressSink(cmd)
	emit := func(ev FlowRunEvent) {
		if sink != nil {
			ev.Flow = "extract"
			sink(ev)
		}
	}
	start := time.Now()
	totalPairs := len(targets) * len(files)
	pairIndex := 0

	failures := 0
	reused := 0

	prog := a.NewProgress(cmd, "extracting", totalPairs)
	defer prog.Done()

	// A reused file lacks the same texts as when it was written, so both ways
	// to a file name them.
	nameLeftOut := func(ef project.ExtractionFile, tgt model.LocaleID) {
		if len(ef.LeftOut) == 0 {
			return
		}
		res.LeftOut = append(res.LeftOut, output.ExtractLeftOut{
			File: filepath.ToSlash(ef.Source), TargetLocale: string(tgt), Texts: ef.LeftOut,
		})
		writeWithheldWarning(os.Stderr, ef.Source, tgt, ef.LeftOut)
	}

	for _, tgt := range targets {
		pair := project.ExtractionPair{TargetLocale: tgt}
		pairOutDir := absOut
		// The change service reads each source with its translation into tgt
		// joined, for the revisions every unit carries, from the files kapi
		// merge writes (Materialize).
		svc, err := a.ChangeService(cmd.Context(), ChangeServiceOptions{Project: projectPath, Origin: "extract", SourceLocale: pctx.SourceLocale, TargetLocale: tgt, Materialize: true})
		if err != nil {
			return fmt.Errorf("extract: %w", err)
		}

		for _, src := range files {
			outName := bilingualOutputName(src, pctx.SourceLocale, tgt, format)
			outPath := filepath.Join(pairOutDir, outName)

			emit(FlowRunEvent{
				Type: FlowEventProgress, Locale: string(tgt),
				FileIndex: pairIndex, FileCount: totalPairs, FilePath: src.Path,
			})
			prog.Step(string(tgt) + " · " + src.Relative)
			prog.Advance()
			pairIndex++

			sourceHash, err := project.HashFileIn(layout.Root, src.Path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "extract: hash %s: %s\n", termtext.Path(src.Path), termtext.Error(err))
				failures++
				continue
			}

			// Reuse a prior batch's output when the source bytes are unchanged
			// (inputs already matched) and the output is still the file that batch
			// wrote. Copies the content-addressed skeleton into this batch dir as a
			// byte copy, with no re-parse, so merge resolves it here.
			key := reuseKey{tgt: string(tgt), srcRel: src.Relative, sourceHash: sourceHash, redaction: inForce[src.Relative]}
			if pe, raw, ok := prior.reuse(layout, key, outPath); ok {
				held, err := reusedHolds(cmd.Context(), layout, pctx, src, redactionSpecs[src.Relative], pe.ef.Batch, format, raw)
				if err == nil && held {
					err = errors.New("it holds a value a redaction rule withholds, put there after kapi wrote it. Run kapi merge with the file, or kapi extract --force to write it again")
				}
				if err != nil {
					fmt.Fprintf(os.Stderr, "extract: %s → %s: %s: %s\n", termtext.Path(src.Relative), termtext.Path(string(tgt)), termtext.Path(outName), termtext.Error(err))
					failures++
					continue
				}
				if err := pe.copySkeleton(layout, batchDir); err == nil {
					if pair.Output == "" {
						rel, _ := filepath.Rel(layout.Root, outPath)
						pair.Output = rel
					}
					pair.Files = append(pair.Files, pe.ef)
					manifest.Totals.Add(pe.ef.Leverage)
					nameLeftOut(pe.ef, tgt)
					reused++
					emit(FlowRunEvent{
						Type: FlowEventFileDone, Locale: string(tgt),
						FilePath: src.Path, OutputPath: outPath,
					})
					continue
				}
				// Skeleton copy failed: fall through to a fresh extract.
			}

			revisions, err := interchangeRevisions(cmd.Context(), svc, filepath.ToSlash(src.Relative), tgt)
			if err != nil {
				fmt.Fprintf(os.Stderr, "extract: %s → %s: read the revisions its blocks carry: %s\n", termtext.Path(src.Relative), termtext.Path(string(tgt)), termtext.Error(err))
				failures++
				continue
			}
			ef, err := a.extractOne(cmd.Context(), extractTask{
				ctx:            pctx,
				layout:         layout,
				source:         src,
				sourceHash:     sourceHash,
				targetLocale:   tgt,
				outputPath:     outPath,
				outRoot:        outRoot,
				batchDir:       batchDir,
				batchID:        batchID,
				format:         format,
				xliffVersion:   xliffVersion,
				tm:             tm,
				redaction:      redactionSpecs[src.Relative],
				redactionVault: redactionVault,
				revisions:      revisions,
			})
			if err != nil {
				fmt.Fprintf(os.Stderr, "extract: %s → %s: %s\n", termtext.Path(src.Relative), termtext.Path(string(tgt)), termtext.Error(err))
				failures++
				continue
			}
			rel, _ := filepath.Rel(layout.Root, outPath)
			ef.Skeleton = project.SkeletonFilename(strings.TrimPrefix(sourceHash, "sha256:"))
			ef.Batch, ef.Redaction = batchID, inForce[src.Relative]
			if pair.Output == "" {
				pair.Output = rel
			}
			_ = rel
			pair.Files = append(pair.Files, ef)

			manifest.Totals.Add(ef.Leverage)
			nameLeftOut(ef, tgt)
			emit(FlowRunEvent{
				Type: FlowEventFileDone, Locale: string(tgt),
				FilePath: src.Path, OutputPath: outPath,
			})
		}

		manifest.Pairs = append(manifest.Pairs, pair)

		lev := sumLeverage(pair.Files)
		res.Pairs = append(res.Pairs, output.ExtractPairOutput{
			TargetLocale: string(tgt),
			Files:        len(pair.Files),
			Blocks:       sumBlocks(pair.Files),
			Leverage:     output.LeverageOutput{Exact: lev.Exact, Fuzzy: lev.Fuzzy, New: lev.New},
		})
	}

	prog.Done()

	if err := project.SaveExtractionManifest(layout, manifest); err != nil {
		return fmt.Errorf("extract: save manifest: %w", err)
	}

	total := manifest.Totals
	res.Manifest = filepath.Join(batchDir, project.ExtractionManifestFilename)
	res.Reused = reused
	res.Leverage = output.LeverageOutput{Exact: total.Exact, Fuzzy: total.Fuzzy, New: total.New}
	res.Failures = failures

	emit(FlowRunEvent{
		Type:       FlowEventComplete,
		DurationMs: time.Since(start).Milliseconds(), FilesProcessed: totalPairs - failures,
		Message: fmt.Sprintf("Extracted %d pair(s) in batch %s", totalPairs-failures, batchID),
	})

	// Final report: FormatText renders the historical human lines; --json
	// renders the ExtractOutput document.
	if err := output.Print(cmd, res); err != nil {
		return err
	}

	if failures > 0 {
		return fmt.Errorf("extract: %d source/target pair(s) failed. See errors above", failures)
	}
	// A truncated progress feed is reported after the result, so the deliverable
	// still lands and the consumer still learns its feed was incomplete.
	return progressReport()
}

type extractTask struct {
	ctx          *project.ProjectContext
	layout       project.Layout
	source       project.ResolvedFile
	sourceHash   string
	targetLocale model.LocaleID
	outputPath   string
	// outRoot is the project root the file is written through, or empty for
	// an --out-dir the person named.
	outRoot      string
	batchDir     string
	batchID      string
	format       string // xliff2 | po
	xliffVersion string
	tm           memory.ContentMemory

	// redaction, when non-nil, redacts source blocks before content memory pre-fill and
	// write; originals are persisted to redactionVault for merge.
	redaction      *project.RedactionSpec
	redactionVault string

	// revisions is, by block ID, what each unit is extracted against
	// (interchangeRevisions); every unit written carries its own.
	revisions map[string]unitRevision
}

// extractOne processes a single source file for a single target locale:
// reads blocks (capturing the source skeleton to the batch dir), applies
// content memory pre-fill, and writes an XLIFF 2.x file stamped with the batch id.
func (a *App) extractOne(ctx context.Context, task extractTask) (project.ExtractionFile, error) {
	reader, err := a.FormatReg.NewReader(registry.FormatID(task.source.Format))
	if err != nil {
		return project.ExtractionFile{}, fmt.Errorf("open source format %q: %w", task.source.Format, err)
	}
	// Apply the project's per-item format config (defaults.formats overlaid
	// by the item's format.config) so recipe options like
	// translate_front_matter actually reach the reader.
	if err := applyFormatConfig(reader, mergedFormatConfig(task.ctx.Project, task.source.Format, task.source.Item)); err != nil {
		return project.ExtractionFile{}, fmt.Errorf("apply format config for %s: %w", task.source.Relative, err)
	}

	// Persist the source skeleton for merge, only when the source reader
	// supports skeleton emission (most text formats do, including the keyed
	// catalog formats: JSON/YAML/.properties, Android XML, .resx, Apple
	// .strings/.stringsdict/.xcstrings, .arb, i18next, design tokens).
	// Formats without a skeleton emitter (e.g. binary gettext MO, PDF)
	// re-read the source at merge time; stale detection still works via the
	// source hash carried in the XLIFF file notes.
	skeletonHash := strings.TrimPrefix(task.sourceHash, "sha256:")
	skeletonPath := filepath.Join(task.batchDir, project.SkeletonFilename(skeletonHash))
	//
	// The reader gets a skeleton store whether or not this pair captures
	// one, because some readers number blocks differently with one (the
	// HTML reader numbers attribute blocks after their paragraph), and every
	// target language's units must carry the IDs the change service reads.
	var skelStore *format.SkeletonStore
	if emitter, ok := reader.(format.SkeletonStoreEmitter); ok {
		// Only capture if we don't already have one from an earlier pair
		// for the same source (batch may extract N target locales off
		// the same source file); a later pair's store keeps nothing.
		if !stateFileExists(skeletonPath) {
			skelStore, err = format.NewSkeletonStoreAt(skeletonPath)
			if err != nil {
				return project.ExtractionFile{}, fmt.Errorf("create skeleton store: %w", err)
			}
		} else {
			skelStore = format.NewDiscardSkeletonStore()
		}
		emitter.SetSkeletonStore(skelStore)
	}

	// The source is project content, read through the project root.
	sourceFile, err := rootpath.Open(task.ctx.ProjectDir, task.source.Path)
	if err != nil {
		return project.ExtractionFile{}, fmt.Errorf("open %s: %w", task.source.Path, err)
	}
	defer sourceFile.Close()

	doc := &model.RawDocument{
		URI:             task.source.Path,
		SourceLocale:    task.ctx.SourceLocale,
		TargetLocale:    task.targetLocale,
		TargetElsewhere: itemTargetElsewhere(task.ctx.Project, task.ctx.ProjectDir, task.source.Item, task.source.Relative, task.targetLocale),
		FormatID:        task.source.Format,
		Reader:          sourceFile,
		ReaderAt:        sourceFile,
	}
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		if skelStore != nil {
			_ = skelStore.Close()
		}
		return project.ExtractionFile{}, fmt.Errorf("reader.Open: %w", err)
	}
	defer reader.Close()

	// Collect blocks from the source; preserve layer so we can re-emit it.
	var sourceLayer *model.Layer
	var blocks []*model.Block
	for res := range reader.Read(ctx) {
		if res.Error != nil {
			if skelStore != nil {
				_ = skelStore.Close()
			}
			return project.ExtractionFile{}, fmt.Errorf("reader.Read: %w", res.Error)
		}
		switch res.Part.Type {
		case model.PartBlock:
			if block, ok := res.Part.Resource.(*model.Block); ok {
				blocks = append(blocks, block)
			}
		case model.PartLayerStart:
			if l, ok := res.Part.Resource.(*model.Layer); ok && sourceLayer == nil {
				sourceLayer = l
			}
		}
	}
	// The success path: Close is where the skeleton's deferred write error and
	// its buffered flush surface (the extract path never calls Flush/Bytes), so
	// checking it is what stops a TRUNCATED skeleton being recorded in the
	// manifest as if it were whole. A later `kapi merge` would otherwise splice
	// the short skeleton and write a truncated deliverable, reporting success.
	if skelStore != nil {
		if err := skelStore.Close(); err != nil {
			return project.ExtractionFile{}, fmt.Errorf("capture skeleton for %s: %w", task.source.Relative, err)
		}
	}

	// Each unit carries the revisions it is extracted against, so a merge of
	// the returned file knows what changed since without the manifest.
	for _, b := range blocks {
		stampUnitRevision(b, extractedRevision(b, task.ctx.SourceLocale, task.revisions))
	}

	// Redaction: replace sensitive source spans with protected placeholders
	// before content memory pre-fill and write, persisting the originals to the batch
	// vault sidecar. Running before content memory keeps the redacted text out of content memory
	// lookups (and thus out of pre-filled targets), so nothing sensitive
	// reaches the XLIFF.
	//
	// The translations the source file holds go out beside the texts, so they
	// are redacted with them. What the redaction does not reach is looked for in
	// each unit as it is written (extractCheck).
	var check *extractCheck
	places := make(map[*model.Block]int, len(blocks))
	if task.redaction != nil {
		for i, b := range blocks {
			places[b] = i + 1
		}
		source, err := rootpath.ReadFile(task.ctx.ProjectDir, task.source.Path)
		if err != nil {
			return project.ExtractionFile{}, err
		}
		doc := vaultDoc(task.source.Relative)
		cfg := redactToolConfig(task.redaction, task.layout.Root, task.redactionVault, task.ctx.SourceLocale)
		cfg.WholeBlock = true
		policy, err := applyRedaction(ctx, doc, blocks, cfg)
		if err != nil {
			return project.ExtractionFile{}, fmt.Errorf("redaction: %w", err)
		}
		if check, err = newExtractCheck(policy, task.redactionVault, doc, task.format, source); err != nil {
			return project.ExtractionFile{}, fmt.Errorf("redaction: %w", err)
		}
	}

	// Segmentation overlay: when the recipe opts in, run the SRX tool
	// over each block's source before content memory pre-fill. Block identity is
	// preserved (hash is over SourceText(), which concatenates segments),
	// so on/off toggles between extractions are safe.
	if task.ctx.Project != nil && task.ctx.Project.Defaults.Segmentation.Source {
		if err := applySegmentation(ctx, blocks, task.ctx.Project.Defaults.Segmentation); err != nil {
			return project.ExtractionFile{}, fmt.Errorf("segmentation: %w", err)
		}
	}

	// A message holding a plural or select has no place in an XLIFF or PO
	// unit, which would carry one of its branches as the whole message (see
	// interchange_structures.go): it is left out of the file and named.
	var held []string
	kept := make([]*model.Block, 0, len(blocks))
	for _, b := range blocks {
		if holdsStructure(b) {
			label := blockLabel(b)
			if check != nil {
				// A key can hold a value a rule withholds.
				label = fmt.Sprintf("text %d", places[b])
			}
			held = append(held, label)
			continue
		}
		kept = append(kept, b)
	}
	blocks = kept
	writeHeldWarning(os.Stderr, task.source.Relative, held)

	// content memory pre-fill: fill block.Targets[targetLocale] from an exact match
	// or a cosmetic edit. Leverage stats reflect one decision per block (counting the
	// first segment's pre-fill outcome for that block).
	outcomes := make(map[*model.Block]prefillOutcome, len(blocks))
	own := map[*model.Block][]model.Run{}
	for _, b := range blocks {
		if !b.Translatable {
			continue
		}
		if b.HasTarget(task.targetLocale) {
			own[b] = model.CloneRuns(b.TargetRuns(task.targetLocale))
		}
		outcomes[b] = applyMemoryPrefill(ctx, task.tm, b, task.ctx.SourceLocale, task.targetLocale)
	}

	// Write the bilingual output file in the requested format. Beneath the
	// output directory it is staged and renamed through an os.Root opened on
	// that directory: no directory is made, and no byte is written, through a
	// link that leads out of it, and an existing file is replaced, never cut
	// in place.
	write := func(out io.Writer, blocks []*model.Block) error {
		if task.format == extractFormatPO {
			if err := WritePOExtract(out, task.targetLocale, task.batchID, task.source.Relative, task.sourceHash, blocks); err != nil {
				return fmt.Errorf("po writer: %w", err)
			}
			return nil
		}
		writer := xliff2.NewWriter()
		if err := writer.SetOutputWriter(out); err != nil {
			return err
		}
		if task.xliffVersion != "" {
			if err := writer.SetVersion(task.xliffVersion); err != nil {
				return err
			}
		}
		writer.SetLocale(task.targetLocale)
		writer.SetFileNotes([]xliff2.FileNote{
			xliff2.BatchIDNote(task.batchID),
			xliff2.SourceFileNote(task.source.Relative),
			xliff2.SourceHashNote(task.sourceHash),
		})

		// Feed parts: emit a synthetic Layer (so writer picks up source lang +
		// target lang) then the blocks.
		parts := make(chan *model.Part, len(blocks)+1)
		parts <- &model.Part{Type: model.PartLayerStart, Resource: &model.Layer{
			ID:             "file-" + sanitizeFileID(task.source.Relative),
			Name:           sanitizeFileID(task.source.Relative),
			Format:         "xliff2",
			Locale:         task.ctx.SourceLocale,
			IsMultilingual: true,
			Properties: map[string]string{
				"target-language": string(task.targetLocale),
			},
		}}
		for _, b := range blocks {
			parts <- &model.Part{Type: model.PartBlock, Resource: b}
		}
		close(parts)

		if err := writer.Write(ctx, parts); err != nil {
			return fmt.Errorf("writer.Write: %w", err)
		}
		return writer.Close()
	}
	render := func(blocks []*model.Block) ([]byte, error) {
		var buf bytes.Buffer
		err := write(&buf, blocks)
		return buf.Bytes(), err
	}
	var leftOut []int
	if check != nil {
		kept, left, err := check.keep(ctx, blocks, render, func(b *model.Block) bool {
			if outcomes[b] == prefillNone {
				return false
			}
			b.RemoveEdition(model.Variant(task.targetLocale))
			if runs, ok := own[b]; ok {
				b.SetTargetRuns(task.targetLocale, runs)
			}
			b.SetTargetSegmentation(task.targetLocale, nil)
			delete(b.Properties, "kapi-tm-match")
			outcomes[b] = prefillNone
			return true
		})
		if err != nil {
			return project.ExtractionFile{}, err
		}
		blocks = kept
		for _, b := range left {
			leftOut = append(leftOut, places[b])
		}
	}
	if err := writeExtractOutput(ctx, task.outRoot, task.outputPath, func(out io.Writer) error {
		return write(out, blocks)
	}); err != nil {
		return project.ExtractionFile{}, err
	}

	segments := 0
	leverage := project.ExtractionLeverageStats{}
	for _, b := range blocks {
		segments += b.SourceSegmentCount()
		if !b.Translatable {
			continue
		}
		switch outcomes[b] {
		case prefillExact:
			leverage.Exact++
		case prefillCosmetic:
			leverage.Fuzzy++
		default:
			leverage.New++
		}
	}

	return project.ExtractionFile{
		Source:     task.source.Relative,
		SourceHash: task.sourceHash,
		Format:     task.format,
		Blocks:     len(blocks),
		Segments:   segments,
		Leverage:   leverage,
		LeftOut:    leftOut,
	}, nil
}

type prefillOutcome int

const (
	prefillNone prefillOutcome = iota
	prefillExact
	// prefillCosmetic is a block pre-filled from a cosmetic edit of an
	// approved source, or only some of whose segments were pre-filled. Its
	// writers flag it for review (PO's `#, fuzzy`), and the leverage tally
	// counts it under `fuzzy`.
	prefillCosmetic
)

// applyMemoryPrefill fills the block's target for the locale from the content
// memory, on the rule every automatic fill follows: an exact match, or a
// cosmetic edit of an approved source, written with the inline codes of the
// text it goes into (memory.ReuseOptions, memory.ReuseFor). A similar answer
// for different words is never pre-filled. The source segment spans are the
// unit of lookup, one lookup per span, and the pre-filled target is written as
// a run sequence plus a target segmentation overlay index-aligned to the
// source spans (so a segmented block round-trips per-segment targets).
func applyMemoryPrefill(ctx context.Context, tm memory.ContentMemory, block *model.Block, source, target model.LocaleID) prefillOutcome {
	if tm == nil || block == nil || len(block.SourceRuns()) == 0 {
		return prefillNone
	}
	opts := memory.ReuseOptions("")

	segCount := block.SourceSegmentCount()
	srcSeg := block.SourceSegmentation() // nil when unsegmented (one implicit span)

	var targetRuns []model.Run
	var targetSpans []model.Span
	matched := 0
	allExact := true
	for i := range segCount {
		spanID := fmt.Sprintf("s%d", i+1)
		if srcSeg != nil && i < len(srcSeg.Spans) {
			spanID = srcSeg.Spans[i].ID
		}
		start := len(targetRuns)
		// Ambiguous matches (several full-score exacts with differing
		// targets) are never pre-filled: an unattended merge would turn an
		// arbitrary pick into published content. Left empty, they surface
		// as untranslated for a human (or higher-context tool) to decide.
		if matches, err := tm.LookupSegment(ctx, block, i, source, target, opts); err == nil {
			if m, ok := memory.ReuseFor(matches, block.SourceSegmentRuns(i), source, target); ok && !m.Ambiguous {
				targetRuns = append(targetRuns, m.Target...)
				matched++
				if !m.MatchType.IsExact() || m.Score < 1.0 {
					allExact = false
				}
			}
		}
		// Span covers this segment's target runs, preserving id and
		// index alignment with the source span even when unmatched (empty).
		targetSpans = append(targetSpans, model.Span{ID: spanID, Range: model.SpanAnchor(model.RunPos{Run: start}, model.RunPos{Run: len(targetRuns)})})
	}
	if matched == 0 {
		return prefillNone
	}
	block.SetTargetRuns(target, targetRuns)
	if segCount > 1 {
		block.SetTargetSegmentation(target, targetSpans)
	}
	// Stash the match type on the block so downstream writers can surface
	// it in format-appropriate ways (PO's `#, fuzzy` flag; XLIFF 2's
	// segment state, which it does not emit yet).
	if block.Properties == nil {
		block.Properties = make(map[string]string, 1)
	}
	if allExact && matched == segCount {
		block.Properties["kapi-tm-match"] = "exact"
		return prefillExact
	}
	block.Properties["kapi-tm-match"] = "fuzzy"
	return prefillCosmetic
}

// applyRedaction runs the redact tool cfg names over the blocks in external
// mode, writing originals to the vault sidecar under doc, the document the
// blocks sit in ("" for content in no file). It returns the policy the tool
// applied.
func applyRedaction(ctx context.Context, doc string, blocks []*model.Block, cfg *tools.RedactConfig) (*redaction.Policy, error) {
	cfg.Document = doc
	rt, err := tools.NewRedactTool(cfg)
	if err != nil {
		return nil, err
	}
	for _, b := range blocks {
		part := &model.Part{Type: model.PartBlock, Resource: b}
		if _, err := rt.ApplyContext(ctx, part); err != nil {
			return nil, err
		}
	}
	return rt.Policy(), rt.Flush()
}

// redactToolConfig is the redact tool's configuration for a declared policy.
// Rule paths are resolved relative to rootDir. An empty vaultPath keeps the
// originals on the block for an unredact later in the same run; a path writes
// them to a sidecar vault there.
func redactToolConfig(spec *project.RedactionSpec, rootDir, vaultPath string, sourceLocale model.LocaleID) *tools.RedactConfig {
	cfg := &tools.RedactConfig{
		Detectors:    spec.Detectors,
		Placeholder:  spec.Placeholder,
		VaultPath:    vaultPath,
		SourceLocale: sourceLocale,
	}
	if len(cfg.Detectors) == 0 {
		cfg.Detectors = []string{tools.DetectRules}
	}
	if spec.Rules != "" {
		if filepath.IsAbs(spec.Rules) {
			cfg.RulesPath = spec.Rules
		} else {
			cfg.RulesPath = filepath.Join(rootDir, spec.Rules)
		}
	}
	return cfg
}

// applySegmentation runs the SRX segmentation tool over each block's source,
// the overlay path from AD-017 / #417. It calls the tool's block handler
// directly rather than wiring a one-stage channel pipeline into the extract
// flow.
func applySegmentation(ctx context.Context, blocks []*model.Block, conf project.SegmentationDefaults) error {
	cfg := &tools.SegmentationConfig{
		SegmentSource: true,
	}
	if conf.SRX != "" {
		cfg.EngineParams = map[string]any{"rules_path": conf.SRX}
	}
	t := tools.NewSegmentationTool(cfg)
	for _, b := range blocks {
		part := &model.Part{Type: model.PartBlock, Resource: b}
		if _, err := t.ApplyContext(ctx, part); err != nil {
			return err
		}
	}
	return nil
}

// --- helpers ---

func resolveTargetLocales(cmd Command, ctx *project.ProjectContext) ([]model.LocaleID, error) {
	raw, _ := cmd.Flags().GetString("target-lang")
	if raw == "" {
		return append([]model.LocaleID(nil), ctx.TargetLocales...), nil
	}
	var out []model.LocaleID
	seen := make(map[model.LocaleID]bool)
	for item := range strings.SplitSeq(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		loc := model.LocaleID(item)
		if seen[loc] {
			continue
		}
		seen[loc] = true
		out = append(out, loc)
	}
	return out, nil
}

// withValues returns the resolved files that hold values, leaving out each file
// declared for its comments alone.
func withValues(files []project.ResolvedFile) []project.ResolvedFile {
	out := make([]project.ResolvedFile, 0, len(files))
	for _, f := range files {
		if !f.CommentsOnly() {
			out = append(out, f)
		}
	}
	return out
}

func filterFiles(files []project.ResolvedFile, only, pattern, root string) []project.ResolvedFile {
	if only == "" && pattern == "" {
		return files
	}
	var out []project.ResolvedFile
	for _, f := range files {
		if only != "" && f.Collection != only {
			continue
		}
		if pattern != "" {
			abs := f.Path
			patAbs := pattern
			if !filepath.IsAbs(patAbs) {
				patAbs = filepath.Join(root, pattern)
			}
			if ok, _ := filepath.Match(patAbs, abs); !ok {
				// also try relative match
				if ok2, _ := filepath.Match(pattern, f.Relative); !ok2 {
					continue
				}
			}
		}
		out = append(out, f)
	}
	return out
}

// flatName is the path of a source as one file name, with a dash for each
// slash: src/app.json is src-app.json.
func flatName(src project.ResolvedFile) string {
	return strings.ReplaceAll(filepath.ToSlash(src.Relative), "/", "-")
}

// refuseSharedOutputs refuses sources whose bilingual files would have one
// name (docs/a.md and docs-a.md), where the second would replace the first.
func refuseSharedOutputs(files []project.ResolvedFile) error {
	named := make(map[string]string, len(files))
	for _, f := range files {
		name, rel := flatName(f), filepath.ToSlash(f.Relative)
		if other, ok := named[name]; ok && other != rel {
			return fmt.Errorf("extract: %s and %s would both be written to a file named %s. Extract each of them with a --pattern and an --out-dir of its own",
				termtext.Path(other), termtext.Path(rel), termtext.Path(name))
		}
		named[name] = rel
	}
	return nil
}

// bilingualOutputName is the name of the file that holds a source and its
// translation into one language: src/app.json from en to fr is
// src-app.json.en-to-fr.xliff. The name holds the source's own extension, so
// that app.json and app.md have a file each.
func bilingualOutputName(src project.ResolvedFile, source, target model.LocaleID, ext string) string {
	out := fmt.Sprintf("%s.%s-to-%s", flatName(src), source, target)
	switch ext {
	case extractFormatPO:
		return out + ".po"
	case ExtractFormatKPZ:
		return out + ".kpz"
	default:
		return out + ".xliff"
	}
}

func sanitizeFileID(rel string) string {
	rel = strings.ReplaceAll(rel, string(filepath.Separator), "/")
	return rel
}

func sumBlocks(files []project.ExtractionFile) int {
	n := 0
	for _, f := range files {
		n += f.Blocks
	}
	return n
}

func sumLeverage(files []project.ExtractionFile) project.ExtractionLeverageStats {
	var s project.ExtractionLeverageStats
	for _, f := range files {
		s.Add(f.Leverage)
	}
	return s
}

// priorEntry is one reusable per-file result and the batch dir its skeleton
// lives in.
type priorEntry struct {
	ef      project.ExtractionFile
	batchID string
}

// priorBatch indexes every reusable per-file result across all prior batches
// whose inputs (recipe, options) match the current run, by what the result was
// made from and then by the batch that wrote the file.
type priorBatch struct {
	byKey map[reuseKey]map[string]priorEntry
}

// reuseKey is what a prior result was made from: the target locale, the source
// path, the source's hash and the redaction the source was extracted under
// (redactionInForce).
type reuseKey struct{ tgt, srcRel, sourceHash, redaction string }

// loadReusablePrior indexes the reusable results of every prior batch whose
// InputsHash matches. Returns nil (everything re-extracts) when forced, when
// there are no batches, or when none matches the current inputs.
func loadReusablePrior(layout project.Layout, inputsHash string, force bool) *priorBatch {
	if force || inputsHash == "" {
		return nil
	}
	// List the batch dirs directly and skip any that fail to load. One such dir
	// is the current run's own, which exists (created above) but has no
	// manifest yet.
	entries, err := rootpath.ReadDir(layout.LocalStateDir(), project.ExtractionsRoot(layout))
	if err != nil {
		return nil
	}
	pb := &priorBatch{byKey: map[reuseKey]map[string]priorEntry{}}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m, err := project.LoadExtractionManifest(layout, e.Name())
		if err != nil || m.InputsHash != inputsHash {
			continue
		}
		for _, pair := range m.Pairs {
			for _, ef := range pair.Files {
				if ef.Skeleton == "" || ef.Batch == "" {
					continue
				}
				key := reuseKey{string(pair.TargetLocale), ef.Source, ef.SourceHash, ef.Redaction}
				if pb.byKey[key] == nil {
					pb.byKey[key] = map[string]priorEntry{}
				}
				pb.byKey[key][ef.Batch] = priorEntry{ef: ef, batchID: m.BatchID}
			}
		}
	}
	if len(pb.byKey) == 0 {
		return nil
	}
	return pb
}

// reuse returns the prior result for key that wrote the file at outPath, and the
// bytes of that file. The file names the batch that wrote it, and it still does
// when somebody has translated it since. An earlier extract put back at outPath,
// or a file kapi did not write, names another batch or none, and is written
// again.
func (p *priorBatch) reuse(layout project.Layout, key reuseKey, outPath string) (e priorEntry, raw []byte, ok bool) {
	if p == nil || len(p.byKey[key]) == 0 {
		return priorEntry{}, nil, false
	}
	raw, err := rootpath.ReadFile(layout.Root, outPath)
	if err != nil {
		return priorEntry{}, nil, false
	}
	// A translator's editor may have saved the file as UTF-16.
	ascii := bytes.ReplaceAll(raw, []byte{0}, nil)
	for batch, e := range p.byKey[key] {
		if bytes.Contains(ascii, []byte(batch)) {
			return e, raw, true
		}
	}
	return priorEntry{}, nil, false
}

// copySkeleton brings the prior batch's content-addressed skeleton into the new
// batch dir, so the reused result is fully resolvable from this batch. It is a
// byte copy with no re-parse.
func (e priorEntry) copySkeleton(layout project.Layout, batchDir string) error {
	src := filepath.Join(layout.ExtractionsDir(), e.batchID, e.ef.Skeleton)
	dst := filepath.Join(batchDir, e.ef.Skeleton)
	if src == dst {
		return nil
	}
	return copyFileContents(src, dst)
}

func copyFileContents(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func effectiveXLIFFVersion(flag string) string {
	if flag != "" {
		return flag
	}
	return xliff2.DefaultXLIFFVersion
}

// ─── bilingual interchange .kpz (kind=kapi-interchange) ─────────
//
// `kapi extract --format kpz` emits one task-scoped .kpz per source→target
// pair (AD-025 §7). It holds the source blocks' targets pre-filled from content
// memory, as `targets/<locale>` overlays that `kapi merge` hydrates like the
// workspace flow. It also holds the per-source round-trip skeleton, a minimal
// recipe carrying the locale pair, and the relevant content memory and terms
// context. It is neokapi's lossless interchange format for a translator or
// reviewer.

// RunExtractKpz drives the bilingual-interchange extract over a project's
// content × target locales, writing one package per pair (bilingualOutputName).
func (a *App) RunExtractKpz(cmd Command) error {
	projectPath, err := RequireProjectPath(cmd)
	if err != nil {
		return err
	}
	proj, err := a.LoadProjectInteractive(cmd.Context(), projectPath, LoadProjectInteractiveOptions{AssumeYes: a.AssumeYes})
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	pctx := project.NewProjectContext(proj, projectPath)
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return fmt.Errorf("resolve project layout: %w", err)
	}
	if err := project.EnsureLayout(layout); err != nil {
		return err
	}

	noMemory := BoolFlag(cmd, "no-memory")
	only, _ := cmd.Flags().GetString("only")
	pattern, _ := cmd.Flags().GetString("pattern")

	targets, err := resolveTargetLocales(cmd, pctx)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("extract: no target locales. Set defaults.target_languages in %s or pass --target-lang", projectPath)
	}

	files, err := pctx.ResolveContent(a.FormatReg)
	if err != nil {
		return fmt.Errorf("extract: resolve content: %w", err)
	}
	files = filterFiles(withValues(files), only, pattern, layout.Root)
	if len(files) == 0 {
		return errors.New("extract: no source files matched. Check content patterns / --only / --pattern")
	}
	if err := refuseSharedOutputs(files); err != nil {
		return err
	}

	outDir, _ := cmd.Flags().GetString("out-dir")
	if outDir == "" {
		outDir = "out"
	}
	absOut := outDir
	if !filepath.IsAbs(absOut) {
		absOut = filepath.Join(layout.Root, absOut)
	}
	// As for the bilingual files: through the project root unless the person
	// named the directory.
	kpzOutRoot := layout.Root
	if cmd.Flags().Changed("out-dir") {
		kpzOutRoot = ""
		if err := makeNamedOutDir(absOut); err != nil {
			return fmt.Errorf("extract: create out dir: %w", err)
		}
	}

	// Each source is redacted under the policy that governs it, once for
	// every target language, into one batch vault for the whole run. Every
	// package records that vault's ID.
	redacted, vaultID, err := a.redactKpzSources(cmd, pctx, layout, files)
	if err != nil {
		return err
	}

	// Content-memory and terms leverage context, both read from the project
	// store. A store that will not open is REPORTED: the store is CREATED when
	// it is absent, so a failure here means a store that exists and cannot be
	// read (locked, corrupt, an FTS5 tokenizer mismatch between builds, bad
	// permissions). Without the report a translator would get a package with
	// no matches and no vocabulary and no reason why. The run continues, as
	// RunExtract and MergeOneKpz do on the same call: the packages are still
	// usable without leverage.
	var mem memory.ContentMemory
	var tb terms.Terminology
	db, derr := a.ProjectDB(cmd.Context(), layout.Root)
	if derr != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: extract: open project store: %v "+
			"(continuing with no leverage: the packages will report zero recycling and no vocabulary)\n", derr)
	}
	if !noMemory && db != nil && db.Memory() != nil {
		mem = projector.MemoryView(db)
	}
	if db != nil && db.Terms() != nil {
		tb = projector.TermsView(db)
	}

	written := 0
	for _, tgt := range targets {
		svc, err := a.ChangeService(cmd.Context(), ChangeServiceOptions{Project: projectPath, Origin: "extract", SourceLocale: pctx.SourceLocale, TargetLocale: tgt, Materialize: true})
		if err != nil {
			return fmt.Errorf("extract: %w", err)
		}
		for _, src := range files {
			outName := bilingualOutputName(src, pctx.SourceLocale, tgt, ExtractFormatKPZ)
			outPath := filepath.Join(absOut, outName)
			revisions, err := interchangeRevisions(cmd.Context(), svc, filepath.ToSlash(src.Relative), tgt)
			if err != nil {
				return fmt.Errorf("extract: %s → %s: read the revisions its blocks carry: %w", src.Relative, tgt, err)
			}
			if err := a.extractOneKpz(cmd.Context(), kpzInterchangeTask{
				ctx: pctx, source: src, targetLocale: tgt, outputPath: outPath, outRoot: kpzOutRoot, tm: mem, tb: tb, revisions: revisions,
				redacted: redacted[src.Relative], vaultID: vaultID,
			}); err != nil {
				return fmt.Errorf("extract: %s → %s: %w", src.Relative, tgt, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "  %s → %s: %s\n", src.Relative, tgt, outName)
			written++
		}
	}
	fmt.Fprintf(cmd.OutOrStdout(), "\nExtracted %d bilingual interchange package(s) into %s\n", written, outDir)
	if vaultID != "" {
		vault, _ := filepath.Rel(layout.Root, layout.RedactionSidecarPath(vaultID))
		fmt.Fprintf(cmd.OutOrStdout(), "Redacted: each withheld value is a placeholder. kapi merge restores the values in this project from %s\n", filepath.ToSlash(vault))
	}
	return nil
}

// redactKpzSources writes each source a redaction policy governs again with
// the values it withholds replaced by their visible tokens, keyed by the
// source's project-relative path. The policy is the one the recipe declares
// for the file, or the one --redact and --redact-rules ask for
// (resolveRedaction). The originals go to one batch vault under the vault directory in the checkout's state directory,
// whose ID it returns; with no policy for any source it returns no sources
// and no ID.
func (a *App) redactKpzSources(cmd Command, pctx *project.ProjectContext, layout project.Layout, files []project.ResolvedFile) (map[string]*redactedSource, string, error) {
	specs := make(map[string]*project.RedactionSpec, len(files))
	for _, src := range files {
		spec, err := resolveRedaction(cmd, pctx, layout.Root, filepath.ToSlash(src.Relative))
		if err != nil {
			return nil, "", err
		}
		if spec == nil {
			continue
		}
		if hasDetector(spec.Detectors, "entities") {
			// Entity detection reads the entity annotations an
			// entity-extract step leaves on a block, and extract runs none,
			// so the package would hold the names while recording that it
			// withholds them.
			at := pctx.Project.RedactionForPath(filepath.ToSlash(src.Relative)).At
			return nil, "", fmt.Errorf("extract: the redaction policy at %s detects entities, which needs an entity-extract step that a .kpz extraction does not run, so the package would hold the values the policy withholds. Set %s.detectors to [rules], or extract XLIFF 2 or PO instead", at, at)
		}
		specs[src.Relative] = spec
	}
	if len(specs) == 0 {
		return nil, "", nil
	}
	if err := layout.PrepareVault(); err != nil {
		return nil, "", fmt.Errorf("extract: %w", err)
	}
	// The batch vault is named by its ID, so a merge finds it from the
	// package's manifest alone.
	id := redaction.NewVaultID()
	final := layout.RedactionSidecarPath(id)
	if err := newPackageVault(final, id); err != nil {
		return nil, "", fmt.Errorf("extract: %w", err)
	}
	out := make(map[string]*redactedSource, len(specs))
	for _, src := range files {
		spec := specs[src.Relative]
		if spec == nil {
			continue
		}
		rs, err := a.redactSourceForKpz(cmd.Context(), redactedSourceInput{
			path:      src.Path,
			formatID:  registry.FormatID(src.Format),
			formatCfg: mergedFormatConfig(pctx.Project, src.Format, src.Item),
			doc:       vaultDoc(src.Relative),
			spec:      spec,
			rootDir:   layout.Root,
			vaultPath: final,
			locale:    pctx.SourceLocale,
		})
		if err != nil {
			removeStateFile(final)
			return nil, "", fmt.Errorf("extract: %w", err)
		}
		out[src.Relative] = rs
	}
	return out, id, nil
}

// kpzInterchangeTask is one (source, target) package an extract writes.
type kpzInterchangeTask struct {
	ctx          *project.ProjectContext
	source       project.ResolvedFile
	targetLocale model.LocaleID
	outputPath   string
	// outRoot is the project root the package is written through, or empty
	// for an --out-dir the person named.
	outRoot string
	tm      memory.ContentMemory
	tb      terms.Terminology
	// revisions is, by block ID, what each unit is extracted against.
	revisions map[string]unitRevision
	// redacted, when set, is the source as its redaction policy leaves it,
	// and every member of the package is taken from it. vaultID names the
	// vault that keeps the originals.
	redacted *redactedSource
	vaultID  string
}

// extractOneKpz assembles a KindInterchange package for one (source, target)
// pair: reads the source blocks (capturing the skeleton), content memory-pre-fills the
// target as a `targets/<locale>` overlay per block, attaches the relevant
// content memory/terms context, and writes the .kpz.
func (a *App) extractOneKpz(ctx context.Context, task kpzInterchangeTask) error {
	srcAbs := task.source.Path
	data, err := rootpath.ReadFile(task.ctx.ProjectDir, srcAbs)
	if err != nil {
		return fmt.Errorf("read source: %w", err)
	}
	formatID := registry.FormatID(task.source.Format)
	sourceHash := project.HashBytes(data)

	blocks, _, err := project.ReadSourceBlocks(ctx, a.FormatReg, task.ctx.ProjectDir, string(formatID), srcAbs, task.ctx.SourceLocale, task.targetLocale,
		mergedFormatConfig(task.ctx.Project, string(formatID), task.source.Item))
	if err != nil {
		return fmt.Errorf("read blocks: %w", err)
	}
	// Under a redaction policy the skeleton and the content-memory lookups
	// read the source as the policy leaves it, and nothing that holds a
	// withheld value goes into the package. The revisions stay those of the
	// source as the project holds it, which is what merge compares them with.
	skelData, lookupBlocks := data, blocks
	if task.redacted != nil {
		skelData, lookupBlocks = task.redacted.data, task.redacted.blocks
	}

	// Capture the round-trip skeleton. A capture FAILURE is not the same thing
	// as "this format has no skeleton": captureSkeletonBytes already reports
	// genuine absence as (nil, nil), for no emitter or an emitter that wrote
	// nothing, so any error here means the skeleton exists and could not be
	// taken. Shipping the .kpz anyway leaves merge with nothing to write back
	// through, so it re-serializes from the content model and silently loses the
	// source's exact formatting, while the extract reports success. Fail instead;
	// faithful write-back is the contract (the doccache half of #1459, one layer
	// out).
	var skeletons []kpz.SkeletonDoc
	skelMember := ""
	skel, serr := captureSkeletonBytes(ctx, a.FormatReg, formatID, srcAbs, skelData, task.ctx.SourceLocale)
	if serr != nil {
		return fmt.Errorf("capture round-trip skeleton for %s: %w", task.source.Relative, serr)
	}
	if len(skel) > 0 {
		skelMember = kpz.SkeletonDir + filepath.Base(task.source.Relative)
		skeletons = append(skeletons, kpz.SkeletonDoc{
			Path: skelMember, SourcePath: task.source.Relative, FormatID: task.source.Format,
			ContentHash: sourceHash, Content: kpz.BytesContent(skel),
		})
	}

	// content memory pre-fill the target as a per-block overlay (keyed by block ID, so
	// `kapi merge`'s hydrate step applies it the same way the workspace flow
	// does). Also gather the content-memory entries actually consulted as inline
	// context.
	srcArchive := kpz.SourceDir + filepath.Base(task.source.Relative)
	var overlays []kpz.OverlayDoc
	contextEntries := map[string]memory.Entry{}
	for _, b := range lookupBlocks {
		if !b.Translatable || b.ID == "" {
			continue
		}
		if task.tm != nil {
			matches, merr := task.tm.Lookup(ctx, b, task.ctx.SourceLocale, task.targetLocale, memory.ReuseOptions(""))
			if m, ok := memory.ReuseFor(matches, b.SourceRuns(), task.ctx.SourceLocale, task.targetLocale); merr == nil && ok && !m.Ambiguous {
				// A match that holds anything the policy withholds, from any
				// file, is left out whole: its translation and its entry would
				// carry the value.
				held, herr := task.redacted.holds(ctx, m.Entry, slices.Collect(maps.Values(m.Entry.Variants))...)
				if herr != nil {
					return herr
				}
				if held {
					continue
				}
				// A content memory-leveraged prefill is a draft; carry that status so the
				// workspace → merge round-trip preserves it (the matching read
				// is applyTargetOverlay).
				// The source stamp names the source the prefill answers,
				// which a merge compares with the source it reads.
				payload, perr := json.Marshal(blockstore.TargetOverlay{
					Runs:        m.Target,
					Text:        model.RunsText(m.Target),
					Status:      string(model.TargetStatusDraft),
					Source:      blockstore.BlockSourceStamp(b),
					SourceCodes: blockstore.BlockSourceCodes(b),
				})
				if perr != nil {
					return fmt.Errorf("extract: record the prefill of %s: %w", b.ID, perr)
				}
				overlays = append(overlays, kpz.OverlayDoc{
					Kind: blockstore.TargetOverlayKind(task.targetLocale), BlockHash: b.ID, Payload: payload, Source: srcArchive,
				})
				contextEntries[m.Entry.ID] = m.Entry
			}
		}
	}

	// content memory context subset (the consulted entries) so the package is
	// self-contained for offline review.
	var memoryFile *kmb.File
	if len(contextEntries) > 0 {
		entries := make([]memory.Entry, 0, len(contextEntries))
		for _, e := range contextEntries {
			entries = append(entries, e)
		}
		memoryFile = kmb.FromModel(entries, nil)
	}

	// Terms context: the whole bound terms (terms are small and the
	// reviewer needs the terms).
	var tbFile *ktb.File
	if task.tb != nil {
		if concepts, cerr := task.tb.Concepts(ctx); cerr == nil && len(concepts) > 0 {
			// A concept that names anything the policy withholds stays out
			// of a redacted package.
			kept := concepts[:0:0]
			for _, c := range concepts {
				held, herr := task.redacted.holds(ctx, c)
				if herr != nil {
					return herr
				}
				if !held {
					kept = append(kept, c)
				}
			}
			if len(kept) > 0 {
				tbFile = ktb.FromConcepts(kept)
			}
		}
	}

	recipe := newInterchangeRecipe(string(task.ctx.SourceLocale), string(task.targetLocale))

	// Each unit's revisions, for a merge that knows what changed since from
	// the package alone.
	var revisions map[string]kpz.UnitRevision
	for _, b := range blocks {
		if b.Translatable && b.ID != "" {
			if revisions == nil {
				revisions = map[string]kpz.UnitRevision{}
			}
			rev := extractedRevision(b, task.ctx.SourceLocale, task.revisions)
			revisions[b.ID] = kpz.UnitRevision{IfMatch: rev.IfMatch, Basis: rev.Basis}
		}
	}

	pkg := &kpz.Package{
		Kind:      kpz.KindInterchange,
		Generator: &kpz.GeneratorInfo{ID: "kapi", Version: version.Version},
		Recipe:    recipe,
		Skeletons: skeletons,
		Overlays:  overlays,
		Memory:    memoryFile,
		Terms:     tbFile,
		Sources: []kpz.SourceIdentity{{
			SourcePath: task.source.Relative, FormatID: task.source.Format,
			ContentHash: sourceHash, SkeletonPath: skelMember,
		}},
		InterchangeTask: &kpz.InterchangeTask{
			SourceLocale: string(task.ctx.SourceLocale),
			TargetLocale: string(task.targetLocale),
			SourceFiles:  []string{task.source.Relative},
			Revisions:    revisions,
		},
	}
	if task.redacted != nil {
		pkg.Redaction = &kpz.Redaction{VaultID: task.vaultID}
	}
	data, err = pkg.Marshal()
	if err != nil {
		return fmt.Errorf("encode snapshot: %w", err)
	}
	return writeExtractOutput(ctx, task.outRoot, task.outputPath, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// makeNamedOutDir creates the --out-dir the person named on the command line.
func makeNamedOutDir(dir string) error {
	return os.MkdirAll(dir, 0o755)
}

// Unused imports workaround: bytes/sort/io are here for helpers that
// may be added during merge/segmentation work. Referencing them here
// keeps the imports stable.
var (
	_ = bytes.NewReader
	_ = sort.Strings
	_ = io.Discard
)

// writeExtractOutput writes the bilingual file at path with write. Beneath
// root it commits through a file home rooted there (commitWithin), so a
// failed write leaves the file as it was.
func writeExtractOutput(ctx context.Context, root, path string, write func(io.Writer) error) error {
	if root == "" {
		return writeNamedExtractOutput(path, write)
	}
	if err := commitWithin(ctx, root, path, write); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// writeNamedExtractOutput writes the bilingual file into the --out-dir the
// person named, creating the directories above it.
func writeNamedExtractOutput(path string, write func(io.Writer) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir output: %w", err)
	}
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	werr := write(f)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// stateFileExists reports whether kapi's own file at path, in the project
// state directory, exists.
func stateFileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// removeStateFile removes kapi's own file at path in the project state
// directory.
func removeStateFile(path string) { _ = os.Remove(path) }
