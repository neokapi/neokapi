package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	coreobserve "github.com/neokapi/neokapi/core/observe"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/workspace"
)

// contextDeckPageSize is the cards a page holds when the request names no
// limit, and contextDeckMaxPage the most it may ask for.
const (
	contextDeckPageSize = 50
	contextDeckMaxPage  = 200
)

// Codes a context deck decision is refused with.
const (
	deckCodeStale        = "stale"
	deckCodeUpdateApp    = "update_app"
	deckCodeNotPending   = "not_pending"
	deckCodeNotOffered   = "action_not_offered"
	deckCodeRetireHeld   = "retire_needs_approval"
	deckCodeEditHeld     = "edit_needs_approval"
	deckCodeNoContextKey = "no_context_key"
	deckModePending      = "pending"
	deckOutcomeAttested  = "attested"
	// deckOutcomeSelfReviewed is a self-review: the card moved to a peer.
	deckOutcomeSelfReviewed = "self_reviewed"
	deckOutcomeKept         = "kept"
	deckOutcomeDropped      = "dropped"
	deckOutcomeProposed     = "proposed"
	deckOutcomeSuggested    = "suggested"
	deckOutcomeWaiting      = "waiting"
)

func (s *Server) registerContextDeckRoutes(g *echo.Group) {
	g.GET("/:id/context/deck", s.HandleContextDeck)
	g.GET("/:id/context/deck/card", s.HandleContextDeckCard)
	g.GET("/:id/context/deck/origins/:op", s.HandleContextDeckOrigin)
	g.GET("/:id/context/deck/examples", s.HandleContextRuleExamples)
	// A tool's decision is admitted as a suggestion (admission).
	g.POST("/:id/context/deck/decide", s.HandleContextDeckDecide)
	g.POST("/:id/context/deck/undo", s.HandleContextDeckUndo)
	s.registerContextSessionRoutes(g)
}

