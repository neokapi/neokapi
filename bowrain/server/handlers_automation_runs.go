package server

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// runInRoute checks perm, then loads the run the path names within the
// project the path names. A run of another project answers 404, the same as
// an id that does not exist. Every refusal returns a non-nil error, which the
// handler returns: errAnswered once this helper has written the response.
func (s *Server) runInRoute(c *echo.Context, perm platauth.Permission) (*bstore.AutomationRun, error) {
	if err := s.requirePermission(c, perm); err != nil {
		return nil, err
	}
	run, err := s.AutomationRunStore.GetProjectRun(c.Request().Context(), projectParam(c), c.Param("runId"))
	if errors.Is(err, sql.ErrNoRows) {
		_ = c.JSON(http.StatusNotFound, ErrorResponse{Error: "automation run not found"})
		return nil, errAnswered
	}
	if err != nil {
		return nil, serverErr(c, err)
	}
	return run, nil
}

// HandleListAutomationRuns returns automation runs for a project.
func (s *Server) HandleListAutomationRuns(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.AutomationRunStore == nil {
		return c.JSON(http.StatusOK, map[string]any{"runs": []any{}})
	}

	projectID := c.Param("id")
	status := c.QueryParam("status")
	limit, offset := pageParams(c, 20, maxListPageSize)

	runs, err := s.AutomationRunStore.ListRuns(c.Request().Context(), projectID, status, limit, offset)
	if err != nil {
		return serverErr(c, err)
	}
	if runs == nil {
		runs = []*bstore.AutomationRun{}
	}
	return c.JSON(http.StatusOK, map[string]any{"runs": runs})
}

// HandleGetAutomationRun returns a single automation run with its steps.
func (s *Server) HandleGetAutomationRun(c *echo.Context) error {
	if s.AutomationRunStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "automation runs not configured"})
	}

	run, err := s.runInRoute(c, platauth.PermViewContent)
	if err != nil {
		return err
	}

	steps, err := s.AutomationRunStore.ListSteps(c.Request().Context(), run.ID)
	if err != nil {
		return serverErr(c, err)
	}
	if steps == nil {
		steps = []*bstore.AutomationStep{}
	}

	return c.JSON(http.StatusOK, map[string]any{
		"run":   run,
		"steps": steps,
	})
}

// HandleListAutomationRunSteps returns steps for a run.
func (s *Server) HandleListAutomationRunSteps(c *echo.Context) error {
	if s.AutomationRunStore == nil {
		return c.JSON(http.StatusOK, map[string]any{"steps": []any{}})
	}

	run, err := s.runInRoute(c, platauth.PermViewContent)
	if err != nil {
		return err
	}
	steps, err := s.AutomationRunStore.ListSteps(c.Request().Context(), run.ID)
	if err != nil {
		return serverErr(c, err)
	}
	if steps == nil {
		steps = []*bstore.AutomationStep{}
	}
	return c.JSON(http.StatusOK, map[string]any{"steps": steps})
}

// HandleListStepLogs returns logs for a step.
func (s *Server) HandleListStepLogs(c *echo.Context) error {
	if s.AutomationRunStore == nil {
		return c.JSON(http.StatusOK, map[string]any{"logs": []any{}})
	}

	run, err := s.runInRoute(c, platauth.PermViewContent)
	if err != nil {
		return err
	}
	stepID := c.Param("stepId")
	limit, _ := pageParams(c, 100, maxListPageSize)

	logs, err := s.AutomationRunStore.ListLogs(c.Request().Context(), run.ID, stepID, limit)
	if err != nil {
		return serverErr(c, err)
	}
	if logs == nil {
		logs = []bstore.AutomationLog{}
	}
	return c.JSON(http.StatusOK, map[string]any{"logs": logs})
}

// HandleCancelAutomationRun stops a running automation run. The run manager
// owns the transition, so the run's stream subscribers see it, and it is the
// manager that cancels the work rather than only relabelling the record.
//
// A run that has already finished answers 409: there is nothing left to stop,
// and its recorded outcome stands.
func (s *Server) HandleCancelAutomationRun(c *echo.Context) error {
	if s.AutomationRunStore == nil || s.runManager == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "automation runs not configured"})
	}

	run, err := s.runInRoute(c, platauth.PermManageAutomation)
	if err != nil {
		return err
	}
	switch err := s.runManager.CancelRun(c.Request().Context(), run.ID, "cancelled by user"); {
	case err == nil:
	case errors.Is(err, event.ErrRunNotCancellable):
		return apiErr(c, http.StatusConflict, "the run has already finished")
	default:
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"ok": true})
}
