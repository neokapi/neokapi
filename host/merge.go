package host

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/xliff2"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/workhome"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/kpz"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/kmb"
)

// restoreRedactedBlocks restores redacted originals into the incoming
// translated blocks using the batch's vault sidecar, if one exists. A missing
// sidecar (batch wasn't redacted) is a no-op. Merge runs it before it compiles
// the units into a change set.
//
// The incoming source is ALWAYS restored, because a unit with no basis is
// compared with the stored source, which holds the originals. The target is
// restored only when restoreTarget is set; false (--no-restore) leaves
// placeholders in the merged output.
//
// doc is the source document the blocks translate. The vault keeps each
// original under its document, block and token. A sidecar an earlier kapi
// wrote is refused, and the refusal names the command that writes a new one.
//
// With check_placeholders set (a redacted .kpz), a restored translation that
// still holds a placeholder stops the merge, because a translator changed it.
func restoreRedactedBlocks(layout project.Layout, batchID, doc string, blocks []*model.Block, targetLocale model.LocaleID, restoreTarget, checkPlaceholders bool) error {
	if batchID == "" {
		return nil
	}
	// The batch ID comes from the returned file, so it names the sidecar only
	// as one file name in the vault's batch directory.
	if err := checkPathSegment(batchID, "merge: the returned file's batch"); err != nil {
		return err
	}
	sidecar := layout.RedactionSidecarPath(batchID)
	if _, err := os.Stat(sidecar); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	vault, err := redaction.OpenFileVault(sidecar)
	if err != nil {
		return redaction.WithRun(err, runForBatchVault)
	}
	doc = vaultDoc(doc)
	var prefixes []string
	if checkPlaceholders && restoreTarget {
		prefixes = docPlaceholderPrefixes(vault, doc)
	}
	for _, b := range blocks {
		get := func(token string) (string, bool) {
			v, ok := vault.Get(doc, b.ID, token)
			return v.Original, ok
		}
		entries := redaction.ValuesForBlock(vault, doc, b.ID)
		// By placeholder ID and by visible token, in every plural form and
		// select case.
		restore := func(runs []model.Run) ([]model.Run, int) {
			runs, n, _ := redaction.RestoreTree(runs, get, entries)
			return runs, n
		}
		if sr, n := restore(b.SourceRuns()); n > 0 {
			b.SetSourceRuns(sr)
		}
		if restoreTarget {
			if tr, n := restore(b.TargetRuns(targetLocale)); n > 0 {
				b.SetTargetRuns(targetLocale, tr)
			}
			if p, ok := heldPlaceholder(b.TargetRuns(targetLocale), prefixes); ok {
				return errUnrestoredPlaceholder(doc, b.ID, p)
			}
			continue
		}
		// Kept unrestored, a placeholder stays as the visible stand-in the
		// vault records for it: text the file holds, as an XLIFF that carried
		// the placeholder as a code returns it with no native form of its own.
		if tr, n := redaction.Restore(b.TargetRuns(targetLocale), func(token string) (string, bool) {
			v, ok := vault.Get(doc, b.ID, token)
			return v.Disp, ok && v.Disp != ""
		}); n > 0 {
			b.SetTargetRuns(targetLocale, tr)
		}
	}
	return nil
}

// MergeCmdOptions exists so bowrain/kapi callers can inject hooks later;
// nothing is needed today.
type MergeCmdOptions struct{}

func (a *App) RunMerge(cmd Command) error {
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
	ctx := project.NewProjectContext(proj, projectPath)
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return fmt.Errorf("resolve project layout: %w", err)
	}

	inputs, _ := cmd.Flags().GetStringArray("input")
	if len(inputs) == 0 {
		return errors.New("merge: -i <file|glob|dir> is required (repeatable)")
	}
	expanded, err := expandMergeInputs(inputs, layout.Root)
	if err != nil {
		return err
	}
	if len(expanded) == 0 {
		return errors.New("merge: no input files matched. Check -i paths and globs")
	}

	noMemoryUpdate := BoolFlag(cmd, "no-memory-update")
	noRestore, _ := cmd.Flags().GetBool("no-restore")

	var tm *projector.Memory
	if !noMemoryUpdate {
		w, derr := a.Projector(CmdContext(cmd), layout.Root)
		if derr != nil {
			fmt.Fprintf(os.Stderr, "Warning: merge: open project store: %v (continuing with --no-memory-update semantics)\n", derr)
		} else {
			tm = w.With(projector.Origin{By: "merge"}).Memory()
		}
	}
	// One write for the whole run, not one per merged block, see memoryAbsorber.
	absorber := a.newMemoryAbsorber(tm)

	policy := proj.Defaults.Merge.ResolvedConflictPolicy()

	// The structured result (output.MergeOutput): its FormatText renders the
	// historical human report byte-for-byte, so text mode is unchanged while
	// --json gets a documented document on stdout.
	res := output.MergeOutput{ConflictPolicy: policy}
	sink, progressReport := progressSink(cmd)
	emit := func(ev FlowRunEvent) {
		if sink != nil {
			ev.Flow = "merge"
			sink(ev)
		}
	}
	start := time.Now()

	var totals mergeStats
	failures := 0

	for i, in := range expanded {
		rel := relOrAbs(layout.Root, in)
		emit(FlowRunEvent{Type: FlowEventProgress, FileIndex: i, FileCount: len(expanded), FilePath: in})
		stats, err := a.mergeOne(cmd.Context(), mergeTask{
			layout:    layout,
			ctx:       ctx,
			input:     in,
			policy:    policy,
			mem:       absorber,
			project:   proj,
			recipe:    projectPath,
			noRestore: noRestore,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "merge: %s: %s\n", termtext.Path(rel), termtext.Error(err))
			failures++
			res.Files = append(res.Files, output.MergeFileOutput{Input: rel, Error: err.Error()})
			continue
		}
		totals.accumulate(stats)
		res.Files = append(res.Files, output.MergeFileOutput{
			Input:   rel,
			Applied: stats.Applied, Stale: stats.Stale, Skipped: stats.Skipped, Refused: stats.Refused,
			MemoryNew: stats.MemoryNew, MemoryUpdated: stats.MemoryUpdated,
		})
		emit(FlowRunEvent{Type: FlowEventFileDone, FilePath: in})
	}

	// Reported, not fatal: the merged files are the deliverable and they are
	// already written. Losing the leverage silently is what must not happen.
	if ferr := absorber.flush(cmd.Context()); ferr != nil {
		fmt.Fprintf(os.Stderr, "Warning: merge: %v (the merged files were written)\n", ferr)
	}

	res.Applied, res.Stale, res.Skipped, res.Refused = totals.Applied, totals.Stale, totals.Skipped, totals.Refused
	res.MemoryNew, res.MemoryUpdated = totals.MemoryNew, totals.MemoryUpdated
	res.Failures = failures

	// The complete event closes the stream whatever happened (errors travel as
	// the returned error, per the FlowRunEvent contract), but its message must
	// not read like an unqualified success when inputs failed.
	message := fmt.Sprintf("Merged %d file(s)", len(expanded)-failures)
	if failures > 0 {
		message = fmt.Sprintf("Merged %d file(s), %d failed", len(expanded)-failures, failures)
	}
	emit(FlowRunEvent{
		Type:       FlowEventComplete,
		DurationMs: time.Since(start).Milliseconds(), FilesProcessed: len(expanded) - failures,
		Message: message,
	})

	if err := output.Print(cmd, res); err != nil {
		return err
	}

	if failures > 0 {
		return fmt.Errorf("merge: %d input file(s) failed. See errors above", failures)
	}
	if err := progressReport(); err != nil {
		return err
	}
	// A refused unit is work left: its target file holds the source, or the
	// translation it held, where the returned translation was meant to be. The
	// merge exits 3, as a refused change set does, so a command chained after
	// it does not go on with a file half in the source language.
	if totals.Refused > 0 {
		return WithExitCode(ExitGate, fmt.Errorf("merge: %d block(s) refused; fix each target listed above and merge again", totals.Refused))
	}
	return nil
}

