package server

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A workspace's terms are what its projects' logs fold to through the review
// gate (termslog). A terms write the gate refuses (a member who may not manage
// terms, a tool, an agent) stands as a suggestion in the project's log. These
// routes list a project's suggestions and let a member who manages terms keep
// one, which records its change again under them, or drop it. Both are
// operations in the log; the rows follow.

// registerTermsSuggestionRoutes adds the suggestion routes under the project
// group /:ws.
func (s *Server) registerTermsSuggestionRoutes(g *echo.Group) {
	g.GET("/:id/terms/suggestions", s.HandleListTermsSuggestions)
	g.POST("/:id/terms/suggestions/:op/keep", s.HandleKeepTermsSuggestion)
	g.POST("/:id/terms/suggestions/:op/drop", s.HandleDropTermsSuggestion)
}

// TermsSuggestion is one terms write awaiting review.
type TermsSuggestion struct {
	ID string `json:"id"`
	// By is the member who made it, and Tool the tool when one acted for
	// them.
	By     string                `json:"by"`
	Tool   string                `json:"tool,omitempty"`
	At     time.Time             `json:"at"`
	Change projector.TermsChange `json:"change"`
	// Approval is what the suggestion changes of the rules in force, when
	// it waits for review.
	Approval *contextReview `json:"approval,omitempty"`
}

// TermsSuggestionsResponse lists a project's suggestions, oldest first.
type TermsSuggestionsResponse struct {
	Suggestions []TermsSuggestion `json:"suggestions"`
}

// projectWorkspaceSlug is the key a project's workspace keys its terms by.
func (s *Server) projectWorkspaceSlug(ctx context.Context, projectID string) (string, error) {
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return "", noSuchProject(err)
	}
	if proj == nil || proj.WorkspaceID == "" {
		return "", errors.New("the project is in no workspace")
	}
	return s.workspaceSlug(ctx, "", proj.WorkspaceID), nil
}

// materializeProjectTerms brings the terms of a project's workspace to what
// the logs fold to, after something was recorded straight in a log. A
// deployment whose terms are not recorded does nothing.
func (s *Server) materializeProjectTerms(ctx context.Context, projectID string) error {
	slug, err := s.projectWorkspaceSlug(ctx, projectID)
	if err != nil || slug == "" {
		return err
	}
	tb, rec, ok, err := s.workspaceTermsLog(ctx, slug)
	if err != nil || !ok {
		return err
	}
	if err := rec.MaterializeStore(ctx, tb); err != nil {
		return err
	}
	s.touchTermsGraph(rec.WorkspaceID)
	return nil
}

// withTerms returns the transaction for an answer that puts a term rule of a
// project in force or takes one out: admission writes the terms the answer
// changes to the logs (admission.AdmitAnswer), and the workspace's terms are
// brought to them before it commits. So a rule never stands as established
// while the checks and the drafts of the server do not know it. It is nil on a
// deployment whose terms are not recorded.
func (s *Server) withTerms(ctx context.Context, projectID string) (contextTx, error) {
	if _, ok := postgresContentStore(s.ContentStore); !ok {
		return nil, nil
	}
	slug, err := s.projectWorkspaceSlug(ctx, projectID)
	if err != nil {
		return nil, err
	}
	tb, rec, ok, err := s.workspaceTermsLog(ctx, slug)
	if err != nil || !ok {
		return nil, err
	}
	return func(ctx context.Context, fn func(ctx context.Context, tx platstore.ContextTx) error) error {
		var err error
		if rec.Pool != nil {
			// The logs are in a database of their own.
			txs, ok := platstore.ContextTxs(s.ContentStore)
			if !ok {
				return errNoContextTx
			}
			if err = txs.InContextTx(ctx, fn); err == nil {
				err = rec.MaterializeStore(ctx, tb)
			}
		} else {
			err = tb.Locked(ctx, func(bound *sqlterms.PostgresStore) error {
				if err := fn(ctx, bstore.ContextTxOn(bound.Runner())); err != nil {
					return err
				}
				return rec.Materialize(ctx, bound.Runner(), bound)
			})
		}
		if err == nil {
			s.touchTermsGraph(rec.WorkspaceID)
		}
		return err
	}, nil
}

