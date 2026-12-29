package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/agentrules"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/workspace"
)

// The rules files: a project's context, written where agents load it without a
// tool call (the context retrieval and agent surfaces ADs).
//
// The project's rules go into `.kapi/rules.md`, and each folder that differs
// from the root gets `.claude/rules/kapi-<folder>.md`, scoped by a `paths:`
// list. `kapi check` stays the gate.
//
// kapi owns these files. AGENTS.md and CLAUDE.md import the root file with
// `@.kapi/rules.md`, a line kapi adds only when a person sets the files up. A
// refresh writes kapi's own files alone, deterministically.

const (
	// rulesFileRules caps the rules one file lists, rulesFileKeep the
	// wordings it says to keep, rulesFileNotes the notes a person kept (and,
	// separately, the project's notes it says do not hold), and
	// rulesFileFolders the folders the root file names. What does not fit is
	// counted, with the command that lists it all.
	rulesFileRules   = 20
	rulesFileKeep    = 10
	rulesFileNotes   = 10
	rulesFileFolders = 15
	// rulesFileVoiceLines caps the lines of the voice brief.
	rulesFileVoiceLines = 16
	// rulesFileLineMax caps the length of one line of a file, in characters,
	// so stored text cannot fill an agent's context.
	rulesFileLineMax = 1000
	// rulesSlugMax caps the folder part of a per-folder file's name.
	rulesSlugMax = 80
	// rulesRootSample is the path the root's answer is read for. The rules
	// files are never content (core/ignore), so it resolves at the project's
	// default point whatever the collections claim.
	rulesRootSample = "AGENTS.md"
)

// RulesFileAction is what writing the rules did to one file.
type RulesFileAction string

const (
	// RulesFileCreated: the file did not exist and kapi wrote it.
	RulesFileCreated RulesFileAction = "created"
	// RulesFileUpdated: kapi rewrote its file, or added the import line to a
	// hand-written one.
	RulesFileUpdated RulesFileAction = "updated"
	// RulesFileUnchanged: the file already said this.
	RulesFileUnchanged RulesFileAction = "unchanged"
	// RulesFileRemoved: the section an earlier kapi wrote was taken out of a
	// hand-written file, and the person's own text left in place.
	RulesFileRemoved RulesFileAction = "removed"
	// RulesFileDeleted: kapi deleted a file of its own that no folder needs
	// any more, or a file an earlier kapi created that held nothing but its
	// section.
	RulesFileDeleted RulesFileAction = "deleted"
)

// RulesFile is one file the rules were written to.
type RulesFile struct {
	// Path is project-relative and slash-separated.
	Path   string          `json:"path"`
	Action RulesFileAction `json:"action"`
}

// RulesFilesResult reports what writing the rules files did.
type RulesFilesResult struct {
	// Files are every rules file kapi wrote or considered, by path.
	Files []RulesFile `json:"files"`
	// Migrated reports that this write took the section an earlier kapi
	// wrote out of AGENTS.md and CLAUDE.md files.
	Migrated bool `json:"migrated,omitempty"`
	// Legacy lists the hand-written files that still hold that section. A
	// refresh leaves them as they are and names them; setting the rules
	// files up removes the section.
	Legacy []string `json:"legacy,omitempty"`
	// MaybeStale lists kapi's own folder files the plan no longer writes,
	// left in place because this checkout's context is not known to be
	// complete (App.contextComplete): the rules they state may only not have
	// arrived here yet. They may be stale.
	MaybeStale []string `json:"maybe_stale,omitempty"`
}

// Changed lists the files a write changed.
func (r *RulesFilesResult) Changed() []RulesFile {
	if r == nil {
		return nil
	}
	var out []RulesFile
	for _, f := range r.Files {
		if f.Action != RulesFileUnchanged {
			out = append(out, f)
		}
	}
	return out
}

// FormatText lists every file and what happened to it, then the notice about
// the section an earlier kapi wrote, when there is one.
func (r *RulesFilesResult) FormatText(w io.Writer) error {
	if r == nil || len(r.Files) == 0 {
		_, err := fmt.Fprintln(w, "No rules files: the project's context has no rules yet.")
		return err
	}
	for _, f := range r.Files {
		if _, err := fmt.Fprintf(w, "  rules:  %s (%s)\n", f.Path, f.Action); err != nil {
			return err
		}
	}
	return r.FormatNotice(w)
}

// FormatNotice writes one line about the section earlier versions of kapi
// wrote inside AGENTS.md and CLAUDE.md: that this write moved it out, or that
// it is still there and how to move it. It writes nothing otherwise.
func (r *RulesFilesResult) FormatNotice(w io.Writer) error {
	if notice := r.Notice(); notice != "" {
		_, err := fmt.Fprintln(w, notice)
		return err
	}
	return nil
}

// Notice is what FormatNotice writes, empty when there is nothing to say.
func (r *RulesFilesResult) Notice() string {
	if r == nil {
		return ""
	}
	var lines []string
	if section := r.sectionNotice(); section != "" {
		lines = append(lines, section)
	}
	if len(r.MaybeStale) > 0 {
		lines = append(lines, "warning: "+strings.Join(r.MaybeStale, ", ")+
			" may be stale: no folder's rules call for them, and this checkout's context is not known to be complete, "+
			"so kapi left them in place. Run `kapi context sync` to bring the context up to date and refresh them.")
	}
	return strings.Join(lines, "\n")
}

// sectionNotice is the line about the section an earlier kapi wrote.
func (r *RulesFilesResult) sectionNotice() string {
	switch {
	case r.Migrated:
		return "kapi took its rules section out of AGENTS.md and CLAUDE.md. The rules now live in " +
			agentrules.RootFile + " and " + agentrules.FolderDir + "/" + agentrules.FolderPrefix +
			"*.md, and the root AGENTS.md and CLAUDE.md load them with the line " + agentrules.ImportLine + "."
	case len(r.Legacy) > 0:
		return "warning: " + strings.Join(r.Legacy, ", ") + " still contain the rules section an earlier kapi wrote, " +
			"which kapi no longer updates. The rules now live in " + agentrules.RootFile +
			". Run `kapi context sync --files-only` to remove the old section and add the line " +
			agentrules.ImportLine + " to AGENTS.md and CLAUDE.md."
	}
	return ""
}

// rulesSection is one point's rules, as a section of a folder's file states
// them.
type rulesSection struct {
	// Pattern heads the section when a folder holds files at more than one
	// point. Empty for a folder's only section.
	Pattern string
	// Voice is the voice brief, empty when the folder keeps the root's voice.
	Voice string
	// VoiceReplaces says the voice here takes the place of the root's.
	VoiceReplaces bool
	// NoVoice says no voice is bound here although the root binds one.
	NoVoice bool
	// Limits states the length and modality constraints bound here, empty
	// when they are the root's.
	Limits string
	// Rules are what to write and what not.
	Rules []ContextRule
	// Keep are the wordings a rule held elsewhere leaves as they are.
	Keep []ContextElsewhere
	// Notes are the notes a person kept that hold here, newest first.
	Notes []rulesNote
	// Unheld are the root's notes that do not hold here, newest first.
	Unheld []rulesNote
}

