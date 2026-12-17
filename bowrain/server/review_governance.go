package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/review"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
)

// reviewSoD is the review gate for one request: the permission for the
// language and the workspace separation-of-duties policy, in one answer.
//
// The answer itself lives in bowrain/review, which the sync worker asks the
// same question of. This is the request's side of it: where the actor, the
// workspace and the language permission come from an echo context, where a
// violation is recorded in the audit trail, and where a refusal becomes the
// reviewFault the routes already render.
type reviewSoD struct {
	gate *review.Gate
}

// quiet stops vet from filing a record per target. An approve-passing pass over
// a corpus the caller wrote would otherwise file one per block, on a bus that
// drops what it cannot keep up with; the handler files one with the count.
func (g *reviewSoD) quiet() *reviewSoD {
	if g != nil {
		g.gate.Quiet()
	}
	return g
}

// violations is how many pairs the policy caught, for the single record a bulk
// pass files.
func (g *reviewSoD) violations() int {
	if g == nil {
		return 0
	}
	return g.gate.Violations()
}

// newReviewSoD opens the gate for a pass: the workspace policy once, and the
// authorship of every (block, locale) pair the pass may touch in one query, so
// a selection of a thousand blocks costs one round trip and not a thousand.
//
// It reports an error only when a store that keeps target authorship failed to
// answer: a discarded error would disable the four-eyes check rather than
// tighten it, so the caller refuses the request instead.
func (s *Server) newReviewSoD(ctx context.Context, c *echo.Context, projectID, stream string, blockIDs, locales []string) (*reviewSoD, error) {
	actor, _ := c.Get("user_id").(string)
	wsID, _ := c.Get("workspace_id").(string)

	cfg := review.Config{
		Actor:       actor,
		WorkspaceID: wsID,
		ProjectID:   projectID,
		Stream:      stream,
		BlockIDs:    blockIDs,
		Locales:     locales,
		Permits: func(locale string) bool {
			return allowsLanguage(c, platauth.PermReview, locale)
		},
		Record: func(resource string, mode platauth.SoDMode, targets int) {
			s.recordSoDViolation(c, actor, resource, mode, targets)
		},
	}
	if s.AuthStore != nil {
		cfg.Policy = s.AuthStore
	}
	if ts, ok := s.ContentStore.(platstore.TargetAuthorStore); ok {
		cfg.Authors = ts
	}
	g, err := review.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &reviewSoD{gate: g}, nil
}

// vet asks the gate about one block's target and renders a refusal the way the
// routes answer it: the single route as a 403, a batch route as a record
// against the block, so one protected block never answers for a whole
// selection.
func (g *reviewSoD) vet(blockID, locale string) error {
	if g == nil {
		return reviewFault{http.StatusForbidden, "review permission could not be resolved"}
	}
	return g.answer(g.gate.Allow(blockID, locale))
}

// vetOwn is vet for a target whose wording the actor writes in this pass.
func (g *reviewSoD) vetOwn(blockID, locale string) error {
	if g == nil {
		return g.vet(blockID, locale)
	}
	return g.answer(g.gate.AllowOwn(blockID, locale))
}

// vetBy is vet for a target known to be written by author.
func (g *reviewSoD) vetBy(blockID, locale, author string) error {
	if g == nil {
		return g.vet(blockID, locale)
	}
	return g.answer(g.gate.AllowVariantBy(blockID, locale, locale, author))
}

// answer renders the gate's refusal the way the routes answer it.
func (g *reviewSoD) answer(err error) error {
	if refusal, ok := errors.AsType[review.Refusal](err); ok {
		if refusal.Reason == venue.RefusedSeparationOfDuties {
			return reviewFault{http.StatusForbidden, sodRefusal}
		}
		return reviewFault{http.StatusForbidden, "no review permission for " + refusal.Locale}
	}
	return err
}

