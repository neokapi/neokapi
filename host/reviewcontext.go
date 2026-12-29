package host

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/comment"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/review"
	"github.com/neokapi/neokapi/core/state"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// The review model: what a reviewer is owed about one unit besides its two
// strings.
//
// A reviewer sees at least what the model was told. A translate prompt
// carries the block's key, the blocks before and after it, and what the block
// said last time (core/ai/prompt.Context). Each reaches the reviewer here, as
// TestReviewContextAnswersPromptContext checks.

// Every layer comes from an existing answer: the by-location resolution
// `kapi context` serves, the file's ordered blocks, the content memory's
// version chain, the registered checkers and the project state store. The only
// cache is ReviewPointResolver, which holds a file's point for one queue.
//
// core/state keeps one record per (Scope, Unit, Variant) and Put overwrites it,
// so Provenance carries only the decision in force.

// DefaultReviewWindow is how many blocks either side of the unit the
// neighbourhood carries: the translate tool's own default, so a reviewer
// reading the neighbourhood reads the neighbourhood the model read.
const DefaultReviewWindow = review.DefaultWindow

// ReviewTermRuleLimit caps the term rules a point renders; see
// review.TermRuleLimit.
const ReviewTermRuleLimit = review.TermRuleLimit

// The review model's wire types live in core/review, below the licence line,
// so the platform server assembles the same shape and the TypeScript contract
// both frontends read is generated from one set of structs. These names are
// the ones every host client has always read.
type (
	// ReviewContext binds one review decision to the context it is made in.
	ReviewContext = review.Context
	// ReviewPoint is the coordinate the unit's file sits at, with the
	// governance in force there.
	ReviewPoint = review.Point
	// ReviewNeighbourhood is the unit in its document: its key, and the blocks
	// either side of it in the order the file holds them.
	ReviewNeighbourhood = review.Neighbourhood
	// ReviewNeighbour is one neighbouring block.
	ReviewNeighbour = review.Neighbour
	// ReviewHistory is what has already been approved for this unit.
	ReviewHistory = review.History
	// ReviewPriorVersion is one block's previous source and the target
	// approved for it.
	ReviewPriorVersion = review.PriorVersion
	// ReviewMemoryMatch is an answer the content memory holds approved for this
	// unit's words.
	ReviewMemoryMatch = review.MemoryMatch
	// ReviewJudgement is what has already been said about this translation.
	ReviewJudgement = review.Judgement
	// ReviewProvenance is where the current target came from and who decided
	// on it.
	ReviewProvenance = review.Provenance
)

// ReviewContextRequest is one unit's assembly order. The caller supplies what
// it has already read (the file's blocks, the state record, a content-memory
// handle), so assembling the model re-reads nothing.
type ReviewContextRequest struct {
	// Cmd carries the run context and the project binding the point and the
	// term rules resolve through.
	Cmd Command
	// Root is the project root.
	Root string
	// SourcePath is the unit's SOURCE file. The point is a property of where
	// the content lives, not of where one locale's rendering is written.
	SourcePath string
	// Collection is the content collection claiming the file.
	Collection string
	// Locale is the target locale under review, SourceLang the project's source
	// language.
	Locale     string
	SourceLang string
	// Blocks are the file's blocks in DOCUMENT ORDER with the locale's targets
	// already overlaid. The order is the whole point: a map keyed by unit key
	// answers "which block is this" and cannot answer "what comes next".
	Blocks []*model.Block
	// Key addresses the unit under review within Blocks.
	Key string
	// Window is how many blocks either side to carry; zero or less means
	// DefaultReviewWindow.
	Window int
	// Memory is the project's content memory when the caller holds one. Absent,
	// history reports no prior version and no match rather than opening a store
	// of its own.
	Memory memory.ContentMemory
	// Unit is the state record for this unit when the caller has already read
	// it. Absent, provenance is assembled from the block alone.
	Unit *state.UnitState
	// Points is a resolver shared across a queue, so a file's point is resolved
	// once however many of its units are reviewed. Absent, one is made for this
	// call.
	Points *ReviewPointResolver
}

