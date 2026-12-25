package server

import (
	"cmp"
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

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// registerChangesetRoutes registers the change-set half of the brand
// knowledge-graph REST API (AD-021) on the workspace content group: the
// /:ws/changesets collection and its op/review/pilot lifecycle. A change-set is
// the governed path into the graph. Ordinary edits land directly through the
// concept routes. A governed change (banning or promoting a term, deleting a
// concept, a REPLACED_BY relation, any voice rule) goes through a reviewed
// change-set, which this surface drafts, submits, reviews, merges, pilots and
// previews (blast radius).
//
// Permissions follow the data-model note: reads gate on viewing the workspace
// (view_content) and what the change-set names (changeSetsInView); drafting and
// editing a change-set, its ops, and its pilots gate on manage_terms; authoring
// a voice op additionally requires
// manage_voice. Approving, rejecting and merging a governed change-set require
// manage_voice and separation of duties (the reviewer must not be the
// change-set's author). It reuses s.knowledgeEngineFor (blast radius,
// merge, pilots), s.publishKnowledgeEvents (event-bus + audit chain), and
// s.KnowledgeStore (the governance store) from the concept stage.
func (s *Server) registerChangesetRoutes(g *echo.Group) {
	// Collection + single change-set.
	g.GET("/changesets", s.HandleListChangeSets)
	g.POST("/changesets", s.HandleCreateChangeSet)
	g.GET("/changesets/:id", s.HandleGetChangeSet)
	g.PATCH("/changesets/:id", s.HandleUpdateChangeSet)

	// Ops: the ordered edits a change-set accumulates while a draft.
	g.POST("/changesets/:id/ops", s.HandleAddChangeSetOp)
	g.DELETE("/changesets/:id/ops/:seq", s.HandleRemoveChangeSetOp)

	// Lifecycle: draft → in_review → approved → merged, or abandoned.
	g.POST("/changesets/:id/submit", s.HandleSubmitChangeSet)
	g.POST("/changesets/:id/approve", s.refuseTool(s.HandleApproveChangeSet))
	g.POST("/changesets/:id/reject", s.refuseTool(s.HandleRejectChangeSet))
	g.POST("/changesets/:id/merge", s.HandleMergeChangeSet)
	g.POST("/changesets/:id/abandon", s.HandleAbandonChangeSet)

	// Blast radius (preview) and pilots (stream-scoped shadows of the draft).
	g.GET("/changesets/:id/blast-radius", s.HandleChangeSetBlastRadius)
	g.POST("/changesets/:id/pilots", s.HandleStartPilot)
	g.DELETE("/changesets/:id/pilots/:project/:stream", s.HandleStopPilot)
	g.GET("/changesets/:id/pilots/:project/:stream/findings", s.HandleTrialFindings)
}

// ---------------------------------------------------------------------------
// Request/response DTOs
// ---------------------------------------------------------------------------

// CreateChangeSetRequest opens a new change-set in the draft status.
type CreateChangeSetRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Origin marks an automated proposal. Its author has one open change-set
	// per origin at a time (HandleSubmitChangeSet). The origins the server
	// sets itself are refused (knowledge.ReservedOrigin).
	Origin string `json:"origin,omitempty"`
}

// UpdateChangeSetRequest patches a draft change-set's header fields. Nil
// pointers leave a field unchanged.
type UpdateChangeSetRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

// AddChangeSetOpRequest appends one ordered op to a draft change-set. Op selects
// the operation; Payload is the op-specific JSON validated by knowledge.ValidateOp;
// BaseRev optionally pins the op to the concept revision it was authored against
// for stale-draft conflict detection at merge.
type AddChangeSetOpRequest struct {
	Op      knowledge.OpType `json:"op"`
	Payload json.RawMessage  `json:"payload"`
	BaseRev int64            `json:"base_rev,omitempty"`
}

// ReviewRequest carries an optional reviewer comment on approve/reject.
type ReviewRequest struct {
	Comment string `json:"comment,omitempty"`
	// Shown are the digests of the log releases the reviewer read, in any order.
	// An approval of a change-set that holds one names them, and holds for
	// exactly what they say.
	Shown []string `json:"shown,omitempty"`
}

// StartPilotRequest binds a change-set to a project's content stream as a pilot.
type StartPilotRequest struct {
	ProjectID string `json:"project_id"`
	Stream    string `json:"stream"`
}

// ChangeSetDetailResponse is a change-set with its ops, reviews, and pilots, plus
// whether it carries any governed op (which determines whether it needs an
// approval before merge).
type ChangeSetDetailResponse struct {
	*knowledge.ChangeSet
	Governed bool                         `json:"governed"`
	Ops      []*knowledge.ChangeSetOp     `json:"ops"`
	Reviews  []*knowledge.ChangeSetReview `json:"reviews"`
	Pilots   []*knowledge.Pilot           `json:"pilots"`
	// SoloReview is the capability signal, not a record: true when the caller
	// is this change-set's author and the workspace has nobody else who could
	// review it, so a verdict from them would be admitted on the "solo_owner"
	// basis. It is computed per request rather than stored: it is a fact about
	// the workspace right now, and it stops being true the moment a second
	// reviewer joins. What was actually admitted, and under which rule, is on
	// each review's basis.
	SoloReview bool `json:"solo_review"`
	// Split names the terms of the caller's own change-set that another member
	// may approve the edits of, while no member may approve all of it.
	Split *changeSplit `json:"split,omitempty"`
	// Approval is who approves the change-set, while it waits for that.
	Approval *changeSetApproval `json:"approval,omitempty"`
	// MayWithdraw reports that the caller may abandon the change-set, while it
	// is open (Server.mayAbandon).
	MayWithdraw bool `json:"may_withdraw"`
	// ConceptNames is a term of each concept the ops act on, by the concept's
	// id, so that a reader sees a word and no id.
	ConceptNames map[string]string `json:"concept_names,omitempty"`
	// Affected are the first texts the change-set changes what the checks say
	// about, in the projects the caller may view. They are looked up when it is
	// submitted, so a draft has none.
	Affected []knowledge.AffectedPlace `json:"affected"`
}

// maxChangeNames is the most concepts of one change-set that are named.
const maxChangeNames = 200

