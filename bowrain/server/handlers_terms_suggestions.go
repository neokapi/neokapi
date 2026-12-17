package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A workspace's terms are what its projects' logs fold to through the review
// gate (termslog). A terms write the gate refuses (a member who may not manage
// terms, a tool, an agent) stands as a suggestion in the project's log. These
// routes list a project's suggestions and let a member who manages terms keep
// one, which records its change again under them, or drop it. Both are
// operations in the log; the rows follow.

// registerTermsSuggestionRoutes adds the suggestion routes under the project
// group /:ws.
func (s *Server) registerTermsSuggestionRoutes(g *echo.Group) {
	g.GET("/:id/terms/suggestions", s.HandleListTermsSuggestions)
	g.POST("/:id/terms/suggestions/:op/keep", s.HandleKeepTermsSuggestion)
	g.POST("/:id/terms/suggestions/:op/drop", s.HandleDropTermsSuggestion)
}

// TermsSuggestion is one terms write awaiting review.
type TermsSuggestion struct {
	ID string `json:"id"`
	// By is the member who made it, and Tool the tool when one acted for
	// them.
	By     string                `json:"by"`
	Tool   string                `json:"tool,omitempty"`
	At     time.Time             `json:"at"`
	Change projector.TermsChange `json:"change"`
}

// TermsSuggestionsResponse lists a project's suggestions, oldest first.
type TermsSuggestionsResponse struct {
	Suggestions []TermsSuggestion `json:"suggestions"`
}

// projectWorkspaceSlug is the key a project's workspace keys its terms by.
func (s *Server) projectWorkspaceSlug(ctx context.Context, projectID string) (string, error) {
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return "", noSuchProject(err)
	}
	if proj == nil || proj.WorkspaceID == "" {
		return "", errors.New("the project is in no workspace")
	}
	return s.workspaceSlug(ctx, "", proj.WorkspaceID), nil
}

// materializeProjectTerms brings the terms of a project's workspace to what
// the logs fold to, after something was recorded straight in a log. A
// deployment whose terms are not recorded does nothing.
func (s *Server) materializeProjectTerms(ctx context.Context, projectID string) error {
	slug, err := s.projectWorkspaceSlug(ctx, projectID)
	if err != nil || slug == "" {
		return err
	}
	tb, rec, ok, err := s.workspaceTermsLog(ctx, slug)
	if err != nil || !ok {
		return err
	}
	if err := rec.MaterializeStore(ctx, tb); err != nil {
		return err
	}
	s.touchTermsGraph(rec.WorkspaceID)
	return nil
}

// HandleListTermsSuggestions answers GET /:ws/:id/terms/suggestions.
func (s *Server) HandleListTermsSuggestions(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	ctx := c.Request().Context()
	ops, log, err := s.projectSuggestions(ctx, c.Param("id"))
	if err != nil {
		return projectErr(c, err)
	}
	// A change-set decides these, so they are listed there.
	inReview, err := s.suggestionsInReview(ctx, c.Param("id"))
	if err != nil {
		return projectErr(c, err)
	}
	out := TermsSuggestionsResponse{Suggestions: []TermsSuggestion{}}
	for _, sg := range ops {
		if inReview[sg.ID] != nil {
			continue
		}
		change, err := projector.TermsChangeOf(ctx, log.reader, sg)
		if err != nil {
			return serverErr(c, err)
		}
		by := log.by[sg.ID]
		out.Suggestions = append(out.Suggestions, TermsSuggestion{ID: sg.ID, By: by.UserID, Tool: by.Tool, At: sg.At, Change: change})
	}
	return c.JSON(http.StatusOK, out)
}

// projectLogView is a project's suggestions as the review gate read them:
// where their steps are read from, and who made each.
type projectLogView struct {
	reader projector.LogReader
	by     map[string]platstore.Pusher
}

