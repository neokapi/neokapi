package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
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
	BlockID  string `json:"block_id"`
	ItemName string `json:"item_name,omitempty"`
	// ProposedSource is the new source in edit-text form (model.RunsEditText):
	// each inline code of the block stands in it as its marker.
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
// PermEditSource owner must approve first. A text that leaves out a code of the
// source is refused (proposedEditText), since its approval would remove it.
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
	proposed, refusal := proposedEditText(sb.Block, req.ProposedSource)
	if refusal != "" {
		return c.JSON(http.StatusUnprocessableEntity, ErrorResponse{Error: refusal})
	}
	if proposed == model.RunsEditText(sb.Block.SourceRuns()) && kind == bstore.SourceProposalTextFix {
		return c.JSON(http.StatusUnprocessableEntity, ErrorResponse{Error: "proposed_source is identical to the current source"})
	}

	proj, perr := s.ContentStore.GetProject(ctx, pid)
	if perr != nil {
		proj = nil
	}
	proposal, err := s.fileSourceProposal(ctx, c, proj, stream, itemName, sb.Block, kind, proposed, req.Rationale, req.FoundInLocale)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusCreated, proposal)
}

// proposalHoldsOneText refuses a proposal for a plural or a select. A proposal
// is one text, which its approval could not put in place of several.
const proposalHoldsOneText = "a proposal cannot change a text that has a form for each number or case"

// proposedEditText is the source a member proposes for a block, in edit-text
// form, or why it cannot be proposed. The words of the source sent without their
// codes ask for no other wording, so they keep the codes.
func proposedEditText(block *model.Block, text string) (proposed, refusal string) {
	source := block.SourceRuns()
	if model.HasStructuredRuns(source) {
		return "", proposalHoldsOneText
	}
	if text = strings.TrimSpace(text); text == strings.TrimSpace(block.SourceText()) {
		return model.RunsEditText(source), ""
	}
	// A character reference is a character of the text, which a rewording may
	// leave out.
	codes := slices.DeleteFunc(slices.Clone(source), func(r model.Run) bool {
		if r.Ph == nil {
			return false
		}
		_, char := model.CharacterReference(r.Ph)
		return char
	})
	if model.DiffRunCodes(codes, model.ParseRunsEditText(text, source)).Lossy() {
		return "", "formatting or a variable of this text would be lost; to remove it, change the text in its file"
	}
	return text, ""
}

// ProposedChanges is what became of a change set sent to be proposed.
type ProposedChanges struct {
	// Proposals holds one source proposal for each block the set changes.
	Proposals []ProposedChange `json:"proposals"`
	// Refused are the blocks with an operation that does not apply. Nothing
	// is proposed for them.
	Refused []RefusedChange `json:"refused"`
}

// ProposedChange is the proposal of one block's new source.
type ProposedChange struct {
	ID string     `json:"id"`
	At change.Ref `json:"at"`
}

// RefusedChange is a block nothing was proposed for, and why.
type RefusedChange struct {
	At    change.Ref    `json:"at"`
	Error *change.Error `json:"error"`
}

// HandleProposeChanges takes the change set HandleApplyChanges takes and
// writes none of it: the new wording of each block waits as a source proposal
// for a source owner, with the set's note as the reason. Its operations change
// the text of the document's own language, and each names the revision it read.
//
// The changes of one block are applied to a copy of it (change.ApplyBlock). The
// proposal is the copy's source in edit-text form (model.RunsEditText), where
// each inline code stands as a marker that approval maps back to the block's
// own code, so an approved change keeps every code. A wording that waits
// already is not proposed again: the answer names the proposal it waits in.
//
// POST /:ws/projects/:id/streams/:stream/changes/propose
func (s *Server) HandleProposeChanges(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermReview); err != nil {
		return err
	}
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.SourceProposalStore == nil || s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "source proposals not configured"})
	}
	ctx := c.Request().Context()
	proj, err := s.ContentStore.GetProject(ctx, projectParam(c))
	if err != nil || proj == nil {
		return c.JSON(http.StatusNotFound, change.ErrorResult(&change.Error{Code: change.CodeNotFound, Message: "project not found"}))
	}
	set, refusal := decodeChangeSet(c)
	if refusal != nil {
		return c.JSON(refusal.Code.HTTPStatus(), change.ErrorResult(refusal))
	}
	stream := unescapeParam(c.Param("stream"))
	wsID, _ := c.Get("workspace_id").(string)
	rows := newRowLookup(s, proj.ID, stream)
	policy := &streamPolicy{ctx: ctx, s: s, proj: proj, stream: stream, wsID: wsID, sender: requestSender(c), rows: rows}

	var order []change.Ref
	byBlock := map[change.Ref][]change.Op{}
	for _, op := range set.Ops {
		at := change.Ref{Doc: op.At.Doc, Block: op.At.Block}
		if _, ok := byBlock[at]; !ok {
			order = append(order, at)
		}
		byBlock[at] = append(byBlock[at], op)
	}
	out := ProposedChanges{Proposals: []ProposedChange{}, Refused: []RefusedChange{}}
	for _, at := range order {
		edited, refusal := policy.reworded(at, byBlock[at])
		if refusal != nil {
			out.Refused = append(out.Refused, RefusedChange{At: at, Error: refusal})
			continue
		}
		block, proposed := rows.find(ctx, at.Doc, at.Block).Block, model.RunsEditText(edited.SourceRuns())
		p, err := s.openTextFix(ctx, proj.ID, stream, block, proposed)
		if err == nil && p == nil {
			p, err = s.fileSourceProposal(ctx, c, proj, stream, at.Doc, block, bstore.SourceProposalTextFix, proposed, set.Note, "")
		}
		if err != nil {
			return serverErr(c, err)
		}
		out.Proposals = append(out.Proposals, ProposedChange{ID: p.ID, At: at})
	}
	return c.JSON(http.StatusOK, out)
}