// changeConceptNames names the concepts the ops act on. A concept that a
// concept.create op makes is in that op. One that is gone, or that is limited
// to projects visible does not report true for, has no name.
func (s *Server) changeConceptNames(ctx context.Context, wsSlug string, ops []*knowledge.ChangeSetOp, visible func(projectID string) bool) (map[string]string, error) {
	var ids []string
	for _, op := range ops {
		var on struct {
			ConceptID string                     `json:"concept_id"`
			Relation  *termtypes.ConceptRelation `json:"relation"`
			Replaces  *termtypes.ConceptRelation `json:"replaces"`
			// What a log.release changes. An entry with no text of its own can
			// be about a concept.
			Changes []knowledge.LogReleaseChange `json:"changes"`
		}
		if json.Unmarshal(op.Payload, &on) != nil {
			continue
		}
		ids = append(ids, on.ConceptID)
		for _, r := range []*termtypes.ConceptRelation{on.Relation, on.Replaces} {
			if r != nil {
				ids = append(ids, r.SourceID, r.TargetID)
			}
		}
		for _, ch := range on.Changes {
			if ch.Text == "" {
				ids = append(ids, ch.ID)
			}
			if ch.Kind == string(admission.RuleReplacedBy) {
				ids = append(ids, admission.ReplacementEnds(cmp.Or(ch.After, ch.Before))...)
			}
		}
	}
	slices.Sort(ids)
	ids = slices.DeleteFunc(slices.Compact(ids), func(id string) bool { return id == "" })
	if len(ids) == 0 {
		return nil, nil
	}
	tb, err := s.wsStores.getTerms(ctx, wsSlug)
	if err != nil {
		return nil, err
	}
	view := termscope.VisibleStoreView(tb, visible)
	names := map[string]string{}
	for _, id := range ids[:min(len(ids), maxChangeNames)] {
		cp, ok, err := view.GetConcept(ctx, id)
		if err != nil {
			return nil, err
		}
		if ok && len(cp.Terms) > 0 {
			names[id] = cp.Terms[0].Text
		}
	}
	return names, nil
}

// ---------------------------------------------------------------------------
// Collection + single change-set
// ---------------------------------------------------------------------------

// HandleListChangeSets lists the workspace's change-sets, newest first, optionally
// filtered to a single status. Each carries ops_count, the number of edits it
// holds, counted in the list query, so a caller never reads a change-set's
// detail to say "N changes".
func (s *Server) HandleListChangeSets(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	status := knowledge.ChangeSetStatus(c.QueryParam("status"))
	if status != "" && !status.IsValid() {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("unknown status of a change: %q", status)})
	}
	sets, err := s.KnowledgeStore.ListChangeSetSummaries(c.Request().Context(), wsID, status)
	if err != nil {
		return serverErr(c, err)
	}
	held := make([]*knowledge.ChangeSet, len(sets))
	for i, set := range sets {
		held[i] = set.ChangeSet
	}
	inView, err := s.changeSetsInView(c, held)
	if err != nil {
		return err
	}
	listed := make([]*knowledge.ChangeSetSummary, 0, len(sets))
	for _, set := range sets {
		if inView(set.ID) {
			listed = append(listed, set)
		}
	}
	return c.JSON(http.StatusOK, listed)
}

// HandleCreateChangeSet opens a new draft change-set and announces it.
func (s *Server) HandleCreateChangeSet(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	// The author, which is the machine when the loop pushed this. See
	// authorIdentity in changeset_governance.go.
	actor := authorIdentity(c)

	var req CreateChangeSetRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if strings.TrimSpace(req.Name) == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "name is required"})
	}

	cs := &knowledge.ChangeSet{
		WorkspaceID: wsID,
		Name:        req.Name,
		Description: req.Description,
		Status:      knowledge.ChangeSetDraft,
		Origin:      strings.TrimSpace(req.Origin),
		CreatedBy:   actor,
	}
	err := s.KnowledgeStore.CreateChangeSet(c.Request().Context(), cs)
	if errors.Is(err, knowledge.ErrReservedOrigin) {
		if cs.Origin == knowledge.LegacyPushOrigin {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: outdatedPushPlugin})
		}
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err != nil {
		return serverErr(c, err)
	}

	ev := changesetEvent(knowledge.EventChangeSetCreated, wsID, cs.ID, actor)
	ev.OnBehalfOf = onBehalfOf(c)
	s.publishKnowledgeEvents(c, []knowledge.MergeEvent{ev})
	return c.JSON(http.StatusCreated, cs)
}

// outdatedPushPlugin answers a bowrain plugin that opens its proposal itself,
// under the origin every push once shared, as 1.3.0 does.
const outdatedPushPlugin = "this version of the bowrain plugin cannot propose terms to this server; upgrade kapi and the bowrain plugin, then push again"

// HandleGetChangeSet returns a change-set with its ops, its reviews, and its
// pilots in the projects the caller may view.
func (s *Server) HandleGetChangeSet(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()

	cs, affected, resp := s.changeSetWithPlaces(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}
	opPtrs, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
	if err != nil {
		return serverErr(c, err)
	}
	reviews, err := s.KnowledgeStore.ListReviews(ctx, wsID, cs.ID)
	if err != nil {
		return serverErr(c, err)
	}
	pilots, err := s.KnowledgeStore.ListPilots(ctx, wsID, cs.ID)
	if err != nil {
		return serverErr(c, err)
	}
	governed, _ := knowledge.ChangeSetIsGoverned(changeSetOpValues(opPtrs))

	if opPtrs == nil {
		opPtrs = []*knowledge.ChangeSetOp{}
	}
	if reviews == nil {
		reviews = []*knowledge.ChangeSetReview{}
	}
	v, err := s.listInView(c)
	if err != nil {
		return err
	}
	shown := make([]*knowledge.Pilot, 0, len(pilots))
	for _, p := range pilots {
		if v.has(p.ProjectID) {
			shown = append(shown, p)
		}
	}
	viewer, _ := c.Get("user_id").(string)
	also, err := s.releaseAuthors(ctx, *cs, changeSetOpValues(opPtrs))
	if err != nil {
		return serverErr(c, err)
	}
	inView := s.viewableProjects(c)
	names, err := s.changeConceptNames(ctx, c.Param("ws"), opPtrs, inView)
	if err != nil {
		return serverErr(c, err)
	}
	var approval *changeSetApproval
	if cs.Status == knowledge.ChangeSetInReview {
		edits, err := s.editsNow(ctx, wsID, changeSetOpValues(opPtrs))
		if err != nil {
			return serverErr(c, err)
		}
		may, err := s.mayMake(ctx, nil, s.termDeciderOf(c, wsID), edits)
		if err != nil {
			return serverErr(c, err)
		}
		if approval, err = s.approvalOf(ctx, wsID, wholeOf(may[0]), inView); err != nil {
			return serverErr(c, err)
		}
	}
	mayWithdraw, err := s.mayAbandon(c, wsID, cs, changeSetOpValues(opPtrs))
	if err != nil {
		return serverErr(c, err)
	}
	alone, others := s.soloReviewOverride(ctx, wsID, viewer, cs, changeSetOpValues(opPtrs), also...)
	var split *changeSplit
	if governed && (cs.Status == knowledge.ChangeSetDraft || cs.Status == knowledge.ChangeSetInReview) {
		if split, err = s.splitOf(ctx, wsID, others, inView); err != nil {
			return serverErr(c, err)
		}
	}
	return c.JSON(http.StatusOK, ChangeSetDetailResponse{
		ChangeSet:    cs,
		Governed:     governed,
		Ops:          opPtrs,
		Reviews:      reviews,
		Pilots:       shown,
		ConceptNames: names,
		Affected:     affected,
		Approval:     approval,
		MayWithdraw:  mayWithdraw,
		SoloReview:   alone,
		Split:        split,
	})
}