// MergeFromProjectStore materializes localized files from the project block
// store (AD-026 §3): for each project source × target locale it gives the
// source's translation the stored `targets/<locale>` overlays (recomputing
// nothing) through the change service, which writes the file the source's
// target template names. This is the sink half of the process-only loop,
// `kapi run flow -i src.json` (in a project, no -o) commits overlays; `kapi
// merge` (no -i) writes the files.
func (a *App) MergeFromProjectStore(cmd Command) error {
	ctx := cmd.Context()
	projectPath, err := RequireProjectPath(cmd)
	if err != nil {
		return err
	}
	proj, err := a.LoadProjectInteractive(ctx, projectPath, LoadProjectInteractiveOptions{AssumeYes: a.AssumeYes})
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	locales := proj.Defaults.TargetLanguages
	if len(locales) == 0 {
		return errors.New("merge: project declares no target languages (defaults.target_languages)")
	}
	noMemoryUpdate := BoolFlag(cmd, "no-memory-update")

	// In JSON mode the per-file "Merged X → Y" lines are suppressed (stdout
	// carries only the result document); text mode streams them live as before.
	lineOut := cmd.OutOrStdout()
	if output.ResolveFormat(cmd) == output.FormatJSON {
		lineOut = io.Discard
	}
	// A collection in a format no installed reader opens has nothing in the
	// store and cannot be rewritten, so the merge leaves it out and names it.
	unread := a.newUnreadSetFor("materialized")
	defer func(tally *unitWriteTally) { a.writeTally = tally }(a.writeTally)
	a.writeTally = &unitWriteTally{}
	written, stale, err := a.materializeProject(ctx, lineOut, proj, projectPath, locales, noMemoryUpdate, unread)
	if err != nil {
		return err
	}
	unread.warn(a, cmd)
	warnings := append(unread.warnings(), stale.Unnamed...)
	out := output.MergeStoreOutput{Written: written, Stale: stale.Blocks, Unstamped: stale.Unstamped, LeftAsWritten: stale.Left,
		Replaced: a.writeTally.replacedTranslations(), FromProjectStore: true, Warnings: warnings}
	out.ReplacedEdits = len(out.Replaced)
	// A merge that wrote nothing says what it compared and why.
	if written == 0 && stale.Blocks == 0 && stale.Left == 0 {
		_, pulls := serverBinding(proj)
		out.Note = emptyMergeNote(stale.Scope, pulls)
	}
	if perr := output.Print(cmd, out); perr != nil {
		return perr
	}
	// A target merge cannot write fails the merge, as a blocked destination
	// does (checkMaterializeTargetsWritable), once every other file is written.
	return unsafeTargetsError(stale.Unnamed)
}

// emptyMergeNote says why a merge from the project store wrote nothing: what
// it compared, and what held nothing to write. pulls is whether the checkout
// pulls its translations from a server.
func emptyMergeNote(sc materializeScope, pulls bool) string {
	switch {
	case sc.Files == 0 && sc.WithoutEngine > 0:
		return fmt.Sprintf("%d file(s) with a target were last read without the engine their content needs, so none has a translation yet. Install the engine and run kapi up.", sc.WithoutEngine)
	case sc.Files == 0:
		return "Every collection is source-only (it has no target:), so there is no target file to write."
	case len(sc.Held) == 0 && pulls:
		return output.MergeNotePulled
	case len(sc.Held) == 0:
		return fmt.Sprintf("The project store contains no translation for %s. kapi up drafts them into the store, and kapi merge -i merges a file a translator returned.", joinLocales(sc.Asked))
	case sc.Compared == 0:
		return fmt.Sprintf("The project store contains translations for %s, but none of the %d file(s) kapi.yaml declares.", joinLocales(sc.Held), sc.Files)
	default:
		return fmt.Sprintf("Compared %d target file(s) for %s with the project store. Each already contains the stored translation.", sc.Compared, joinLocales(sc.Held))
	}
}

// localeNameLimit bounds a locale printed in a merge note. A real tag is far
// shorter; the bound keeps a malformed one to one line.
const localeNameLimit = 64

// joinLocales lists locales for a terminal message. A locale can come from a
// file or the project store as well as the recipe, so each is printed as plain
// text on one line.
func joinLocales(locales []model.LocaleID) string {
	names := make([]string, len(locales))
	for i, l := range locales {
		names[i] = termtext.Plain(string(l), localeNameLimit)
	}
	return strings.Join(names, ", ")
}

// materializeFromProjectStore is the shared materialize path (#1078 C2/C3):
// it writes the localized files for the given locales from the project block
// store. For each source and locale it builds one change set of set_content
// operations carrying the stored `targets/<locale>` overlays, and the change
// service writes it from the source's skeleton (materializeEdition). A
// collection that names no target is source-only and gets no file, and a
// translation the store holds nothing for is left as it is. Plain `kapi
// merge` (no -i) calls it over every target language. After the loop, `kapi
// up` calls it for the shippable locales when the materialize policy
// (defaults.materialize / --materialize) says so. Returns the number of files
// written.
func (a *App) materializeFromProjectStore(ctx context.Context, out io.Writer, proj *project.KapiProject, projectPath string, locales []model.LocaleID, noMemoryUpdate bool) (int, error) {
	written, _, err := a.materializeProject(ctx, out, proj, projectPath, locales, noMemoryUpdate, nil)
	return written, err
}

