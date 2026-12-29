package host

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/host/screens"
)

// `kapi explain`: the project, and one file, for a person.
//
// The Overview (LookProject) counts the project's files, blocks, rules, findings and
// waiting suggestions. The Reader (LookFile) draws one file's blocks with each
// finding under the words it is about, and the rules that hold there.
//
// The findings are the check command's report, the rules the by-location
// context answer, and the suggestions the digest review reads, so each number
// here is one another command prints. The assembly is cobra-free, so the
// desktop can draw the same Map.

// LookProject is the Overview: what a project holds and where it stands.
type LookProject struct {
	// Project is the project's name.
	Project string `json:"project"`
	// Files are the content files the recipe declares, project-relative and
	// slash-separated, with what each holds.
	Files []LookFileSummary `json:"files"`
	// Blocks counts the blocks read from Files.
	Blocks int `json:"blocks"`
	// Rules counts the rules in force across the project's places: the terms,
	// the voice's pattern rules, and the rules a person kept.
	Rules int `json:"rules"`
	// Findings is the number of findings `kapi check` reports over the
	// project's content.
	Findings int `json:"findings"`
	// Failing is how many of Findings fail the check.
	Failing int `json:"failing"`
	// Suggests counts what waits for a person in `kapi rules`:
	// suggestions, and disagreements between them.
	Suggests int `json:"suggests"`
	// Suggestions are those, one line each.
	Suggestions []LookSuggestion `json:"suggestions,omitempty"`
	// Languages is the multilingual standing, present only when the recipe
	// declares a target language.
	Languages *LookLanguages `json:"languages,omitempty"`
	// Source is set for a project with no content read: the source line
	// `kapi status` prints for it.
	Source *SourceCoverage `json:"source,omitempty"`
	// Steps are the first project's steps with what each has left, as the
	// desktop's Overview lists them. Empty for a project with no content read
	// and for one that has taken the steps that stay done.
	Steps []screentypes.OverviewStepDTO `json:"steps,omitempty"`
	// Assistant is the state of the project's assistants: connected, outdated
	// (connected, with files for `kapi connect` to update) or not_connected.
	Assistant string `json:"assistant"`
	// Next is the command to run next: the first step not done, or
	// `kapi check` once every step is.
	Next string `json:"next"`
}

// LookFileSummary is one file on the Map.
type LookFileSummary struct {
	Path     string `json:"path"`
	Blocks   int    `json:"blocks"`
	Findings int    `json:"findings"`
	// Unread names why the file could not be read, empty when it was.
	Unread string `json:"unread,omitempty"`
}

// LookSuggestion is one suggestion waiting for a person.
type LookSuggestion struct {
	// ID is what `kapi rules --keep` takes.
	ID string `json:"id"`
	// Kind is the mark the line carries: Name, Word, Note, Memory, or
	// Disagreement.
	Kind string `json:"kind"`
	// Text is the rule, the note or the disagreement.
	Text string `json:"text"`
	// Evidence is what the suggestion stands on, as review counts it.
	Evidence string `json:"evidence,omitempty"`
}

// LookLanguages is the one line of language standing the Overview carries.
type LookLanguages struct {
	// Languages counts the source language and the target languages.
	Languages int `json:"languages"`
	// AwaitingReview counts the blocks `kapi status --review` lists.
	AwaitingReview int `json:"awaiting_review"`
}

// lookOverviewFiles caps the files the Overview lists, and lookMapSuggestions the
// suggestions. The counts above them are always whole.
const (
	lookOverviewFiles  = 20
	lookMapSuggestions = 10
)

