package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/analytics"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"

	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// HandleListReviewQueue returns review items for a project with filtering and pagination.
func (s *Server) HandleListReviewQueue(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	projectID := c.Param("id")
	if s.ReviewQueueStore == nil {
		return c.JSON(http.StatusOK, bstore.ReviewQueueResult{Items: []bstore.ReviewItem{}})
	}

	q := bstore.ReviewQueueQuery{
		ProjectID: projectID,
		Type:      bstore.ReviewItemType(c.QueryParam("type")),
		Status:    bstore.ReviewItemStatus(c.QueryParam("status")),
		Locale:    c.QueryParam("locale"),
		Cursor:    c.QueryParam("cursor"),
	}

	assignedTo := c.QueryParam("assigned_to")
	if assignedTo == "me" {
		userID, _ := c.Get("user_id").(string)
		q.AssignedTo = userID
	} else if assignedTo != "" {
		q.AssignedTo = assignedTo
	}

	q.Limit, _ = pageParams(c, 0, maxListPageSize)

	result, err := s.ReviewQueueStore.ListItems(c.Request().Context(), q)
	if err != nil {
		return serverErr(c, err)
	}
	if result.Items == nil {
		result.Items = []bstore.ReviewItem{}
	}
	return c.JSON(http.StatusOK, result)
}

// reviewItemInRoute loads the review item the path names, within the project
// the path names. An item of another project answers 404, the same as an id
// that does not exist. Every refusal returns a non-nil error, which the
// handler returns: errAnswered once this helper has written the response.
func (s *Server) reviewItemInRoute(c *echo.Context, itemID string) (*bstore.ReviewItem, error) {
	item, err := s.ReviewQueueStore.GetItem(c.Request().Context(), projectParam(c), itemID)
	if errors.Is(err, sql.ErrNoRows) {
		_ = c.JSON(http.StatusNotFound, ErrorResponse{Error: "review item not found"})
		return nil, errAnswered
	}
	if err != nil {
		return nil, serverErr(c, err)
	}
	return item, nil
}

// requireReviewItem is reviewItemInRoute followed by the language check for
// perm on the item's locale. Every refusal returns a non-nil error, which the
// handler returns.
func (s *Server) requireReviewItem(c *echo.Context, itemID string, perm platauth.Permission) (*bstore.ReviewItem, error) {
	item, err := s.reviewItemInRoute(c, itemID)
	if err != nil {
		return nil, err
	}
	if item.Locale != "" {
		if err := s.requireLanguagePermission(c, perm, item.Locale); err != nil {
			return nil, err
		}
	}
	return item, nil
}

// HandleGetReviewQueueItem returns a single review item of the route's project.
func (s *Server) HandleGetReviewQueueItem(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ReviewQueueStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "review queue not configured"})
	}

	item, err := s.reviewItemInRoute(c, c.Param("itemId"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, item)
}