// ReviewPointResolver answers "what governs this file" once per file.
//
// A file's units share a point, and resolving one opens the recipe, the voice
// store and the terms store, so a queue resolving per unit pays that for every
// row of a file it already has the answer for.
type ReviewPointResolver struct {
	app  *App
	cmd  Command
	root string

	mu    sync.Mutex
	cache map[[3]string]reviewPointEntry
	// indexes is shared by the term checks of the documents.
	indexes coretools.TermRuleIndexes

	// identity settles a translation identical to its source, resolved on the
	// first document whose findings are asked for.
	identity targetIdentity
}

// reviewPointEntry is a resolved point plus the two materials a check needs
// from it. The voice profile and the vocabulary are the objects the checkers
// take, while ReviewPoint carries the rendering a client reads.
type reviewPointEntry struct {
	point ReviewPoint
	voice *coreprofile.VoiceProfile
	terms terms.Terminology
	// constraints are the length and modality constraints the recipe binds at
	// the point; each unit combines them with its block's own facts.
	constraints constraint.Constraint
	// rules are the term rules of the point's translations. point.TermRules can
	// be a shorter list for display (review.LeadTermRules).
	rules []coreprofile.TermRule
	// wording is the project's `defaults.wording`, which sets whether a word rule with
	// a part of speech fails.
	wording project.WordingDefaults
	// termsErr is why terms or rules could not be read.
	termsErr error
}

// NewReviewPointResolver returns a resolver bound to one project.
func (a *App) NewReviewPointResolver(cmd Command, root string) *ReviewPointResolver {
	return &ReviewPointResolver{app: a, cmd: cmd, root: root, cache: map[[3]string]reviewPointEntry{}}
}

// At answers what governs a source file for one target locale. Repeat calls for
// the same (collection, file, locale) return the cached answer.
func (r *ReviewPointResolver) At(ctx context.Context, collection, sourcePath, locale string) ReviewPoint {
	return r.entryAt(ctx, collection, sourcePath, locale).point
}

// entryAt is At with the checker materials attached.
func (r *ReviewPointResolver) entryAt(ctx context.Context, collection, sourcePath, locale string) reviewPointEntry {
	if r == nil {
		return reviewPointEntry{}
	}
	rel := reviewPointPath(r.root, sourcePath)
	key := [3]string{collection, rel, locale}
	r.mu.Lock()
	if e, ok := r.cache[key]; ok {
		r.mu.Unlock()
		return e
	}
	r.mu.Unlock()

	e := r.resolve(ctx, collection, rel, locale)

	r.mu.Lock()
	r.cache[key] = e
	r.mu.Unlock()
	return e
}

