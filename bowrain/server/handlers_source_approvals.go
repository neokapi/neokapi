package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/review"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// Proposed source approvals, the platform's side.
//
// A push files a proposal (kind approve) for a source approval the venue did
// not accept from the pusher (bowrain/jobs, push_governance_proposals.go). The
// summons opens a source-review task and notifies the source owners, or every
// member who may review the source language when the project has no owner.
//
// Accepting is a decision on the source on the stream's decide path
// (content_changes_decide_source.go), bound to the proposal's revision and
// judged against its proposer. A decline is read by the next push of the same
// approval, which names the unit so the checkout drops its record.

// decideSourceApproval accepts or declines a proposed approval.
func (s *Server) decideSourceApproval(c *echo.Context, p *bstore.ProposedSourceChange, req DecideSourceProposalRequest) error {
	ctx := c.Request().Context()
	proj, err := s.ContentStore.GetProject(ctx, p.ProjectID)
	if err != nil || proj == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
	}
	source := string(proj.DefaultSourceLanguage)
	if !allowsLanguage(c, platauth.PermReview, source) {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: "deciding a proposed source approval takes the review permission for " + source})
	}
	if p.Status != bstore.SourceProposalOpen {
		// A proposal decided or lapsed elsewhere leaves nothing to wait on.
		s.completeSourceProposalTasks(context.WithoutCancel(ctx), p, "system")
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "proposal already " + string(p.Status)})
	}
	if req.SourceRevision != "" && req.SourceRevision != p.SourceRevision {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "the proposal approves another revision of the source than the one you read; read it again"})
	}
	decider, _ := c.Get("user_id").(string)
	stream := p.Stream
	if stream == "" {
		stream = "main"
	}

	if req.Decision == "reject" {
		resolved, err := s.SourceProposalStore.Resolve(ctx, p.ID, bstore.SourceProposalRejected, decider, req.Reason)
		if err != nil {
			return serverErr(c, err)
		}
		if !resolved {
			return c.JSON(http.StatusConflict, ErrorResponse{Error: "proposal already decided"})
		}
		s.emitSourceApprovalDecision(c, platev.EventSourceApprovalDeclined, p, source, req.Reason)
		s.completeSourceProposalTasks(context.WithoutCancel(ctx), p, decider)
		return c.JSON(http.StatusOK, map[string]any{"ok": true, "status": "rejected"})
	}

	sb, err := s.ContentStore.GetBlock(ctx, p.ProjectID, stream, p.BlockID)
	if err != nil || sb == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "the block the proposal names is gone"})
	}
	sb.Block.SourceLocale = proj.DefaultSourceLanguage
	// The approval blesses one revision. A block that holds another lapses
	// the proposal, and the reviewer gets the block as it is now.
	if venue.SourceRevision(sb.Block, proj.DefaultSourceLanguage) != p.SourceRevision {
		s.lapseSourceApproval(c, p, source, decider)
		return s.answerBlockChanged(c, p.ProjectID, &blockChangedError{current: sb}, "")
	}

	set := change.Set{Note: "source-proposal:" + p.ID, Ops: []change.Op{{
		Kind:    change.KindDecide,
		At:      change.Ref{Doc: sb.ItemName, Block: sb.Block.ID},
		IfMatch: model.EditionRevision(sb.Block, model.EditionKey{}),
		Body:    &change.Decide{Outcome: change.OutcomeEstablish},
	}}}
	wsID, _ := c.Get("workspace_id").(string)
	sender := requestSender(c)
	sc := s.newStreamChange(ctx, c, proj, stream, wsID, c.Param("ws"), sender)
	// Separation of duties judges the approval as the proposer's own work,
	// whether or not their push wrote the wording.
	sc.decide.sourceAuthors = map[string]string{sb.Block.ID: p.FinderUser}
	sc.decide.via = "proposal"
	// The review records the accept with the decision, so a decline or a
	// second accept that comes first leaves nothing written, and a refused one
	// leaves the proposal open.
	sc.approving = &platstore.SourceProposalApproval{ID: p.ID, Reason: req.Reason, Review: true}
	res, err := sc.apply(ctx, set, change.Actor{Kind: change.ActorPerson, Name: sender.userID})
	if err != nil {
		return serverErr(c, err)
	}
	if refusal := firstRefusal(res); refusal != nil {
		if now := s.decidedMeanwhile(ctx, p.ID); now != nil {
			return s.answerProposalDecided(c, now)
		}
		if refusal.Code == change.CodeStale {
			s.lapseSourceApproval(c, p, source, decider)
			if current, gerr := s.ContentStore.GetBlock(ctx, p.ProjectID, stream, p.BlockID); gerr == nil && current != nil {
				return s.answerBlockChanged(c, p.ProjectID, &blockChangedError{current: current}, "")
			}
		}
		if refusal.Code == change.CodeBusy {
			return serverErr(c, platstore.ErrStreamBusy)
		}
		return c.JSON(refusal.Code.HTTPStatus(), ErrorResponse{Error: refusal.Message})
	}
	// A source approved already leaves the review nothing to write, and the
	// proposal is closed here.
	if len(res.Ops) > 0 && res.Ops[0].Status == change.OpUnchanged {
		closed, err := s.SourceProposalStore.Resolve(ctx, p.ID, bstore.SourceProposalApproved, decider, req.Reason)
		if err != nil {
			return serverErr(c, err)
		}
		if !closed {
			return c.JSON(http.StatusConflict, ErrorResponse{Error: "proposal already decided"})
		}
	}
	s.emitSourceApprovalDecision(c, platev.EventSourceApprovalAccepted, p, source, req.Reason)
	s.completeSourceProposalTasks(context.WithoutCancel(ctx), p, decider)
	return c.JSON(http.StatusOK, map[string]any{"ok": true, "status": "approved"})
}

