package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/auth"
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
// It reports an errGateUnread when the policy or the authorship could not be
// read, so the caller refuses the request and asks for another try
// (review.Open).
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
		cfg.Solo = auth.SoleReviewer(ctx, s.AuthStore, wsID, actor, platauth.PermReview)
	}
	if ts, ok := s.ContentStore.(platstore.TargetAuthorStore); ok {
		cfg.Authors = ts
	}
	g, err := review.Open(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errGateUnread, err)
	}
	return &reviewSoD{gate: g}, nil
}

// errGateUnread marks a review gate that could not be opened, because the
// policy or the authorship it judges by could not be read.
var errGateUnread = errors.New("the review gate could not be opened")

// errStreamUnread marks a gate that could not be opened because the row of the
// stream it is for could not be read.
var errStreamUnread = errors.New("the stream could not be read")

// gateErr answers 503 for a gate that could not be opened, because what it
// judges by could not be read, and serverErr for every other error.
func gateErr(c *echo.Context, err error) error {
	switch {
	case errors.Is(err, errStreamUnread):
		return streamUnavailable(c, err)
	case errors.Is(err, errGateUnread), errors.Is(err, errRulesUnread):
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	default:
		return serverErr(c, err)
	}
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

// selfDecided reports whether the actor's approval of blockID's translation
// in locale passed as a self-review that decides it: work they directed, as
// the workspace's only reviewer (review.Gate.SelfReviewDecided).
func (g *reviewSoD) selfDecided(blockID, locale string) bool {
	return g != nil && g.gate.SelfReviewDecided(blockID, locale)
}

// answer renders the gate's refusal the way the routes answer it.
func (g *reviewSoD) answer(err error) error {
	if refusal, ok := errors.AsType[review.Refusal](err); ok {
		if refusal.SelfReview {
			return reviewFault{http.StatusForbidden, selfReviewNotice}
		}
		switch refusal.Reason {
		case venue.RefusedSeparationOfDuties:
			return reviewFault{http.StatusForbidden, sodRefusal}
		case venue.RefusedMovedOwnWork:
			return reviewFault{http.StatusForbidden, movedOwnWorkRefusal}
		}
		return reviewFault{http.StatusForbidden, "no review permission for " + refusal.Locale}
	}
	return err
}

// reviewLedger says what a review verdict is recorded with, and takes the
// verdict on to the workspace content memory. The record itself, carrying the
// decider's identity, the time and the hash of the translation the verdict
// blesses, lands in the write that moves the block's status
// (store.BlockReviewStore). The content memory follows through jobs.PromoteDecisionsToMemory, the same door the push-ingest
// path uses, so the two entry points cannot disagree about what an approval
// admits.
//
// Everything a verdict needs beyond the verdict itself resolves once, when the
// ledger opens: the decider's readable name, and (on the first verdict that is
// a corpus verdict) the project's source language and the workspace memory. A
// pass over a corpus then pays per batch rather than per block.
//
// Only the content memory is best-effort: by then the review has landed, so a
// promotion that fails is logged and does not fail it.
type reviewLedger struct {
	srv       *Server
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
	// stamp of each block, which is the item's point unless a context file's block entry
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
	if _, ok := s.ContentStore.(platstore.DecisionStore); !ok {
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
		srv: s, projectID: projectID, stream: stream, decider: decider, reviewer: reviewer,
		governing: map[[2]string]*coreprofile.PlacedStamps{},
	}
}

// governingFingerprint is the context in force where a unit sits, for the
// locale being decided: the voice guidance, term rules and constraint that
// govern the block, at the item's point or, for a block a context file's block entry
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
// review. So does a context that cannot be read: the decision then names none,
// rather than one that did not govern it.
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
	stamps := l.stampsFor(ctx, sb.ItemName, locale)
	if stamps == nil {
		return ""
	}
	return stamps.For(ref).ContextFP
}

// stampsFor resolves the stamps of an item's blocks for a locale, once. It is
// nil when what governs the item could not be read.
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
		Project:          l.project,
		WorkspaceID:      l.project.WorkspaceID,
		ProjectID:        l.projectID,
		Stream:           l.stream,
		ItemName:         itemName,
		TargetLocale:     model.LocaleID(locale),
	}
	var stamps *coreprofile.PlacedStamps
	tb, err := editorTerms(ctx, voiceCtx, l.workspaceSlug, l.projectID)
	if err != nil {
		err = b.TermsUnread(ctx, err)
	} else {
		b.Terms = tb
		var governs jobs.GoverningContext
		if governs, err = b.Resolve(ctx); err == nil {
			stamps = governs.Stamps()
		}
	}
	if err != nil {
		slog.WarnContext(ctx, "a decision is recorded without the context that governs it, which could not be read",
			"project", l.projectID, "stream", l.stream, "item", itemName, "error", err)
	}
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
	if l == nil || l.reviewer == "" {
		return ctx
	}
	return platstore.WithReviewer(ctx, l.reviewer)
}

// promote takes recorded verdicts on to the workspace content memory.
func (l *reviewLedger) promote(ctx context.Context, decisions []venue.UnitDecision) {
	if l == nil || len(decisions) == 0 {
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
	// The member reviewing records the verdicts in the memory's history; a
	// tool's pass records under the decider it acts as.
	recorder := l.reviewer
	if recorder == "" {
		recorder = l.decider
	}
	jobs.PromoteDecisionsToMemory(memory.WithRecorder(ctx, recorder), l.srv.ContentStore, pm, l.projectID, l.stream, l.sourceLang, corpus)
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

// reviewGateFor names the permission a review call needs before its blocks are
// read. An approval and a rejection end the wait for a reviewer, so both take
// the review permission. A withdrawal takes translate, and for each block
// whose reviewer's decision it would take back, review as well
// (streamPolicy.withdraw).
func reviewGateFor(outcome change.Outcome) platauth.Permission {
	if outcome == change.OutcomeWithdraw {
		return platauth.PermTranslate
	}
	return platauth.PermReview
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