// LookProject assembles the Overview for the project cmd resolves.
func (a *App) LookProject(cmd Command) (*LookProject, error) {
	prog := a.StartProgress(cmd, "reading the project")
	defer prog.Done()
	a.InitRegistries()
	ctx := CmdContext(cmd)
	recipe, err := RequireProjectPath(cmd)
	if err != nil {
		return nil, err
	}
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	root := filepath.Dir(recipe)
	// A pass that cannot run leaves the Overview to count what the log holds.
	_ = a.FirstLook(ctx, recipe)
	pcmd := lookCommand(ctx, recipe)
	a.applyProjectSourceLang(pcmd)

	out := &LookProject{Project: proj.Name, Files: []LookFileSummary{}}
	// The project's content is resolved once, for the Overview's files, the
	// formats it reads them in, and the check it runs.
	pctx := project.NewProjectContext(proj, filepath.Join(root, "x.kapi"))
	resolved, err := pctx.ResolveContent(a.FormatReg)
	if err != nil {
		return nil, err
	}
	files := sourcePaths(resolved)
	pcmd.SetContext(withResolvedSources(CmdContext(pcmd), root, files))
	formats := a.checkFormatsResolved(pcmd, proj, pctx.ProjectDir, resolved)
	useCheckFormats(pcmd, formats)
	// The counts, the rules and the languages line are kept in the project
	// snapshot and served again while nothing they are computed from has
	// changed. The suggestions, the steps and the assistant are read each time.
	snap := a.openProjectSnapshot(ctx, snapshotInputs{
		purpose: "explain", recipe: recipe,
		files: a.lookInputFiles(proj, root, resolved),
		run:   resolutionDigest(resolved),
	})
	defer snap.close()
	var kept lookKept
	served := snap.lookup(&kept)
	if served {
		kept.restore(out)
	}
	// complete is false for a check that lacks findings of this run.
	complete := true
	// Each file is read once, by the check: the Overview counts the blocks of
	// the check's read of it, or of the read the check cache recorded for it.
	if !served {
		err = a.withParseCache(root, func() error {
			cwd, cwdErr := os.Getwd()
			checkRoot, checkLang := a.projectRoot(), a.SourceLocale()
			// A file no format claims is not read, by the Overview or by the
			// check's reader. Any other file waits for the check, under the name
			// the check gives it.
			decided, counted := make([]bool, len(files)), make([]bool, len(files))
			waiting := map[string][]int{}
			for i, file := range files {
				out.Files = append(out.Files, LookFileSummary{Path: projectRel(root, file)})
				if name, _ := formats.forFile(a, file); name == "" && a.NoReaderFor(file) {
					out.Files[i].Unread = "no reader for " + cmp.Or(filepath.Ext(file), filepath.Base(file))
					decided[i] = true
					continue
				}
				spelled := file
				if cwdErr == nil {
					spelled = checkSpelling(cwd, file)
				}
				waiting[spelled] = append(waiting[spelled], i)
			}
			// unreadable lists the extensions no format claims, in the order of
			// the files.
			var unreadable []string
			for i, file := range files {
				if decided[i] {
					unreadable = appendUnique(unreadable, filepath.Ext(file))
				}
			}
			if len(waiting) == 0 {
				out.Source = &SourceCoverage{Unreadable: unreadable}
				return nil
			}
			// count fills in one file's summary from the read the check made of
			// it. A file the check did not read under the Overview's arguments is
			// read here: under the check's arguments, then as the Overview reads
			// it, which names why it cannot be read.
			count := func(i int, read *overviewRead) int {
				counted[i] = true
				file := files[i]
				summary := &out.Files[i]
				name, cfg := formats.forFile(a, file)
				if cwdErr == nil {
					spelled := checkSpelling(cwd, file)
					if n, ok := read.blocksUnder(newReadKey(checkRoot, spelled, name, cfg, checkLang)); ok {
						summary.Blocks = n
						return n
					}
				}
				overviewReads.Add(1)
				var blocks []*model.Block
				var rerr error
				readAsChecked := false
				if cwdErr == nil {
					if blocks, rerr = a.readBlocksAs(ctx, checkRoot, checkSpelling(cwd, file), name, cfg, checkLang); rerr == nil {
						readAsChecked = true
					}
				}
				if !readAsChecked {
					blocks, rerr = a.readBlocksAs(ctx, root, file, name, cfg, a.SourceLang)
				}
				if rerr != nil {
					summary.Unread = lookUnreadReason(a, file, name, rerr)
				}
				summary.Blocks = countLookBlocks(blocks)
				return summary.Blocks
			}
			// The check names each file once, in the order of files, so a name's
			// first waiting file is the one it means.
			tally := &overviewTally{onFile: func(file string, read *overviewRead) int {
				queue := waiting[file]
				if len(queue) == 0 {
					return 0
				}
				waiting[file] = queue[1:]
				return count(queue[0], read)
			}}
			restore := useOverviewTally(pcmd, tally)  //nolint:contextcheck // the tally joins the values already on pcmd's context (its bound formats), which ctx lacks
			report, cerr := a.ComputeCheck(pcmd, nil) //nolint:contextcheck // ctx travels on pcmd (NewEnvCommand), which computeCheck reads through CmdContext
			restore()
			if cerr != nil {
				return fmt.Errorf("check the project's content: %w", cerr)
			}
			// A file the check did not reach is read here.
			for i := range files {
				if !decided[i] && !counted[i] {
					tally.blocks += count(i, nil)
				}
			}
			out.Blocks = tally.blocks
			if out.Blocks == 0 {
				out.Source = &SourceCoverage{Unreadable: unreadable}
				return nil
			}
			out.Findings, out.Failing = report.Summary.Findings, report.Summary.Failing
			complete = !grammarCheckStopped(report)
			byFile := map[string]int{}
			for _, d := range report.Findings {
				if d.Location.File != "" {
					byFile[projectRel(root, cwdAbs(d.Location.File))]++
				}
			}
			for i := range out.Files {
				out.Files[i].Findings = byFile[out.Files[i].Path]
			}
			return nil
		})
	}
	if err != nil {
		return nil, err
	}

	out.Assistant = a.AssistantState(ctx, recipe, root)
	if out.Source == nil {
		if !served {
			prog.Phase("counting rules", 0)
			out.Rules = a.lookRuleCount(pcmd, proj, root, files)
		}
		if digest, derr := a.ContextDigest(ctx, ContextDigestRequest{Project: recipe}); derr == nil {
			out.Suggestions = lookSuggestions(digest)
			out.Suggests = len(out.Suggestions)
		}
		if !served && proj.DeclaresTargetLanguages() {
			prog.Phase("summarizing languages", 0)
			out.Languages = a.lookLanguages(ctx, proj, root, recipe, resolved)
		}
		state := screens.OverviewStepState{
			Awaiting:  out.Suggests,
			Decided:   out.Rules > 0 || a.lookDecided(ctx, recipe),
			Checked:   true,
			Current:   true,
			Failing:   out.Failing,
			Connected: out.Assistant != screentypes.AssistantNotConnected,
		}
		if _, onServer, verr := project.RecipeVenue(recipe); verr == nil {
			state.Shared = onServer
		}
		out.Steps = screens.OverviewSteps(state)
	}
	if !served && complete {
		a.recordProjectSnapshot(ctx, snap, keepLook(out))
	}

	slices.SortStableFunc(out.Files, func(x, y LookFileSummary) int {
		if c := cmp.Compare(y.Findings, x.Findings); c != 0 {
			return c
		}
		return cmp.Compare(strings.ToLower(x.Path), strings.ToLower(y.Path))
	})
	out.Next = lookNext(out)
	return out, nil
}

// lookKept is the part of the Overview the project snapshot keeps: the parts
// computed from the content, the governance and the stores.
type lookKept struct {
	Files     []LookFileSummary `json:"files"`
	Blocks    int               `json:"blocks"`
	Rules     int               `json:"rules"`
	Findings  int               `json:"findings"`
	Failing   int               `json:"failing"`
	Languages *LookLanguages    `json:"languages,omitempty"`
	Source    *SourceCoverage   `json:"source,omitempty"`
}

// keepLook is what the snapshot keeps of m.
func keepLook(m *LookProject) lookKept {
	return lookKept{Files: m.Files, Blocks: m.Blocks, Rules: m.Rules, Findings: m.Findings, Failing: m.Failing, Languages: m.Languages, Source: m.Source}
}

// restore puts the kept parts on m.
func (k lookKept) restore(m *LookProject) {
	m.Files, m.Blocks, m.Rules, m.Findings, m.Failing, m.Languages, m.Source = k.Files, k.Blocks, k.Rules, k.Findings, k.Failing, k.Languages, k.Source
	if m.Files == nil {
		m.Files = []LookFileSummary{}
	}
}

// lookInputFiles are the files the Overview reads: the content the project
// resolved, each translation its units name, present or not, and the ignore
// files at the root.
func (a *App) lookInputFiles(proj *project.KapiProject, root string, resolved []project.ResolvedFile) []string {
	files := make([]string, 0, len(resolved)*2)
	for _, rf := range resolved {
		files = append(files, rf.Path)
	}
	if proj.DeclaresTargetLanguages() {
		for _, u := range a.unitsOf(proj, root, resolved, "") {
			if u.TargetPath != "" {
				files = append(files, u.TargetPath)
			}
		}
	}
	return append(files, filepath.Join(root, ".kapiignore"), filepath.Join(root, ".gitignore"))
}