// contextDeckResponse is a page of the context deck.
type contextDeckResponse struct {
	Mode string `json:"mode"`
	// Bound says the project's context has a project key, which an
	// attestation needs. A project no push has bound offers no keep.
	Bound      bool              `json:"bound"`
	Counts     contextDeckCounts `json:"counts"`
	Cards      []contextDeckCard `json:"cards"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

// contextDeckDecideRequest is one decision about one card.
type contextDeckDecideRequest struct {
	Item contextop.ItemRef `json:"item"`
	// Revision is the revision the card showed. A decision about a revision
	// that has moved is refused as stale.
	Revision string `json:"revision"`
	// BaseRevision is the card's base_revision: the terms-store revision of
	// the concept it showed. A decision that writes the concept (keeping or
	// dropping a candidate, retiring a concept, keeping a proposed target
	// term) acts at it, and is refused without it.
	BaseRevision string `json:"base_revision,omitempty"`
	// Approval is what the card showed of a change that waits for review. A
	// keep of such a card is refused without it, and refused as stale when
	// the change differs from it now.
	Approval *reviewShown `json:"approval,omitempty"`
	// Action is keep, reject or later.
	Action string `json:"action"`
	Note   string `json:"note,omitempty"`
	// Text is the reviewer's own wording, sent with keep on a card that
	// offers edit: the target term to add in place of the proposed one, or
	// the replacement a suggested term rule is kept with.
	Text string `json:"text,omitempty"`
	// Forms are the other forms to keep a proposed target term with, each as
	// proposed or the reviewer's own. Left out, the keep takes the proposed
	// forms with the proposed term, and none with the reviewer's own wording.
	Forms *[]string `json:"forms,omitempty"`
	// The answer about the other forms of a suggested term rule's words, which
	// the app reads from POST /:ws/:id/rules/:ref/decide/consequence.
	wordFormsAnswer
}

// contextDeckDecideResponse is what a decision did.
type contextDeckDecideResponse struct {
	// Outcome is attested, kept (a suggestion kept and attested), dropped,
	// self_reviewed or later. Three more leave something to review. With
	// proposed, a change set waits for review. With suggested, the reviewer's
	// own wording waits for a second person under the workspace's
	// separation-of-duties policy. With waiting, the reject is a suggestion,
	// and a change to the rule still waits for a reviewer.
	Outcome     string `json:"outcome"`
	ChangesetID string `json:"changeset_id,omitempty"`
	// ProposedBy names the members whose change still waits, for the waiting
	// outcome.
	ProposedBy []string `json:"proposed_by,omitempty"`
	// Undo takes a dropped voice rule back: a client sends it to
	// POST /:ws/:id/context/deck/undo with the card's item.
	Undo string `json:"undo,omitempty"`
}

// contextDeckSource reads what the deck of a project is dealt from.
//
// It is traced as the span the log's reading nests in: fetching its segments,
// merging them, and the records and entries read from the merge.
func (s *Server) contextDeckSource(ctx context.Context, wsID, wsSlug string, project *platstore.Project, userID string) (_ deckSource, err error) {
	ctx, span := coreobserve.Start(ctx, "context.log", "context log: read")
	defer func() { span.End(err) }()
	src := deckSource{wsID: wsID, wsSlug: wsSlug, project: project}
	cos, ok := s.contextObjects()
	if !ok {
		return src, nil
	}
	raw, err := cos.ContextKey(ctx, project.ID)
	if err != nil {
		return src, err
	}
	src.key = workspace.ProjectKey(raw)
	if src.key == "" {
		return src, nil
	}
	ledger, err := s.ContextLedger(ctx, project.ID, LedgerMember{UserID: userID})
	if err != nil {
		return src, err
	}
	if src.records, err = ledger.Records(ctx, contextop.Filter{}); err != nil {
		return src, err
	}
	// Who pushed each operation, as the server stamped the copy it accepted
	// first. A later copy in another segment takes no credit.
	if src.log, err = admission.ReadProjectLog(ctx, cos, project.ID, src.key); err != nil {
		return src, err
	}
	src.pushers = make(map[string]platstore.Pusher, len(src.log))
	for _, e := range src.log {
		src.pushers[e.Op.ID] = e.PushedBy
	}
	src.waiting = admission.WaitingIn(src.log)
	src.waitsOn = admission.WaitingOn(src.log, src.waiting)
	src.decidedAlone, src.lapsed = admission.DecidedAlone(src.log), admission.LapsedIn(src.log)
	_, ops, _, verdicts, err := s.contextLogs.project(project.ID).readVerdicts(ctx, cos, project.ID)
	if err != nil {
		return src, err
	}
	src.decided = deciders(ops, verdicts)
	return src, nil
}

// requestReviewer is the signed-in member of a request as the deck judges
// them.
func (s *Server) requestReviewer(c *echo.Context, wsID string) deckReviewer {
	member := s.ledgerMemberOf(c)
	ctx := c.Request().Context()
	languages := callerLanguages(c)
	return deckReviewer{
		userID:    member.UserID,
		name:      s.ledgerName(ctx, member.UserID),
		perms:     member.Permissions,
		reach:     member.Reach,
		alone:     s.aloneIn(ctx, wsID, member.UserID),
		languages: languages,
		sod:       s.reviewerSoD(ctx, wsID),
		person:    member.Tool == "" && member.Claim == "",
		signedIn:  requestActorOf(c).signedIn(),
		terms:     s.termDeciderOf(c, wsID),
	}
}

// reviewerSoD is the workspace's separation-of-duties policy as a deal
// judges by it. A policy the store cannot read is block, never off, so a
// keep the policy would hold back is not offered.
func (s *Server) reviewerSoD(ctx context.Context, wsID string) platauth.SoDMode {
	if s.AuthStore == nil {
		return platauth.SoDOff
	}
	mode, err := s.AuthStore.GetSoDMode(ctx, wsID)
	if err != nil {
		return platauth.SoDBlock
	}
	if mode == "" {
		return platauth.SoDOff
	}
	return mode
}

// deckRequest reads the project, the reviewer and the deck source of a deck
// request.
func (s *Server) deckRequest(c *echo.Context) (deckSource, deckReviewer, error) {
	if s.ContentStore == nil {
		return deckSource{}, deckReviewer{}, errors.New("content store not configured")
	}
	ctx := c.Request().Context()
	project, err := s.ContentStore.GetProject(ctx, projectParam(c))
	if err != nil {
		return deckSource{}, deckReviewer{}, noSuchProject(err)
	}
	wsID, _ := c.Get("workspace_id").(string)
	rv := s.requestReviewer(c, wsID)
	src, err := s.contextDeckSource(ctx, wsID, c.Param("ws"), project, rv.userID)
	return src, rv, err
}

// HandleContextDeck answers GET /:ws/:id/context/deck: the project's context
// items no attestation covers at their current revision, as cards in deck
// order, with their counts by kind. ?mode=pending is the one mode; ?kind=
// narrows to one card kind; ?coauthored=agent narrows to the cards an agent
// or a tool co-authored, and ?coauthored=mine to those the reader directed;
// ?cursor= and ?limit= page it.
func (s *Server) HandleContextDeck(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if mode := c.QueryParam("mode"); mode != "" && mode != deckModePending {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("mode %q is not supported: the deck deals pending items only", mode)})
	}
	src, rv, err := s.deckRequest(c)
	if errors.Is(err, errNoProject) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
	}
	if err != nil {
		return serverErr(c, err)
	}
	cards, err := s.pendingContext(c.Request().Context(), src, rv)
	if err != nil {
		return serverErr(c, err)
	}
	if cards, err = s.withoutHeld(c.Request().Context(), src.project.ID, rv.userID, cards); err != nil {
		return serverErr(c, err)
	}
	out := contextDeckResponse{Mode: deckModePending, Bound: src.key != "", Counts: countDeck(cards)}
	if kind := c.QueryParam("kind"); kind != "" {
		cards = slices.DeleteFunc(cards, func(card contextDeckCard) bool { return card.Kind != kind })
	}
	cards, ok := coAuthoredFilter(cards, c.QueryParam("coauthored"))
	if !ok {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("coauthored %q is neither agent nor mine", c.QueryParam("coauthored"))})
	}
	limit, _ := strconv.Atoi(c.QueryParam("limit"))
	if limit <= 0 {
		limit = contextDeckPageSize
	}
	limit = min(limit, contextDeckMaxPage)
	offset, _ := strconv.Atoi(c.QueryParam("cursor"))
	offset = max(0, min(offset, len(cards)))
	end := min(offset+limit, len(cards))
	out.Cards = cards[offset:end]
	if end < len(cards) {
		out.NextCursor = strconv.Itoa(end)
	}
	if out.Cards == nil {
		out.Cards = []contextDeckCard{}
	}
	return c.JSON(http.StatusOK, out)
}

// HandleContextDeckCard answers GET /:ws/:id/context/deck/card?kind=&item=:
// the card of one item, as the deck deals it to the caller, or of a term
// somebody suggested (suggested_terms.go). An item that waits for no decision
// of theirs is not found.
func (s *Server) HandleContextDeckCard(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	src, rv, err := s.deckRequest(c)
	if errors.Is(err, errNoProject) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
	}
	if err != nil {
		return serverErr(c, err)
	}
	cards, err := s.pendingContext(c.Request().Context(), src, rv)
	if err != nil {
		return serverErr(c, err)
	}
	item := contextop.ItemRef{Kind: contextop.ItemKind(c.QueryParam("kind")), ID: c.QueryParam("item")}
	card, ok := findCard(cards, item)
	if !ok && item.Kind == contextop.ItemOp {
		if card, _, ok, err = s.suggestedTermCard(c.Request().Context(), src, rv, item.ID, false); err != nil {
			return serverErr(c, err)
		}
	}
	if !ok {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "the item is not waiting for review", Code: deckCodeNotPending})
	}
	return c.JSON(http.StatusOK, card)
}

// contextDeckOriginResponse is a page of the items one bulk operation
// brought in.
type contextDeckOriginResponse struct {
	Origin *contextDeckOrigin `json:"origin"`
	// Total counts the items the project holds from the operation, and
	// Pending those still waiting for review.
	Total      int               `json:"total"`
	Pending    int               `json:"pending"`
	Cards      []contextDeckCard `json:"cards"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

// HandleContextDeckOrigin answers GET /:ws/:id/context/deck/origins/:op: the
// bulk operation op and the items of the project it brought in, reviewed or
// not, in deck order. ?cursor= and ?limit= page it.
func (s *Server) HandleContextDeckOrigin(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	src, rv, err := s.deckRequest(c)
	if errors.Is(err, errNoProject) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
	}
	if err != nil {
		return serverErr(c, err)
	}
	op := c.Param("op")
	cards, err := s.contextItems(c.Request().Context(), src, rv)
	if err != nil {
		return serverErr(c, err)
	}
	cards = slices.DeleteFunc(cards, func(card contextDeckCard) bool { return card.Origin == nil || card.Origin.ID != op })
	out := contextDeckOriginResponse{Total: len(cards)}
	for _, card := range cards {
		if !card.Reviewed {
			out.Pending++
		}
	}
	if len(cards) > 0 {
		out.Origin = cards[0].Origin
	} else {
		for _, o := range s.deckOrigins(c.Request().Context(), bulkRecords(src), src, map[string]string{}) {
			if o.ID == op {
				out.Origin = o
			}
		}
	}
	if out.Origin == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "no bulk operation of this project has that id"})
	}
	limit, _ := strconv.Atoi(c.QueryParam("limit"))
	if limit <= 0 {
		limit = contextDeckPageSize
	}
	limit = min(limit, contextDeckMaxPage)
	offset, _ := strconv.Atoi(c.QueryParam("cursor"))
	offset = max(0, min(offset, len(cards)))
	end := min(offset+limit, len(cards))
	out.Cards = slices.Clone(cards[offset:end])
	for i := range out.Cards {
		out.Cards[i].Origin = nil
	}
	if end < len(cards) {
		out.NextCursor = strconv.Itoa(end)
	}
	if out.Cards == nil {
		out.Cards = []contextDeckCard{}
	}
	return c.JSON(http.StatusOK, out)
}