// HandleListTermsSuggestions answers GET /:ws/:id/terms/suggestions.
func (s *Server) HandleListTermsSuggestions(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	ctx := c.Request().Context()
	ops, log, err := s.projectSuggestions(ctx, c.Param("id"))
	if err != nil {
		return projectErr(c, err)
	}
	out := TermsSuggestionsResponse{Suggestions: []TermsSuggestion{}}
	for _, sg := range ops {
		change, err := projector.TermsChangeOf(ctx, log.reader, sg)
		if err != nil {
			return serverErr(c, err)
		}
		by := log.by[sg.ID]
		out.Suggestions = append(out.Suggestions, TermsSuggestion{ID: sg.ID, By: by.UserID, Tool: by.Tool, At: sg.At, Change: change})
	}
	if err := s.listApprovals(ctx, c.Param("id"), out.Suggestions); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, out)
}

// listApprovals shows, on each suggestion that waits for review, what it
// changes of the rules in force.
func (s *Server) listApprovals(ctx context.Context, projectID string, list []TermsSuggestion) error {
	key, _, waiting, err := s.projectWaiting(ctx, projectID)
	if err != nil || len(waiting) == 0 {
		return err
	}
	var at []int
	var groups [][]string
	for i, sg := range list {
		if _, ok := waiting[sg.ID]; ok {
			at = append(at, i)
			groups = append(groups, []string{sg.ID})
		}
	}
	if len(groups) == 0 {
		return nil
	}
	approvals, err := s.waitingApprovals(ctx, projectID, key, groups)
	if admission.IsNotWaiting(err) {
		return nil
	}
	if err != nil {
		return err
	}
	names := map[string]string{}
	for g, i := range at {
		list[i].Approval = approvals[g]
		list[i].Approval.ProposedBy = s.namesOf(ctx, []string{waiting[list[i].ID]}, names)
	}
	return nil
}

// projectWaiting reads a project's log: its key, its entries, and the
// operations that wait for review, each with the member who sent it.
func (s *Server) projectWaiting(ctx context.Context, projectID string) (workspace.ProjectKey, []admission.Entry, map[string]string, error) {
	cos, ok := s.contextObjects()
	if !ok {
		return "", nil, nil, nil
	}
	raw, err := cos.ContextKey(ctx, projectID)
	if err != nil {
		return "", nil, nil, err
	}
	key := workspace.ProjectKey(raw)
	if key == "" {
		return "", nil, nil, nil
	}
	entries, err := admission.ReadProjectLog(ctx, cos, projectID, key)
	if err != nil {
		return "", nil, nil, err
	}
	return key, entries, admission.WaitingIn(entries), nil
}

// projectLogView is a project's suggestions as the review gate read them:
// where their steps are read from, and who made each.
type projectLogView struct {
	reader projector.LogReader
	by     map[string]platstore.Pusher
}

// projectSuggestions folds a project's workspace terms and returns the
// project's suggestions and its log.
func (s *Server) projectSuggestions(ctx context.Context, projectID string) ([]workspace.Op, *projectLogView, error) {
	slug, err := s.projectWorkspaceSlug(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	tb, rec, ok, err := s.workspaceTermsLog(ctx, slug)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, &projectLogView{}, nil
	}
	folded, err := rec.Fold(ctx, tb.Runner())
	if err != nil {
		return nil, nil, err
	}
	objects, ok := s.contextObjects()
	if !ok {
		return nil, nil, errors.New("context objects not configured")
	}
	// A suggestion's steps are read from its own operation, or from the blob
	// it names, which the project holds.
	reader := termslog.GatedReader(objects, projectID, nil)
	var ops []workspace.Op
	for _, sg := range folded.Suggestions[projectID] {
		if sg.Payload == nil {
			continue
		}
		ops = append(ops, sg)
	}
	return ops, &projectLogView{reader: reader, by: folded.SuggestedBy}, nil
}

