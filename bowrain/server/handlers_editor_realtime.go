package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// reviewRecords is what a review of one translation files: the decision
// record, with the decider's identity, the time and the revision of the
// translation it blesses, and the draft mark a rejection clears. sb is the
// block as the review leaves it and prev the decision on record. It files
// nothing when the same decision already stands and the review moved no rung.
//
// A verdict that is not an approval carries the record's existing basis
// forward, so the record read here is the one the review replaces.
func (l *reviewLedger) reviewRecords(sb *venue.StoredBlock, prev *venue.UnitDecision, status model.TargetStatus, req ReviewBlockRequest, governing string, moved bool) platstore.BlockReview {
	if l == nil || sb.SourceID == "" {
		return platstore.BlockReview{}
	}
	carried := prev
	if req.Reviewed {
		// An approval re-stamps the basis; see unitDecisionFor.
		carried = nil
	}
	next := unitDecisionFor(sb, req.TargetLocale, status, req.Reviewed, l.decider, governing, carried)
	next.Note, next.Reasons = req.Note, req.Reasons
	// A decision that moved the rung is always recorded; one that moved
	// nothing is recorded unless it is already on record.
	if !moved && decisionStands(prev, next) {
		return platstore.BlockReview{}
	}
	review := platstore.BlockReview{Decisions: []venue.UnitDecision{next}}
	// The draft mark says the platform has already drafted the unit against
	// the source the block holds now, so a stale unit waits for a reviewer
	// rather than being drafted on every pass. A rejection asks for a fresh
	// draft, so the mark goes with it.
	if status == model.TargetStatusDraft && sb.ItemName != "" && !restatesRejection(prev, next) {
		review.ClearDrafts = []platstore.DraftBasis{{ItemName: sb.ItemName, Unit: sb.SourceID, Variant: req.TargetLocale}}
	}
	return review
}

// restatesRejection reports whether next rejects the same draft prev already
// rejected, with an edited note or other reasons. It judges no new draft, so
// it asks for none: the unit keeps its draft mark, and the next draft it is
// owed reads the note as it stands then.
func restatesRejection(prev *venue.UnitDecision, next venue.UnitDecision) bool {
	return prev != nil && prev.ReviewState == venue.ReviewStateRejected &&
		next.ReviewState == venue.ReviewStateRejected && prev.Revision != "" && prev.Revision == next.Revision
}

// decisionStands reports whether the ledger already holds next: the same
// verdict on the same pairing of translation and source, by the same person,
// with the same note and reasons, recorded from the same agent host. Only
// then is a decision nothing new; a rejection with other reasons, or the same
// verdict by someone else, is a decision of its own. A stored note a released
// client wrote is read the way the store reads it (venue.SplitNote).
func decisionStands(prev *venue.UnitDecision, next venue.UnitDecision) bool {
	if prev == nil {
		return false
	}
	was, now := venue.SplitNote(*prev), venue.SplitNote(next)
	return prev.ReviewState == next.ReviewState && prev.Status == next.Status &&
		prev.Revision == next.Revision && prev.Basis == next.Basis && prev.DecidedBy == next.DecidedBy &&
		was.Note == now.Note && was.AgentHost == now.AgentHost && venue.SameReasons(*prev, next)
}

// ReviewBlockRequest is one review decision on one block's translation for one
// locale, as the change service's decide operation applies it
// (streamDecisions): Reviewed lands the translation on established; otherwise
// Status "draft" is a rejection, which re-enters the work queue, and empty or
// "translated" withdraws an approval. BaseRevision is the revision of the
// translation the decision was made on; the decision is refused when the
// translation has moved since.
type ReviewBlockRequest struct {
	TargetLocale string
	ItemName     string
	Reviewed     bool
	Status       string
	BaseRevision string
	// Note and Reasons are what the person wrote and chose with the
	// decision. The ledger keeps them with it, whatever rung the target
	// held.
	Note    string
	Reasons []string
}

// legacyTranslationStatusProperty is the pre-per-locale review flag: a
// block-global property an earlier review route wrote. Review state lives on
// the per-locale Edition.Status, but blocks written before the change still
// carry it, so a withdrawal clears it when there is no target to demote.
const legacyTranslationStatusProperty = "translation-status"