// HandleUpdateChangeSet patches a draft change-set's name and description.
func (s *Server) HandleUpdateChangeSet(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)

	cs, resp := s.getChangeSetOr404(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}
	if cs.Status != knowledge.ChangeSetDraft {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: fmt.Sprintf("a change can be edited while it is a draft only (it is %q)", cs.Status)})
	}

	var req UpdateChangeSetRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Name != nil {
		if strings.TrimSpace(*req.Name) == "" {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "name cannot be empty"})
		}
		cs.Name = *req.Name
	}
	if req.Description != nil {
		cs.Description = *req.Description
	}
	if err := s.KnowledgeStore.UpdateChangeSet(c.Request().Context(), cs); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, cs)
}

// ---------------------------------------------------------------------------
// Ops
// ---------------------------------------------------------------------------

// HandleAddChangeSetOp appends one validated op to a draft change-set. A
// voice op (voice.rule.add/remove) is a governed brand edit and so
// additionally requires manage_voice to author.
func (s *Server) HandleAddChangeSetOp(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	// An op is authored by whoever authored the change-set it lands in, so a
	// machine push records the machine here too.
	actor := authorIdentity(c)

	cs, resp := s.getChangeSetOr404(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}
	if cs.Status != knowledge.ChangeSetDraft {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: fmt.Sprintf("edits can be added to a change while it is a draft only (it is %q)", cs.Status)})
	}

	var req AddChangeSetOpRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	op := knowledge.ChangeSetOp{
		WorkspaceID: wsID,
		ChangesetID: cs.ID,
		Op:          req.Op,
		Payload:     req.Payload,
		BaseRev:     req.BaseRev,
		CreatedBy:   actor,
	}
	if err := knowledge.ValidateOp(op); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if err := s.requireOpInView(c, cs, &op); err != nil {
		return err
	}
	if err := s.pinDeleteRevision(c.Request().Context(), c.Param("ws"), &op); err != nil {
		return refusedOr(c, http.StatusConflict, err)
	}
	if err := s.KnowledgeStore.AppendOp(c.Request().Context(), &op); err != nil {
		return refusedOr(c, http.StatusConflict, err)
	}
	return c.JSON(http.StatusCreated, &op)
}

// HandleRemoveChangeSetOp removes an op from a draft change-set by its sequence.
func (s *Server) HandleRemoveChangeSetOp(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)

	cs, resp := s.getChangeSetOr404(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}
	if cs.Status != knowledge.ChangeSetDraft {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: fmt.Sprintf("edits can be removed from a change while it is a draft only (it is %q)", cs.Status)})
	}
	seq, err := strconv.ParseInt(c.Param("seq"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "seq must be an integer"})
	}
	if err := s.KnowledgeStore.RemoveOp(c.Request().Context(), wsID, cs.ID, seq); err != nil {
		if noSuch(err) {
			return notFoundOr(c, err, "change-set op")
		}
		return refusedOr(c, http.StatusConflict, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Lifecycle
// ---------------------------------------------------------------------------

// HandleSubmitChangeSet moves a draft change-set into review. An empty change-set
// cannot be submitted. The owner of a workspace where nobody else may approve
// it decides it by sending it, so it is merged at once (mergeAlone).
func (s *Server) HandleSubmitChangeSet(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)
	ctx := c.Request().Context()

	cs, resp := s.getChangeSetOr404(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}
	if cs.Status != knowledge.ChangeSetDraft {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: fmt.Sprintf("only a draft can be sent for review (this change is %q)", cs.Status)})
	}
	ops, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
	if err != nil {
		return serverErr(c, err)
	}
	if len(ops) == 0 {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "a change with no edits cannot be sent for review"})
	}

	// Reject a proposal if workspace terms have changed since the client last
	// pulled them. The submitted operations describe a diff against that baseline;
	// reviewing them against a newer state could approve unintended changes.
	if err := s.assertTermsRef(c, c.Param("ws")); err != nil {
		if resp, ok := governanceConflict(c, err); ok {
			return resp
		}
		return serverErr(c, err)
	}
	var tb knowledge.ConceptStore
	if cs.Origin != "" && s.wsStores != nil {
		tb, err = s.wsStores.getTerms(ctx, c.Param("ws"))
		if err != nil {
			return serverErrStatus(c, http.StatusServiceUnavailable, err)
		}
	}
	engine := knowledge.NewEngine(nil, tb, s.KnowledgeStore)
	res, err := engine.SubmitChangeSet(ctx, cs, ops)
	if errors.Is(err, knowledge.ErrSubmitRefused) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
	}
	if err != nil {
		return serverErr(c, err)
	}
	s.publishKnowledgeEvents(c, res.RetirementEvents(actor, ""))
	for _, prior := range res.Superseded {
		s.closeChangeSetReviewTasks(ctx, wsID, prior, actor)
	}
	if res.Unchanged {
		return s.refreshedChangeSet(c, wsID, res.ID)
	}

	s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
		changesetEvent(knowledge.EventChangeSetSubmitted, wsID, cs.ID, actor),
	})

	if settled, err := s.mergeAlone(c, wsID, cs, ops); err != nil {
		return err
	} else if settled {
		return s.refreshedChangeSet(c, wsID, cs.ID)
	}

	// Summon the reviewers. The event bus above reaches the audit chain and
	// nothing a person looks at, so without this a change-set pushed from the
	// CLI sits in review discoverable only by its id. See changeset_summons.go.
	governed, _ := knowledge.ChangeSetIsGoverned(changeSetOpValues(ops))
	s.summonChangeSetReviewers(c, cs, len(ops), governed)

	// Compute the blast radius once, here, off the request: every reviewer's
	// dashboard then reads a stored summary instead of re-walking every block.
	wsSlug := c.Param("ws")
	s.goContained(context.WithoutCancel(ctx), "change set impact", func(ctx context.Context) {
		s.recordChangeSetImpact(ctx, wsSlug, wsID, cs.ID)
	})

	return s.refreshedChangeSet(c, wsID, cs.ID)
}