// materializeProject is materializeFromProjectStore for a run that set content
// aside: the files unread names were never read, so the run produced nothing
// for them and writes nothing for them. It also returns the stale drafts it
// wrote none of (materializeEdition).
func (a *App) materializeProject(ctx context.Context, out io.Writer, proj *project.KapiProject, projectPath string, locales []model.LocaleID, noMemoryUpdate bool, unread *UnreadSet) (written int, stale materializeReport, err error) {
	pctx := project.NewProjectContext(proj, projectPath)
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return 0, materializeReport{}, fmt.Errorf("resolve project layout: %w", err)
	}
	if len(locales) == 0 {
		return 0, materializeReport{}, errors.New("merge: no target locales to materialize")
	}

	// The records of a text name its original under the language of the project.
	defer a.scopeSourceLang()()
	a.ResolveSourceLang(pctx.SourceLocale)

	if err := project.EnsureLayout(layout); err != nil {
		return 0, materializeReport{}, fmt.Errorf("merge: ensure project layout: %w", err)
	}
	db, err := a.ProjectDB(ctx, layout.Root)
	if err != nil {
		return 0, materializeReport{}, fmt.Errorf("merge: open project store: %w", err)
	}
	store := a.projectBlocksAutocommit(db)
	if store == nil {
		return 0, materializeReport{}, fmt.Errorf("merge: read the block cache: %w", projectdb.ErrNoStore)
	}

	files, err := pctx.ResolveContent(a.FormatReg)
	if err != nil {
		return 0, materializeReport{}, fmt.Errorf("merge: resolve project content: %w", err)
	}
	// A file declared for its comments alone has no target to materialize, and
	// neither has a file in a format no installed reader opens, nor one whose
	// collection names no target: that content is source-only. A media file
	// last read without the engine its content needs (its drift stamp names
	// the engine) gets no target either: its speech or image text was never
	// read, so a copy of the source would claim a translation that is not
	// there. The run reports it, and the next run after the engine is
	// installed reads it again.
	stamps := db.LoadSourceStamps(ctx)
	kept := files[:0]
	sourceOnly, readWithoutEngine := 0, 0
	for _, f := range files {
		switch {
		case f.CommentsOnly():
		case f.Item == nil || f.Item.Target == "":
			sourceOnly++
		case len(stamps[f.Relative].MissingEngines) > 0:
			readWithoutEngine++
		case !a.setAside(unread, filepath.Dir(projectPath), f):
			kept = append(kept, f)
		}
	}
	files = kept
	stale.Scope = materializeScope{SourceOnly: sourceOnly, WithoutEngine: readWithoutEngine, Files: len(files), Asked: locales}
	if len(files) == 0 {
		switch {
		case readWithoutEngine > 0:
			// Every file with a target waits for an engine; the run says which.
			return 0, stale, nil
		case !unread.empty():
			return 0, materializeReport{}, fmt.Errorf("merge: nothing was materialized: %s", unread.summary())
		case sourceOnly > 0:
			// Every file is source-only: there is no translation to write.
			return 0, stale, nil
		}
		return 0, materializeReport{}, errors.New("merge: project has no source files to materialize (check content patterns)")
	}

	// Admission: refuse the whole materialize pass when any destination is
	// blocked (#1449), rather than writing some locales and then failing,
	// nothing is written yet, and every blocked path is named at once.
	if berr := checkMaterializeTargetsWritable(proj, layout.Root, files, locales); berr != nil {
		return 0, materializeReport{}, fmt.Errorf("merge: %w", berr)
	}

	var tm *projector.Memory
	if !noMemoryUpdate {
		w, werr := a.Projector(ctx, db.Layout().Root)
		if werr != nil {
			return 0, materializeReport{}, fmt.Errorf("merge: %w", werr)
		}
		tm = w.With(projector.Origin{By: "merge"}).Memory()
	}
	// One write for the whole pass, not one per materialized block.
	absorber := a.newMemoryAbsorber(tm)

	// Materializing means writing what the store produced. A locale the store
	// holds no target for produces source fallback for every block, and writing
	// that over the committed translations destroys them. A fresh clone hits
	// this: the catalogs are complete, so the loop runs no pass, and the block
	// store is empty. Such a locale is skipped; coverage reports its standing.
	keptLocales, err := a.keptLocales(ctx, layout.Root)
	if err != nil {
		return 0, materializeReport{}, fmt.Errorf("merge: read the workspace home: %w", err)
	}
	locales, err = localesWithStoredTargets(ctx, store, keptLocales, locales)
	if err != nil {
		return 0, materializeReport{}, fmt.Errorf("merge: read the stored targets: %w", err)
	}
	stale.Scope.Held = locales
	if len(locales) == 0 {
		return 0, stale, nil
	}

	// The change service writes each translation from its source's skeleton,
	// one service per language, for a bilingual source whose reader has to
	// be told the language it holds.
	services := &materializeServices{app: a, ctx: ctx, recipe: projectPath, source: pctx.SourceLocale}

	for _, f := range files {
		srcFormat := f.Format
		if srcFormat == "" {
			srcFormat = detectSourceFormat(a.FormatReg, pctx, f.Relative, f.Path)
		}
		if srcFormat == "" {
			return written, stale, fmt.Errorf("merge: cannot detect format for source %s", f.Path)
		}
		for _, locale := range locales {
			entry := &project.ExtractionFile{Source: f.Relative}
			targetPath, terr := resolveMergeOutputPath(entry, proj, layout.Root, locale)
			if terr == nil && f.Item != nil && f.Item.Target != "" {
				terr = a.targetLanguagesOf(proj, layout.Root, f).refuse(targetPath, locale)
			}
			if w, ok := unsafeTargetWarning(f.Relative, locale, terr); ok {
				// A name the repository chose cannot stop the rest of the pass:
				// the file is named and the other files are written.
				stale.Unnamed = append(stale.Unnamed, w)
				continue
			}
			if terr != nil {
				return written, stale, terr
			}

			// Whole-image (target-asset) replacement: an existing localized
			// binary-asset variant is authoritative, keep it rather than clobber
			// it by re-materializing the source.
			if preserveAssetVariantIn(layout.Root, srcFormat, f.Path, targetPath) {
				written++
				continue
			}

			// Address the stored overlays by the same source-file-namespaced key
			// the run wrote them under (blockstore.StoreKey).
			fileCtx := blockstore.WithSourceRel(ctx, f.Relative)
			svc, serr := services.of(locale)
			if serr != nil {
				return written, stale, fmt.Errorf("merge: %w", serr)
			}
			ref := filepath.ToSlash(f.Relative)
			done, keptEd, merr := a.deliverEdition(ctx, fileCtx, svc, store, layout.Root, layout.RecipePath, ref, pctx.SourceLocale, locale)
			stale.add(ref, locale, done)
			if merr != nil {
				return written, stale, fmt.Errorf("merge: materialize %s → %s: %w", f.Relative, locale, merr)
			}
			if done.blocks == 0 {
				// Neither the workspace home nor the store holds a
				// translation for this file: there is nothing to write.
				continue
			}
			stale.Scope.Compared++
			if done.wrote {
				written++
			} else {
				stale.Scope.Current++
			}

			// Absorb the materialized targets into the project content memory with merge
			// provenance, mirroring the XLIFF/PO/.kpz merge paths. TM write-back
			// is best-effort, the localized file is already on disk and is the
			// deliverable, but a failure is REPORTED rather than dropped: the
			// TM is how the next run recycles this work, and a silent failure to
			// record it looks like the translation never happened.
			if absorber != nil {
				if _, _, aerr := absorbStoreTargets(fileCtx, a.FormatReg, layout.Root, srcFormat, f.Path, pctx.SourceLocale, locale, store, keptBlocksOf(keptEd), done, absorber, f.Relative, pctx.FormatConfigFor(srcFormat, f.Item)); aerr != nil {
					fmt.Fprintf(os.Stderr, "Warning: merge: record %s → %s in the project content memory: %v (the target file was written)\n",
						f.Relative, locale, aerr)
				}
			}

			if done.wrote {
				fmt.Fprintf(out, "Merged %s → %s\n", f.Relative, targetPath)
			}
		}
	}

	// Reported, not fatal: the target files are already on disk.
	if ferr := absorber.flush(ctx); ferr != nil {
		fmt.Fprintf(os.Stderr, "Warning: merge: %v (the target files were written)\n", ferr)
	}

	return written, stale, nil
}

