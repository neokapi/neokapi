package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// The back-to-source lane (RV-F). Every other review effect is scoped to one
// language, so a reviewer who catches a problem in the source while reviewing
// one language proposes a change to it (PermReview). A source owner
// (PermEditSource) approves it, which writes the source and re-drafts every
// language (applySourceProposal), or rejects it. A proposed approval of the
// source as it reads, filed by a push, is decided on the review permission for
// the source language instead (handlers_source_approvals.go).

// CreateSourceProposalRequest proposes a change to a block's source. Sent from
// the review session by any reviewer.
type CreateSourceProposalRequest struct {
	BlockID        string `json:"block_id"`
	ItemName       string `json:"item_name,omitempty"`
	ProposedSource string `json:"proposed_source"`
	Kind           string `json:"kind,omitempty"`
	Rationale      string `json:"rationale,omitempty"`
	FoundInLocale  string `json:"found_in_locale,omitempty"`
}

// DecideSourceProposalRequest approves or rejects a proposal. A change to the
// wording is gated on PermEditSource, the source-authoring permission; a
// proposed approval on the review permission for the source language.
type DecideSourceProposalRequest struct {
	Decision string `json:"decision"` // "approve" | "reject"
	Reason   string `json:"reason,omitempty"`
	// SourceRevision is the revision of the source the reviewer read, for a
	// proposed approval. When it is given and is not the one the proposal
	// approves, the decision is refused as stale.
	SourceRevision string `json:"source_revision,omitempty"`
}

// HandleListSourceProposals returns the open source-change proposals for a
// project: the source owner's review surface.
//
// GET /:ws/:id/source-proposals
func (s *Server) HandleListSourceProposals(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.SourceProposalStore == nil {
		return c.JSON(http.StatusOK, map[string]any{"proposals": []bstore.ProposedSourceChange{}})
	}
	pid := projectParam(c)
	proposals, err := s.SourceProposalStore.ListOpen(c.Request().Context(), pid)
	if err != nil {
		return serverErr(c, err)
	}
	if proposals == nil {
		proposals = []bstore.ProposedSourceChange{}
	}
	return c.JSON(http.StatusOK, map[string]any{"proposals": proposals})
}

// HandleCreateSourceProposal records a reviewer's proposed source change and
// surfaces it to source owners as a source-review task. It applies nothing: a
// PermEditSource owner must approve first.
//
// POST /:ws/:id/source-proposals
func (s *Server) HandleCreateSourceProposal(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermReview); err != nil {
		return err
	}
	if s.SourceProposalStore == nil || s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "source proposals not configured"})
	}

	pid := projectParam(c)
	stream := streamParam(c)

	var req CreateSourceProposalRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.BlockID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "block_id is required"})
	}
	if strings.TrimSpace(req.ProposedSource) == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "proposed_source is required"})
	}
	kind := bstore.SourceProposalKind(req.Kind)
	switch kind {
	case "", bstore.SourceProposalTextFix:
		kind = bstore.SourceProposalTextFix
	case bstore.SourceProposalMarkDNT:
	default:
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: `kind must be "text-fix" or "mark-dnt"`})
	}

	ctx := c.Request().Context()
	sb, err := s.ContentStore.GetBlock(ctx, pid, stream, req.BlockID)
	if err != nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "block not found: " + err.Error()})
	}
	itemName := req.ItemName
	if itemName == "" {
		itemName = sb.ItemName
	}
	if strings.TrimSpace(req.ProposedSource) == sb.Block.SourceText() && kind == bstore.SourceProposalTextFix {
		return c.JSON(http.StatusUnprocessableEntity, ErrorResponse{Error: "proposed_source is identical to the current source"})
	}

	proj, perr := s.ContentStore.GetProject(ctx, pid)
	if perr != nil {
		proj = nil
	}
	proposal, err := s.fileSourceProposal(ctx, c, proj, stream, itemName, sb.Block, kind, req.ProposedSource, req.Rationale, req.FoundInLocale)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, proposal)
}