// reviewLedger writes review verdicts where they last. Two writes, in order:
// the decision ledger, carrying the decider's identity, the time and the hash
// of the translation each verdict blesses, and then the workspace content
// memory through jobs.PromoteDecisionsToMemory, the same door the push-ingest
// path uses, so the two entry points cannot disagree about what an approval
// admits.
//
// Everything a verdict needs beyond the verdict itself resolves once, when the
// ledger opens: the decider's readable name, and (on the first verdict that is
// a corpus verdict) the project's source language and the workspace memory. A
// pass over a corpus then pays per batch rather than per block.
//
// Best-effort by design: the projected status is already written, so a store
// without the ledger capability, or a failed write, must not fail the review
// the user just made. Every failure is logged, because a ledger that quietly
// misses reviews is worse than none.
type reviewLedger struct {
	srv       *Server
	ds        platstore.DecisionStore
	projectID string
	stream    string
	decider   string
	// reviewer is the user id of the member acting, recorded beside each
	// decision this ledger writes (platstore.WithReviewer); "" for a tool.
	reviewer string

	// Where this pass decides, resolved on first need and remembered,
	// including a failure: a pass whose project or workspace cannot be read
	// must not re-ask per batch.
	scopeResolved bool
	project       *platstore.Project
	sourceLang    model.LocaleID
	workspaceSlug string

	// The corpus, opened on first need and remembered the same way.
	corpusResolved bool
	memory         memory.Store

	// The governing context per (item, locale), resolved on first need: the
	// stamp of each block, which is the item's point unless a recipe selector
	// places the block at a point of its own. A bulk approve walks thousands
	// of blocks across a handful of items, so each item's points are resolved
	// once.
	governing map[[2]string]*coreprofile.PlacedStamps

	// The project's governance document and operation log, resolved on first
	// need and remembered, a failure included.
	logResolved bool
	logContext  platgraph.ProjectContext
}

// newReviewLedger opens a ledger over the request's content store, or reports
// nil when the store keeps no decision ledger.
func (s *Server) newReviewLedger(ctx context.Context, c *echo.Context, projectID, stream string) *reviewLedger {
	ds, ok := s.ContentStore.(platstore.DecisionStore)
	if !ok {
		return nil
	}
	// The decider, as readably as the auth store can name them. Falls back to
	// the opaque user id, an identity if a terse one.
	decider, _ := c.Get("user_id").(string)
	// The member a review action is recorded for: the authenticated user,
	// and nobody when a tool acts.
	reviewer := decider
	if requestActorOf(c).isTool() {
		reviewer = ""
	}
	if s.AuthStore != nil && decider != "" {
		if u, err := s.AuthStore.GetUser(ctx, decider); err == nil && u != nil && u.Email != "" {
			decider = u.Email
		}
	}
	return &reviewLedger{
		srv: s, ds: ds, projectID: projectID, stream: stream, decider: decider, reviewer: reviewer,
		governing: map[[2]string]*coreprofile.PlacedStamps{},
	}
}

// governingFingerprint is the context in force where a unit sits, for the
// locale being decided: the voice guidance, term rules and constraint that
// govern the block, at the item's point or, for a block a recipe selector
// places at a point of its own, at that point (coreprofile.PlacedAt).
//
// Where a push has given the stream a governance document and bound the
// project's operation log, the context is folded from the log through the
// recipe (platgraph.ProjectContext.Stamps). A checkout resolves it the same
// way, and so does the decision context, so an approval here records what the
// same approval in kapi records.
//
// Otherwise it is resolved through jobs.TranslateBinding, the binding the
// editor translate and the worker's jobs read. No voice and no terms yield
// the empty fingerprint, which reads as an ad-hoc decision and never fails the
// review.
//
// The ledger resolves each item's points once per locale.
func (l *reviewLedger) governingFingerprint(ctx context.Context, sb *venue.StoredBlock, locale string) string {
	if l == nil || sb == nil || sb.ItemName == "" || locale == "" || !l.resolveScope(ctx) {
		return ""
	}
	var ref constraint.BlockRef
	if sb.Block != nil {
		ref = constraint.BlockOf(sb.Block)
	}
	return l.stampsFor(ctx, sb.ItemName, locale).For(ref).ContextFP
}

// stampsFor resolves the stamps of an item's blocks for a locale, once.
func (l *reviewLedger) stampsFor(ctx context.Context, itemName, locale string) *coreprofile.PlacedStamps {
	key := [2]string{itemName, locale}
	if stamps, ok := l.governing[key]; ok {
		return stamps
	}
	if pc := l.projectContext(ctx); pc.Ready() {
		stamps, err := pc.Stamps(ctx, itemName, locale)
		if err == nil {
			l.governing[key] = stamps
			return stamps
		}
		slog.WarnContext(ctx, "governing context not folded from the operation log; resolving it from the stores",
			"project", l.projectID, "stream", l.stream, "item", itemName, "error", err)
	}
	voiceCtx := l.srv.editorVoiceContext()
	b := jobs.TranslateBinding{
		Store:            l.srv.ContentStore,
		Voice:            voiceCtx.Voice,
		WorkspaceDefault: voiceCtx.WorkspaceDefault,
		Terms:            editorTerms(ctx, voiceCtx, l.workspaceSlug, l.projectID),
		Project:          l.project,
		WorkspaceID:      l.project.WorkspaceID,
		ProjectID:        l.projectID,
		Stream:           l.stream,
		ItemName:         itemName,
		TargetLocale:     model.LocaleID(locale),
	}
	stamps := b.Stamps(ctx)
	l.governing[key] = stamps
	return stamps
}

