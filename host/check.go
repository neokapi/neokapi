package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/comment"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/termtext"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/terms"
)

// checkReport wraps the canonical, platform-agnostic core/check.Report so the
// CLI can render it as a human table while --json emits the Report verbatim (the
// embedded struct's fields are promoted, so the JSON IS the Report). It is the
// unit an AI assistant or CI reads, fixes, and re-runs against, like a test
// runner's report.
type checkReport struct {
	check.Report
	// limit is how many rows the text form lists before it prints the
	// summary form instead (check_summary.go). Zero lists every row.
	limit int
}

// FormatText renders the report as a human-readable summary.
func (r checkReport) FormatText(w io.Writer) error {
	if r.checkSummarized() {
		return r.formatSummary(w)
	}
	renderFindingsTable(w, r.Findings)
	r.writeVerdict(w)
	if r.Execution != nil {
		writeCoverage(w, r.Execution.Analyzers)
		writePartOfSpeech(w, r.Execution.PartOfSpeech)
	}
	if r.Scope != nil {
		writeScope(w, r.Scope)
	}
	for _, reason := range r.DidNotRun {
		fmt.Fprintf(w, "  did not run: %s\n", termtext.Plain(reason, 0))
	}
	r.writeNoContent(w, len(r.Target.NoContent))
	if r.Execution != nil {
		for _, scope := range r.Execution.Contexts {
			writeCheckContext(w, scope)
		}
	}
	writeWarnings(w, r.Warnings)
	return nil
}

// writeVerdict writes the verdict line with the counts and score, and the
// sentence naming why a check did not run.
func (r checkReport) writeVerdict(w io.Writer) {
	s := output.NewTable(w).Styles()
	verdict := s.Success.Render("PASS")
	switch r.Verdict {
	case check.VerdictFailed:
		verdict = s.Error.Render("FAIL")
	case check.VerdictDidNotRun:
		verdict = s.Warn.Render("DID NOT RUN")
	}
	fmt.Fprintf(w, "%s configured checks: ", verdict)
	writeFindingsCounts(w, r.Summary)
	if r.Verdict == check.VerdictDidNotRun {
		writeDidNotRun(w, r.DidNotRunCause, r.DidNotRunSummary())
	}
}

// writeNoContent names up to limit files the check read and found no text in.
// A check of such files alone names them as the reason it did not run.
func (r checkReport) writeNoContent(w io.Writer, limit int) {
	if r.Verdict == check.VerdictDidNotRun && r.DidNotRunCause == check.CauseNothingToCheck {
		return
	}
	writeNoContent(w, r.Target.NoContent, limit)
}

// writeNoContent names up to limit files a check found no text in, one a line.
func writeNoContent(w io.Writer, files []check.NoContentFile, limit int) {
	shown := files[:min(len(files), limit)]
	for _, f := range shown {
		fmt.Fprintf(w, "  no content: %s\n", termtext.Plain(f.String(), 0))
	}
	if rest := len(files) - len(shown); rest > 0 {
		fmt.Fprintf(w, "  and %s with no content\n", pluralUnit(rest, "more file", "more files"))
	}
}

// writeCoverage renders one line on how far the analyzers got.
//
// It counts the analyzer runs that completed and names the analyzers that were
// requested and did not run, with the reason the first such run gave. An
// analyzer nobody asked for (not_requested), or one the configuration gives no
// rule for this input (not_applicable), is left out: naming it would read as a
// gap in the check when nothing was asked of it. The score caveat follows only
// when a requested analyzer did not run, because only then is the score
// computed over less than was asked for.
func writeCoverage(w io.Writer, runs []check.AnalyzerExecution) {
	completed, invalid := 0, 0
	var notRun []string
	reasons := map[string]string{}
	for _, run := range runs {
		switch run.Status {
		case check.AnalyzerPassed, check.AnalyzerFindings:
			completed++
		case check.AnalyzerInvalid:
			invalid++
		case check.AnalyzerNotRequested, check.AnalyzerNotApplicable:
		default:
			if _, seen := reasons[run.ID]; !seen {
				notRun = append(notRun, run.ID)
				reasons[run.ID] = strings.TrimSuffix(strings.TrimSpace(run.Reason), ".")
			}
		}
	}
	fmt.Fprintf(w, "  Coverage: %s completed", pluralUnit(completed, "analyzer run", "analyzer runs"))
	if invalid > 0 {
		fmt.Fprintf(w, ", %d missed a canary", invalid)
	}
	if len(notRun) == 0 {
		fmt.Fprintln(w, ".")
		return
	}
	named := make([]string, len(notRun))
	for i, id := range notRun {
		named[i] = id
		if reason := reasons[id]; reason != "" {
			named[i] += " (" + reason + ")"
		}
	}
	fmt.Fprintf(w, "; requested and not run: %s. Score covers reported findings only.\n", strings.Join(named, ", "))
}

// writeScope lists every file a diff named and what the check did with it.
func writeScope(w io.Writer, s *check.Scope) {
	checked, blocks := 0, 0
	for _, f := range s.Files {
		if f.Status == check.ScopeChecked {
			checked++
		}
		blocks += len(f.Blocks)
	}
	fmt.Fprintf(w, "  Diff scope (%s): %d file(s) changed, %d checked, %d block(s)\n", termtext.Path(DisplayName(s.Diff)), len(s.Files), checked, blocks)
	for _, f := range s.Files {
		status := strings.ReplaceAll(string(f.Status), "_", " ")
		name, reason := termtext.Path(f.Path), termtext.Plain(f.Reason, 0)
		switch {
		case f.Status == check.ScopeChecked:
			fmt.Fprintf(w, "    %s: %s, %d block(s)\n", name, status, len(f.Blocks))
		case reason != "" && len(f.Blocks) > 0:
			fmt.Fprintf(w, "    %s: %s, %d block(s) checked (%s)\n", name, status, len(f.Blocks), reason)
		case reason != "":
			fmt.Fprintf(w, "    %s: %s (%s)\n", name, status, reason)
		default:
			fmt.Fprintf(w, "    %s: %s\n", name, status)
		}
	}
}

// writeCheckContext displays effective selection independently of the verdict.
func writeCheckContext(w io.Writer, scope check.CheckContext) {
	input := termtext.Path(scope.File)
	if input == "" {
		input = "draft"
	}
	if scope.ContextPath != "" {
		input += " for " + termtext.Path(scope.ContextPath)
	}
	voice := "none"
	if scope.Voice.Applied {
		voice = scope.Voice.Name
	}
	line := fmt.Sprintf("Context: %s; voice %s (%s)", input, voice, scope.Voice.Selection)
	if scope.Voice.Profile != "" {
		line += "; profile " + scope.Voice.Profile
	}
	if scope.Voice.Channel != "" {
		line += "; channel " + scope.Voice.Channel
	}
	if scope.Voice.Source != "" {
		line += "; source " + scope.Voice.Source
	}
	terms := "none loaded"
	if scope.TermsApplied {
		terms = "loaded"
	}
	// The names come from outside, so none of them starts a line of its own.
	fmt.Fprintf(w, "  %s\n", termtext.Plain(line+"; terms "+terms, 0))
}

// writeFindingsCounts writes the roll-up line shared by `kapi check` (after
// its PASS/FAIL verdict) and a `kapi exec <check>` run: failing findings
// first, then the ones that only report, then the score beside them.
func writeFindingsCounts(w io.Writer, s check.Summary) {
	fmt.Fprintf(w, "%d failing, %d reported · score %d/100\n", s.Failing, s.Reporting, s.Score)
}

// writeDidNotRun writes the sentence that names why a check did not run. The
// causes share an exit code, so the sentence is what tells a broken checker
// from an empty scope.
func writeDidNotRun(w io.Writer, cause, summary string) {
	s := output.NewTable(w).Styles()
	sentence := s.Warn.Render("Did not run: " + summary + ".")
	if cause == check.CauseCheckerInvalid {
		sentence = s.Error.Render("Did not run: " + summary + ".")
	}
	fmt.Fprintf(w, "  %s (%s)\n", sentence, cause)
}

// renderFindingsTable writes the outcome/rule/location/message table shared by
// `kapi check` and the findings a `kapi exec <check>` run reports, so the two
// read identically. An assistant that learned one has learned the other.
func renderFindingsTable(w io.Writer, diags []check.Diagnostic) {
	t := output.NewTable(w).Accent(1).Headers("outcome", "rule", "location", "message")
	s := t.Styles()
	for _, d := range diags {
		loc := termtext.Plain(d.Location.Block, 0)
		if d.Location.File != "" {
			loc = termtext.Path(d.Location.File) + ":" + loc
		}
		if l := d.Location.Lines; l != nil {
			loc += fmt.Sprintf(" L%d", l.First)
			if l.Last != l.First {
				loc += fmt.Sprintf("-%d", l.Last)
			}
		}
		t.Row(outcomeCell(s, d.Fails), d.Rule, s.Dim(loc), termtext.Plain(d.Message, 0))
		if d.Suggestion != "" {
			t.Row("", "", "", s.Muted.Render("↳ "+termtext.Plain(d.Suggestion, 0)))
		}
	}
	t.Render()
	if len(diags) == 0 {
		fmt.Fprintln(w, "  No findings.")
	}
	fmt.Fprintln(w)
}

func (a *App) RunCheck(cmd Command, args []string) error {
	prog := a.StartProgress(cmd, "reading the project")
	defer prog.Done()
	// One command lists the folders for context files once, however many
	// times it loads the recipe.
	defer project.HoldContextDiscovery()()
	if ship, _ := cmd.Flags().GetBool("ship"); ship {
		return a.runShipCheck(cmd, args)
	}
	report, err := a.ComputeCheck(cmd, args)
	if err != nil {
		return err
	}
	prog.Done()
	a.noteWholeCheck(cmd, args, report)
	if err := output.Print(cmd, checkReport{Report: report, limit: output.TextLimit(cmd)}); err != nil {
		return err
	}
	switch report.Verdict {
	case check.VerdictDidNotRun:
		// --no-fail governs what the findings do to the exit code. A check that
		// did not run has no findings to read, so it does not apply.
		return fmt.Errorf("%w: %s (%s): %s", ErrCheckNotRun, report.DidNotRunSummary(), report.DidNotRunCause, strings.Join(report.DidNotRun, "; "))
	case check.VerdictFailed:
		if noFail, _ := cmd.Flags().GetBool("no-fail"); noFail {
			return nil
		}
		return ErrQualityGate
	}
	return nil
}

// checkProjectSources resolves what a bare `kapi check` checks: every source
// file the project declares as content. It is the same resolution the ship gate
// and the voice gate use (projectSourceFiles), so "check my content" means the
// same set of files whichever bar you hold it to.
//
// Outside a project there is nothing to expand to, so the file requirement
// stands, and its error says how to satisfy it.
func (a *App) checkProjectSources(cmd Command) ([]string, error) {
	projectPath, err := ResolveProjectPath(cmd)
	if err != nil {
		return nil, err
	}
	if projectPath == "" {
		return nil, errors.New("at least one file is required, or run inside a kapi project to check its declared content")
	}
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	files, err := a.checkProjectSourcesBound(cmd, proj, filepath.Dir(projectPath))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s declares no content to check. Add some with `kapi add <glob>`", DisplayName(projectPath))
	}
	// The content resolver returns absolute paths; findings should read the way
	// the user would type them, like the ones from a named file do.
	if cwd, cerr := os.Getwd(); cerr == nil {
		for i, f := range files {
			files[i] = checkSpelling(cwd, f)
		}
	}
	return files, nil
}

// checkProjectSourcesBound lists the project's source files. When it resolves
// them itself, it binds each file's format from the same resolution, so the
// check does not resolve the project's content a second time to bind them.
func (a *App) checkProjectSourcesBound(cmd Command, proj *project.KapiProject, root string) ([]string, error) {
	ctx := CmdContext(cmd)
	if rs, ok := ctx.Value(resolvedSourcesKey{}).(*resolvedSources); ok && rs.root == root {
		return slices.Clone(rs.files), nil
	}
	pctx := project.NewProjectContext(proj, filepath.Join(root, "x.kapi"))
	resolved, err := pctx.ResolveContent(a.FormatReg)
	if err != nil {
		return nil, err
	}
	if _, bound := ctx.Value(checkFormatsKey{}).(*checkFormats); !bound && a.FormatFlag == "" {
		useCheckFormats(cmd, a.checkFormatsFrom(proj, pctx.ProjectDir, resolved))
	}
	return sourcePaths(resolved), nil
}

// checkSpelling is how a check of the whole project names the source file at
// abs: relative to the working directory cwd when it sits beneath it.
func checkSpelling(cwd, abs string) string {
	if rel, err := filepath.Rel(cwd, abs); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return abs
}