// materializeReport is what a materialize pass looked at and what it wrote
// none of. Blocks counts every stored draft that is stale, and Unstamped
// names each file and locale whose drafts an earlier kapi wrote
// (blockstore.TargetOverlay.Unstamped), which Blocks counts too.
type materializeReport struct {
	// Scope is what the pass compared, so a pass that wrote nothing can say
	// why.
	Scope materializeScope

	Blocks    int
	Unstamped []output.UnstampedDrafts
	// Left counts the stored drafts that were not written because the wording in
	// the file was edited or approved.
	Left int
	// Unnamed names each source with a target nothing was written to
	// (unsafeTargetWarning).
	Unnamed []check.Warning
}

// materializeScope is what a materialize pass compared.
type materializeScope struct {
	// SourceOnly counts the files whose collection names no target, and
	// WithoutEngine the files last read without the engine their content
	// needs. Neither gets a target.
	SourceOnly, WithoutEngine int
	// Files counts the files with a target the pass compared.
	Files int
	// Asked are the languages the pass was asked for, and Held those the
	// workspace home or the store holds a translation of.
	Asked, Held []model.LocaleID
	// Compared counts the (file, language) pairs the store or the workspace
	// home holds a translation for, and Current those whose target file
	// already held it, so the pass wrote nothing there.
	Compared, Current int
}

func (s *materializeReport) add(file string, locale model.LocaleID, e editionWrite) {
	s.Left += len(e.left)
	s.Blocks += e.stale.blocks
	if e.stale.unstamped > 0 {
		s.Unstamped = append(s.Unstamped, output.UnstampedDrafts{File: file, Locale: string(locale), Blocks: e.stale.unstamped})
	}
}

// deliverEdition writes the translation of ref into locale from what the
// workspace home keeps of it (keptForFile) and the targets the block store holds
// (materializeEdition), then releases from the workspace home exactly what it
// read there. The release expects the head the delivery read, so an edit to
// the kept edition that lands in between is never released unwritten: the
// delivery reads the edition again and writes it. It returns what was done
// with the translation (materializeEdition), and what the workspace home kept
// that the file now holds.
func (a *App) deliverEdition(ctx, fileCtx context.Context, svc *change.Service, store blockstore.Store, root, recipe, ref string, source, locale model.LocaleID) (editionWrite, *workhome.Held, error) {
	edition := model.EditionKey{Locale: locale}
	recorded := func() (map[string]settledWording, error) {
		return a.settledInFile(ctx, root, recipe, ref, locale)
	}
	wroteAny := false
	for attempt := 0; ; attempt++ {
		held, err := a.keptEdition(ctx, root, ref, edition)
		if err != nil {
			return editionWrite{}, nil, fmt.Errorf("read the %s drafts of %s: %w", locale, ref, err)
		}
		kept, err := a.keptForFile(ctx, root, recipe, ref, edition, held)
		if err != nil {
			return editionWrite{}, nil, err
		}
		done, err := materializeEdition(fileCtx, svc, store, kept, ref, source, locale, recorded)
		if err != nil {
			return editionWrite{wrote: wroteAny}, nil, err
		}
		wroteAny = wroteAny || done.wrote
		done.wrote = wroteAny
		err = a.releaseKept(ctx, root, ref, edition, held, nil, materializeActor, "merge", "")
		if errors.Is(err, workspace.ErrHeadMoved) && attempt < 2 {
			continue
		}
		if err != nil {
			return done, kept, fmt.Errorf("release the %s drafts of %s from the workspace home: %w", locale, ref, err)
		}
		return done, kept, nil
	}
}

// keptBlocksOf is each block's edition a read of the workspace home found,
// nil for none.
func keptBlocksOf(kept *workhome.Held) map[string]model.Edition {
	if kept == nil {
		return nil
	}
	return kept.Blocks
}

// localesWithStoredTargets narrows a materialize pass to the locales the
// workspace home keeps an edition of (kept) or the block store holds a target
// for, preserving the caller's order. One overlay is enough: the question is
// whether the store has anything to say about the locale at all, not how far
// along it is.
func localesWithStoredTargets(ctx context.Context, store blockstore.Store, kept map[model.LocaleID]bool, locales []model.LocaleID) ([]model.LocaleID, error) {
	sess, err := store.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	var out []model.LocaleID
	for _, locale := range locales {
		if kept[model.NormalizeLocale(locale)] {
			out = append(out, locale)
			continue
		}
		for _, oerr := range sess.ListOverlays(blockstore.TargetOverlayKind(locale)) {
			if oerr != nil {
				return nil, oerr
			}
			out = append(out, locale)
			break
		}
	}
	return out, nil
}

// absorbStoreTargets reads the source blocks, applies each block's edition the
// workspace home kept (kept, by block key) or else the stored
// `targets/<locale>` overlay, and writes accepted source+target pairs into
// the project content memory with kapi-merge provenance. It leaves out what the
// merge did not write, and what it wrote for an earlier original (done). Returns
// (new, updated) counts.
func absorbStoreTargets(ctx context.Context, reg *registry.FormatRegistry, root, srcFormat, sourceAbs string, source, target model.LocaleID, store blockstore.Store, kept map[string]model.Edition, done editionWrite, absorber *memoryAbsorber, sourceRel string, formatCfg map[string]any) (int, int, error) {
	// The recipe's configuration for this item, not an unconfigured read: the
	// overlays are addressed by the file-local block id, so a read that splits
	// the document differently pairs each block's source text with another
	// block's translation and writes that into the content memory.
	blocks, _, err := project.ReadSourceBlocks(ctx, reg, root, srcFormat, sourceAbs, source, target, formatCfg)
	if err != nil {
		return 0, 0, err
	}
	sess, err := store.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer sess.Close()
	kind := blockstore.TargetOverlayKind(target)
	newCount, updatedCount := 0, 0
	for _, b := range blocks {
		if !b.Translatable || b.ID == "" {
			continue
		}
		if done.earlier[change.BlockKey(b)] {
			continue
		}
		if ed, ok := kept[change.BlockKey(b)]; ok && model.RunsHaveContent(ed.Runs) {
			// The workspace home held this translation until the delivery
			// that wrote it: what it kept is what was delivered.
			b.SetTargetRuns(target, ed.Runs)
			n, u, aerr := absorber.absorb(ctx, b, source, target, "store", sourceRel, sourceAbs)
			if aerr != nil {
				return newCount, updatedCount, aerr
			}
			newCount += n
			updatedCount += u
			continue
		}
		if done.left[change.BlockKey(b)] {
			continue // the file has edited or approved wording, and not this draft
		}
		o, oerr := sess.GetOverlay(kind, blockstore.OverlayKey(ctx, b.ID, b.SourceText()))
		if oerr != nil {
			// "No target overlay for this block" and "the block store could not
			// be read" are DIFFERENT outcomes and must not share a branch: the
			// first is ordinary pending work, the second loses translations that
			// exist. Conflating them made every absorb report a short count as
			// success, the same shape as #1449, one layer up. ErrNotFound is the
			// documented absence sentinel (core/blockstore); anything else is a
			// read failure and fails the absorb.
			if errors.Is(oerr, blockstore.ErrNotFound) {
				continue
			}
			return newCount, updatedCount, fmt.Errorf("read %s overlay for block %s of %s: %w", kind, blockKey(b), sourceRel, oerr)
		}
		if len(o.Payload) == 0 {
			continue // recorded but empty: nothing to absorb
		}
		// A translation of a source that has changed since is not the
		// translation of this one: the content memory gets no pair of the two.
		// The materialize pass counts it as stale (materializeEdition).
		stale, oaerr := applyCurrentTargetOverlay(b, b, target, o.Payload)
		if oaerr != nil {
			return newCount, updatedCount, oaerr
		}
		if stale != overlayCurrent {
			continue
		}
		n, u, aerr := absorber.absorb(ctx, b, source, target, "store", sourceRel, sourceAbs)
		if aerr != nil {
			return newCount, updatedCount, aerr
		}
		newCount += n
		updatedCount += u
	}
	return newCount, updatedCount, nil
}