// HandleKeepTermsSuggestion answers POST /:ws/:id/terms/suggestions/:op/keep.
func (s *Server) HandleKeepTermsSuggestion(c *echo.Context) error {
	return s.resolveTermsSuggestion(c, projector.OriginKeep)
}

// HandleDropTermsSuggestion answers POST /:ws/:id/terms/suggestions/:op/drop.
func (s *Server) HandleDropTermsSuggestion(c *echo.Context) error {
	return s.resolveTermsSuggestion(c, projector.OriginDrop)
}

// resolveTermsSuggestion records a keep or a drop of one suggestion under the
// member, as the context deck does (answerSuggestedTerm). A suggestion that a
// change waits to settle is no card of the deck, and is resolved with that
// change (resolveWaitingSuggestion).
func (s *Server) resolveTermsSuggestion(c *echo.Context, by string) error {
	// A keep or a drop by a member who may not decide it stands as a
	// suggestion (admission); only a viewer is refused here.
	if _, err := s.requireContextWrite(c, c.Param("id"), platauth.PermManageTerms); err != nil {
		return err
	}
	src, rv, err := s.deckRequest(c)
	if err != nil {
		return projectErr(c, err)
	}
	if waiting, _ := src.waitingFor(c.Param("op")); len(waiting) > 0 {
		return s.resolveWaitingSuggestion(c, by)
	}
	req := contextDeckDecideRequest{Item: contextop.ItemRef{Kind: contextop.ItemOp, ID: c.Param("op")}, Action: deckActionReject}
	if by == projector.OriginKeep {
		req.Action = deckActionKeep
	}
	outcome, op, err := s.answerSuggestedTerm(c, src, rv, req, nil, true)
	if err != nil {
		return err
	}
	if outcome == deckOutcomeWaiting {
		return c.JSON(http.StatusAccepted, suggestedAnswer{Status: string(optypes.StatusSuggested), Op: op})
	}
	return c.NoContent(http.StatusNoContent)
}

// resolveWaitingSuggestion keeps or drops a suggestion that a change waits to
// settle, as the review of that change allows.
func (s *Server) resolveWaitingSuggestion(c *echo.Context, by string) error {
	ctx := c.Request().Context()
	projectID := c.Param("id")
	ops, view, err := s.projectSuggestions(ctx, projectID)
	if err != nil {
		return projectErr(c, err)
	}
	var target *workspace.Op
	for i := range ops {
		if ops[i].ID == c.Param("op") {
			target = &ops[i]
		}
	}
	if target == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "no such suggestion awaiting review"})
	}
	var card *suggestionCard
	if by == projector.OriginKeep {
		if card, err = s.judgeSuggestionKeep(c, projectID, *target, view, view.by[target.ID]); err != nil {
			return serverErr(c, err)
		}
		switch {
		case len(card.card.waiting) == 0 && !slices.Contains(card.card.Actions, deckActionKeep):
			return c.JSON(http.StatusForbidden, ErrorResponse{Error: "this suggestion may not be kept by its reader", Code: cmp.Or(card.card.KeepRefused, deckCodeNotOffered)})
		case len(card.card.waiting) > 0:
			// A keep of a change that waits for review is its approval, never
			// a write of its own.
			return s.approveSuggestion(c, card)
		case card.card.Basis == contextop.BasisSelfReview && card.rv.person && card.rv.perms.Has(platauth.PermManageTerms):
			// The member who issued the tool reviews its work first, and a
			// peer decides it, wherever the member's own rights reach. One who
			// manages no terms has no review to record: their keep stands as
			// a suggestion.
			return s.selfReviewCard(c, card.src, card.rv, card.card, contextDeckDecideRequest{Item: card.card.Item, Revision: card.card.Revision, Action: deckActionKeep}, card.also...)
		}
	}
	// A suggestion that a change waits to settle is dropped whatever it would
	// change now.
	judged, op, err := s.recordSuggestionAnswer(c, admission.Project{ID: projectID, Key: target.Project}, *target, by, nil)
	if err != nil {
		return suggestionAnswerErr(c, err)
	}
	// What waits for review to settle the suggestion: a drop settles it too.
	var src deckSource
	if by == projector.OriginDrop {
		if err := s.readWaiting(ctx, projectID, &src); err != nil {
			return serverErr(c, err)
		}
	}
	waiting, senders := src.waitingFor(target.ID)
	if len(judged.IDs(contextop.Suggested)) > 0 {
		return c.JSON(http.StatusAccepted, suggestedAnswer{
			Status: string(optypes.StatusSuggested), Op: op, ProposedBy: s.namesOf(ctx, othersThan(c, senders), map[string]string{}),
		})
	}
	if err := s.materializeProjectTerms(ctx, projectID); err != nil {
		return serverErr(c, err)
	}
	wsID, _ := c.Get("workspace_id").(string)
	if len(waiting) > 0 {
		member, err := s.memberEverywhere(c, s.ledgerMemberOf(c))
		if err != nil {
			return err
		}
		s.settleAnswered(ctx, wsID, admission.Project{ID: projectID, Key: src.key}, member.admissionPrincipal(projectID), waiting)
	}
	if card != nil {
		s.recordSelfReview(c, card.src, card.rv, card.card)
	}
	return c.NoContent(http.StatusNoContent)
}