// applyProjectSourceLang adopts the project's declared source language when the
// caller did not name one. Best-effort: no project, or one that will not load,
// leaves the resolved language as it stands. That is the file-only shape, which
// has no project language to adopt.
func (a *App) applyProjectSourceLang(cmd Command) {
	if cmd == nil {
		return
	}
	path, err := ResolveProjectPath(cmd)
	if err != nil || path == "" {
		return
	}
	proj, err := project.LoadWithOptions(path, project.LoadOptions{SkipRequiresCheck: true, SkipContextFiles: true})
	if err != nil {
		return
	}
	a.ResolveSourceLang(proj.Defaults.SourceLanguage)
	a.ResolveEncoding(proj.Defaults.Encoding)
}

// runShipCheck is `kapi check --ship`, the project gate mode and the only way
// to run the project gates. It routes through the shared
// verify engine (RunVerify/computeVerify), which the Stop hook also drives, so a
// release gate and the hook evaluate a project identically. Flag defaults that
// differ between the file checkset and the project gates are mapped here: an
// untouched --source-lang defers to the project's source_language.
func (a *App) runShipCheck(cmd Command, args []string) error {
	if !cmd.Flags().Changed("source-lang") {
		// computeVerify treats "" as "use the project's source_language"; the
		// check flag's static default ("en") would otherwise override it.
		_ = cmd.Flags().Set("source-lang", "")
	}
	return a.RunVerify(cmd, args)
}

// ComputeCheck runs the configured checkset over the input file(s) and assembles
// the canonical Report. It is shared by the CLI and the MCP check tools so a CI
// gate and an assistant loop read the same findings and gate; timings vary.
func (a *App) ComputeCheck(cmd Command, args []string) (check.Report, error) {
	return a.computeCheck(cmd, args, checkRequest{})
}

// ComputeDeclaredCheck is ComputeCheck over files the project declares, each
// read as a check of the whole project reads it: a file declared for its
// comments alone has only its comments checked. A check of the same files by
// name reads their values too.
func (a *App) ComputeDeclaredCheck(cmd Command, files []string) (check.Report, error) {
	return a.computeCheck(cmd, files, checkRequest{declared: true})
}

// computeCheck is ComputeCheck, with req saying whether the files named are the
// project's declared content rather than files a caller named, and whether the
// check is a project check (ComputeProjectCheck).
func (a *App) computeCheck(cmd Command, args []string, req checkRequest) (check.Report, error) {
	declared := req.declared
	execution := newCheckExecution()
	a.InitRegistries()
	// A check writes no terms, so each terms store is read once for the run
	// however many files, languages and points ask for its concepts.
	prevCtx := cmd.Context()
	cmd.SetContext(withConceptMemo(CmdContext(cmd)))
	defer cmd.SetContext(prevCtx)
	// Every read under this context records the plugin it reaches, for the
	// evaluation record the report carries.
	ctx := observePlugins(CmdContext(cmd))

	targetFile, _ := cmd.Flags().GetString("target")
	diff, err := a.diffSourceFromFlags(cmd)
	if err != nil {
		return check.Report{}, err
	}
	if diff != nil && targetFile != "" {
		return check.Report{}, errors.New("--target checks a source against its translation and cannot be scoped to a diff")
	}
	// unread collects the content the check found and cannot open: the declared
	// content of a check over the whole project, or the files a directory or a
	// glob expanded to. A file named exactly is never collected, so a named
	// file with no reader fails the check. found holds the files an expansion
	// selected rather than a name.
	var unread *UnreadSet
	var found map[string]bool
	wholeProject := false
	if diff != nil {
		// A diff names the files; named files narrow it.
	} else if len(args) == 0 {
		// Bare `kapi check` inside a project checks the project: a project-aware
		// command given nothing to narrow it to works on the whole project (as
		// `up`, `status`, and `check --ship` do). Named files still win: they
		// narrow the check to exactly what you named.
		//
		// --target is bilingual mode: it pairs ONE source with ONE translated
		// target, so there is nothing to expand to and the file requirement
		// stands.
		if targetFile != "" {
			return check.Report{}, errors.New("--target checks one source file; pass exactly one positional file")
		}
		files, perr := a.checkProjectSources(cmd)
		if perr != nil {
			return check.Report{}, perr
		}
		args = files
		unread = a.newUnreadSet()
		wholeProject = unread != nil
	} else if targetFile == "" {
		// Named inputs expand like every other content verb: globs resolve
		// in-process (so `kapi check 'web/**/*.md'` works in any shell) and a
		// directory means the files beneath it. --target is excluded: it pairs
		// exactly one source with one target, so there is nothing to expand.
		expanded, eerr := a.ResolveInputs(cmd, args, InputOptions{
			Command:  "kapi check",
			Fallback: FallbackNone,
			OnSkip: func(path string, serr error) {
				fmt.Fprintf(cmd.ErrOrStderr(), "kapi check: %s: %s\n", termtext.Path(path), termtext.Error(serr))
			},
			OnFound: func(path string) {
				if found == nil {
					found = map[string]bool{}
				}
				found[path] = true
			},
		})
		if eerr != nil {
			return check.Report{}, eerr
		}
		if len(expanded) == 0 {
			return check.Report{}, fmt.Errorf("no files matched %s", strings.Join(args, ", "))
		}
		args = expanded
		if len(found) > 0 || req.project != nil {
			unread = a.newUnreadSet()
		}
	}

	// The project's own source language, unless the caller named one. A term
	// lookup matches the locale exactly, so content read in the wrong language is
	// held to no vocabulary at all. `check --ship` resolves it the same way, off
	// the same precedence (host/sourcelang.go).
	a.applyProjectSourceLang(cmd)

	validateMode, err := validateModeFromFlag(cmd)
	if err != nil {
		return check.Report{}, err
	}
	if targetFile != "" && validateMode != format.ValidationOff {
		return check.Report{}, errors.New("reader validation is unavailable with --target; validate each file separately")
	}

	// A check of files a caller named binds each file's format when it
	// reaches the file, rather than resolving the whole project's content
	// for a few files.
	if !wholeProject && req.project == nil {
		if formats, ferr := a.newCheckFormatsFor(cmd, true); ferr == nil {
			useCheckFormats(cmd, formats)
		}
	}

	contextStart := time.Now()
	res, err := a.newCheckResolution(cmd, execution)
	if err != nil {
		return check.Report{}, err
	}
	defer res.close()
	execution.Timings.ContextMS += elapsedMS(contextStart)
	voice, vocab, opts := res.voice, res.vocab, res.opts

	if diff != nil {
		if validateMode != format.ValidationOff {
			return check.Report{}, errors.New("reader validation is unavailable with a diff scope; validate the files separately")
		}
		return a.runDiffCheck(ctx, diffCheckRun{src: diff, named: args, cmd: cmd, opts: opts, voice: voice, vocab: vocab})
	}

	var diags []check.Diagnostic
	totalBlocks := 0
	target := check.Target{Kind: "file"}
	links := newLinkCheck(vocab.root)
	// snap keeps the report of a check of the whole project, served again
	// while nothing it was computed from has changed.
	var snap *projectSnapshot

	if targetFile != "" {
		// Bilingual l10n mode (opt-in): a single source + its translated target.
		if len(args) != 1 {
			return check.Report{}, errors.New("--target checks one source file; pass exactly one positional file")
		}
		targetLang, _ := cmd.Flags().GetString("target-lang")
		if targetLang == "" {
			targetLang = "und"
		}
		dnt, _ := cmd.Flags().GetStringSlice("dnt")
		sourcePath := args[0]
		contextStart = time.Now()
		g, gerr := a.governFile(ctx, voice, vocab, sourcePath, atPoint{})
		if gerr != nil {
			return check.Report{}, gerr
		}
		// A translated rendering holds no comment layer, so its blocks sit at
		// the source file's own point.
		opts = opts.govern(g)
		opts.comments = nil
		execution.recordContext(sourcePath, "", opts)
		execution.Timings.ContextMS += elapsedMS(contextStart)
		// `--target` names the translated rendering of one source file, so both
		// files carry the source's reader binding.
		fmtName, fmtCfg := opts.formats.forFile(a, sourcePath)
		unit := VerifyUnit{
			SourcePath:   sourcePath,
			TargetPath:   targetFile,
			Locale:       targetLang,
			DisplayPath:  targetFile,
			SourceFormat: fmtName,
			SourceConfig: fmtCfg,
			TargetFormat: fmtName,
			TargetConfig: fmtCfg,
		}
		extractionStart := time.Now()
		blocks, missing, berr := a.bilingualBlocks(ctx, unit)
		execution.Timings.ExtractionMS += elapsedMS(extractionStart)
		execution.skipped("reader.validation", sourcePath, "Reader validation was not requested.")
		if berr != nil {
			return check.Report{}, NoReaderError(berr, DisplayName(sourcePath), fmtName, a.discoveredPlugins()...)
		}
		if missing {
			return check.Report{}, fmt.Errorf("target file %q does not exist", targetFile)
		}
		totalBlocks = contentBlockCount(blocks)
		if totalBlocks == 0 {
			target.NoContent = append(target.NoContent, noContentFile(ctx, sourcePath, DisplayName(sourcePath), len(blocks) > 0))
		}
		target.File = sourcePath
		fileDiags, ferr := a.collectFileDiagnostics(ctx, blocks, sourcePath, opts)
		if ferr != nil {
			return check.Report{}, ferr
		}
		diags = append(diags, fileDiags...)
		termRules, terr := vocab.rulesFor(sourcePath, targetLang)
		if terr != nil {
			return check.Report{}, terr
		}
		biDiags, berr := a.checkTranslation(ctx, cmd, blocks, sourcePath, model.LocaleID(targetLang), dnt, termRules, opts)
		if berr != nil {
			return check.Report{}, berr
		}
		diags = append(diags, biDiags...)
		links.source(sourcePath, linkedBlocks(blocks))
		links.translation(sourcePath, sourcePath, model.LocaleID(targetLang), blocks, linkDiagnostics(sourcePath, opts, func(d check.Diagnostic) { diags = append(diags, d) }))
	} else {
		// Content-first generic mode: each positional file is a source, checked
		// independently. With --validate (Reader Validation-Mode) the format
		// reader's structure/encoding diagnostics fold into the same Report; off
		// (the default) keeps the lenient read where a malformed file is an
		// operational error.
		prog := a.NewProgress(cmd, "checking", len(args))
		defer prog.Done()
		opts.named = !wholeProject && !declared
		// A check of the whole project counts how its content writes each
		// suggestion's forms, which is evidence for and against the
		// suggestion. A check of named files sees part of the content, and a
		// part says nothing about how the project writes.
		if wholeProject && vocab.rules != nil {
			opts.usage = newContextUsage(vocab.rules.records, vocab.rules.key, vocab.rules.proj.AxisSpace(), a.GovernanceInstant())
		}
		overview := overviewTallyFrom(ctx)
		// A check of the whole project keeps each file's contribution in the
		// check cache and replays it while nothing it depends on has changed.
		var cache *checkCache
		if wholeProject && req.project == nil {
			if recipe, rerr := ResolveProjectPath(cmd); rerr == nil {
				cache = a.openCheckCache(checkCacheRun{recipe: recipe, validateMode: validateMode, opts: opts})
				// The Overview counts each file's blocks from the check's
				// files as they pass, so a check it runs is not served whole.
				if cache != nil && overview == nil {
					snap = a.openProjectSnapshot(ctx, snapshotInputs{purpose: "check", recipe: recipe, files: absPaths(args), run: cache.runKey})
				}
			}
		}
		defer cache.close()
		defer snap.close()
		var kept checkKept
		if snap.lookup(&kept) {
			return kept.serve(a, cmd), nil
		}
		var checked []string
		// Files are read and analyzed concurrently, each by one worker with
		// an execution of its own, and taken up here in their order: the
		// report, the progress and every recording are those of a serial
		// run over args.
		work := func(ctx context.Context, i int) checkedFile {
			file := args[i]
			fileExecution := execution.fork()
			// The governance is resolved per file: a run over a governed
			// project checks each file against the voice and the vocabulary
			// in force where that file sits, not against one pair picked for
			// the whole invocation. A file's comments are held to the point
			// they sit at, which the project may place apart from the file's.
			contextStart := time.Now()
			g, gerr := a.governFile(ctx, voice, vocab, file, atPoint{})
			if gerr != nil {
				return checkedFile{governErr: gerr, execution: fileExecution}
			}
			fileOpts := opts.govern(g)
			fileOpts.execution = fileExecution
			if fileExecution != nil {
				fileExecution.Timings.ContextMS += elapsedMS(contextStart)
			}
			checkOne := func(ctx context.Context, fileOpts checkRunOptions) checkedFile {
				f := a.checkFile(ctx, file, validateMode, fileOpts)
				if f.err == nil && f.read == nil {
					f.read = overview.readFor(ctx, a, file, fileOpts)
				}
				// A bilingual file carries its translations: each is checked
				// as a translation of the source beside it.
				var carried []ProjectCheckTarget
				if f.err == nil {
					carried, f.err = a.checkCarriedTranslations(ctx, cmd, file, f.blocks, vocab, fileOpts, req.project.checkedLocales(file))
				}
				return checkedFile{opts: fileOpts, blocks: f.blocks, diags: f.diags, links: linkedBlocks(f.blocks), err: f.err, read: f.read, execution: fileExecution, carried: carried}
			}
			var r checkedFile
			if cache != nil {
				r = cache.cachedFile(ctx, a, file, fileOpts, g, vocab, checkOne)
			} else {
				r = checkOne(ctx, fileOpts)
			}
			if r.err == nil && r.read == nil {
				r.read = overview.readFor(ctx, a, file, fileOpts)
			}
			r.opts.execution = execution
			r.execution = fileExecution
			return r
		}
		collect := func(i int, r checkedFile) error {
			file := args[i]
			prog.Step(DisplayName(file))
			execution.merge(r.execution)
			if r.governErr != nil {
				return r.governErr
			}
			prog.Advance()
			// The Overview counts each file's blocks from the read the check
			// made of it, or replayed. A file that failed to read hands it no
			// read.
			overview.file(file, r.read)
			if ferr := r.err; ferr != nil {
				// A file the check found, rather than one named exactly, is
				// reported and the run goes on: a file with no reader is
				// listed as not read, and one that does not parse is a
				// failing finding.
				if !wholeProject && req.project == nil && !found[file] {
					return ferr
				}
				if name, _ := r.opts.formats.forFile(a, file); unread.skipFound(ferr, req.project.unreadName(file), name) {
					return nil
				}
				if d, ok := readFailure(ferr, file); ok {
					diags = append(diags, d)
					req.project.unreadable(file, d)
					return nil
				}
				return ferr
			}
			// The context is recorded for a file the check read, and a skipped
			// file has none.
			blockCount, hasContent, hasComments := r.shape()
			execution.recordContextsFor(file, "", r.opts, hasContent, hasComments)
			checked = append(checked, file)
			totalBlocks += blockCount
			format, _ := r.opts.formats.forFile(a, file)
			commentsAlone := r.opts.formats.commentsOnly(file) && !r.opts.named
			if blockCount == 0 && !a.readsCommentsAlone(ctx, file, format, commentsAlone) {
				name := DisplayName(file)
				if req.project != nil {
					name = req.project.unreadName(file)
				}
				target.NoContent = append(target.NoContent, noContentFile(ctx, file, name, hasContent))
			}
			diags = append(diags, r.diags...)
			links.source(file, r.links)
			// A finding on a link is known once every file is read (linkCheck.settle).
			at := req.project.next()
			addLink := func(target int) func(check.Diagnostic) {
				return func(d check.Diagnostic) {
					diags = append(diags, d)
					req.project.add(at, target, d)
				}
			}
			for i, t := range r.carried {
				diags = append(diags, t.Findings...)
				links.translation(file, file, model.LocaleID(t.Locale), t.Blocks, linkDiagnostics(file, r.opts, addLink(i)))
			}
			if req.project != nil {
				targetDiags, terr := req.project.checkFile(ctx, a, cmd, file, r, vocab, links, addLink)
				if terr != nil {
					return terr
				}
				diags = append(diags, targetDiags...)
			}
			return nil
		}
		if err := orderedEach(ctx, len(args), checkWorkers(), work, collect); err != nil {
			return check.Report{}, err
		}
		prog.Done()
		if len(checked) == 1 {
			target.File = checked[0]
		} else {
			target.File = fmt.Sprintf("%d files", len(checked))
		}
	}
	target.Blocks = totalBlocks
	if err := links.settle(ctx, a, execution); err != nil {
		return check.Report{}, err
	}

	// The Overview of a project with no block to count runs no check, so a
	// check it runs to count them records the usage only when it finds one.
	if t := overviewTallyFrom(ctx); t == nil || t.blocks > 0 {
		a.recordContextUsage(ctx, vocab.recipe, opts.usage)
	}
	if wholeProject {
		diags = append(diags, a.unusedContextFiles(cmd, args)...)
	}
	report := execution.report(ctx, a, cmd, target, diags)
	unread.Report(&report)
	unread.warn(a, cmd)
	if snap != nil && !grammarCheckStopped(report) {
		a.recordProjectSnapshot(ctx, snap, checkKept{Report: report, Warnings: unread.warnLines()})
	}
	return report, nil
}