type mergeTask struct {
	layout  project.Layout
	ctx     *project.ProjectContext
	input   string
	policy  string
	mem     *memoryAbsorber
	project *project.KapiProject
	// recipe is the project's recipe file, which the change service edits.
	recipe string

	// noRestore disables restoring redacted originals from the batch vault.
	noRestore bool
}

type mergeStats struct {
	Applied       int
	Stale         int
	Skipped       int
	Refused       int
	MemoryNew     int
	MemoryUpdated int
}

func (s *mergeStats) accumulate(o mergeStats) {
	s.Applied += o.Applied
	s.Stale += o.Stale
	s.Skipped += o.Skipped
	s.Refused += o.Refused
	s.MemoryNew += o.MemoryNew
	s.MemoryUpdated += o.MemoryUpdated
}

// MergeOneKpz ingests a bilingual interchange .kpz returned by a translator
// (kind=kapi-interchange, AD-025 §7). It validates the profile and merges the
// target overlays of each source it carries through the change service, as
// kapi merge -i merges an XLIFF or PO file. The revisions the interchange task
// records for each unit serve as their if_match and basis.
func (a *App) MergeOneKpz(cmd Command, kpzInput string) error {
	ctx := cmd.Context()
	pkg, err := LoadWorkspace(kpzInput)
	if err != nil {
		return err
	}
	if pkg.Kind != kpz.KindInterchange {
		return fmt.Errorf("merge: %s is not a bilingual interchange .kpz (kind=%q)", filepath.Base(kpzInput), pkg.Kind)
	}
	if pkg.InterchangeTask == nil {
		return fmt.Errorf("merge: %s has no interchange task metadata", filepath.Base(kpzInput))
	}

	projectPath, err := RequireProjectPath(cmd)
	if err != nil {
		return err
	}
	proj, err := a.LoadProjectInteractive(ctx, projectPath, LoadProjectInteractiveOptions{AssumeYes: a.AssumeYes})
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	pctx := project.NewProjectContext(proj, projectPath)
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return fmt.Errorf("resolve project layout: %w", err)
	}

	targetLocale := model.LocaleID(pkg.InterchangeTask.TargetLocale)
	if targetLocale == "" {
		return errors.New("merge: interchange package has no target locale")
	}
	// The locale is interpolated into the output path as one segment, so a
	// package cannot be allowed to spell it as a path.
	if err := checkPathSegment(string(targetLocale), "merge: package target locale"); err != nil {
		return err
	}
	policy := proj.Defaults.Merge.ResolvedConflictPolicy()

	var tm *projector.Memory
	if !BoolFlag(cmd, "no-memory-update") {
		// Warned, like the two sibling merge paths above: a content memory that
		// failed to open reported `memory_new=0 memory_updated=0`, which reads as
		// "nothing new to learn" rather than "it was never opened", so the
		// leverage is lost for this bundle with no way to tell.
		if w, derr := a.Projector(CmdContext(cmd), layout.Root); derr != nil {
			fmt.Fprintf(os.Stderr, "Warning: merge: open project store: %v (continuing without write-back)\n", derr)
		} else {
			tm = w.With(projector.Origin{By: "merge"}).Memory()
		}
	}
	// A redacted package is merged only with the batch vault its extraction
	// kept in this project, so no placeholder reaches a project file. The
	// check comes before anything is written.
	batch := ""
	if r := pkg.Redaction; r != nil {
		vault := layout.RedactionSidecarPath(r.VaultID)
		if _, err := packageVault(filepath.Base(kpzInput), vault, r.VaultID, projectVaultAdvice); err != nil {
			return err
		}
		batch = r.VaultID
	}

	// One write for the whole package, not one per merged block.
	absorber := a.newMemoryAbsorber(tm)
	task := mergeTask{layout: layout, ctx: pctx, input: kpzInput, policy: policy, mem: absorber, project: proj, recipe: projectPath,
		noRestore: BoolFlag(cmd, "no-restore")}

	var stats mergeStats
	for _, si := range pkg.Sources {
		// The package names which of the project's sources it carries work
		// for, and that name decides the document the merge writes, so it is
		// contained first.
		if _, err := containedJoin(layout.Root, si.SourcePath, "merge: package source path"); err != nil {
			return err
		}
		member := kpz.SourceDir + filepath.Base(si.SourcePath)
		rf := &returnedFile{input: kpzInput, doc: si.SourcePath, locale: targetLocale, reference: "kpz", sourceHash: si.ContentHash, batch: batch, redactedPackage: batch != ""}
		for _, ov := range pkg.Overlays {
			if blockstore.CanonicalOverlayKind(ov.Kind) != blockstore.TargetOverlayKind(targetLocale) || (ov.Source != "" && ov.Source != member) {
				continue
			}
			// The block carries no source here, so the overlay's source stamp
			// has nothing to be compared with, and this path applies every
			// overlay as it is. The rule that a stamp naming another source is
			// stale (blockstore.TargetOverlay.StaleFor) is kept by the revisions
			// instead: mergeReturned counts a unit as stale when its basis, or
			// for a unit with none the content hash the package records for
			// the file, names a source the project no longer holds.
			b := &model.Block{ID: ov.BlockHash}
			if err := applyTargetOverlay(b, targetLocale, ov.Payload); err != nil {
				return err
			}
			if rev, ok := pkg.InterchangeTask.Revisions[ov.BlockHash]; ok {
				stampUnitRevision(b, unitRevision{IfMatch: rev.IfMatch, Basis: rev.Basis})
			}
			rf.blocks = append(rf.blocks, b)
		}
		s, _, err := a.mergeReturned(ctx, task, rf)
		if err != nil {
			return err
		}
		stats.accumulate(s)
	}

	if ferr := absorber.flush(ctx); ferr != nil {
		fmt.Fprintf(os.Stderr, "Warning: merge: record %s in the project content memory: %v (the merged files were written)\n",
			filepath.Base(kpzInput), ferr)
	}
	fmt.Fprintf(cmd.OutOrStdout(),
		"Merged %s → %s: %s\n", filepath.Base(kpzInput), targetLocale, stats.summary(policy))
	return nil
}