func (s rulesSection) empty() bool {
	return s.Voice == "" && !s.NoVoice && s.Limits == "" && len(s.Rules) == 0 && len(s.Keep) == 0 &&
		len(s.Notes) == 0 && len(s.Unheld) == 0
}

// rulesNote is a note in prose a person kept, as the rules files state it:
// the operation that recorded it and its text on one line.
type rulesNote struct {
	ID   string
	Text string
}

// rulesFolder is what one folder's files say.
type rulesFolder struct {
	Dir      string
	Sections []rulesSection
}

// rulesPlan is every folder's rules for one project.
type rulesPlan struct {
	root     rulesSection
	folders  []rulesFolder
	comments bool
	// wording is the rule of the built-in wording check, empty when the check
	// does not run on the project's content.
	wording string
}

// rulesPointAnswer is the answer at one point, as the rules files read it.
type rulesPointAnswer struct {
	voiceName string
	voice     string
	// limits is the constraints bound at the point, as one line.
	limits    string
	rules     []ContextRule
	elsewhere []ContextElsewhere
	notes     []rulesNote
}

// rulesFilesMu serializes writes to a project's rules files, so two decisions
// made at once cannot interleave their writes.
var rulesFilesMu sync.Mutex

// rulesWriteMode says which files a rules write may touch.
type rulesWriteMode int

const (
	// rulesOwnedOnly writes kapi's own files and nothing else, and names the
	// hand-written files that still hold an earlier kapi's section.
	rulesOwnedOnly rulesWriteMode = iota
	// rulesSetUp also takes an earlier kapi's section out of every AGENTS.md
	// and CLAUDE.md, and adds the import line to the root's. Only a command a
	// person runs to set the rules files up writes in this mode.
	rulesSetUp
)

// WriteRulesFiles sets up a project's rules files. It writes kapi's own
// files, deletes the per-folder files no folder needs any more, and takes the
// section an earlier kapi wrote out of every AGENTS.md and CLAUDE.md. It adds
// the line `@.kapi/rules.md` to the root's AGENTS.md and CLAUDE.md, creating
// them when they do not exist. It edits files a person wrote, so
// only a command a person runs calls it: `kapi init`, `kapi connect`, `kapi
// context sync --files-only` and their desktop counterparts. recipePath names
// the project; empty resolves it the way every command does.
func (a *App) WriteRulesFiles(ctx context.Context, recipePath string) (*RulesFilesResult, error) {
	return a.writeRulesFiles(ctx, recipePath, rulesSetUp, false)
}

// UpdateRulesFiles writes kapi's own rules files for a project and touches no
// other file. A hand-written AGENTS.md or CLAUDE.md that still holds an
// earlier kapi's section is named in the result and left as it is.
func (a *App) UpdateRulesFiles(ctx context.Context, recipePath string) (*RulesFilesResult, error) {
	return a.writeRulesFiles(ctx, recipePath, rulesOwnedOnly, false)
}

// PreviewRulesFiles reports what WriteRulesFiles would do to each rules file
// now, and writes nothing.
func (a *App) PreviewRulesFiles(ctx context.Context, recipePath string) (*RulesFilesResult, error) {
	return a.writeRulesFiles(ctx, recipePath, rulesSetUp, true)
}

func (a *App) writeRulesFiles(ctx context.Context, recipePath string, mode rulesWriteMode, dry bool) (*RulesFilesResult, error) {
	cmd, root, proj, err := a.rulesProject(ctx, recipePath)
	if err != nil {
		return nil, err
	}
	plan, err := a.planRulesFiles(cmd, root, proj)
	if err != nil {
		return nil, err
	}
	recipe, _ := cmd.Flags().GetString(projectFlagName)
	complete := a.contextComplete(ctx, recipe)
	if !dry {
		rulesFilesMu.Lock()
		defer rulesFilesMu.Unlock()
	}
	return writeRulesPlan(projectWrites{ctx: ctx, dry: dry, root: root}, root, plan, mode, complete) //nolint:contextcheck // ctx travels on projectWrites
}

// RefreshRulesFiles rewrites kapi's own rules files for a project that has
// rules files: one with a `.kapi/rules.md`, or whose root AGENTS.md or
// CLAUDE.md still holds an earlier kapi's section. A project that has none was
// set up without them, and is left alone. It reports nil when it wrote nothing
// for that reason. It never edits a hand-written file, so the unattended paths
// (a decision, a sync, `kapi up`) call it.
//
// A checkout whose store has never held the project's context, such as a
// fresh clone before `kapi context sync`, is left alone too, and reports nil:
// its answer would state none of the rules the files were written from, and
// rewriting them from it would delete every folder's file.
func (a *App) RefreshRulesFiles(ctx context.Context, recipePath string) (*RulesFilesResult, error) {
	resolved, err := a.resolveRulesRecipe(ctx, recipePath)
	if err != nil {
		return nil, err
	}
	root := filepath.Dir(resolved)
	if !keepsRulesFiles(root) {
		return nil, nil
	}
	held, err := a.holdsProjectContext(ctx, resolved)
	if err != nil || !held {
		return nil, err
	}
	return a.UpdateRulesFiles(ctx, resolved)
}

// contextComplete reports whether this checkout's context is known to be
// complete, so a folder rules file the plan no longer writes can go: the
// checkout holds the context the rules files are written from, and either
// the project keeps its context on this machine, or the last sync reached
// the backend without an error and left nothing to pull. Anything it cannot
// tell answers false.
func (a *App) contextComplete(ctx context.Context, recipe string) bool {
	held, err := a.holdsProjectContext(ctx, recipe)
	if err != nil || !held {
		return false
	}
	layout, err := project.LayoutFor(recipe)
	if err != nil {
		return false
	}
	info, err := resolveBackend(layout)
	if err != nil {
		return false
	}
	if info.Kind == project.ContextBackendLocal {
		return true
	}
	st := a.ContextSyncStatus(ctx, layout.Root)
	return st != nil && !st.Contacted.IsZero() && st.Error == "" && st.ToPull == 0
}

// holdsProjectContext reports whether this checkout has read the context
// the rules files are written from: its stores hold a concept, a voice
// profile or a recorded decision, or its log holds a context operation, such
// as a kept note. Content memory states no rule, and a run fills it from the
// committed translations alone, so it does not count.
func (a *App) holdsProjectContext(ctx context.Context, recipe string) (bool, error) {
	db, err := a.ProjectDB(ctx, filepath.Dir(recipe))
	if err != nil {
		return false, err
	}
	for _, has := range []func(context.Context) (bool, error){db.HasTerms, db.HasVoice, db.HasDecisions} {
		if held, err := has(ctx); err != nil || held {
			return held, err
		}
	}
	identity, _ := recipeIdentity(recipe)
	if identity == "" {
		return false, nil
	}
	ws, err := a.Workspace(ctx)
	if err != nil {
		return false, err
	}
	ops, err := ws.Select(ctx, workspace.OpQuery{Project: workspace.ProjectKey(identity), KindPrefix: contextop.OpKindPrefix, Limit: 1})
	return len(ops) > 0, err
}

// keepsRulesFiles reports whether a project has rules files a refresh keeps
// current: a `.kapi/rules.md`, or a root AGENTS.md or CLAUDE.md that still
// holds the section an earlier kapi wrote.
func keepsRulesFiles(root string) bool {
	if info, err := rootpath.Stat(root, filepath.Join(root, filepath.FromSlash(agentrules.RootFile))); err == nil && info.Mode().IsRegular() {
		return true
	}
	return rootHoldsLegacySection(root)
}