// checkKept is a check of the whole project as the project snapshot keeps
// it: the report, and the warnings the run wrote about content it could not
// read.
type checkKept struct {
	Report   check.Report `json:"report"`
	Warnings []string     `json:"warnings,omitempty"`
}

// serve is the report a run served from the snapshot returns. The warnings
// are written as the run that computed it wrote them, and the evaluation
// carries this run's time. The usage counts the run recorded are not
// recorded again: a snapshot is kept only from a run that left the stores as
// it found them.
func (k checkKept) serve(a *App, cmd Command) check.Report {
	if !a.Quiet {
		for _, line := range k.Warnings {
			fmt.Fprint(cmd.ErrOrStderr(), line)
		}
	}
	report := k.Report
	if report.Evaluation != nil {
		report.Evaluation.At = evaluationClock().UTC().Format(time.RFC3339)
	}
	return report
}

// absPaths makes each path absolute against the working directory.
func absPaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		out[i] = p
	}
	return out
}

// checkedFile is what checking one file of a run produced: the options it was
// governed by, its blocks and diagnostics, what its analyzers recorded, and
// why it was not checked.
type checkedFile struct {
	opts   checkRunOptions
	blocks []*model.Block
	diags  []check.Diagnostic
	// links are the source texts of the file that have links or pictures.
	links     []linkedBlock
	err       error
	governErr error
	execution *checkExecution
	// read is the reader's read of the file, for the Overview's count; nil
	// when the check did not read the file through readBlocksAs.
	read *overviewRead
	// counted reports a file the check cache replayed, which holds no blocks:
	// blockCount, hasContent and hasComments stand for them.
	counted                 bool
	blockCount              int
	hasContent, hasComments bool
	// carried are the translations the file holds itself, each with the
	// findings on it (checkCarriedTranslations), which diags leaves out. Those
	// checks read the decisions the project recorded, which the check cache
	// does not key, so the contribution of a file with any is never cached.
	carried []ProjectCheckTarget
}

// shape is how many content blocks the file held (contentBlockCount), and
// whether any block is the reader's own and any a comment its comment layer
// built.
func (r checkedFile) shape() (blocks int, content, comments bool) {
	if r.counted {
		return r.blockCount, r.hasContent, r.hasComments
	}
	c, m := splitCommentBlocks(r.blocks)
	return contentBlockCount(r.blocks), len(c) > 0, len(m) > 0
}

// checkResolution is what a check resolves once and holds every file or block
// to: the voice and the terms at each point of the project, cached per point,
// and the options of the analyzer pass.
type checkResolution struct {
	voice *checkVoice
	vocab *checkTerms
	opts  checkRunOptions
}

// close releases the voice store the resolution opened.
func (r *checkResolution) close() {
	if r != nil {
		r.voice.close()
		r.opts.grammar.close()
	}
}

// newCheckResolution resolves what `kapi check` holds content to from cmd: a
// voice the flags name, else the project's at each point; the project's terms;
// the formats it declares; and the limits and patterns the flags set. It reads
// content in the source language the App resolved.
func (a *App) newCheckResolution(cmd Command, execution *checkExecution) (*checkResolution, error) {
	voice, err := a.newCheckVoice(cmd, execution.warningSink())
	if err != nil {
		return nil, err
	}
	// The vocabulary decided for the project travels with the profile: a term
	// retired in the project's terms is a finding here, not only in retrieval.
	// Resolved per file for the same reason the profile is; see checkTerms.
	vocab, err := a.newCheckTerms(CmdContext(cmd), cmd)
	if err != nil {
		voice.close()
		return nil, err
	}
	// The voice and the terms resolve the same points of the same recipe, so
	// they hold one loaded project and resolve each point once between them.
	if voice.proj != nil && vocab.proj != nil && voice.root == vocab.root {
		voice.proj, voice.memo = vocab.proj, vocab.memo
	}
	// The formats the project declared for its content: what a file is to this
	// project, resolved once for the run.
	formats, err := a.newCheckFormats(cmd)
	if err != nil {
		voice.close()
		return nil, err
	}
	opts := checkRunOptions{formats: formats, execution: execution, sourceLocale: a.SourceLocale(), identity: &targetIdentity{}, translations: &sync.Mutex{}, termIndexes: &coretools.TermRuleIndexes{}}
	opts.maxChars, _ = cmd.Flags().GetInt("max-chars")
	opts.maxWords, _ = cmd.Flags().GetInt("max-words")
	opts.forbid, _ = cmd.Flags().GetStringSlice("forbid")
	opts.require, _ = cmd.Flags().GetStringSlice("require")
	opts.voice, _ = cmd.Flags().GetBool("voice")
	opts.voiceMin, _ = cmd.Flags().GetFloat64("voice-min")
	recipe, err := ResolveProjectPath(cmd)
	if err == nil {
		opts.fixes = a.newFixDocs(recipe)
	}
	if opts.grammar, err = grammarCheckFor(cmd, recipe, opts.source(a), voice, vocab); err != nil {
		voice.close()
		return nil, err
	}
	return &checkResolution{voice: voice, vocab: vocab, opts: opts}, nil
}

// checkBlocks runs the analyzer pass over blocks a caller holds rather than
// reads, as content of file: the governance at file's points, resolved through
// res, and the analyzers of a whole-file check. file need not exist; it is
// where the blocks sit. Each diagnostic names its block by key.
func (a *App) checkBlocks(ctx context.Context, res *checkResolution, file string, blocks []*model.Block) ([]check.Diagnostic, error) {
	g, err := a.governFile(ctx, res.voice, res.vocab, file, atPoint{})
	if err != nil {
		return nil, err
	}
	return a.collectFileDiagnostics(ctx, blocks, file, res.opts.govern(g))
}

// checkFileBlocks reads one file's blocks and the content checkset diagnostics,
// folding in the reader's structure/encoding diagnostics when validateMode is on.
func (a *App) checkFileBlocks(ctx context.Context, file string, validateMode format.ValidationMode, opts checkRunOptions) ([]*model.Block, []check.Diagnostic, error) {
	f := a.checkFile(ctx, file, validateMode, opts)
	return f.blocks, f.diags, f.err
}

// fileCheck is what checking one file produced: its blocks, its diagnostics,
// and the reader's read of it, or why it could not be checked.
type fileCheck struct {
	blocks []*model.Block
	diags  []check.Diagnostic
	err    error
	// read is the reader's read of the file, nil when the check reached the
	// file other than through readBlocksAs.
	read *overviewRead
}

// checkFile is checkFileBlocks with the reader's read of the file.
func (a *App) checkFile(ctx context.Context, file string, validateMode format.ValidationMode, opts checkRunOptions) fileCheck {
	var blocks []*model.Block
	var diags []check.Diagnostic
	var read *overviewRead
	fail := func(err error) fileCheck { return fileCheck{err: err} }

	fmtName, fmtCfg := opts.formats.forFile(a, file)
	if p, ok := a.commentLayerFor(ctx, file, fmtName); ok {
		b, d, err := a.checkCommentFile(ctx, file, p, validateMode, opts)
		return fileCheck{blocks: b, diags: d, err: err}
	}
	if opts.formats.commentsOnly(file) && !opts.named {
		b, d, err := a.checkCommentsOnlyFile(ctx, file, fmtName, validateMode, opts)
		return fileCheck{blocks: b, diags: d, err: err}
	}
	extractionStart := time.Now()
	told := a.unnamedLanguage(opts.formats.projectLayout(), a.projectRoot(), file, fmtName, model.LocaleID(opts.source(a)))

	if validateMode != format.ValidationOff {
		bl, fdiags, rerr := a.readBlocksValidated(ctx, a.projectRoot(), file, fmtName, fmtCfg, opts.source(a), told, validateMode)
		if rerr != nil {
			return fail(asReadFailure(rerr))
		}
		blocks = bl
		for _, fd := range fdiags {
			diags = append(diags, check.DiagnosticFromReader(fd, DisplayName(file), validateMode == format.ValidationStrict))
		}
	} else {
		bl, rerr := a.readTargetAs(ctx, a.projectRoot(), file, fmtName, fmtCfg, opts.source(a), told)
		if rerr != nil {
			// A read failure is operational in off mode: the lenient readers
			// extract from imperfect inputs, so a hard error means the file
			// could not be parsed at all. Pass --validate report to fold the
			// structure problem into the Report instead.
			return fail(asReadFailure(rerr))
		}
		blocks = bl
		read = newOverviewRead(newReadKey(a.projectRoot(), file, fmtName, fmtCfg, opts.source(a)), blocks)
	}
	if told == undetermined && dropUndetermined(blocks) && opts.execution != nil {
		message, fix := languageUnnamed(DisplayName(file), a.readFormatOf(file, fmtName))
		opts.execution.warnings.add(check.Warning{Code: check.WarningNoLanguage, Source: DisplayName(file), Message: message + ": " + fix})
	}

	if opts.execution != nil {
		opts.execution.Timings.ExtractionMS += elapsedMS(extractionStart)
	}
	if validateMode == format.ValidationOff {
		opts.execution.skipped("reader.validation", file, "Reader validation was not requested.")
	} else {
		canary, err := a.probeReaderValidation(validateMode)
		if err != nil {
			return fail(err)
		}
		opts.execution.completed("reader.validation", file, len(diags), extractionStart, canary, true)
	}

	// A recipe that declares the file's comments adds its comment layer to the
	// blocks the reader extracted. The reader's own blocks are what they were.
	layer, lerr := a.readDeclaredComments(ctx, file, fmtName, opts)
	if lerr != nil {
		return fail(asReadFailure(lerr))
	}
	if layer != nil {
		layerDiags, err := recordProviderAnalyzers(ctx, layer.analyzers, layer.blocks, file, opts.execution)
		if err != nil {
			return fail(err)
		}
		blocks = append(blocks, layer.blocks...)
		diags = append(diags, layerDiags...)
	}

	fileDiags, ferr := a.collectFileDiagnostics(ctx, blocks, file, opts)
	if ferr != nil {
		return fail(ferr)
	}
	diags = append(diags, fileDiags...)
	opts.stampPoints(diags, blocks)
	if layer != nil {
		layer.locate(diags)
	}
	return fileCheck{blocks: blocks, diags: diags, read: read}
}