// resolutionDigest is what content resolution decided for each file: its
// path, its format and the recipe entries that claim it.
func resolutionDigest(resolved []project.ResolvedFile) string {
	type entry struct {
		Path     string `json:"p"`
		Format   string `json:"f"`
		Coll     int    `json:"c"`
		Item     int    `json:"i"`
		Comments bool   `json:"m,omitempty"`
		Only     bool   `json:"o,omitempty"`
	}
	entries := make([]entry, len(resolved))
	for i, rf := range resolved {
		entries[i] = entry{Path: rf.Path, Format: rf.Format, Coll: rf.CollectionIndex, Item: rf.ItemIndex, Comments: rf.CommentItem != nil, Only: rf.CommentsOnly()}
	}
	return digestJSON(entries)
}

// lookStepCommands is the command that takes each step.
var lookStepCommands = map[string]string{
	screentypes.StepDecide:  "kapi rules",
	screentypes.StepCheck:   "kapi check",
	screentypes.StepFix:     "kapi fix",
	screentypes.StepConnect: "kapi connect",
	screentypes.StepShare:   "kapi init --server",
}

// lookNext is the Overview's next command: adding content for a project with none
// read, then the first step with something to do, then fixing what fails, and
// `kapi check` when nothing is left. Deciding and fixing have something to do
// while they count something.
func lookNext(m *LookProject) string {
	if m.Source != nil {
		return "kapi add <pattern>"
	}
	for _, st := range m.Steps {
		counts := st.ID == screentypes.StepDecide || st.ID == screentypes.StepFix
		if !st.Done && (st.Count > 0 || !counts) {
			return lookStepCommands[st.ID]
		}
	}
	switch {
	case m.Suggests > 0:
		return "kapi rules"
	case m.Failing > 0:
		return "kapi fix"
	default:
		return "kapi check"
	}
}

// lookCommand is the command the Overview and the Reader run the check and the
// context answer through: the project at recipe, its output discarded.
func lookCommand(ctx context.Context, recipe string) *EnvCommand {
	cmd := NewEnvCommand(ctx, "look")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.Flags().String(projectFlagName, recipe, "")
	return cmd
}

// ProjectRuleCount counts the rules in force across the places the files of
// the project at recipe sit at: the count the Overview reports, in `kapi explain`
// and on the desktop. It reads the project's stores and its context log and
// creates neither.
func (a *App) ProjectRuleCount(ctx context.Context, recipe string) (int, error) {
	a.InitRegistries()
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return 0, fmt.Errorf("load project: %w", err)
	}
	root := filepath.Dir(recipe)
	files, err := a.projectSourceFiles(proj, root)
	if err != nil {
		return 0, err
	}
	pcmd := lookCommand(withExistingStoresOnly(ctx), recipe)
	a.applyProjectSourceLang(pcmd)
	return a.lookRuleCount(pcmd, proj, root, files), nil
}

// lookRuleCount counts the rules in force across the places the project's
// files sit at: one answer per point, as the rules files read them, added to
// one rulesview.RuleTally so each rule counts once however many points hold
// it.
func (a *App) lookRuleCount(cmd Command, proj *project.KapiProject, root string, files []string) int {
	// Counting writes no terms, so each terms store is read once for the
	// count, however many points ask for its concepts.
	prevCtx := cmd.Context()
	cmd.SetContext(withConceptMemo(CmdContext(cmd)))
	defer cmd.SetContext(prevCtx)
	at := a.GovernanceInstant()
	// One layout answers every point, so the content it resolves to find a
	// translation's source is resolved once for the count.
	var layout *projectChangeLayout
	if projectPath, err := ResolveProjectPath(cmd); err == nil && projectPath != "" {
		layout, _ = a.newProjectLayout(ChangeServiceOptions{Project: projectPath})
	}
	points := map[rulesPoint]bool{}
	var tally rulesview.RuleTally
	samples := append([]string{filepath.Join(root, rulesRootSample)}, files...)
	keys := rulesPointKeys(CmdContext(cmd), proj, root, samples, at)
	for i, file := range samples {
		key := keys[i]
		if points[key] {
			continue
		}
		points[key] = true
		req := ContextPointRequest{Path: file, Limit: 1 << 16, rulesOnly: true, layout: layout}
		src, release := a.ContextSourcesAt(cmd, req)
		res, err := ResolveContextAt(CmdContext(cmd), src, req)
		release()
		if err != nil {
			continue
		}
		for _, r := range res.Rules {
			tally.AddWordRule(r.Say, r.Not, r.Locale)
		}
		for _, n := range res.EstablishedNotes {
			tally.AddNote(n.Operation)
		}
		tally.AddVoice(src.Voice)
	}
	return tally.Len()
}

// rulesPointKeys is rulesPointKey for each of samples, computed on a pool of
// workers: a project's files share a handful of points, and finding the point
// of each file is most of the count's work.
func rulesPointKeys(ctx context.Context, proj *project.KapiProject, root string, samples []string, at time.Time) []rulesPoint {
	const chunk = 256
	keys := make([]rulesPoint, len(samples))
	work := func(_ context.Context, c int) struct{} {
		for i := c * chunk; i < min(len(samples), (c+1)*chunk); i++ {
			keys[i] = rulesPointKey(proj, projectRel(root, samples[i]), at)
		}
		return struct{}{}
	}
	_ = orderedEach(ctx, (len(samples)+chunk-1)/chunk, checkWorkers(), work, func(int, struct{}) error { return nil })
	return keys
}

// lookSuggestions lists what review asks a person about: each disagreement,
// then each suggestion a person can keep or drop.
func lookSuggestions(d ContextDigest) []LookSuggestion {
	var out []LookSuggestion
	seen := map[string]bool{}
	for _, c := range d.Conflicts {
		id := ""
		if len(c.Sides) > 0 {
			id = c.Sides[0].Short
		}
		for _, s := range c.Sides {
			seen[s.ID] = true
		}
		out = append(out, LookSuggestion{ID: id, Kind: "Disagreement", Text: strings.TrimSuffix(c.Reason, ".")})
	}
	for _, t := range d.Suggested {
		for _, g := range t.Groups {
			for _, it := range g.Items {
				if seen[it.ID] || !(it.Keepable || it.Droppable) {
					continue
				}
				seen[it.ID] = true
				out = append(out, LookSuggestion{
					ID:       it.Short,
					Kind:     lookThemeKind(it.Theme),
					Text:     lookSubjectText(it.Subject, it.Sentence),
					Evidence: it.Standing,
				})
			}
		}
	}
	return out
}