// HandleContextDeckDecide answers POST /:ws/:id/context/deck/decide: one
// decision about one card (decideContextCard says what each action does). A
// card another person's live session holds answers 409 held. A decision
// about a card the caller's own session holds is recorded in that session
// and releases the card.
func (s *Server) HandleContextDeckDecide(c *echo.Context) error {
	var req contextDeckDecideRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	req.Note = strings.TrimSpace(req.Note)
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if !platstore.StorableItem(req.Item) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "the item contains a NUL byte, which is not allowed"})
	}
	css, sessions := s.contextSessionStore()
	if !sessions || req.Action == deckActionLater {
		return s.decideContextCard(c, req)
	}
	ctx := c.Request().Context()
	userID := s.ledgerMemberOf(c).UserID
	own, held, err := s.sessionHolding(ctx, css, projectParam(c), userID, req.Item)
	if err != nil {
		return serverErr(c, err)
	}
	if held {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "this card is in another person's session", Code: deckCodeHeld})
	}
	if err := s.decideContextCard(c, req); err != nil || own == "" || responseStatusOf(c) != http.StatusOK {
		return err
	}
	now := sessionNow().UTC()
	d := platstore.ContextSessionDecision{Item: req.Item, Outcome: sessionOutcome(req), At: now}
	if err := css.RecordContextSessionDecision(ctx, own, d, now.Add(contextSessionIdle)); err != nil {
		c.Logger().Error("record a decision in context session", "session", own, "error", err)
	}
	return nil
}