// reviewFault is the refusal of one decision with the HTTP status its cause
// maps to; decisionRefusal turns it into the change contract's code.
type reviewFault struct {
	code int
	msg  string
}

func (e reviewFault) Error() string { return e.msg }

// blockReviewInput is one block's review, as a decide operation poses it
// (streamDecisions). MayUndo is called before a decision takes back one of a
// reviewer that stands (standingDecision), and Vet, the separation-of-duties
// gate, before an approval that promotes a target; each answers with an error
// that refuses the decision. Both questions are asked before anything is
// written too, and MayUndo again on the decision the write finds, which can be
// a later one.
type blockReviewInput struct {
	ProjectID string
	Stream    string
	BlockID   string
	// Read is the block as the change service read it. The context an approval
	// is made under is resolved from it before the write begins, since the
	// write holds a database connection.
	Read     *venue.StoredBlock
	Request  ReviewBlockRequest
	DemoteTo model.TargetStatus
	// PromoteTo is the rung an approving call lands on. Empty means
	// established, the only rung a person's approval reaches.
	PromoteTo model.TargetStatus
	MayUndo   func(standing string) error
	Vet       func(blockID, locale string) error
	// Ledger is the decision ledger the review files its record in, shared by
	// a pass of many decisions. Nil files none.
	Ledger *reviewLedger
	// Audit, when set, is the audit event of a decision that moves the
	// target from one rung to another, or false for none. It is staged on
	// the block write (bowrain/auditoutbox), so the record commits with the
	// rung it records, and published once the write has committed. The
	// record follows the rung: a change set that refuses a later operation
	// keeps the rung this one moved, and its record.
	Audit func(from, to model.TargetStatus) (auditEvent, bool)
}

// blockReviewOutcome reports what the review did to one block.
type blockReviewOutcome struct {
	// HadTarget is false when the locale had no target at all: an
	// un-review with nothing to demote.
	HadTarget bool
	// From is the rung the target held before the call, for the audit trail.
	From model.TargetStatus
	// Status is the rung the target now holds.
	Status model.TargetStatus
	// Approval is true when the call moved the target UP to reviewed or above
	// from below it: the signal the governed review continuation keys on, so an
	// idempotent re-approve advances nothing and neither does signing off a
	// target that was already reviewed.
	Approval bool
	// Audited is true when the decision's audit event was staged on the
	// block write and published (blockReviewInput.Audit).
	Audited bool
	// Changed is false when the call moved no rung: a re-approve of an
	// established target, a rejection of a target already in draft, or an
	// un-review with nothing to demote.
	Changed bool
	// Recorded is true when the decision ledger took a new decision. A
	// decision that moved no rung is still recorded, with its note and
	// reasons, unless the same person's same decision already stands.
	Recorded bool
}

