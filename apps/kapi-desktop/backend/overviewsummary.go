package backend

// The Overview: the page a project tab opens on. It shows the project's content
// files, what applies to them, and four counts (files, blocks, rules and
// findings), with the suggestions that wait for a person beside them.
//
// OverviewSummary answers the whole page in one call, from what the app already
// holds: the resolved recipe, the block cache the store sync keeps current,
// the operation log and the stores bound to the project, and the last checks
// run over the whole project. It reads no file the store sync has not read,
// runs no check and writes nothing.

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/screens"
)

// overviewSummaryTimeout bounds the reads behind one OverviewSummary call.
const overviewSummaryTimeout = 30 * time.Second

// mapCheckTally is what the Overview keeps of a checks run over the whole project.
type mapCheckTally struct {
	at       time.Time
	findings int
	// byFile counts findings by the file's absolute path.
	byFile map[string]int
	// result is the run itself, which the checks panel opens on.
	result *CheckRunResult
}

// recordStoreRead notes that the store sync found the block cache current with
// the files on disk now.
func (op *openProject) recordStoreRead(at time.Time) {
	op.mapMu.Lock()
	defer op.mapMu.Unlock()
	op.storeReadAt = at
}

// recordCheck keeps the counts of a checks run over the whole project.
func (op *openProject) recordCheck(res *CheckRunResult, at time.Time) {
	t := &mapCheckTally{at: at, byFile: map[string]int{}, result: res}
	for _, f := range res.Files {
		t.byFile[f.Path] += len(f.Findings)
		t.findings += len(f.Findings)
	}
	op.mapMu.Lock()
	defer op.mapMu.Unlock()
	op.lastCheck = t
}

// replaceCheckedFile puts one file's findings, from a checks run over that
// file alone in the same target languages, in place of that file's entry in
// the last whole-project run, so the Overview and the Checks page count what the
// file holds after a fix. path is the file's absolute path. The verdict and
// the score are decided again over every file's findings; a run that did not
// run stays one that did not run, and so does one whose files hold no content
// once nothing in them fails. With no whole-project run recorded there
// is nothing to replace.
func (op *openProject) replaceCheckedFile(path string, one *CheckRunResult) {
	file := CheckFileResult{Path: path}
	for _, f := range one.Files {
		if f.Path == path {
			file.Doc = f.Doc
			file.Findings = append(file.Findings, f.Findings...)
		}
	}
	op.mapMu.Lock()
	defer op.mapMu.Unlock()
	last := op.lastCheck
	if last == nil || last.result == nil {
		return
	}
	res := *last.result
	res.Files = make([]CheckFileResult, 0, len(last.result.Files))
	placed := false
	for _, f := range last.result.Files {
		if f.Path == path {
			if !placed {
				res.Files = append(res.Files, file)
				placed = true
			}
			continue
		}
		res.Files = append(res.Files, f)
	}
	if !placed {
		res.Files = append(res.Files, file)
	}
	var scored []check.Finding
	failing := false
	for _, f := range res.Files {
		for _, d := range f.Findings {
			scored = append(scored, check.Finding{Category: d.Category, Fails: d.Fails, Suggested: d.Suggested})
			failing = failing || d.Fails
		}
	}
	res.Score = check.CalculateScore(scored).Overall
	if res.Verdict != string(check.VerdictDidNotRun) {
		res.Pass = !failing
		res.Verdict = string(check.VerdictFailed)
		if res.Pass {
			res.Verdict = string(check.VerdictPassed)
		}
		if res.Pass && len(res.NoContent) > 0 && len(res.NoContent) == len(res.Files) {
			// The last failing finding was on a document property, and no
			// file holds content the run could pass.
			res.Pass = false
			res.Verdict = string(check.VerdictDidNotRun)
			res.DidNotRunCause = check.CauseNothingToCheck
			for _, f := range res.NoContent {
				res.DidNotRun = append(res.DidNotRun, f.String())
			}
		}
	}
	t := &mapCheckTally{at: last.at, byFile: map[string]int{}, result: &res}
	for _, f := range res.Files {
		t.byFile[f.Path] += len(f.Findings)
		t.findings += len(f.Findings)
	}
	op.lastCheck = t
}

// coversProject reports whether a checks run with this filter covers the
// whole project: every file, and every target language the recipe declares.
// Only such a run is the one the Overview counts findings from.
func coversProject(filter ProjectFilter, proj *project.KapiProject) bool {
	if filter.FilesNarrowed() {
		return false
	}
	if proj == nil {
		return true
	}
	checked := make(map[string]bool, len(filter.Languages))
	for _, l := range filter.Languages {
		checked[l] = true
	}
	targets, err := canonicalLocales(localeStrings(proj.Defaults.TargetLanguages))
	if err != nil {
		return false
	}
	for _, l := range targets {
		if !checked[l] {
			return false
		}
	}
	return true
}

