package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// projectAccess is a project whose content the caller may view, with what they
// may do on it.
type projectAccess struct {
	Project *platstore.Project
	Caller  principal.Principal
}

// accessInView are the projects of a list, all of the request's workspace,
// whose content the caller may view, resolved as the project access middleware
// resolves them for a request that names the project. A read that spans the
// workspace's projects goes through it, and answers for these and no other.
// A project where the caller's stored grant does not parse is left out. It
// answers a read that failed itself, with a 503. Without an auth store the
// request's own permissions answer.
func (s *Server) accessInView(c *echo.Context, projects []*platstore.Project) ([]projectAccess, error) {
	out := make([]projectAccess, 0, len(projects))
	if s.AuthStore == nil {
		if own, _ := principalOf(c); hasPermission(c, platauth.PermViewContent) {
			for _, p := range projects {
				if p != nil {
					out = append(out, projectAccess{Project: p, Caller: own})
				}
			}
		}
		return out, nil
	}
	userID, _ := c.Get("user_id").(string)
	wsID, _ := c.Get("workspace_id").(string)
	role, _ := c.Get("workspace_role").(platauth.Role)
	plan, _ := c.Get("workspace_plan").(string)
	out, err := s.accessOf(c.Request().Context(), requestPrincipal(c, principal.Request{
		UserID: userID, WorkspaceID: wsID, Role: role, Plan: plan,
	}), projects, "path", c.Path(), "reference", requestID(c))
	if err != nil {
		return nil, permissionsUnavailable(c, err)
	}
	return out, nil
}

// accessOf is accessInView for whoever req names, in req.WorkspaceID. An error
// says that their permissions could not be read. read describes the read in
// the log line about a grant that does not parse.
func (s *Server) accessOf(ctx context.Context, req principal.Request, projects []*platstore.Project, read ...any) ([]projectAccess, error) {
	out := make([]projectAccess, 0, len(projects))
	at, err := s.principals().InWorkspace(ctx, req)
	if principal.Unresolved(err) {
		return nil, err
	}
	if err != nil {
		return out, nil
	}
	for _, p := range projects {
		if p == nil {
			continue
		}
		pr, err := at(p.ID)
		if err == nil && pr.Project.Has(platauth.PermViewContent) {
			out = append(out, projectAccess{Project: p, Caller: pr})
		}
		scopeUnreadable(ctx, err, read...)
	}
	return out, nil
}

// projectsInView is accessInView for a caller that needs the projects alone.
func (s *Server) projectsInView(c *echo.Context, projects []*platstore.Project) ([]*platstore.Project, error) {
	access, err := s.accessInView(c, projects)
	if err != nil {
		return nil, err
	}
	out := make([]*platstore.Project, len(access))
	for i, a := range access {
		out[i] = a.Project
	}
	return out, nil
}

// inView is what a list of a workspace's entries holds for one caller.
type inView struct {
	// projects are the ids of the projects whose content the caller may view,
	// the archived ones included, and "" when they may view what is filed under
	// no project. A store limits a list to them. Nil limits nothing: the server
	// has no accounts or no projects to judge by.
	projects []string
	// all is set when that is every project of the workspace.
	all bool
}

// viewOf is what lists hold for someone who may view viewed of a workspace's
// projects, and what is filed under none of them when they may view the
// workspace.
func viewOf(projects []*platstore.Project, viewed []projectAccess, workspace bool) inView {
	out := inView{projects: make([]string, 0, len(viewed)+1), all: len(viewed) == len(projects)}
	for _, a := range viewed {
		out.projects = append(out.projects, a.Project.ID)
	}
	if workspace {
		out.projects = append(out.projects, "")
	}
	return out
}

// has reports whether the list holds an entry of the project, or of no project
// for an empty id.
func (v inView) has(projectID string) bool {
	return v.projects == nil || slices.Contains(v.projects, projectID)
}

// memory are the projects whose entries a lookup in the workspace's content
// memory answers from, nil for every one.
func (v inView) memory() *memory.ProjectAllowList {
	if v.all {
		return nil
	}
	return &memory.ProjectAllowList{IDs: v.projects}
}

// listInViewKey holds what listInView resolved for the request.
const listInViewKey = "list_in_view"