// firstRefusal is the error a refused change set or operation carries.
func firstRefusal(res *change.Result) *change.Error {
	if res == nil {
		return &change.Error{Code: change.CodeInvalid, Message: "the decision was refused"}
	}
	if res.Status != change.SetRefused {
		for _, op := range res.Ops {
			if op.Status == change.OpRefused && op.Error != nil {
				return op.Error
			}
		}
		return nil
	}
	if res.Error != nil {
		return res.Error
	}
	for _, op := range res.Ops {
		if op.Error != nil {
			return op.Error
		}
	}
	return &change.Error{Code: change.CodeInvalid, Message: "the decision was refused"}
}

// lapseSourceApproval closes a proposal whose source moved before it was
// decided.
func (s *Server) lapseSourceApproval(c *echo.Context, p *bstore.ProposedSourceChange, source, decider string) {
	ctx := context.WithoutCancel(c.Request().Context())
	resolved, err := s.SourceProposalStore.Resolve(ctx, p.ID, bstore.SourceProposalLapsed, "system", "source content changed")
	if err != nil {
		slog.ErrorContext(ctx, "source approval: could not lapse a proposal whose source changed",
			"project", p.ProjectID, "proposal", p.ID, "error", err)
		return
	}
	if resolved {
		s.emitSourceApprovalDecision(c, platev.EventSourceApprovalLapsed, p, source, "source content changed")
	}
	s.completeSourceProposalTasks(ctx, p, decider)
}

// emitSourceApprovalDecision records a reviewer's answer to a proposed
// approval in the audit trail. source is the project's source language, under
// which the feed counts the answer.
func (s *Server) emitSourceApprovalDecision(c *echo.Context, typ platev.EventType, p *bstore.ProposedSourceChange, source, reason string) {
	data := map[string]string{
		"locale":      source,
		"proposal_id": p.ID,
		"block_id":    p.BlockID,
		"item":        p.ItemName,
		"unit":        p.Unit,
		"revision":    p.SourceRevision,
		"push_job_id": p.PushJobID,
		"stream":      p.Stream,
		"proposer":    p.FinderUser,
	}
	if reason != "" {
		data["reason"] = reason
	}
	s.emitAudit(c, auditEvent{
		Type:         typ,
		ProjectID:    p.ProjectID,
		ResourceType: "source_proposal",
		ResourceID:   p.ID,
		Data:         data,
	})
}