// projectContext is the stream's governance document and the project's
// operation log, resolved once per ledger.
func (l *reviewLedger) projectContext(ctx context.Context) platgraph.ProjectContext {
	if !l.logResolved {
		l.logResolved = true
		pc, err := l.srv.navProjectContext(ctx, l.projectID, l.stream)
		if err != nil {
			slog.WarnContext(ctx, "project governance context unavailable",
				"project", l.projectID, "stream", l.stream, "error", err)
		}
		l.logContext = pc
	}
	return l.logContext
}

// reviewed marks the decisions written with ctx as this ledger's member's
// review action.
func (l *reviewLedger) reviewed(ctx context.Context) context.Context {
	if l.reviewer == "" {
		return ctx
	}
	return platstore.WithReviewer(ctx, l.reviewer)
}

// write files a batch of verdicts and promotes what they bless.
func (l *reviewLedger) write(ctx context.Context, decisions []venue.UnitDecision) {
	if l == nil || len(decisions) == 0 {
		return
	}
	if _, err := l.ds.UpsertUnitDecisions(l.reviewed(ctx), l.projectID, l.stream, decisions); err != nil {
		slog.WarnContext(ctx, "review decisions not recorded in ledger",
			"project", l.projectID, "stream", l.stream, "count", len(decisions), "error", err)
		return
	}
	corpus := make([]venue.UnitDecision, 0, len(decisions))
	for _, d := range decisions {
		if d.ReviewState != "" {
			corpus = append(corpus, d) // a plain un-review is no corpus verdict
		}
	}
	if len(corpus) == 0 || !l.resolveCorpus(ctx) {
		return
	}
	pm, ok := l.memory.(jobs.PromotionMemory)
	if !ok {
		slog.WarnContext(ctx, "memory promotion skipped: the workspace memory cannot record an approval as one writer among others",
			"project", l.projectID)
		return
	}
	jobs.PromoteDecisionsToMemory(ctx, l.srv.ContentStore, pm, l.projectID, l.stream, l.sourceLang, corpus)
}

// clearDraftBasis removes the platform's mark that it has already drafted this
// unit against the source the block holds now (store.DraftBasis).
//
// The mark is what stops a stale decided unit from being drafted again on every
// pass: once it names the current source, the unit waits on a reviewer instead.
// A rejection is that reviewer saying the draft will not do, so the unit is
// owed a fresh one and the mark has to go. Left standing, a rejected re-draft
// would read as stale, be owed nothing, and wait on a review that is already in.
//
// Best-effort, like every other ledger write here: the rung the reviewer set is
// already stored, and a failure costs the unit a pass, never the verdict.
func (l *reviewLedger) clearDraftBasis(ctx context.Context, sb *venue.StoredBlock, locale string) {
	if l == nil || sb == nil || sb.SourceID == "" || sb.ItemName == "" {
		return
	}
	err := l.ds.RecordDraftBases(ctx, l.projectID, l.stream, []platstore.DraftBasis{{
		ItemName: sb.ItemName, Unit: sb.SourceID, Variant: locale,
	}})
	if err != nil {
		slog.WarnContext(ctx, "rejected translation's draft mark not cleared; the next pass may leave it waiting on a review already made",
			"project", l.projectID, "stream", l.stream, "unit", sb.SourceID, "locale", locale, "error", err)
	}
}

// resolveScope finds the project this pass decides in and the slug of the
// workspace holding its stores, once, and reports whether both answered.
//
// It is the half the governing context needs. Promotion needs the content
// memory on top, which resolveCorpus opens.
func (l *reviewLedger) resolveScope(ctx context.Context) bool {
	if l.scopeResolved {
		return l.project != nil
	}
	l.scopeResolved = true

	proj, err := l.srv.ContentStore.GetProject(ctx, l.projectID)
	if err != nil || proj == nil || proj.DefaultSourceLanguage == "" {
		slog.WarnContext(ctx, "review ledger: project unresolved",
			"project", l.projectID, "error", err)
		return false
	}
	slug := ""
	if l.srv.AuthStore != nil && proj.WorkspaceID != "" {
		if ws, werr := l.srv.AuthStore.GetWorkspace(ctx, proj.WorkspaceID); werr == nil && ws != nil {
			slug = ws.Slug
		}
	}
	if slug == "" {
		slog.WarnContext(ctx, "review ledger: no workspace slug", "project", l.projectID)
		return false
	}
	l.project = proj
	l.sourceLang = proj.DefaultSourceLanguage
	l.workspaceSlug = slug
	return true
}