// HandleApproveChangeSet records an approval and moves an in-review change-set to
// approved. Separation of duties: the approver must not be the change-set's
// author, unless they are the workspace's sole eligible reviewer (see
// recordChangeSetReview).
func (s *Server) HandleApproveChangeSet(c *echo.Context) error {
	return s.recordChangeSetReview(c, knowledge.VerdictApprove)
}

// HandleRejectChangeSet records a rejection and reopens an in-review change-set
// as a draft. Separation of duties: the reviewer must not be the author, unless
// they are the workspace's sole eligible reviewer (see recordChangeSetReview).
func (s *Server) HandleRejectChangeSet(c *echo.Context) error {
	return s.recordChangeSetReview(c, knowledge.VerdictReject)
}

// recordChangeSetReview is the shared body of approve and reject. They differ
// in the verdict recorded and the status the change-set lands in. Every rule
// around them (permission, separation of duties, the solo override, who decides
// the terms, lifecycle state, the audit event) holds identically for both.
//
// Every verdict records the basis it was admitted under. The ordinary one is
// "peer": someone other than the author reviewed. The one exception to
// separation of duties is a workspace whose author is its only member with
// review rights. There the owner may record their own verdict, with the basis
// "solo_owner" on the review row, the audit event and the merge gate. The
// check runs on every attempt, so the exception ends when a second eligible
// reviewer joins. With one who may approve some of the edits and not all, the
// answer asks the owner to split the change-set.
func (s *Server) recordChangeSetReview(c *echo.Context, verdict knowledge.ReviewVerdict) error {
	if err := s.requirePermission(c, platauth.PermManageVoice); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)
	ctx := c.Request().Context()

	cs, resp := s.getChangeSetOr404(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}

	opPtrs, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
	if err != nil {
		return serverErr(c, err)
	}
	ops := changeSetOpValues(opPtrs)

	// Self-ness is derived here and nowhere stored; the basis is what gets
	// written down. Whoever wrote any of the ops is an author too.
	also, err := s.releaseAuthors(ctx, *cs, ops)
	if err != nil {
		return serverErr(c, err)
	}
	basis := knowledge.BasisPeer
	if knowledge.AuthoredBy(*cs, ops, actor, also...) {
		alone, others := s.soloReviewOverride(ctx, wsID, actor, cs, ops, also...)
		if !alone {
			refused := ErrorResponse{Error: "you wrote this change, so another member reviews it"}
			if verdict == knowledge.VerdictApprove {
				split, err := s.splitOf(ctx, wsID, others, s.viewableProjects(c))
				if err != nil {
					return serverErr(c, err)
				}
				if split != nil {
					refused = ErrorResponse{Error: split.sentence(), Code: codeSplitChange}
				}
			}
			return c.JSON(http.StatusForbidden, refused)
		}
		basis = knowledge.BasisSoloOwner
	}
	if cs.Status != knowledge.ChangeSetInReview {
		return c.JSON(http.StatusConflict, ErrorResponse{
			Error: fmt.Sprintf("only a change that waits for approval can be %s (this one is %q)", reviewPastTense(verdict), cs.Status),
		})
	}

	var req ReviewRequest
	// The comment is optional, and Echo binds an empty body without error, so
	// checking this cannot break a caller who sent nothing. What it stops is a
	// body that was sent and did not parse silently becoming an empty comment
	// on a governed approval, which is a record of a review nobody wrote.
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	releases, err := knowledge.LogReleases(ops)
	if err != nil {
		return serverErr(c, err)
	}
	if verdict == knowledge.VerdictApprove && len(releases) > 0 {
		if len(req.Shown) == 0 {
			return c.JSON(http.StatusPreconditionRequired, ErrorResponse{
				Error: "this app does not say what it showed of the change; update the app and refresh", Code: deckCodeUpdateApp,
			})
		}
		var digests []string
		for _, r := range releases {
			digests = append(digests, r.Digest)
		}
		if !sameSet(req.Shown, digests) {
			return s.verdictRefusal(c, wsID, errChangeSetEdited)
		}
	}
	by, err := s.withdrawsAs(c, releases)
	if err != nil {
		return err
	}
	review := &knowledge.ChangeSetReview{
		WorkspaceID: wsID,
		ChangesetID: cs.ID,
		Reviewer:    actor,
		Verdict:     verdict,
		Comment:     req.Comment,
		// Server-set, never bound from the request: no caller would choose
		// "peer" for themselves, so the basis has to be decided here.
		Basis: basis,
	}
	if err := s.reviewChangeSet(ctx, c.Param("ws"), s.termDeciderOf(c, wsID), opPtrs, review); err != nil {
		return s.verdictRefusal(c, wsID, err)
	}
	eventType := knowledge.EventChangeSetApproved
	if verdict == knowledge.VerdictReject {
		eventType = knowledge.EventChangeSetRejected
		// A rejection declines what the change-set held of a context log: it
		// stops waiting, so the author's next push proposes it again only once
		// they change it.
		if err := s.withdrawReleases(ctx, wsID, by, cs.ID, releases); err != nil {
			return serverErr(c, err)
		}
	}

	ev := changesetEvent(eventType, wsID, cs.ID, actor)
	ev.ReviewBasis = basis
	s.publishKnowledgeEvents(c, []knowledge.MergeEvent{ev})
	// A verdict ends the review either way: close the task rather than leave
	// the reviewer holding work that is decided or back with its author.
	s.closeChangeSetReviewTasks(ctx, wsID, cs.ID, actor)
	return s.refreshedChangeSet(c, wsID, cs.ID)
}

// reviewPastTense renders a verdict for the lifecycle-conflict message.
func reviewPastTense(v knowledge.ReviewVerdict) string {
	if v == knowledge.VerdictReject {
		return "rejected"
	}
	return "approved"
}