// summary is the counts of a merge as its report prints them: refused only
// when a unit was refused.
func (s mergeStats) summary(policy string) string {
	refused := ""
	if s.Refused > 0 {
		refused = fmt.Sprintf(" refused=%d", s.Refused)
	}
	return fmt.Sprintf("applied=%d stale=%d skipped=%d%s memory_new=%d memory_updated=%d (conflict_policy=%s)",
		s.Applied, s.Stale, s.Skipped, refused, s.MemoryNew, s.MemoryUpdated, policy)
}

// BoolFlag reads a bool flag, defaulting to false on error.
func BoolFlag(cmd Command, name string) bool {
	v, _ := cmd.Flags().GetBool(name)
	return v
}

// mergeOne merges a single returned XLIFF or PO file.
func (a *App) mergeOne(ctx context.Context, task mergeTask) (mergeStats, error) {
	var rf *returnedFile
	var err error
	switch ext := format.Ext(task.input); ext {
	case ".xliff", ".xlf":
		var targets []model.LocaleID
		if task.project != nil {
			targets = task.project.Defaults.TargetLanguages
		}
		rf, err = readReturnedXLIFF(ctx, task.layout.Root, task.input, targets)
	case ".po":
		if rf, err = readReturnedPO(task.layout.Root, task.input); err == nil {
			err = settlePOLanguage(task, rf)
		}
	default:
		return mergeStats{}, fmt.Errorf("merge: unsupported input extension %q (supported: .xliff, .xlf, .po)", ext)
	}
	if err != nil {
		return mergeStats{}, err
	}
	stats, _, err := a.mergeReturned(ctx, task, rf)
	return stats, err
}

