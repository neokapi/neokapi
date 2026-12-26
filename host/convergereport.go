package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
)

// ProjectConvergence computes the convergence report for a project recipe from
// the working tree (content × target files) and the committed .memory.json
// corrections. The CLI status and verify commands derive it the same way, so
// an in-process caller (the desktop) agrees with `kapi status` to the unit.
// sourceLang overrides the project's source language when non-empty.
//
// It is read-only and self-contained: it initialises the registries, loads the
// recipe, resolves content units, and rolls up coverage, source readiness, and
// the review queue. State is derived on every call (nothing is cached), so the
// report is always current with the files on disk.
func (a *App) ProjectConvergence(ctx context.Context, projectPath, sourceLang string) (*ConvergenceReport, error) {
	a.InitRegistries()
	ctx = ctxOrBackground(ctx)

	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	root := filepath.Dir(projectPath)

	a.SourceLang = ResolveSourceLocale(sourceLang, proj.Defaults.SourceLanguage)

	units, err := a.UnitsFromProject(proj, root, "")
	if err != nil {
		return nil, fmt.Errorf("resolve content: %w", err)
	}

	// The tool builders speak cobra (flag lookups, project discovery); this
	// embedded read drives the bound checks through a synthetic command bound to
	// THIS recipe, so terms resolution binds to this project rather than walking
	// up from the process cwd.
	cmd := NewEnvCommand(ctx, "project-convergence")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	AddProjectFlag(cmd)
	if err := cmd.Flags().Set(projectFlagName, projectPath); err != nil {
		return nil, err
	}

	var report *ConvergenceReport
	// A collection in a format with no installed reader is left out of the
	// checks, the coverage and the queue, and the report names it.
	unread := a.newUnreadSetFor("measured")
	cacheErr := a.withParseCache(root, func() error {
		// This report carries a ship verdict to the desktop, so it asks the
		// guardrail question every verdict-publishing surface asks (#2024).
		excl, err := a.loopCheckExclusions(ctx, cmd, proj, root, units, unread)
		if err != nil {
			return fmt.Errorf("run project checks: %w", err)
		}
		cov, err := a.shipCoverage(ctx, proj, root, units, excl, unread)
		if err != nil {
			return fmt.Errorf("compute coverage: %w", err)
		}
		src, err := a.computeSourceReadiness(ctx, proj, root, units)
		if err != nil {
			return fmt.Errorf("compute source readiness: %w", err)
		}
		review, err := a.computeReviewQueue(ctx, proj, root, units, unread, nil)
		if err != nil {
			return fmt.Errorf("compute review queue: %w", err)
		}
		report = &ConvergenceReport{Project: proj.Name, Locales: cov, Review: review,
			Warnings: append(unread.warnings(), a.unsafeTargetWarnings(proj, root, "")...)}
		if src.Total > 0 {
			report.Source = &src
		}
		return nil
	})
	if cacheErr != nil {
		return nil, cacheErr
	}
	return report, nil
}

// Review decisions a person can record for a review-queue unit. They map onto
// the target ladder: approved → established, and rejected → draft (the unit
// re-enters the work queue, with an optional note explaining why). An agent
// pre-reviews with a score and reasons (RecordAIReviews) and never records a
// decision.
const (
	ReviewDecisionApproved = "approved"
	ReviewDecisionRejected = "rejected"
)

// ReviewUnitRef addresses one review-queue unit by (file, key, locale) exactly
// as the queue lists it: file is the target's display path (relative to the
// project root), key the block's stable unit key, locale the target locale.
type ReviewUnitRef struct {
	File   string
	Key    string
	Locale string
}

// decisionStatus maps a review decision to the target-ladder status it records.
func decisionStatus(decision string) (model.TargetStatus, error) {
	switch decision {
	case ReviewDecisionApproved:
		return model.TargetStatusEstablished, nil
	case ReviewDecisionRejected:
		return model.TargetStatusDraft, nil
	default:
		return "", fmt.Errorf("unknown review outcome %q: expected %s or %s",
			decision, ReviewDecisionApproved, ReviewDecisionRejected)
	}
}