// projectSuggestions folds a project's workspace terms and returns the
// project's suggestions and its log.
func (s *Server) projectSuggestions(ctx context.Context, projectID string) ([]workspace.Op, *projectLogView, error) {
	slug, err := s.projectWorkspaceSlug(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	tb, rec, ok, err := s.workspaceTermsLog(ctx, slug)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, &projectLogView{}, nil
	}
	folded, err := rec.Fold(ctx, tb.Runner())
	if err != nil {
		return nil, nil, err
	}
	objects, ok := s.contextObjects()
	if !ok {
		return nil, nil, errors.New("context objects not configured")
	}
	// A suggestion's steps are read from its own operation, or from the blob
	// it names, which the project holds.
	reader := termslog.GatedReader(objects, projectID, nil)
	var ops []workspace.Op
	for _, sg := range folded.Suggestions[projectID] {
		if sg.Payload == nil {
			continue
		}
		ops = append(ops, sg)
	}
	return ops, &projectLogView{reader: reader, by: folded.SuggestedBy}, nil
}

// HandleKeepTermsSuggestion answers POST /:ws/:id/terms/suggestions/:op/keep.
func (s *Server) HandleKeepTermsSuggestion(c *echo.Context) error {
	return s.resolveTermsSuggestion(c, projector.OriginKeep)
}

// HandleDropTermsSuggestion answers POST /:ws/:id/terms/suggestions/:op/drop.
func (s *Server) HandleDropTermsSuggestion(c *echo.Context) error {
	return s.resolveTermsSuggestion(c, projector.OriginDrop)
}

// resolveTermsSuggestion records a keep or a drop of one suggestion under the
// member, in the project's log, and brings the rows to the log.
func (s *Server) resolveTermsSuggestion(c *echo.Context, by string) error {
	// A keep or a drop by a member who may not decide it stands as a
	// suggestion (admission); only a viewer is refused here.
	p, err := s.requireContextWrite(c, c.Param("id"), platauth.PermManageTerms)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	projectID := c.Param("id")
	ops, view, err := s.projectSuggestions(ctx, projectID)
	if err != nil {
		return projectErr(c, err)
	}
	var target *workspace.Op
	for i := range ops {
		if ops[i].ID == c.Param("op") {
			target = &ops[i]
		}
	}
	if target == nil {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "no such suggestion awaiting review"})
	}
	if answered, err := s.refuseHeldSuggestion(c, target.ID); answered {
		return err
	}
	var op workspace.Op
	if by == projector.OriginKeep {
		if answered, err := s.refuseGovernedKeep(c, p, *target, view.by[target.ID]); answered {
			return err
		}
		op, err = projector.KeepSuggestion(ctx, view.reader, *target, time.Now())
	} else {
		op, err = projector.DropSuggestion(*target, time.Now())
	}
	if err != nil {
		return serverErr(c, err)
	}
	objects, _ := s.contextObjects()
	log := &contextLog{
		objects: objects, cache: s.contextLogs.project(projectID), project: projectID,
		member: s.ledgerMemberOf(c), nameOf: s.displayName,
	}
	var judged contextop.Judged
	log.onJudged = func(j contextop.Judged) { judged = j }
	if _, err := log.Record(ctx, op); err != nil {
		if resp, ok := admissionRefusal(c, err); ok {
			return resp
		}
		return serverErr(c, err)
	}
	if len(judged.IDs(contextop.Suggested)) > 0 {
		return c.JSON(http.StatusAccepted, map[string]string{"status": "suggested", "op": op.ID})
	}
	if err := s.materializeProjectTerms(ctx, projectID); err != nil {
		return serverErr(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// HandleRebuildTerms answers POST /:ws/concepts/rebuild: it brings the
// workspace's terms rows to what the admitted operations of its projects'
// logs fold to, and drops every row they give no account of.
func (s *Server) HandleRebuildTerms(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageTerms); err != nil {
		return err
	}
	ctx := c.Request().Context()
	tb, rec, ok, err := s.workspaceTermsLog(ctx, c.Param("ws"))
	if err != nil {
		return serverErr(c, err)
	}
	if !ok {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: "the workspace's terms are not recorded in the projects' logs"})
	}
	if err := rec.MaterializeStore(ctx, tb); err != nil {
		return serverErr(c, err)
	}
	// The rows the rebuild wrote are the vocabulary the context graph's term
	// uses are computed from, and the rebuild publishes no concept event.
	s.touchTermsGraph(rec.WorkspaceID)
	return c.NoContent(http.StatusNoContent)
}
