package server

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// TryAgainRequest is the body of
// POST /:ws/:id/convergence/streams/:stream/needs-person/try-again. An empty
// Locale is every language, and empty Items every item that needs a person.
type TryAgainRequest struct {
	Locale string   `json:"locale"`
	Items  []string `json:"items"`
}

// TryAgainRow is one item and language the request answered for.
type TryAgainRow struct {
	Item   string `json:"item"`
	Locale string `json:"locale"`
}

// TryAgainResponse says what the request did. Reopened are the rows sent back
// to drafting; Kept are the rows left to the person who translated in them
// since the drafts stopped. RunID is the run that drafts them, when one
// started.
type TryAgainResponse struct {
	Reopened []TryAgainRow `json:"reopened"`
	Kept     []TryAgainRow `json:"kept"`
	RunID    string        `json:"run_id,omitempty"`
}

// HandleTryNeedsPersonAgain sends work that needs a person back to drafting:
// POST /:ws/:id/convergence/streams/:stream/needs-person/try-again. After
// MaxDraftAttempts drafts left an item owing work, runs stop drafting it in
// that language. Once the cause is fixed, such as a drafting fault a deploy
// repaired, a person who manages the project tries again: the rows' draft
// attempts reset and the stream's next run drafts them. A row whose item a
// person has translated in since is kept. The action is recorded in the
// audit log and the activity feed, with the person who took it.
func (s *Server) HandleTryNeedsPersonAgain(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageProject); err != nil {
		return err
	}
	if s.convergence == nil || s.ConvergenceRunStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "convergence runs not configured")
	}
	var req TryAgainRequest
	if err := c.Bind(&req); err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	projectID, stream := c.Param("id"), runStream(c.Param("stream"))
	ctx := c.Request().Context()
	done, err := s.ConvergenceRunStore.TryNeedsPersonAgain(ctx, projectID, stream, req.Locale, req.Items)
	if err != nil {
		return serverErr(c, err)
	}
	out := TryAgainResponse{Reopened: tryAgainRows(done.Reopened), Kept: tryAgainRows(done.Kept)}

	wsSlug := c.Param("ws")
	s.emitAudit(c, auditEvent{
		Type:         platev.EventWorkTriedAgain,
		ProjectID:    projectID,
		ResourceType: "convergence_work",
		ResourceID:   projectID + "/" + stream,
		Data: map[string]string{
			"workspace_slug": wsSlug,
			"stream":         stream,
			"locale":         req.Locale,
			"items":          strings.Join(reopenedItems(done.Reopened), ","),
			"reopened_count": strconv.Itoa(len(done.Reopened)),
			"kept_count":     strconv.Itoa(len(done.Kept)),
		},
	})

	if len(done.Reopened) > 0 {
		// The rows are marked: the reconciler takes the stream again on its
		// own. Starting the run here drafts them now rather than at its next
		// pass. A start that fails leaves them to that pass.
		run, _, err := s.convergence.StartRun(context.WithoutCancel(ctx), projectID, stream, "try-again", nil)
		if err != nil {
			slog.WarnContext(ctx, "convergence: try again: run start failed", "project", projectID, "stream", stream, "error", err)
		} else if run != nil {
			out.RunID = run.ID
		}
	}
	return c.JSON(http.StatusOK, out)
}

func tryAgainRows(rows []bstore.WorkRow) []TryAgainRow {
	out := make([]TryAgainRow, len(rows))
	for i, r := range rows {
		out[i] = TryAgainRow{Item: r.Item, Locale: r.Locale}
	}
	return out
}

func reopenedItems(rows []bstore.WorkRow) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rows {
		if !seen[r.Item] {
			seen[r.Item] = true
			out = append(out, r.Item)
		}
	}
	return out
}