// HandleDecideReviewItem applies an approve/reject decision to a review item
// of the route's project. Its side effects run only after the item, the
// caller's permission and the caller's language scope have been checked and
// the decision has been recorded.
func (s *Server) HandleDecideReviewItem(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermReview); err != nil {
		return err
	}

	if s.ReviewQueueStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "review queue not configured"})
	}

	itemID := c.Param("itemId")
	var req struct {
		Decision string          `json:"decision"`
		Comment  string          `json:"comment"`
		Edits    json.RawMessage `json:"edits"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	if req.Decision != "approve" && req.Decision != "reject" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "decision must be 'approve' or 'reject'"})
	}

	ctx := c.Request().Context()
	projectID := projectParam(c)

	item, err := s.requireReviewItem(c, itemID, platauth.PermReview)
	if err != nil {
		return err
	}

	userID, _ := c.Get("user_id").(string)
	err = s.ReviewQueueStore.Decide(ctx, projectID, itemID, bstore.DecideRequest{
		Decision: req.Decision,
		Comment:  req.Comment,
		Edits:    req.Edits,
		UserID:   userID,
	})
	if err != nil {
		return c.JSON(http.StatusUnprocessableEntity, ErrorResponse{Error: err.Error()})
	}

	wsSlug, _ := c.Get("workspace_slug").(string)
	s.runDecisionSideEffects(ctx, projectID, []string{itemID}, wsSlug)

	s.trackReviewDecision(c, req.Decision, 1, item.Locale)

	return c.JSON(http.StatusOK, map[string]any{"ok": true})
}

// runDecisionSideEffects reads each decided item of the project as recorded
// and applies its side effects, after the request has been answered.
func (s *Server) runDecisionSideEffects(ctx context.Context, projectID string, itemIDs []string, wsSlug string) {
	if len(itemIDs) == 0 {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("recovered panic in review decision side effects", "panic", r)
			}
		}()
		bgCtx := context.WithoutCancel(ctx)
		for _, id := range itemIDs {
			if item, err := s.ReviewQueueStore.GetItem(bgCtx, projectID, id); err == nil {
				s.processDecisionSideEffects(bgCtx, item, wsSlug)
			}
		}
	}()
}

// trackReviewDecision captures a review_approved / review_rejected analytics
// event after a decision persists (fire-and-forget; batch size and locale
// only — never review content).
func (s *Server) trackReviewDecision(c *echo.Context, decision string, batchSize int, locale string) {
	if s.PostHogClient == nil {
		return
	}
	event := analytics.EventReviewApproved
	if decision == "reject" {
		event = analytics.EventReviewRejected
	}
	userID, _ := c.Get("user_id").(string)
	props := map[string]any{"batch_size": batchSize}
	if locale != "" {
		props["locale"] = locale
	}
	if wsID, ok := c.Get("workspace_id").(string); ok && wsID != "" {
		props[analytics.PropWorkspaceID] = wsID
	}
	s.trackEvent(userID, event, props)
}

// HandleAssignReviewItem assigns a review item of the route's project to a
// user. The caller holds review or member management on the project, in the
// item's language, and the assignee is a member who may review the project in
// that language; any other assignee answers 422.
func (s *Server) HandleAssignReviewItem(c *echo.Context) error {
	if !hasPermission(c, platauth.PermReview) && !hasPermission(c, platauth.PermManageMembers) {
		return s.requirePermission(c, platauth.PermReview)
	}

	if s.ReviewQueueStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "review queue not configured"})
	}

	itemID := c.Param("itemId")
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	item, err := s.reviewItemInRoute(c, itemID)
	if err != nil {
		return err
	}
	if item.Locale != "" &&
		!allowsLanguage(c, platauth.PermReview, item.Locale) &&
		!allowsLanguage(c, platauth.PermManageMembers, item.Locale) {
		return deny(c, "no access to language: "+item.Locale)
	}

	ctx := c.Request().Context()
	projectID := projectParam(c)
	switch ok, err := s.mayReviewItem(ctx, c, req.UserID, projectID, item.Locale); {
	case err != nil:
		return serverErr(c, err)
	case !ok:
		return c.JSON(http.StatusUnprocessableEntity, ErrorResponse{
			Error: "the assignee cannot review this item: they need review permission on the project and its language",
		})
	}

	if err := s.ReviewQueueStore.Assign(ctx, projectID, itemID, req.UserID); err != nil {
		return c.JSON(http.StatusUnprocessableEntity, ErrorResponse{Error: err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]any{"ok": true})
}

// mayReviewItem reports whether userID, as a member of the request's
// workspace, holds review permission on projectID in locale. Someone who is no
// member of the workspace may not; an empty locale needs only the permission.
func (s *Server) mayReviewItem(ctx context.Context, c *echo.Context, userID, projectID, locale string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	wsID, _ := c.Get("workspace_id").(string)
	p, err := s.resolveCaller(ctx, caller{userID: userID, path: c.Path()}, wsID, projectID)
	if errors.Is(err, principal.ErrNoMember) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !p.Project.Has(platauth.PermReview) {
		return false, nil
	}
	return locale == "" || len(p.Languages) == 0 || slices.Contains(p.Languages, locale), nil
}

// HandleSplitReviewItem splits occurrences from a review item of the route's
// project into a new item in the same project.
func (s *Server) HandleSplitReviewItem(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermReview); err != nil {
		return err
	}

	if s.ReviewQueueStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "review queue not configured"})
	}

	itemID := c.Param("itemId")
	var req struct {
		OccurrenceIDs []string `json:"occurrence_ids"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	if _, err := s.requireReviewItem(c, itemID, platauth.PermReview); err != nil {
		return err
	}

	ctx := c.Request().Context()
	projectID := projectParam(c)
	newItem, err := s.ReviewQueueStore.SplitItem(ctx, projectID, itemID, req.OccurrenceIDs)
	if err != nil {
		return c.JSON(http.StatusUnprocessableEntity, ErrorResponse{Error: err.Error()})
	}

	original, _ := s.ReviewQueueStore.GetItem(ctx, projectID, itemID)

	return c.JSON(http.StatusOK, map[string]any{
		"original": original,
		"new_item": newItem,
	})
}