// listInView resolves what a list of the request's workspace holds for the
// caller, once for a request. It answers a read that failed itself.
func (s *Server) listInView(c *echo.Context) (inView, error) {
	if s.AuthStore == nil || s.ContentStore == nil {
		return inView{all: true}, nil
	}
	if v, ok := c.Get(listInViewKey).(inView); ok {
		return v, nil
	}
	wsID, _ := c.Get("workspace_id").(string)
	projects, err := s.workspaceProjects(c.Request().Context(), wsID)
	if err != nil {
		return inView{}, permissionsUnavailable(c, err)
	}
	viewed, err := s.accessInView(c, projects)
	if err != nil {
		return inView{}, err
	}
	out := viewOf(projects, viewed, hasPermission(c, platauth.PermViewContent))
	c.Set(listInViewKey, out)
	return out, nil
}

// callerInView is listInView for a caller off the REST routes. An error says
// that their permissions could not be read.
func (s *Server) callerInView(ctx context.Context, who caller, workspaceID string) (inView, error) {
	if s.AuthStore == nil || s.ContentStore == nil {
		return inView{all: true}, nil
	}
	req, err := s.callerRequest(ctx, who, workspaceID)
	if err != nil {
		return inView{}, err
	}
	own, err := s.resolvePrincipal(ctx, req)
	if principal.Unresolved(err) {
		return inView{}, err
	}
	projects, err := s.workspaceProjects(ctx, workspaceID)
	if err != nil {
		return inView{}, err
	}
	viewed, err := s.accessOf(ctx, req, projects, "path", who.path)
	if err != nil {
		return inView{}, err
	}
	return viewOf(projects, viewed, own.Workspace.Has(platauth.PermViewContent)), nil
}

// workspaceProjects are the workspace's projects, the archived ones included.
func (s *Server) workspaceProjects(ctx context.Context, workspaceID string) ([]*platstore.Project, error) {
	projects, err := s.ContentStore.ListWorkspaceProjects(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list the projects: %w", err)
	}
	archived, err := s.ContentStore.ListArchivedProjects(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list the archived projects: %w", err)
	}
	return append(projects, archived...), nil
}

// projectsOfList are the projects a list that ?project_id narrows is of: the one
// named, which the caller must be able to view, or else listInView's. It answers
// a refusal and a read that failed itself.
func (s *Server) projectsOfList(c *echo.Context) ([]string, error) {
	if named := c.QueryParam("project_id"); named != "" {
		return []string{named}, s.requireNamedProject(c, named, platauth.PermViewContent)
	}
	v, err := s.listInView(c)
	return v.projects, err
}

// termsInView is the request's workspace's terms store as the caller may read
// it: without the concepts limited to projects they may not view. Somebody who
// may view every project reads the store itself, which counts in the database.
// It answers a read that failed itself.
func (s *Server) termsInView(c *echo.Context) (terms.Store, error) {
	tb, err := s.wsStores.getTerms(c.Request().Context(), c.Param("ws"))
	if err != nil {
		return nil, serverErrStatus(c, http.StatusServiceUnavailable, err)
	}
	return s.readableTerms(c, tb)
}

// readableTerms is termsInView of a terms store that is already open.
func (s *Server) readableTerms(c *echo.Context, tb terms.Store) (terms.Store, error) {
	v, err := s.listInView(c)
	if err != nil {
		return nil, err
	}
	if v.all {
		return tb, nil
	}
	return termscope.VisibleStoreView(tb, v.has), nil
}

// memberMayView reports whether userID is a member of the project's workspace
// who may view the project's content, so its work can be given to them. An empty
// projectID asks it of workspaceID, for work of no project.
func (s *Server) memberMayView(ctx context.Context, userID, workspaceID, projectID string) (bool, error) {
	if s.AuthStore == nil || s.ContentStore == nil {
		return true, nil // nobody to judge by
	}
	if projectID != "" {
		proj, err := s.ContentStore.GetProject(ctx, projectID)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("read the project: %w", err)
		}
		workspaceID = proj.WorkspaceID
	}
	p, err := s.resolveCaller(ctx, caller{userID: userID}, workspaceID, projectID)
	if principal.Unresolved(err) {
		return false, err
	}
	return err == nil && p.Project.Has(platauth.PermViewContent), nil
}