// reviewScope is what recording review decisions on one project reads once and
// every decision shares: the recipe, the content it resolves to, each file's
// blocks, the governing context, the document index, the block history and the
// ledger. Resolving the content walks every collection and detects every
// file's format, so a batch of decisions that resolved it per decision spent
// almost all its time there (#4154).
//
// A scope reads the files as they are when it first needs them. It lives for
// one batch, after the batch's content has landed, and nothing it caches is
// changed by recording a decision.
type reviewScope struct {
	app         *App
	projectPath string
	proj        *project.KapiProject
	root        string
	// units holds the resolved content per target locale.
	units map[string][]VerifyUnit
	// blocks holds each unit's bilingual blocks, by source path, target path
	// and locale.
	blocks map[[3]string]scopeBlocks
	fps    *contextFingerprints
	docs   *DocumentIndex
	loop   *loopWrites
	st     *state.WorkStore
	// refiled names each document whose records are filed under the names its
	// texts have now.
	refiled map[reviewDocument]bool
	// batch holds decisions back for flush to record together. pending is
	// the held decisions in order, and pendingAt the latest one per unit.
	batch     bool
	pending   []state.UnitState
	pendingAt map[state.Key]int
}

// scopeBlocks is one unit's read: its blocks, whether the target is missing,
// and the read's error.
type scopeBlocks struct {
	blocks  []*model.Block
	missing bool
	err     error
}

// newReviewScope loads the recipe of the project at projectPath. Everything
// else is read the first time a decision needs it.
func (a *App) newReviewScope(ctx context.Context, projectPath, sourceLang string) (*reviewScope, error) {
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	root := filepath.Dir(projectPath)
	a.SourceLang = ResolveSourceLocale(sourceLang, proj.Defaults.SourceLanguage)
	return &reviewScope{
		app: a, projectPath: projectPath, proj: proj, root: root,
		units: map[string][]VerifyUnit{}, blocks: map[[3]string]scopeBlocks{},
		loop: a.newLoopWrites(ctx, root), refiled: map[reviewDocument]bool{},
	}, nil
}

// refile files the records of a document under the names its texts have now,
// once per scope, so a decision never replaces the record of another text.
func (s *reviewScope) refile(ctx context.Context, path, document string, blocks []*model.Block, locale string) error {
	doc := reviewDocument{document, locale}
	if s.refiled[doc] {
		return nil
	}
	st, err := s.state(ctx)
	if err != nil {
		return err
	}
	loc := model.LocaleID(locale)
	records, err := s.app.translationRecords(ctx, st, s.root, document, blocks, loc)
	if err != nil {
		return err
	}
	if err := records.refile(ctx, st, path, document, model.Variant(loc)); err != nil {
		return err
	}
	s.refiled[doc] = true
	return nil
}

// close releases what the scope opened.
func (s *reviewScope) close() {
	if s != nil && s.fps != nil {
		s.fps.close()
	}
}

// unitsFor returns the project's content in locale.
func (s *reviewScope) unitsFor(locale string) ([]VerifyUnit, error) {
	if units, ok := s.units[locale]; ok {
		return units, nil
	}
	units, err := s.app.UnitsFromProject(s.proj, s.root, locale)
	if err != nil {
		return nil, fmt.Errorf("resolve content: %w", err)
	}
	s.units[locale] = units
	return units, nil
}

// blocksOf returns a unit's bilingual blocks, read once.
func (s *reviewScope) blocksOf(ctx context.Context, u VerifyUnit) ([]*model.Block, bool, error) {
	key := [3]string{u.SourcePath, u.DisplayPath, u.Locale}
	if r, ok := s.blocks[key]; ok {
		return r.blocks, r.missing, r.err
	}
	blocks, missing, err := s.app.bilingualBlocks(ctx, u)
	s.blocks[key] = scopeBlocks{blocks: blocks, missing: missing, err: err}
	return blocks, missing, err
}