// HandleMergeChangeSet merges a change-set into the workspace graph and brand
// profiles. An ordinary change-set (no governed op) merges directly from draft by
// anyone with manage_terms; a governed change-set requires manage_voice and an
// approval from a reviewer other than its author (the engine's separation-of-duties
// gate). A stale-draft conflict aborts the merge with the per-op conflict list and
// 409; nothing is applied. Nor is anything when the change-set edits a term the
// merging member does not decide (errMergeSuggests, 403).
func (s *Server) HandleMergeChangeSet(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()

	cs, resp := s.getChangeSetOr404(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}
	opPtrs, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
	if err != nil {
		return serverErr(c, err)
	}
	governed, err := knowledge.ChangeSetIsGoverned(changeSetOpValues(opPtrs))
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	// A governed change-set is a brand action; escalate the permission gate.
	if governed {
		if err := s.requirePermission(c, platauth.PermManageVoice); err != nil {
			return err
		}
	}

	releases, err := knowledge.LogReleases(changeSetOpValues(opPtrs))
	if err != nil {
		return serverErr(c, err)
	}

	// The merge gate (status, approval, separation of duties) is checked
	// before anything is written: a change-set it refuses releases nothing.
	also, err := s.releaseAuthors(ctx, *cs, changeSetOpValues(opPtrs))
	if err != nil {
		return serverErr(c, err)
	}
	if err := knowledge.MergeGate(ctx, s.KnowledgeStore, wsID, *cs, also...); err != nil {
		if errors.Is(err, knowledge.ErrNotMergeable) {
			return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
		}
		return serverErr(c, err)
	}

	res, err := s.mergeApproved(c, wsID, cs, opPtrs, governed, releases)
	if errors.Is(err, errApprovalLapsed) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error(), Code: codeApprovalLapsed})
	}
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, res)
}

// mergeAlone approves and merges a change-set that was just sent for review, when
// its author decides it without another member: a person, not a tool, wrote each
// of its edits and may review them, owns the workspace, and nobody else may
// approve one of them (soloReviewOverride). The merge asks that again under the
// workspace's lock (approvalStands). The approval records why it counts
// (knowledge.BasisSoloOwner).
//
// It reports true once the change-set is settled, merged or waiting for the
// member who may approve it since, and false when it waits for a reviewer. When
// the merge fails it has answered the request, and the caller returns its error.
func (s *Server) mergeAlone(c *echo.Context, wsID string, cs *knowledge.ChangeSet, opPtrs []*knowledge.ChangeSetOp) (bool, error) {
	ctx := c.Request().Context()
	actor := requestActorOf(c)
	ops := changeSetOpValues(opPtrs)
	if actor.UserID == "" || actor.isTool() || cs.CreatedBy != actor.UserID ||
		slices.ContainsFunc(ops, func(op knowledge.ChangeSetOp) bool { return op.CreatedBy != actor.UserID }) {
		return false, nil
	}
	// A change-set that releases what a push holds was sent with the push, and
	// nobody approves one that cannot be read.
	releases, unread := knowledge.LogReleases(ops)
	governed, unknown := knowledge.ChangeSetIsGoverned(ops)
	if len(releases) > 0 || unread != nil || unknown != nil {
		return false, nil
	}
	decider := s.termDeciderOf(c, wsID)
	if reviews, err := decider.reviews(); err != nil {
		return false, answered(serverErr(c, err))
	} else if !reviews {
		return false, nil
	}
	if alone, _ := s.soloReviewOverride(ctx, wsID, actor.UserID, cs, ops); !alone {
		return false, nil
	}
	err := s.reviewChangeSet(ctx, c.Param("ws"), decider, opPtrs, &knowledge.ChangeSetReview{
		WorkspaceID: wsID, ChangesetID: cs.ID, Reviewer: actor.UserID,
		Verdict: knowledge.VerdictApprove, Basis: knowledge.BasisSoloOwner,
	})
	if _, other := errors.AsType[*approvesOther](err); other || errors.Is(err, errChangeSetUnread) {
		// The token of the request reaches less than its owner, or nobody can
		// read what the change-set does.
		return false, nil
	}
	if err != nil {
		return false, answered(s.verdictRefusal(c, wsID, err))
	}
	ev := changesetEvent(knowledge.EventChangeSetApproved, wsID, cs.ID, actor.UserID)
	ev.ReviewBasis = knowledge.BasisSoloOwner
	s.publishKnowledgeEvents(c, []knowledge.MergeEvent{ev})

	approved, err := s.KnowledgeStore.GetChangeSet(ctx, wsID, cs.ID)
	if err != nil {
		return false, answered(serverErr(c, err))
	}
	if _, err := s.mergeApproved(c, wsID, approved, opPtrs, governed, nil); err != nil && !errors.Is(err, errApprovalLapsed) {
		return false, err
	}
	return true, nil
}

// mergeApproved merges a change-set that the merge gate let through, for the
// member of the request, and announces it. One whose approval counts no more
// waits for another, and the error is errApprovalLapsed. After any other failure
// it has answered the request, and the caller returns its error.
func (s *Server) mergeApproved(c *echo.Context, wsID string, cs *knowledge.ChangeSet, opPtrs []*knowledge.ChangeSetOp, governed bool, releases []knowledge.LogReleasePayload) (*knowledge.MergeResult, error) {
	ctx := c.Request().Context()
	actor, _ := c.Get("user_id").(string)
	cs.MergedBy = actor
	mergeCtx := ctx
	p, err := s.admissionPrincipal(c, "")
	if err != nil {
		return nil, answered(serverErr(c, err))
	}
	if _, ok := principalOf(c); ok {
		// Each edit is judged in every project its terms apply in.
		if p, err = s.withLogProjects(c, p); err != nil {
			return nil, err
		}
		mergeCtx = principal.WithContext(ctx, p)
	}
	approval, err := s.approvalOn(ctx, wsID, *cs, opPtrs, governed)
	if err != nil {
		return nil, answered(serverErr(c, err))
	}
	res, released, mergeErr := s.mergeInOne(mergeCtx, c.Param("ws"), wsID, p, approval, *cs, releases)
	if errors.Is(mergeErr, errApprovalLapsed) {
		if err := s.returnForApproval(c, wsID, cs, changeSetOpValues(opPtrs)); err != nil {
			return nil, answered(refusedOr(c, http.StatusConflict, err))
		}
		return nil, mergeErr
	}
	if mergeErr != nil {
		return nil, answered(s.refuseMerge(c, wsID, cs, opPtrs, releases, res, mergeErr))
	}

	s.publishKnowledgeEvents(c, res.Events)
	inProject := map[string][]admission.Released{}
	for i, r := range released {
		inProject[releases[i].ProjectID] = append(inProject[releases[i].ProjectID], r)
	}
	for projectID, all := range inProject {
		s.emitApprovedContext(c, projectID, "", "", all...)
	}
	s.closeChangeSetReviewTasks(ctx, wsID, cs.ID, actor)
	s.settleMerged(ctx, wsID, actor, cs.ID)
	return res, nil
}