// HasRulesFiles reports whether an agent in the project reads its rules: the
// project has a `.kapi/rules.md` and its root AGENTS.md or CLAUDE.md loads it,
// or a root file still holds the section an earlier kapi wrote.
func HasRulesFiles(root string) bool {
	if rootHoldsLegacySection(root) {
		return true
	}
	if info, err := rootpath.Stat(root, filepath.Join(root, filepath.FromSlash(agentrules.RootFile))); err != nil || !info.Mode().IsRegular() {
		return false
	}
	for _, name := range agentrules.Names {
		if doc, err := rootpath.ReadFile(root, filepath.Join(root, name)); err == nil && agentrules.Imports(doc) {
			return true
		}
	}
	return false
}

// rootHoldsLegacySection reports whether a root AGENTS.md or CLAUDE.md holds
// the section an earlier kapi wrote.
func rootHoldsLegacySection(root string) bool {
	for _, name := range agentrules.Names {
		if doc, err := rootpath.ReadFile(root, filepath.Join(root, name)); err == nil && agentrules.Holds(doc) {
			return true
		}
	}
	return false
}

// refreshRulesFilesQuietly refreshes a project's rules files after its context
// changed, and leaves a failure unreported: the decision that changed the
// context stands, and the next refresh writes the files again.
func (a *App) refreshRulesFilesQuietly(ctx context.Context, recipePath string) {
	if a.rulesFilesHeld(recipePath) {
		return
	}
	_, _ = a.RefreshRulesFiles(ctx, recipePath)
}

// holdRulesFiles defers the refreshes a run of decisions would make to its
// end, so a review that keeps ten rules writes the files once. The returned
// function releases the hold and refreshes, once, the projects whose context
// changed while it was held.
func (a *App) holdRulesFiles() func(ctx context.Context) {
	a.rulesHold.Lock()
	a.rulesHeld++
	a.rulesHold.Unlock()
	return func(ctx context.Context) {
		a.rulesHold.Lock()
		a.rulesHeld--
		var pending []string
		if a.rulesHeld == 0 {
			for recipe := range a.rulesPending {
				pending = append(pending, recipe)
			}
			a.rulesPending = nil
		}
		a.rulesHold.Unlock()
		slices.Sort(pending)
		for _, recipe := range pending {
			_, _ = a.RefreshRulesFiles(ctx, recipe)
		}
	}
}

// rulesFilesHeld reports whether refreshes are held, noting the project for
// the refresh the hold makes when it ends.
func (a *App) rulesFilesHeld(recipePath string) bool {
	a.rulesHold.Lock()
	defer a.rulesHold.Unlock()
	if a.rulesHeld == 0 {
		return false
	}
	if a.rulesPending == nil {
		a.rulesPending = map[string]bool{}
	}
	a.rulesPending[recipePath] = true
	return true
}

// resolveRulesRecipe resolves the recipe a rules write is for.
func (a *App) resolveRulesRecipe(ctx context.Context, recipePath string) (string, error) {
	cmd := NewEnvCommand(ctx, "rules")
	cmd.Flags().String(projectFlagName, recipePath, "")
	resolved, err := ResolveProjectPath(cmd)
	if err != nil {
		return "", err
	}
	if resolved == "" {
		return "", errors.New("no kapi project: the rules files belong to a project")
	}
	return resolved, nil
}

// rulesProject opens the project a rules write is for, with the command the
// answers are read through.
func (a *App) rulesProject(ctx context.Context, recipePath string) (*EnvCommand, string, *project.KapiProject, error) {
	resolved, err := a.resolveRulesRecipe(ctx, recipePath)
	if err != nil {
		return nil, "", nil, err
	}
	proj, err := project.LoadWithOptions(resolved, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, "", nil, fmt.Errorf("load project for the rules files: %w", err)
	}
	a.AttachContextAssets(ctx, filepath.Dir(resolved), proj)
	cmd := NewEnvCommand(ctx, "rules")
	cmd.Flags().String(projectFlagName, resolved, "")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	return cmd, filepath.Dir(resolved), proj, nil
}

// newProjectRulesPlan is the plan of a project `kapi init` has just written,
// whose context is empty.
func newProjectRulesPlan() rulesPlan { return rulesPlan{wording: wordingRuleFor(nil, "")} }

// planRulesFiles reads the answer at the root and at every place the
// collections read, and decides what each folder's files say.
func (a *App) planRulesFiles(cmd Command, root string, proj *project.KapiProject) (rulesPlan, error) {
	plan := rulesPlan{comments: proj.DeclaresCommentPoint(), wording: wordingRuleFor(proj, proj.Defaults.SourceLanguage)}
	at := a.GovernanceInstant()

	// One answer per point: places that resolve to the same point say the
	// same thing, and a project with many collections has few points.
	answers := map[rulesPoint]rulesPointAnswer{}
	sources := projectSourceLanguages(proj)
	answerFor := func(sample string) (rulesPointAnswer, error) {
		key := rulesPointKey(proj, sample, at)
		if ans, ok := answers[key]; ok {
			return ans, nil
		}
		ans, err := a.rulesAnswerAt(cmd, filepath.Join(root, filepath.FromSlash(sample)), sources)
		if err != nil {
			return rulesPointAnswer{}, err
		}
		answers[key] = ans
		return ans, nil
	}

	base, err := answerFor(rulesRootSample)
	if err != nil {
		return plan, err
	}
	plan.root = rulesSection{Voice: base.voice, Rules: base.rules, Notes: base.notes}

	// The answer at each point a folder holds files at. A folder's sections
	// are decided together, since what one point keeps as it is depends on
	// what the folder's other points write.
	type placeAnswer struct {
		place rulePlace
		ans   rulesPointAnswer
	}
	byDir := map[string][]placeAnswer{}
	seen := map[string]map[rulesPoint]bool{}
	for _, place := range a.rulePlaces(proj, root) {
		if place.Dir != "" {
			if info, serr := rootpath.Stat(root, filepath.Join(root, filepath.FromSlash(place.Dir))); serr != nil || !info.IsDir() {
				continue
			}
		}
		key := rulesPointKey(proj, place.Sample, at)
		if seen[place.Dir][key] {
			continue
		}
		if seen[place.Dir] == nil {
			seen[place.Dir] = map[rulesPoint]bool{}
		}
		seen[place.Dir][key] = true
		ans, aerr := answerFor(place.Sample)
		if aerr != nil {
			return plan, aerr
		}
		byDir[place.Dir] = append(byDir[place.Dir], placeAnswer{place: place, ans: ans})
	}

	dirs := make([]string, 0, len(byDir))
	for dir := range byDir {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		folder := map[[2]string]bool{}
		for _, pa := range byDir[dir] {
			for _, r := range pa.ans.rules {
				folder[wordingKey(r.Say, r.Locale)] = true
			}
		}
		var sections []rulesSection
		for _, pa := range byDir[dir] {
			s := deltaSection(base, pa.ans, folder)
			s.Pattern = pa.place.Pattern
			if !s.empty() && !slices.ContainsFunc(sections, func(o rulesSection) bool { return sameSection(o, s) }) {
				sections = append(sections, s)
			}
		}
		if len(sections) == 0 {
			continue
		}
		sort.SliceStable(sections, func(i, j int) bool { return sections[i].Pattern < sections[j].Pattern })
		if len(sections) == 1 && dir != "" {
			sections[0].Pattern = ""
		}
		// An agent loads the rules files of every folder above the one it
		// works in, so a folder that would repeat the nearest folder above it
		// with rules of its own needs no file.
		if parent := nearestRulesFolder(plan.folders, dir); parent != nil && sameSections(parent.Sections, sections) {
			continue
		}
		plan.folders = append(plan.folders, rulesFolder{Dir: dir, Sections: sections})
	}
	return plan, nil
}

