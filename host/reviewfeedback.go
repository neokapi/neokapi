package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"time"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/review"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/flow"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/workhome"
)

// Review feedback: a unit a reviewer rejected is drafted again, and the next
// draft is told what was rejected and why. The feedback is derived per unit
// from the decision entries the state ledger keeps, keyed by the pairing each
// judged. A rejection counts while its basis is the unit's current source, so
// a rewritten source starts the unit afresh.
//
// The rejected wording is read from the target file while the file still
// holds that draft (its hash matches), and from the log of the workspace home for
// a translation that a gate withheld (rejectedWordings). An older rejection keeps
// its reasons and note after its draft is replaced.

// reviewFeedbackTools are the steps a run hands review feedback to: the
// drafting step, which tells the model and stamps the draft, and recycling,
// which leaves a rejected unit for the drafter.
var reviewFeedbackTools = map[string]bool{draftingTool: true, recycleTool: true}

const (
	draftingTool = "translate"
	recycleTool  = "recycle"
)

// reviewFeedbackFor is what the project's decisions say to one chain about the
// units of inputs, its source files, in locale: the feedback on the rejected
// ones, the approved and the edited translations in the files, and the
// translations that need a new one. found asks for the ones made outside kapi
// too (tool.ReviewFeedbackGrant.Found), which reads every file.
func (a *App) reviewFeedbackFor(ctx context.Context, proj *project.KapiProject, root, locale string, inputs []string, found bool) (tool.ReviewFeedbackGrant, error) {
	x := a.newReviewFeedbackIndex(proj, root)
	units, err := x.forInputs(ctx, locale, inputs)
	if err != nil {
		return tool.ReviewFeedbackGrant{}, err
	}
	grant := tool.ReviewFeedbackGrant{Units: units}
	if err := x.settledIn(ctx, locale, inputs, &grant, found); err != nil {
		return tool.ReviewFeedbackGrant{}, err
	}
	return grant, nil
}

// chainFeedback is reviewFeedbackFor for the chain of a flow. A flow with no
// step that writes a translation, one of checks for example, reads the
// translations as the file has them, so none is owed (Owed).
func (a *App) chainFeedback(ctx context.Context, spec *flow.StepsSpec, proj *project.KapiProject, root, locale string, inputs []string) (tool.ReviewFeedbackGrant, error) {
	grant, err := a.reviewFeedbackFor(ctx, proj, root, locale, inputs, spec != nil && a.draftsOver(spec))
	if err == nil && (spec == nil || !a.writesTranslations(spec.Steps)) {
		grant.Owed = nil
	}
	return grant, err
}

// writesTranslations reports whether one of the steps writes a translation.
func (a *App) writesTranslations(steps []flow.FlowStep) bool {
	return slices.ContainsFunc(steps, func(s flow.FlowStep) bool {
		return s.Tool != "" && toolProducesTarget(a.ToolReg.Schema(registry.ToolID(s.Tool))) || a.writesTranslations(s.Parallel)
	})
}

// draftsOver reports whether a drafting step of the flow can write over a
// translation that is in the files. The flow has no step that recycles, or the
// drafting step does not skip the blocks that have a translation.
func (a *App) draftsOver(spec *flow.StepsSpec) bool {
	recycles := a.specRecycles(spec)
	return slices.ContainsFunc(spec.Steps, func(s flow.FlowStep) bool {
		skips, _ := a.withToolPresets(s.Tool, s.Config)["skip_matched"].(bool)
		return s.Tool == draftingTool && (!recycles || !skips)
	})
}