// refuseMerge answers a merge that failed with mergeErr. res is what the merge
// says of it, and nil when it did not get that far.
func (s *Server) refuseMerge(c *echo.Context, wsID string, cs *knowledge.ChangeSet, opPtrs []*knowledge.ChangeSetOp, releases []knowledge.LogReleasePayload, res *knowledge.MergeResult, mergeErr error) error {
	ctx := c.Request().Context()
	if errors.Is(mergeErr, errChangeSetEdited) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: mergeErr.Error(), Code: codeChangeSetEdited})
	}
	if errors.Is(mergeErr, errMergeSuggests) {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: mergeErr.Error(), Code: codeMergeSuggests})
	}
	if isOvertaken(mergeErr) {
		words, renewed, err := s.renewReleases(ctx, c.Param("ws"), wsID, cs.ID, s.viewableProjects(c))
		if err != nil {
			return s.verdictRefusal(c, wsID, err)
		}
		if renewed {
			s.tellReturned(c, wsID, cs, changeSetOpValues(opPtrs))
			return c.JSON(http.StatusConflict, ErrorResponse{Error: renewedSentence(words), Code: deckCodeStale})
		}
	}
	if isOvertaken(mergeErr) || admission.IsNotWaiting(mergeErr) {
		return c.JSON(http.StatusConflict, ErrorResponse{
			Error: "the terms this change puts in force were edited after it was proposed; decide on each of them in Review, which shows what it changes now",
			Code:  deckCodeStale,
		})
	}
	switch {
	case errors.Is(mergeErr, knowledge.ErrMergeConflict):
		if len(releases) > 0 {
			// Its author sends it again, which makes another change. In
			// review, this one can be rejected meanwhile.
			if err := s.returnForApproval(c, wsID, cs, changeSetOpValues(opPtrs)); err != nil {
				return refusedOr(c, http.StatusConflict, err)
			}
		}
		return c.JSON(http.StatusConflict, map[string]any{
			"error":     "terms this change edits were edited after it was written; bring it up to date and send it again",
			"conflicts": res.Conflicts,
		})
	case res != nil && len(res.AppliedOps) > 0:
		// Reached only on the path without a transaction (no recorded
		// terms store, or a log on another database, with no releases):
		// mergeInOne's one-transaction path rolls back and names no
		// applied operation, so its failure answers below.
		//
		// A mid-apply failure. The answer names the ops that already
		// landed, so the partial state is visible and the merge can be
		// driven again. This branch writes its own 5xx for that reason.
		//
		// The cause is ours, and stays here: logged against the request's
		// reference, never in the body.
		slog.ErrorContext(ctx, "change-set merge failed mid-apply",
			"workspace_id", wsID, "change_set_id", cs.ID,
			"applied_ops", len(res.AppliedOps),
			"reference", requestID(c), "error", mergeErr)
		return c.JSON(http.StatusInternalServerError, map[string]any{
			"error":   "only a part of this change was applied; bring the rest up to date and send it again",
			"applied": res.AppliedOps,
		})
	case errors.Is(mergeErr, knowledge.ErrNotMergeable):
		// The change-set moved between the gate above and the merge's
		// own check of it.
		return c.JSON(http.StatusConflict, ErrorResponse{Error: mergeErr.Error()})
	default:
		// A change is about a project that can be deleted meanwhile.
		return projectErr(c, mergeErr)
	}
}

// HandleAbandonChangeSet retires a change-set: it stops all of the change-set's
// pilots and marks it abandoned. Already-terminal change-sets (merged or
// abandoned) are refused, and so is a member who neither may approve the
// change-set nor wrote it (mayAbandon).
func (s *Server) HandleAbandonChangeSet(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errKnowledgeUnavailable.Error()})
	}
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)
	ctx := c.Request().Context()

	cs, resp := s.getChangeSetOr404(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}
	opPtrs, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
	if err != nil {
		return serverErr(c, err)
	}
	ops := changeSetOpValues(opPtrs)
	may, err := s.mayAbandon(c, wsID, cs, ops)
	if err != nil {
		return serverErr(c, err)
	}
	if !may && cs.Status.Open() {
		return c.JSON(http.StatusForbidden, ErrorResponse{Error: admission.ErrMayNotWithdraw.Error()})
	}
	releases, err := knowledge.LogReleases(ops)
	if err != nil {
		return serverErr(c, err)
	}
	by, err := s.withdrawsAs(c, releases)
	if err != nil {
		return err
	}
	engine, err := s.knowledgeEngineFor(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	pilotEvents, err := engine.AbandonChangeSet(ctx, wsID, s.KnowledgeStore, *cs)
	if errors.Is(err, knowledge.ErrPilotChangeSetClosed) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
	}
	if err != nil {
		return serverErr(c, err)
	}
	// What the change-set held of a context log stops waiting with it.
	if err := s.withdrawReleases(ctx, wsID, by, cs.ID, releases); err != nil {
		return serverErr(c, err)
	}

	pilotEvents = append(pilotEvents, changesetEvent(knowledge.EventChangeSetAbandoned, wsID, cs.ID, actor))
	s.publishKnowledgeEvents(c, pilotEvents)
	s.closeChangeSetReviewTasks(ctx, wsID, cs.ID, actor)
	return s.refreshedChangeSet(c, wsID, cs.ID)
}

// mayAbandon reports whether the request's caller may abandon an open
// change-set. A draft of edits is open to everybody who manages terms, who may
// edit it too. Any other is waiting for its reviewers, was approved by one, or
// releases what somebody sent for review (mayWithdraw).
func (s *Server) mayAbandon(c *echo.Context, wsID string, cs *knowledge.ChangeSet, ops []knowledge.ChangeSetOp) (bool, error) {
	if !cs.Status.Open() {
		return false, nil
	}
	if cs.Status == knowledge.ChangeSetDraft {
		if releases, err := knowledge.LogReleases(ops); err != nil || len(releases) == 0 {
			if err != nil {
				return false, err
			}
			p, err := s.admissionPrincipal(c, "")
			return err == nil && p.Holds(principal.Need{Permission: platauth.PermManageTerms}), err
		}
	}
	return s.mayWithdraw(c, wsID, cs, ops)
}