// nearestRulesFolder is the closest folder above dir that has rules of its
// own, among folders sorted by path.
func nearestRulesFolder(folders []rulesFolder, dir string) *rulesFolder {
	for i := len(folders) - 1; i >= 0; i-- {
		f := &folders[i]
		if f.Dir != "" && strings.HasPrefix(dir, f.Dir+"/") {
			return f
		}
	}
	return nil
}

// sameSections reports whether two folders state the same sections.
func sameSections(a, b []rulesSection) bool {
	return slices.EqualFunc(a, b, func(x, y rulesSection) bool {
		return x.Pattern == y.Pattern && sameSection(x, y)
	})
}

// rulesPointKey names the point a path resolves to, so places at one point
// share one answer.
func rulesPointKey(proj *project.KapiProject, sample string, at time.Time) rulesPoint {
	point := project.GovernancePoint{Path: sample, At: at}
	rc, err := proj.ResolveGovernanceFor(point)
	if err != nil || rc == nil {
		return rulesPoint{path: sample}
	}
	coordinates := proj.CoordinatesAt(point, rc)
	axes := make([]string, 0, len(coordinates))
	for axis, value := range coordinates {
		axes = append(axes, strconv.Quote(axis)+"="+strconv.Quote(value))
	}
	sort.Strings(axes)
	return rulesPoint{ref: rc.Ref().String(), voice: rc.VoiceField, termStore: rc.TermStore, axes: strings.Join(axes, ","),
		limits: rc.Constraints.For("").Fingerprint() + fmt.Sprint(rc.Constraints.Allowance) + rc.Constraints.SurfaceGuidance("")}
}

// rulesPoint is the key rulesPointKey returns: the path alone when the path
// resolves to no governance, otherwise what governs there, with the point's
// coordinates as quoted axis=value pairs, sorted.
type rulesPoint struct {
	path, ref, voice, termStore, axes, limits string
}

// rulesAnswerAt reads the rules in force for the file at abs.
func (a *App) rulesAnswerAt(cmd Command, abs string, sources map[string]bool) (rulesPointAnswer, error) {
	req := ContextPointRequest{Path: abs, Limit: 1 << 16, rulesOnly: true}
	src, release := a.ContextSourcesAt(cmd, req)
	defer release()
	res, err := ResolveContextAt(CmdContext(cmd), src, req)
	if err != nil {
		return rulesPointAnswer{}, err
	}
	// Only what is in force reaches the files: the answer's rules are the
	// terms store, the rules a person established or widened, and the voice,
	// and its notes are the ones a person kept. The suggestions nobody has
	// decided about stay out (rulesOnly leaves them out of the answer), so an
	// agent's note stays a suggestion, answered by `kapi context <path>` and
	// review, until a person keeps it.
	out := rulesPointAnswer{voice: strings.TrimSpace(res.VoiceBrief)}
	if res.Limits != nil {
		out.limits = res.Limits.line()
	}
	if res.Voice != nil {
		out.voiceName = res.Voice.Name
	}
	for _, r := range orderRules(res.Rules) {
		if writtenInSource(r.Locale, sources) && ruleAWriterCanBreak(r) {
			out.rules = append(out.rules, r)
		}
	}
	for _, e := range res.Elsewhere {
		if writtenInSource(e.Locale, sources) {
			out.elsewhere = append(out.elsewhere, e)
		}
	}
	for _, n := range res.EstablishedNotes {
		out.notes = append(out.notes, rulesNote{ID: n.Operation, Text: n.Text})
	}
	return neutraliseAnswer(out), nil
}

// orderNotes states each note once, newest first: by operation id, which is
// time-ordered and the same on every machine that holds the log, so the order
// is a function of the log alone and a capped list keeps the notes recorded
// most recently. Two notes with the same text are one line, under the newer
// id. A note with no text states nothing and is left out.
func orderNotes(in []rulesNote) []rulesNote {
	sorted := slices.Clone(in)
	slices.SortStableFunc(sorted, func(a, b rulesNote) int { return strings.Compare(b.ID, a.ID) })
	var out []rulesNote
	seen := map[string]bool{}
	for _, n := range sorted {
		if n.Text == "" || seen[n.Text] {
			continue
		}
		seen[n.Text] = true
		out = append(out, n)
	}
	return out
}

// The rules files are read by an agent writing the project's source. A
// target language is written by kapi's loop rather than by hand, so its rules
// are left out, and so is a term that only names a concept: with nothing to
// avoid it is no rule a writer can break.

// projectSourceLanguages lists the base languages the project's content is
// written in: the recipe's default and every collection's and item's own.
func projectSourceLanguages(proj *project.KapiProject) map[string]bool {
	out := map[string]bool{}
	add := func(l model.LocaleID) {
		if base := baseLanguage(strings.TrimSpace(string(l))); base != "" {
			out[base] = true
		}
	}
	add(proj.Defaults.SourceLanguage)
	for i := range proj.Collections {
		c := &proj.Collections[i]
		add(c.SourceLanguage)
		for _, item := range c.EffectiveItems() {
			add(item.SourceLanguage)
		}
	}
	return out
}

// writtenInSource reports whether a rule stated in loc is one for the
// project's source. A rule with no language holds in every one.
func writtenInSource(loc string, sources map[string]bool) bool {
	return loc == "" || len(sources) == 0 || sources[baseLanguage(loc)]
}

// ruleAWriterCanBreak reports whether a rule asks a writer for anything: a
// wording to avoid, the capitalisation of a name, or leaving a name
// untranslated. A lower-case term with neither only names a concept.
func ruleAWriterCanBreak(r ContextRule) bool {
	if len(r.Not) > 0 {
		return true
	}
	if strings.ToLower(r.Say) != r.Say {
		return true
	}
	note := strings.ToLower(r.Note)
	return strings.Contains(note, "never translate") || strings.Contains(note, "do not translate") ||
		strings.Contains(note, "don't translate")
}

