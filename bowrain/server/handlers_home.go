package server

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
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
	// Reason is a stream's hold reason (convergenceStreamView.HoldReason),
	// needs_person when the drafts of some documents kept failing the checks, or
	// reading_needs_credits when Files wait for AI credits before they are read
	// for names and terms.
	Reason string `json:"reason"`
	// Documents are the first ones whose drafts kept failing, or whose source
	// text is below the project's translate_after level. Any other reason holds
	// for all of them.
	Documents []StoppedDocument `json:"documents,omitempty"`
	// MoreDocuments is how many it is beside those.
	MoreDocuments int `json:"more_documents,omitempty"`
	// MayTryAgain is set when the caller may send the ones that kept failing
	// back to drafting.
	MayTryAgain bool `json:"may_try_again,omitempty"`
	// MayApprove is set when the caller may correct or approve the source text.
	MayApprove bool `json:"may_approve,omitempty"`
	// Files is how many files of a first import wait for their translation into
	// the project's Languages, or how many wait to be read.
	Files     int `json:"files,omitempty"`
	Languages int `json:"languages,omitempty"`
	// MayTranslate is set when the caller may start the translation of a first
	// import.
	MayTranslate bool `json:"may_translate,omitempty"`
}

// StoppedDocument is a document drafting stopped at: in a language it got no
// usable draft in, or in none while its source text holds it.
type StoppedDocument struct {
	Name   string `json:"name"`
	Locale string `json:"locale,omitempty"`
}

// StoppedDraftingResponse is what GET /:ws/drafting answers.
type StoppedDraftingResponse struct {
	Stopped []StoppedDrafting `json:"stopped"`
}

// stallReadingNeedsCredits is the reason of files that wait for AI credits before
// they are read for names and terms.
const stallReadingNeedsCredits = "reading_needs_credits"

// HandleStoppedDrafting lists where AI drafting, and the reading of files, stands
// still and why: GET /:ws/drafting, or in one project with ?project_id, on ?stream
// or its default one. It holds the projects the caller may view that are not
// archived.
func (s *Server) HandleStoppedDrafting(c *echo.Context) error {
	projects, err := s.homeProjects(c)
	if err != nil {
		return serverErr(c, err)
	}
	resp := StoppedDraftingResponse{Stopped: []StoppedDrafting{}}
	named := ""
	if c.QueryParam("project_id") != "" {
		named = c.QueryParam("stream")
	}
	ids, access := make([]string, 0, len(projects)), map[string]projectAccess{}
	for _, p := range projects {
		ids = append(ids, p.Project.ID)
		access[p.Project.ID] = p
	}
	if held, ok := s.ExtractionJobStore.(jobs.HeldExtractionStore); ok {
		waiting, err := held.FilesWaitingForCredits(c.Request().Context(), ids)
		if err != nil {
			return serverErr(c, err)
		}
		for _, p := range projects {
			if n := waiting[p.Project.ID]; n > 0 {
				resp.Stopped = append(resp.Stopped, StoppedDrafting{
					Project: FeedProject{ID: p.Project.ID, Name: p.Project.Name}, Stream: cmp.Or(named, projectDefaultStream(p.Project)),
					Reason: stallReadingNeedsCredits, Files: n,
				})
			}
		}
	}
	if s.ConvergenceRunStore == nil {
		return c.JSON(http.StatusOK, resp)
	}
	wsID, _ := c.Get("workspace_id").(string)
	// Every action on this list is a change, which a read-only workspace rejects.
	writable := s.readOnly(c.Request().Context(), wsID) == nil
	imports, err := s.firstImportsOf(c.Request().Context(), wsID, ids)
	if err != nil {
		return serverErr(c, err)
	}
	for _, p := range projects {
		// Where a person starts the runs, a first import holds nothing up.
		if platstore.NormalizeConvergePolicy(p.Project.ConvergePolicy) == platstore.ConvergePolicyManual {
			continue
		}
		stream := cmp.Or(named, projectDefaultStream(p.Project))
		files := imports[streamKey{p.Project.ID, stream}]
		if files == 0 {
			continue
		}
		resp.Stopped = append(resp.Stopped, StoppedDrafting{
			Project: FeedProject{ID: p.Project.ID, Name: p.Project.Name}, Stream: stream, Reason: StallFirstImport,
			Files: files, Languages: len(p.Project.TargetLanguages), MayTranslate: writable && p.Caller.Project.Has(platauth.PermTranslate),
		})
	}
	stopped, err := s.ConvergenceRunStore.StoppedWork(c.Request().Context(), ids, stoppedDocuments)
	if err != nil {
		return serverErr(c, err)
	}
	for _, w := range stopped {
		if w.Reason == StallFirstImport {
			continue // counted above
		}
		p := access[w.ProjectID]
		if w.Stream != cmp.Or(named, projectDefaultStream(p.Project)) {
			continue
		}
		entry := StoppedDrafting{
			Project: FeedProject{ID: w.ProjectID, Name: p.Project.Name}, Stream: w.Stream,
			Reason: cmp.Or(w.Reason, StallNeedsPerson),
		}
		switch w.Reason {
		case "":
			entry.MayTryAgain = writable && p.Caller.Project.Has(platauth.PermManageProject)
			entry.Documents = stoppedAt(w, true)
		case convergence.StallSourceNotReady:
			entry.MayApprove = writable && (p.Caller.Project.Has(platauth.PermEditSource) ||
				p.Caller.Project.Has(platauth.PermReview) &&
					p.Caller.ReachesLanguage(string(p.Project.DefaultSourceLanguage)))
			entry.Documents = stoppedAt(w, false)
			entry.MoreDocuments = max(0, w.Items-len(entry.Documents))
		}
		resp.Stopped = append(resp.Stopped, entry)
	}
	return c.JSON(http.StatusOK, resp)
}

// stoppedAt are the first documents of stopped work, once for each language they
// stopped in or once each.
func stoppedAt(w bstore.StoppedWork, inLanguages bool) []StoppedDocument {
	var out []StoppedDocument
	for _, row := range w.Rows {
		doc := StoppedDocument{Name: row[0]}
		if inLanguages {
			doc.Locale = row[1]
		}
		if doc.Name == "" || slices.Contains(out, doc) {
			continue
		}
		if out = append(out, doc); len(out) == stoppedDocuments {
			break
		}
	}
	return out
}

// projectDefaultStream is the stream a link to a project opens.
func projectDefaultStream(p *platstore.Project) string {
	if p != nil && p.DefaultStream != "" {
		return p.DefaultStream
	}
	return "main"
}