// keepingStep is the step that a flow with no recycle step gets before its first
// drafting step. It gives each block the translation that its file has, where a
// person approved it or somebody made it. The drafting step leaves those, and the
// steps after it read them. It is a recycle step with no content memory, so its
// guards are the ones of any recycled translation: one that breaks a term rule or
// lost a placeholder is drafted again. It is nil when there is no such
// translation.
func (a *App) keepingStep() (tool.Tool, error) {
	grant := a.flowReviewFeedback
	if len(grant.Approved)+len(grant.Edited)+len(grant.Found) == 0 {
		return nil, nil
	}
	made := make(map[string][]model.Run, len(grant.Edited)+len(grant.Found))
	maps.Copy(made, grant.Found)
	maps.Copy(made, grant.Edited)
	config := a.ApplyProjectBindings(recycleTool, a.ToolReg.Schema(recycleTool), map[string]any{"fill_target": true, "make_tmx": false})
	config[corememory.SourceLocaleKey] = a.SourceLocale()
	config[tool.ReviewFeedbackKey] = tool.ReviewFeedbackGrant{Units: grant.Units, Approved: grant.Approved, Edited: made, Redraft: a.flowRedraft}
	return a.newStepTool(recycleTool, config)
}

// reviewFeedbackIndex answers reviewFeedbackFor for many (locale, inputs)
// questions over one read of the project: the state store, the document index
// and the project's units are resolved once, on the first question, and each
// locale's source reads are shared between its questions. A caller asking per
// unit holds one index for its walk. A caller that records decisions between
// questions builds a new index, so each answer reads the decisions it needs.
type reviewFeedbackIndex struct {
	a    *App
	proj *project.KapiProject
	root string

	loaded  bool
	noStore bool
	err     error
	st      *state.WorkStore
	docs    DocumentIndex
	// units holds the project's units by locale, then by source path, each
	// path's units in the order the project resolves them.
	units map[string]map[string][]VerifyUnit
	// first reads the first records of the files, for a run that keeps the
	// translations that somebody made (firstRecordsOf).
	first *firstRecords
	// sources holds one source-block cache per locale.
	sources      map[string]*sourceBlockCache
	sourceLocale model.LocaleID
}

func (a *App) newReviewFeedbackIndex(proj *project.KapiProject, root string) *reviewFeedbackIndex {
	return &reviewFeedbackIndex{a: a, proj: proj, root: root}
}

// load opens the state store and resolves the project's units, once.
func (x *reviewFeedbackIndex) load(ctx context.Context) error {
	if x.loaded {
		return x.err
	}
	x.loaded = true
	// A read: a project with no store has no decisions, and a plan or a status
	// must not create one.
	st, err := x.a.OpenProjectState(withExistingStoresOnly(ctx), x.root)
	if errors.Is(err, errNoProjectStore) {
		x.noStore = true
		return nil
	}
	if err != nil {
		x.err = err
		return err
	}
	x.st = st
	units, err := x.a.deliveredUnits(x.proj, x.root)
	if err != nil {
		x.err = err
		return err
	}
	x.units = map[string]map[string][]VerifyUnit{}
	for _, u := range units {
		byPath := x.units[u.Locale]
		if byPath == nil {
			byPath = map[string][]VerifyUnit{}
			x.units[u.Locale] = byPath
		}
		byPath[u.SourcePath] = append(byPath[u.SourcePath], u)
	}
	x.docs = x.a.documentIndexOrEmpty(ctx, x.root)
	x.sources = map[string]*sourceBlockCache{}
	x.sourceLocale = model.LocaleID(ResolveSourceLocale("", x.proj.Defaults.SourceLanguage))
	return nil
}