// validateModeFromFlag parses the --validate flag into a ValidationMode.
func validateModeFromFlag(cmd Command) (format.ValidationMode, error) {
	v, _ := cmd.Flags().GetString("validate")
	return parseValidationMode(v)
}

// parseValidationMode maps an off|report|strict string (empty = off) to a
// ValidationMode. Shared by the CLI flag and the MCP check_file tool.
func parseValidationMode(v string) (format.ValidationMode, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "off":
		return format.ValidationOff, nil
	case "report":
		return format.ValidationReport, nil
	case "strict":
		return format.ValidationStrict, nil
	default:
		return format.ValidationOff, fmt.Errorf("invalid validate mode %q: expected off, report, or strict", v)
	}
}

// commentLimitsOnly reports whether p holds comment limits and no rule for
// voice.rules, over blocks holding a comment for those limits to check.
func commentLimitsOnly(p *profile.VoiceProfile, blocks []*model.Block) bool {
	return p != nil && p.Style.Comments != nil && !profile.HasDeterministicRules(p) && slices.ContainsFunc(blocks, comment.IsBlock)
}

// recordGuidance records voice.guidance as unsupported when p holds applicable
// guidance, which deterministic rules do not assess.
func recordGuidance(execution *checkExecution, p *profile.VoiceProfile, file string) {
	for _, resolution := range profile.ConstraintResolutions(p) {
		if resolution.Status == "applicable" && resolution.Constraint.Kind == profile.ConstraintGuidance {
			execution.unsupported("voice.guidance", file,
				"Applicable guidance requires semantic analysis; deterministic rules do not assess it.")
			return
		}
	}
}

// checkRunOptions carries the resolved generic-check configuration.
type checkRunOptions struct {
	execution    *checkExecution
	profile      *profile.VoiceProfile
	voiceContext check.VoiceContext
	// sourceLocale is the language this run reads and checks content in, the
	// language of the project the run acts on. It travels with the run rather
	// than sitting on the App because one MCP server answers calls for several
	// projects at once, and a term lookup matches a locale exactly: content read
	// in another project's language is held to no vocabulary at all. Empty means
	// the run resolved none of its own, and the App's language answers (see
	// the source method).
	sourceLocale string
	// context is what the project's context operations add at this point: rules
	// widened to the whole workspace, which bind, and candidates nobody has
	// decided on, which are reported and fail nothing (core/contextop).
	context contextop.Resolution
	// keep is the renames held elsewhere in the project that leave the old
	// wording correct at this point, each as a rule against the new wording
	// (checkTerms.keepAt).
	keep []profile.TermRuleSet
	// usage counts the uses of each suggestion's forms, for a check of the
	// whole project, and is nil otherwise.
	usage *contextUsage
	// terms is the project's terms store, when it binds one: the vocabulary the
	// project decided, enforced beside the profile's own lists. nil for a run
	// with no project or no terminology.
	terms terms.Terminology
	// termIndexes is shared by the term checks of the run's translations, and nil
	// for a check of one file.
	termIndexes *coretools.TermRuleIndexes
	// constraints are the length and modality constraints in force at the
	// file's point. Each block is held to them combined with its own format
	// facts; --max-chars overrides the character limit (check.LengthLimits).
	constraints constraint.Constraint
	maxChars    int
	maxWords    int
	forbid      []string
	require     []string
	voice       bool
	voiceMin    float64
	// grammar is the grammar check, nil unless the run or the project turns it
	// on.
	grammar *grammarCheck
	// formats binds each file to the format and reader config the project
	// declared for it; nil outside a project.
	formats *checkFormats
	// named reports a check of files the caller named rather than of the
	// project's declared content. A named file declared for its comments alone
	// has its own content checked too, at the point that content resolves to.
	named bool
	// documentBlocks, when set, are the whole document's blocks for the rules
	// that hold over a document, where the blocks checked are only some of them
	// (a diff-scoped check).
	documentBlocks []*model.Block
	// point is where the project resolved the governance above, nil outside a
	// project.
	point *check.Point
	// comments is the governance at the point a file's comments sit at, nil
	// when they share the file's point.
	comments *atPoint
	// placed is the governance at each point a selector of the file's content
	// item places some of its blocks at (project.BlockPlacements).
	placed []placedAt
	// entries are the block entries of the file's context file
	// (project.BlockEntries), each reported when it matches no block.
	entries []project.BlockEntry
	// wording is the project's settings for the plain-wording check.
	wording project.WordingDefaults
	// coordinates are the coordinates of the file's own point.
	coordinates map[string]string
	// change is the change a diff-scoped check reads the file for, with the
	// lines its comment layer classified. It is nil in a whole-file check, and
	// for a file no comment layer reads.
	change *commentChange
	// fixes names the document a finding's fix addresses; nil offers no fix,
	// as the commit check and a check of a draft do.
	fixes *fixDocs
	// editionsOnly holds the blocks to the rules that read one block. The
	// commit check sets it: each block it passes is one changed edition, so
	// the blocks are no document, and a rule over a whole document (a voice's
	// required patterns) is left to `kapi check`.
	editionsOnly bool
	// identity is the rule that settles a target identical to its source,
	// resolved once for the run and shared by every translation it checks.
	// nil resolves one per translation.
	identity *targetIdentity
	// translations serializes the checks of the translations a run's files
	// carry (checkCarriedTranslations). They run in the workers that read the
	// files, and the identity rule and the term rules resolver keep what they
	// resolve in maps that are not safe for concurrent use. nil runs them
	// unserialized, for a caller that checks one file.
	translations *sync.Mutex
}

// lengthLimits is what the length checker holds the file's blocks to: the
// point's constraints and the run's flags.
func (o checkRunOptions) lengthLimits() check.LengthLimits {
	l := check.LengthLimits{Point: o.constraints, MaxChars: o.maxChars, MaxWords: o.maxWords}
	if len(o.placed) > 0 {
		l.Placed = o.placedConstraint
	}
	return l
}

// placedConstraint returns what a block is held to at the points selectors
// place it at: all of them at once (constraint.Strictest). False when no
// selector places it.
func (o checkRunOptions) placedConstraint(b constraint.BlockRef) (constraint.Constraint, bool) {
	var cs []constraint.Constraint
	for _, p := range o.placed {
		if p.place.Matches(b) {
			cs = append(cs, p.at.constraints)
		}
	}
	if len(cs) == 0 {
		return constraint.Constraint{}, false
	}
	return constraint.Strictest(cs...), true
}

// source is the language the run reads content in: the one it resolved for
// itself, else the App's, which is what a command-line run resolves once for
// the whole invocation.
func (o checkRunOptions) source(a *App) string {
	if o.sourceLocale != "" {
		return o.sourceLocale
	}
	return a.SourceLocale()
}