// proposedWords is the wording a proposal asks for as a person reads it in one
// line: its words, without the inline codes its edit text names.
func proposedWords(p *bstore.ProposedSourceChange) string {
	return model.RunsText(model.ParseRunsEditText(p.ProposedSource, nil))
}

// openTextFix is the proposal of the same wording for the block's text as it is
// that waits already, nil when there is none.
func (s *Server) openTextFix(ctx context.Context, projectID, stream string, block *model.Block, proposed string) (*bstore.ProposedSourceChange, error) {
	open, err := s.SourceProposalStore.ListOpenOn(ctx, projectID, stream, []string{block.ID})
	if err != nil {
		return nil, err
	}
	for _, p := range open {
		if p.Kind == bstore.SourceProposalTextFix && p.ProposedSource == proposed && p.OriginalSource == block.SourceText() {
			return &p, nil
		}
	}
	return nil, nil
}

// reworded is a copy of the block at names with ops applied to its source. It
// refuses what a proposal cannot hold, and the source a connector syncs, whose
// proposal nobody could approve.
func (p *streamPolicy) reworded(at change.Ref, ops []change.Op) (*model.Block, *change.Error) {
	row := p.rows.find(p.ctx, at.Doc, at.Block)
	if row == nil {
		return nil, &change.Error{Code: change.CodeNotFound, Field: "at/block", Message: "the item holds no such block"}
	}
	for _, op := range ops {
		_, source := p.editionLocale(op.At.Edition)
		if !source || op.Kind != change.KindReplaceText && op.Kind != change.KindSetContent {
			return nil, &change.Error{Code: change.CodeUnsupported, Field: "op",
				Message: "a proposal changes the text of the document's own language: send replace_text or set_content on its source"}
		}
	}
	if err := p.sourceSynced(at.Doc); err != nil {
		return nil, err
	}
	if model.HasStructuredRuns(row.Block.SourceRuns()) {
		return nil, &change.Error{Code: change.CodeUnsupported, Field: "at/block", Message: proposalHoldsOneText}
	}
	edited := row.Block.CopyEditionSet()
	if edited.SourceLocale == "" {
		// No row keeps the language its source is in, and a revision names it.
		edited.SourceLocale = p.proj.DefaultSourceLanguage
	}
	for _, res := range change.ApplyBlock(edited, ops, change.BlockEnv{}) {
		if res.Status == change.OpRefused {
			return nil, res.Error
		}
	}
	return edited, nil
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
		return s.answerProposalDecided(c, proposal)
	}

	decider, _ := c.Get("user_id").(string)

	if req.Decision == "reject" {
		rejected, err := s.SourceProposalStore.Resolve(ctx, proposalID, bstore.SourceProposalRejected, decider, req.Reason)
		if err != nil {
			return serverErr(c, err)
		}
		if !rejected {
			if proposal, err = s.SourceProposalStore.Get(ctx, proposalID); err != nil {
				return serverErr(c, err)
			}
			return s.answerProposalDecided(c, proposal)
		}
		proposal.Status, proposal.DecisionReason = bstore.SourceProposalRejected, req.Reason
		s.completeSourceProposalTasks(context.WithoutCancel(ctx), proposal, decider)
		s.tellProposers(decider, "", proposal)
		return c.JSON(http.StatusOK, map[string]any{"ok": true, "status": "rejected"})
	}

	// Approve: apply the source change, which re-drafts every locale. The write
	// records the approval with it, so a refused one leaves the proposal open.
	runStarted, err := s.applySourceProposal(c, proposal, req.Reason)
	if err != nil {
		if now := s.decidedMeanwhile(ctx, proposalID); now != nil {
			return s.answerProposalDecided(c, now)
		}
		if written, ok := errors.AsType[*wordingWrittenError](err); ok {
			return s.settleWrittenProposal(c, proposal, written.current)
		}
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
	proposal.Status, proposal.DecisionReason = bstore.SourceProposalApproved, req.Reason
	s.completeSourceProposalTasks(context.WithoutCancel(ctx), proposal, decider)
	s.tellProposers(decider, "", proposal)

	return c.JSON(http.StatusOK, map[string]any{
		"ok": true, "status": "approved", "applied": true, "run_started": runStarted,
	})
}