// decideContextCard makes one decision about one card. Keep records an
// attestation of the revision the card showed, and for a suggestion keeps it
// first. Keep on a candidate term makes its proposed term preferred, attests
// the concept as it then reads, and starts proposing its term in each target
// language. Keep on a term-translation card adds the proposed term, or the
// reviewer's wording in text, to the concept. Reject drops a term rule or a
// note from the ledger. It deletes a candidate term and records that it is
// not one, and proposes a change set that deprecates the terms of any other
// concept. Reject takes a voice rule out of its voice profile
// (dropVoiceRule). Later records nothing. A revision that has moved since the card
// was dealt answers 409 stale with the card as it reads now.
func (s *Server) decideContextCard(c *echo.Context, req contextDeckDecideRequest) error {
	if req.Action == deckActionLater {
		return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckActionLater})
	}
	if req.Action != deckActionKeep && req.Action != deckActionReject {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("action %q is none of keep, reject and later", req.Action)})
	}
	ctx := c.Request().Context()
	src, rv, err := s.deckRequest(c)
	if errors.Is(err, errNoProject) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
	}
	if err != nil {
		return serverErr(c, err)
	}
	if src.key == "" {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: ErrNoContextKey.Error(), Code: deckCodeNoContextKey})
	}
	cards, err := s.pendingContext(ctx, src, rv)
	if err != nil {
		return serverErr(c, err)
	}
	card, ok := findCard(cards, req.Item)
	if !ok && req.Item.Kind == contextop.ItemOp {
		return s.decideSuggestedTerm(c, src, rv, req)
	}
	if !ok {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "the item is not waiting for review", Code: deckCodeNotPending})
	}
	if card.Revision != req.Revision {
		return c.JSON(http.StatusConflict, map[string]any{
			"error": "the item changed since the card was dealt", "code": deckCodeStale, "card": card,
		})
	}
	if !slices.Contains(card.Actions, req.Action) {
		refusal := req.Action + " is not offered on this card"
		if card.may == termSuggests {
			refusal = "this term also applies where you do not manage terms, so a member who manages them there decides it"
		}
		if card.KeepRefused == keepRefusedSuggested && req.Action == deckActionKeep {
			refusal = "you already suggested a wording for this term, and another member decides it"
		}
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: refusal, Code: deckCodeNotOffered})
	}
	if (req.Text != "" || req.Forms != nil) && (req.Action != deckActionKeep || !slices.Contains(card.Actions, deckActionEdit)) {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "this card's wording cannot be edited", Code: deckCodeNotOffered})
	}

	if req.Action == deckActionKeep && len(card.waiting) > 0 {
		return s.approveCard(c, src, rv, card, req.Approval)
	}
	if req.Action == deckActionKeep && card.Basis == contextop.BasisSelfReview && card.decides {
		// A self-review is a person's: a tool or a claim the member's token
		// runs keeps as it keeps any card, as a suggestion (deckPlan).
		if m := s.ledgerMemberOf(c); m.Tool == "" && m.Claim == "" {
			return s.selfReviewCard(c, src, rv, card, req)
		}
	}
	if writesConcept(card, req.Action) {
		// The decision acts on the concept as the card showed it. An app
		// that does not say which version that was is refused, never applied
		// to the concept as it stands now.
		if req.BaseRevision == "" {
			return c.JSON(http.StatusPreconditionRequired, ErrorResponse{
				Error: "this app did not send which version of the term the decision is about; update the app and refresh the deck", Code: deckCodeUpdateApp,
			})
		}
		if req.BaseRevision != card.BaseRevision {
			return s.refuseStaleCard(c, src, rv, card)
		}
	}
	if card.Kind == deckKindTermTranslation {
		return s.decideTermTranslation(c, src, rv, cards, card, req)
	}
	if card.Kind == deckKindVoiceRule && req.Action == deckActionReject {
		return s.dropVoiceRule(c, src, rv, card, req)
	}
	promoted := false
	if card.Proposed && card.Item.Kind == contextop.ItemConcept {
		if _, err := s.requireTermsWrite(c, src.project.ID); err != nil {
			return err
		}
		if req.Action == deckActionReject {
			return s.forgetCandidate(c, src, rv, card)
		}
		fresh, err := s.keepCandidate(c, src, rv, card)
		if errors.Is(err, errCandidateGone) {
			return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error(), Code: deckCodeNotPending})
		}
		if errors.Is(err, storage.ErrStale) {
			return s.refuseStaleCard(c, src, rv, card)
		}
		if err != nil {
			return serverErr(c, err)
		}
		card, promoted = fresh, true
	}
	if req.Action == deckActionReject && card.Item.Kind == contextop.ItemConcept {
		return s.proposeConceptRetire(c, src, rv, card)
	}

	st := &decideState{
		project: src.project,
		key:     src.key,
		member:  s.ledgerMemberOf(c),
		reader:  optypes.Actor{Kind: optypes.ActorPerson, Name: rv.name},
		byID:    map[string]contextop.Record{},
		waiting: src.asked(),
	}
	for _, r := range src.records {
		st.byID[r.ID] = r
	}
	if len(card.waiting) > 0 {
		if st.member, err = s.memberEverywhere(c, st.member); err != nil {
			return err
		}
	}
	plan, outcome, refusal := s.deckPlan(c, src, rv, st, card, req)
	if refusal != nil {
		return refusal
	}
	if len(card.waiting) == 0 && st.decidesTerm(plan) {
		if st.member, err = s.memberEverywhere(c, st.member); err != nil {
			return err
		}
	}
	recorded, err := s.recordPlan(ctx, st, plan)
	if err != nil {
		if errors.Is(err, ErrOutsideReach) {
			return c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error(), Code: contextOutsideReachCode})
		}
		if errors.Is(err, contextop.ErrRefused) {
			return c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error()})
		}
		return serverErr(c, err)
	}
	s.emitDecidedContext(c, st, card.Item.ID, recorded)
	var proposers []string
	if req.Action == deckActionReject && len(card.waiting) > 0 {
		if recorded.tookEffect() {
			s.settleAnswered(ctx, src.wsID, admission.Project{ID: src.project.ID, Key: src.key}, st.member.admissionPrincipal(src.project.ID), card.waiting)
		} else {
			outcome = deckOutcomeWaiting
			proposers = s.namesOf(ctx, othersThan(c, card.waitingBy), map[string]string{})
		}
	}
	if outcome == deckOutcomeKept && !recorded.tookEffect() {
		// Admission kept it as a suggestion, which another member decides.
		outcome = deckOutcomeSuggested
	}
	if promoted {
		outcome = deckOutcomeKept
		s.proposeAfterKeep(c, src, card.Item.ID)
	}
	if outcome == deckOutcomeKept && keepEdits(plan) && card.decides {
		s.attestEdited(c, st, card, req.Note)
	}
	if req.Action == deckActionKeep {
		s.recordSelfReview(c, src, rv, card)
	}
	return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: outcome, ProposedBy: proposers})
}

// approveCard puts in force the operations that wait for review to settle
// the card, as the reader approves what the card shows. judge offered the
// keep only to a person other than their sender, or to the workspace's sole
// reviewer, and only with the review permission.
func (s *Server) approveCard(c *echo.Context, src deckSource, rv deckReviewer, card contextDeckCard, shown *reviewShown) error {
	if err := s.approveShown(c, src, rv, card, shown); err != nil {
		if refused, ok := errors.AsType[*approvalRefused](err); ok {
			return c.JSON(refused.status, refused.body)
		}
		if errors.Is(err, errShownStale) {
			return s.refuseStaleCard(c, src, rv, card)
		}
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckOutcomeKept})
}

// recordSelfReview records, under every separation-of-duties policy, a keep
// that no peer is shown to make: by the member who directed the agent or tool
// work it keeps, by the author of the item, or of an item that no record names
// an author for. The keep is allowed, and the event keeps it visible:
// co-authorship is the pushing client's declaration, so the audit log is where a
// self-review of it is traced. Where the policy warns, a keep of the reviewer's
// own item is also recorded as an approval of their own translation is.
func (s *Server) recordSelfReview(c *echo.Context, src deckSource, rv deckReviewer, card contextDeckCard) {
	switch card.Basis {
	case contextop.BasisSoloOwner, contextop.BasisUnknownAuthor:
	case contextop.BasisSelfWarned:
		if rv.sod == platauth.SoDWarn {
			s.recordSoDViolation(c, rv.userID, "context:"+card.Item.ID, rv.sod, 1)
		}
	default:
		if !card.selfReview {
			return
		}
	}
	s.emitAudit(c, auditEvent{
		Type:         platev.EventType(eventContextSelfReview),
		ProjectID:    src.project.ID,
		ResourceType: "context_item",
		ResourceID:   string(card.Item.Kind) + ":" + card.Item.ID,
		Effect:       "allow",
		Data: map[string]string{
			"actor": rv.userID, "item_kind": string(card.Item.Kind), "item": card.Item.ID,
			"revision": card.Revision, "basis": string(card.Basis), "mode": string(rv.sod),
			"author": card.Author.Name, "author_kind": card.Author.Kind,
		},
	})
}

