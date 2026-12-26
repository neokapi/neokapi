package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
)

// A change-set belongs to the workspace and can change what is limited to some
// of its projects. Whoever may view the workspace reads the change-sets whose
// audience they are in (knowledge.Audience), in a list, in a count and by id. A
// change-set out of their view is answered as one that does not exist.

// changeSetsInView judges the change-sets for the request's caller and reports,
// by id, which of them they may read. The stored summary of a change-set's
// impact counts the content of every project, so it is taken off for a caller
// who may not view them all. It answers a read that failed itself.
func (s *Server) changeSetsInView(c *echo.Context, sets []*knowledge.ChangeSet) (func(id string) bool, error) {
	v, err := s.listInView(c)
	if err != nil {
		return nil, err
	}
	wsID, _ := c.Get("workspace_id").(string)
	inView, err := s.changeSetsIn(c.Request().Context(), v, wsID, c.Param("ws"), sets)
	if err != nil {
		return nil, serverErr(c, err)
	}
	return inView, nil
}

// changeSetsIn is changeSetsInView for what v holds of the workspace.
func (s *Server) changeSetsIn(ctx context.Context, v inView, wsID, wsSlug string, sets []*knowledge.ChangeSet) (func(id string) bool, error) {
	if v.all || len(sets) == 0 {
		return func(string) bool { return true }, nil
	}
	engine, err := s.audienceEngine(ctx, wsSlug)
	if err != nil {
		return nil, err
	}
	audiences, err := engine.Audiences(ctx, wsID, sets)
	if err != nil {
		return nil, err
	}
	for _, cs := range sets {
		cs.Impact = nil
	}
	return func(id string) bool {
		a, judged := audiences[id]
		return judged && a.Includes(v.has, false)
	}, nil
}

// audienceEngine is the engine that reads who may read a change-set.
func (s *Server) audienceEngine(ctx context.Context, wsSlug string) (*knowledge.Engine, error) {
	if s.wsStores == nil {
		return knowledge.NewEngine(nil, nil, s.KnowledgeStore), nil
	}
	tb, err := s.wsStores.getTerms(ctx, wsSlug)
	if err != nil {
		return nil, err
	}
	return knowledge.NewEngine(nil, tb, s.KnowledgeStore), nil
}

// changeSetAudience is who may read the change-set that holds ops.
func (s *Server) changeSetAudience(ctx context.Context, wsSlug string, cs *knowledge.ChangeSet, ops []*knowledge.ChangeSetOp) (knowledge.Audience, error) {
	engine, err := s.audienceEngine(ctx, wsSlug)
	if err != nil {
		return knowledge.Audience{}, err
	}
	return engine.AudienceOf(ctx, *cs, ops)
}

// requireOpInView refuses an operation that names a concept or a project the
// caller may not view, with one answer whether or not the workspace holds it.
func (s *Server) requireOpInView(c *echo.Context, cs *knowledge.ChangeSet, op *knowledge.ChangeSetOp) error {
	v, err := s.listInView(c)
	if err != nil || v.all {
		return err
	}
	ctx := c.Request().Context()
	ops, err := s.KnowledgeStore.ListOps(ctx, cs.WorkspaceID, cs.ID)
	if err != nil {
		return serverErr(c, err)
	}
	a, err := s.changeSetAudience(ctx, c.Param("ws"), cs, append(slices.Clone(ops), op))
	if err != nil {
		return serverErr(c, err)
	}
	if !a.Includes(v.has, false) {
		_ = c.JSON(http.StatusNotFound, ErrorResponse{Error: "the change refers to a concept or a project that was not found"})
		return errAnswered
	}
	return nil
}

// reviewersInView keeps the members who may read what they are asked to review:
// those who may view the workspace, which every change set asks of its reader,
// and what the change set is limited to. One whose permissions cannot be read
// is not asked.
func (s *Server) reviewersInView(ctx context.Context, wsID string, a knowledge.Audience, members []string) []string {
	if s.AuthStore == nil || s.ContentStore == nil {
		return members
	}
	return slices.DeleteFunc(slices.Clone(members), func(userID string) bool {
		var failed error
		views := func(projectID string) bool {
			ok, err := s.memberMayView(ctx, userID, wsID, projectID)
			if err != nil {
				failed = err
			}
			return ok
		}
		all := false
		if a.Unknown {
			projects, err := s.workspaceProjects(ctx, wsID)
			failed = err
			all = err == nil && !slices.ContainsFunc(projects, func(p *platstore.Project) bool { return !views(p.ID) })
		}
		in := views("") && a.Includes(views, all)
		if failed != nil {
			slog.WarnContext(ctx, "change-set summons: cannot read what a member may view, so they are not told",
				"workspace_id", wsID, "user_id", userID, "error", failed)
			return true
		}
		return !in
	})
}

// changeSetInViewOf reports whether a member may read a change-set now, by the
// rule that chose whom to ask for its review (reviewersInView). One that is gone
// or cannot be read is nobody's to read.
func (s *Server) changeSetInViewOf(ctx context.Context, ws *platauth.Workspace, changesetID, userID string) bool {
	if s.KnowledgeStore == nil {
		return false
	}
	cs, err := s.KnowledgeStore.GetChangeSet(ctx, ws.ID, changesetID)
	var ops []*knowledge.ChangeSetOp
	if err == nil {
		ops, err = s.KnowledgeStore.ListOps(ctx, ws.ID, changesetID)
	}
	var audience knowledge.Audience
	if err == nil {
		audience, err = s.changeSetAudience(ctx, ws.Slug, cs, ops)
	}
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.WarnContext(ctx, "cannot read who may read a change-set, so its notification is left out",
				"workspace_id", ws.ID, "change_set_id", changesetID, "error", err)
		}
		return false
	}
	return len(s.reviewersInView(ctx, ws.ID, audience, []string{userID})) > 0
}