// fileSourceProposal records a proposed change to one block's source, found
// by the request's member, and puts a source-review task in the source
// owners' queue. proj may be nil, which files the proposal under the
// request's project id and creates no task.
func (s *Server) fileSourceProposal(ctx context.Context, c *echo.Context, proj *platstore.Project, stream, itemName string, block *model.Block,
	kind bstore.SourceProposalKind, proposed, rationale, foundIn string,
) (*bstore.ProposedSourceChange, error) {
	wsID, _ := c.Get("workspace_id").(string)
	finder, _ := c.Get("user_id").(string)
	pid := projectParam(c)
	if proj != nil {
		pid = proj.ID
	}
	proposal := &bstore.ProposedSourceChange{
		WorkspaceID:    wsID,
		ProjectID:      pid,
		Stream:         stream,
		ItemName:       itemName,
		BlockID:        block.ID,
		Kind:           kind,
		OriginalSource: block.SourceText(),
		ProposedSource: proposed,
		Rationale:      rationale,
		FoundInLocale:  foundIn,
		FinderUser:     finder,
	}
	if err := s.SourceProposalStore.Create(ctx, proposal); err != nil {
		return nil, err
	}
	// Surface to source owners: a source-review task in their queue.
	// Best-effort: the proposal is authoritative even if task creation is
	// skipped.
	if proj != nil {
		s.createSourceProposalTask(context.WithoutCancel(ctx), proj, proposal)
	}
	return proposal, nil
}

// HandleDecideSourceProposal approves or rejects an open proposal. A change
// to the source's wording is governed on PermEditSource, the source-authoring
// permission, because it changes the source and fans out to every locale. A
// proposed approval (kind approve) leaves the wording alone and is governed on
// the review permission for the source language (decideSourceApproval).
//
// POST /:ws/:id/source-proposals/:pid/decide
func (s *Server) HandleDecideSourceProposal(c *echo.Context) error {
	if s.SourceProposalStore == nil || s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "source proposals not configured"})
	}

	pid := projectParam(c)
	proposalID := c.Param("pid")

	var req DecideSourceProposalRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Decision != "approve" && req.Decision != "reject" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "decision must be 'approve' or 'reject'"})
	}

	ctx := c.Request().Context()
	proposal, err := s.SourceProposalStore.Get(ctx, proposalID)
	if err != nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "proposal not found"})
	}
	if proposal.ProjectID != pid {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "proposal not found"})
	}
	if proposal.Kind == bstore.SourceProposalApprove {
		return s.decideSourceApproval(c, proposal, req)
	}
	if err := s.requirePermission(c, platauth.PermEditSource); err != nil {
		return err
	}
	if proposal.Status != bstore.SourceProposalOpen {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "proposal already " + string(proposal.Status)})
	}

	decider, _ := c.Get("user_id").(string)

	if req.Decision == "reject" {
		if _, err := s.SourceProposalStore.Resolve(ctx, proposalID, bstore.SourceProposalRejected, decider, req.Reason); err != nil {
			return serverErr(c, err)
		}
		s.completeSourceProposalTasks(context.WithoutCancel(ctx), proposal, decider)
		return c.JSON(http.StatusOK, map[string]any{"ok": true, "status": "rejected"})
	}

	// Approve: apply the source change (which re-drafts every locale) then record
	// the decision.
	runStarted, err := s.applySourceProposal(c, proposal)
	if err != nil {
		if changed, ok := asBlockChanged(err); ok {
			return s.answerBlockChanged(c, pid, changed, proposal.FoundInLocale)
		}
		if refused, ok := errors.AsType[*change.Error](err); ok {
			if refused.Code == change.CodeBusy {
				return serverErr(c, platstore.ErrStreamBusy)
			}
			return c.JSON(refused.Code.HTTPStatus(), ErrorResponse{Error: "apply source change: " + refused.Message})
		}
		return serverErr(c, fmt.Errorf("apply source change: %w", err))
	}
	if _, err := s.SourceProposalStore.Resolve(ctx, proposalID, bstore.SourceProposalApproved, decider, req.Reason); err != nil {
		return serverErr(c, err)
	}
	s.completeSourceProposalTasks(context.WithoutCancel(ctx), proposal, decider)

	return c.JSON(http.StatusOK, map[string]any{
		"ok": true, "status": "approved", "applied": true, "run_started": runStarted,
	})
}