// recordSourceApprovalLapses files the lapse of a proposed approval that a
// block write with no collector of its own made (the editor, an entity edit,
// a flow), with the writer the request's change context names, and closes the
// task of each lapsed proposal, whoever lapsed it.
func (s *Server) recordSourceApprovalLapses() {
	cs := s.ContentStore
	for {
		w, wraps := cs.(interface{ Unwrap() platstore.ContentStore })
		if !wraps {
			break
		}
		cs = w.Unwrap()
	}
	if pg, ok := cs.(*bstore.PostgresStore); ok {
		pg.OnSourceApprovalsLapsed(func(ctx context.Context, actor string, lapsed []platstore.LapsedSourceApproval) {
			jobs.EmitLapsedSourceApprovals(ctx, s.EventBus, "server", actor, lapsed)
		})
	}
	if s.EventBus == nil {
		return
	}
	s.EventBus.SubscribeGroup("source-approval-lapse-tasks", func(ev platev.Event) error {
		if s.SourceProposalStore == nil {
			return nil
		}
		switch ev.Type {
		case platev.EventSourceApprovalLapsed:
			s.closeProposalTasks(ev, "system")
		case platev.EventSourceProposalSettled:
			s.tellProposers(ev.Actor, ev.ID, s.closeProposalTasks(ev, ev.Actor)...)
		}
		return nil
	})
}

// closeProposalTasks closes, as by, the task of every proposal an event of a
// write names, and returns the proposals. A write that closes many names them in
// one event (platev.SourceApprovals).
func (s *Server) closeProposalTasks(ev platev.Event, by string) []*bstore.ProposedSourceChange {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var closed []*bstore.ProposedSourceChange
	byProject := map[[2]string]map[string]bool{}
	for _, ref := range platev.SourceApprovals(ev) {
		p, err := s.SourceProposalStore.Get(ctx, ref.ProposalID)
		if err != nil {
			continue
		}
		k := [2]string{p.WorkspaceID, p.ProjectID}
		if byProject[k] == nil {
			byProject[k] = map[string]bool{}
		}
		byProject[k][p.ID] = true
		closed = append(closed, p)
	}
	for k, ids := range byProject {
		s.completeSourceProposalTasksOf(ctx, k[0], k[1], ids, by)
	}
	return closed
}

