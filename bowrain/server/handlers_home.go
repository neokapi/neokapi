package server

import (
	"cmp"
	"net/http"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// homeProjects are the projects Home is about: the one ?project_id names, or
// every project of the workspace whose content the caller may view. An archived
// project is in neither. An error goes through serverErr, which passes on a refusal
// that is answered already.
func (s *Server) homeProjects(c *echo.Context) ([]projectAccess, error) {
	picked := c.QueryParam("project_id")
	if picked != "" {
		if err := s.requireNamedProject(c, picked, platauth.PermViewContent); err != nil {
			return nil, err
		}
	}
	if s.ContentStore == nil {
		return nil, nil
	}
	wsID, _ := c.Get("workspace_id").(string)
	all, err := s.ContentStore.ListWorkspaceProjects(c.Request().Context(), wsID)
	if err != nil {
		return nil, err
	}
	asked := make([]*platstore.Project, 0, len(all))
	for _, p := range all {
		if p != nil && !p.Archived && (picked == "" || p.ID == picked) {
			asked = append(asked, p)
		}
	}
	return s.accessInView(c, asked)
}

// stoppedDocuments is the most documents an entry of the drafting read names.
const stoppedDocuments = 5

// StoppedDrafting is AI drafting that stands still in a stream of a project, for
// one reason.
type StoppedDrafting struct {
	Project FeedProject `json:"project"`
	Stream  string      `json:"stream"`
	// Reason is a stream's hold reason (convergenceStreamView.HoldReason), or
	// needs_person when the drafts of some documents kept failing the checks.
	Reason string `json:"reason"`
	// Documents are the first ones whose drafts kept failing.
	Documents []StoppedDocument `json:"documents,omitempty"`
	// MayTryAgain is set when the caller may send those back to drafting.
	MayTryAgain bool `json:"may_try_again,omitempty"`
}

// StoppedDocument is a document that got no usable draft in a language.
type StoppedDocument struct {
	Name   string `json:"name"`
	Locale string `json:"locale"`
}

// StoppedDraftingResponse is what GET /:ws/drafting answers.
type StoppedDraftingResponse struct {
	Stopped []StoppedDrafting `json:"stopped"`
}

// HandleStoppedDrafting lists where AI drafting stands still and why: GET
// /:ws/drafting, or in one project with ?project_id, on ?stream or its default
// one. It holds the projects the caller may view that are not archived.
func (s *Server) HandleStoppedDrafting(c *echo.Context) error {
	projects, err := s.homeProjects(c)
	if err != nil {
		return serverErr(c, err)
	}
	resp := StoppedDraftingResponse{Stopped: []StoppedDrafting{}}
	if s.ConvergenceRunStore == nil {
		return c.JSON(http.StatusOK, resp)
	}
	named := ""
	if c.QueryParam("project_id") != "" {
		named = c.QueryParam("stream")
	}
	ids, access := make([]string, 0, len(projects)), map[string]projectAccess{}
	for _, p := range projects {
		ids = append(ids, p.Project.ID)
		access[p.Project.ID] = p
	}
	stopped, err := s.ConvergenceRunStore.StoppedWork(c.Request().Context(), ids, stoppedDocuments)
	if err != nil {
		return serverErr(c, err)
	}
	for _, w := range stopped {
		p := access[w.ProjectID]
		if w.Stream != cmp.Or(named, projectDefaultStream(p.Project)) {
			continue
		}
		entry := StoppedDrafting{
			Project: FeedProject{ID: w.ProjectID, Name: p.Project.Name}, Stream: w.Stream,
			Reason: cmp.Or(w.Reason, StallNeedsPerson),
		}
		if w.Reason == "" {
			entry.MayTryAgain = p.Caller.Project.Has(platauth.PermManageProject)
			for _, row := range w.Rows {
				if row[0] != "" {
					entry.Documents = append(entry.Documents, StoppedDocument{Name: row[0], Locale: row[1]})
				}
			}
		}
		resp.Stopped = append(resp.Stopped, entry)
	}
	return c.JSON(http.StatusOK, resp)
}