// selfReviewCard records the keep of the member who directed the work on the
// card where a peer decides it: an attestation on the self-review basis,
// which puts nothing in force, keeps no suggestion and covers no revision.
// The card moves to a peer, who sees who self-reviewed it. also are the other
// projects whose logs hold what the card is about: the review is recorded in
// those where the member manages terms too.
func (s *Server) selfReviewCard(c *echo.Context, src deckSource, rv deckReviewer, card contextDeckCard, req contextDeckDecideRequest, also ...admission.Project) error {
	st := &decideState{
		project: src.project,
		key:     src.key,
		member:  s.ledgerMemberOf(c),
		reader:  optypes.Actor{Kind: optypes.ActorPerson, Name: rv.name},
		byID:    map[string]contextop.Record{},
	}
	attest := contextop.Record{
		Project: src.key,
		Actor:   st.reader,
		Kind:    contextop.KindAttest,
		Note:    req.Note,
		Attest: &contextop.Attestation{
			Item: card.Item, Revision: card.Revision, Verdict: contextop.VerdictKeep, Basis: contextop.BasisSelfReview,
		},
	}
	if card.Item.Kind == contextop.ItemOp {
		attest.Target = card.Item.ID
	}
	if len(also) > 0 && st.member.Principal != nil {
		p, err := s.withLogProjects(c, *st.member.Principal)
		if err != nil {
			return err
		}
		st.member.Principal = &p
		st.also = slices.DeleteFunc(slices.Clone(also), func(there admission.Project) bool {
			return !p.At(there.ID).Has(platauth.PermManageTerms)
		})
	}
	recorded, err := s.recordPlan(c.Request().Context(), st, []contextop.Record{attest})
	if err != nil {
		if errors.Is(err, ErrOutsideReach) {
			return c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error(), Code: contextOutsideReachCode})
		}
		if errors.Is(err, contextop.ErrRefused) {
			return c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error()})
		}
		return serverErr(c, err)
	}
	s.emitDecidedContext(c, st, card.Item.ID, recorded)
	s.recordSelfReview(c, src, rv, card)
	return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckOutcomeSelfReviewed})
}

// eventContextSelfReview is the audit event of a self-review
// (recordSelfReview).
const eventContextSelfReview = "context.self_review"

// sodMode is the workspace's separation-of-duties policy: off on a server
// with no auth store, or for a workspace that stores no mode. A policy the
// store cannot read is an error, never off, so a decision the policy would
// hold back is refused rather than let through.
func (s *Server) sodMode(c *echo.Context, wsID string) (platauth.SoDMode, error) {
	if s.AuthStore == nil {
		return platauth.SoDOff, nil
	}
	mode, err := s.AuthStore.GetSoDMode(c.Request().Context(), wsID)
	if err != nil {
		return "", fmt.Errorf("read the separation-of-duties policy of workspace %s: %w", wsID, err)
	}
	if mode == "" {
		return platauth.SoDOff, nil
	}
	return mode, nil
}

// keepEdits reports whether plan keeps a suggestion with the reviewer's
// wording: a keep that carries the edited rule as its subject.
func keepEdits(plan []contextop.Record) bool {
	return slices.ContainsFunc(plan, func(r contextop.Record) bool {
		return r.Kind == contextop.KindKeep && r.Subject.Kind != ""
	})
}

// attestEdited records the reviewer's attestation of a rule they kept with
// their own wording, at the revision the keep gave it, so the rule is not
// dealt again for the wording the reviewer just chose. A keep of a
// candidate term attests the concept as it then reads in the same way
// (keepCandidate). The keep stands when this fails: the rule then waits
// for an attestation like any rule in force.
func (s *Server) attestEdited(c *echo.Context, st *decideState, card contextDeckCard, note string) {
	// An attestation is a person's: a tool or a claim never records one,
	// which admission refuses as well.
	if st.member.Tool != "" || st.member.Claim != "" {
		return
	}
	ctx := c.Request().Context()
	src, rv, err := s.deckRequest(c)
	if err != nil {
		c.Logger().Error("attest an edited rule: read the deck", "item", card.Item.ID, "error", err)
		return
	}
	cards, err := s.pendingContext(ctx, src, rv)
	if err != nil {
		c.Logger().Error("attest an edited rule: deal the deck", "item", card.Item.ID, "error", err)
		return
	}
	// The attestation rests on the card as it reads after the keep, judged
	// afresh for this reader: it must still offer keep, on a basis of its
	// own. The basis of the card the reviewer saw before the edit is never
	// carried over.
	fresh, ok := findCard(cards, card.Item)
	if !ok || !slices.Contains(fresh.Actions, deckActionKeep) || fresh.Basis == "" {
		return
	}
	attest := contextop.Record{
		Project: src.key,
		Actor:   st.reader,
		Kind:    contextop.KindAttest,
		Target:  card.Item.ID,
		Note:    note,
		Attest: &contextop.Attestation{
			Item: fresh.Item, Revision: fresh.Revision, Verdict: contextop.VerdictKeep, Basis: fresh.Basis,
		},
	}
	if _, err := s.recordPlan(ctx, st, []contextop.Record{attest}); err != nil {
		c.Logger().Error("attest an edited rule", "item", card.Item.ID, "error", err)
	}
}

// writesConcept reports whether action on card writes its concept: keeping
// or dropping a candidate, rejecting (retiring) any concept, and keeping a
// proposed target term.
func writesConcept(card contextDeckCard, action string) bool {
	if card.Kind == deckKindTermTranslation {
		return action == deckActionKeep
	}
	if card.Item.Kind != contextop.ItemConcept {
		return false
	}
	return card.Proposed || action == deckActionReject
}

// errCandidateGone is a candidate term deleted between the deal and the
// decision.
var errCandidateGone = errors.New("the candidate term is gone")

