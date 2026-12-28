package server

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/changes"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// A selection the editor can make in one gesture is a few hundred blocks; the
// cap keeps a hand-written request from turning a batch route into an
// unbounded job.
const maxBulkBlocks = 1000

// BulkReviewRequest applies one review decision to a selection of blocks.
// Status picks the demotion rung when Approve is false: "translated" (default,
// a withdrawn approval) or "draft" (a rejection). Comment, when present, is
// left on every block as a note and is the decision's note in the audit trail.
//
// SourceRevisions has the revision of the original that the person read for each
// block, by block id: the source_revision that the block was served with. A
// decision on a block whose original has another revision now is rejected. An
// approval of a translation whose original has changed since the translation was
// made needs one.
type BulkReviewRequest struct {
	BlockIDs        []string          `json:"block_ids"`
	SourceRevisions map[string]string `json:"source_revisions,omitempty"`
	TargetLocale    string            `json:"target_locale"`
	Approve         bool              `json:"approve"`
	Status          string            `json:"status,omitempty"`
	Comment         string            `json:"comment,omitempty"`
	ItemName        string            `json:"item_name,omitempty"`
}

// BlockResult reports one block's outcome inside a batch. Error is empty
// exactly when OK is true. Code and Subcode are those of the change contract
// for an operation that was rejected.
type BlockResult struct {
	BlockID string         `json:"block_id"`
	OK      bool           `json:"ok"`
	Status  string         `json:"status,omitempty"`
	Error   string         `json:"error,omitempty"`
	Code    change.Code    `json:"code,omitempty"`
	Subcode change.Subcode `json:"subcode,omitempty"`
}

// BulkReviewResponse reports the batch. ReviewCompleted is true when the
// decisions emptied the project's whole review queue and the completing
// convergence run was handed off.
type BulkReviewResponse struct {
	Results         []BlockResult `json:"results"`
	Succeeded       int           `json:"succeeded"`
	Failed          int           `json:"failed"`
	ReviewCompleted bool          `json:"review_completed"`
}