// suggestedAnswer is the body of a keep or a drop that stands as a
// suggestion itself. ProposedBy names the members whose change to the same
// terms still waits for review.
type suggestedAnswer struct {
	Status     string   `json:"status"`
	Op         string   `json:"op"`
	ProposedBy []string `json:"proposed_by,omitempty"`
}

// suggestionCard is a terms suggestion as the deck judges a keep of it.
type suggestionCard struct {
	src  deckSource
	rv   deckReviewer
	card contextDeckCard
	// also are the other projects whose logs hold the suggestion.
	also []admission.Project
}

// judgeSuggestionKeep judges a keep of the suggestion op by the request's
// member with the deck's rules (contextDeckCard.judge, termDecider.answers). A
// change that waits for review is approved by a member other than its sender
// who holds the review permission, or by the workspace's sole reviewer. A
// tool's suggestion is kept by the member who issued its token as their
// self-review.
func (s *Server) judgeSuggestionKeep(c *echo.Context, projectID string, op workspace.Op, view *projectLogView, pusher platstore.Pusher) (*suggestionCard, error) {
	ctx := c.Request().Context()
	change, err := projector.TermsChangeOf(ctx, view.reader, op)
	if err != nil {
		return nil, err
	}
	wsID, _ := c.Get("workspace_id").(string)
	project, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	src := deckSource{wsID: wsID, wsSlug: c.Param("ws"), project: project}
	if err := s.readWaiting(ctx, projectID, &src); err != nil {
		return nil, err
	}
	rv := s.requestReviewer(c, wsID)
	// A self-review attests the concept the suggestion writes, at the
	// suggestion's own operation.
	item := contextop.ItemRef{Kind: contextop.ItemOp, ID: op.ID}
	if len(change.PutConcepts) > 0 {
		item = contextop.ItemRef{Kind: contextop.ItemConcept, ID: change.PutConcepts[0].ID}
	}
	card := contextDeckCard{
		Kind: deckKindConcept, Status: string(optypes.StatusSuggested),
		Item: item, Revision: op.ID,
		Author: s.memberAuthor(ctx, pusher.UserID, map[string]string{}),
	}
	if pusher.Tool != "" {
		card.Author = contextDeckAuthor{
			Kind: string(optypes.ActorTool), Name: pusher.Tool, AgentAuthored: true,
			OnBehalfOf: card.Author.Name, directedBy: directors(pusher.UserID),
		}
	}
	reaches := rv.reach.Unconstrained()
	var also []admission.Project
	if sender, ok := src.waiting[op.ID]; ok {
		card.waiting = []string{op.ID}
		if sender != "" {
			card.waitingBy = []string{sender}
		}
		may, err := s.mayApprove(ctx, nil, projectID, src.key, rv.terms, card.waiting)
		if err != nil {
			return nil, err
		}
		reaches = may[0].May
		rv.alone, rv.solo = nil, s.approvesAlone(ctx, src, rv, [][]string{card.waiting}, [][]string{card.waitingBy})[0]
	} else if src.key != "" {
		// A suggestion whose keep changes a governed rule is decided as a
		// governed change-set is: with the review permission too.
		sg := suggestedTerm{op: op, change: change}
		if err := s.readSuggested(ctx, projectID, src.key, &sg); err != nil {
			return nil, err
		}
		card.governs = len(sg.effect.Rules) > 0
		card.secondPerson = card.governs
		may, err := rv.terms.answers(projectID, sg)
		if err != nil {
			return nil, err
		}
		reaches = may.keeps
		card.decidedBy = decidedIn(projectID, func(other *termDecider, _ principal.Principal) (bool, error) {
			may, err := other.answers(projectID, sg)
			return may.keeps, err
		})
		also = sg.heldBy[1:]
	}
	card.judge(rv, platauth.PermManageTerms, reaches, src.key != "", true)
	return &suggestionCard{src: src, rv: rv, card: card, also: also}, nil
}