// governing is the fingerprint of the context in force at a unit's
// governance point for its locale (governingFingerprintFor). A block a recipe
// selector places at a point of its own is governed there.
func (s *reviewScope) governing(ctx context.Context, u VerifyUnit, b *model.Block) (string, error) {
	if s.fps == nil {
		fps, err := s.app.projectContextFingerprints(ctx, s.projectPath, s.proj, s.root)
		if err != nil {
			return "", err
		}
		s.fps = fps
	}
	g, err := s.fps.forBlock(ctx, s.app.unitGovernancePoint(s.root, u), u.Locale, b)
	if err != nil {
		return "", fmt.Errorf("resolve the governing context: %w", err)
	}
	return g.fingerprint, nil
}

// documentOf is the document a unit's decisions belong to (DocumentIndex.Scope).
func (s *reviewScope) documentOf(ctx context.Context, sourcePath string) string {
	if s.docs == nil {
		idx := s.app.documentIndexOrEmpty(ctx, s.root)
		s.docs = &idx
	}
	return s.docs.Scope(s.root, sourcePath)
}

// state is the project's ledger.
func (s *reviewScope) state(ctx context.Context) (*state.WorkStore, error) {
	if s.st == nil {
		st, err := s.app.OpenProjectState(ctx, s.root)
		if err != nil {
			return nil, err
		}
		s.st = st
	}
	return s.st, nil
}

// get returns the record a unit holds: the batch's latest decision on it, else
// the ledger's.
func (s *reviewScope) get(ctx context.Context, st *state.WorkStore, k state.Key) (state.UnitState, bool, error) {
	if i, ok := s.pendingAt[k]; ok {
		return s.pending[i], true, nil
	}
	return st.Held(ctx, k)
}

// put records a decision: at once outside a batch, at flush inside one.
func (s *reviewScope) put(ctx context.Context, st *state.WorkStore, u state.UnitState) error {
	if !s.batch {
		return st.Put(ctx, u)
	}
	if s.pendingAt == nil {
		s.pendingAt = map[state.Key]int{}
	}
	s.pendingAt[u.Key()] = len(s.pending)
	s.pending = append(s.pending, u)
	return nil
}

// flush records the decisions a batch holds, together (state.WorkStore.PutAll).
// Nothing is recorded when it fails.
func (s *reviewScope) flush(ctx context.Context) error {
	if s == nil || len(s.pending) == 0 {
		return nil
	}
	st, err := s.state(ctx)
	if err != nil {
		return err
	}
	pending := s.pending
	s.pending, s.pendingAt = nil, nil
	return st.PutAll(ctx, pending)
}