// lookThemeKind is the mark a digest theme carries on the Overview and in the
// Reader, the kinds the desktop's KindIcon draws.
func lookThemeKind(theme string) string {
	switch theme {
	case DigestThemeNames:
		return "Name"
	case DigestThemeWords:
		return "Word"
	case DigestThemeWriting:
		return "Note"
	case DigestThemeMemory:
		return "Memory"
	}
	return capitalize(theme)
}

// capitalize upper-cases the first letter of s.
func capitalize(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 {
		return s
	}
	return strings.ToUpper(string(r)) + s[size:]
}

// lookSubjectText states a suggestion's subject as the Overview's one line: the
// form to write and the forms to avoid, or the note.
func lookSubjectText(s optypes.Subject, sentence string) string {
	if rule, ok := s.Rule(); ok && s.Entry == nil {
		avoid := rule.AllForms()
		switch {
		case rule.Replacement == "":
			return "avoid " + strings.Join(avoid, ", ")
		case len(avoid) == 0:
			return rule.Replacement
		}
		return rule.Replacement + ", not " + strings.Join(avoid, ", ")
	}
	return strings.TrimSuffix(sentence, ".")
}

// lookLanguages counts the languages a multilingual project holds and the
// blocks waiting for review in them, over the project's content as the
// Overview resolved it. A queue that cannot be read leaves the line out.
func (a *App) lookLanguages(ctx context.Context, proj *project.KapiProject, root, recipe string, resolved []project.ResolvedFile) *LookLanguages {
	units := a.unitsOf(proj, root, resolved, "")
	// The languages the recipe declares, and any a unit resolves beyond them.
	locales := map[string]bool{}
	for _, l := range proj.Defaults.TargetLanguages {
		locales[string(l)] = true
	}
	for i := range proj.Collections {
		for _, item := range proj.Collections[i].EffectiveItems() {
			if item.Target != "" {
				for _, l := range item.TargetLanguages {
					locales[string(l)] = true
				}
			}
		}
	}
	for _, u := range units {
		if u.Locale != "" {
			locales[u.Locale] = true
		}
	}
	// The queue `kapi status --review` lists (ReviewQueue), over the same
	// content.
	ctx = ctxOrBackground(ctx)
	a.SourceLang = ResolveSourceLocale("", proj.Defaults.SourceLanguage)
	srcUnits := sourceUnitsOf(proj, root, resolved, false)
	queue, err := a.reviewQueueOf(ctx, proj, root, recipe, units, srcUnits, ReviewQueueOptions{})
	if err != nil {
		return nil
	}
	return &LookLanguages{Languages: 1 + len(locales), AwaitingReview: len(queue.Pending)}
}

// FormatText renders the Map.
func (m *LookProject) FormatText(w io.Writer) error {
	s := output.Theme(w)
	if m.Source != nil {
		writeNoSourceLine(w, m.Source)
		return nil
	}
	read := 0
	for _, f := range m.Files {
		if f.Unread == "" {
			read++
		}
	}
	fmt.Fprintf(w, "%s %s\n\n", s.Title.Render(m.Project), s.Muted.Render("· read "+pluralUnit(read, "file", "files")+" just now"))

	counts := []string{
		pluralUnit(len(m.Files), "file", "files"),
		pluralUnit(m.Blocks, "block", "blocks"),
		pluralUnit(m.Rules, "rule", "rules"),
		pluralUnit(m.Findings, "finding", "findings"),
	}
	// Which findings fail the check, as `kapi check` splits them. All
	// reporting is the plain count.
	if m.Failing > 0 {
		counts = append(counts, fmt.Sprintf("%d failing", m.Failing))
	}
	if m.Suggests > 0 {
		counts = append(counts, fmt.Sprintf("kapi suggests %d", m.Suggests))
	}
	fmt.Fprintf(w, "  %s\n", strings.Join(counts, s.Muted.Render(" · ")))
	if l := m.Languages; l != nil {
		fmt.Fprintf(w, "  %s · %s waiting for review · %s\n",
			pluralUnit(l.Languages, "language", "languages"),
			pluralUnit(l.AwaitingReview, "block", "blocks"),
			s.Muted.Render("kapi status for coverage"))
	}

	if len(m.Suggestions) > 0 {
		fmt.Fprintf(w, "\n%s\n", s.Title.Render("Suggestions"))
		shown := m.Suggestions[:min(len(m.Suggestions), lookMapSuggestions)]
		for _, line := range suggestionLines(s, shown, output.TerminalWidth(w)) {
			fmt.Fprintln(w, line)
		}
		if rest := len(m.Suggestions) - len(shown); rest > 0 {
			fmt.Fprintf(w, "  %s\n", s.Muted.Render(fmt.Sprintf("%d more in kapi rules", rest)))
		}
	}

	if len(m.Files) > 0 {
		fmt.Fprintf(w, "\n%s\n", s.Title.Render("Files"))
		shown := m.Files[:min(len(m.Files), lookOverviewFiles)]
		pathW := 0
		for _, f := range shown {
			pathW = max(pathW, utf8.RuneCountInString(f.Path))
		}
		for _, f := range shown {
			var cells []string
			switch {
			case f.Unread != "":
				cells = append(cells, "not read: "+f.Unread)
			default:
				cells = append(cells, pluralUnit(f.Blocks, "block", "blocks"))
				if f.Findings > 0 {
					cells = append(cells, pluralUnit(f.Findings, "finding", "findings"))
				}
			}
			fmt.Fprintf(w, "  %s  %s\n", padRight(f.Path, pathW), s.Muted.Render(strings.Join(cells, " · ")))
		}
		if rest := len(m.Files) - len(shown); rest > 0 {
			fmt.Fprintf(w, "  %s\n", s.Muted.Render(fmt.Sprintf("%d more files in kapi ls", rest)))
		}
	}

	fmt.Fprintf(w, "\n%s\n", m.NextLine())
	if m.Assistant == screentypes.AssistantOutdated {
		fmt.Fprintln(w, "Update the assistant's files with `kapi connect`.")
	}
	return nil
}