// readReturnedXLIFF reads a returned XLIFF 2 file: the source it translates
// from its kapi source-file note, the language of its translations from its
// trgLang, in the spelling of targets, the project's languages, and a block per
// unit with the revisions its metadata carries. A file beneath root is read
// through it (rootpath.Open).
func readReturnedXLIFF(ctx context.Context, root, path string, targets []model.LocaleID) (*returnedFile, error) {
	reader := xliff2.NewReader()
	f, err := rootpath.Open(root, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	named, err := format.NamedTranslationLanguages(reader, &model.RawDocument{URI: path, Reader: io.NopCloser(f), FormatID: "xliff2"})
	if err != nil {
		return nil, fmt.Errorf("merge: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("merge: read %s: %w", path, err)
	}
	doc := &model.RawDocument{URI: path, Reader: f, FormatID: "xliff2"}
	for _, l := range named {
		doc.TargetLocale = projectSpelling(targets, l)
	}
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		return nil, fmt.Errorf("xliff2 open: %w", err)
	}
	defer reader.Close()
	var layer *model.Layer
	var blocks []*model.Block
	for res := range reader.Read(ctx) {
		if res.Error != nil {
			return nil, fmt.Errorf("xliff2 read: %w", res.Error)
		}
		switch res.Part.Type {
		case model.PartLayerStart:
			if l, ok := res.Part.Resource.(*model.Layer); ok && layer == nil {
				layer = l
			}
		case model.PartBlock:
			if b, ok := res.Part.Resource.(*model.Block); ok {
				blocks = append(blocks, b)
			}
		}
	}
	srcRel := xliff2.FilePropertyFromLayer(layer, xliff2.FileNoteCategoryKapi, xliff2.FileNoteIDSourceFile)
	if srcRel == "" {
		return nil, fmt.Errorf("merge: %s has no source file. Was it produced by kapi extract?", path)
	}
	locale := model.LocaleID("")
	if layer != nil {
		locale = model.LocaleID(strings.TrimSpace(layer.Properties["target-language"]))
	}
	if locale == "" {
		return nil, fmt.Errorf("merge: %s has no target language (trgLang)", path)
	}
	if format.SameLanguage(doc.TargetLocale, locale) {
		locale = doc.TargetLocale
	}
	return &returnedFile{
		input: path, doc: srcRel, locale: locale,
		batch:      xliff2.BatchIDFromLayer(layer),
		sourceHash: xliff2.FilePropertyFromLayer(layer, xliff2.FileNoteCategoryKapi, xliff2.FileNoteIDSourceHash),
		blocks:     blocks,
	}, nil
}

// readReturnedPO reads a returned PO file: the source it translates from its
// kapi-source-file comment, the language of its translations from its
// header, and a block per entry with the revisions its comments carry. An
// entry with no kapi-block comment cannot be matched to a block and is read
// with no translation, so the merge skips it.
func readReturnedPO(root, path string) (*returnedFile, error) {
	po, err := readPOForMergeIn(root, path)
	if err != nil {
		return nil, fmt.Errorf("po read: %w", err)
	}
	if po.SourceFile == "" {
		return nil, fmt.Errorf("merge: %s has no kapi-source-file comment. Was it produced by kapi extract?", path)
	}
	if po.Language == "" {
		return nil, fmt.Errorf("merge: %s has no language in its header", path)
	}
	locale := model.LocaleID(po.Language)
	rf := &returnedFile{input: path, doc: po.SourceFile, locale: locale, batch: po.BatchID, sourceHash: po.SourceHash, plainSource: true}
	for _, mb := range po.Blocks {
		b := &model.Block{ID: mb.BlockID}
		b.SetSourceText(mb.MsgID)
		if mb.BlockID != "" && mb.MsgStr != "" {
			b.SetTargetText(locale, mb.MsgStr)
		}
		if mb.IfMatch != "" || mb.Basis != "" {
			stampUnitRevision(b, unitRevision{IfMatch: mb.IfMatch, Basis: mb.Basis})
		}
		rf.blocks = append(rf.blocks, b)
	}
	return rf, nil
}

// projectSpelling is the project's name for the language of a returned file:
// the same name, or another one for the same language, as de is for the de-DE
// a translator's editor wrote. It is empty for a language that is none of the
// project's targets.
func projectSpelling(targets []model.LocaleID, named model.LocaleID) model.LocaleID {
	same := model.LocaleID("")
	for _, t := range targets {
		if model.NormalizeLocale(t) == model.NormalizeLocale(named) {
			return t
		}
		if same.IsEmpty() && format.SameLanguage(t, named) {
			same = t
		}
	}
	return same
}

// settlePOLanguage settles the language of a returned PO file's
// translations. Its header names it, and the merge takes the recipe's
// spelling of that language. A header that names none of the recipe's target
// languages (an editor rewrote it) gives way to the extraction pair that
// wrote the file, found by the name extract gave it in the batch's manifest;
// with no such pair the merge is refused.
func settlePOLanguage(task mergeTask, rf *returnedFile) error {
	if task.project == nil || len(task.project.Defaults.TargetLanguages) == 0 {
		return nil
	}
	targets := task.project.Defaults.TargetLanguages
	settled := projectSpelling(targets, rf.locale)
	if settled == "" && rf.batch != "" {
		if m, err := project.LoadExtractionManifest(task.layout, rf.batch); err == nil {
			src := project.ResolvedFile{Relative: filepath.FromSlash(rf.doc)}
			for _, p := range m.Pairs {
				if bilingualOutputName(src, task.ctx.SourceLocale, p.TargetLocale, extractFormatPO) == filepath.Base(rf.input) {
					settled = p.TargetLocale
				}
			}
		}
	}
	if settled == "" {
		names := make([]string, len(targets))
		for i, t := range targets {
			names[i] = string(t)
		}
		return fmt.Errorf("merge: %s has the language %q, which is none of the project's target languages (%s), and no extraction in this project wrote it",
			filepath.Base(rf.input), rf.locale, strings.Join(names, ", "))
	}
	if settled != rf.locale {
		for _, b := range rf.blocks {
			if t, ok := b.TargetEdition(rf.locale); ok {
				runs := t.Runs
				b.RemoveEdition(model.EditionKey{Locale: rf.locale})
				b.SetTargetRuns(settled, runs)
			}
		}
		rf.locale = settled
	}
	return nil
}

// detectSourceFormat picks the format for a source path: the format the
// claiming content item declares, or detection when it declares none. The
// claim is project.KapiProject.ItemForPath, the same rule content resolution
// applies, so a later item's explicit format is never read into a file an
// earlier item claimed.
func detectSourceFormat(reg *registry.FormatRegistry, ctx *project.ProjectContext, rel, abs string) string {
	if ctx != nil && ctx.Project != nil {
		if item, _, ok := ctx.Project.ItemForPath(rel); ok && item.Format != nil && item.Format.Name != "" {
			return item.Format.Name
		}
	}
	return ctx.DetectFormat(reg, abs)
}

// resolveMergeOutputPath returns the path to write the merged target
// source to. Falls back to a sensible default next to the source when
// the recipe does not declare a target template.
//
// Two inputs decide the destination and they carry different trust. The target
// template comes from the LOCAL recipe, the project owner's own file, so an
// absolute template stays a supported way to write outside the tree. The source
// path may come from a package, and it feeds both the default layout and the
// template's {path}/{filename} substitutions, so it is contained first: a
// package may only name a source inside the project it is merged into.
func resolveMergeOutputPath(entry *project.ExtractionFile, proj *project.KapiProject, root string, locale model.LocaleID) (string, error) {
	if _, err := containedJoin(root, entry.Source, "merge: source path"); err != nil {
		return "", err
	}
	if err := checkPathSegment(string(locale), "merge: target locale"); err != nil {
		return "", err
	}
	// The content item that claims entry.Source decides the destination; one
	// that declares no target falls through to the default below. The target
	// template supports {lang}, {path}, {filename}, {basename}, and the legacy
	// bare `*`, see project.ResolveTargetPath.
	if proj != nil {
		if item, _, ok := proj.ItemForPath(entry.Source); ok && item.Target != "" {
			tmpl, err := project.ResolveTargetPathIn(item.Path, item.Base, item.Target, entry.Source, string(locale), proj.Defaults.LocaleFormat)
			if err != nil {
				return "", fmt.Errorf("%s: %w", entry.Source, err)
			}
			if !filepath.IsAbs(tmpl) {
				tmpl = filepath.Join(root, tmpl)
			}
			if err := project.CheckTargetInside(root, tmpl); err != nil {
				return "", fmt.Errorf("%s: %w", entry.Source, err)
			}
			return tmpl, nil
		}
	}
	// Default: <source-dir>/<locale>/<basename>
	base := filepath.Base(entry.Source)
	out := filepath.Join(root, filepath.Dir(entry.Source), string(locale), base)
	if err := project.CheckTargetInside(root, out); err != nil {
		return "", fmt.Errorf("%s: %w", entry.Source, err)
	}
	return out, nil
}

// memoryAbsorber stages merged source/target pairs with kapi-merge provenance
// and writes them in one transaction at the end of the run. Batching reduces
// contention from repeated small write transactions.
//
// The bulk path skips per-row FTS5 maintenance and rebuilds search and fuzzy
// indexes afterward. This scans tm_variants even for a small merge, but avoids
// holding the writer throughout file processing.
//
// Write errors are returned for callers to report. They do not invalidate the
// merged files. The absorber is used by the sequential merge loop and is not
// safe for concurrent use.
type memoryAbsorber struct {
	app     *App
	tm      *projector.Memory
	entries []memory.Entry
	// staged maps an entry id to its position in entries. Entry ids are
	// content-derived, so one string merged from two files, or the same source
	// merged for a second target locale, is one entry, and the bulk path would
	// otherwise carry it twice.
	staged map[string]int
	// origins are the merge origins to record on entries the store already
	// holds for a merged pair, keyed by entry id and origin key. They are
	// applied at flush against each entry as the store holds it then.
	origins map[[2]string]projector.OriginAdd
}

// newMemoryAbsorber returns an absorber over tm, or nil when there is no
// content memory to write to, every call site already guards on nil, which is
// the "--no-memory-update, or the store would not open" case.
func (a *App) newMemoryAbsorber(tm *projector.Memory) *memoryAbsorber {
	if tm == nil {
		return nil
	}
	return &memoryAbsorber{app: a, tm: tm, staged: map[string]int{}, origins: map[[2]string]projector.OriginAdd{}}
}

// absorb stages one merged block. The new/updated split is decided here, while
// the store still reflects the run's starting state, a read, so it takes no
// write lock.
func (m *memoryAbsorber) absorb(ctx context.Context, block *model.Block, source, target model.LocaleID, batchID, sourceRel, xliffPath string) (newCount, updatedCount int, err error) {
	if m == nil {
		return 0, 0, nil
	}
	entry, ok := mergeMemoryEntry(block, source, target, batchID, sourceRel, xliffPath)
	if !ok {
		return 0, 0, nil
	}
	if i, staged := m.staged[entry.ID]; staged {
		// A second target locale for the same source teaches another variant of
		// the entry already staged, not a competing entry: fold it in so the one
		// write carries every locale this run learned. The counts stay per
		// entry, so the fold adds neither a new nor an updated one.
		maps.Copy(m.entries[i].Variants, entry.Variants)
		return 0, 0, nil
	}
	// One translation is one entry. When the store already holds this source
	// and target under another entry (the record absorber's, an import's), the
	// merge is recorded as one more origin on that entry rather than as a
	// second entry with the same pair.
	holder, found, herr := m.samePair(ctx, entry, source, target)
	if herr != nil {
		return 0, 0, herr
	}
	if found {
		// Only the origin and its properties are recorded, at flush, as a
		// write the store applies to the entry as it holds it then. A copy of
		// the entry read now would put back anything written to it in between.
		origin := entry.Origins[0]
		key := [2]string{holder.ID, origin.Key}
		if _, pending := m.origins[key]; pending || carriesMergeOrigin(holder, origin, entry.Properties) {
			return 0, 0, nil
		}
		m.origins[key] = projector.OriginAdd{EntryID: holder.ID, Origin: origin, Properties: entry.Properties}
		return 0, 1, nil
	}
	stored, existed, gerr := m.tm.GetEntry(ctx, entry.ID)
	if gerr != nil {
		return 0, 0, fmt.Errorf("read content-memory entry %s: %w", entry.ID, gerr)
	}
	if existed && storedRuns(stored.Variant(source)) == storedRuns(entry.Variant(source)) &&
		storedRuns(stored.Variant(target)) == storedRuns(entry.Variant(target)) {
		// The store already holds this pair: there is nothing to learn, and
		// writing it again would add an operation to the workspace log on
		// every run over an unchanged project.
		return 0, 0, nil
	}
	m.staged[entry.ID] = len(m.entries)
	m.entries = append(m.entries, entry)
	if existed {
		return 0, 1, nil
	}
	return 1, 0, nil
}

// samePair returns the entry the store already holds for entry's source and
// target under another id. It reports found=false when no such entry exists,
// and when the store holds entry's own id, which the merge then updates. The
// targets are compared as run sequences, inline codes included, with only the
// Unicode normalization the store applies to text: a target that differs in
// whitespace or in a code is another translation.
func (m *memoryAbsorber) samePair(ctx context.Context, entry memory.Entry, source, target model.LocaleID) (memory.Entry, bool, error) {
	held, err := m.tm.FullScoreEntries(ctx, entry.Variants[source], source)
	if err != nil {
		return memory.Entry{}, false, fmt.Errorf("read content-memory entries for %s: %w", entry.ID, err)
	}
	want := storedRuns(entry.Variant(target))
	var pair *memory.Entry
	for i := range held {
		e := &held[i]
		if e.ID == entry.ID {
			return memory.Entry{}, false, nil
		}
		if pair == nil && e.HasLocale(target) && storedRuns(e.Variant(target)) == want {
			pair = e
		}
	}
	if pair == nil {
		return memory.Entry{}, false, nil
	}
	return *pair, true, nil
}

// storedRuns renders a run sequence as the store's bundle form keeps it, with
// its text in Unicode NFC, so two sequences compare equal exactly when the
// store would hold the same target for both.
func storedRuns(runs []model.Run) string {
	f := kmb.FromModel([]memory.Entry{{ID: "x", Variants: map[model.LocaleID][]model.Run{"x": runs}}}, nil)
	b, err := json.Marshal(f.Entries[0].Variants)
	if err != nil {
		return ""
	}
	return norm.NFC.String(string(b))
}

// carriesMergeOrigin reports whether e already carries origin, apart from the
// instant it was added, with every one of the properties set.
func carriesMergeOrigin(e memory.Entry, origin memory.Origin, properties map[string]string) bool {
	for k, v := range properties {
		if e.Properties[k] != v {
			return false
		}
	}
	for _, o := range e.Origins {
		if !o.Records(origin) {
			continue
		}
		o.AddedAt = origin.AddedAt
		return o == origin
	}
	return false
}

// flush writes everything the run learned, then repopulates the search and
// fuzzy indexes the bulk path skipped. A run that learned nothing writes
// nothing, including no rebuild.
func (m *memoryAbsorber) flush(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if len(m.origins) > 0 {
		adds := make([]projector.OriginAdd, 0, len(m.origins))
		for _, add := range m.origins {
			adds = append(adds, add)
		}
		slices.SortFunc(adds, func(a, b projector.OriginAdd) int {
			return cmp.Or(strings.Compare(a.EntryID, b.EntryID), strings.Compare(a.Origin.Key, b.Origin.Key))
		})
		if err := m.tm.AddOrigins(ctx, adds); err != nil {
			return fmt.Errorf("record %d merge origin(s): %w", len(adds), err)
		}
		m.origins = map[[2]string]projector.OriginAdd{}
	}
	if len(m.entries) == 0 {
		return nil
	}
	if err := m.tm.BulkAddWithStream(ctx, m.entries, ""); err != nil {
		return fmt.Errorf("record %d content-memory entr%s: %w",
			len(m.entries), map[bool]string{true: "y", false: "ies"}[len(m.entries) == 1], err)
	}
	m.entries, m.staged = nil, map[string]int{}
	m.app.RebuildMemorySearchIndexes(ctx, m.tm)
	return nil
}

// mergeMemoryEntry builds the content-memory entry a merged block teaches, or
// reports ok=false when the block carries no translatable pair.
func mergeMemoryEntry(block *model.Block, source, target model.LocaleID, batchID, sourceRel, xliffPath string) (memory.Entry, bool) {
	srcText := block.SourceText()
	tgtText := block.TargetText(target)
	if srcText == "" || tgtText == "" {
		return memory.Entry{}, false
	}
	// The entry keeps the runs, inline codes included, as the record absorber
	// does, so the two find each other's entries for the same unit.
	srcRuns := model.CloneRuns(block.SourceRuns())
	tgtRuns := model.CloneRuns(block.TargetRuns(target))
	// block.Identity can be nil on blocks built by readers that don't
	// compute content hashes eagerly; fall back to hashing the source
	// text so the TU id is still deterministic.
	contentHash := ""
	if block.Identity != nil {
		contentHash = block.Identity.ContentHash
	}
	if contentHash == "" {
		contentHash = model.ComputeContentHash(srcText)
	}
	now := time.Now().UTC()
	entry := memory.Entry{
		ID: fmt.Sprintf("merge:%s:%s", batchID, contentHash),
		Variants: map[model.LocaleID][]model.Run{
			source: srcRuns,
			target: tgtRuns,
		},
		HintSrcLang: source,
		Origins: []memory.Origin{{
			Source:    "merge",
			Key:       sourceRel,
			Reference: batchID,
			AddedAt:   now,
			AddedBy:   "kapi-merge",
		}},
		Properties: map[string]string{
			"kapi-merge:xliff-original":     filepath.Base(xliffPath),
			"kapi-merge:block-content-hash": contentHash,
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	return entry, true
}

// bilingualReturnExts are the bilingual file extensions a directory argument
// contributes to `kapi merge`. A returned-translation directory routinely also
// holds notes, zips and the translator's scratch files, so a bare directory
// means "the bilingual files in here", not "everything in here".
var bilingualReturnExts = map[string]bool{".xliff": true, ".xlf": true, ".po": true}

// expandMergeInputs turns a mixed list of files/globs/dirs into a flat,
// de-duplicated list of regular files, relative to the project root. Globs and
// directories expand through the shared resolver (inputs.go), so `**` recurses
// here exactly as it does for every other command; a directory argument is
// additionally narrowed to the bilingual extensions merge can actually read.
func expandMergeInputs(inputs []string, root string) ([]string, error) {
	seen := make(map[string]bool)
	var out []string
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}

	for _, in := range inputs {
		abs := in
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(root, in)
		}
		info, err := statThrough(root, abs)
		if _, escaped := errors.AsType[*rootpath.EscapeError](err); escaped {
			return nil, fmt.Errorf("merge: %w", err)
		}
		if err == nil && info.IsDir() {
			walked, werr := walkDirFiles(abs)
			if werr != nil {
				return nil, fmt.Errorf("merge: %w", werr)
			}
			for _, p := range walked {
				if bilingualReturnExts[format.Ext(p)] {
					add(p)
				}
			}
			continue
		}
		// A glob or a plain path: the shared expander handles both. A pattern
		// that matches nothing contributes nothing, and merge reports the
		// empty result itself.
		matches, err := expandArgs([]string{abs}, InputOptions{})
		if err != nil {
			return nil, fmt.Errorf("merge: %w", err)
		}
		for _, m := range matches {
			add(m)
		}
	}
	return out, nil
}

// hasAnyText reports whether runs hold text, in the sequence or in any
// plural form or select case, so a translation that is a plural alone is not
// taken for an empty one.
func hasAnyText(runs []model.Run) bool {
	for _, text := range runTexts(runs) {
		if strings.TrimSpace(text) != "" {
			return true
		}
	}
	return false
}

func relOrAbs(root, abs string) string {
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return abs
	}
	return rel
}