// applySourceProposal writes the approved source change to the block and queues
// every locale for a re-draft. It reports whether a convergence run was started
// (the nudge that makes the fan-out happen without a second user action).
//
// The targets stay where they are. Writing the new source moves the block's
// source revision, and that write re-derives each target's projection against the
// decision ledger (store.settleDecisionProjectionsPg): an approval made for the
// old wording drops to the presence baseline, and the recorded basis now names
// wording the block no longer holds. The recycle pass reads exactly that and
// re-drafts the unit with the previous translation still in place for the
// content memory to recycle from and a reviewer to compare against.
//
// A target the ledger has no record of stays untouched and is not re-drafted:
// the platform did not write it and has nothing to say about what it translates.
func (s *Server) applySourceProposal(c *echo.Context, p *bstore.ProposedSourceChange) (bool, error) {
	ctx := c.Request().Context()
	stream := p.Stream
	if stream == "" {
		stream = "main"
	}
	proj, err := s.ContentStore.GetProject(ctx, p.ProjectID)
	if err != nil || proj == nil {
		return false, &change.Error{Code: change.CodeNotFound, Message: "project not found"}
	}
	sb, err := s.ContentStore.GetBlock(ctx, p.ProjectID, stream, p.BlockID)
	if err != nil || sb == nil {
		return false, &change.Error{Code: change.CodeNotFound, Message: "the block the proposal names is gone"}
	}
	// A proposal made against source that has since been rewritten is refused
	// with the current block, and nothing is applied over the newer wording.
	if p.OriginalSource != "" && sb.Block.SourceText() != p.OriginalSource {
		return false, &blockChangedError{current: sb}
	}
	// The approver's edit of the source, through the stream's change service:
	// guarded by the revision read above, held to what the approver may do and
	// to the checks in force where the item sits, and recorded as theirs. The
	// new source keeps the translations; its source revision moves, which re-derives
	// every target's projection against the ledger in the same write, so each
	// target's recorded basis names wording the block no longer holds. A plain
	// text fix is a single text run; this lane carries no inline markup.
	sb.Block.SourceLocale = proj.DefaultSourceLanguage
	text := p.ProposedSource
	set := change.Set{Note: "source-proposal:" + p.ID, Ops: []change.Op{{
		Kind: change.KindSetContent, At: change.Ref{Doc: sb.ItemName, Block: sb.Block.ID},
		IfMatch: model.EditionRevision(sb.Block, model.EditionKey{}), Body: &change.SetContent{Text: &text},
	}}}
	wsID, _ := c.Get("workspace_id").(string)
	sender := requestSender(c)
	sc := s.newStreamChange(ctx, c, proj, stream, wsID, c.Param("ws"), sender)
	res, err := sc.apply(ctx, set, change.Actor{Kind: change.ActorPerson, Name: sender.userID})
	if err != nil {
		return false, err
	}
	if res.Status == change.SetRefused {
		refusal := res.Error
		if refusal == nil && len(res.Ops) > 0 {
			refusal = res.Ops[0].Error
		}
		if refusal != nil && refusal.Code == change.CodeStale {
			if current, err := s.ContentStore.GetBlock(ctx, p.ProjectID, stream, p.BlockID); err == nil && current != nil {
				return false, &blockChangedError{current: current}
			}
		}
		if refusal == nil {
			refusal = &change.Error{Code: change.CodeInvalid, Message: "the source change was refused"}
		}
		return false, refusal
	}

	// A mark-dnt proposal additionally records the (new) source string as
	// do-not-translate so the re-draft leaves it untranslated.
	//
	// This is the one write a mark-dnt proposal exists for. Losing it makes the
	// operation do the opposite of what was asked: the source changes and the
	// string is re-translated anyway. So it is logged rather than dropped.
	if p.Kind == bstore.SourceProposalMarkDNT && s.ReviewQueueStore != nil {
		if err := s.ReviewQueueStore.AddDNTEntry(ctx, p.ProjectID, p.ProposedSource, "", p.FoundInLocale, "source-proposal"); err != nil {
			slog.ErrorContext(ctx, "source-proposal: failed to record do-not-translate entry; the new source will be re-translated",
				"project", p.ProjectID, "proposal", p.ID, "error", err)
		}
	}

	// Nudge: start a convergence run so the demoted targets are re-drafted straight
	// away. The run outlives this request, so a fresh background context is correct
	// (matching the review-completion run start). It is a no-op for a project with
	// no convergence wired.
	if s.convergence == nil {
		return false, nil
	}
	s.convergence.markWork(context.WithoutCancel(ctx), p.ProjectID, stream, bstore.WorkMark{Item: p.ItemName, Kind: bstore.WorkDraft, Source: true})
	if _, _, rerr := s.convergence.StartRun(context.WithoutCancel(ctx), p.ProjectID, stream, "source-change", nil); rerr != nil {
		// The source change already persisted; a failed run start is not fatal.
		// The next converge pass (manual or on-push) reads the same stale basis
		// and re-drafts. Log via the caller's response, not a hard failure.
		return false, nil
	}
	return true, nil
}