// suggestionLines is one line for each suggestion: its kind, its text and what
// it rests on. The last column starts after the longest text that has one. In a
// terminal of width columns a text is cut where the line would not fit, and
// `kapi rules` has it in full. A width of 0 cuts nothing.
func suggestionLines(s *output.Styles, shown []LookSuggestion, width int) []string {
	const gap = 2
	kindW, evidenceW := 0, 0
	for _, sg := range shown {
		kindW = max(kindW, utf8.RuneCountInString(sg.Kind))
		evidenceW = max(evidenceW, utf8.RuneCountInString(sg.Evidence))
	}
	fit := func(text string, reserved int) string {
		if width <= 0 {
			return text
		}
		room := max(width-gap-kindW-gap-reserved, lookMinTextWidth)
		if utf8.RuneCountInString(text) <= room {
			return text
		}
		return strings.TrimRight(cutRunes(text, room-1), " ,") + "…"
	}
	texts, textW := make([]string, len(shown)), 0
	for i, sg := range shown {
		if sg.Evidence == "" {
			texts[i] = fit(sg.Text, 0)
			continue
		}
		texts[i] = fit(sg.Text, gap+evidenceW)
		textW = max(textW, utf8.RuneCountInString(texts[i]))
	}
	lines := make([]string, len(shown))
	for i, sg := range shown {
		lines[i] = "  " + s.Muted.Render(padRight(sg.Kind, kindW)) + "  " + texts[i]
		if sg.Evidence != "" {
			lines[i] = "  " + s.Muted.Render(padRight(sg.Kind, kindW)) + "  " + padRight(texts[i], textW) + "  " + s.Muted.Render(sg.Evidence)
		}
	}
	return lines
}

// NextLine is the Overview's last line: the next step and how to see one file. A
// project with no content prints its source line in place of it, because that
// line names the step.
func (m *LookProject) NextLine() string {
	var step string
	switch m.Next {
	case "kapi rules":
		step = "Decide with `kapi rules`."
	case "kapi fix":
		step = "Fix what fails with `kapi fix`."
	case "kapi connect":
		step = "Connect your assistant with `kapi connect`."
	case "kapi init --server":
		step = "Share the rules: connect the project to a server with `kapi init --server`."
	default:
		step = "Check with `kapi check`."
	}
	return step + " See a file with `" + CmdExplain + " <path>`."
}

// LookReader is one file as the Reader draws it.
type LookReader struct {
	// Path is the file, project-relative when it sits in the project.
	Path string `json:"path"`
	// Declared reports a file one of the project's collections reads.
	Declared bool `json:"declared"`
	// Note is the line the Reader opens with when the file is not one the
	// project declares.
	Note string `json:"note,omitempty"`
	// Blocks are the file's blocks in file order.
	Blocks []LookBlock `json:"blocks"`
	// Findings counts the findings the check reports for the file, and
	// Document holds the ones that sit on no block of it.
	Findings int           `json:"findings"`
	Document []LookFinding `json:"document,omitempty"`
	// Rules are what the context answer for the file holds, in its order.
	Rules []LookRule `json:"rules,omitempty"`

	width int
}

// LookBlock is one block with the findings on it.
type LookBlock struct {
	// ID is the block's reference as kapi inspect and kapi check name it.
	ID string `json:"id"`
	// Text is the block's text as the Reader draws it: inline codes as their
	// display form, line breaks as spaces.
	Text     string        `json:"text"`
	Findings []LookFinding `json:"findings,omitempty"`
}

// LookFinding is one finding, placed in its block's text.
type LookFinding struct {
	check.Diagnostic
	// Span is the rune range of Text the finding is about. Absent when the
	// check located the finding at the block alone.
	Span *LookSpan `json:"span,omitempty"`
	// Label is the line drawn under it.
	Label string `json:"label"`
}

// LookSpan is a half-open rune range [Start, End) of a block's Text.
type LookSpan struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// LookRule is one rule that holds at the file.
type LookRule struct {
	// Kind is the mark the line carries: Name, Word, Tone, Note, or a
	// suggestion's kind.
	Kind string `json:"kind"`
	// Rule is the rule as a line.
	Rule string `json:"rule"`
	// Status is established or suggested.
	Status string `json:"status"`
	// From is where the rule is held, or who recorded it.
	From string `json:"from,omitempty"`
	// At is when it was recorded, when the answer carries it.
	At string `json:"at,omitempty"`

	// avoid are the forms a word rule avoids, which mark a finding on one of
	// them with the rule's kind.
	avoid []string
}

// LookFile assembles the Reader for the file at path, relative to the working
// directory. A file the project's collections do not read is read anyway, by
// its extension, and drawn without rules.
func (a *App) LookFile(cmd Command, path string) (*LookReader, error) {
	a.InitRegistries()
	ctx := CmdContext(cmd)
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if info, serr := os.Stat(abs); errors.Is(serr, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: no such file", path)
	} else if serr != nil {
		return nil, serr
	} else if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory: "+CmdExplain+" <path> draws one file, and "+CmdExplain+" the whole project", path)
	}
	recipe, err := ResolveProjectPath(cmd)
	if err != nil {
		return nil, err
	}
	pcmd := lookCommand(ctx, recipe)
	if recipe == "" {
		pcmd = NewEnvCommand(ctx, "look")
		pcmd.SetOut(io.Discard)
		pcmd.SetErr(io.Discard)
		pcmd.Flags().Bool(detachedFlagName, true, "")
	}
	a.applyProjectSourceLang(pcmd)

	out := &LookReader{Path: path, Blocks: []LookBlock{}, width: output.TerminalWidth(cmd.OutOrStdout())}
	root := ""
	if recipe != "" {
		root = filepath.Dir(recipe)
		if spelled, inside := rootSpelled(root, abs); inside {
			abs = spelled
			out.Path, _ = underRoot(root, abs)
		}
	}

	err = a.withParseCache(cmp.Or(root, filepath.Dir(abs)), func() error {
		// The file's format is bound as it is asked about, and the check reads
		// the same binding.
		formats, ferr := a.newCheckFormatsFor(pcmd, true)
		if ferr != nil {
			return ferr
		}
		useCheckFormats(pcmd, formats) //nolint:contextcheck // the formats join the values already on pcmd's context, which ctx lacks
		_, out.Declared = formats.lookup(abs)
		name, cfg := formats.forFile(a, abs)
		blocks, rerr := a.readBlocksAs(ctx, a.projectRoot(), abs, name, cfg, a.SourceLang)
		if rerr != nil {
			return NoReaderError(rerr, DisplayName(path), name, a.discoveredPlugins()...)
		}
		var report check.Report
		var cerr error
		if out.Declared {
			report, cerr = a.ComputeDeclaredCheck(pcmd, []string{abs}) //nolint:contextcheck // ctx travels on pcmd (NewEnvCommand), which computeCheck reads through CmdContext
		} else {
			report, cerr = a.ComputeCheck(pcmd, []string{abs}) //nolint:contextcheck // ctx travels on pcmd (NewEnvCommand), which computeCheck reads through CmdContext
		}
		if cerr != nil {
			return fmt.Errorf("check %s: %w", path, cerr)
		}
		out.Findings = report.Summary.Findings
		out.place(lookBlocks(blocks), report.Findings)
		return nil
	})
	if err != nil {
		return nil, err
	}
	switch {
	case recipe == "":
		out.Note = "not in a kapi project"
	case !out.Declared:
		out.Note = "not in the project's collections"
	default:
		out.Rules = a.lookRulesAt(pcmd, abs)
		out.markTermFindings()
	}
	return out, nil
}

