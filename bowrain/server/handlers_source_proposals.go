package server

import (
	"cmp"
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
	"github.com/neokapi/neokapi/core/check"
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
	// Decision is approve or reject. A change whose wording the text already has
	// can also be closed (close), which tells its proposer that the text has it.
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
	// SourceRevision is the revision of the source the reviewer read, for a
	// proposed approval. When it is given and is not the one the proposal
	// approves, the decision is refused as stale.
	SourceRevision string `json:"source_revision,omitempty"`
}

// Why a proposed change to the source can't be approved any more (outdated).
const (
	proposalTextChanged = "changed" // the text is another one than the change was proposed for
	proposalTextWritten = "written" // the text already has the proposed wording
	proposalTextGone    = "gone"    // the project no longer has the block
)

// outdated is why p can't be approved for its block b as it is now, and empty
// when it can. A proposed approval lapses when its source changes, so it is
// never out of date.
func outdated(p *bstore.ProposedSourceChange, b *model.Block) string {
	switch {
	case p.Kind == bstore.SourceProposalApprove:
		return ""
	case b == nil:
		return proposalTextGone
	case p.Kind == bstore.SourceProposalTextFix && model.RunsEditText(b.SourceRuns()) == p.ProposedSource:
		return proposalTextWritten
	case p.OriginalSource != "" && b.SourceText() != p.OriginalSource:
		return proposalTextChanged
	}
	return ""
}

// outdatedProposals is outdated by the id of each of a project's open proposals
// that it applies to, with one read of blocks for each stream.
func (s *Server) outdatedProposals(ctx context.Context, projectID string, open []bstore.ProposedSourceChange) (map[string]string, error) {
	blocks := map[string][]string{}
	for _, p := range open {
		if p.Kind != bstore.SourceProposalApprove {
			stream := cmp.Or(p.Stream, "main")
			blocks[stream] = append(blocks[stream], p.BlockID)
		}
	}
	now := map[[2]string]*model.Block{}
	for stream, ids := range blocks {
		stored, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: projectID, Stream: stream, IDs: ids})
		if err != nil {
			return nil, fmt.Errorf("read the blocks of the proposals: %w", err)
		}
		for _, sb := range stored {
			now[[2]string{stream, sb.Block.ID}] = sb.Block
		}
	}
	out := map[string]string{}
	for _, p := range open {
		if why := outdated(&p, now[[2]string{cmp.Or(p.Stream, "main"), p.BlockID}]); why != "" {
			out[p.ID] = why
		}
	}
	return out, nil
}

// OpenSourceProposal is an open proposal as its reviewer reads it.
type OpenSourceProposal struct {
	bstore.ProposedSourceChange
	// ChangedValues are the numbers and dates that the proposed wording changes,
	// for a proposal of kind text-fix (check.ChangedValues).
	ChangedValues []check.ValueChange `json:"changed_values,omitzero"`
	// Outdated is set when the proposal can't be approved: the text has changed
	// since (changed), already has the wording (written), or is gone (gone).
	Outdated string `json:"outdated,omitempty"`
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
		return c.JSON(http.StatusOK, map[string]any{"proposals": []OpenSourceProposal{}})
	}
	ctx, pid := c.Request().Context(), projectParam(c)
	proposals, err := s.SourceProposalStore.ListOpen(ctx, pid)
	if err != nil {
		return serverErr(c, err)
	}
	why, err := s.outdatedProposals(ctx, pid, proposals)
	if err != nil {
		return serverErr(c, err)
	}
	open := make([]OpenSourceProposal, len(proposals))
	for i, p := range proposals {
		open[i] = OpenSourceProposal{ProposedSourceChange: p, Outdated: why[p.ID]}
	}
	if slices.ContainsFunc(proposals, func(p bstore.ProposedSourceChange) bool { return p.Kind == bstore.SourceProposalTextFix }) {
		proj, err := s.ContentStore.GetProject(ctx, pid)
		if err != nil {
			return notFoundOr(c, err, "project")
		}
		for i, p := range proposals {
			if p.Kind == bstore.SourceProposalTextFix {
				open[i].ChangedValues = check.ChangedValues([]model.Run{model.TextR(p.OriginalSource)},
					model.ParseRunsPlaceholderText(p.ProposedSource, nil), proj.DefaultSourceLanguage)
			}
		}
	}
	return c.JSON(http.StatusOK, map[string]any{"proposals": open})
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
		return notFoundOr(c, err, "block")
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
const proposalHoldsOneText = "a proposal cannot change a block that has a form for each number or case"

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
		return "", "formatting or a variable of this block would be lost; to remove it, change the block in its file"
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
	if err != nil {
		cerr := projectRefusal(ctx, projectParam(c), err)
		return c.JSON(cerr.Code.HTTPStatus(), change.ErrorResult(cerr))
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
		return nil, &change.Error{Code: change.CodeNotFound, Field: "at/block", Message: "the item contains no such block"}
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
	if req.Decision != "approve" && req.Decision != "reject" && req.Decision != "close" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "decision must be 'approve', 'reject' or 'close'"})
	}

	ctx := c.Request().Context()
	proposal, err := s.SourceProposalStore.Get(ctx, proposalID)
	if err != nil {
		return notFoundOr(c, err, "proposal")
	}
	if proposal.ProjectID != pid {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "proposal not found"})
	}
	if proposal.Kind == bstore.SourceProposalApprove {
		if req.Decision == "close" {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "a proposed approval is approved or rejected"})
		}
		return s.decideSourceApproval(c, proposal, req)
	}
	if err := s.requirePermission(c, platauth.PermEditSource); err != nil {
		return err
	}
	if proposal.Status != bstore.SourceProposalOpen {
		return s.answerProposalDecided(c, proposal)
	}

	decider, _ := c.Get("user_id").(string)

	if req.Decision == "close" {
		return s.closeSourceProposal(c, proposal)
	}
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
			now, err := s.settleWrittenProposal(ctx, proposal, written.current)
			if err != nil {
				return serverErr(c, err)
			}
			return s.answerProposalDecided(c, now)
		}
		if changed, ok := asBlockChanged(err); ok {
			return s.answerBlockChanged(c, pid, changed, proposal.FoundInLocale)
		}
		return answerSourceRefused(c, err)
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