// resolve does the work entryAt caches. Each material degrades to a note rather
// than an error: a reviewer mid-decision is better served by four layers than
// by a refusal.
func (r *ReviewPointResolver) resolve(ctx context.Context, collection, rel, locale string) reviewPointEntry {
	e := reviewPointEntry{point: ReviewPoint{Path: rel, Collection: collection}}
	if r.app == nil || r.cmd == nil {
		return e
	}

	// The point the unit's blocks sit at. Every block the project reads from a
	// file an item declares for its comments alone is a comment, so a unit there
	// is reviewed at the point its comments sit at.
	point := r.app.GovernancePointFor(collection, rel)
	if rel != "" {
		abs := filepath.Join(r.root, filepath.FromSlash(rel))
		req := ContextPointRequest{Path: abs, Locale: model.LocaleID(locale), Declared: true}

		src, cleanup := r.app.ContextSourcesAt(r.cmd, req)
		defer cleanup()
		if src.Recipe != nil && src.Path != "" {
			if ProjectIgnores(r.root, src.Path) {
				// A file the project's ignore rules match is content the project does
				// not declare: it is reviewed at the default point, in no collection.
				point = r.app.GovernancePointFor("", "")
			} else {
				point = contextPathPoint(src.Recipe, req, src.Path, r.app.NoReaderFor(abs), point.At)
				point.Collection = collection
			}
		}
		e.voice = src.Voice
		if answer, err := ResolveContextAt(ctx, src, req); err == nil {
			e.point.Profile = answer.Point.Profile
			e.point.Channel = answer.Point.Channel
			e.point.Ref = answer.Point.Ref
			e.point.Default = answer.Point.Default
			e.point.Voice = answer.Voice
			e.point.Profiles = answer.Profiles
			e.point.Notes = answer.Notes
			if answer.Point.Collection != "" {
				e.point.Collection = answer.Point.Collection
			}
		} else {
			e.point.Notes = append(e.point.Notes, err.Error())
		}

		if tb, terr := r.app.projectTermsAt(ctx, r.cmd, point, abs); terr != nil {
			e.point.Notes = append(e.point.Notes, "the vocabulary bound here could not be read: "+terr.Error())
			e.termsErr = terr
		} else {
			e.terms = tb
		}
	}

	// The coordinates of the point the unit sits at, under the governance the
	// answer resolved there.
	proj := r.recipe(ctx)
	if proj != nil {
		governing := &project.ResolvedGovernance{Profile: e.point.Profile, Channel: e.point.Channel}
		e.point.Coordinates = proj.CoordinatesAt(point, governing)
		if rc, err := proj.ResolveGovernanceFor(point); err == nil {
			e.constraints = rc.Constraints
		}
		e.wording = proj.Defaults.Wording
	}

	// The rules the terms gate holds the target to: the terms bound here and the
	// recipe's own term_rules for the language.
	root := ""
	if path, perr := ResolveProjectPath(r.cmd); perr == nil && path != "" {
		root = filepath.Dir(path)
	}
	rules, err := r.app.GateTermRules(r.cmd, proj, root, locale, point)
	if err != nil {
		e.point.Notes = append(e.point.Notes, "the terms bound here could not be read: "+err.Error())
		e.termsErr = cmp.Or(e.termsErr, err)
	} else {
		e.rules, e.point.TermRules, e.point.TermsTotal = rules, rules, len(rules)
	}
	return e
}

// recipe reads the project the resolver is bound to, or nil when there is none.
func (r *ReviewPointResolver) recipe(ctx context.Context) *project.KapiProject {
	path, err := ResolveProjectPath(r.cmd)
	if err != nil || path == "" {
		return nil
	}
	proj, lerr := project.LoadWithOptions(path, project.LoadOptions{SkipRequiresCheck: true})
	if lerr != nil {
		return nil
	}
	r.app.AttachContextAssets(ctx, filepath.Dir(path), proj)
	return proj
}

// reviewPointPath renders a source path the way the recipe's globs are matched
// against it.
func reviewPointPath(root, sourcePath string) string {
	if sourcePath == "" {
		return ""
	}
	if !filepath.IsAbs(sourcePath) {
		return filepath.ToSlash(sourcePath)
	}
	if rel, err := filepath.Rel(root, sourcePath); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(sourcePath)
}