// decidedMeanwhile is the proposal as it stands when somebody decided it while
// an approval of it was refused, and nil while it waits for a decision.
func (s *Server) decidedMeanwhile(ctx context.Context, proposalID string) *bstore.ProposedSourceChange {
	p, err := s.SourceProposalStore.Get(ctx, proposalID)
	if err != nil || p.Status == bstore.SourceProposalOpen {
		return nil
	}
	return p
}

// wordingWrittenError is the refusal to approve a wording the text already has.
type wordingWrittenError struct{ current *venue.StoredBlock }

func (e *wordingWrittenError) Error() string { return "the text already has this wording" }

// settleWrittenProposal closes a proposal whose wording the text has, and
// answers as for one a write settled. The write of a wording closes its open
// proposals (settleTextFixesPg), so few reach this: those from before the server
// did that. No record says who wrote the wording, and the approver did not.
func (s *Server) settleWrittenProposal(c *echo.Context, p *bstore.ProposedSourceChange, current *venue.StoredBlock) error {
	ctx := c.Request().Context()
	const writer = "system"
	settled, err := s.SourceProposalStore.Resolve(ctx, p.ID, bstore.SourceProposalSettled, writer, "the text already had this wording")
	if err != nil {
		return serverErr(c, err)
	}
	now, err := s.SourceProposalStore.Get(ctx, p.ID)
	if err != nil {
		return serverErr(c, err)
	}
	if settled {
		// The event closes the task and tells who proposed it, as it does
		// after a write.
		jobs.EmitLapsedSourceApprovals(context.WithoutCancel(ctx), s.EventBus, "server", writer, []platstore.LapsedSourceApproval{{
			ID: p.ID, ProjectID: p.ProjectID, Stream: p.Stream, ItemName: p.ItemName, BlockID: p.BlockID,
			Current: model.EditionRevision(current.Block, model.EditionKey{}), Proposer: p.FinderUser, Settled: true,
		}})
	}
	return s.answerProposalDecided(c, now)
}

// answerProposalDecided answers a decision on a proposal that holds one, and
// names who wrote the wording of a settled one.
func (s *Server) answerProposalDecided(c *echo.Context, p *bstore.ProposedSourceChange) error {
	msg := "proposal already " + string(p.Status)
	if p.Status == bstore.SourceProposalSettled {
		msg = "the text already has this wording"
		if name, ok := s.memberName(c.Request().Context(), p.DecidedBy, map[string]string{}); ok {
			msg = name + " has already written this wording"
		}
	}
	return c.JSON(http.StatusConflict, ErrorResponse{Error: msg})
}

// applySourceProposal writes the approved source change to the block, records
// the approval and its reason in the same transaction
// (platstore.SourceProposalApproval), and queues every locale for a re-draft.
// It reports whether a convergence run was started (the nudge that makes the
// fan-out happen without a second user action).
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
func (s *Server) applySourceProposal(c *echo.Context, p *bstore.ProposedSourceChange, reason string) (bool, error) {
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
	// No row keeps the language its source is in, and a revision names it.
	sb.Block.SourceLocale = proj.DefaultSourceLanguage
	if p.Kind == bstore.SourceProposalTextFix && model.RunsEditText(sb.Block.SourceRuns()) == p.ProposedSource {
		return false, &wordingWrittenError{current: sb}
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
	text := p.ProposedSource
	set := change.Set{Note: "source-proposal:" + p.ID, Ops: []change.Op{{
		Kind: change.KindSetContent, At: change.Ref{Doc: sb.ItemName, Block: sb.Block.ID},
		IfMatch: model.EditionRevision(sb.Block, model.EditionKey{}), Body: &change.SetContent{Text: &text},
	}}}
	wsID, _ := c.Get("workspace_id").(string)
	sender := requestSender(c)
	sc := s.newStreamChange(ctx, c, proj, stream, wsID, c.Param("ws"), sender)
	sc.approving = &platstore.SourceProposalApproval{ID: p.ID, Reason: reason}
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