// withdrawsAs is the request's principal as it takes what releases hold out of
// review: with what they may do in each project of the releases and in each
// that a change of theirs lands in. A non-nil error means the answer has been
// written.
func (s *Server) withdrawsAs(c *echo.Context, releases []knowledge.LogReleasePayload) (principal.Principal, error) {
	if len(releases) == 0 {
		return principal.Principal{}, nil
	}
	p, err := s.admissionPrincipal(c, "")
	if err != nil {
		return p, serverErr(c, err)
	}
	if p, err = s.withLogProjects(c, p); err != nil {
		return p, err
	}
	projects := make([]string, len(releases))
	for i, r := range releases {
		projects[i] = r.ProjectID
	}
	return s.withProjects(c, p, projects, s.principalByProject(c))
}

// ---------------------------------------------------------------------------
// Blast radius + pilots
// ---------------------------------------------------------------------------

// HandleChangeSetBlastRadius reports a change-set's blast radius over the
// workspace's stored content (how many blocks the draft would newly flag or
// resolve), including the content already exercising the draft through its
// pilot streams. Nothing is persisted here.
//
// A submitted change-set carries the summary computed at submit, and that is
// what this returns: totals, stamped with when they were computed, in one row
// read. ?fresh=1 (and any change-set with no stored summary) runs the live
// walk, which is the only path that carries the per-project breakdown and the
// samples.
func (s *Server) HandleChangeSetBlastRadius(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, errKnowledgeUnavailable)
	}
	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()

	cs, resp := s.getChangeSetOr404(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}
	if cs.Impact != nil && !boolParam(c, "fresh") {
		return c.JSON(http.StatusOK, cs.Impact.Report())
	}

	engine, err := s.knowledgeEngineFor(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	impact, err := s.evaluateChangeSetImpact(ctx, engine, wsID, cs, s.viewableProjects(c))
	if err != nil {
		return serverErr(c, err)
	}
	if impact.Partial {
		slog.WarnContext(ctx, "blast radius returned partial: the walk did not finish inside its budget",
			"workspace_id", wsID, "change_set_id", cs.ID, "scanned", impact.TotalBlocks)
	}
	return c.JSON(http.StatusOK, impact)
}

// evaluateChangeSetImpact runs the bounded blast-radius walk for one
// change-set, including its pilot streams, over the projects visible reports
// true for (every project when visible is nil).
func (s *Server) evaluateChangeSetImpact(ctx context.Context, engine *knowledge.Engine, wsID string, cs *knowledge.ChangeSet, visible func(string) bool) (*knowledge.ChangeSetImpact, error) {
	opPtrs, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
	if err != nil {
		return nil, err
	}
	pilots, err := s.KnowledgeStore.ListPilots(ctx, wsID, cs.ID)
	if err != nil {
		return nil, err
	}
	return engine.EvaluateChangeSet(ctx, wsID, *cs, changeSetOpValues(opPtrs), knowledge.EvalOptions{
		PilotStreams: pilotStreams(pilots),
		Budget:       blastRadiusBudget,
		Visible:      visible,
	})
}

// recordChangeSetImpact walks a submitted change-set's blast radius once and
// stores the summary on it, so every later reader answers from a row rather
// than repeating the slowest read in the platform.
//
// Best-effort and detached from the submit: a submit never waits on the walk,
// and a walk that errors leaves no summary, which sends the blast-radius
// endpoint back to a live scan. A walk that ran out of budget is stored, with
// its Partial flag intact, so the floor still reads as a floor.
func (s *Server) recordChangeSetImpact(ctx context.Context, wsSlug, wsID, changesetID string) {
	engine, err := s.knowledgeEngineFor(ctx, wsSlug)
	if err != nil {
		slog.DebugContext(ctx, "no blast-radius summary at submit: knowledge engine unavailable",
			"workspace_id", wsID, "change_set_id", changesetID, "error", err)
		return
	}
	cs, err := s.KnowledgeStore.GetChangeSet(ctx, wsID, changesetID)
	if err != nil {
		return
	}
	impact, err := s.evaluateChangeSetImpact(ctx, engine, wsID, cs, nil)
	if err != nil {
		slog.WarnContext(ctx, "blast-radius summary not stored: the walk failed",
			"workspace_id", wsID, "change_set_id", changesetID, "error", err)
		return
	}
	summary := impact.Summarize(time.Now().UTC())
	if err := s.KnowledgeStore.SetChangeSetImpact(ctx, wsID, changesetID, &summary); err != nil {
		slog.WarnContext(ctx, "blast-radius summary not stored: the write failed",
			"workspace_id", wsID, "change_set_id", changesetID, "error", err)
	}
}

// blastRadiusBudget bounds the blast-radius walk.
//
// It is deliberately well inside the 60s an edge proxy typically allows: an
// unbounded walk leaves the client on a loading state that never resolves while
// the database is still being scanned for a reader who has gone. A bounded walk
// answers in time, with a floor and a flag when the workspace is too large to
// finish.
const blastRadiusBudget = 20 * time.Second

// HandleStartPilot binds a change-set to a project's content stream as a pilot,
// so real content and real checks resolve through the draft before it merges.
func (s *Server) HandleStartPilot(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	engine, err := s.knowledgeEngineFor(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)
	ctx := c.Request().Context()

	cs, resp := s.getChangeSetOr404(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}
	var req StartPilotRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if strings.TrimSpace(req.ProjectID) == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "project_id is required"})
	}
	if strings.TrimSpace(req.Stream) == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "stream is required"})
	}
	// A pilot changes which concepts govern the project's stream, so it needs
	// manage_terms on that project, a project of this workspace.
	if err := s.requireNamedProject(c, req.ProjectID, platauth.PermManageTerms); err != nil {
		return err
	}
	pilot, err := engine.StartPilot(ctx, wsID, s.KnowledgeStore, *cs, req.ProjectID, req.Stream)
	if errors.Is(err, knowledge.ErrInvalidPilotProject) {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "project_id must identify one project without surrounding whitespace or commas"})
	}
	if errors.Is(err, knowledge.ErrPilotChangeSetClosed) {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
	}
	if err != nil {
		return serverErr(c, err)
	}

	s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
		pilotEvent(knowledge.EventPilotStarted, wsID, cs.ID, req.ProjectID, req.Stream, actor),
	})
	return c.JSON(http.StatusCreated, pilot)
}