// AssembleReviewContext builds one unit's review model from what the caller has
// already read. It is the single assembler behind every local review client, so
// the desktop, an MCP agent and the CLI see the same context for the same
// decision. The layers a venue can read without a project (the neighbourhood,
// the history, the provenance) come from core/review, which the platform's
// assembler uses too.
func (a *App) AssembleReviewContext(ctx context.Context, req ReviewContextRequest) *ReviewContext {
	idx := indexOfBlockKey(req.Blocks, req.Key)
	if idx < 0 {
		return nil
	}
	// Term rules resolve for a source/target pair, and the App is long-lived in
	// the desktop and the MCP server: without this, a second project reads the
	// first project's source language.
	if req.SourceLang != "" {
		defer a.scopeSourceLang()()
		a.SourceLang = ResolveSourceLocale(req.SourceLang, "")
	}
	block := req.Blocks[idx]
	loc := model.LocaleID(req.Locale)

	points := req.Points
	if points == nil {
		points = a.NewReviewPointResolver(req.Cmd, req.Root)
	}
	entry := points.entryAt(ctx, req.Collection, req.SourcePath, req.Locale)
	entry.point.TermRules = review.LeadTermRules(entry.point.TermRules, coreprofile.SearchTextOf(block.SourceRuns()).Text)
	entry.point.Language = req.Locale
	entry.point.IsSource = req.Locale != "" && req.Locale == req.SourceLang
	entry.point.Length = review.LengthOf(lengthConstraint(entry.constraints, block), block, loc, entry.point.IsSource)

	history := a.reviewHistory(ctx, &entry.point, req, block, loc)

	return &ReviewContext{
		Point:         entry.point,
		Neighbourhood: review.NeighbourhoodOf(req.Blocks, idx, req.Window, loc),
		History:       history,
		Judgement:     reviewJudgement(ctx, points.document(ctx, entry, req.SourcePath, req.SourceLang, loc, req.Blocks), block, req.Unit),
		Provenance:    a.recordedProvenance(ctx, req, block, loc, review.ProvenanceOf(block, loc, req.Unit)),
	}
}

// indexOfBlockKey finds a unit's position among the file's blocks.
func indexOfBlockKey(blocks []*model.Block, key string) int {
	for i, b := range blocks {
		if b != nil && b.Translatable && blockKey(b) == key {
			return i
		}
	}
	return -1
}

// reviewHistory reads what has already been approved for this unit: its prior
// version from the content memory's version chain, judged against the context
// the current target was produced under, and what was approved for the same
// words. Both are read through core/review, so the platform's assembler and
// this one cannot disagree on an answer or a chain. A memory that cannot be read
// is a note on the point, because an empty history reads as "nothing was
// approved".
func (a *App) reviewHistory(ctx context.Context, point *review.Point, req ReviewContextRequest, b *model.Block, loc model.LocaleID) ReviewHistory {
	var h ReviewHistory
	if req.Root != "" {
		_, h.Unread = a.ContextFilesUnread(ctx, req.Root)
		h.Rejections = a.reviewRejections(ctx, req, b)
	}
	if req.Memory == nil {
		return h
	}
	source := model.LocaleID(ResolveSourceLocale(req.SourceLang, ""))

	var recorded string
	if req.Unit != nil {
		recorded = req.Unit.GoverningContext()
	}
	fingerprint := review.GoverningFingerprint(b, loc, recorded)
	var priorErr error
	if req.Root != "" && req.SourcePath != "" {
		// The project's record of the file says what this text said before.
		file := req.SourcePath
		if !filepath.IsAbs(file) {
			file = filepath.Join(req.Root, file)
		}
		var versions []memory.Version
		versions, priorErr = a.newTextVersions(filepath.Join(req.Root, project.RecipeFileName), req.Memory).
			of(ctx, blockstore.SourceNamespace(req.Root, file), blockKey(b), loc)
		h.Prior = review.PriorOf(versions, b, source, loc, fingerprint)
	} else if vr, versioned := req.Memory.(memory.VersionReader); versioned {
		h.Prior, priorErr = review.PriorVersionOf(ctx, vr, "", b, source, loc, fingerprint)
	}

	match, err := review.ApprovedFor(ctx, req.Memory, b, source, loc, "", nil)
	h.Match = match
	if err = cmp.Or(priorErr, err); err != nil {
		slog.WarnContext(ctx, "review context: the content memory could not be read", "error", err)
		// The resolver keeps the notes of the point, so this one goes on a copy.
		point.Notes = append(slices.Clip(point.Notes), "the content memory could not be read")
	}
	return h
}