// applyBlockReview moves one block's target for one locale to the requested
// rung: the status transition, the demotion rules, the decision record and the
// change event. The status and the record land in one write, or neither does. It is the whole of the review semantics: every decide
// operation a stream applies goes through it (streamDecisions). The caller
// owns the dashboard-cache invalidation and the review-loop continuation,
// which are per change set rather than per block.
func (s *Server) applyBlockReview(ctx context.Context, c *echo.Context, in blockReviewInput) (blockReviewOutcome, error) {
	req := in.Request
	loc := model.LocaleID(req.TargetLocale)

	promoteTo := in.PromoteTo
	if promoteTo == "" {
		promoteTo = model.TargetStatusEstablished
	}

	reviews, ok := s.ContentStore.(platstore.BlockReviewStore)
	if !ok {
		return blockReviewOutcome{}, fmt.Errorf("the content store %T records no reviews", s.ContentStore)
	}
	governing := ""
	if req.Reviewed {
		governing = in.Ledger.governingFingerprint(ctx, in.Read, req.TargetLocale)
	}

	// The decision is made on the block as the write holds it, so the status
	// lands on the wording that was judged. out is what the decision leaves,
	// and records what it filed.
	var out blockReviewOutcome
	var records platstore.BlockReview
	clearedLegacy := false
	var audit stagedAudit
	if in.Audit != nil {
		// The batch the store's write records its audit events from. The
		// decision's event joins it once the write knows the rungs.
		ctx, _ = auditoutbox.Ensure(ctx)
	}
	judge := func(sb *venue.StoredBlock, prev *venue.UnitDecision) error {
		if err := checkBaseRevision(sb, loc, req.BaseRevision); err != nil {
			return err
		}
		target, held := sb.Block.TargetEdition(loc) // locale-only variant (tone/channel empty)
		from := model.TargetStatus(target.Status)

		var status model.TargetStatus
		if req.Reviewed {
			if !held || strings.TrimSpace(sb.Block.TargetText(loc)) == "" {
				return reviewFault{http.StatusUnprocessableEntity, fmt.Sprintf(
					"block %q has no %s translation to review: translate it first (an untranslated block falls back to source, which is not a reviewable translation)",
					in.BlockID, req.TargetLocale)}
			}
			if from == model.TargetStatusEstablished {
				// Established is the top of the ladder; approving it again
				// must not demote it. Idempotent success, keeping the rung.
				// The decision may still be new: a second person's approval,
				// or the same person's with another note.
				out = blockReviewOutcome{HadTarget: true, From: from, Status: from}
				records = in.Ledger.reviewRecords(sb, prev, from, req, governing, false)
				records.KeepBlock = true
				if len(records.Decisions) == 0 {
					return errNothingToWrite
				}
				out.Recorded = true
				return nil
			}
			// Separation of duties applies to a real promotion. A call that lands
			// on a rung the target already holds moves nothing, so there is no
			// decision to refuse: re-approving a reviewed target passes, while
			// signing one off is a fresh decision and is vetted.
			if in.Vet != nil && from.Rank() < promoteTo.Rank() {
				if err := in.Vet(in.BlockID, req.TargetLocale); err != nil {
					return err
				}
			}
			status = promoteTo
		} else {
			if !held {
				// Nothing to demote. Clear the legacy block-global flag if present so
				// a block reviewed under the old scheme can be un-reviewed at all.
				if _, ok := sb.Block.Properties[legacyTranslationStatusProperty]; !ok {
					return errNothingToWrite
				}
				delete(sb.Block.Properties, legacyTranslationStatusProperty)
				clearedLegacy = true
				return nil
			}
			if standing := standingDecision(sb, prev, loc); standing != "" {
				if err := in.MayUndo(standing); err != nil {
					return err
				}
			}
			status = in.DemoteTo
		}
		// An approval counts for the review loop: it
		// leaves the project one pending unit lighter. Signing off a target that
		// was already reviewed leaves the pending count where it was, so it does
		// not advance the loop, the same way a re-approve does not.
		approval := req.Reviewed && status.Rank() >= model.TargetStatusEstablished.Rank() &&
			from.Rank() < model.TargetStatusEstablished.Rank()
		target.Status = model.Status(status)
		sb.Block.SetTargetEdition(model.Variant(loc), target)
		out = blockReviewOutcome{HadTarget: true, From: from, Status: status, Approval: approval, Changed: from != status}
		// The review is a decision, and decisions live in the ledger as well
		// as in the status written here. The ledger is what travels to the
		// client on pull, where the same record lands in the project's
		// committed state.
		records = in.Ledger.reviewRecords(sb, prev, status, req, governing, out.Changed)
		out.Recorded = len(records.Decisions) > 0
		if in.Audit != nil && out.Changed {
			if ev, ok := in.Audit(from, status); ok {
				_, audit = s.stageAudit(ctx, c, ev)
			}
		}
		return nil
	}
	_, err := reviews.ReviewBlock(in.Ledger.reviewed(ctx), in.ProjectID, in.Stream, in.BlockID, req.TargetLocale,
		func(sb *venue.StoredBlock, prev *venue.UnitDecision) (platstore.BlockReview, error) {
			err := judge(sb, prev)
			return records, err
		})
	if err != nil {
		audit.done(err)
	}
	switch {
	case nothingToWrite(err):
		return out, nil
	case errors.Is(err, sql.ErrNoRows):
		return blockReviewOutcome{}, reviewFault{http.StatusNotFound, "block not found: " + err.Error()}
	case err != nil:
		return blockReviewOutcome{}, err
	}
	in.Ledger.promote(ctx, records.Decisions)
	if records.KeepBlock {
		return out, nil
	}
	if clearedLegacy {
		s.emitEditorBlockChange(c, in.ProjectID, in.BlockID, req.ItemName, in.Stream, "updated")
		return blockReviewOutcome{}, nil
	}

	if audit.in != nil {
		audit.done(nil)
		out.Audited = true
	}
	s.emitEditorBlockChange(c, in.ProjectID, in.BlockID, req.ItemName, in.Stream, "updated")

	return out, nil
}