// applyReviewDecision records a person's review decision for one review-queue
// unit in the project state store (core/state), keyed by unit identity and
// locale and bound to the translation it judges, so a later edit makes it
// stale. The change service applies a decide operation through it
// (changeAssets.applyDecision). `kapi commit` writes the record into
// `.kapi/state/`.
//
// decision is ReviewDecisionApproved (established) or ReviewDecisionRejected
// (draft: the unit leaves the review queue and re-enters the work queue). note
// and reasons are what the reviewer wrote and chose.
//
// decided, when set, is the pairing the decision is about as its caller holds
// it, such as the content a change set landed under the commit lock. Nil reads
// it from the files. scope is what a batch of decisions shares (reviewScope).
//
// It returns changed=false (no error) when the unit is already at this
// decision for this exact translation.
func (a *App) applyReviewDecision(ctx context.Context, scope *reviewScope, ref ReviewUnitRef, decision, note string, reasons []string, host string, decided *decidedContent) (bool, error) {
	status, err := decisionStatus(decision)
	if err != nil {
		return false, err
	}
	root := scope.root
	units, err := scope.unitsFor(ref.Locale)
	if err != nil {
		return false, err
	}

	for _, u := range units {
		if u.Locale != ref.Locale || u.DisplayPath != ref.File {
			continue
		}
		blocks, missing, berr := scope.blocksOf(ctx, u)
		if berr != nil {
			if errors.Is(berr, errTargetUnreadable) {
				continue // unreadable target (e.g. a compiled .mo): not decidable per unit
			}
			return false, NoReaderError(berr, relativeToRoot(root, u.SourcePath), u.SourceFormat, a.discoveredPlugins()...)
		}
		if missing {
			continue
		}
		loc := model.LocaleID(ref.Locale)
		for _, b := range blocks {
			if !b.Translatable || blockKey(b) != ref.Key {
				continue
			}
			content := decidedContent{
				source: b.SourceText(), sourceRev: model.EditionRevision(b, model.EditionKey{}),
				target: b.TargetText(loc), targetRev: targetRevision(b, loc),
			}
			if decided != nil {
				content = *decided
			}
			if status != model.TargetStatusDraft && strings.TrimSpace(content.target) == "" {
				return false, fmt.Errorf("block %s has no %s translation to approve", ref.Key, ref.Locale)
			}
			// What governs the unit where the decider is deciding it: the voice
			// guidance and term rules in force at the file's governance point
			// for this locale, folded by the one function every producer
			// stamps with. It is recorded beside the decision because the
			// decision is the claim it supports (this answer stands under this
			// context), and because for most delivered formats the record is
			// the only carrier the answer has.
			governing, gerr := scope.governing(ctx, u, b)
			if gerr != nil {
				return false, gerr
			}
			// The decision's document is its SOURCE file, resolved to the
			// durable key the project holds for it: the identity namespace the
			// unit key lives in, and the half of the decision's identity that
			// tells one page's `p` from another's. The review queue's display
			// path is the target file, which no other party names anything by.
			document := scope.documentOf(ctx, u.SourcePath)
			if rerr := scope.refile(ctx, relativeToRoot(root, u.SourcePath), document, blocks, ref.Locale); rerr != nil {
				return false, rerr
			}
			texts := func() *heldTexts {
				return textsIn(blocks, func(o *model.Block) state.Reading {
					read := state.ReadTarget(o, loc, model.LocaleID(a.SourceLocale()))
					if o == b {
						read.Revision = content.targetRev
					}
					return read
				})
			}
			return a.recordDecisionState(ctx, scope, document, blockKey(b), loc,
				content, texts, governing, status, decision, note, reasons, host)
		}
	}
	return false, fmt.Errorf("block %q (%s) under review not found in %s", ref.Key, ref.Locale, ref.File)
}

// projectContextFingerprints opens the resolver of the governing context in
// force at a unit's governance point for its locale, as the fingerprint a producer running there
// now would stamp (coreprofile.GovernanceContext, through the same resolver the
// staleness gate compares against). Empty for an ungoverned project.
//
// The resolvers bind to a project through a Command, so an embedded caller
// (the desktop, an MCP tool) is given a synthetic one carrying this recipe:
// resolving through the working directory instead would read whichever
// project the process happens to sit in.
func (a *App) projectContextFingerprints(ctx context.Context, projectPath string, proj *project.KapiProject, root string) (*contextFingerprints, error) {
	cmd := NewEnvCommand(ctx, "record-decision")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	AddProjectFlag(cmd)
	if err := cmd.Flags().Set(projectFlagName, projectPath); err != nil {
		return nil, err
	}
	fps, err := newContextFingerprints(a, cmd, proj, root)
	if err != nil {
		return nil, fmt.Errorf("resolve the governing context: %w", err)
	}
	return fps, nil
}

// decidedContent is the pairing a decision is about: the source wording in front
// of the decider and the translation of it they judged. Both halves are bound
// into the record, by revision and by hash, because an approval that bound only
// the translation survived its source being rewritten: the reviewer's blessing
// outliving the sentence it blessed.
type decidedContent struct {
	source string
	// sourceRev is the revision of the source (model.EditionRevision of the
	// authoritative edition), the basis a decision records.
	sourceRev string
	target    string
	// targetRev is the revision of the translation (model.EditionRevision),
	// which names the flow's write the translation is, when one is.
	targetRev string
}

// reading is the content the decision is made on, as state.Reading spells it.
func (c decidedContent) reading() state.Reading {
	return state.Reading{
		Basis: c.sourceRev, Revision: c.targetRev,
		ContentHash: state.SourceHash(c.source), TargetHash: targetHash(c.target),
	}
}