// collectFileDiagnostics runs the source-side content checkset over one file's
// blocks and returns family-attributed, located diagnostics. Each checker family
// runs in turn; the new findings it adds to the unified annotation are tagged
// with the family and the block location.
func (a *App) collectFileDiagnostics(ctx context.Context, blocks []*model.Block, file string, opts checkRunOptions) ([]check.Diagnostic, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var diags []check.Diagnostic
	seen := make([]int, len(blocks)) // per-block count of findings already mapped

	// Each analyzer is given its canaries after the content, through the same
	// checker instance, so one that finds nothing in anything is recorded as
	// invalid instead of as a clean pass.
	start := time.Now()
	// Hygiene: always on, no configuration needed.
	hygiene := hygieneTool()
	if err := a.runFamily(ctx, blocks, hygiene); err != nil {
		return nil, fmt.Errorf("hygiene check %s: %w", DisplayName(file), err)
	}
	diags = append(diags, mapBlockDeltas(blocks, seen, check.FamilyHygiene, file)...)
	if err := opts.execution.probed(check.FamilyHygiene, file, len(diags), start, true, func() (check.CanaryOutcome, error) {
		return probeTool(ctx, hygiene, check.HygieneCanaries(), "")
	}); err != nil {
		return nil, fmt.Errorf("hygiene check %s: %w", DisplayName(file), err)
	}

	// Wording: on for English content unless the project turns it off.
	switch {
	case opts.wording.Off:
		opts.execution.skipped(check.FamilyWording, file, "The project turns the wording check off.")
	case !writtenInEnglish(opts.source(a)):
		opts.execution.skipped(check.FamilyWording, file, "The wording check reads English content only.")
	default:
		start = time.Now()
		before := len(diags)
		wording := check.NewPlainWordingTool(check.WordingOptions{Fails: opts.wording.Fails, People: opts.wording.People, Things: opts.wording.Things, Verbs: opts.wording.Verbs})
		if err := a.runFamily(ctx, blocks, wording); err != nil {
			return nil, fmt.Errorf("wording check %s: %w", DisplayName(file), err)
		}
		diags = append(diags, mapBlockDeltas(blocks, seen, check.FamilyWording, file)...)
		if err := opts.execution.probed(check.FamilyWording, file, len(diags)-before, start, true, func() (check.CanaryOutcome, error) {
			return probeTool(ctx, wording, check.WordingCanaries(), "")
		}); err != nil {
			return nil, fmt.Errorf("wording check %s: %w", DisplayName(file), err)
		}
	}

	// Length: when the run sets a limit, the point binds a constraint, or a
	// format recorded a limit on a block.
	if limits := opts.lengthLimits(); limits.Configured() || check.HasConstraintFacts(blocks) {
		start = time.Now()
		before := len(diags)
		lengthTool, err := check.NewSourceLengthTool(limits)
		if err != nil {
			return nil, err
		}
		if err := a.runFamily(ctx, blocks, lengthTool); err != nil {
			return nil, fmt.Errorf("length check %s: %w", DisplayName(file), err)
		}
		diags = append(diags, mapBlockDeltas(blocks, seen, check.FamilyLength, file)...)
		if err := opts.execution.probed(check.FamilyLength, file, len(diags)-before, start, true, func() (check.CanaryOutcome, error) {
			return probeTool(ctx, lengthTool, check.LengthCanaries(limits), "")
		}); err != nil {
			return nil, fmt.Errorf("length check %s: %w", DisplayName(file), err)
		}
	} else {
		opts.execution.skipped(check.FamilyLength, file, "No length limit was configured or declared.")
	}

	// Pattern: forbidden (must-not-match) and required (must-match).
	if rules := patternRules(opts.forbid, opts.require); len(rules) > 0 {
		start = time.Now()
		before := len(diags)
		patternTool, err := check.NewSourcePatternTool(rules)
		if err != nil {
			return nil, err
		}
		if err := a.runFamily(ctx, blocks, patternTool); err != nil {
			return nil, fmt.Errorf("pattern check %s: %w", DisplayName(file), err)
		}
		diags = append(diags, mapBlockDeltas(blocks, seen, check.FamilyPattern, file)...)
		if err := opts.execution.probed(check.FamilyPattern, file, len(diags)-before, start, true, func() (check.CanaryOutcome, error) {
			canaries, uncheckable := check.PatternCanaries(rules)
			return probeTool(ctx, patternTool, canaries, uncheckable)
		}); err != nil {
			return nil, fmt.Errorf("pattern check %s: %w", DisplayName(file), err)
		}
	} else {
		opts.execution.skipped(check.FamilyPattern, file, "No explicit patterns were configured.")
	}

	// Each group of blocks is held to the terms and the voice of the point it
	// sits at: a file's comments at their own point when the project places
	// them apart.
	docBlocks := blocks
	if opts.documentBlocks != nil {
		docBlocks = opts.documentBlocks
	}
	groups := opts.pointGroups(blocks, docBlocks)
	parsed := fileParses{}
	diags = append(diags, opts.voiceConflicts(blocks, file)...)
	diags = append(diags, opts.unmatchedEntries(docBlocks, file)...)
	for _, g := range groups {
		mark := opts.execution.analyzerCount()
		first := len(diags)
		// Candidates only report. They run outside the analyzer, before it, so the
		// gate never counts them and a point with nothing but candidates is
		// still reported on. See advisoryDiagnostics.
		if advisory := g.at.context.Advisory; len(advisory) > 0 {
			sets := contextop.Resolution{Advisory: advisory}.RuleSets()
			for _, b := range g.blocks {
				loc := check.Location{File: DisplayName(file), Block: blockKey(b)}
				diags = append(diags, advisoryDiagnostics(sets, b, model.LocaleID(opts.source(a)), loc)...)
				opts.usage.count(advisory, b.SourceText())
			}
		}
		// Established rules are counted too, so content moving away from a
		// rule after it came into force shows as drift.
		for _, b := range g.blocks {
			opts.usage.countEstablished(g.at.coordinates, b.SourceText())
		}
		// Word rules are terms wherever they are held: the terms store, the
		// rules established across the workspace, and a bound starter pack's
		// terms. One analyzer checks them all.
		words := g.at.wordRules()
		asked := g.at.voiceContext.Selection == "override"
		if g.at.terms == nil && len(words) == 0 {
			opts.execution.skipped("terms", file, "No terms were bound.")
		} else {
			start = time.Now()
			before := len(diags)
			wordCheck := coretools.NewVoiceVocabCheckTool(nil, g.at.terms).
				InSourceLocale(model.LocaleID(opts.source(a))).
				ByPartOfSpeech(opts.grammar.comparesPartOfSpeech()).
				Holding(words...)
			var foreign otherLanguageSkips
			var spanLangs []string
			found := make([][]check.Finding, len(g.blocks))
			for i, b := range g.blocks {
				inBlock, err := runVoiceVocabOnBlock(ctx, wordCheck, b)
				if err != nil {
					return nil, fmt.Errorf("terms check %s: %w", DisplayName(file), err)
				}
				spanLangs = otherSpanLanguages(b, model.LocaleID(opts.source(a)), spanLangs)
				b.DelAnno(model.AnnoVoice)
				found[i] = foreign.keep(inBlock, b, model.LocaleID(opts.source(a)))
			}
			found, err := opts.grammar.comparePartOfSpeech(g.blocks, found, opts.wording, parsed)
			if err != nil {
				return nil, fmt.Errorf("terms check %s: %w", DisplayName(file), err)
			}
			for i, b := range g.blocks {
				loc := check.Location{File: DisplayName(file), Block: blockKey(b)}
				for _, f := range found[i] {
					diags = append(diags, withFix(check.DiagnosticFrom(f, "terms", loc), f, b, file, model.LocaleID(opts.source(a)), opts.fixes))
				}
				// The words in another language are held to the terms of
				// their own language instead. No fix is offered: a fix
				// reads the source language's terms.
				own, err := spanLanguageFindings(ctx, g.at.terms, b, model.LocaleID(opts.source(a)))
				if err != nil {
					return nil, fmt.Errorf("terms check %s: %w", DisplayName(file), err)
				}
				for _, f := range own {
					diags = append(diags, check.DiagnosticFrom(f, "terms", loc))
				}
			}
			if err := opts.execution.probed("terms", file, len(diags)-before, start, asked && len(words) > 0, func() (check.CanaryOutcome, error) {
				outcome, err := probeVoiceRules(ctx, wordCheck, nil)
				if err != nil || len(spanLangs) == 0 {
					return outcome, err
				}
				spans, err := probeSpanLanguages(ctx, g.at.terms, spanLangs)
				return outcome.Merge(spans), err
			}); err != nil {
				return nil, fmt.Errorf("terms check %s: %w", DisplayName(file), err)
			}
			opts.execution.noted("terms", file, foreign.reason())
		}

		// The voice's own rules: its prohibited and required patterns and its
		// constraints.
		voice := g.at.profile.VoiceOnly()
		switch {
		case voice == nil:
			opts.execution.skipped("voice.rules", file, "No voice profile was bound.")
		case commentLimitsOnly(voice, g.blocks):
			// The comment analyzers below hold these comments to the profile's
			// limits and decide the verdict for them.
			opts.execution.notApplicable("voice.rules", file,
				"The voice profile declares no pattern rule, and the comment analyzers check its comment limits.")
			recordGuidance(opts.execution, voice, file)
		case !profile.HasDeterministicRules(voice) && !hasSpanPatterns(voice, g.blocks, model.LocaleID(opts.source(a))) &&
			(g.at.terms != nil || len(words) > 0):
			// A voice holding only tone and guidance beside terms has no rule of
			// its own to check; the terms analyzer above checks the word rules.
			opts.execution.notApplicable("voice.rules", file,
				"The voice profile declares no pattern rule, and the terms analyzer checks the word rules.")
			recordGuidance(opts.execution, voice, file)
		default:
			start = time.Now()
			before := len(diags)
			patternCheck := coretools.NewVoiceVocabCheckTool(voice, nil).InSourceLocale(model.LocaleID(opts.source(a)))
			var foreign otherLanguageSkips
			for _, b := range g.blocks {
				found, err := runVoiceVocabOnBlock(ctx, patternCheck, b)
				if err != nil {
					return nil, fmt.Errorf("voice check %s: %w", DisplayName(file), err)
				}
				found = foreign.keep(found, b, model.LocaleID(opts.source(a)))
				loc := check.Location{File: DisplayName(file), Block: blockKey(b)}
				for _, f := range found {
					diags = append(diags, withFix(check.DiagnosticFrom(f, "voice", loc), f, b, file, model.LocaleID(opts.source(a)), opts.fixes))
				}
			}
			// The profile's required patterns hold over the document, not over any
			// one block in it (profile.DocumentFindings): the page carries the
			// notice, not every paragraph of it. They are reported against the file,
			// with no block, because an absence sits nowhere in particular. A check
			// of separate editions holds no document to read them over.
			docLoc := check.Location{File: DisplayName(file)}
			if !opts.editionsOnly {
				for _, f := range profile.DocumentFindings(voice, documentText(g.doc)) {
					d := check.DiagnosticFrom(f, "voice", docLoc)
					d.Point = clonePoint(g.at.point)
					diags = append(diags, d)
				}
			}
			// A profile named on the command line is an analysis the invocation asked
			// for. One the project binds is configuration, and may govern tone alone.
			if err := opts.execution.probed("voice.rules", file, len(diags)-before, start, asked, func() (check.CanaryOutcome, error) {
				return probeVoiceRules(ctx, patternCheck, voice)
			}); err != nil {
				return nil, fmt.Errorf("voice check %s: %w", DisplayName(file), err)
			}
			opts.execution.noted("voice.rules", file, foreign.reason())
			recordGuidance(opts.execution, voice, file)
		}
		// The comments among the group's blocks are held to the comment limits
		// of the group's voice.
		limitDiags, err := a.checkCommentLimits(ctx, g.blocks, g.at, file, opts)
		if err != nil {
			return nil, err
		}
		diags = append(diags, limitDiags...)
		if g.apart {
			opts.execution.pointAnalyzers(mark, g.at.point)
			// A block placed at several points is in several groups, so each
			// finding names the point of the group that produced it.
			for k := first; k < len(diags); k++ {
				if diags[k].Point == nil {
					diags[k].Point = clonePoint(g.at.point)
				}
			}
		}
	}

	// Voice/style similarity (opt-in, --voice): drives the kapi-check plugin.
	if opts.voice {
		for _, g := range groups {
			mark := opts.execution.analyzerCount()
			start = time.Now()
			before := len(diags)
			refs := voiceExamples(g.at.profile)
			if len(refs) == 0 {
				return nil, errors.New("--voice needs a voice profile with examples. Bind one in kapi.yaml, or name it with --profile/--pack/--profile-file")
			}
			t, closeT, pluginVersion, derr := dialVoicePlugin(ctx)
			if derr != nil {
				return nil, derr
			}
			defer closeT()
			pluginLedgerFrom(ctx).served(checkPluginName, pluginVersion, "analyzer:voice.similarity")
			vf, verr := voiceSimilarityFindings(g.blocks, refs, t, opts.voiceMin)
			if verr != nil {
				return nil, fmt.Errorf("voice check: %w", verr)
			}
			for _, f := range vf {
				d := check.DiagnosticFrom(f, "voice", check.Location{File: DisplayName(file)})
				d.Point = clonePoint(g.at.point)
				diags = append(diags, d)
			}
			canary, err := check.Probe([]check.Canary{{Name: "text unlike every example", Block: check.CanaryBlock("0000 1111 2222 3333")}}, "",
				func(b *model.Block) ([]check.Finding, error) {
					return voiceSimilarityFindings([]*model.Block{b}, refs, t, opts.voiceMin)
				})
			if err != nil {
				return nil, fmt.Errorf("voice check: %w", err)
			}
			opts.execution.completed("voice.similarity", file, len(diags)-before, start, canary, true)
			if g.apart {
				opts.execution.pointAnalyzers(mark, g.at.point)
			}
		}
	} else {
		opts.execution.skipped("voice.similarity", file, "Similarity analysis was not requested.")
	}
	opts.execution.skipped("voice.llm", file, "This command does not run semantic review.")

	// Grammar: when the run or the project turns it on. The kapi-check plugin
	// parses the English texts.
	switch {
	case opts.grammar == nil:
	case !writtenInEnglish(opts.source(a)):
		opts.execution.unsupported(check.FamilyGrammar, file, "The grammar check reads English content only.")
	default:
		start = time.Now()
		points, err := opts.grammar.pointsOf(ctx, groups, model.LocaleID(opts.source(a)))
		if err != nil {
			return nil, fmt.Errorf("grammar check %s: %w", DisplayName(file), err)
		}
		found, canary, reason, err := opts.grammar.check(blocks, grammarOptions(opts.wording), points, parsed)
		if err != nil {
			return nil, fmt.Errorf("grammar check %s: %w", DisplayName(file), err)
		}
		if reason != "" {
			opts.execution.notRun(check.FamilyGrammar, file, reason)
			break
		}
		pluginLedgerFrom(ctx).served(checkPluginName, opts.grammar.parser.version, "analyzer:"+check.FamilyGrammar)
		reported := grammarDiagnostics(found, blocks, file, diags)
		diags = append(diags, reported...)
		opts.execution.completed(check.FamilyGrammar, file, len(reported), start, canary, opts.grammar.asked)
	}

	opts.stampPoints(diags, blocks)
	return diags, nil
}

// writtenInEnglish reports whether content in locale is English.
func writtenInEnglish(locale string) bool { return baseLanguage(locale) == "en" }

// wordingRuleFor returns the plain-wording rule for a writer of proj's content
// in sourceLanguage, or nothing where the wording check does not run. proj is
// nil outside a project.
func wordingRuleFor(proj *project.KapiProject, sourceLanguage model.LocaleID) string {
	if proj != nil && proj.Defaults.Wording.Off || !writtenInEnglish(ResolveSourceLocale("", sourceLanguage)) {
		return ""
	}
	if proj == nil {
		return check.WordingRule
	}
	verbs := make(map[string][]string, len(proj.Defaults.Wording.Verbs))
	for verb, instead := range proj.Defaults.Wording.Verbs {
		verbs[neutraliseLine(verb)] = neutraliseAll(instead)
	}
	return check.WordingRuleWith(verbs)
}