// PresenceRequest reports the caller's current editing focus in a project.
type PresenceRequest struct {
	ItemName string `json:"item_name,omitempty"`
	BlockID  string `json:"block_id,omitempty"`
}

// HandleUpdatePresence records the caller's editing focus and publishes an
// "editor.presence.moved" event to the bus. The change relay fans it out to
// every watcher subscribed to the project over the /:ws/events SSE stream. Real
// per-cursor presence is rendered from the Yjs awareness channel; this endpoint
// carries the coarse "who is looking at which item/block" signal used by the
// backend-mediated presence indicators.
//
// POST /:ws/:id/presence { "item_name": "file.html", "block_id": "b-1" }
func (s *Server) HandleUpdatePresence(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.EventBus == nil {
		return c.NoContent(http.StatusNoContent) // presence is best-effort
	}

	pid := projectParam(c)
	var req PresenceRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	userID, _ := c.Get("user_id").(string)
	userName, _ := c.Get("name").(string)
	avatarURL := ""
	if s.AuthStore != nil && userID != "" {
		if u, err := s.AuthStore.GetUser(c.Request().Context(), userID); err == nil && u != nil {
			avatarURL = u.AvatarURL
		}
	}

	s.EventBus.Publish(platev.Event{
		ID:        id.New(),
		Type:      platev.EventType("editor.presence.moved"),
		Source:    "editor-rest",
		ProjectID: pid,
		Actor:     userID,
		Data: map[string]string{
			"event_kind": "presence",
			"user_id":    userID,
			"user_name":  userName,
			"avatar_url": avatarURL,
			"item_name":  req.ItemName,
			"block_id":   req.BlockID,
		},
		Timestamp: time.Now(),
	})
	return c.NoContent(http.StatusNoContent)
}

// emitEditorBlockChange publishes an editor.block.<changeType> event of the
// caller's change so watchers refresh the affected block.
func (s *Server) emitEditorBlockChange(c *echo.Context, projectID, blockID, itemName, stream, changeType string) {
	userName, _ := c.Get("name").(string)
	userID, _ := c.Get("user_id").(string)
	ev := editorBlockChange(projectID, blockID, itemName, stream, changeType, userID, userName)
	meta := requestMeta(c)
	ev.RequestID, ev.IP, ev.UserAgent = meta.RequestID, meta.IP, meta.UserAgent
	s.publishEditorBlockChange(ev)
}

// publishEditorBlockChange publishes an editorBlockChange, also for a caller
// without a request (the review re-check runs off the event bus).
func (s *Server) publishEditorBlockChange(ev platev.Event) {
	if s.EventBus != nil {
		s.EventBus.Publish(ev)
	}
}

// editorBlockChange is the "editor.block.<changeType>" event that has watchers
// refresh a block. actorName is the human display name, and empty for a system
// actor.
func editorBlockChange(projectID, blockID, itemName, stream, changeType, actor, actorName string) platev.Event {
	return platev.Event{
		ID:        id.New(),
		Type:      platev.EventType("editor.block." + changeType),
		Source:    "editor-rest",
		ProjectID: projectID,
		Actor:     actor,
		Data: map[string]string{
			"block_id":    blockID,
			"item_name":   itemName,
			"stream":      stream,
			"change_type": changeType,
			"changed_by":  actorName,
		},
		Timestamp: time.Now(),
	}
}