// readSuggested reads what keeping the suggestion sg of a project would change
// and where it lands.
func (s *Server) readSuggested(ctx context.Context, projectID string, key workspace.ProjectKey, sg *suggestedTerm) error {
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return errNoContextTx
	}
	return txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		logs, err := admission.ReadWorkspace(ctx, tx, admission.Project{ID: projectID, Key: key})
		if err != nil {
			return err
		}
		effect, err := logs.EffectOf(ctx, projectID, sg.op.ID)
		if err != nil {
			return err
		}
		sg.effect = &effect
		for _, held := range logs.Copies(projectID, sg.op.ID) {
			sg.heldBy = append(sg.heldBy, held.Project)
		}
		sg.lands, sg.points, err = logs.Lands(ctx, projectID, sg.change)
		return err
	})
}

// approveSuggestion puts in force a suggestion that waits for review, as
// the request says the reviewer was shown it (approveShown).
func (s *Server) approveSuggestion(c *echo.Context, sc *suggestionCard) error {
	var req struct {
		Approval *reviewShown `json:"approval"`
	}
	if c.Request().ContentLength != 0 {
		if err := c.Bind(&req); err != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		}
	}
	if err := s.approveShown(c, sc.src, sc.rv, sc.card, req.Approval); err != nil {
		if refused, ok := errors.AsType[*approvalRefused](err); ok {
			return c.JSON(refused.status, refused.body)
		}
		if errors.Is(err, errShownStale) {
			return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error(), Code: deckCodeStale})
		}
		return serverErr(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// HandleRebuildTerms answers POST /:ws/concepts/rebuild: it brings the
// workspace's terms rows to what the admitted operations of its projects'
// logs fold to, and drops every row they give no account of.
func (s *Server) HandleRebuildTerms(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	ctx := c.Request().Context()
	tb, rec, ok, err := s.workspaceTermsLog(ctx, c.Param("ws"))
	if err != nil {
		return serverErr(c, err)
	}
	if !ok {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "the workspace's terms are not recorded in the projects' logs"})
	}
	if err := rec.MaterializeStore(ctx, tb); err != nil {
		return serverErr(c, err)
	}
	// The rows the rebuild wrote are the vocabulary the context graph's term
	// uses are computed from, and the rebuild publishes no concept event.
	s.touchTermsGraph(rec.WorkspaceID)
	return c.NoContent(http.StatusNoContent)
}