// keepCandidate makes a candidate term a term of the project: its proposed
// source-language term becomes preferred, and the term applies in this
// project only. It returns the card as the deck
// deals it after the write, whose revision the keep then attests, so the
// concept does not come back for review as changed.
//
// The keep is the person's decision on the candidate the card showed: it is
// written at the card's revision, and a candidate written since is
// storage.ErrStale, with nothing kept.
//
// A move to preferred is a governed transition (terms.IsGovernedTransition),
// which other surfaces route through a change set. Here the keep is that
// review: the scan proposed the term, and a person who manages terms and holds
// the review permission, judged against the scan as the author
// (contextDeckCard.judge), decides it.
// The attestation the keep records names the person and the basis.
func (s *Server) keepCandidate(c *echo.Context, src deckSource, rv deckReviewer, card contextDeckCard) (contextDeckCard, error) {
	if s.wsStores == nil {
		return card, errKnowledgeUnavailable
	}
	ctx := c.Request().Context()
	tb, err := s.wsStores.getTerms(ctx, src.wsSlug)
	if err != nil {
		return card, err
	}
	concept, rev, found, err := tb.GetConceptAt(ctx, card.Item.ID)
	if err != nil {
		return card, err
	}
	if !found {
		return card, errCandidateGone
	}
	if rev != card.BaseRevision {
		return card, storage.ErrStale
	}
	// A rule the corrections loop proposed, verified when the card was dealt
	// (verifyRule), forbids its term; any other candidate's terms become
	// preferred.
	avoid := ""
	if card.rule != nil {
		avoid = card.rule.rule.Term
	}
	kept := termcandidate.PromoteAvoiding(&concept, src.project.DefaultSourceLanguage, avoid)
	if kept {
		// A term kept in a project applies in that project. A candidate the
		// scan filed is limited to it already; one with no limit is limited
		// here. Widening it to the whole workspace is a separate decision
		// (HandleWidenConcept).
		if termscope.Workspace(concept) {
			termscope.Limit(&concept, src.project.ID)
		}
		concept.UpdatedAt = time.Now().UTC()
		if _, err := tb.UpdateConcept(ctx, concept, "", card.BaseRevision); err != nil {
			if errors.Is(err, sqlterms.ErrConceptNotFound) {
				return card, errCandidateGone
			}
			return card, err
		}
	}
	if kept {
		s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
			conceptEdited(knowledge.EventConceptUpdated, src.wsID, rv.userID, platev.ContextOpKeep, concept, ""),
		})
		s.recordRuleDecision(c, src, rv, card.rule, concept.ID, coreprofile.RuleDecisionPromoted)
	}
	cards, err := s.contextItems(ctx, src, rv)
	if err != nil {
		return card, err
	}
	fresh, ok := findCard(cards, card.Item)
	if !ok {
		return card, nil
	}
	fresh.Basis = card.Basis
	return fresh, nil
}

// forgetCandidate deletes a candidate term and records on the project that it
// is not a term (termcandidate.ProjectPropRejected), so no later scan files
// it again. The rejection is recorded first: a deletion that fails after it
// leaves a candidate the next decision deletes, never one the next scan
// brings back.
//
// The candidate is deleted at the revision the card was dealt at. One that
// someone wrote since is not the candidate the person dropped: the drop is
// refused with the card as it stands, and the rejection is taken back.
func (s *Server) forgetCandidate(c *echo.Context, src deckSource, rv deckReviewer, card contextDeckCard) error {
	if s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	ctx := c.Request().Context()
	tb, err := s.wsStores.getTerms(ctx, src.wsSlug)
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	concept, ok, err := tb.GetConcept(ctx, card.Item.ID)
	if err != nil {
		return serverErr(c, err)
	}
	term := ""
	switch {
	case card.rule != nil:
		// A verified rule's rejection records its term to avoid.
		term = card.rule.rule.Term
	case ok:
		term = termcandidate.SourceText(concept, src.project.DefaultSourceLanguage)
	}
	if term == "" && len(card.Terms) > 0 {
		term = card.Terms[0].Text
	}
	added := false
	_, _, err = s.ContentStore.EditProject(ctx, src.project.ID, func(p *platstore.Project) (bool, error) {
		added = termcandidate.AddRejected(p.Properties, term)
		return added, nil
	})
	if err != nil {
		return serverErr(c, err)
	}
	if ok {
		err := tb.DeleteConceptAt(ctx, concept.ID, card.BaseRevision)
		if _, stale := errors.AsType[*sqlterms.StaleConceptError](err); stale {
			return s.refuseStaleDrop(c, src, rv, card, term, added)
		}
		if err != nil && !errors.Is(err, sqlterms.ErrConceptNotFound) {
			return serverErr(c, err)
		}
		s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
			conceptEdited(knowledge.EventConceptDeleted, src.wsID, rv.userID, platev.ContextOpDrop, concept, ""),
		})
		s.recordRuleDecision(c, src, rv, card.rule, concept.ID, coreprofile.RuleDecisionRejected)
	}
	return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckOutcomeDropped})
}

// recordRuleDecision records a person's decision on a word rule that a voice
// profile's corrections proposed (termcandidate.FileRule) with the profile,
// so the correction loop proposes the term no more and the profile's
// candidate list shows who decided it. Only a rule verifyRule believed
// (proposed) records anything. The terms store already holds the decision,
// so a failure here is logged.
func (s *Server) recordRuleDecision(c *echo.Context, src deckSource, rv deckReviewer, proposed *proposedRule, conceptID string, status coreprofile.RuleDecisionStatus) {
	if proposed == nil || s.VoiceStore == nil {
		return
	}
	rule, profileID := proposed.rule, proposed.profileID
	ctx := c.Request().Context()
	d := &coreprofile.RuleDecision{
		ProfileID:       profileID,
		Term:            rule.Term,
		Replacement:     rule.Replacement,
		Dimension:       rule.Dimension,
		Status:          status,
		CorrectionCount: rule.CorrectionCount,
		DecidedBy:       rv.userID,
		DecidedAt:       time.Now().UTC(),
	}
	event, op := EventVoiceRuleRejected, platev.ContextOpDrop
	if status == coreprofile.RuleDecisionPromoted {
		d.ConceptID = conceptID
		event, op = EventVoiceRulePromoted, platev.ContextOpKeep
	}
	if err := s.voiceIn(src.wsID).RecordRuleDecision(ctx, d); err != nil {
		slog.WarnContext(ctx, "context deck: record the decision on a proposed rule", "profile_id", profileID, "term", rule.Term, "error", err)
		return
	}
	s.publishVoiceRuleEvent(c, event, op, src.wsID, rv.userID, profileID, rule.Term, rule.Replacement)
}