// documentText joins a file's translatable blocks into the one text a
// document-scope rule reads. Blocks are separated by a newline so a rule
// spanning a paragraph boundary cannot match across two blocks that the file
// keeps apart, and non-translatable content is left out for the same reason the
// block-scope checkers skip it: a code fence is not part of the page's prose.
func documentText(blocks []*model.Block) string {
	var b strings.Builder
	for _, blk := range blocks {
		if blk == nil || !blk.Translatable {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(model.RunsText(blk.SourceRuns()))
	}
	return b.String()
}

// collectBilingualDiagnostics runs the target-gated localization checks
// (placeholder integrity, do-not-translate) over a source/target block set.
// A checker that could not run is an error, not an empty finding set: a silent
// skip would report the file as passing placeholder integrity it was never
// measured against.
func (a *App) collectBilingualDiagnostics(ctx context.Context, blocks []*model.Block, file string, loc model.LocaleID, dntTerms []string, termRules []profile.TermRule, opts checkRunOptions) ([]check.Diagnostic, error) {
	execution := opts.execution
	start := time.Now()
	var diags []check.Diagnostic
	// Seed the per-block delta counts from the findings already on each block:
	// in bilingual mode the source checks (collectFileDiagnostics) ran first, so
	// starting at zero would re-attribute their findings to the placeholder
	// family.
	seen := make([]int, len(blocks))
	for i, b := range blocks {
		seen[i] = len(FindingsFromBlock(b, false))
	}

	placeholder := coretools.NewPlaceholderCheckTool(coretools.NewPlaceholderCheckConfig(loc))
	if err := a.runFamily(ctx, blocks, placeholder); err != nil {
		return nil, fmt.Errorf("placeholder check %s (%s): %w", DisplayName(file), loc, err)
	}
	diags = append(diags, mapBlockDeltas(blocks, seen, "placeholder", file)...)
	if err := execution.probed("placeholder", file, len(diags), start, true, func() (check.CanaryOutcome, error) {
		return probeTool(ctx, placeholder, coretools.PlaceholderCanaries(loc), "")
	}); err != nil {
		return nil, fmt.Errorf("placeholder check %s (%s): %w", DisplayName(file), loc, err)
	}

	// The terms in force for the target language, as the ship terminology gate
	// applies them: the renderings the term rules require, and the words the
	// terms store says to avoid in that language. term-check records its
	// violations as block properties rather than findings, so termCheckFindings
	// maps them here. A rule fails the check as it fails the gate, and an
	// advisory rule reports.
	words, err := coretools.NewAvoidedWords(ctx, opts.terms, model.LocaleID(opts.source(a)), loc)
	if err != nil {
		return nil, fmt.Errorf("terminology check %s (%s): %w", DisplayName(file), loc, err)
	}
	if len(termRules) > 0 || words != nil {
		start = time.Now()
		before := len(diags)
		cfg := &coretools.TermCheckConfig{TermRules: termRules, SourceLocale: model.LocaleID(opts.source(a)), TargetLocale: loc, Indexes: opts.termIndexes}
		tc := coretools.NewTermCheckTool(cfg)
		for _, b := range blocks {
			if err := RunCheckTool(ctx, tc, b); err != nil {
				return nil, fmt.Errorf("terminology check %s (%s): %w", DisplayName(file), loc, err)
			}
			avoided, err := avoidedWordFindings(ctx, words, b, loc)
			if err != nil {
				return nil, fmt.Errorf("terminology check %s (%s): %w", DisplayName(file), loc, err)
			}
			for _, f := range slices.Concat(termCheckFindings(b), avoided) {
				diags = append(diags, check.DiagnosticFrom(f, "terms", check.Location{File: DisplayName(file), Block: blockKey(b)}))
			}
		}
		if err := execution.probed("terms.target", file, len(diags)-before, start, true, func() (check.CanaryOutcome, error) {
			return probeTranslationTerms(ctx, tc, cfg, words)
		}); err != nil {
			return nil, fmt.Errorf("terminology check %s (%s): %w", DisplayName(file), loc, err)
		}
	} else {
		execution.skipped("terms.target", file, "No terms govern this file in its target language.")
	}

	// Each translation is held to the constraint its block resolves to, in the
	// target language: the point's surface guidance and the block's hard
	// limits, with the language's allowance.
	if limits := opts.lengthLimits(); limits.Point.Measures() || limits.MaxChars > 0 || check.HasConstraintFacts(blocks) {
		start = time.Now()
		before := len(diags)
		subject := fmt.Sprintf("Translation (%s)", loc)
		for _, b := range blocks {
			if !b.Translatable || !b.HasTarget(loc) {
				continue
			}
			limit := limits.For(comment.IsBlock(b), constraint.FromBlock(b), constraint.BlockOf(b)).For(string(loc))
			for _, f := range check.ConstraintFindings(limit, b.TargetText(loc), subject) {
				diags = append(diags, check.DiagnosticFrom(f, check.FamilyLength, check.Location{File: DisplayName(file), Block: blockKey(b)}))
			}
		}
		if err := execution.probed("length.target", file, len(diags)-before, start, true, func() (check.CanaryOutcome, error) {
			canary := limits.For(false, constraint.Constraint{}, constraint.BlockRef{}).For(string(loc))
			if canary.MaxChars == 0 {
				canary = constraint.Constraint{MaxChars: 4}.For(string(loc))
			}
			probe := check.CanaryBlock("source")
			probe.SetTargetText(loc, strings.Repeat("x", canary.MaxChars+1))
			return check.Probe([]check.Canary{{Name: "a translation over its limit", Block: probe, Expect: check.CategoryMaxChars}}, "",
				func(b *model.Block) ([]check.Finding, error) {
					return check.ConstraintFindings(canary, b.TargetText(loc), subject), nil
				})
		}); err != nil {
			return nil, fmt.Errorf("length check %s (%s): %w", DisplayName(file), loc, err)
		}
	} else {
		execution.skipped("length.target", file, "No length limit was configured or declared.")
	}

	// The keep_span constraints of the voice profile bound at the file's point,
	// resolved for the target language: a translation keeps each span a rule
	// picks (by its role or its language) as the source writes it.
	if atTarget := opts.profile.AtLocale(loc); len(profile.KeepSpanRules(atTarget)) > 0 {
		start = time.Now()
		before := len(diags)
		source := model.LocaleID(opts.source(a))
		for _, b := range blocks {
			if !b.Translatable || comment.IsBlock(b) {
				continue
			}
			for _, f := range profile.SpanRuleFindings(atTarget, b, source, loc) {
				diags = append(diags, check.DiagnosticFrom(f, "spans", check.Location{File: DisplayName(file), Block: blockKey(b)}))
			}
		}
		if err := execution.probed("spans", file, len(diags)-before, start, true, func() (check.CanaryOutcome, error) {
			return check.Probe([]check.Canary{{Name: "a translation that changes a kept span", Block: profile.SpanRuleCanary(atTarget, source, loc), Expect: profile.CategorySpanChanged, MustFail: true}}, "",
				func(b *model.Block) ([]check.Finding, error) {
					return profile.SpanRuleFindings(atTarget, b, source, loc), nil
				})
		}); err != nil {
			return nil, fmt.Errorf("span check %s (%s): %w", DisplayName(file), loc, err)
		}
	} else {
		execution.skipped("spans", file, "No keep_span constraint governs this file in its target language.")
	}

	// The patterns the voice sets for the target language. Its own list is
	// written for the language of the source and is not applied to a translation.
	if len(opts.profile.LocalePatterns(loc)) > 0 {
		start = time.Now()
		before := len(diags)
		for _, b := range blocks {
			for _, f := range translationPatternFindings(opts.profile, b, loc) {
				diags = append(diags, check.DiagnosticFrom(f, "voice", check.Location{File: DisplayName(file), Block: blockKey(b)}))
			}
		}
		if err := execution.probed("voice.target", file, len(diags)-before, start, true, func() (check.CanaryOutcome, error) {
			return probeTranslationPatterns(opts.profile, loc)
		}); err != nil {
			return nil, fmt.Errorf("voice check %s (%s): %w", DisplayName(file), loc, err)
		}
	} else {
		execution.skipped("voice.target", file, "The voice sets no pattern for this file's target language.")
	}

	if len(dntTerms) > 0 {
		start = time.Now()
		before := len(diags)
		dntCfg := coretools.NewDNTCheckConfig(loc)
		dntCfg.Terms = dntTerms
		dnt := coretools.NewDNTCheckTool(dntCfg)
		if err := a.runFamily(ctx, blocks, dnt); err != nil {
			return nil, fmt.Errorf("do-not-translate check %s (%s): %w", DisplayName(file), loc, err)
		}
		diags = append(diags, mapBlockDeltas(blocks, seen, "dnt", file)...)
		if err := execution.probed("dnt", file, len(diags)-before, start, true, func() (check.CanaryOutcome, error) {
			canaries, uncheckable := coretools.DNTCanaries(dntCfg)
			return probeTool(ctx, dnt, canaries, uncheckable)
		}); err != nil {
			return nil, fmt.Errorf("do-not-translate check %s (%s): %w", DisplayName(file), loc, err)
		}
	} else {
		execution.skipped("dnt", file, "No protected terms were configured.")
	}
	return diags, nil
}

// runFamily runs one checker family's tool(s) over every block. Findings
// accumulate on each block's unified annotation; the caller reads the delta.
// A checker that fails aborts the family: its blocks carry no annotation, so
// continuing would report the remainder as a complete, clean result.
func (a *App) runFamily(ctx context.Context, blocks []*model.Block, tools ...BlockProcessor) error {
	for _, b := range blocks {
		for _, t := range tools {
			if err := RunCheckTool(ctx, t, b); err != nil {
				return err
			}
		}
	}
	return nil
}

// mapBlockDeltas maps the findings each block gained since the last family (the
// slice past seen[i]) into located, family-tagged diagnostics, then advances the
// per-block seen count.
func mapBlockDeltas(blocks []*model.Block, seen []int, family, file string) []check.Diagnostic {
	var out []check.Diagnostic
	for i, b := range blocks {
		all := FindingsFromBlock(b, false)
		for _, f := range all[seen[i]:] {
			out = append(out, check.DiagnosticFrom(f, family, check.Location{File: DisplayName(file), Block: blockKey(b)}))
		}
		seen[i] = len(all)
	}
	return out
}

// patternRules builds forbidden (must-not-match) and required (must-match)
// pattern rules from the --forbid / --require flag values.
func patternRules(forbid, require []string) []check.PatternRule {
	var rules []check.PatternRule
	for i, p := range forbid {
		rules = append(rules, check.PatternRule{Name: fmt.Sprintf("forbidden-%d", i+1), Pattern: p, MustNotMatch: true})
	}
	for i, p := range require {
		rules = append(rules, check.PatternRule{Name: fmt.Sprintf("required-%d", i+1), Pattern: p, MustMatch: true})
	}
	return rules
}

// checkFormats answers, for one source file, the format the project declared it
// as and the reader config it declared for it. It is the same binding the flow
// runner and extract/merge apply.
//
// With it, the gate reads only what the project declares as content. Read by
// extension under reader defaults, a demo script's `command:` lines, which the
// recipe's key_path_patterns exclude, and `.md` docs the recipe binds to mdx
// would be held to a bar meant for prose.
type checkFormats struct {
	// byPath is keyed by absolute path, spelled the way root spells it; a file
	// the project does not declare is absent, and reads as "detect by
	// extension, reader defaults".
	byPath map[string]resolvedFormat
	// root is the project directory, empty outside a project.
	root string
	// directives are the project's `defaults.comments.directives`, in force for
	// a file no item declares.
	directives []string

	// paths makes a relative path absolute against the working directory,
	// read once for the binding.
	paths runPaths
	// layout finds the source and the language of a translated file. It is nil
	// outside a project.
	layout *projectChangeLayout
	// pending, set for a binding made for named files, binds each file the
	// first time it is asked about instead of resolving the project's content
	// up front.
	pending *pendingFormats
}

type resolvedFormat struct {
	name string
	cfg  map[string]any
	// comments is the item's `comments:` declaration: the file's comments are
	// content as well as what its reader extracts.
	comments bool
	// commentsOnly reports a file declared for its comments alone that a format
	// names (narrowedToComments).
	commentsOnly bool
	// directives are the comment directives in force for the file.
	directives []string
}

// newCheckFormats builds the binding for one run. Outside a project, or with an
// explicit --format override that names one format for everything the caller
// passed, there is nothing to bind and every file falls back to detection.
func (a *App) newCheckFormats(cmd Command) (*checkFormats, error) {
	return a.newCheckFormatsFor(cmd, false)
}

// newCheckFormatsFor is newCheckFormats. With named set, the binding resolves
// each file when it is first asked about, which answers as the whole
// resolution does and reads only the directories on the way to the file: the
// shape for a run over files a caller named.
func (a *App) newCheckFormatsFor(cmd Command, named bool) (*checkFormats, error) {
	f := &checkFormats{byPath: map[string]resolvedFormat{}}
	if a.FormatFlag != "" {
		return f, nil
	}
	if cmd != nil {
		if bound, ok := CmdContext(cmd).Value(checkFormatsKey{}).(*checkFormats); ok {
			return bound, nil
		}
	}
	projectPath, err := ResolveProjectPath(cmd)
	if err != nil || projectPath == "" {
		return f, nil
	}
	proj, lerr := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if lerr != nil {
		return nil, fmt.Errorf("load project for formats: %w", lerr)
	}
	f.directives = proj.Defaults.Comments.Directives
	pctx := project.NewProjectContext(proj, filepath.Join(filepath.Dir(projectPath), "x.kapi"))
	f.root = pctx.ProjectDir
	f.layout = a.changeLayout(proj, f.root)
	if named {
		f.pending = &pendingFormats{reg: a.FormatReg, proj: proj, pctx: pctx, files: pctx.NewFileResolver(a.FormatReg), asked: map[string]bool{}}
		return f, nil
	}
	resolved, rerr := pctx.ResolveContent(a.FormatReg)
	if rerr != nil {
		// A recipe pattern that will not expand is a fault worth failing on, and
		// the bare `kapi check` path fails on it, in checkProjectSources, before
		// this runs. Naming a file is the other shape: the caller said which file
		// to check, and an unrelated broken pattern elsewhere in the recipe must
		// not stop them checking it. So the file falls back to detection.
		return f, nil
	}
	f.bind(proj, resolved)
	return f, nil
}

// checkFormatsResolved is newCheckFormats for cmd's project, proj in
// projectDir, from the content the caller resolved for it.
func (a *App) checkFormatsResolved(cmd Command, proj *project.KapiProject, projectDir string, resolved []project.ResolvedFile) *checkFormats {
	if a.FormatFlag != "" {
		return &checkFormats{byPath: map[string]resolvedFormat{}}
	}
	if bound, ok := CmdContext(cmd).Value(checkFormatsKey{}).(*checkFormats); ok {
		return bound
	}
	return a.checkFormatsFrom(proj, projectDir, resolved)
}

// checkFormatsKey carries a binding a caller resolved once on the command's
// context, so the checks it runs read it instead of resolving the project's
// content again.
type checkFormatsKey struct{}

// withCheckFormats returns ctx carrying f for newCheckFormats to answer with.
// useCheckFormats puts f on cmd's context, for the check cmd runs next.
func useCheckFormats(cmd Command, f *checkFormats) {
	cmd.SetContext(withCheckFormats(CmdContext(cmd), f))
}

func withCheckFormats(ctx context.Context, f *checkFormats) context.Context {
	return context.WithValue(ctx, checkFormatsKey{}, f)
}

// checkFormatsFrom builds the binding for content the caller resolved for proj
// in projectDir.
func (a *App) checkFormatsFrom(proj *project.KapiProject, projectDir string, resolved []project.ResolvedFile) *checkFormats {
	f := &checkFormats{byPath: map[string]resolvedFormat{}, root: projectDir, directives: proj.Defaults.Comments.Directives, layout: a.changeLayout(proj, projectDir)}
	f.bind(proj, resolved)
	return f
}

// bind records the format, reader config and comment declaration proj gives
// each resolved file.
func (f *checkFormats) bind(proj *project.KapiProject, resolved []project.ResolvedFile) {
	for _, rf := range resolved {
		if _, seen := f.byPath[rf.Path]; seen {
			continue
		}
		f.byPath[rf.Path] = resolvedFormat{
			name:         rf.Format,
			cfg:          mergedFormatConfig(proj, rf.Format, rf.Item),
			comments:     rf.CommentItem != nil,
			commentsOnly: narrowedToComments(rf),
			directives:   commentDirectives(proj, rf.CommentItem),
		}
	}
}

// rebind replaces the bindings of the files at rels, paths relative to the
// project directory, with the ones resolved for another version of them, such
// as the version a git object holds. A path the recipe does not declare is left
// with no binding.
func (f *checkFormats) rebind(proj *project.KapiProject, pctx *project.ProjectContext, rels []string, resolved []project.ResolvedFile) {
	if f == nil {
		return
	}
	if f.pending != nil {
		f.pending.mu.Lock()
		defer f.pending.mu.Unlock()
		f.pending.resolveAll(f)
	}
	for _, rel := range rels {
		delete(f.byPath, filepath.Join(pctx.ProjectDir, filepath.FromSlash(rel)))
	}
	f.bind(proj, resolved)
}

// forFile returns the format name and reader config to read one file under. An
// empty name means "detect by extension".
func (f *checkFormats) forFile(app *App, file string) (string, map[string]any) {
	if rf, ok := f.lookup(file); ok {
		return rf.name, rf.cfg
	}
	return app.FormatFlag, nil
}

// commentsFor reports whether the recipe declares one file's comments as
// content.
func (f *checkFormats) commentsFor(file string) bool {
	rf, _ := f.lookup(file)
	return rf.comments
}

// commentsOnly reports a file a format names that the recipe declares for its
// comments alone. The format supplies its comments and its values are never
// read. A file no format names is read for its comments through its language's
// provider instead (commentLayerFor).
func (f *checkFormats) commentsOnly(file string) bool {
	rf, _ := f.lookup(file)
	return rf.commentsOnly
}

// directivesFor returns the comment directives in force for one file: its
// item's, or the project's for a file no item declares.
func (f *checkFormats) directivesFor(file string) []string {
	if rf, ok := f.lookup(file); ok {
		return rf.directives
	}
	if f == nil {
		return nil
	}
	return f.directives
}

// projectLayout is the layout of the project the files belong to, and nil
// outside one.
func (f *checkFormats) projectLayout() *projectChangeLayout {
	if f == nil {
		return nil
	}
	return f.layout
}

// lookup returns what the project declared for one file, its path spelled
// the way root spells it (rootSpelled).
func (f *checkFormats) lookup(file string) (resolvedFormat, bool) {
	if f == nil || (f.pending == nil && len(f.byPath) == 0) {
		return resolvedFormat{}, false
	}
	abs := f.paths.abs(file)
	if f.root != "" {
		abs, _ = rootSpelled(f.root, abs)
	}
	if f.pending != nil {
		f.pending.mu.Lock()
		defer f.pending.mu.Unlock()
		f.pending.resolve(f, abs)
	}
	rf, ok := f.byPath[abs]
	return rf, ok
}

// commentDirectives returns the comment directives in force for a file whose
// comments an item claims, or the project's own when no item declares them.
func commentDirectives(proj *project.KapiProject, item *project.ContentItem) []string {
	if item == nil {
		return proj.Defaults.Comments.Directives
	}
	return item.CommentDirectives(proj.Defaults)
}

// checkVoice answers "which voice governs this file" for one `kapi check` run.
//
// An explicit --profile / --profile-file / --pack names one voice for every
// file, and outranks the recipe. With none, the project's recipe governs per
// file. The point a file sits at (its content item's own `channel:`, else its
// collection's) selects the profile, and an expired profile selects none. Two
// files of one project are checked against two vocabularies when the recipe
// binds them to two points.
//
// Resolved profiles are cached by point, so a check over a thousand files loads
// each voice once.
type checkVoice struct {
	app          *App
	cmd          Command
	fixed        *profile.VoiceProfile
	fixedContext check.VoiceContext
	proj         *project.KapiProject
	root         string
	store        profile.Store
	release      func()
	cache        map[[2]string]checkedVoice
	// mu guards cache.
	mu sync.Mutex
	// memo holds what the run resolved at each point of proj.
	memo *governanceMemo
	// warnings receives the configuration warnings of each profile the
	// resolver loads. nil collects none.
	warnings *voiceWarnings
	// paths places the files the run asks about.
	paths runPaths
}

// close releases the voice store, if this run opened one of its own. Inside a
// project the store is the shared pool's and the release is a no-op.
func (v *checkVoice) close() {
	if v != nil && v.release != nil {
		v.release()
	}
}

// newCheckVoice builds the resolver for one run. A project that will not load
// leaves it with nothing to resolve, which is the ad-hoc case: `kapi check` on
// a file outside any project checks the content-only families. warnings
// receives the configuration warnings of each profile the run loads.
func (a *App) newCheckVoice(cmd Command, warnings *voiceWarnings) (*checkVoice, error) {
	v := &checkVoice{app: a, cmd: cmd, cache: map[[2]string]checkedVoice{}, warnings: warnings}

	name, _ := cmd.Flags().GetString("profile")
	file, _ := cmd.Flags().GetString("profile-file")
	pack, _ := cmd.Flags().GetString("pack")
	if name != "" || file != "" || pack != "" {
		p, source, err := a.ResolveVoiceProfileCmd(cmd)
		if err != nil {
			return nil, err
		}
		v.fixed = p
		channel, _ := cmd.Flags().GetString("channel")
		v.fixedContext = check.VoiceContext{Selection: "override", Applied: p != nil, Source: source, Channel: channel}
		if p != nil {
			v.fixedContext.Name = p.Name
			if err := v.note(CmdContext(cmd), source); err != nil {
				return nil, err
			}
		}
		return v, nil
	}
	return a.projectCheckVoice(cmd, warnings, func(string) (profile.Store, func(), error) {
		return a.VoiceLookupStore(cmd)
	})
}

// projectCheckVoice builds the resolver for the project cmd resolves, with the
// voice store open returns for the project's root.
func (a *App) projectCheckVoice(cmd Command, warnings *voiceWarnings, open func(root string) (profile.Store, func(), error)) (*checkVoice, error) {
	projectPath, err := ResolveProjectPath(cmd)
	if err != nil || projectPath == "" {
		return &checkVoice{app: a, cmd: cmd, cache: map[[2]string]checkedVoice{}, warnings: warnings}, err
	}
	proj, lerr := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if lerr != nil {
		return nil, fmt.Errorf("load project for voice: %w", lerr)
	}
	return a.checkVoiceAt(CmdContext(cmd), cmd, warnings, projectPath, proj, open)
}

// checkVoiceAt builds the resolver for proj, the project whose recipe is
// projectPath, with the voice store open returns for the project's root. An
// empty projectPath is no project, and the resolver answers none.
func (a *App) checkVoiceAt(ctx context.Context, cmd Command, warnings *voiceWarnings, projectPath string, proj *project.KapiProject, open func(root string) (profile.Store, func(), error)) (*checkVoice, error) {
	v := &checkVoice{app: a, cmd: cmd, cache: map[[2]string]checkedVoice{}, warnings: warnings}
	if projectPath == "" {
		return v, nil
	}
	store, release, serr := open(filepath.Dir(projectPath))
	if serr != nil {
		return nil, serr
	}
	v.proj, v.root, v.store, v.release = proj, filepath.Dir(projectPath), store, release
	a.AttachContextAssets(ctx, v.root, proj)
	v.memo = newGovernanceMemo(proj)
	return v, nil
}

// checkTerms resolves the vocabulary in force at a file, the way checkVoice
// resolves the voice profile there. The two halves of the gate are governed at
// the same granularity. A profile that binds its own `termstore:`, or holds
// concepts scoped to it in the store, says which words that region of the
// context space is held to, so one project-wide vocabulary would ignore that
// binding.
//
// Resolution is per governance point, not per file: the store is built once for
// each distinct (profile, channel) a run touches, so a thousand files sitting at
// two points open two vocabularies.
type checkTerms struct {
	app   *App
	cmd   Command
	proj  *project.KapiProject
	root  string
	cache map[termsAt]terms.Terminology
	// mu guards cache, keep, places, declared and canaries.
	mu sync.Mutex
	// memo holds what the run resolved at each point of proj.
	memo *governanceMemo
	// paths places the files the run asks about.
	paths runPaths
	// keep caches keepAt by point, and places the project's places, resolved
	// on first use.
	keep   map[termsAt][]profile.TermRuleSet
	places []placePoint
	// rules is what the project's context operations add at a point: the rules
	// a person widened to the whole workspace, and the candidates nobody has
	// decided on. nil when the project has recorded none.
	rules *contextRules
	// recipe is the project's recipe path, empty outside a project.
	recipe string
	// declared is the recipe's own term rules, read on first use.
	declared *profile.RecipeTermRules
	// sourceLocale is the language the project's content is written in, which
	// a translation's term rules are derived from. Empty is the App's
	// (SourceLocale), which a command-line run resolves once for the whole
	// invocation.
	sourceLocale string
	// named reports that the invocation names a terms store with --termstore,
	// or runs outside a project in a folder with a ./terms.db. The store
	// governs every file.
	named bool
	// canaries holds the voice vocabulary canary outcomes this run has probed
	// (voiceCanary).
	canaries map[voiceCanaryKey]check.CanaryOutcome
	// fingerprints holds a digest of the concepts each store in cache was
	// built from, for the check cache's key (termsFingerprint).
	fingerprints map[terms.Terminology]string
}

// newCheckTerms builds the resolver for one run. Outside a project the
// vocabulary is the terms store the invocation names with --termstore, else the
// ./terms.db of the folder, and with neither the resolver answers nil for every
// file.
func (a *App) newCheckTerms(ctx context.Context, cmd Command) (*checkTerms, error) {
	named, err := a.namedTermsStore(cmd)
	if err != nil {
		return nil, err
	}
	projectPath, err := ResolveProjectPath(cmd)
	if err == nil && projectPath == "" && !named {
		var sel StoreSelection
		sel, err = a.folderTermsStore(cmd)
		named = sel.Bound()
	}
	if err != nil || projectPath == "" {
		return &checkTerms{app: a, cmd: cmd, cache: map[termsAt]terms.Terminology{}, named: named}, err
	}
	proj, lerr := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if lerr != nil {
		return nil, fmt.Errorf("load project for terms: %w", lerr)
	}
	// The project is this run's own, and the run asks about each file's
	// point several times over.
	proj.MemoizeClaims()
	t := a.checkTermsAt(ctx, cmd, projectPath, proj)
	t.named = named
	return t, nil
}

// namedTermsStore reports whether cmd names a terms store with --termstore,
// and refuses one that does not exist. A check that read no vocabulary from a
// store the caller named would report "terms none loaded" beside a pass, which
// reads as a vocabulary the content meets.
func (a *App) namedTermsStore(cmd Command) (bool, error) {
	if cmd == nil || cmd.Flags().Lookup("termstore") == nil {
		return false, nil
	}
	if v, _ := cmd.Flags().GetString("termstore"); v == "" {
		return false, nil
	}
	sel, err := a.ResolveTermsStore(cmd, project.GovernancePoint{})
	if err != nil {
		return false, err
	}
	if err := requireNamedTermsStore(cmd, sel); err != nil {
		return false, err
	}
	return true, nil
}

// governs reports whether the resolver has a vocabulary to resolve: a
// project's, the store the invocation names, or the one of the folder.
func (t *checkTerms) governs() bool {
	return t != nil && (t.proj != nil || t.named)
}

// checkTermsAt builds the resolver for proj, the project whose recipe is
// projectPath. An empty projectPath is no project.
func (a *App) checkTermsAt(ctx context.Context, cmd Command, projectPath string, proj *project.KapiProject) *checkTerms {
	t := &checkTerms{app: a, cmd: cmd, cache: map[termsAt]terms.Terminology{}}
	if projectPath == "" {
		return t
	}
	t.proj, t.root, t.recipe = proj, filepath.Dir(projectPath), projectPath
	a.AttachContextAssets(ctx, t.root, proj)
	t.memo = newGovernanceMemo(proj)
	// A candidate is advice, and advice is not worth failing a check to
	// produce: a workspace a sandbox cannot open, or a log this build cannot
	// read, leaves the run with the vocabulary the project's own stores carry.
	t.rules, _ = a.newContextRules(cmd, projectPath)
	if t.rules != nil && t.rules.proj == proj {
		t.rules.memo = t.memo
	}
	return t
}

// contextAt is what the project's context operations add at a point.
func (t *checkTerms) contextAt(point project.GovernancePoint) (contextop.Resolution, error) {
	if t == nil || t.rules == nil {
		return contextop.Resolution{}, nil
	}
	return t.rules.at(point)
}

// keepAt is the renames held at the project's other places and not at a
// point, as rules against the new wording there (keepRuleSets): the same
// rules the context answer and the rules files name as "keep as it is". It
// answers nil outside a project, for the project-wide point, and for comments,
// which the answer names no such rule for either.
func (t *checkTerms) keepAt(point project.GovernancePoint) ([]profile.TermRuleSet, error) {
	if t == nil || t.proj == nil || point.Comments || point.Path == "" {
		return nil, nil
	}
	rc, err := t.resolve(point)
	if err != nil || rc == nil {
		return nil, err
	}
	key := termsCacheKey(t.proj, t.memo, rc, point)
	t.mu.Lock()
	defer t.mu.Unlock()
	if sets, ok := t.keep[key]; ok {
		return sets, nil
	}
	all, sel, err := t.app.storeConcepts(t.cmd, point)
	if err != nil {
		return nil, err
	}
	var sets []profile.TermRuleSet
	if len(all) > 0 {
		if t.places == nil {
			t.places = placePoints(t.proj, t.app.rulePlaces(t.proj, t.root), point.At)
		}
		here := sel.Holding(all)
		sets = keepRuleSets(rulesElsewhere(t.proj, t.places, sel.Path, all, here, "", point.At))
	}
	if t.keep == nil {
		t.keep = map[termsAt][]profile.TermRuleSet{}
	}
	t.keep[key] = sets
	return sets, nil
}

// coordinatesAt is the coordinates of one point, nil when the project has
// recorded no context operations.
func (t *checkTerms) coordinatesAt(point project.GovernancePoint) (map[string]string, error) {
	if t == nil || t.rules == nil {
		return nil, nil
	}
	return t.rules.coordinatesAt(point)
}

// ProjectTermsForFile resolves the vocabulary decided for one file:
// the terms bound at the point that file sits at, or nil outside a project.
//
// It is what `kapi check` runs its vocabulary gate against, exported so an
// embedded surface runs the same gate rather than a quieter one. A surface that
// passed no terminology reported only what a voice profile forbids and stayed
// silent about every term the project itself retired, which is a different
// answer about the same file.
func (a *App) ProjectTermsForFile(ctx context.Context, cmd Command, file string) (terms.Terminology, error) {
	resolver, err := a.newCheckTerms(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return resolver.forFile(ctx, file)
}

// projectTermsAt is ProjectTermsForFile at a point the caller resolved for file.
func (a *App) projectTermsAt(ctx context.Context, cmd Command, point project.GovernancePoint, file string) (terms.Terminology, error) {
	resolver, err := a.newCheckTerms(ctx, cmd)
	if err != nil || resolver == nil || resolver.proj == nil {
		return nil, err
	}
	return resolver.forPoint(ctx, point, file)
}

// rulesFor returns the term rules a translation of file into target is held to:
// the rules the terms bound at the file's point give for that language, and the
// term rules the recipe declares for it, as the ship gate resolves them
// (gateTermRules), for content in the resolver's source language. Outside a
// project they are the rules of the store --termstore names, else of the
// folder's ./terms.db, and with neither there are none.
func (t *checkTerms) rulesFor(file, target string) ([]profile.TermRule, error) {
	if !t.governs() {
		return nil, nil
	}
	t.mu.Lock()
	if t.declared == nil {
		declared, err := declaredTermRules(t.proj, t.root)
		if err != nil {
			t.mu.Unlock()
			return nil, err
		}
		t.declared = &declared
	}
	declared := *t.declared
	t.mu.Unlock()
	source := t.sourceLocale
	if source == "" {
		source = t.app.SourceLocale()
	}
	return t.app.gateTermRules(t.cmd, declared, source, target, t.app.governancePointIn(&t.paths, t.root, file))
}

// forFile returns the vocabulary governing one file, or nil when nothing binds
// one there.
func (t *checkTerms) forFile(ctx context.Context, file string) (terms.Terminology, error) {
	if !t.governs() {
		return nil, nil
	}
	return t.forPoint(ctx, t.app.governancePointIn(&t.paths, t.root, file), file)
}

// resolve returns the governance the project resolves at a point, nil outside
// a project.
func (t *checkTerms) resolve(point project.GovernancePoint) (*project.ResolvedGovernance, error) {
	if t == nil || t.proj == nil {
		return nil, nil
	}
	return t.app.resolveGovernanceIn(t.cmd, t.memo, t.proj, point)
}

// termsCacheKey is what the terms held at a point are cached under: the
// profile and channel governing there, and every coordinate the point sits
// at, since a concept scoped to a declared axis holds at one collection and
// not at its neighbour under the same profile.
func termsCacheKey(proj *project.KapiProject, memo *governanceMemo, rc *project.ResolvedGovernance, point project.GovernancePoint) termsAt {
	if proj == nil {
		return termsAt{profile: rc.Profile, channel: rc.Channel}
	}
	coordinates := memo.coordinatesAt(proj, point, rc)
	parts := make([]string, 0, len(coordinates))
	for name, value := range coordinates {
		parts = append(parts, strconv.Quote(name)+"="+strconv.Quote(value))
	}
	slices.Sort(parts)
	return termsAt{profile: rc.Profile, channel: rc.Channel, inProject: true, coordinates: strings.Join(parts, ",")}
}

// termsAt is the key termsCacheKey returns. coordinates lists the point's
// coordinates as quoted name=value pairs, sorted.
type termsAt struct {
	profile, channel string
	inProject        bool
	coordinates      string
}

// forPoint returns the vocabulary governing a point. file names what is being
// checked, for an error.
func (t *checkTerms) forPoint(ctx context.Context, point project.GovernancePoint, file string) (terms.Terminology, error) {
	rc, err := t.app.resolveGovernanceIn(t.cmd, t.memo, t.proj, point)
	if err != nil {
		return nil, err
	}
	key := termsCacheKey(t.proj, t.memo, rc, point)
	// The lock is held while the store is built, so concurrent files at one
	// point build it once.
	t.mu.Lock()
	defer t.mu.Unlock()
	if tb, ok := t.cache[key]; ok {
		return tb, nil
	}

	concepts, err := t.app.projectConcepts(t.cmd, point)
	if err != nil {
		return nil, err
	}
	var tb terms.Terminology
	if len(concepts) > 0 {
		// Unlimited: the store holds exactly the vocabulary the project
		// decided, and a cap would enforce a silently truncated one.
		mem := terms.NewInMemoryStore(terms.WithMaxConcepts(0))
		for _, c := range concepts {
			if aerr := mem.AddConcept(ctx, c); aerr != nil {
				return nil, fmt.Errorf("load the vocabulary governing %s: %w", DisplayName(file), aerr)
			}
		}
		tb = mem
		if t.fingerprints == nil {
			t.fingerprints = map[terms.Terminology]string{}
		}
		t.fingerprints[tb] = conceptsFingerprint(concepts)
	}
	t.cache[key] = tb
	return tb, nil
}

// termsFingerprint is a digest of the concepts tb, a store forPoint built,
// holds: "" for no store, and a digest no store matches for one this resolver
// did not build, so the check cache never serves findings for it.
func (t *checkTerms) termsFingerprint(tb terms.Terminology) string {
	if tb == nil {
		return ""
	}
	if t == nil {
		return unfingerprinted
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if fp, ok := t.fingerprints[tb]; ok {
		return fp
	}
	return unfingerprinted
}

// governancePointIn is the point a source file sits at: its own, when the
// file is inside the project and its ignore rules leave it alone, and the
// project default otherwise. paths places the file, reading the working
// directory and each root's ignore rules once for the run. A nil paths reads
// them for this file.
func (a *App) governancePointIn(paths *runPaths, root, file string) project.GovernancePoint {
	abs := paths.abs(file)
	if rel, ok := projectRelPath(root, abs); ok && !paths.ignores(root, rel) {
		point := a.GovernancePointFor("", rel)
		point.NoReader = a.NoReaderFor(abs)
		return point
	}
	return a.GovernancePointFor("", "")
}

// checkedVoice caches a loaded profile together with the resolution that selected it.
type checkedVoice struct {
	profile *profile.VoiceProfile
	context check.VoiceContext
}

// at returns the effective profile at a point a file's content or its
// comments sit at, and its selection metadata. A profile the invocation named,
// or no project, answers the same at every point.
func (v *checkVoice) at(ctx context.Context, point project.GovernancePoint) (*profile.VoiceProfile, check.VoiceContext, error) {
	if v.fixed != nil || v.proj == nil {
		return v.forPoint(ctx, project.GovernancePoint{})
	}
	return v.forPoint(ctx, point)
}

// forPoint returns the profile governing a point and its selection metadata.
func (v *checkVoice) forPoint(ctx context.Context, point project.GovernancePoint) (*profile.VoiceProfile, check.VoiceContext, error) {
	if v.fixed != nil {
		return v.fixed, v.fixedContext, nil
	}
	if v.proj == nil {
		return nil, check.VoiceContext{Selection: "none"}, nil
	}
	rc, err := v.app.resolveGovernanceIn(v.cmd, v.memo, v.proj, point)
	if err != nil {
		return nil, check.VoiceContext{}, err
	}
	key := [2]string{rc.Profile, rc.Channel}
	// The lock is held while the profile loads, so concurrent files at one
	// point load it once and note its warnings once.
	v.mu.Lock()
	defer v.mu.Unlock()
	if cached, ok := v.cache[key]; ok {
		return cached.profile, cached.context, nil
	}
	p, source, found, err := v.app.resolveVoiceForGovernance(ctx, v.root, v.store, rc, VoiceResolveOptions{Point: point})
	if err != nil {
		return nil, check.VoiceContext{}, err
	}
	if !found {
		p = nil
	} else if err := v.note(ctx, source); err != nil {
		return nil, check.VoiceContext{}, err
	}
	selected := check.VoiceContext{Selection: "project", Applied: p != nil, Source: source, Profile: rc.Profile, Channel: rc.Channel}
	if p != nil {
		selected.Name = p.Name
	}
	v.cache[key] = checkedVoice{profile: p, context: selected}
	return p, selected, nil
}