// neutraliseAnswer neutralises every stored value an answer carries into the
// rules files.
func neutraliseAnswer(in rulesPointAnswer) rulesPointAnswer {
	out := rulesPointAnswer{voiceName: in.voiceName, voice: neutraliseBlock(in.voice), limits: neutraliseLine(in.limits)}
	for _, e := range in.elsewhere {
		e.Keep = neutraliseAll(e.Keep)
		e.Instead = neutraliseLine(e.Instead)
		e.HeldIn = neutraliseAll(e.HeldIn)
		out.elsewhere = append(out.elsewhere, e)
	}
	for _, r := range in.rules {
		r.Say = neutraliseLine(r.Say)
		r.Also = neutraliseAll(r.Also)
		r.Not, r.NotAs = neutraliseAll(r.Not), neutraliseKeys(r.NotAs)
		r.Note = neutraliseLine(r.Note)
		out.rules = append(out.rules, r)
	}
	for _, n := range in.notes {
		n.Text = strings.TrimSpace(neutraliseLine(n.Text))
		out.notes = append(out.notes, n)
	}
	out.notes = orderNotes(out.notes)
	return out
}

// The rules files are instructions every agent in the tree loads, and what
// they state is text somebody stored: a term, a note, a voice brief. Stored
// text is written as plain lines in a file kapi owns, so it cannot
// open an HTML comment or a code block, or start a heading that reads
// as an instruction of its own, and no line runs past rulesFileLineMax.

// neutraliseLine renders a stored value as part of one line: whitespace,
// newlines included, collapsed to single spaces.
func neutraliseLine(s string) string {
	return neutralise(strings.Join(strings.Fields(s), " "))
}

// neutraliseAll neutralises each of a list of stored values.
func neutraliseAll(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = neutraliseLine(s)
	}
	return out
}

// neutraliseKeys neutralises the wordings that a map is keyed by.
func neutraliseKeys(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for word, value := range in {
		out[neutraliseLine(word)] = value
	}
	return out
}

// neutraliseBlock neutralises stored text line by line, keeping its lines.
func neutraliseBlock(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = neutralise(l)
	}
	return strings.Join(lines, "\n")
}

// withoutEmDashes rewrites the em dashes in stored text, since prose written
// into a project carries none: a single dash that introduces what follows,
// with no colon or comma before it, becomes a colon, and any other becomes a comma, so
// a pair around an aside reads as commas.
func withoutEmDashes(line string) string {
	const dash = "—"
	if !strings.Contains(line, dash) {
		return line
	}
	line = strings.ReplaceAll(line, " "+dash+" ", dash)
	if i := strings.Index(line, dash); strings.Count(line, dash) == 1 && !strings.ContainsAny(line[:i], ":,") {
		return line[:i] + ": " + line[i+len(dash):]
	}
	return strings.ReplaceAll(line, dash, ", ")
}

// neutralise removes the markup that could change how a line reads: comment
// delimiters, code fences and a leading heading marker.
func neutralise(line string) string {
	line = withoutEmDashes(line)
	for {
		next := line
		for _, m := range []string{"<!--", "-->", "```", "~~~"} {
			next = strings.ReplaceAll(next, m, "")
		}
		if next == line {
			break
		}
		line = next
	}
	if t := strings.TrimLeft(line, " \t"); strings.HasPrefix(t, "#") {
		line = strings.TrimLeft(t, "# \t")
	}
	return line
}

// capLineLength shortens every line of a rendered section to rulesFileLineMax
// characters.
func capLineLength(section string) string {
	lines := strings.Split(section, "\n")
	for i, l := range lines {
		if r := []rune(l); len(r) > rulesFileLineMax {
			lines[i] = string(r[:rulesFileLineMax-1]) + "…"
		}
	}
	return strings.Join(lines, "\n")
}

// orderRules puts the rules that rule a wording out ahead of the conventions,
// keeping the answer's order within each, so a capped list keeps the rules an
// agent must not break.
func orderRules(rules []ContextRule) []ContextRule {
	out := make([]ContextRule, 0, len(rules))
	for _, r := range rules {
		if len(r.Not) > 0 {
			out = append(out, r)
		}
	}
	for _, r := range rules {
		if len(r.Not) == 0 {
			out = append(out, r)
		}
	}
	return out
}

// deltaSection is what a place's files hold beyond the root's: the rules the
// root does not state, the root's rules that do not hold here as wording to
// keep, the rules held elsewhere that leave a wording as it is here, and the
// voice when it is not the root's. Notes are compared by their text: the notes
// that hold here and the root does not state, and the root's notes that do not
// hold here.
//
// folder holds the wordingKey of every rule in force at any point of the
// place's folder. A rule the folder holds for some of its files is written
// in the folder's file, so the folder never also keeps the wording that rule
// renames: an agent reading one file for the folder cannot be told both.
func deltaSection(base, here rulesPointAnswer, folder map[[2]string]bool) rulesSection {
	var s rulesSection
	baseKeys := map[[3]string]bool{}
	for _, r := range base.rules {
		baseKeys[ruleKey(r)] = true
	}
	hereKeys := map[[3]string]bool{}
	mentioned := map[string]bool{}
	for _, r := range here.rules {
		hereKeys[ruleKey(r)] = true
		for _, w := range append(append([]string{r.Say}, r.Not...), r.Also...) {
			mentioned[fold(w)] = true
		}
		if !baseKeys[ruleKey(r)] {
			s.Rules = append(s.Rules, r)
		}
	}
	for _, r := range base.rules {
		if hereKeys[ruleKey(r)] || folder[wordingKey(r.Say, r.Locale)] || r.Say == "" || len(r.Not) == 0 || mentioned[fold(r.Say)] {
			continue
		}
		var keep []string
		for _, n := range oldWordings(r.Not, r.Say) {
			if !mentioned[fold(n)] {
				keep = append(keep, n)
			}
		}
		if len(keep) > 0 {
			s.Keep = append(s.Keep, ContextElsewhere{Keep: keep, Instead: r.Say, HeldIn: []string{"the rest of the project"}, Locale: r.Locale})
		}
	}
	for _, e := range here.elsewhere {
		if !folder[wordingKey(e.Instead, e.Locale)] {
			s.Keep = append(s.Keep, e)
		}
	}
	s.Keep = mergeKeep(s.Keep)
	baseNotes, hereNotes := map[string]bool{}, map[string]bool{}
	for _, n := range base.notes {
		baseNotes[n.Text] = true
	}
	for _, n := range here.notes {
		hereNotes[n.Text] = true
		if !baseNotes[n.Text] {
			s.Notes = append(s.Notes, n)
		}
	}
	for _, n := range base.notes {
		if !hereNotes[n.Text] {
			s.Unheld = append(s.Unheld, n)
		}
	}
	switch {
	case here.voice != "" && here.voice != base.voice:
		s.Voice = here.voice
		s.VoiceReplaces = base.voice != ""
	case here.voice == "" && base.voice != "":
		s.NoVoice = true
	}
	switch {
	case here.limits != "" && here.limits != base.limits:
		s.Limits = here.limits
	case here.limits == "" && base.limits != "":
		s.Limits = "None: the project's limits do not apply to these files."
	}
	return s
}

// mergeKeep states each wording to keep once: two rules held at different
// places that would rename the same wording to the same thing are one line,
// naming every place.
func mergeKeep(in []ContextElsewhere) []ContextElsewhere {
	var out []ContextElsewhere
	type keepLine struct{ keep, instead, locale string }
	index := map[keepLine]int{}
	for _, e := range in {
		keep := make([]string, len(e.Keep))
		for i, k := range e.Keep {
			keep[i] = strconv.Quote(strings.ToLower(k))
		}
		key := keepLine{strings.Join(keep, ","), fold(e.Instead), e.Locale}
		if i, ok := index[key]; ok {
			out[i].HeldIn = dedupeStrings(append(out[i].HeldIn, e.HeldIn...))
			continue
		}
		index[key] = len(out)
		e.HeldIn = slices.Clone(e.HeldIn)
		out = append(out, e)
	}
	return out
}