// HandleBatchDecideReviewItems applies the same decision to several review
// items of the route's project. An id that names no item of the project is
// skipped; an item outside the caller's languages refuses the whole request.
func (s *Server) HandleBatchDecideReviewItems(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermReview); err != nil {
		return err
	}

	if s.ReviewQueueStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "review queue not configured"})
	}

	var req struct {
		ItemIDs  []string `json:"item_ids"`
		Decision string   `json:"decision"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	if req.Decision != "approve" && req.Decision != "reject" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "decision must be 'approve' or 'reject'"})
	}

	ctx := c.Request().Context()
	projectID := projectParam(c)

	inProject := make([]string, 0, len(req.ItemIDs))
	for _, id := range req.ItemIDs {
		item, err := s.ReviewQueueStore.GetItem(ctx, projectID, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return serverErr(c, err)
		}
		if item.Locale != "" {
			if err := s.requireLanguagePermission(c, platauth.PermReview, item.Locale); err != nil {
				return err
			}
		}
		inProject = append(inProject, id)
	}

	userID, _ := c.Get("user_id").(string)
	decided, err := s.ReviewQueueStore.BatchDecide(ctx, projectID, inProject, bstore.DecideRequest{
		Decision: req.Decision,
		UserID:   userID,
	})
	if err != nil {
		return serverErr(c, err)
	}

	wsSlug, _ := c.Get("workspace_slug").(string)
	s.runDecisionSideEffects(ctx, projectID, decided, wsSlug)

	s.trackReviewDecision(c, req.Decision, len(decided), "")

	return c.JSON(http.StatusOK, map[string]any{"ok": true, "decided": len(decided)})
}

// HandleSyncReviewDecisions records review decisions made offline in the
// mobile app. Each decision passes the checks an online decision passes: an
// item outside the route's project, an invalid decision or an item already
// decided is a conflict, and an item outside the caller's languages is
// refused.
func (s *Server) HandleSyncReviewDecisions(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermReview); err != nil {
		return err
	}

	if s.ReviewQueueStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "review queue not configured"})
	}

	var req struct {
		Decisions []struct {
			ItemID   string          `json:"item_id"`
			Decision string          `json:"decision"`
			Comment  string          `json:"comment"`
			Edits    json.RawMessage `json:"edits"`
		} `json:"decisions"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}

	userID, _ := c.Get("user_id").(string)
	ctx := c.Request().Context()
	projectID := projectParam(c)
	wsSlug, _ := c.Get("workspace_slug").(string)
	var synced int
	var conflicts, refused, decidedIDs []string

	for _, d := range req.Decisions {
		if d.Decision != "approve" && d.Decision != "reject" {
			conflicts = append(conflicts, d.ItemID)
			continue
		}
		item, err := s.ReviewQueueStore.GetItem(ctx, projectID, d.ItemID)
		if errors.Is(err, sql.ErrNoRows) {
			conflicts = append(conflicts, d.ItemID)
			continue
		}
		if err != nil {
			return serverErr(c, err)
		}
		if item.Locale != "" && !allowsLanguage(c, platauth.PermReview, item.Locale) {
			refused = append(refused, d.ItemID)
			continue
		}
		err = s.ReviewQueueStore.Decide(ctx, projectID, d.ItemID, bstore.DecideRequest{
			Decision: d.Decision,
			Comment:  d.Comment,
			Edits:    d.Edits,
			UserID:   userID,
		})
		if err != nil {
			conflicts = append(conflicts, d.ItemID)
		} else {
			synced++
			decidedIDs = append(decidedIDs, d.ItemID)
		}
	}

	s.runDecisionSideEffects(ctx, projectID, decidedIDs, wsSlug)

	return c.JSON(http.StatusOK, map[string]any{
		"synced":    synced,
		"conflicts": conflicts,
		"refused":   refused,
	})
}