// reviewJudgement runs the checkers a translated unit is held to
// (DocumentChecks.Findings) and folds in the AI pre-review annotation the state
// store already holds.
func reviewJudgement(ctx context.Context, checks *DocumentChecks, b *model.Block, unit *state.UnitState) ReviewJudgement {
	j := ReviewJudgement{}
	for _, f := range checks.Findings(ctx, b) {
		j.Findings = append(j.Findings, f.Finding)
	}
	if unit != nil && unit.AIReview != nil {
		score := unit.AIReview.Score
		j.AIScore = &score
		j.AIModel = unit.AIReview.Model
		j.AIFindings = unit.AIReview.Findings
	}
	return j
}

// UnitFinding is one finding of the checkset a translated unit is held to,
// with the side of the unit it sits on.
type UnitFinding struct {
	check.Finding
	// Target reports a finding on the translation (placeholder integrity, a
	// required term that is missing, a word to avoid in its language, a text
	// nobody translated). A finding on the source comes from the terms and the
	// voice.
	Target bool
}

// DocumentChecks is the checkset the translated units of one document are held
// to in one language, at the point the document sits at. It is what a review
// surface shows for a unit and what marks a review queue row as having
// findings. The document's units share it, and one goroutine uses it at a time.
type DocumentChecks struct {
	entry        reviewPointEntry
	sourceLang   string
	locale       model.LocaleID
	untranslated *untranslatedCheck
	// required checks that a translation has the terms the point's rules
	// require, protected terms included. It is nil when there are no rules.
	required BlockProcessor
	// avoided are the words the translation's language avoids.
	avoided *coretools.AvoidedWords
	// termsErr is why the terms could not be read.
	termsErr error
}

// DocumentChecks returns the checkset for the source file at sourcePath.
// blocks are the file's blocks with the locale's targets overlaid: a
// translation identical to its source is settled by a decision, and a decision
// is matched against the whole document.
func (r *ReviewPointResolver) DocumentChecks(ctx context.Context, collection, sourcePath, sourceLang, locale string, blocks []*model.Block) *DocumentChecks {
	entry := r.entryAt(ctx, collection, sourcePath, locale)
	return r.document(ctx, entry, sourcePath, sourceLang, model.LocaleID(locale), blocks)
}

// document is DocumentChecks at a point the caller has resolved.
func (r *ReviewPointResolver) document(ctx context.Context, entry reviewPointEntry, sourcePath, sourceLang string, loc model.LocaleID, blocks []*model.Block) *DocumentChecks {
	var identical *identicalTargetRule
	if r != nil && r.app != nil && r.cmd != nil {
		identical = r.identity.resolve(ctx, r.app, r.cmd)
	}
	source := model.LocaleID(ResolveSourceLocale(sourceLang, ""))
	avoided, err := coretools.NewAvoidedWords(ctx, entry.terms, source, loc)
	d := &DocumentChecks{
		entry: entry, sourceLang: sourceLang, locale: loc,
		untranslated: newUntranslatedCheck(identical, sourcePath, blocks, loc),
		avoided:      avoided, termsErr: cmp.Or(entry.termsErr, err),
	}
	if len(entry.rules) > 0 {
		cfg := &coretools.TermCheckConfig{TermRules: entry.rules, SourceLocale: source, TargetLocale: loc}
		if r != nil {
			cfg.Indexes = &r.indexes
		}
		d.required = coretools.NewTermCheckTool(cfg)
	}
	return d
}