// markTermFindings gives a finding on a word the kind of the rule that avoids
// it, so a finding and the rule it comes from carry one mark.
func (r *LookReader) markTermFindings() {
	kinds := map[string]string{}
	for _, rule := range r.Rules {
		for _, form := range rule.avoid {
			if _, held := kinds[fold(form)]; !held {
				kinds[fold(form)] = rule.Kind
			}
		}
	}
	for i := range r.Blocks {
		for j := range r.Blocks[i].Findings {
			f := &r.Blocks[i].Findings[j]
			kind, ok := kinds[fold(f.Metadata["term"])]
			if f.Check != "terms" || !ok {
				continue
			}
			if old := lookCheckKind(f.Diagnostic); strings.HasPrefix(f.Label, old+": ") {
				f.Label = kind + ": " + strings.TrimPrefix(f.Label, old+": ")
			}
		}
	}
}

// place sets each finding on the block it names, at the range it names.
func (r *LookReader) place(blocks []*model.Block, findings []check.Diagnostic) {
	index := map[string]int{}
	runs := make([][]model.Run, len(blocks))
	for i, b := range blocks {
		runs[i] = b.SourceRuns()
		index[blockKey(b)] = i
		r.Blocks = append(r.Blocks, LookBlock{ID: blockKey(b), Text: lookDisplayText(runs[i])})
	}
	for _, d := range findings {
		f := LookFinding{Diagnostic: d, Label: lookFindingLabel(d)}
		i, ok := index[d.Location.Block]
		if !ok {
			if d.Location.Block != "" {
				f.Label = d.Location.Block + ": " + f.Label
			}
			r.Document = append(r.Document, f)
			continue
		}
		f.Span = lookSpan(runs[i], d.Location.Anchor)
		r.Blocks[i].Findings = append(r.Blocks[i].Findings, f)
	}
	for i := range r.Blocks {
		slices.SortStableFunc(r.Blocks[i].Findings, func(x, y LookFinding) int {
			return cmp.Compare(spanStart(x.Span), spanStart(y.Span))
		})
	}
}

// spanStart orders findings with a range by where it starts, and the ones
// without after them.
func spanStart(s *LookSpan) int {
	if s == nil {
		return 1 << 30
	}
	return s.Start
}

// lookBlocks keeps the blocks that hold content, as kapi inspect lists them.
func lookBlocks(blocks []*model.Block) []*model.Block {
	out := make([]*model.Block, 0, len(blocks))
	for _, b := range blocks {
		if model.RunsHygieneText(b.SourceRuns()) != "" {
			out = append(out, b)
		}
	}
	return out
}

// countLookBlocks is len(lookBlocks(blocks)).
func countLookBlocks(blocks []*model.Block) int {
	n := 0
	for _, b := range blocks {
		if model.RunsHygieneText(b.SourceRuns()) != "" {
			n++
		}
	}
	return n
}

// lookDisplayText is a block's text as a page shows it: the number a field
// gives, nothing for a bookmark, any other inline code in its display form, and
// every line break a space, so one rune is one column.
func lookDisplayText(runs []model.Run) string {
	return strings.Join(lookPieces(runs), "")
}

// lookPieces is what each run contributes to lookDisplayText.
func lookPieces(runs []model.Run) []string {
	texts := model.PageTexts(runs)
	out := make([]string, len(runs))
	for i, r := range runs {
		text, ok := texts[r.Ph]
		switch {
		case r.Ph != nil && ok:
		case r.Ph != nil && model.CodeKindOf(r.Ph.Type, r.Ph.SubType) == model.CodeKindBreak:
			text = " "
		case r.Ph != nil && model.CodeKindOf(r.Ph.Type, r.Ph.SubType) == model.CodeKindField:
			text = "{" + model.CodeKindWords[model.CodeKindField] + "}"
		default:
			text = model.FlattenRuns(runs[i : i+1])
		}
		out[i] = strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == '\t' {
				return ' '
			}
			return r
		}, text)
	}
	return out
}

// lookSpan projects a finding's anchor onto the display text: the columns of
// the runs before it, plus its offset into its own run. An anchor into a
// plural or a select, or one the runs no longer hold, has no span.
func lookSpan(runs []model.Run, a *model.Anchor) *LookSpan {
	if a == nil || a.Kind != model.AnchorRange || len(a.Path) > 0 || !a.InBounds(runs) {
		return nil
	}
	pieces := lookPieces(runs)
	col := func(p model.RunPos) int {
		return utf8.RuneCountInString(strings.Join(pieces[:p.Run], "")) + p.Offset
	}
	start, end := col(a.Start), col(a.End)
	if end <= start {
		return nil
	}
	return &LookSpan{Start: start, End: end}
}

// lookFindingLabel is the line under a finding: its kind, then what to write
// instead or what the check says.
func lookFindingLabel(d check.Diagnostic) string {
	kind := lookCheckKind(d)
	text := check.MessageWithAdvice(d.Message, d.Suggestion, d.Metadata)
	if replacement, term := d.Metadata["replacement"], d.Metadata["term"]; d.Check == "terms" && replacement != "" && term != "" {
		// A form of the term is shown as the text has it: "guests, not clients".
		if s := d.Location.Snippet; s != "" && rulesview.SpellingKey(s) != rulesview.SpellingKey(term) {
			term = s
		}
		text = replacement + ", not " + term
	}
	if d.Suggested {
		text += " (suggested)"
	}
	return kind + ": " + text
}

// lookCheckKind marks a finding by the check that raised it: a term about a
// spelling is a Name, any other term a Word, a voice rule Tone, and every
// other check its family.
func lookCheckKind(d check.Diagnostic) string {
	switch d.Check {
	case "terms":
		if r, t := d.Metadata["replacement"], d.Metadata["term"]; r != "" && rulesview.SpellingKey(r) == rulesview.SpellingKey(t) {
			return "Name"
		}
		return "Word"
	case "voice":
		return "Tone"
	}
	return capitalize(d.Check)
}

