package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
)

// A sync of a connected repository is followed by the reading of its changed
// files for names and terms, as a push is (triggerAutoExtract). The files of a
// first import, and of a sync that changes very many, are left out of it
// (jobs.LeavesOut): they are recorded for the connector, its status shows how
// many there are, and a person starts the reading.

// readsNewContent reports whether the project has its new content read for
// names and terms.
func readsNewContent(proj *store.Project) bool {
	return proj.Properties["auto_extract"] != "false"
}

// readFetched follows a fetch a person or a tool started from a connected
// repository, as the event of a sync follows a commit, and records a complete
// one as an import. The content of the other connectors is not read.
func (s *Server) readFetched(ctx context.Context, f service.Fetched) {
	if s.ConnectorConfigStore == nil {
		return
	}
	ctx = context.WithoutCancel(ctx) // the content is stored
	cfg, err := s.ConnectorConfigStore.Get(ctx, f.WorkspaceID, f.ConnectorID, bstore.WithRedactedSecrets())
	if err != nil {
		slog.WarnContext(ctx, "extraction jobs: the connector of a fetch cannot be read",
			"connector", f.ConnectorID, "project", f.ProjectID, "error", err)
		return
	}
	if f.Complete {
		s.setConnectorImported(ctx, f.WorkspaceID, f.ConnectorID)
	}
	switch {
	case cfg.Type != "forge" || len(f.Changed) == 0:
	case jobs.LeavesOut(cfg.ImportedAt.IsZero(), len(f.Changed)):
		_ = s.leaveFilesOut(ctx, f.ProjectID, f.ConnectorID, f.Changed) // logged
	default:
		s.triggerAutoExtract(ctx, f.ProjectID, f.Changed, id.New(), "", "")
	}
}

// leaveFilesOut records files a sync stored as left out of the reading for
// names and terms. A project that does not read new content records none.
func (s *Server) leaveFilesOut(ctx context.Context, projectID, connectorID string, files []string) error {
	left, ok := s.ExtractionJobStore.(jobs.LeftOutExtractionStore)
	if !ok || s.ContentStore == nil {
		return nil
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err == nil && !readsNewContent(proj) {
		return nil
	}
	n := 0
	if err == nil {
		job := s.extractionJob(ctx, proj, "")
		job.ConnectorID = connectorID
		n, err = left.LeaveOut(ctx, job, files)
	}
	if err != nil {
		slog.ErrorContext(ctx, "extraction jobs: files a sync left out cannot be recorded",
			"project", projectID, "connector", connectorID, "files", len(files), "error", err)
		return err
	}
	slog.InfoContext(ctx, "extraction jobs: a sync left its files out until a person starts them",
		"project", projectID, "connector", connectorID, "files", n)
	return nil
}

// filesLeftOut is how many files the connector's syncs left out that a person
// can start now (HandleReadLeftOut), zero for a project that does not read new
// content and for a connector whose last sync failed.
func (s *Server) filesLeftOut(ctx context.Context, cfg bstore.ConnectorConfig) int {
	left, ok := s.ExtractionJobStore.(jobs.LeftOutExtractionStore)
	projectID := cfg.Config["project_id"]
	if !ok || s.ContentStore == nil || projectID == "" || cfg.LastError != "" {
		return 0
	}
	n, err := left.CountLeftOut(ctx, projectID, cfg.ID)
	if err != nil {
		slog.WarnContext(ctx, "extraction jobs: files left out cannot be counted", "project", projectID, "error", err)
		return 0
	}
	if n == 0 {
		return 0
	}
	if proj, err := s.ContentStore.GetProject(ctx, projectID); err != nil || !readsNewContent(proj) {
		return 0
	}
	return n
}

// readingBlocked is termWorkBlocked for the reading of a project's content,
// which a project can run on a provider of its own.
func (s *Server) readingBlocked(ctx context.Context, proj *store.Project) (string, time.Time) {
	if own := proj.Properties["extraction_provider"]; own == "" || own == "platform" {
		return s.termWorkBlocked(ctx, proj.WorkspaceID)
	}
	if s.extractionOverUsageLimit(ctx, proj.WorkspaceID) {
		return scanWaitingQuota, jobs.QuotaResetsAt(time.Now())
	}
	return "", time.Time{}
}

// readLeftOutRequest starts the reading of files a connector's syncs left out.
type readLeftOutRequest struct {
	ConnectorID string `json:"connector_id"`
	// Files is the number of files the person saw. No more are started.
	Files int `json:"files"`
}

// readLeftOutResponse is how many files are now queued, and how many the
// connector still leaves out.
type readLeftOutResponse struct {
	Files        int `json:"files"`
	FilesNotRead int `json:"files_not_read"`
}

// HandleReadLeftOut answers POST /:ws/:id/extraction/read: it queues the
// reading for names and terms of the files the syncs of a connector left out.
// It uses the workspace's AI, so it needs the permission that starting a run
// needs, and starts nothing when no AI call could be made. It starts nothing
// either while the connector's last sync failed: the project may have rules by
// now for what the AI must not read, and the stored texts are from before them.
func (s *Server) HandleReadLeftOut(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermTranslate); err != nil {
		return err
	}
	left, ok := s.ExtractionJobStore.(jobs.LeftOutExtractionStore)
	if !ok || s.ExtractionQueue == nil || s.ContentStore == nil || s.ConnectorConfigStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "the server does not read content for names and terms")
	}
	var req readLeftOutRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	if req.ConnectorID == "" || req.Files < 1 {
		return apiErr(c, http.StatusBadRequest, "connector_id and files are required")
	}
	ctx := c.Request().Context()
	proj, err := s.requestProject(c)
	if err != nil {
		return err
	}
	cfg, err := s.ConnectorConfigStore.Get(ctx, proj.WorkspaceID, req.ConnectorID, bstore.WithRedactedSecrets())
	if err != nil {
		return notFoundOr(c, err, "connector", bstore.ErrConnectorConfigNotFound)
	}
	if cfg.Config["project_id"] != proj.ID {
		return apiErr(c, http.StatusNotFound, "connector not found")
	}
	if !readsNewContent(proj) {
		return apiErr(c, http.StatusConflict, "this project does not read new content for names and terms")
	}
	if cfg.LastError != "" {
		return apiErr(c, http.StatusConflict, "the last sync of this connector failed, so its files are not read until a sync succeeds")
	}
	switch reason, _ := s.readingBlocked(ctx, proj); reason {
	case scanNoAI:
		return apiErr(c, http.StatusServiceUnavailable, "no AI provider is set up")
	case scanWaitingQuota:
		return refusedOr(c, http.StatusTooManyRequests, errAIQuotaExceeded)
	case scanWaitingCredits:
		return c.JSON(http.StatusPaymentRequired, errInsufficientCredits)
	}

	job := s.extractionJob(ctx, proj, id.New())
	job.ConnectorID = req.ConnectorID
	queued, err := left.QueueLeftOut(ctx, job, req.Files)
	if err != nil {
		return serverErr(c, err)
	}
	out := readLeftOutResponse{}
	for _, j := range queued {
		if err := s.ExtractionQueue.Enqueue(ctx, j.ID); err != nil {
			// The sweeper queues a job again that no worker received.
			slog.WarnContext(ctx, "extraction jobs: a file left out could not be enqueued", "job", j.ID, "error", err)
		}
		out.Files++
	}
	out.FilesNotRead = s.filesLeftOut(ctx, cfg)
	return c.JSON(http.StatusAccepted, out)
}