// recordDecisionState records a unit's review decision in the project state
// store, keyed by (document, unit, locale). It binds the decision to both
// halves of what it blessed: the revision of the translation and the basis,
// the revision of the source. A later edit to either makes the decision stale
// on read. Advisory fields already on the record survive the write.
//
// texts lists the texts of the document (loopWrites.wroteIn).
//
// governing is the fingerprint of the context the decision is made under. The
// same verdict on the same pairing under a moved context is a new decision.
//
// Only an approval re-stamps the record's basis and its context. A rejection
// records the verdict, the translation and who turned it down, and leaves the
// basis where the last approval or the producing run put it, so a rejected
// re-draft stays stale. Where neither recorded one, it names the source in front
// of the reviewer.
func (a *App) recordDecisionState(ctx context.Context, scope *reviewScope, file, unit string, locale model.LocaleID, content decidedContent, texts func() *heldTexts, governing string, status model.TargetStatus, decision, note string, reasons []string, host string) (bool, error) {
	st, err := scope.state(ctx)
	if err != nil {
		return false, err
	}
	k := state.Key{Scope: file, Unit: unit, Variant: model.Variant(locale)}
	read := content.reading()
	th, rev := read.TargetHash, read.Revision
	prev, hadPrev, err := scope.get(ctx, st, k)
	if err != nil {
		return false, err
	}
	if !hadPrev || (undecidedRecord(prev) && !describesTranslation(prev, read)) {
		// An undecided translation a flow wrote: the source it was made from
		// and the stamp of the tool that made it are in the block history,
		// and a decision on it starts from them as it would from a record. An
		// undecided record that describes another translation (a basis the
		// loop's last write superseded) yields to it, as coverage reads it.
		if loop, ok := scope.loop.record(file, unit, locale, read, texts); ok {
			loop.Unit = unit
			if hadPrev {
				loop.SourceStatus, loop.ContextHash, loop.AIReview = prev.SourceStatus, prev.ContextHash, prev.AIReview
			}
			prev, hadPrev = loop, true
		}
	}
	ch, basis, gov := prev.ContentHash, prev.Basis, prev.GoverningFingerprint
	switch {
	case status == model.TargetStatusEstablished:
		ch, basis, gov = read.ContentHash, read.Basis, governing
	case ch == "" && basis == "":
		// Nothing says what the translation was made from, so the rejection
		// names the source it was read beside and stays with that text.
		ch, basis = read.ContentHash, read.Basis
	}
	if hadPrev && prev.Status == status && prev.TargetHash == th && prev.Revision == rev &&
		prev.ContentHash == ch && prev.Basis == basis &&
		sameSaid(prev.Decision, note, host) && slices.Equal(prev.Decision.Reasons, reasons) &&
		prev.Decision.By == "" && prev.GoverningFingerprint == gov {
		return false, nil // already at this decision for this exact pairing, under this context
	}
	now := nowRFC3339()
	next := state.UnitState{
		Unit:                 unit,
		Variant:              model.Variant(locale),
		Status:               status,
		TargetHash:           th,
		Revision:             rev,
		ContentHash:          ch,
		Basis:                basis,
		GoverningFingerprint: gov,
		Decision:             state.Decision{ReviewState: decision, At: now, Note: note, Reasons: reasons, AgentHost: host},
		Updated:              now,
		// The document the unit was decided in: half of the record's identity,
		// and what lets a decision travel the sync protocol scoped to the item
		// whose identity namespace the unit key lives in. Until the reconcile
		// resolver is wired into the review path, the source path IS the
		// document key; when resolved keys land, the working store's document
		// map translates key → path and this field keeps meaning "which
		// document".
		Scope: file,
	}
	if hadPrev {
		// Advisory state rides along; only the decision itself is replaced.
		next.Origin = prev.Origin
		next.SourceStatus = prev.SourceStatus
		next.ContextHash = prev.ContextHash
		if prev.AIReview.Fresh(read) {
			next.AIReview = prev.AIReview
		}
	}
	if err := scope.put(ctx, st, next); err != nil {
		return false, err
	}
	// Durable here. `kapi commit` serializes the record this checkout holds
	// into the git-tracked shards, and this decision is part of it from now on.
	return true, nil
}

// describesTranslation reports whether a record is about the translation a
// reader holds: by revision where both name one, and by hash otherwise, as a
// record written before revisions is read.
func describesTranslation(u state.UnitState, r state.Reading) bool {
	if u.Revision != "" && r.Revision != "" {
		return u.Revision == r.Revision
	}
	return u.TargetHash == r.TargetHash
}