// refuseStaleDrop answers a drop whose candidate was written after the card
// was dealt: the rejection this drop recorded is taken back, and the
// response carries the card as it stands, as a decision on a stale card does.
func (s *Server) refuseStaleDrop(c *echo.Context, src deckSource, rv deckReviewer, card contextDeckCard, term string, added bool) error {
	ctx := c.Request().Context()
	if added {
		if _, _, err := s.ContentStore.EditProject(ctx, src.project.ID, func(p *platstore.Project) (bool, error) {
			return termcandidate.RemoveRejected(p.Properties, term), nil
		}); err != nil {
			return serverErr(c, err)
		}
	}
	return s.refuseStaleCard(c, src, rv, card)
}

// refuseStaleCard answers a decision whose item was written after the card
// was dealt with 409 stale and the card as it stands.
func (s *Server) refuseStaleCard(c *echo.Context, src deckSource, rv deckReviewer, card contextDeckCard) error {
	ctx := c.Request().Context()
	rv.terms.settledAgain()
	cards, err := s.pendingContext(ctx, src, rv)
	if err != nil {
		return serverErr(c, err)
	}
	if fresh, ok := findCard(cards, card.Item); ok {
		card = fresh
	}
	return c.JSON(http.StatusConflict, map[string]any{
		"error": "the item changed since the card was dealt", "code": deckCodeStale, "card": card,
	})
}

// deckPlan is the ledger records a keep or a reject of card writes. An error
// is errAnswered when the response was written, and otherwise the failure to
// write it.
func (s *Server) deckPlan(c *echo.Context, src deckSource, rv deckReviewer, st *decideState, card contextDeckCard, req contextDeckDecideRequest) ([]contextop.Record, string, error) {
	if req.Action == deckActionKeep {
		attest := contextop.Record{
			Project: src.key,
			Actor:   st.reader,
			Kind:    contextop.KindAttest,
			Note:    req.Note,
			Attest: &contextop.Attestation{
				Item: card.Item, Revision: card.Revision, Verdict: contextop.VerdictKeep, Basis: card.Basis,
			},
		}
		if card.Item.Kind != contextop.ItemOp {
			return []contextop.Record{attest}, deckOutcomeAttested, nil
		}
		attest.Target = card.Item.ID
		if card.Status == string(optypes.StatusSuggested) {
			target := st.byID[card.Item.ID]
			keep := st.record(contextop.KindKeep, target)
			keep.Scope = target.Scope
			others := st.waiting.Others(target.ID)
			again := st.settleOthers(target, others)
			// The reviewer's wording is kept as an edit of the rule, as a keep
			// in Decide records a name's form (keepPlan). The edit gives the
			// rule a new revision, which attestEdited attests once the keep
			// is recorded.
			kept, restated := rulesview.AsKept(target, st.recordsOf(others), st.language())
			if restated {
				keep.Subject, target.Subject = kept.Subject, kept.Subject
			}
			edited, changed := rulesview.EditSubject(target.Subject, req.Text, nil)
			if changed {
				keep.Subject = edited
			}
			// The other forms of its words are kapi's offer and none of the
			// reviewer's wording: the policy below does not apply to them.
			formed, withForms := rulesview.WithForms(edited, st.language(), req.answer())
			if withForms {
				keep.Subject = formed
			}
			if changed {
				// The wording is the reviewer's own, so the workspace's
				// separation-of-duties policy decides who may keep it. Under
				// block another person does: the keep is judged as from a
				// reader without the permission that governs the rule, which
				// admission keeps as a suggestion for a second person.
				mode, err := s.sodMode(c, src.wsID)
				if err != nil {
					return nil, "", answered(serverErr(c, err))
				}
				switch {
				case mode == platauth.SoDBlock && !card.alone():
					st.member = st.member.without(governingPermission(target.Subject.Kind))
					return append([]contextop.Record{keep}, again...), deckOutcomeSuggested, nil
				case mode == platauth.SoDWarn:
					s.recordSoDViolation(c, rv.userID, "context:"+card.Item.ID, mode, 1)
				}
			}
			if changed || withForms || restated || !card.decides || st.member.Tool != "" || st.member.Claim != "" {
				// A reader who may not decide the card, a tool among them,
				// keeps it as a suggestion (admission); an attestation is a
				// person's who decides, so none is recorded.
				return append([]contextop.Record{keep}, again...), deckOutcomeKept, nil
			}
			return append([]contextop.Record{keep, attest}, again...), deckOutcomeKept, nil
		}
		return []contextop.Record{attest}, deckOutcomeAttested, nil
	}

	// A suggestion is set aside as Decide sets it aside. A rule in force is
	// retired under the workspace's change-set policy: under block a second
	// person has to approve it, which the ledger cannot stage yet.
	if card.Status == string(optypes.StatusEstablished) {
		if err := s.holdRetire(c, src, rv, card); err != nil {
			return nil, "", err
		}
	}
	drop := st.record(contextop.KindDrop, st.byID[card.Item.ID])
	drop.Note = req.Note
	return append([]contextop.Record{drop}, st.settleOthers(st.byID[card.Item.ID], st.waiting.Others(card.Item.ID))...), deckOutcomeDropped, nil
}

// holdRetire applies the workspace's separation-of-duties policy to a reviewer
// who takes a rule in force out on their own. Under block a second person has to
// approve it, unless there is none, so the request is answered with 409 and the
// error is errAnswered. Under warn the audit log records it.
func (s *Server) holdRetire(c *echo.Context, src deckSource, rv deckReviewer, card contextDeckCard) error {
	mode, err := s.sodMode(c, src.wsID)
	if err != nil {
		return answered(serverErr(c, err))
	}
	switch {
	case mode == platauth.SoDBlock && !card.alone():
		return answered(c.JSON(http.StatusConflict, ErrorResponse{
			Error: "retiring a rule in force needs a second person's approval under this workspace's policy",
			Code:  deckCodeRetireHeld,
		}))
	case mode == platauth.SoDWarn:
		s.recordSoDViolation(c, rv.userID, "context:"+card.Item.ID, mode, 1)
	}
	return nil
}

