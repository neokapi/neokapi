package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termspush"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
)

// proposeHeldTerms puts the governed terms changes a context push left
// waiting in review, as the push worker does for a content push. The push is
// stored by then: when this fails the request fails, and the client sends the
// same operations again, which wait again and are proposed. It returns nil
// when nothing waits.
func (s *Server) proposeHeldTerms(ctx context.Context, wsSlug, projectID string, p principal.Principal, held admission.Held) (*venue.PushTermsOutcome, error) {
	if len(held.Ops) == 0 {
		return nil, nil
	}
	if s.KnowledgeStore == nil || s.wsStores == nil {
		return nil, errKnowledgeUnavailable
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, noSuchProject(err)
	}
	tb, err := s.wsStores.getTerms(ctx, wsSlug)
	if err != nil {
		return nil, err
	}
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return nil, errNoContextTx
	}
	var out map[string]bool
	if err := txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		out, err = admission.NotInForce(ctx, tx, projectID)
		return err
	}); err != nil {
		return nil, err
	}
	res := &termspush.Result{Outcome: &venue.PushTermsOutcome{}}
	params := termspush.Params{
		WorkspaceID: proj.WorkspaceID, ProjectID: projectID, Actor: p.UserID, Held: held,
		Waits: func(id string) bool { return out[id] },
	}
	if err := termspush.Propose(ctx, termspush.Stores{Terms: tb, Knowledge: s.KnowledgeStore}, params, nil, res); err != nil {
		return nil, fmt.Errorf("propose the terms that wait for a review: %w", err)
	}
	if s.EventBus != nil {
		// Under the push worker's source, so handlePushedChangeSet summons the
		// reviewers and closes the tasks of a replaced change-set.
		now := time.Now().UTC()
		for _, ev := range res.Events {
			s.EventBus.Publish(knowledge.PlatformEvent(ev, pushWorkerSource, wsSlug, p.UserID, res.Digest, now))
		}
	}
	return res.Outcome, nil
}

// establishMerged records, for a change-set that merged, which decisions of a
// project's log it carried out (admission.Establish). It is safe to repeat, so
// an event whose handling fails is delivered again.
func (s *Server) establishMerged(ctx context.Context, ev platev.Event) error {
	if s.KnowledgeStore == nil || s.ContentStore == nil {
		return nil
	}
	cs, err := s.KnowledgeStore.GetChangeSet(ctx, ev.WorkspaceID, ev.Data["changeset_id"])
	if err != nil {
		return fmt.Errorf("read the merged change-set: %w", err)
	}
	if cs == nil || cs.Held == nil || cs.Status != knowledge.ChangeSetMerged {
		return nil
	}
	objects, ok := s.contextObjects()
	txs, hasTx := platstore.ContextTxs(s.ContentStore)
	if !ok || !hasTx {
		return nil
	}
	key, err := objects.ContextKey(ctx, cs.Held.ProjectID)
	if err != nil || key == "" {
		return err
	}
	if err := txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		return admission.Establish(ctx, tx, admission.Project{ID: cs.Held.ProjectID, Key: workspace.ProjectKey(key)}, cs.Held.Ops, cs.MergedBy)
	}); err != nil {
		slog.ErrorContext(ctx, "a merged change-set's decisions were not recorded in the project's log",
			"workspace_id", ev.WorkspaceID, "change_set_id", cs.ID, "project_id", cs.Held.ProjectID, "error", err)
		return err
	}
	return s.materializeProjectTerms(ctx, cs.Held.ProjectID)
}

// suggestionsInReview names the change-set that decides each waiting
// operation of a project's log.
func (s *Server) suggestionsInReview(ctx context.Context, projectID string) (map[string]*knowledge.ChangeSet, error) {
	if s.KnowledgeStore == nil {
		return nil, nil
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, noSuchProject(err)
	}
	return s.KnowledgeStore.HeldBy(ctx, proj.WorkspaceID, projectID)
}

// refuseGovernedKeep answers a keep of a suggestion that makes a governed
// change when the member may not review it: a keep is the review of that
// change, under the rules of a change-set's approval. A member who may not
// manage terms is not refused here, since admission leaves their keep a
// suggestion. answered reports that the response is written.
func (s *Server) refuseGovernedKeep(c *echo.Context, p principal.Principal, target workspace.Op, author platstore.Pusher) (answered bool, err error) {
	if p.Kind != principal.Person || !p.Workspace.Has(platauth.PermManageTerms) {
		return false, nil
	}
	ctx := c.Request().Context()
	projectID := c.Param("id")
	txs, ok := platstore.ContextTxs(s.ContentStore)
	if !ok {
		return true, serverErr(c, errNoContextTx)
	}
	var governed []knowledge.ChangeSetOp
	if err := txs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		governed, err = admission.GovernedOps(ctx, tx, projectID, target)
		return err
	}); err != nil {
		return true, serverErr(c, err)
	}
	if len(governed) == 0 {
		return false, nil
	}
	if !p.Workspace.Has(reviewPermission) {
		s.emitAuthzDenied(c, reviewPermission, "insufficient_permissions")
		return true, deny(c, "keeping this suggestion approves a governed terms change, which needs permission to review it")
	}
	wrote := author.UserID
	if author.Tool != "" {
		wrote = "tool/" + author.Tool
	}
	wsID, _ := c.Get("workspace_id").(string)
	if _, ok := s.reviewBasis(ctx, wsID, p.UserID, wrote); !ok {
		return true, c.JSON(http.StatusForbidden, ErrorResponse{Error: "separation of duties: the author of a governed terms change cannot keep it themselves"})
	}
	return false, nil
}

// refuseHeldSuggestion answers a keep or a drop of an operation a change-set
// decides.
func (s *Server) refuseHeldSuggestion(c *echo.Context, op string) (answered bool, err error) {
	held, err := s.suggestionsInReview(c.Request().Context(), c.Param("id"))
	if err != nil {
		return true, projectErr(c, err)
	}
	cs := held[op]
	if cs == nil {
		return false, nil
	}
	return true, c.JSON(http.StatusConflict, ErrorResponse{
		Error: "change-set " + cs.ID + " decides this suggestion; review it there", Details: cs.ID, Code: suggestionInReviewCode,
	})
}

// suggestionInReviewCode answers, with status 409, a keep or a drop of a
// suggestion a change-set decides. The details name the change-set.
const suggestionInReviewCode = "suggestion_in_review"