// RecordAIReviews stores advisory AI pre-review annotations for units of one
// (file, locale) review scope in the project state store. Each annotation is
// bound to the revision and content hash of the unit's current translation,
// or to the translation the review names, so a later edit invalidates it.
// Annotations never move a unit on the ladder: any existing decision, origin,
// and status ride along untouched. It returns the number of units annotated;
// unit keys that no longer resolve are skipped (content moved on), not errors.
func (a *App) RecordAIReviews(ctx context.Context, projectPath, sourceLang, locale, file string, reviews map[string]state.AIReview) (int, error) {
	a.InitRegistries()
	ctx = ctxOrBackground(ctx)
	if len(reviews) == 0 {
		return 0, nil
	}
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return 0, fmt.Errorf("load project: %w", err)
	}
	root := filepath.Dir(projectPath)
	a.SourceLang = ResolveSourceLocale(sourceLang, proj.Defaults.SourceLanguage)

	units, err := a.UnitsFromProject(proj, root, locale)
	if err != nil {
		return 0, fmt.Errorf("resolve content: %w", err)
	}

	st, err := a.OpenProjectState(ctx, root)
	if err != nil {
		return 0, err
	}

	recorded := 0
	loc := model.LocaleID(locale)
	docs := a.documentIndexOrEmpty(ctx, root)
	for _, u := range units {
		if u.Locale != locale || u.DisplayPath != file {
			continue
		}
		blocks, missing, berr := a.bilingualBlocks(ctx, u)
		if berr != nil {
			if errors.Is(berr, errTargetUnreadable) {
				continue
			}
			return recorded, NoReaderError(berr, relativeToRoot(root, u.SourcePath), u.SourceFormat, a.discoveredPlugins()...)
		}
		if missing {
			continue
		}
		scope := docs.Scope(root, u.SourcePath)
		records, rerr := a.translationRecords(ctx, st, root, scope, blocks, loc)
		if rerr != nil {
			return recorded, rerr
		}
		if rerr := records.refile(ctx, st, relativeToRoot(root, u.SourcePath), scope, model.Variant(loc)); rerr != nil {
			return recorded, rerr
		}
		for _, b := range blocks {
			if !b.Translatable {
				continue
			}
			rev, ok := reviews[blockKey(b)]
			if !ok {
				continue
			}
			// A caller that holds the translation it judged binds the
			// annotation to it; otherwise it binds to the file's, by revision
			// and by hash.
			if rev.TargetHash == "" && rev.Revision == "" {
				read := state.ReadTarget(b, loc, model.LocaleID(a.SourceLocale()))
				rev.TargetHash, rev.Revision = read.TargetHash, read.Revision
			}
			if rev.At == "" {
				rev.At = nowRFC3339()
			}
			k := state.Key{Scope: scope, Unit: blockKey(b), Variant: model.Variant(loc)}
			us, _, err := st.Held(ctx, k)
			if err != nil {
				return recorded, err
			}
			us.Unit = blockKey(b)
			us.Variant = model.Variant(loc)
			us.Scope = scope
			r := rev
			us.AIReview = &r
			us.Updated = rev.At
			if err := st.Put(ctx, us); err != nil {
				return recorded, err
			}
			recorded++
		}
	}
	// `kapi commit` writes the project's committed record from what the store
	// now holds.
	return recorded, nil
}