// lookRulesAt is the context answer for the file at abs as the Reader's rule
// lines, in the order `kapi context <path>` prints them: the voice, the rules
// to say and avoid, the notes a person established, and the suggestions not
// already stated as a rule.
func (a *App) lookRulesAt(cmd Command, abs string) []LookRule {
	req := ContextPointRequest{Path: abs, Limit: DefaultContextTermsLimit}
	src, release := a.ContextSourcesAt(cmd, req)
	defer release()
	res, err := ResolveContextAt(CmdContext(cmd), src, req)
	if err != nil {
		return nil
	}
	var out []LookRule
	if v := src.Voice; v != nil {
		from := "voice " + v.Name
		for _, p := range slices.Concat(v.Style.ProhibitedPatterns, v.Style.RequiredPatterns) {
			if strings.TrimSpace(p.Regex) == "" {
				continue
			}
			out = append(out, LookRule{Kind: "Tone", Rule: cmp.Or(p.Description, p.Regex), Status: string(optypes.StatusEstablished), From: from})
		}
	}
	for _, r := range res.Rules {
		kind := "Word"
		for _, n := range r.Not {
			if r.Say != "" && rulesview.SpellingKey(n) == rulesview.SpellingKey(r.Say) {
				kind = "Name"
			}
		}
		text, avoided := r.Say, r.WordRule().Avoided(strings.Clone)
		switch {
		case r.Say != "" && len(r.Not) > 0:
			text += ", not " + strings.Join(avoided, ", ")
		case r.Say == "":
			text = "avoid " + strings.Join(avoided, ", ")
		}
		out = append(out, LookRule{Kind: kind, Rule: text, Status: string(optypes.StatusEstablished), From: strings.Join(r.From, ", "), avoid: r.Not})
	}
	for _, n := range res.EstablishedNotes {
		out = append(out, LookRule{Kind: "Note", Rule: n.Text, Status: n.Status, From: n.SuggestedBy, At: n.At})
	}
	stated := map[string]bool{}
	for _, r := range res.Rules {
		for _, n := range r.Not {
			stated[fold(n)] = true
		}
	}
	for _, c := range res.Suggestions {
		if c.Kind != string(optypes.SubjectNote) && stated[fold(c.Term)] {
			continue
		}
		rule := LookRule{Status: c.Status, From: c.SuggestedBy, At: c.At, avoid: append([]string{c.Term}, c.Forms...)}
		subject := optypes.Subject{Kind: optypes.SubjectKind(c.Kind), Text: c.Text}
		if c.Kind == string(optypes.SubjectTerm) {
			subject.Term = &coreprofile.TermRule{Term: c.Term, Forms: c.Forms, Replacement: c.Replacement}
		}
		rule.Kind = lookThemeKind(rulesview.ThemeOf(subject))
		rule.Rule = lookSubjectText(subject, c.Text)
		out = append(out, rule)
	}
	return out
}

// FormatText renders the Reader.
func (r *LookReader) FormatText(w io.Writer) error {
	s := output.Theme(w)
	if r.Note != "" {
		fmt.Fprintln(w, s.Muted.Render(r.Note))
	}
	fmt.Fprintf(w, "%s %s\n", s.Title.Render(r.Path),
		s.Muted.Render("· "+pluralUnit(len(r.Blocks), "block", "blocks")+" · "+pluralUnit(r.Findings, "finding", "findings")))
	for _, f := range r.Document {
		fmt.Fprintf(w, "  %s\n", lookLabelStyle(s, f).Render(f.Label))
	}
	fmt.Fprintln(w)

	width := r.width
	if width <= 0 {
		width = lookDefaultWidth
	}
	gutter := 0
	for _, b := range r.Blocks {
		gutter = max(gutter, utf8.RuneCountInString(b.ID))
	}
	gutter = min(gutter, lookGutterMax) + 2
	textW := max(width-gutter, lookMinTextWidth)
	indent := strings.Repeat(" ", gutter)

	for _, b := range r.Blocks {
		lead := s.Muted.Render(padRight(b.ID, gutter))
		if utf8.RuneCountInString(b.ID) > gutter-2 {
			fmt.Fprintln(w, s.Muted.Render(b.ID))
			lead = indent
		}
		text := []rune(b.Text)
		lines := wrapRunes(text, textW)
		for i, ln := range lines {
			if i > 0 {
				lead = indent
			}
			next := len(text)
			if i+1 < len(lines) {
				next = lines[i+1].start
			}
			fmt.Fprintln(w, strings.TrimRight(lead+string(text[ln.start:ln.end]), " "))
			writeCarets(w, s, indent, ln, next, b.Findings, textW)
		}
		for _, f := range b.Findings {
			if f.Span == nil {
				fmt.Fprintf(w, "%s%s\n", indent, lookLabelStyle(s, f).Render(f.Label))
			}
		}
	}

	if len(r.Rules) > 0 {
		fmt.Fprintf(w, "\n%s\n", s.Title.Render("Rules here"))
		kindW, ruleW := 0, 0
		for _, rule := range r.Rules {
			kindW = max(kindW, len(rule.Kind))
			ruleW = max(ruleW, utf8.RuneCountInString(rule.Rule))
		}
		ruleW = min(ruleW, lookRuleWidth)
		for _, rule := range r.Rules {
			line := "  " + s.Muted.Render(padRight(rule.Kind, kindW)) + "  " + padRight(rule.Rule, ruleW)
			if who := lookWho(rule); who != "" {
				line += "  " + s.Muted.Render(who)
			}
			fmt.Fprintln(w, strings.TrimRight(line, " "))
		}
	}

	fmt.Fprintln(w)
	quoted := termtext.ShellArg(r.Path)
	if r.Declared {
		fmt.Fprintf(w, "`kapi check %s` for the report. `kapi context %s` for an assistant.\n", quoted, quoted)
	} else {
		fmt.Fprintf(w, "`kapi check %s` for the report.\n", quoted)
	}
	return nil
}

// Layout of the Reader.
const (
	// lookDefaultWidth is the width a Reader wraps at when its output is not a
	// terminal.
	lookDefaultWidth = 80
	// lookGutterMax caps the block id column; a longer id takes its own line.
	lookGutterMax = 24
	// lookMinTextWidth is the narrowest a wrapped text column gets.
	lookMinTextWidth = 30
	// lookRuleWidth caps the rule column of "Rules here".
	lookRuleWidth = 48
)