// proposeConceptRetire proposes a change set that deprecates every term of
// the card's concept still in use, or deletes a concept whose terms are all
// deprecated or forbidden already, and submits it for review. An owner who
// decides it alone retires it at once (mergeAlone). One open proposal is kept
// per concept, so rejecting the card twice proposes once.
func (s *Server) proposeConceptRetire(c *echo.Context, src deckSource, rv deckReviewer, card contextDeckCard) error {
	if s.KnowledgeStore == nil || s.wsStores == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	ctx := c.Request().Context()
	tb, err := s.wsStores.getTerms(ctx, src.wsSlug)
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	concept, ok, err := tb.GetConcept(ctx, card.Item.ID)
	if err != nil {
		return serverErr(c, err)
	}
	if !ok {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "the concept is gone", Code: deckCodeNotPending})
	}
	label := concept.ID
	if len(card.Terms) > 0 {
		label = card.Terms[0].Text
	}
	cs := &knowledge.ChangeSet{
		WorkspaceID: src.wsID,
		Name:        "Retire " + label,
		Status:      knowledge.ChangeSetDraft,
		CreatedBy:   rv.userID,
	}
	cs.ProposeRetirement(concept.ID)
	type retireOp struct {
		op   knowledge.OpType
		body any
	}
	var payloads []retireOp
	for _, t := range concept.Terms {
		if t.Status == model.TermDeprecated || t.Status == model.TermForbidden {
			continue
		}
		payloads = append(payloads, retireOp{knowledge.OpTermStatus, knowledge.TermStatusPayload{
			ConceptID: concept.ID, Locale: t.Locale, Text: t.Text, From: t.Status, To: model.TermDeprecated,
		}})
	}
	if len(payloads) == 0 {
		payloads = append(payloads, retireOp{knowledge.OpConceptDelete, knowledge.ConceptDeletePayload{ConceptID: concept.ID, Revision: card.BaseRevision}})
	}
	if err := s.KnowledgeStore.CreateChangeSet(ctx, cs); err != nil {
		return serverErr(c, err)
	}
	ops := make([]*knowledge.ChangeSetOp, 0, len(payloads))
	for _, p := range payloads {
		body, err := json.Marshal(p.body)
		if err != nil {
			return serverErr(c, err)
		}
		op := &knowledge.ChangeSetOp{WorkspaceID: src.wsID, ChangesetID: cs.ID, Op: p.op, Payload: body, CreatedBy: rv.userID}
		if err := knowledge.ValidateOp(*op); err != nil {
			return serverErr(c, err)
		}
		if err := s.KnowledgeStore.AppendOp(ctx, op); err != nil {
			return serverErr(c, err)
		}
		ops = append(ops, op)
	}
	engine := knowledge.NewEngine(nil, tb, s.KnowledgeStore)
	res, err := engine.SubmitChangeSet(ctx, cs, ops)
	if errors.Is(err, knowledge.ErrSubmitRefused) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
	}
	if err != nil {
		return serverErr(c, err)
	}
	var events []knowledge.MergeEvent
	if !res.Unchanged {
		events = append(events, changesetEvent(knowledge.EventChangeSetCreated, src.wsID, cs.ID, rv.userID))
	}
	events = append(events, res.RetirementEvents(rv.userID, "")...)
	if !res.Unchanged {
		events = append(events, changesetEvent(knowledge.EventChangeSetSubmitted, src.wsID, cs.ID, rv.userID))
	}
	s.publishKnowledgeEvents(c, events)
	for _, prior := range res.Superseded {
		s.closeChangeSetReviewTasks(ctx, src.wsID, prior, rv.userID)
	}
	if !res.Unchanged {
		if settled, err := s.mergeAlone(c, src.wsID, cs, ops); err != nil {
			return err
		} else if settled {
			return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckOutcomeDropped, ChangesetID: res.ID})
		}
		governed, _ := knowledge.ChangeSetIsGoverned(changeSetOpValues(ops))
		s.summonChangeSetReviewers(c, cs, len(ops), governed)
	}
	return c.JSON(http.StatusOK, contextDeckDecideResponse{Outcome: deckOutcomeProposed, ChangesetID: res.ID})
}

// contextInboxEntry is one project with context waiting for the caller's
// review.
type contextInboxEntry struct {
	Workspace     string         `json:"workspace"`
	WorkspaceName string         `json:"workspace_name"`
	Project       string         `json:"project"`
	ProjectName   string         `json:"project_name"`
	Waiting       int            `json:"waiting"`
	ByKind        map[string]int `json:"by_kind"`
}

// contextInbox counts the pending context of the project that a member may
// keep, and reports false when there is none. The deck deals the same cards to
// them, so caller says who asks as requestReviewer does.
func (s *Server) contextInbox(ctx context.Context, ws *platauth.Workspace, p *platstore.Project, caller planCaller) (contextInboxEntry, bool, error) {
	userID, perms := caller.userID, caller.perms
	if perms&(platauth.PermManageTerms|platauth.PermManageVoice) == 0 {
		return contextInboxEntry{}, false, nil
	}
	src, err := s.contextDeckSource(ctx, ws.ID, ws.Slug, p, userID)
	if err != nil || src.key == "" {
		return contextInboxEntry{}, false, err
	}
	_, byTool := platev.ToolFromContext(ctx)
	rv := deckReviewer{
		userID: userID, name: s.ledgerName(ctx, userID), perms: perms, reach: caller.reach,
		alone: s.aloneIn(ctx, ws.ID, userID), sod: s.reviewerSoD(ctx, ws.ID),
		person: !byTool, signedIn: caller.signedIn, terms: caller.terms,
	}
	cards, err := s.pendingContext(ctx, src, rv)
	if err != nil {
		return contextInboxEntry{}, false, err
	}
	cards = slices.DeleteFunc(cards, func(c contextDeckCard) bool { return !c.decides || !slices.Contains(c.Actions, deckActionKeep) })
	if cards, err = s.withoutHeld(ctx, p.ID, userID, cards); err != nil {
		return contextInboxEntry{}, false, err
	}
	if len(cards) == 0 {
		return contextInboxEntry{}, false, nil
	}
	counts := countDeck(cards)
	return contextInboxEntry{
		Workspace: ws.Slug, WorkspaceName: ws.Name, Project: p.ID, ProjectName: p.Name,
		Waiting: counts.Total, ByKind: counts.ByKind,
	}, true, nil
}