// ReviewUnitInfo is the CLI-layer picture of one review-queue unit: the
// agent-facing counterpart of the desktop's richer detail view: full source and
// target text, the effective ladder state, the recorded decision (with its
// identity), and any fresh AI pre-review annotation. Derived on demand from the
// content files and the project state store; nothing is cached.
type ReviewUnitInfo struct {
	Locale     string `json:"locale"`
	File       string `json:"file"`
	Key        string `json:"key"`
	Collection string `json:"collection,omitempty"`
	Source     string `json:"source"`
	Target     string `json:"target"`
	// Language is the language this unit belongs to, repeating Locale: the
	// target locale for a translation, the project's source language for a
	// source unit.
	Language string `json:"language,omitempty"`
	// IsSource marks a unit in the project's source language. Its Target is
	// empty, its Status is a rung of the authoring ladder, and its decision is
	// recorded under the source locale variant.
	IsSource bool `json:"is_source,omitempty"`
	// Status is the unit's effective ladder state (draft|translated|established), with a fresh state-store decision applied over the presence
	// baseline. For a source unit it is the settled authoring rung
	// (written|established).
	Status string `json:"status"`
	// ReviewState/Note/By carry the last recorded decision when it still judges
	// the current pairing: the translation it blessed, of the source it blessed
	// it for.
	ReviewState string `json:"review_state,omitempty"`
	Note        string `json:"note,omitempty"`
	By          string `json:"by,omitempty"`
	// Stale reports that a decision exists but was recorded against source
	// wording that has since changed, so the unit is back in the queue: the
	// reviewer blessed a rendering of a sentence the project no longer has.
	Stale bool `json:"stale,omitempty"`
	// AIScore/AIModel/AIFindings surface a fresh AI pre-review annotation.
	AIScore    *int                    `json:"ai_score,omitempty"`
	AIModel    string                  `json:"ai_model,omitempty"`
	AIFindings []state.AIReviewFinding `json:"ai_findings,omitempty"`
	// Context is everything that makes the decision judgeable: the point the
	// content sits at, the blocks around it, what it said before, what the
	// checks found, and who decided last. Present only when the caller asked
	// for it (ReviewUnitOptions.WithContext): assembling it opens the voice
	// store, the terms store and the content memory, which a queue listing
	// thousands of units must not pay per row.
	Context *ReviewContext `json:"context,omitempty"`
}

// ReviewUnitOptions says how much of the review model to assemble.
type ReviewUnitOptions struct {
	// WithContext assembles ReviewUnitInfo.Context.
	WithContext bool
	// Window is how many blocks either side the neighbourhood carries; zero
	// means DefaultReviewWindow.
	Window int
}

// ReviewUnit resolves one review-queue unit by (file, key, locale), exactly as
// `kapi status --review` lists it, and returns its full text and recorded
// state. It is the read a decide operation on the unit follows.
func (a *App) ReviewUnit(ctx context.Context, projectPath, sourceLang string, ref ReviewUnitRef) (*ReviewUnitInfo, error) {
	return a.ReviewUnitWithOptions(ctx, projectPath, sourceLang, ref, ReviewUnitOptions{})
}

// ReviewUnitWithContext is ReviewUnit with the full review model attached: the
// point, the neighbourhood, the history, the judgement and the provenance. It
// is what a client rendering a review surface reads.
func (a *App) ReviewUnitWithContext(ctx context.Context, projectPath, sourceLang string, ref ReviewUnitRef) (*ReviewUnitInfo, error) {
	return a.ReviewUnitWithOptions(ctx, projectPath, sourceLang, ref, ReviewUnitOptions{WithContext: true})
}