// LastProjectChecks returns the last checks run over the whole project in
// this session, the run the Overview's findings count is read from, so the checks
// panel opens on the findings that count names. Nil when none has run.
func (a *App) LastProjectChecks(tabID string) (*CheckRunResult, error) {
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil, fmt.Errorf("project tab %q not found", tabID)
	}
	_, check := op.mapReads()
	if check == nil {
		return nil, nil
	}
	return check.result, nil
}

// mapReads returns what this session recorded for the Map.
func (op *openProject) mapReads() (time.Time, *mapCheckTally) {
	op.mapMu.Lock()
	defer op.mapMu.Unlock()
	return op.storeReadAt, op.lastCheck
}

// OverviewSummary answers the Overview of the project a tab holds in one call. A tab
// holding a project's context alone answers with zeros.
func (a *App) OverviewSummary(tabID string) (*screentypes.OverviewSummaryDTO, error) {
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil, fmt.Errorf("project tab %q not found", tabID)
	}
	out := &screentypes.OverviewSummaryDTO{
		ProjectKey:      string(op.workspaceKey),
		TargetLanguages: []string{},
		FileRows:        []screentypes.OverviewFileDTO{},
		Suggestions:     []screentypes.MapSuggestionDTO{},
	}
	if op.contextOnly || op.Project == nil || op.Path == "" {
		return out, nil
	}
	// Asked before the suggestions are read, so an answer that is not looking
	// holds everything the look found.
	out.Looking = op.looking()
	if err := a.checkProjectOnDisk(op); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), overviewSummaryTimeout)
	defer cancel()

	targets, err := canonicalLocales(localeStrings(op.Project.Defaults.TargetLanguages))
	if err != nil {
		return nil, err
	}
	out.TargetLanguages = append(out.TargetLanguages, targets...)

	pctx := project.NewProjectContext(op.Project, op.Path)
	resolved, err := pctx.ResolveContent(a.formatReg)
	if err != nil {
		return nil, fmt.Errorf("resolve content: %w", err)
	}

	readAt, check := op.mapReads()
	if !readAt.IsZero() {
		out.ReadAt = readAt.UTC().Format(time.RFC3339Nano)
	}
	if check != nil {
		n := check.findings
		out.Findings = &n
		out.CheckedAt = check.at.UTC().Format(time.RFC3339Nano)
	}

	blocksByFile, err := a.mapBlockCounts(ctx, op)
	if err != nil {
		return nil, err
	}
	out.ReadFiles = len(blocksByFile)

	seen := map[string]bool{}
	for _, rf := range resolved {
		rel := filepath.ToSlash(rf.Relative)
		if seen[rel] {
			continue
		}
		seen[rel] = true
		row := screentypes.OverviewFileDTO{
			Path:       rf.Path,
			Relative:   rel,
			Format:     rf.Format,
			Collection: rf.Collection,
			Blocks:     blocksByFile[rel],
		}
		if check != nil {
			row.Findings = check.byFile[rf.Path]
		}
		out.Blocks += row.Blocks
		out.FileRows = append(out.FileRows, row)
	}
	out.Files = len(out.FileRows)
	screens.SortOverviewFiles(out.FileRows)

	rules, err := a.mapRuleCount(ctx, op)
	if err != nil {
		return nil, err
	}
	out.Rules = rules

	if op.workspaceKey != "" {
		if err := a.mapSuggestions(ctx, op, out); err != nil {
			return nil, err
		}
	}
	out.Assistant = a.assistantState(ctx, op)
	out.Steps = a.overviewSteps(ctx, op, out, check)
	return out, nil
}

// assistantState is one state for the assistants of the tab's project:
// outdated when one of them is, connected when at least one is. It is empty for
// a tab with no checkout, which has no files to connect an assistant through,
// and for a state that cannot be read.
func (a *App) assistantState(ctx context.Context, op *openProject) string {
	root, ok := projectRoot(op)
	if !ok {
		return ""
	}
	a.mu.RLock()
	recipe := op.Path
	a.mu.RUnlock()
	hosts, err := a.assistantHosts(ctx, recipe, root)
	if err != nil {
		return ""
	}
	state := screentypes.AssistantNotConnected
	for _, h := range hosts {
		if h.Outdated {
			return screentypes.AssistantOutdated
		}
		if h.Connected {
			state = screentypes.AssistantConnected
		}
	}
	return state
}