// forInputs is the review feedback for the units of inputs in locale.
func (x *reviewFeedbackIndex) forInputs(ctx context.Context, locale string, inputs []string) (tool.ReviewFeedback, error) {
	if x.proj == nil || x.root == "" || locale == "" || len(inputs) == 0 {
		return nil, nil
	}
	if err := x.load(ctx); err != nil {
		return nil, err
	}
	if x.noStore {
		return nil, nil
	}
	st, root := x.st, x.root
	byPath := x.units[locale]
	sources := x.sources[locale]
	if sources == nil {
		sources = newSourceBlockCache(x.a, ctx)
		x.sources[locale] = sources
	}
	seen := make(map[string]bool, len(inputs))
	out := tool.ReviewFeedback{}
	for _, in := range inputs {
		abs, aerr := filepath.Abs(in)
		if aerr != nil || seen[abs] {
			continue
		}
		seen[abs] = true
		for _, u := range byPath[abs] {
			scope := x.docs.Scope(root, u.SourcePath)
			entries, err := st.EntriesInScope(ctx, scope)
			if err != nil {
				return nil, err
			}
			entries = slices.DeleteFunc(entries, func(e state.Entry) bool { return e.State.Variant.Locale != model.LocaleID(locale) })
			if !slices.ContainsFunc(entries, rejects) {
				continue
			}
			blocks, berr := sources.forUnit(u)
			if berr != nil {
				continue // an unreadable source is reported by the run itself
			}
			wordings := &rejectedWordings{app: x.a, ctx: ctx, unit: u, held: map[string][]string{}}
			held, err := st.Priors(ctx, scope)
			if err != nil {
				return nil, err
			}
			records := slices.DeleteFunc(held, func(us state.UnitState) bool { return us.Variant.Locale != model.LocaleID(locale) })
			history := state.NewTextHistory(records, entries)
			// A rejection stays with its text when a text added above it takes
			// that one's name.
			var names state.Names
			if translated, missing, terr := x.a.bilingualBlocks(ctx, u); terr == nil && !missing {
				names = followBlocks(records, translated, func(b *model.Block) state.Reading {
					return state.ReadTarget(b, model.LocaleID(locale), x.sourceLocale)
				}, x.a.newLoopWrites(ctx, root).before(scope, locale))
				wordings.add(translated)
			} else {
				names = followSources(records, blocks, x.sourceLocale)
			}
			rel := blockstore.SourceNamespace(root, u.SourcePath)
			for _, b := range blocks {
				if !b.Translatable {
					continue
				}
				key := blockKey(b)
				was, ok := names.Recorded(key)
				if !ok {
					continue
				}
				rejected := slices.DeleteFunc(history.InForce(was), func(e state.Entry) bool { return !rejects(e) })
				if len(rejected) == 0 {
					continue
				}
				read := state.ReadSource(b, x.sourceLocale)
				site := repeatSite{Root: root, Key: state.Key{Scope: scope, Unit: was, Variant: model.Variant(model.LocaleID(locale))}, Basis: read.Basis}
				if site.Basis == "" {
					site.Basis = read.ContentHash
				}
				repeats, rerr := st.RepeatedDrafts(ctx, site.Key, site.Basis)
				if rerr != nil {
					return nil, rerr
				}
				fb, ok := unitFeedback(rejected, read.HoldsBasis, state.SourceHash(b.SourceText()), func(hash string) string { return wordings.of(change.BlockKey(b), hash) }, repeats)
				if ok {
					fb.Repeat = site.encode()
					out[tool.FeedbackUnitKey(rel, key)] = fb
				}
			}
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// settledIn puts in grant the translation of each unit of inputs, by
// tool.FeedbackUnitKey, that its file in locale has and that was approved
// (Approved), and of each further one that was edited (Edited). With found, it
// puts in each one that somebody made outside kapi before that (Found). A run
// writes the whole file again, and this is what keeps these texts in it: the
// content memory has one answer for a source text, whichever file it comes from. An
// approval or an edit of another wording than the file's, or for an earlier
// source, counts for nothing here (reviewedDocument.grade,
// reviewedDocument.edited).
//
// A unit whose original changed after somebody wrote its translation is left for
// a person (reviewedDocument.leftForPerson, tool.UnitReviewFeedback.Held), so no
// step fills it, and the run puts the wording of the file back
// (flowDoc.leaveWritten).
//
// A file that has its translations beside the original gives the run each of
// them with its text. Those that need a new one go into Owed
// (reviewedDocument.owed), except for a unit that is left for a person.
func (x *reviewFeedbackIndex) settledIn(ctx context.Context, locale string, inputs []string, grant *tool.ReviewFeedbackGrant, found bool) error {
	if x.proj == nil || x.root == "" || locale == "" || len(inputs) == 0 {
		return nil
	}
	if err := x.load(ctx); err != nil || x.noStore {
		return err
	}
	reviewed, err := x.a.loadReviewedCorrections(withExistingStoresOnly(ctx), x.proj, x.root)
	if err != nil {
		return err
	}
	reviewed.source = x.sourceLocale
	grant.Approved, grant.Edited, grant.Owed = map[string][]model.Run{}, map[string][]model.Run{}, map[string]model.Edition{}
	grant.Found = map[string][]model.Run{}
	seen := make(map[string]bool, len(inputs))
	for _, in := range inputs {
		abs, aerr := filepath.Abs(in)
		if aerr != nil || seen[abs] {
			continue
		}
		seen[abs] = true
		for _, u := range x.units[locale][abs] {
			scope, beside := x.docs.Scope(x.root, u.SourcePath), samePath(u.SourcePath, u.TargetPath)
			settles := establishes
			if beside {
				settles = func(u state.UnitState) bool { return establishes(u) || u.Status == model.TargetStatusDraft }
			}
			if !found && !slices.ContainsFunc(reviewed.records[reviewDocument{scope, locale}], settles) &&
				!reviewed.loop.changed(scope, localeEdition(locale)) && !reviewed.loop.originalsChanged(u, scope) {
				continue
			}
			blocks, missing, over, berr := x.a.bilingualFile(ctx, u)
			if berr != nil || missing {
				continue // no translation to keep; the run itself reports a file it cannot read
			}
			recorded, rel := reviewed.document(scope, blocks, locale), blockstore.SourceNamespace(x.root, u.SourcePath)
			recorded.guessed = over.Guessed
			if found {
				if err := x.firstRecordsOf(ctx, u, scope, recorded); err != nil {
					return err
				}
			}
			for _, b := range blocks {
				if !b.Translatable {
					continue
				}
				unit := tool.FeedbackUnitKey(rel, blockKey(b))
				if recorded.leftForPerson(b) {
					written, _ := b.TargetEdition(model.LocaleID(locale))
					written.Runs = model.CloneRuns(written.Runs)
					grant.LeaveForPerson(unit, written)
					continue
				}
				if ed, ok := b.Edition(model.Variant(model.LocaleID(locale))); beside && ok &&
					model.RunsHaveContent(ed.Runs) && !grant.Units[unit].Held && recorded.owed(b) {
					ed.Runs = model.CloneRuns(ed.Runs)
					grant.Owed[unit] = ed
					continue
				}
				into := grant.Edited
				if e, _, applies := recorded.grade(b); approvesTarget(e, applies) {
					into = grant.Approved
				} else if applies || !recorded.edited(b) {
					if applies || !found || !recorded.foundInFile(b) {
						continue
					}
					into = grant.Found
				}
				into[unit] = b.TargetRuns(model.LocaleID(locale))
			}
		}
	}
	if err := x.first.save(ctx, x.a.printOps == nil); err != nil {
		return err
	}
	return reviewed.loop.readError()
}

// owedHook is the read hook (flow.FileRunnerConfig's SeedBlockState) that takes
// from a text of a document the translation that needs a new one
// (tool.ReviewFeedbackGrant.Owed). Its steps then see a text with no
// translation, as in a project with one file for each language, and draft it.
// flowDoc.Leave puts the translation back when they made none. The hook is nil
// when there is no such text.
func (a *App) owedHook(root string) func(string, *model.Block) {
	owed, target := a.flowReviewFeedback.Owed, model.Variant(model.LocaleID(a.TargetLang))
	if len(owed) == 0 {
		return nil
	}
	return func(path string, b *model.Block) {
		if _, ok := owed[tool.FeedbackUnitKey(blockstore.SourceNamespace(root, path), blockKey(b))]; ok {
			b.RemoveEdition(target)
		}
	}
}

// establishes reports whether a record approves a translation.
func establishes(u state.UnitState) bool { return u.Status == model.TargetStatusEstablished }

// rejects reports whether an entry records a reviewer's rejection.
func rejects(e state.Entry) bool {
	return !e.Revoked && e.State.Decision.ReviewState == ReviewDecisionRejected
}

// unitFeedback is one unit's feedback: the rejections of drafts of the source
// the unit holds now (holdsBasis, the grading coverage uses), one per rejected
// draft, the latest tool.MaxRejectionsSent of them oldest first. Held is set
// once the rejected drafts and the repeats (drafts that came back equal to a
// rejected one) reach tool.MaxRejections. A record written before
// revisions names its source by sourceHash instead. wording is the text of the
// rejected draft with a given hash (targetHash), empty when nothing has it.
func unitFeedback(entries []state.Entry, holdsBasis func(string) bool, sourceHash string, wording func(hash string) string, repeats int) (tool.UnitReviewFeedback, bool) {
	// The ledger orders entries by when it recorded them, and a clone records
	// every imported entry at once, so the decision's own time orders them.
	entries = slices.Clone(entries)
	slices.SortStableFunc(entries, func(x, y state.Entry) int {
		return decidedAt(y).Compare(decidedAt(x))
	})
	var picked []state.Entry
	seen := map[string]bool{}
	for _, e := range entries {
		if e.State.Basis != "" {
			if !holdsBasis(e.State.Basis) {
				continue
			}
		} else if e.State.ContentHash == "" || e.State.ContentHash != sourceHash {
			continue
		}
		draft := e.State.TargetHash
		if draft == "" {
			draft = e.State.Revision
		}
		if seen[draft] {
			continue
		}
		seen[draft] = true
		picked = append(picked, e)
	}
	if len(picked) == 0 {
		return tool.UnitReviewFeedback{}, false
	}
	fb := tool.UnitReviewFeedback{Held: len(picked)+repeats >= tool.MaxRejections}
	if len(picked) > tool.MaxRejectionsSent {
		picked = picked[:tool.MaxRejectionsSent]
	}
	for _, e := range slices.Backward(picked) {
		r := tool.ReviewRejection{
			TargetHash: e.State.TargetHash,
			Reasons:    e.State.Decision.Reasons,
			Note:       decisionNote(e.State.Decision),
		}
		if e.State.TargetHash != "" {
			r.Text = wording(e.State.TargetHash)
		}
		fb.Rejections = append(fb.Rejections, r)
	}
	return fb, true
}

// rejectedWordings finds the wording of the rejected drafts of a unit's file. A
// run that makes a draft in place of a rejected one sends the model the rejected
// wording. The next run asks for the same draft again, and its prompt has to be
// the same for the stored draft to be used. So the wording is read from all that
// can have it: the translation of the block now, the one in the file, which a
// withheld language keeps until a delivery, and what the workspace home had
// before.
type rejectedWordings struct {
	app  *App
	ctx  context.Context
	unit VerifyUnit
	// held has the wordings by block, and read says that those of the file and of
	// the workspace home are among them.
	held map[string][]string
	read bool
}

func (w *rejectedWordings) add(blocks []*model.Block) {
	for _, b := range blocks {
		if text := b.TargetText(model.LocaleID(w.unit.Locale)); text != "" {
			w.held[change.BlockKey(b)] = append(w.held[change.BlockKey(b)], text)
		}
	}
}

// of is the wording of a block with the given hash, empty when none has it. What
// cannot be read is left out: the rejection counts without its wording too.
func (w *rejectedWordings) of(block, hash string) string {
	for {
		for _, text := range w.held[block] {
			if targetHash(text) == hash {
				return text
			}
		}
		if w.read {
			return ""
		}
		w.read = true
		if blocks, missing, _, err := w.app.readBilingual(w.ctx, w.unit, false); err == nil && !missing {
			w.add(blocks)
		}
		w.addKept()
	}
}

// addKept adds the wordings that the workspace home had, from its log.
func (w *rejectedWordings) addKept() {
	h, err := w.app.keptEditions(w.unit.ProjectRoot).open(w.ctx, false)
	if err != nil || h == nil {
		return
	}
	ref, err := sourceRef(TranslatedFile{Root: w.unit.ProjectRoot, Source: w.unit.SourcePath})
	if err != nil {
		return
	}
	writes, err := h.Writes(w.ctx, ref, model.EditionKey{Locale: model.LocaleID(w.unit.Locale)})
	if err != nil {
		return
	}
	for _, write := range writes {
		for _, b := range write.Blocks {
			if b.After == model.AbsentRevision {
				continue
			}
			ed, err := h.EditionOf(w.ctx, workhome.Row{Doc: write.Doc, Edition: write.Edition, Block: b.Block, Runs: b.Runs, Blob: b.Ref})
			if text := model.RunsText(ed.Runs); err == nil && text != "" {
				w.held[b.Block] = append(w.held[b.Block], text)
			}
		}
	}
}

// decidedAt is when the entry's decision was made, or when the ledger recorded
// it for a decision that carries no time.
func decidedAt(e state.Entry) time.Time {
	if at, err := time.Parse(time.RFC3339Nano, e.State.Decision.At); err == nil {
		return at
	}
	return e.Recorded
}

// refuseConfiguredReviewFeedback refuses review feedback written into a
// step's configuration. Feedback comes from the project's review decisions,
// and only kapi hands it to a step: a recipe that could set it could tell a
// model anything under a reviewer's name, or hold units from drafting.
func refuseConfiguredReviewFeedback(toolName string, config map[string]any) error {
	if _, set := config[tool.ReviewFeedbackKey]; set {
		return fmt.Errorf("the %s step sets %s, which kapi sets itself from the project's review decisions. Remove %s from kapi.yaml",
			toolName, tool.ReviewFeedbackKey, tool.ReviewFeedbackKey)
	}
	return nil
}

// applyReviewFeedback hands the chain's review feedback to a drafting or
// recycle step under tool.ReviewFeedbackKey, after refusing a configuration
// that sets the key itself. A machine translation engine takes no
// instructions: it is still handed the feedback, which it stamps on each
// draft and never sends, and the run says so once.
func (a *App) applyReviewFeedback(toolName string, config map[string]any, cmd Command) (map[string]any, error) {
	if err := refuseConfiguredReviewFeedback(toolName, config); err != nil {
		return nil, err
	}
	grant := a.flowReviewFeedback
	grant.Redraft = a.flowRedraft
	if (len(grant.Units) == 0 && len(grant.Approved) == 0 && len(grant.Edited) == 0 && len(grant.Found) == 0 && len(grant.Owed) == 0 && grant.Redraft == "") || !reviewFeedbackTools[toolName] {
		return config, nil
	}
	out := make(map[string]any, len(config)+1)
	maps.Copy(out, config)
	if a.reviewRepeats != nil {
		grant.Repeated = a.reviewRepeats.note
	}
	out[tool.ReviewFeedbackKey] = grant
	if rejected := grant.Units.Rejected(); toolName == draftingTool && rejected > 0 && !a.reviewFeedbackMTNoted && aitools.IsMTProvider(stringConfig(config, "provider")) && cmd != nil {
		a.reviewFeedbackMTNoted = true
		fmt.Fprintf(cmd.ErrOrStderr(), "Note: machine translation takes no instructions, so the reviewers' reasons and notes for %s are not sent to it; those units are drafted again without them.\n",
			pluralUnit(rejected, "rejected unit", "rejected units"))
	}
	return out, nil
}

// repeatSite is where a unit's repeated drafts are counted: the project, the
// unit's state key, and the source revision the drafts were made from.
type repeatSite struct {
	Root  string
	Key   state.Key
	Basis string
}

// encode names the site as tool.UnitReviewFeedback.Repeat, which a tool hands
// back unread.
func (s repeatSite) encode() string {
	b, _ := json.Marshal(s)
	return string(b)
}

func decodeRepeatSite(repeat string) (repeatSite, bool) {
	var s repeatSite
	if err := json.Unmarshal([]byte(repeat), &s); err != nil || s.Root == "" || s.Key.Unit == "" {
		return repeatSite{}, false
	}
	return s, true
}

// reviewRepeats counts, over one run, the drafts that came back equal to one
// a reviewer had rejected. Each is recorded towards its unit's stop as it is
// reported (state.WorkStore.NoteRepeatedDraft), so a later pass of the same
// run already reads it, and the run says how many in one line.
type reviewRepeats struct {
	a   *App
	ctx context.Context
	mu  sync.Mutex
	n   int
	err error
}

// note records one repeated draft. A tool calls it from its own goroutines.
func (r *reviewRepeats) note(repeat string) {
	site, ok := decodeRepeatSite(repeat)
	if !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	st, err := r.a.OpenProjectState(r.ctx, site.Root)
	if err == nil {
		_, err = st.NoteRepeatedDraft(r.ctx, site.Key, site.Basis)
	}
	if err != nil && r.err == nil {
		r.err = err
	}
}

// count is how many repeated drafts the run reported.
func (r *reviewRepeats) count() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

// say writes the run's one line about repeated drafts, when there were any.
func (r *reviewRepeats) say(w io.Writer) {
	n := r.count()
	if n == 0 {
		return
	}
	fmt.Fprintf(w, "Note: %s came back in wording a reviewer had rejected, so the loop kept none of them. Those units stay owed, and each such draft counts towards the stop after %d rejections.\n",
		pluralUnit(n, "draft", "drafts"), tool.MaxRejections)
	if r.err != nil {
		fmt.Fprintf(w, "Warning: the repeated drafts could not all be counted: %v\n", r.err)
	}
}

// beginReviewRepeats arms one run's count of repeated drafts and returns the
// function that ends it, which writes the count's line to w.
func (a *App) beginReviewRepeats(ctx context.Context) func(w io.Writer) {
	saved := a.reviewRepeats
	r := &reviewRepeats{a: a, ctx: ctx}
	a.reviewRepeats = r
	return func(w io.Writer) {
		a.reviewRepeats = saved
		r.say(w)
	}
}

func stringConfig(config map[string]any, key string) string {
	s, _ := config[key].(string)
	return s
}

// reviewRejections is what a unit's next draft is told about its rejected
// drafts, for the review context: a reviewer sees what the model is told.
func (a *App) reviewRejections(ctx context.Context, req ReviewContextRequest, b *model.Block) []review.Rejection {
	if req.SourcePath == "" || req.Locale == "" {
		return nil
	}
	proj, err := project.LoadWithOptions(filepath.Join(req.Root, project.RecipeFileName), project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil
	}
	source := req.SourcePath
	if !filepath.IsAbs(source) {
		source = filepath.Join(req.Root, source)
	}
	fb, err := a.reviewFeedbackFor(ctx, proj, req.Root, req.Locale, []string{source}, false)
	if err != nil {
		return nil
	}
	unit := fb.Units[tool.FeedbackUnitKey(blockstore.SourceNamespace(req.Root, source), blockKey(b))]
	out := make([]review.Rejection, 0, len(unit.Rejections))
	for _, r := range unit.Rejections {
		rr := review.Rejection{Text: r.Text, Note: r.Note}
		for _, code := range r.Reasons {
			rr.Reasons = append(rr.Reasons, tool.RejectionReasonPhrase(code))
		}
		out = append(out, rr)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// decisionNote is a decision's note as the person typed it, without the agent
// host a released client folded into it (state.Decision.Said).
func decisionNote(d state.Decision) string {
	note, _ := d.Said()
	return note
}