// Findings runs the checkers a translated unit is held to over b, a block of
// the document: the terms and the voice on the source where either is bound,
// and on the translation the placeholders of the source, the length limit, the
// terms its rules require (requiredTermFindings), the words its own language
// avoids (avoidedWordFindings), and whether anybody translated the text
// (untranslatedCheck).
//
// A checker that cannot run becomes a failing "checks did not complete"
// finding rather than being dropped, so a unit whose checker errored is never
// shown as clean.
func (d *DocumentChecks) Findings(ctx context.Context, b *model.Block) []UnitFinding {
	entry, loc := d.entry, d.locale
	var out []UnitFinding
	fail := func(what string, err error) {
		f := check.Finding{
			Category: "check",
			Fails:    true,
			Message:  fmt.Sprintf("checks did not complete: %s: %v", what, err),
			Check:    what,
		}
		out = append(out, UnitFinding{Finding: f})
	}

	if entry.voice != nil || entry.terms != nil {
		// InSourceLocale: the vocabulary lookup asks in the source language for
		// a block carrying no locale of its own, which is most of them. The
		// terms store is keyed by language, so without it a rule resolved from
		// the store would match in a check of the file and not here.
		source := model.LocaleID(ResolveSourceLocale(d.sourceLang, ""))
		vocab := coretools.NewVoiceVocabCheckTool(entry.voice, entry.terms).
			InSourceLocale(source).ByPartOfSpeech(ReportsByPartOfSpeech(entry.wording, string(source)))
		if err := RunCheckTool(ctx, vocab, b); err != nil {
			fail("voice-vocab-check", err)
		} else if ann, ok := model.AnnoAs[*coreprofile.VoiceAnnotation](b, model.AnnoVoice); ok {
			found, _ := coreprofile.ForSource(ann.Findings, b, source)
			for _, f := range found {
				out = append(out, UnitFinding{Finding: f})
			}
			b.DelAnno(model.AnnoVoice)
		}
	}

	placeholder := coretools.NewPlaceholderCheckTool(coretools.NewPlaceholderCheckConfig(loc))
	if err := RunCheckTool(ctx, placeholder, b); err != nil {
		fail("placeholder-check", err)
	} else {
		for _, f := range FindingsFromBlock(b, true) {
			out = append(out, UnitFinding{Finding: f, Target: true})
		}
	}

	// The translation is held to the limit its slot resolves to, with the
	// language's allowance: the length check `kapi check` runs on targets.
	if b.HasTarget(loc) {
		limit := lengthConstraint(entry.constraints, b).For(string(loc))
		for _, f := range check.ConstraintFindings(limit, b.TargetText(loc), fmt.Sprintf("Translation (%s)", loc)) {
			out = append(out, UnitFinding{Finding: f, Target: true})
		}
	}

	for _, f := range translationPatternFindings(entry.voice, b, loc) {
		out = append(out, UnitFinding{Finding: f, Target: true})
	}

	// A unit with no translation yet is work to do and has nothing to judge.
	written := model.RunsHaveContent(b.TargetRuns(loc))

	// A word to avoid in the original is a finding on the original, above. The
	// translation is checked for the words of its own language alone.
	var required []check.Finding
	var err error
	if written {
		required, err = requiredTermFindings(ctx, d.required, b)
	}
	avoided, aerr := avoidedWordFindings(ctx, d.avoided, b, loc)
	if err = cmp.Or(d.termsErr, err, aerr); err != nil {
		fail("terms", err)
	}
	for _, f := range slices.Concat(required, avoided) {
		out = append(out, UnitFinding{Finding: f, Target: true})
	}

	if written {
		found, err := d.untranslated.findings(ctx, b)
		if err != nil {
			fail("target-check", err)
		}
		for _, f := range found {
			out = append(out, UnitFinding{Finding: f, Target: true})
		}
		b.DelAnno(check.AnnotationKey)
	}
	return out
}

// lengthConstraint is the constraint a unit is held to: the point's, combined
// with the block's own facts (check.LengthLimits.For).
func lengthConstraint(point constraint.Constraint, b *model.Block) constraint.Constraint {
	return check.LengthLimits{Point: point}.For(comment.IsBlock(b), constraint.FromBlock(b), constraint.BlockOf(b))
}

// ReviewMemory opens the project's content memory for a review read, or returns
// nil when the project holds none. The handle belongs to the project's shared
// pool, whose schemas also carry the terms store and the block cache, so a
// caller must not close it.
func (a *App) ReviewMemory(ctx context.Context, root string) memory.ContentMemory {
	db, err := a.ProjectDB(ctx, root)
	if err != nil {
		return nil
	}
	tm := projector.MemoryView(db)
	if tm == nil {
		return nil
	}
	return tm
}