// HandleStopPilot retires a single pilot of a change-set, removing its
// stream-scoped shadow and candidate voice binding.
func (s *Server) HandleStopPilot(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	engine, err := s.knowledgeEngineFor(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	wsID, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("user_id").(string)
	ctx := c.Request().Context()

	cs, resp := s.getChangeSetOr404(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}
	project := c.Param("project")
	stream := c.Param("stream")
	if err := s.requireNamedProject(c, project, platauth.PermManageTerms); err != nil {
		return err
	}
	if err := engine.StopPilot(ctx, wsID, s.KnowledgeStore, *cs, project, stream); err != nil {
		return serverErr(c, err)
	}

	s.publishKnowledgeEvents(c, []knowledge.MergeEvent{
		pilotEvent(knowledge.EventPilotStopped, wsID, cs.ID, project, stream, actor),
	})
	return c.NoContent(http.StatusNoContent)
}

// HandleTrialFindings reports the findings diff for one pilot's stream: what the
// check matchers raise under the live graph and under the graph the draft would
// produce. Nothing is persisted, and no pilot needs to exist: a reviewer may
// ask what a draft would do to a stream before binding it to one.
//
// The walk is bounded like the blast radius, and for the same reason: an
// unbounded scan leaves a reader on a loading state that never resolves.
func (s *Server) HandleTrialFindings(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.KnowledgeStore == nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, errKnowledgeUnavailable)
	}
	engine, err := s.knowledgeEngineFor(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	wsID, _ := c.Get("workspace_id").(string)
	ctx := c.Request().Context()

	cs, resp := s.getChangeSetOr404(c, wsID, c.Param("id"))
	if cs == nil {
		return resp
	}
	// The trial reads the stream's content, so it needs view permission on a
	// project of this workspace.
	if err := s.requireNamedProject(c, c.Param("project"), platauth.PermViewContent); err != nil {
		return err
	}
	opPtrs, err := s.KnowledgeStore.ListOps(ctx, wsID, cs.ID)
	if err != nil {
		return serverErr(c, err)
	}

	report, err := engine.TrialFindings(ctx, wsID, *cs, changeSetOpValues(opPtrs),
		c.Param("project"), c.Param("stream"), knowledge.EvalOptions{Budget: blastRadiusBudget, Visible: s.viewableProjects(c)})
	if err != nil {
		return serverErr(c, err)
	}
	if report.Partial {
		slog.WarnContext(ctx, "trial findings returned partial: the walk did not finish inside its budget",
			"workspace_id", wsID, "change_set_id", cs.ID,
			"project", report.ProjectID, "stream", report.Stream, "scanned", report.TotalBlocks)
	}
	return c.JSON(http.StatusOK, report)
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// getChangeSetOr404 loads a change-set, or writes a 404 and returns a nil
// change-set, the same for one the caller may not read (changeSetsInView). The
// second return is the already-written response (nil on the happy path, and
// nil-but-written on the 404 path) for the caller to return.
func (s *Server) getChangeSetOr404(c *echo.Context, wsID, id string) (*knowledge.ChangeSet, error) {
	cs, _, err := s.changeSetWithPlaces(c, wsID, id)
	return cs, err
}

// changeSetWithPlaces is getChangeSetOr404 with the first texts the change-set
// affects in the projects the caller may view.
func (s *Server) changeSetWithPlaces(c *echo.Context, wsID, id string) (*knowledge.ChangeSet, []knowledge.AffectedPlace, error) {
	cs, err := s.KnowledgeStore.GetChangeSet(c.Request().Context(), wsID, id)
	if err != nil {
		return nil, nil, notFoundOr(c, err, "change set")
	}
	// changeSetsInView takes the summary the places are read from off cs.
	places := cs.Impact.PlacesIn(s.viewableProjects(c))
	inView, err := s.changeSetsInView(c, []*knowledge.ChangeSet{cs})
	if err != nil {
		return nil, nil, err
	}
	if !inView(cs.ID) {
		return nil, nil, s.notInView(c, platauth.PermViewContent, "change set not found")
	}
	return cs, places, nil
}

// refreshedChangeSet re-reads a change-set after a lifecycle transition and
// returns it as the response, so the caller sees the new state.
func (s *Server) refreshedChangeSet(c *echo.Context, wsID, id string) error {
	cs, err := s.KnowledgeStore.GetChangeSet(c.Request().Context(), wsID, id)
	if err != nil {
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	}
	if v, err := s.listInView(c); err != nil || !v.all {
		cs.Impact = nil
	}
	return c.JSON(http.StatusOK, cs)
}

// changeSetOpValues dereferences a slice of op pointers into the value slice the
// pure change-set functions (ChangeSetIsGoverned, EvaluateChangeSet) operate on.
func changeSetOpValues(ptrs []*knowledge.ChangeSetOp) []knowledge.ChangeSetOp {
	ops := make([]knowledge.ChangeSetOp, 0, len(ptrs))
	for _, p := range ptrs {
		if p != nil {
			ops = append(ops, *p)
		}
	}
	return ops
}

// pilotStreams groups a change-set's pilots into the per-project stream map an
// EvalOptions blast-radius walk includes beyond each project's "main" stream.
func pilotStreams(pilots []*knowledge.Pilot) map[string][]string {
	if len(pilots) == 0 {
		return nil
	}
	m := map[string][]string{}
	for _, p := range pilots {
		if p == nil {
			continue
		}
		m[p.ProjectID] = append(m[p.ProjectID], p.Stream)
	}
	return m
}

// changesetEvent builds a change-set-scoped knowledge event for a lifecycle
// transition the handler fires directly (create/submit/approve/reject/abandon).
func changesetEvent(t knowledge.EventType, workspaceID, changesetID, actor string) knowledge.MergeEvent {
	return knowledge.MergeEvent{
		Type:        t,
		WorkspaceID: workspaceID,
		ChangesetID: changesetID,
		Actor:       actor,
	}
}

// pilotEvent builds a pilot-scoped knowledge event (pilot.started/stopped) the
// handler fires directly.
func pilotEvent(t knowledge.EventType, workspaceID, changesetID, projectID, stream, actor string) knowledge.MergeEvent {
	return knowledge.MergeEvent{
		Type:        t,
		WorkspaceID: workspaceID,
		ChangesetID: changesetID,
		ProjectID:   projectID,
		Stream:      stream,
		Actor:       actor,
	}
}