// closeSourceProposal closes a proposal because the text has its wording. When
// the text has another one, the proposal stays open.
func (s *Server) closeSourceProposal(c *echo.Context, p *bstore.ProposedSourceChange) error {
	ctx := c.Request().Context()
	sb, err := s.ContentStore.GetBlock(ctx, p.ProjectID, cmp.Or(p.Stream, "main"), p.BlockID)
	if err != nil && !noSuch(err) {
		return serverErr(c, err)
	}
	if sb == nil || outdated(p, sb.Block) != proposalTextWritten {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "the text does not have this wording"})
	}
	now, err := s.settleWrittenProposal(ctx, p, sb)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"ok": true, "status": string(now.Status)})
}

// settleWrittenProposal closes a proposal whose wording the text has, and
// returns it as it is then. The write of a wording closes its open proposals
// (settleTextFixesPg), so few reach this: those from before the server did
// that. No record says who wrote the wording, and the approver did not.
func (s *Server) settleWrittenProposal(ctx context.Context, p *bstore.ProposedSourceChange, current *venue.StoredBlock) (*bstore.ProposedSourceChange, error) {
	const writer = "system"
	settled, err := s.SourceProposalStore.Resolve(ctx, p.ID, bstore.SourceProposalSettled, writer, "the text already had this wording")
	if err != nil {
		return nil, err
	}
	now, err := s.SourceProposalStore.Get(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if settled {
		// The event closes the task and tells who proposed it, as it does
		// after a write.
		jobs.EmitLapsedSourceApprovals(context.WithoutCancel(ctx), s.EventBus, "server", writer, []platstore.LapsedSourceApproval{{
			ID: p.ID, ProjectID: p.ProjectID, Stream: p.Stream, ItemName: p.ItemName, BlockID: p.BlockID,
			Current: model.EditionRevision(current.Block, model.EditionKey{}), Proposer: p.FinderUser, Settled: true,
		}})
	}
	return now, nil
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
// the approval and its reason in the same transaction, and starts a run that
// drafts its translations again. It reports whether one started.
func (s *Server) applySourceProposal(c *echo.Context, p *bstore.ProposedSourceChange, reason string) (bool, error) {
	ctx := c.Request().Context()
	stream := p.Stream
	if stream == "" {
		stream = "main"
	}
	proj, err := s.ContentStore.GetProject(ctx, p.ProjectID)
	if noSuch(err) {
		return false, &change.Error{Code: change.CodeNotFound, Message: "project not found"}
	}
	if err != nil {
		return false, fmt.Errorf("read the project: %w", err)
	}
	sb, err := s.ContentStore.GetBlock(ctx, p.ProjectID, stream, p.BlockID)
	if noSuch(err) {
		return false, &change.Error{Code: change.CodeNotFound, Message: "the block of this proposal no longer exists"}
	}
	if err != nil {
		return false, fmt.Errorf("read the block the proposal names: %w", err)
	}
	// No row keeps the language its source is in, and a revision names it.
	sb.Block.SourceLocale = proj.DefaultSourceLanguage
	// A proposal made against source that has since been rewritten is refused
	// with the current block, and nothing is applied over the newer wording.
	switch outdated(p, sb.Block) {
	case proposalTextWritten:
		return false, &wordingWrittenError{current: sb}
	case proposalTextChanged:
		return false, &blockChangedError{current: sb}
	}
	text := p.ProposedSource
	if err := s.writeSource(c, sourceWrite{
		proj: proj, stream: stream, note: "source-proposal:" + p.ID, block: sb, content: change.Content{Text: &text},
		approves: &platstore.SourceProposalApproval{ID: p.ID, Reason: reason},
	}); err != nil {
		return false, err
	}
	return s.startSourceRun(ctx, p.ProjectID, stream, p.ItemName), nil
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
	s.notifyDemotedApprovers(ctx, proj, task, p, owners, s.priorApprovers(ctx, p.ProjectID, p.Stream, p.BlockID))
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
	open, err := s.openTasks(ctx, &platstore.Project{ID: projectID, WorkspaceID: workspaceID}, bstore.TaskSourceReview)
	if err != nil {
		return
	}
	completedBy := actor
	if completedBy == "" {
		completedBy = "system"
	}
	for _, t := range open {
		if !ids[t.Data["proposal_id"]] {
			continue
		}
		if err := s.TaskStore.Complete(ctx, t.WorkspaceID, t.ID, completedBy); err != nil {
			slog.ErrorContext(ctx, "source-proposal: failed to close the review task; it stays open",
				"task", t.ID, "proposal", t.Data["proposal_id"], "error", err)
		}
	}
}