// ReviewUnitWithOptions is the one implementation the two forms above name.
func (a *App) ReviewUnitWithOptions(ctx context.Context, projectPath, sourceLang string, ref ReviewUnitRef, opts ReviewUnitOptions) (*ReviewUnitInfo, error) {
	a.InitRegistries()
	ctx = ctxOrBackground(ctx)
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	root := filepath.Dir(projectPath)
	a.SourceLang = ResolveSourceLocale(sourceLang, proj.Defaults.SourceLanguage)

	// A unit in the source language is the author's own wording, read from the
	// source file and settled on the authoring ladder. It reaches this method
	// from the same queue as a translation, so it is answered here rather than
	// through a second entry point.
	if ref.Locale == a.SourceLang {
		return a.reviewSourceUnit(ctx, proj, root, projectPath, ref, opts)
	}

	units, err := a.UnitsFromProject(proj, root, ref.Locale)
	if err != nil {
		return nil, fmt.Errorf("resolve content: %w", err)
	}

	loc := model.LocaleID(ref.Locale)
	for _, u := range units {
		if u.Locale != ref.Locale || u.DisplayPath != ref.File {
			continue
		}
		blocks, missing, berr := a.bilingualBlocks(ctx, u)
		if berr != nil {
			if errors.Is(berr, errTargetUnreadable) {
				continue
			}
			return nil, NoReaderError(berr, relativeToRoot(root, u.SourcePath), u.SourceFormat, a.discoveredPlugins()...)
		}
		if missing {
			continue
		}
		for _, b := range blocks {
			if !b.Translatable || blockKey(b) != ref.Key {
				continue
			}
			info := &ReviewUnitInfo{
				Locale:     ref.Locale,
				Language:   ref.Locale,
				File:       ref.File,
				Key:        ref.Key,
				Collection: u.Collection,
				Source:     b.SourceText(),
				Target:     b.TargetText(loc),
				Status:     unitState(b, ref.Locale),
			}
			st, serr := a.OpenProjectState(ctx, root)
			if serr != nil {
				return nil, serr
			}
			records, rerr := a.translationRecords(ctx, st, root, a.documentIndexOrEmpty(ctx, root).Scope(root, u.SourcePath), blocks, loc)
			if rerr != nil {
				return nil, rerr
			}
			var record *state.UnitState
			if us, found := records.Of(ref.Key); found {
				record = &us
				read := state.ReadTarget(b, loc, model.LocaleID(a.SourceLocale()))
				info.Stale = us.SourceStale(read)
				if us.Fresh(read) {
					if us.Status != "" {
						info.Status = string(us.Status)
					}
					info.ReviewState = us.Decision.ReviewState
					info.Note, _ = us.Decision.Said()
					info.By = us.Decision.By
				}
				if us.AIReview.Fresh(read) {
					score := us.AIReview.Score
					info.AIScore = &score
					info.AIModel = us.AIReview.Model
					info.AIFindings = us.AIReview.Findings
				}
			}
			if opts.WithContext {
				// The blocks are already in document order and already
				// overlaid with the locale, so the neighbourhood costs one
				// index rather than a second read.
				cmd := NewEnvCommand(ctx, "review")
				AddProjectFlag(cmd)
				AddResourceFlags(cmd)
				if ferr := cmd.Flags().Set("project", projectPath); ferr != nil {
					return nil, fmt.Errorf("bind project: %w", ferr)
				}
				info.Context = a.AssembleReviewContext(ctx, ReviewContextRequest{
					Cmd:        cmd,
					Root:       root,
					SourcePath: u.SourcePath,
					Collection: u.Collection,
					Locale:     ref.Locale,
					SourceLang: a.SourceLang,
					Blocks:     blocks,
					Key:        ref.Key,
					Window:     opts.Window,
					Memory:     a.ReviewMemory(ctx, root),
					Unit:       record,
				})
				if info.Context != nil {
					info.Context.Provenance.Stale = info.Stale
				}
			}
			return info, nil
		}
	}
	return nil, fmt.Errorf("block %q (%s) under review not found in %s", ref.Key, ref.Locale, ref.File)
}

// DecisionScope is a document's ADDRESS: its SOURCE file, relative to the
// project root, in slash form. It is what a decision is scoped by where the
// project holds no durable key for the document (a fresh checkout, a build
// with no store), and it is the fallback DocumentIndex.Scope falls back to.
//
// Reach for DocumentIndex.Scope rather than this. The address is not the
// identity: renaming a file changes it, and a decision keyed on it is detached
// by a rename, silently. This stays exported because the fallback has to be one
// definition: every party that records a decision and every party that reads
// one back has to name an unresolved document the same way.
func DecisionScope(root, sourcePath string) string {
	return filepath.ToSlash(relToRoot(root, sourcePath))
}

// relToRoot renders a unit path relative to the project root when possible:
// the shape the connector names items by. An outside-the-root or already-
// relative path is kept verbatim.
func relToRoot(root, p string) string {
	if p == "" || !filepath.IsAbs(p) {
		return p
	}
	if rel, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return p
}

// sameSaid reports whether a recorded decision carries note and host, reading
// a record a released client wrote the way every reader does
// (state.Decision.Said).
func sameSaid(d state.Decision, note, host string) bool {
	n, h := d.Said()
	return n == note && h == host
}