// subscribeSourceApprovalProposals opens the summons for each proposal a push
// files. One consumer group across server instances, so each proposal opens
// one task.
func (s *Server) subscribeSourceApprovalProposals() {
	if s.EventBus == nil {
		return
	}
	s.EventBus.SubscribeGroup("source-approval-summons", func(ev platev.Event) error {
		if ev.Type != platev.EventSourceApprovalProposed {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		s.summonForSourceApproval(ctx, ev)
		return nil
	})
}

// summonForSourceApproval opens the source-review task for each new proposal
// the event names and notifies the people who may decide it. A push that
// files many proposals names them in one event (platev.SourceApprovals). A
// proposal a later push refreshed already has its task.
func (s *Server) summonForSourceApproval(ctx context.Context, ev platev.Event) {
	if s.TaskStore == nil || s.ContentStore == nil {
		return
	}
	var fresh []platev.SourceApprovalRef
	for _, ref := range platev.SourceApprovals(ev) {
		if ref.New && ref.ProposalID != "" {
			fresh = append(fresh, ref)
		}
	}
	if len(fresh) == 0 {
		return
	}
	proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID)
	if err != nil || proj == nil {
		return
	}
	open := s.openSourceProposalTasks(ctx, proj)
	recipients := s.sourceOwners(ctx, proj)
	if len(recipients) == 0 {
		recipients = s.sourceReviewers(ctx, proj)
	}
	var assignee string
	if len(recipients) > 0 {
		assignee = recipients[0]
	}
	for _, ref := range fresh {
		if open[ref.ProposalID] {
			continue // a redelivered event
		}
		task := &bstore.Task{
			WorkspaceID: proj.WorkspaceID,
			ProjectID:   proj.ID,
			Stream:      ev.Data["stream"],
			Type:        bstore.TaskSourceReview,
			Status:      bstore.TaskStatusOpen,
			Priority:    bstore.TaskPriorityNormal,
			Title:       "Review a proposed source approval",
			AssigneeID:  assignee,
			CreatedBy:   "system",
			Data: map[string]string{
				"proposal_id": ref.ProposalID,
				"block_id":    ref.BlockID,
				"locale":      ev.Data["locale"],
				"kind":        string(bstore.SourceProposalApprove),
			},
		}
		if err := s.TaskStore.Create(ctx, task); err != nil {
			slog.ErrorContext(ctx, "source approval: failed to open the review task; the proposal is recorded with nothing in the queue",
				"project", proj.ID, "proposal", ref.ProposalID, "error", err)
			continue
		}
		open[ref.ProposalID] = true
		s.notifySourceOwners(ctx, task, recipients,
			"Source approval proposed", proj.Name+": a pushed approval of the source content waits for a reviewer.")
	}
}

// sourceProposalTaskOpen reports whether a source-review task is open for the
// proposal.
func (s *Server) sourceProposalTaskOpen(ctx context.Context, proj *platstore.Project, proposalID string) bool {
	return s.openSourceProposalTasks(ctx, proj)[proposalID]
}

// openSourceProposalTasks is the set of proposals of the project that have an
// open source-review task.
func (s *Server) openSourceProposalTasks(ctx context.Context, proj *platstore.Project) map[string]bool {
	open := map[string]bool{}
	res, err := s.TaskStore.List(ctx, bstore.TaskQuery{
		WorkspaceID: proj.WorkspaceID,
		ProjectID:   proj.ID,
		Type:        string(bstore.TaskSourceReview),
		Statuses:    []string{string(bstore.TaskStatusOpen), string(bstore.TaskStatusInProgress)},
		Limit:       500,
	})
	if err != nil {
		return open
	}
	for _, t := range res.Tasks {
		if id := t.Data["proposal_id"]; id != "" {
			open[id] = true
		}
	}
	return open
}

// sourceReviewers lists the members who hold the review permission for the
// project's source language, workspace roster first, as the review gate
// resolves it.
func (s *Server) sourceReviewers(ctx context.Context, proj *platstore.Project) []string {
	if s.AuthStore == nil || proj == nil || proj.DefaultSourceLanguage == "" {
		return nil
	}
	authority := auth.NewReviewAuthority(s.AuthStore)
	var candidates []string
	if proj.WorkspaceID != "" {
		if members, err := s.AuthStore.ListMembers(ctx, proj.WorkspaceID); err == nil {
			for _, m := range members {
				if m != nil {
					candidates = append(candidates, m.UserID)
				}
			}
		}
	}
	if pms, err := s.AuthStore.ListProjectMembers(ctx, proj.ID); err == nil {
		for _, pm := range pms {
			if pm != nil {
				candidates = append(candidates, pm.UserID)
			}
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, userID := range candidates {
		if userID == "" || seen[userID] {
			continue
		}
		seen[userID] = true
		ok, err := authority.AllowsLanguage(ctx, review.Query{
			ProjectID: proj.ID, WorkspaceID: proj.WorkspaceID, UserID: userID,
			Permission: platauth.PermReview, Locale: string(proj.DefaultSourceLanguage),
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			slog.WarnContext(ctx, "source approval summons: cannot resolve a member's review permission",
				"project", proj.ID, "user", userID, "error", err)
			continue
		}
		if ok {
			out = append(out, userID)
		}
	}
	return out
}
