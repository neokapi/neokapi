package server

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
)

// RecheckRequest is the body of POST /:ws/:id/convergence/streams/:stream/recheck.
// An empty Locale is every target language of the project.
type RecheckRequest struct {
	Locale string `json:"locale"`
}

// RecheckResponse names the run that rechecks the stream, when one started.
type RecheckResponse struct {
	RunID string `json:"run_id,omitempty"`
}

// HandleRecheckStream holds a stream's translations to the checks again:
// POST /:ws/:id/convergence/streams/:stream/recheck. A change to the terms,
// the voice or the decisions does this on its own. A person who manages the
// project asks for it when the cause sat elsewhere, such as a drafting fault
// a deploy repaired. The stream gets a check mark in the language, or in
// every language, and a run starts. The run checks every translation with no
// AI, and drafts again each translation a model wrote that fails the checks
// at its point. A translation a person wrote stays as it is. The action is
// recorded in the audit log and the activity feed, with the person who took
// it.
func (s *Server) HandleRecheckStream(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageProject); err != nil {
		return err
	}
	if s.convergence == nil || s.ConvergenceRunStore == nil || s.ContentStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "convergence runs not configured")
	}
	var req RecheckRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	projectID, stream := c.Param("id"), runStream(c.Param("stream"))
	ctx := c.Request().Context()
	if req.Locale != "" {
		proj, err := s.ContentStore.GetProject(ctx, projectID)
		if err != nil {
			return serverErr(c, err)
		}
		if !slices.Contains(proj.TargetLanguages, model.LocaleID(req.Locale)) {
			return apiErr(c, http.StatusBadRequest, "not a target language of the project: "+req.Locale)
		}
	}
	if err := s.markRecheck(ctx, projectID, stream, req.Locale, recheckAsked); err != nil {
		return serverErr(c, err)
	}

	s.emitAudit(c, auditEvent{
		Type:         platev.EventWorkRechecked,
		ProjectID:    projectID,
		ResourceType: "convergence_work",
		ResourceID:   projectID + "/" + stream,
		Data: map[string]string{
			"workspace_slug": c.Param("ws"),
			"stream":         stream,
			"locale":         req.Locale,
		},
	})

	var out RecheckResponse
	// The mark alone has the reconciler take the stream at its next pass.
	// Starting the run here rechecks it now. A start that fails leaves it to
	// that pass.
	run, _, err := s.convergence.StartRun(context.WithoutCancel(ctx), projectID, stream, "recheck", nil)
	if err != nil {
		slog.WarnContext(ctx, "convergence: recheck: run start failed", "project", projectID, "stream", stream, "error", err)
	} else if run != nil {
		out.RunID = run.ID
	}
	return c.JSON(http.StatusOK, out)
}

// markRecheck gives the stream a check mark in the locale, or in every
// language when locale is empty: its next derive holds each translation to
// the checks at its point, and each one a model wrote that fails is drafted
// again (jobs.recheckDrafts). The Recheck action and the request to translate
// AI translations made with an older prompt again both start here. by is
// recheckAsked for the first, and empty for the second.
func (s *Server) markRecheck(ctx context.Context, projectID, stream, locale, by string) error {
	mark := bstore.WorkMark{Locale: locale, Kind: bstore.WorkCheck, Decisions: by}
	return s.ConvergenceRunStore.MarkWork(ctx, projectID, stream, []bstore.WorkMark{mark})
}

// recheckAsked marks a check that a person asked for. It is in a mark where the
// ids of decisions are (bstore.WorkMark.Decisions) and is the id of none.
const recheckAsked = "recheck"

// askedAgain reports whether a person asked, with a mark this view reads, for
// the translations of the item in the language to be checked again.
func (vw *viewWork) askedAgain(item, locale string) bool {
	if vw == nil {
		return false
	}
	vw.mu.Lock()
	defer vw.mu.Unlock()
	for _, k := range workMarksOf(item, locale) {
		if r, ok := vw.rows[k]; ok && slices.Contains(strings.Split(r.Decisions, ","), recheckAsked) {
			return true
		}
	}
	return false
}
