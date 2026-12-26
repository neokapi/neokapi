package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/labstack/echo/v5"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// sourceWrite is a new source for one block.
type sourceWrite struct {
	proj   *platstore.Project
	stream string
	// note says what the write answers, on its record.
	note    string
	block   *venue.StoredBlock
	content change.Content
	// gate says what a finding the text introduces does (change.Set.Gate).
	gate change.Gate
	// answers is the conflict the write settles, and approves the proposal it
	// carries out, nil for an edit that does neither. Each is recorded in the
	// write's own transaction.
	answers  *platstore.ConflictAnswer
	approves *platstore.SourceProposalApproval
}

// writeSource writes a block's source as the request's member, through the
// stream's change service. The edit is guarded by the revision the block was
// read at, held to what the member may do and to the checks in force where the
// item sits, and recorded as theirs. A block that changed since is a
// blockChangedError, and any other refusal a change.Error.
//
// The translations stay where they are. The write moves the block's source
// revision and settles each translation's status against the decision ledger
// (store.settleDecisionProjectionsPg): an approval made for the old wording
// drops, and its recorded basis names wording the block no longer holds. A run
// reads that and drafts the unit again (startSourceRun), with the previous
// translation in place for a reviewer to compare. A translation the ledger has
// no record of is not drafted again.
func (s *Server) writeSource(c *echo.Context, w sourceWrite) error {
	ctx, sb := c.Request().Context(), w.block
	sb.Block.SourceLocale = w.proj.DefaultSourceLanguage
	set := change.Set{Note: w.note, Gate: w.gate, Ops: []change.Op{{
		Kind: change.KindSetContent, At: change.Ref{Doc: sb.ItemName, Block: sb.Block.ID},
		IfMatch: model.EditionRevision(sb.Block, model.EditionKey{}), Body: &change.SetContent{Content: w.content},
	}}}
	wsID, _ := c.Get("workspace_id").(string)
	sender := requestSender(c)
	sc := s.newStreamChange(ctx, c, w.proj, w.stream, wsID, c.Param("ws"), sender)
	sc.home.Answers, sc.policy.settlesPush = w.answers, w.answers != nil
	sc.approving = w.approves
	res, err := sc.apply(ctx, set, change.Actor{Kind: change.ActorPerson, Name: sender.userID})
	if err != nil {
		return err
	}
	if res.Status != change.SetRefused {
		return nil
	}
	refusal := res.Error
	if refusal == nil && len(res.Ops) > 0 {
		refusal = res.Ops[0].Error
	}
	if refusal == nil {
		return &change.Error{Code: change.CodeInvalid, Message: "the source change was not applied"}
	}
	if refusal.Code == change.CodeStale {
		if current, err := s.ContentStore.GetBlock(ctx, w.proj.ID, w.stream, sb.Block.ID); err == nil && current != nil {
			return &blockChangedError{current: current}
		}
	}
	return refusal
}

// answerSourceRefused writes the answer to a source edit that was not made, for
// a reason other than a changed block.
func answerSourceRefused(c *echo.Context, err error) error {
	refused, ok := errors.AsType[*change.Error](err)
	switch {
	case !ok:
		return serverErr(c, fmt.Errorf("apply source change: %w", err))
	case refused.Code == change.CodeBusy:
		return serverErr(c, platstore.ErrStreamBusy)
	}
	return c.JSON(refused.Code.HTTPStatus(), ErrorResponse{Error: "apply source change: " + refused.Message})
}

// startSourceRun starts a run that drafts the translations of a changed source
// again, without a second action by the member. It reports whether one
// started. The change is stored already, so a run that does not start is
// logged: the next one reads the same basis and drafts them.
func (s *Server) startSourceRun(ctx context.Context, projectID, stream, item string) bool {
	if s.convergence == nil {
		return false
	}
	// The run outlives the request.
	ctx = context.WithoutCancel(ctx)
	s.convergence.markWork(ctx, projectID, stream, bstore.WorkMark{Item: item, Kind: bstore.WorkDraft, Source: true})
	if _, _, err := s.convergence.StartRun(ctx, projectID, stream, "source-change", nil); err != nil {
		slog.WarnContext(ctx, "source change: no run was started; the next one drafts its translations",
			"project", projectID, "stream", stream, "error", err)
		return false
	}
	return true
}