// lookWho says who a rule comes from and when: the store or voice that holds
// it, or the actor that recorded it and the day.
func lookWho(r LookRule) string {
	var parts []string
	if r.Status == string(optypes.StatusSuggested) || r.Status == string(optypes.StatusContested) {
		parts = append(parts, r.Status)
	}
	switch {
	case r.From != "" && r.Status == string(optypes.StatusEstablished) && r.At != "":
		parts = append(parts, "kept, recorded by "+r.From)
	case r.From != "" && r.At != "":
		parts = append(parts, "by "+r.From)
	case r.From != "":
		parts = append(parts, "from "+r.From)
	}
	if r.At != "" {
		parts = append(parts, lookDay(r.At))
	}
	return strings.Join(parts, ", ")
}

// lookDay renders an RFC 3339 instant as the day it fell on, or "today".
func lookDay(at string) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return at
	}
	if t.Local().Format(time.DateOnly) == time.Now().Format(time.DateOnly) {
		return "today"
	}
	return t.Local().Format(time.DateOnly)
}

// lookLabelStyle inks a finding that fails as an error and one that reports
// as a warning.
func lookLabelStyle(s *output.Styles, f LookFinding) styleRenderer {
	if f.Fails {
		return s.Error
	}
	return s.Warn
}

// styleRenderer is the part of a lipgloss style the Reader draws with.
type styleRenderer interface{ Render(...string) string }

// runeLine is one wrapped line of a block's text: the half-open rune range
// [start, end) it shows.
type runeLine struct{ start, end int }

// wrapRunes breaks text into lines of at most width runes, at the last space
// that fits, or mid-word when a word is wider than the line. The space a line
// breaks at belongs to neither line.
func wrapRunes(text []rune, width int) []runeLine {
	if len(text) == 0 {
		return []runeLine{{}}
	}
	var lines []runeLine
	start := 0
	for start < len(text) {
		if len(text)-start <= width {
			lines = append(lines, runeLine{start, len(text)})
			break
		}
		end := start + width
		brk := -1
		for i := end; i > start; i-- {
			if text[i] == ' ' {
				brk = i
				break
			}
		}
		if brk < 0 {
			lines = append(lines, runeLine{start, end})
			start = end
			continue
		}
		lines = append(lines, runeLine{start, brk})
		start = brk + 1
	}
	return lines
}

// writeCarets draws, under one wrapped line, a caret under every rune of the
// line a finding covers, then the label of each finding that starts on the
// line, beginning at its first caret.
//
// next is where the following line starts, or the text's length for the last
// line. A finding is labelled on the line it starts on, and one that starts on
// the space a line breaks at is labelled on the line before the break. Labels
// that fit share a row when they do not touch. A label too long for the room
// right of its caret wraps onto the rows below it, at the same column.
func writeCarets(w io.Writer, s *output.Styles, indent string, ln runeLine, next int, findings []LookFinding, textW int) {
	carets := make([]rune, ln.end-ln.start)
	for i := range carets {
		carets[i] = ' '
	}
	fails := false
	type placed struct {
		col   int
		lines []string
		f     LookFinding
	}
	var labels []placed
	for _, f := range findings {
		if f.Span == nil || f.Span.End <= ln.start || f.Span.Start >= next {
			continue
		}
		for i := max(f.Span.Start, ln.start); i < min(f.Span.End, ln.end); i++ {
			carets[i-ln.start] = '^'
		}
		fails = fails || f.Fails
		if f.Span.Start >= ln.start && f.Span.Start < next {
			col := min(f.Span.Start, ln.end) - ln.start
			labels = append(labels, placed{col: col, lines: wrapLabel(f.Label, textW-col), f: f})
		}
	}
	if strings.ContainsRune(string(carets), '^') {
		caretStyle := styleRenderer(s.Warn)
		if fails {
			caretStyle = s.Error
		}
		fmt.Fprintln(w, indent+caretStyle.Render(strings.TrimRight(string(carets), " ")))
	}

	// Pack the one-row labels into rows, left to right, two columns apart. A
	// wrapped label takes rows of its own below them.
	var rows [][]placed
	var wrapped []placed
	for _, p := range labels {
		if len(p.lines) > 1 {
			wrapped = append(wrapped, p)
			continue
		}
		placedRow := false
		for i, row := range rows {
			last := row[len(row)-1]
			if p.col >= last.col+utf8.RuneCountInString(last.lines[0])+2 {
				rows[i] = append(row, p)
				placedRow = true
				break
			}
		}
		if !placedRow {
			rows = append(rows, []placed{p})
		}
	}
	for _, row := range rows {
		var b strings.Builder
		at := 0
		for _, p := range row {
			b.WriteString(strings.Repeat(" ", p.col-at))
			b.WriteString(lookLabelStyle(s, p.f).Render(p.lines[0]))
			at = p.col + utf8.RuneCountInString(p.lines[0])
		}
		fmt.Fprintln(w, indent+b.String())
	}
	for _, p := range wrapped {
		for _, line := range p.lines {
			fmt.Fprintln(w, indent+strings.Repeat(" ", p.col)+lookLabelStyle(s, p.f).Render(line))
		}
	}
}

// lookMinLabelWidth is the narrowest a label wraps to, however near the right
// edge its caret sits.
const lookMinLabelWidth = 16

// wrapLabel breaks a label into rows of at most width runes, at spaces.
func wrapLabel(label string, width int) []string {
	text := []rune(label)
	width = max(width, lookMinLabelWidth)
	var out []string
	for _, ln := range wrapRunes(text, width) {
		out = append(out, string(text[ln.start:ln.end]))
	}
	return out
}

// padRight pads s with spaces to width runes.
func padRight(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-utf8.RuneCountInString(s)))
}

// projectRel names an absolute path inside root by its project-relative,
// slash-separated form, and any other path as it is.
func projectRel(root, path string) string {
	if spelled, inside := rootSpelled(root, path); inside {
		rel, _ := underRoot(root, spelled)
		return rel
	}
	return filepath.ToSlash(path)
}

// cwdAbs makes a path the check reported relative to the working directory
// absolute.
func cwdAbs(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// lookUnreadReason says in a few words why a file could not be read.
func lookUnreadReason(a *App, file, name string, err error) string {
	if a.NoReaderFor(file) && name == "" {
		return "no reader for " + cmp.Or(filepath.Ext(file), filepath.Base(file))
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	return first
}

// appendUnique appends s to list unless list holds it.
func appendUnique(list []string, s string) []string {
	if s == "" || slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}