// wordingKey identifies a rule by the wording it asks for and the language it
// is stated in, which is what a wording to keep names as Instead.
func wordingKey(say, locale string) [2]string {
	return [2]string{fold(say), locale}
}

// ruleKey identifies a rule by its wordings, with the part of speech of those it
// avoids. The wordings it avoids are quoted, so a wording holding a comma stays one
// wording.
func ruleKey(r ContextRule) [3]string {
	not := make([]string, len(r.Not))
	for i, n := range r.Not {
		not[i] = check.WithPartOfSpeech(strconv.Quote(fold(n)), r.NotAs[n])
	}
	sort.Strings(not)
	return [3]string{fold(r.Say), strings.Join(not, ","), r.Locale}
}

// sameSection reports whether two sections state the same rules, so a folder
// whose places all agree states them once.
func sameSection(a, b rulesSection) bool {
	a.Pattern, b.Pattern = "", ""
	return renderSectionBody(a, "") == renderSectionBody(b, "")
}

// renderRootFile renders `.kapi/rules.md`. paths names each folder's file.
func renderRootFile(plan rulesPlan, paths map[string]string) string {
	var b strings.Builder
	b.WriteString(agentrules.OwnedLine + "\n")
	b.WriteString("## Writing rules\n\n")
	b.WriteString("These rules apply to every file in this project. Follow them as you write; you do not need to ask " +
		"kapi first. kapi writes this file from the project's context and replaces it when the context changes, " +
		"so change the context rather than this file.\n")
	body := renderSectionBody(plan.root, "<path>")
	if body == "" {
		b.WriteString("\nNo writing rules are recorded for this project yet. Write as the surrounding files do.\n")
	} else {
		b.WriteString(body)
	}
	if plan.wording != "" {
		b.WriteString("\n" + plan.wording + "\n")
	}
	if plan.comments {
		b.WriteString("\nCode comments follow a voice of their own: run `kapi context <path> --comments` before you write one.\n")
	}
	// The root's own folder can hold files at points of their own, which no
	// folder of their own states.
	for _, f := range plan.folders {
		if f.Dir != "" {
			continue
		}
		for _, s := range f.Sections {
			fmt.Fprintf(&b, "\n### Files matching `%s`\n", s.Pattern)
			b.WriteString(renderSectionBody(s, "<path>"))
		}
	}
	var scoped []rulesFolder
	for _, f := range plan.folders {
		if f.Dir != "" {
			scoped = append(scoped, f)
		}
	}
	if len(scoped) > 0 {
		b.WriteString("\nSome folders have rules of their own, each in a file of its own. Read that file before you edit " +
			"a file in one of them. Claude Code loads it for you when it reads a file in the folder:\n")
		for i, f := range scoped {
			if i == rulesFileFolders {
				fmt.Fprintf(&b, "- %d more folders have rules of their own, in %s/.\n", len(scoped)-i, agentrules.FolderDir)
				break
			}
			fmt.Fprintf(&b, "- %s/: %s See %s.\n", f.Dir, folderSummary(f), paths[f.Dir])
		}
	}
	b.WriteString("\n" + checkLine("<path>"))
	b.WriteString("When the files keep to a name or a word this file does not list, record it with " +
		"`kapi context note --term <used> --instead-of <avoided> --seen-in <file>`. A person decides what becomes a rule.\n")
	return b.String()
}

// renderFolderFile renders one folder's file: a `paths:` frontmatter list
// scoping it to the folder, then the folder's rules.
func renderFolderFile(f rulesFolder) string {
	var b strings.Builder
	b.WriteString("---\npaths:\n  - " + strconv.Quote(folderGlob(f.Dir)) + "\n---\n")
	b.WriteString(agentrules.OwnedLine + "\n")
	fmt.Fprintf(&b, "## Writing rules for %s/\n\n", f.Dir)
	fmt.Fprintf(&b, "These rules apply to the files in %s/, beside the project's rules in %s. "+
		"Where the two differ, follow this file. kapi writes this file from the project's context and replaces it "+
		"when the context changes, so change the context rather than this file.\n", f.Dir, agentrules.RootFile)
	sample := termtext.ShellArg(f.Dir) + "/<file>"
	for _, s := range f.Sections {
		if s.Pattern != "" {
			fmt.Fprintf(&b, "\n### Files matching `%s`\n", s.Pattern)
		}
		b.WriteString(renderSectionBody(s, sample))
	}
	b.WriteString("\n" + checkLine(sample))
	return b.String()
}