// overviewSteps reads the first project's steps for the Overview: none for a tab
// with no project key or whose steps the person dismissed. A state it cannot
// read counts as a step not taken, so the step stays on the list. The run the
// app makes when it opens a project gives the count of what fails, and is not
// the check a person takes as a step.
func (a *App) overviewSteps(ctx context.Context, op *openProject, out *screentypes.OverviewSummaryDTO, run *mapCheckTally) []screentypes.OverviewStepDTO {
	if op.workspaceKey == "" || a.overviewStepsDismissed(string(op.workspaceKey)) {
		return nil
	}
	a.mu.RLock()
	recipe := op.Path
	a.mu.RUnlock()
	state := screens.OverviewStepState{Awaiting: out.Awaiting, Decided: out.Rules > 0}
	taken, terr := a.hostEngine().ProjectStepsTaken(ctx, recipe)
	if terr == nil {
		state.Decided = state.Decided || taken.Decided
		state.Checked = taken.Checked
	}
	if run != nil && run.result != nil && run.result.Verdict != string(check.VerdictDidNotRun) {
		state.Current = run.at.After(taken.RulesChanged)
		for _, f := range run.result.Files {
			for _, d := range f.Findings {
				if d.Fails {
					state.Failing++
				}
			}
		}
	}
	state.Connected = out.Assistant == screentypes.AssistantConnected || out.Assistant == screentypes.AssistantOutdated
	if _, onServer, err := project.RecipeVenue(recipe); err == nil {
		state.Shared = onServer
	}
	return screens.OverviewSteps(state)
}

// localeStrings turns the recipe's target languages into strings.
func localeStrings[L ~string](in []L) []string {
	out := make([]string, 0, len(in))
	for _, l := range in {
		out = append(out, string(l))
	}
	return out
}

// mapBlockCounts counts the block cache's blocks by the file they were read
// from, project-relative and slash-separated. It counts the blocks the status
// counts (translatable ones), so the Overview's total matches the collections'.
// A project with no block cache yet counts none, and reading it creates no
// store.
func (a *App) mapBlockCounts(ctx context.Context, op *openProject) (map[string]int, error) {
	counts := map[string]int{}
	db, ok := a.existingProjectStore(op) //nolint:contextcheck // the store opens under the engine's own context, as GetProjectStatus opens it
	if !ok {
		return counts, nil
	}
	if has, err := db.HasBlocks(ctx); err != nil || !has {
		return counts, nil //nolint:nilerr // an unreadable or empty cache counts no blocks, as GetProjectStatus treats it
	}
	store := db.BlocksAutocommit()
	if store == nil {
		return counts, nil
	}
	sess, err := store.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("open block store session: %w", err)
	}
	defer func() { _ = sess.Close() }()
	translatable := true
	for b, berr := range sess.Blocks(blockstore.BlockFilter{Translatable: &translatable}) {
		if berr != nil {
			return nil, fmt.Errorf("read blocks: %w", berr)
		}
		counts[filepath.ToSlash(b.Properties.File)]++
	}
	return counts, nil
}

// mapRuleCount counts the rules in force across the project's places, the
// count `kapi explain` reports, through host.ProjectRuleCount.
func (a *App) mapRuleCount(ctx context.Context, op *openProject) (int, error) {
	a.mu.RLock()
	recipe := op.Path
	a.mu.RUnlock()
	n, err := a.hostEngine().ProjectRuleCount(ctx, recipe)
	if err != nil {
		return 0, fmt.Errorf("count rules: %w", err)
	}
	return n, nil
}

// mapSuggestions fills the items awaiting a decision from the project's
// digest, the same read the Decide view makes, with each item's evidence
// counted from the operation that carries it.
func (a *App) mapSuggestions(ctx context.Context, op *openProject, out *screentypes.OverviewSummaryDTO) error {
	digest, err := a.hostEngine().ContextDigest(ctx, host.ContextDigestRequest{Key: op.workspaceKey})
	if err != nil {
		return fmt.Errorf("read the project's suggestions: %w", err)
	}
	log, err := a.hostEngine().ContextOperations(ctx, host.ContextLogRequest{
		Project:  op.Path,
		Subjects: true,
	})
	if err != nil {
		return fmt.Errorf("read the suggestions' evidence: %w", err)
	}
	evidence := make(map[string][]optypes.Evidence, len(log.Operations))
	for _, r := range log.Operations {
		evidence[r.ID] = r.Evidence
	}
	var suggested []screentypes.DigestItem
	for _, theme := range digest.Suggested {
		for _, g := range theme.Groups {
			suggested = append(suggested, g.Items...)
		}
	}
	rows := screens.MapSuggestionRows(digest.Conflicts, suggested, evidence)
	out.Suggestions = append(out.Suggestions, rows.Rows...)
	out.Conflicts, out.Suggested = rows.Conflicts, rows.Suggested
	out.Awaiting = out.Conflicts + out.Suggested
	return nil
}