// resolveCorpus opens the workspace content memory, once, and reports whether
// promotion can proceed.
func (l *reviewLedger) resolveCorpus(ctx context.Context) bool {
	if l.corpusResolved {
		return l.memory != nil
	}
	l.corpusResolved = true

	if !l.resolveScope(ctx) {
		return false
	}
	tm, terr := l.srv.wsStores.getMemory(ctx, l.workspaceSlug)
	if terr != nil {
		slog.WarnContext(ctx, "memory promotion skipped: workspace memory unavailable",
			"workspace", l.workspaceSlug, "error", terr)
		return false
	}
	l.memory = tm
	return true
}

// unitDecisionFor renders one block's rung change as a ledger row.
//
// governing is the fingerprint of the context the decision was made under (see
// reviewLedger.governingFingerprint): the claim a verdict supports is that
// this answer stands under this context, so the context travels with it, on
// the wire and into the content memory the approval promotes to.
//
// Only an approval re-stamps the row's basis and context, which the grading
// reads. A rejection or a withdrawn approval vouches for nothing, so it
// carries prev's basis forward and the unit stays graded as before. prev is
// the row the ledger holds for the unit, nil where it holds none or the
// caller is approving.
//
// The row names its pairing by revision: the revision of the translation it
// judges, and for an approval the revision of the source as the store stamped
// it (StoredBlock.SourceRevision), which a checkout that pulls the decision
// grades it by.
func unitDecisionFor(sb *venue.StoredBlock, locale string, status model.TargetStatus, approved bool, decider, governing string, prev *venue.UnitDecision) venue.UnitDecision {
	reviewState := ""
	switch {
	case approved:
		reviewState = "approved"
	case status == model.TargetStatusDraft:
		reviewState = "rejected"
	}
	basis, basisGoverning := "", ""
	switch {
	case approved:
		basis, basisGoverning = sb.SourceRevision, governing
	case prev != nil:
		basis, basisGoverning = prev.Basis, prev.GoverningFingerprint
	}
	// The instant keeps its fraction: the decision context folds the log as of
	// it, and a write made earlier in the same second governed the decision.
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return venue.UnitDecision{
		ItemName:             sb.ItemName,
		Unit:                 sb.SourceID,
		Variant:              locale,
		Status:               string(status),
		Revision:             platstore.TargetRevision(sb, model.LocaleID(locale)),
		Basis:                basis,
		ReviewState:          reviewState,
		GoverningFingerprint: basisGoverning,
		DecidedBy:            decider,
		DecidedAt:            now,
		Updated:              now,
	}
}

// reviewGateFor names the permission a review call needs. Approving is the
// review permission; withdrawing an approval or rejecting is the translate
// permission that edits the target, so a translator can take back their own
// work without holding review.
func reviewGateFor(approving bool) platauth.Permission {
	if approving {
		return platauth.PermReview
	}
	return platauth.PermTranslate
}

// emitReviewDecisionAudit records one review decision in the audit log: who
// decided, on which block and locale, and the rungs the target moved between.
// The decision ledger carries the same verdict for the content pipeline; this
// is the security trail, and it is written for every rung change a person makes.
func (s *Server) emitReviewDecisionAudit(c *echo.Context, projectID, stream, blockID, locale string, from, to model.TargetStatus, approved bool, note string, reasons []string) {
	s.emitAudit(c, reviewDecisionAudit(projectID, stream, blockID, locale, from, to, approved, note, reasons))
}

// reviewDecisionAudit is the audit event of one review decision.
func reviewDecisionAudit(projectID, stream, blockID, locale string, from, to model.TargetStatus, approved bool, note string, reasons []string) auditEvent {
	data := map[string]string{
		"locale":   locale,
		"stream":   stream,
		"decision": review.DecisionName(approved, to),
	}
	// The note as the person typed it, and the agent host as its own field.
	note, agentHost := change.SplitNote(note)
	if note != "" {
		data["reason"] = note
	}
	if agentHost != "" {
		data["agent_host"] = agentHost
	}
	if len(reasons) > 0 {
		// A JSON array, so each reason stays whole.
		if b, err := json.Marshal(reasons); err == nil {
			data["reasons"] = string(b)
		}
	}
	return auditEvent{
		Type:         platev.EventReviewDecided,
		ProjectID:    projectID,
		ResourceType: "block",
		ResourceID:   blockID,
		Data:         data,
		Before:       map[string]string{"status": string(from)},
		After:        map[string]string{"status": string(to)},
	}
}

// mode is the workspace policy this pass was judged under, for the single
// record a bulk pass files.
func (g *reviewSoD) mode() platauth.SoDMode {
	if g == nil {
		return platauth.SoDOff
	}
	return g.gate.Mode()
}