// folderGlob is the `paths:` glob that matches every file beneath dir, with
// the glob characters a folder's name can hold escaped.
func folderGlob(dir string) string {
	var b strings.Builder
	for _, r := range dir {
		if strings.ContainsRune(`\*?[]{}()!+@`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String() + "/**"
}

// folderRulesPaths names each folder's rules file:
// `.claude/rules/kapi-<slug>.md`, where the slug is the folder's path in
// lower case with every run of other characters made one hyphen. Folders whose
// slugs would collide, a slug that would be empty and a slug longer than
// rulesSlugMax take a suffix from a hash of the folder's path, so every folder
// has a name of its own and the name depends on the folder's path alone.
func folderRulesPaths(dirs []string) map[string]string {
	slugs := make(map[string]string, len(dirs))
	count := map[string]int{}
	for _, dir := range dirs {
		s := folderSlug(dir)
		slugs[dir] = s
		count[s]++
	}
	out := make(map[string]string, len(dirs))
	for _, dir := range dirs {
		s := slugs[dir]
		if s == "" || len(s) > rulesSlugMax || count[s] > 1 {
			sum := sha256.Sum256([]byte(dir))
			s = strings.TrimRight(s[:min(len(s), rulesSlugMax)], "-")
			if s == "" {
				s = "folder"
			}
			s += "-" + hex.EncodeToString(sum[:4])
		}
		out[dir] = agentrules.FolderDir + "/" + agentrules.FolderPrefix + s + ".md"
	}
	return out
}

// folderSlug is a folder's path in lower case, with every run of characters
// other than ASCII letters and digits made one hyphen.
func folderSlug(dir string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(dir) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}

// renderSectionBody renders a section's voice, rules and wordings to keep,
// each list capped, with the command that answers in full for what the cap
// left out.
func renderSectionBody(s rulesSection, sample string) string {
	var b strings.Builder
	switch {
	case s.Voice != "":
		b.WriteString("\n" + capLines(s.Voice, rulesFileVoiceLines, sample) + "\n")
		if s.VoiceReplaces {
			b.WriteString("This voice takes the place of the project's voice for these files.\n")
		}
	case s.NoVoice:
		b.WriteString("\nNo voice is bound here: the project's voice does not apply to these files.\n")
	}
	if s.Limits != "" {
		b.WriteString("\nLimits: " + s.Limits + "\n")
	}
	if len(s.Rules) > 0 {
		b.WriteString("\nSay this, not that:\n")
		// A list that mixes languages names each rule's own, so a rule for
		// a translation is not read as one for the source.
		showLocale := slices.ContainsFunc(s.Rules, func(r ContextRule) bool { return r.Locale != s.Rules[0].Locale })
		for i, r := range s.Rules {
			if i == rulesFileRules {
				fmt.Fprintf(&b, "- %d more rules apply here: `kapi context %s` lists them all.\n", len(s.Rules)-i, sample)
				break
			}
			b.WriteString(ruleLine(r, showLocale) + "\n")
		}
	}
	if len(s.Keep) > 0 {
		b.WriteString("\nKeep as it is:\n")
		for i, e := range s.Keep {
			if i == rulesFileKeep {
				fmt.Fprintf(&b, "- %d more wordings stay as they are here: `kapi context %s` lists them all.\n", len(s.Keep)-i, sample)
				break
			}
			b.WriteString(elsewhereLine(e) + "\n")
		}
	}
	if len(s.Notes) > 0 {
		b.WriteString("\nNotes a person kept:\n")
		for i, n := range s.Notes {
			if i == rulesFileNotes {
				fmt.Fprintf(&b, "- %d more notes apply here: `kapi context %s` lists them all.\n", len(s.Notes)-i, sample)
				break
			}
			b.WriteString("- " + n.Text + "\n")
		}
	}
	if len(s.Unheld) > 0 {
		b.WriteString("\nThe project's notes that do not apply to these files:\n")
		for i, n := range s.Unheld {
			if i == rulesFileNotes {
				fmt.Fprintf(&b, "- %d more of the project's notes do not apply here: `kapi context %s` lists the notes that do.\n", len(s.Unheld)-i, sample)
				break
			}
			b.WriteString("- " + n.Text + "\n")
		}
	}
	return b.String()
}

// capLines keeps the first n lines of a text and says where the rest is.
func capLines(text string, n int, sample string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[:n], "\n") + fmt.Sprintf("\n(The voice continues: `kapi context %s` gives it in full.)", sample)
}

// checkLine names the gate, and the full answer for the case the file
// does not cover. An agent reading the file has the rules already, so the
// line asks for `kapi context` only when it needs more than they state.
func checkLine(sample string) string {
	return "Before you finish, run `kapi check <file>` on each file you changed and fix what it reports. " +
		"`kapi context " + sample + "` gives the full answer for one file when you need more than these rules state.\n"
}

// folderSummary renders what a folder's rules change, for the root's list.
func folderSummary(f rulesFolder) string {
	var parts []string
	for _, s := range f.Sections {
		if s.Voice != "" {
			parts = append(parts, "a voice of its own")
		}
		if s.NoVoice {
			parts = append(parts, "no voice")
		}
		for _, r := range s.Rules {
			if r.Say != "" && len(r.Not) > 0 {
				parts = append(parts, fmt.Sprintf("write %q, not %s", r.Say, r.avoided()))
			}
		}
		for _, e := range s.Keep {
			pronoun := "it"
			if len(e.Keep) > 1 {
				pronoun = "them"
			}
			parts = append(parts, fmt.Sprintf("keep %s (do not rename %s to %q)", quotedAll(e.Keep), pronoun, e.Instead))
		}
		switch len(s.Notes) {
		case 0:
		case 1:
			parts = append(parts, "a note a person kept")
		default:
			parts = append(parts, fmt.Sprintf("%d notes a person kept", len(s.Notes)))
		}
		if len(s.Unheld) > 0 {
			parts = append(parts, "not every note the project's rules state")
		}
	}
	parts = dedupeStrings(parts)
	switch {
	case len(parts) == 0:
		return "rules of its own."
	case len(parts) > 3:
		return strings.Join(parts[:3], "; ") + "; and more."
	}
	return strings.Join(parts, "; ") + "."
}

func dedupeStrings(in []string) []string {
	var out []string
	for _, s := range in {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// rulesOwnedFile is one file kapi owns, with what it says.
type rulesOwnedFile struct {
	// Path is project-relative and slash-separated.
	Path string
	// Folder is the folder it states the rules of, empty for the root.
	Folder  string
	Content string
}

// rulesPlanFiles is every file a plan writes, the root's first, then the
// folders' by path.
func rulesPlanFiles(plan rulesPlan) []rulesOwnedFile {
	var dirs []string
	for _, f := range plan.folders {
		if f.Dir != "" {
			dirs = append(dirs, f.Dir)
		}
	}
	paths := folderRulesPaths(dirs)
	out := []rulesOwnedFile{{Path: agentrules.RootFile, Content: capLineLength(renderRootFile(plan, paths))}}
	for _, f := range plan.folders {
		if f.Dir == "" {
			continue
		}
		out = append(out, rulesOwnedFile{Path: paths[f.Dir], Folder: f.Dir, Content: capLineLength(renderFolderFile(f))})
	}
	return out
}

// writeRulesPlan writes kapi's own files and deletes the per-folder files no
// folder needs any more. In rulesSetUp mode it also takes the section an
// earlier kapi wrote out of every AGENTS.md and CLAUDE.md and adds the import
// line to the root's; otherwise it names the files that still hold the
// section. A dry w reports the same actions and writes nothing.
func writeRulesPlan(w projectWrites, root string, plan rulesPlan, mode rulesWriteMode, complete bool) (*RulesFilesResult, error) {
	res := &RulesFilesResult{}
	files := rulesPlanFiles(plan)
	want := make(map[string]bool, len(files))
	for _, f := range files {
		want[f.Path] = true
		action, err := writeOwnedFile(w, filepath.Join(root, filepath.FromSlash(f.Path)), []byte(f.Content))
		if err != nil {
			return res, fmt.Errorf("%s: %w", f.Path, err)
		}
		res.Files = append(res.Files, RulesFile{Path: f.Path, Action: action})
	}

	stale, err := staleOwnedFiles(root, want)
	if err != nil {
		return res, err
	}
	for _, rel := range stale {
		// A folder's rules may only not have arrived in this checkout yet,
		// so its file goes only when the context is known to be complete.
		if !complete {
			res.MaybeStale = append(res.MaybeStale, rel)
			continue
		}
		if err := w.remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			return res, err
		}
		res.Files = append(res.Files, RulesFile{Path: rel, Action: RulesFileDeleted})
	}

	legacy, err := legacyRulesFiles(root)
	if err != nil {
		return res, err
	}
	if mode == rulesSetUp {
		migrated, err := setUpHandWritten(w, root, legacy, res)
		if err != nil {
			return res, err
		}
		res.Migrated = migrated
	} else {
		res.Legacy = legacy
	}
	sort.SliceStable(res.Files, func(i, j int) bool { return res.Files[i].Path < res.Files[j].Path })
	return res, nil
}

// setUpHandWritten takes the section an earlier kapi wrote out of each legacy
// file, deleting a sub-folder's file that held nothing else, and adds the
// import line to the root's AGENTS.md and CLAUDE.md. It reports whether it
// took a section out.
func setUpHandWritten(w projectWrites, root string, legacy []string, res *RulesFilesResult) (bool, error) {
	migrated := false
	for _, rel := range legacy {
		if !strings.Contains(rel, "/") {
			continue // the root's files are handled below, with the import
		}
		action, err := removeRulesSection(w, filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return migrated, fmt.Errorf("%s: %w", rel, err)
		}
		if action != "" {
			migrated = true
			res.Files = append(res.Files, RulesFile{Path: rel, Action: action})
		}
	}
	agents := filepath.Join(root, "AGENTS.md")
	claude := filepath.Join(root, "CLAUDE.md")
	for _, path := range []string{agents, claude} {
		if path == claude && sameInode(root, agents, claude) {
			continue
		}
		action, removed, err := importRootRules(w, path, path == claude)
		if err != nil {
			return migrated, fmt.Errorf("%s: %w", relSlash(root, path), err)
		}
		migrated = migrated || removed
		res.Files = append(res.Files, RulesFile{Path: relSlash(root, path), Action: action})
	}
	return migrated, nil
}

// importRootRules takes an earlier kapi's section out of a root AGENTS.md or
// CLAUDE.md and gives it the import line, creating the file when it does not
// exist. A CLAUDE.md that imports AGENTS.md reaches the rules through it, so
// it loses the old section and gains no line. removed reports that an old
// section was taken out.
func importRootRules(w projectWrites, path string, isClaude bool) (action RulesFileAction, removed bool, err error) {
	doc, err := w.read(path)
	if errors.Is(err, fs.ErrNotExist) {
		if werr := w.writeFile(path, []byte(agentrules.ImportLine+"\n")); werr != nil {
			return "", false, werr
		}
		return RulesFileCreated, false, nil
	}
	if err != nil {
		return "", false, err
	}
	out, removed, err := agentrules.Remove(doc)
	if err != nil {
		return "", false, err
	}
	if !(isClaude && agentrules.ImportsAgents(out)) {
		out = agentrules.AddImport(out)
	}
	if bytes.Equal(out, doc) {
		return RulesFileUnchanged, false, nil
	}
	if err := w.writeFile(path, out); err != nil {
		return "", false, err
	}
	return RulesFileUpdated, removed, nil
}

// RulesFilePlan is one rules file kapi writes for a project, with what it
// puts there.
type RulesFilePlan struct {
	// Path is the file, project-relative and slash-separated.
	Path string `json:"path"`
	// Folder is the folder it states the rules of, empty for the root.
	Folder string `json:"folder"`
	// Section is the file's content as WriteRulesFiles would write it now.
	Section string `json:"section"`
	// Exists reports that the file is on disk.
	Exists bool `json:"exists"`
}

// PlanRulesFiles reports the files kapi writes the project's rules into, the
// root's first, each with the content it would write now. It writes nothing.
func (a *App) PlanRulesFiles(ctx context.Context, recipePath string) ([]RulesFilePlan, error) {
	cmd, root, proj, err := a.rulesProject(ctx, recipePath)
	if err != nil {
		return nil, err
	}
	plan, err := a.planRulesFiles(cmd, root, proj)
	if err != nil {
		return nil, err
	}
	var out []RulesFilePlan
	for _, f := range rulesPlanFiles(plan) {
		_, rerr := projectWrites{root: root}.read(filepath.Join(root, filepath.FromSlash(f.Path)))
		out = append(out, RulesFilePlan{Path: f.Path, Folder: f.Folder, Section: f.Content, Exists: rerr == nil})
	}
	return out, nil
}

// writeOwnedFile writes one of kapi's own files whole.
func writeOwnedFile(w projectWrites, path string, body []byte) (RulesFileAction, error) {
	doc, err := w.read(path)
	if errors.Is(err, fs.ErrNotExist) {
		if werr := w.write(path, body); werr != nil {
			return "", werr
		}
		return RulesFileCreated, nil
	}
	if err != nil {
		return "", err
	}
	if bytes.Equal(doc, body) {
		return RulesFileUnchanged, nil
	}
	if err := w.write(path, body); err != nil {
		return "", err
	}
	return RulesFileUpdated, nil
}

// removeRulesSection takes an earlier kapi's section out of the file at path,
// and deletes the file when nothing else is in it. It reports "" when the
// file holds no section.
func removeRulesSection(w projectWrites, path string) (RulesFileAction, error) {
	doc, err := w.read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	out, removed, err := agentrules.Remove(doc)
	if err != nil || !removed {
		return "", err
	}
	if agentrules.Empty(out) {
		if err := w.remove(path); err != nil {
			return "", err
		}
		return RulesFileDeleted, nil
	}
	if err := w.writeFile(path, out); err != nil {
		return "", err
	}
	return RulesFileRemoved, nil
}

// staleOwnedFiles lists the per-folder files kapi wrote that the plan no
// longer writes: the `kapi-*.md` files in `.claude/rules/` that carry kapi's
// mark. A file there without the mark is a person's, and is left alone.
func staleOwnedFiles(root string, want map[string]bool) ([]string, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	entries, err := fs.ReadDir(r.FS(), agentrules.FolderDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		rel := agentrules.FolderDir + "/" + name
		if !e.Type().IsRegular() || !strings.HasPrefix(name, agentrules.FolderPrefix) || !strings.HasSuffix(name, ".md") || want[rel] {
			continue
		}
		if doc, rerr := r.ReadFile(filepath.FromSlash(rel)); rerr == nil && agentrules.Owned(doc) {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out, nil
}

// legacyRulesFiles finds the AGENTS.md and CLAUDE.md files under root that
// hold the section an earlier kapi wrote. It skips hidden folders, dependency
// trees, the folders the project ignores and nested projects.
func legacyRulesFiles(root string) ([]string, error) {
	var out []string
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	// The walk goes through an os.Root on root, so a directory link that
	// leads out of the project is not entered.
	err = fs.WalkDir(r.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err != nil {
			if path == root {
				return err
			}
			return nil
		}
		rel = relSlash(root, path)
		if d.IsDir() {
			if path == root {
				return nil
			}
			name := d.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "testdata" || ProjectIgnores(root, rel) {
				return filepath.SkipDir
			}
			if _, err := r.Stat(filepath.Join(filepath.FromSlash(rel), project.RecipeFileName)); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if !slices.Contains(agentrules.Names, d.Name()) {
			return nil
		}
		if doc, rerr := r.ReadFile(filepath.FromSlash(rel)); rerr == nil && agentrules.Holds(doc) {
			out = append(out, rel)
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// sameInode reports whether two paths name one file, as a CLAUDE.md linked to
// AGENTS.md does. Both lie beneath root and are stated through it.
func sameInode(root, a, b string) bool {
	ia, err := rootpath.Stat(root, a)
	if err != nil {
		return false
	}
	ib, err := rootpath.Stat(root, b)
	if err != nil {
		return false
	}
	return os.SameFile(ia, ib)
}

// refreshRulesFilesAfterUp refreshes a project's rules files at the end of
// `kapi up`, and names the files that changed on stderr, where a `--json`
// stream is not disturbed. A failure is reported and fails nothing.
func (a *App) refreshRulesFilesAfterUp(cmd Command, projectPath string) {
	res, err := a.RefreshRulesFiles(CmdContext(cmd), projectPath)
	w := cmd.ErrOrStderr()
	if err != nil {
		fmt.Fprintf(w, "warning: rules files: %v\n", err)
		return
	}
	for _, f := range res.Changed() {
		fmt.Fprintf(w, "rules: %s (%s)\n", f.Path, f.Action)
	}
	_ = res.FormatNotice(w)
}