// HandleBulkReviewBlocks applies one review decision across a selection of
// blocks in a single request. It is a server action over the change contract:
// each block's decision is a decide operation on the translation the request
// read, applied through the stream's change service as the person, so the
// status transitions, the separation-of-duties policy and the decision-ledger
// writes are those of every decision. A block whose decision is refused (its
// translation or its original moved, the person wrote it, it has no translation
// to approve)
// is reported in its own result and the rest land. The review-loop
// continuation runs once, after the pass.
//
// POST /:ws/:id/blocks/:ref/bulk-review
//
//	{ "block_ids": ["b1","b2"], "target_locale": "fr", "approve": true }
func (s *Server) HandleBulkReviewBlocks(c *echo.Context) error {
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}

	pid := projectParam(c)
	stream := streamParam(c)

	var req BulkReviewRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.TargetLocale == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "target_locale is required"})
	}
	if err := canonicalTargetLocale(&req.TargetLocale); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if len(req.BlockIDs) == 0 {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "block_ids is required"})
	}
	if len(req.BlockIDs) > maxBulkBlocks {
		return c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: fmt.Sprintf("block_ids has %d blocks, more than the %d a single request applies", len(req.BlockIDs), maxBulkBlocks),
		})
	}
	outcome, landsOn := change.OutcomeWithdraw, model.TargetStatusTranslated
	switch {
	case req.Approve && req.Status != "":
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "status only applies when approve is false (approval always lands on approved)"})
	case req.Approve:
		outcome, landsOn = change.OutcomeEstablish, model.TargetStatusEstablished
	case req.Status == string(model.TargetStatusDraft):
		outcome, landsOn = change.OutcomeReject, model.TargetStatusDraft
	case req.Status == "" || req.Status == string(model.TargetStatusTranslated):
	default:
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: `status must be "translated" or "draft"`})
	}
	if err := s.requireLanguagePermission(c, reviewGateFor(outcome), req.TargetLocale); err != nil {
		return err
	}

	ctx := c.Request().Context()
	proj, err := s.requestProject(c)
	if err != nil {
		return err
	}
	stored, err := s.ContentStore.GetBlocks(ctx, store.BlockQuery{
		ProjectID: pid, Stream: stream, IDs: req.BlockIDs, Limit: len(req.BlockIDs),
	})
	if err != nil {
		return serverErr(c, err)
	}

	loc := model.LocaleID(req.TargetLocale)
	results := make(map[string]*BlockResult, len(req.BlockIDs))
	set := change.Set{Note: req.Comment, RequireBasis: true}
	note, _ := json.Marshal(map[string]string{"text": req.Comment})
	for _, sb := range stored {
		if sb == nil || sb.Block == nil {
			continue
		}
		bid := sb.Block.ID
		results[bid] = &BlockResult{BlockID: bid}
		set.Ops = append(set.Ops, change.Op{Kind: change.KindDecide,
			At:      change.Ref{Doc: sb.ItemName, Block: bid, Edition: model.EditionKey{Locale: loc}},
			IfMatch: store.TargetRevision(sb, loc), Basis: req.SourceRevisions[bid],
			Body: &change.Decide{Outcome: outcome}})
		if req.Comment != "" {
			set.Ops = append(set.Ops, change.Op{Kind: change.KindAnnotate,
				At:   change.Ref{Doc: sb.ItemName, Block: bid},
				Body: &change.Annotate{Type: noteAnnotation, Value: note}})
		}
	}

	wsID, _ := c.Get("workspace_id").(string)
	sc := s.newStreamChange(ctx, c, proj, stream, wsID, c.Param("ws"), requestSender(c))
	// One authorship query for the whole selection: the separation-of-duties
	// gate then costs nothing per block.
	if sc.decide.sod, err = s.newReviewSoD(ctx, c, pid, stream, req.BlockIDs, []string{req.TargetLocale}); err != nil {
		return gateErr(c, err)
	}
	res, applied, refused, err := sc.applyEach(ctx, set, change.Actor{Kind: change.ActorPerson, Name: sc.sender.userID})
	if err != nil {
		return serverErr(c, err)
	}
	if res != nil && res.Status == change.SetRefused && changes.Busy(res) != nil {
		return serverErr(c, store.ErrStreamBusy)
	}
	for _, r := range refused {
		if br := results[r.Block]; br != nil {
			br.Error = "the server could not apply the change to this block"
			if r.Error != nil {
				br.Error, br.Code, br.Subcode = r.Error.Message, r.Error.Code, r.Error.Subcode
			}
		}
	}
	if res != nil && res.Status != change.SetRefused {
		for i, op := range res.Ops {
			if applied[i].Kind != change.KindDecide || op.At == nil {
				continue
			}
			br := results[applied[i].At.Block]
			if br == nil || br.Error != "" {
				continue
			}
			if op.Status == change.OpRefused {
				if op.Error != nil {
					br.Error, br.Code, br.Subcode = op.Error.Message, op.Error.Code, op.Error.Subcode
				}
				continue
			}
			br.OK = true
			if op.Before != model.AbsentRevision {
				br.Status = string(landsOn)
			}
		}
	}

	out := BulkReviewResponse{Results: make([]BlockResult, 0, len(req.BlockIDs)), ReviewCompleted: sc.completed}
	for _, bid := range req.BlockIDs {
		br := results[bid]
		if br == nil {
			br = &BlockResult{BlockID: bid, Error: "block not found"}
		}
		if !br.OK && br.Error == "" {
			br.Error = "the server could not apply the change to this block"
		}
		if br.OK {
			out.Succeeded++
		} else {
			out.Failed++
		}
		out.Results = append(out.Results, *br)
	}
	return c.JSON(http.StatusOK, out)
}

// canonicalTargetLocale rewrites a request's target locale in the one
// spelling the stored editions, the decisions record and the
// separation-of-duties gate key it by, so "FR" and "fr" name one language.
// A locale that does not parse is refused.
func canonicalTargetLocale(locale *string) error {
	canonical, err := model.CanonicalLocale(*locale)
	if err != nil {
		return fmt.Errorf("target_locale %q is not a language tag", *locale)
	}
	*locale = string(canonical)
	return nil
}