// createSourceProposalTask surfaces a proposal to the project's source owners
// as a source-review task: one task, assigned to the first eligible owner so it
// has a name on it, and a notification to every one of them (sourceOwners,
// the same reach the change-set summons computes, at project scope). Data carries
// the proposal id so the decision path can close the task.
//
// The reviewers whose approvals the change would undo are told too. Approving
// this proposal demotes the block's targets in every locale, so their finished
// work is reopened by a decision they are not party to; hearing about it is the
// least the summons owes them.
func (s *Server) createSourceProposalTask(ctx context.Context, proj *platstore.Project, p *bstore.ProposedSourceChange) {
	if s.TaskStore == nil {
		return
	}
	owners := s.sourceOwners(ctx, proj)
	var assignee string
	if len(owners) > 0 {
		assignee = owners[0]
	}
	task := &bstore.Task{
		WorkspaceID: proj.WorkspaceID,
		ProjectID:   proj.ID,
		Stream:      p.Stream,
		Type:        bstore.TaskSourceReview,
		Status:      bstore.TaskStatusOpen,
		Priority:    bstore.TaskPriorityNormal,
		Title:       "Review a proposed source change",
		AssigneeID:  assignee,
		CreatedBy:   "system",
		Data: map[string]string{
			"proposal_id": p.ID,
			"block_id":    p.BlockID,
			"locale":      p.FoundInLocale,
			"kind":        string(p.Kind),
		},
	}
	if err := s.TaskStore.Create(ctx, task); err != nil {
		slog.ErrorContext(ctx, "source-proposal: failed to open the review task; the proposal is recorded with nothing in the queue",
			"project", proj.ID, "proposal", p.ID, "error", err)
		return
	}
	s.notifySourceOwners(ctx, task, owners,
		"Source change proposed", proj.Name+": a reviewer proposed a change to the source content.")
	s.notifyDemotedApprovers(ctx, task, owners, s.priorApprovers(ctx, p.ProjectID, p.Stream, p.BlockID))
}

// completeSourceProposalTasks closes the open source-review task(s) linked to a
// decided proposal, so the owner's queue clears when the decision lands.
func (s *Server) completeSourceProposalTasks(ctx context.Context, p *bstore.ProposedSourceChange, actor string) {
	s.completeSourceProposalTasksOf(ctx, p.WorkspaceID, p.ProjectID, map[string]bool{p.ID: true}, actor)
}

// completeSourceProposalTasksOf closes the open source-review tasks linked to
// any of the project's proposals in ids, reading the open tasks once.
func (s *Server) completeSourceProposalTasksOf(ctx context.Context, workspaceID, projectID string, ids map[string]bool, actor string) {
	if s.TaskStore == nil || len(ids) == 0 {
		return
	}
	res, err := s.TaskStore.List(ctx, bstore.TaskQuery{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		Type:        string(bstore.TaskSourceReview),
		Statuses:    []string{string(bstore.TaskStatusOpen), string(bstore.TaskStatusInProgress)},
		Limit:       500,
	})
	if err != nil {
		return
	}
	completedBy := actor
	if completedBy == "" {
		completedBy = "system"
	}
	for _, t := range res.Tasks {
		if !ids[t.Data["proposal_id"]] {
			continue
		}
		if err := s.TaskStore.Complete(ctx, t.WorkspaceID, t.ID, completedBy); err != nil {
			slog.ErrorContext(ctx, "source-proposal: failed to close the review task; it stays open",
				"task", t.ID, "proposal", t.Data["proposal_id"], "error", err)
		}
	}
}
