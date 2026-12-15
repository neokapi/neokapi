package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/venue"
)

// OlderPromptView is the answer of GET /:ws/:id/convergence/older-prompt: the
// project's AI translations made with an older prompt contract, which a model
// wrote and no person has decided yet, with what translating them again
// costs and what the project does with them.
type OlderPromptView struct {
	Count int `json:"count"`
	// Tokens and Credits estimate translating them again, from the length of
	// their text.
	Tokens  int   `json:"tokens"`
	Credits int64 `json:"credits"`
	// Contract is the prompt contract the server translates under.
	Contract int `json:"contract"`
	// Policy is the project's redraft_on_contract_change.
	Policy venue.RedraftPolicy `json:"policy"`
	// Retranslating says runs draft them again: the policy is always, or a
	// person asked to under this contract.
	Retranslating bool `json:"retranslating"`
}

// OlderPromptDecision is what POST .../older-prompt/keep and
// .../older-prompt/retranslate did. Count is how many AI translations the
// decision covered. RunID is the run that drafts them, when one started.
type OlderPromptDecision struct {
	Count int    `json:"count"`
	RunID string `json:"run_id,omitempty"`
}

// HandleGetOlderPrompt reports the project's AI translations made with an
// older prompt: GET /:ws/:id/convergence/older-prompt.
func (s *Server) HandleGetOlderPrompt(c *echo.Context) error {
	if s.ConvergenceRunStore == nil || s.ContentStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "convergence runs not configured")
	}
	ctx := c.Request().Context()
	proj, err := s.ContentStore.GetProject(ctx, c.Param("id"))
	if errors.Is(err, sql.ErrNoRows) {
		return apiErr(c, http.StatusNotFound, errNoProject.Error())
	}
	if err != nil {
		return serverErr(c, err)
	}
	older, err := s.ConvergenceRunStore.OlderPromptTranslations(ctx, proj.ID, jobs.PromptContract())
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, olderPromptView(proj, older))
}

func olderPromptView(proj *store.Project, older bstore.OlderPrompt) OlderPromptView {
	policy, _ := venue.ParseRedraftPolicy(proj.Properties[venue.PropertyRedraftOnContractChange])
	tokens := (older.Chars + 3) / 4 // the tool.EstimateTokens heuristic, over the stored text
	return OlderPromptView{
		Count:         older.Count,
		Tokens:        tokens,
		Credits:       billing.TokensToCredits(tokens),
		Contract:      jobs.PromptContract(),
		Policy:        policy,
		Retranslating: jobs.OlderPromptRedraftBelow(proj.Properties) > 0,
	}
}

// HandleKeepOlderPrompt keeps the project's AI translations made with an
// older prompt: POST /:ws/:id/convergence/older-prompt/keep. Each is stamped
// with the current prompt contract, so it is not offered again until the
// next contract. The decision is recorded in the audit log and the activity
// feed, with the person who made it.
func (s *Server) HandleKeepOlderPrompt(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageProject); err != nil {
		return err
	}
	if s.ConvergenceRunStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "convergence runs not configured")
	}
	projectID := c.Param("id")
	n, err := s.ConvergenceRunStore.KeepOlderPromptTranslations(c.Request().Context(), projectID, jobs.PromptContract())
	if err != nil {
		return serverErr(c, err)
	}
	s.emitOlderPromptDecided(c, projectID, "", "keep", n)
	return c.JSON(http.StatusOK, OlderPromptDecision{Count: n})
}

// HandleRetranslateOlderPrompt translates the project's AI translations made
// with an older prompt again:
// POST /:ws/:id/convergence/streams/:stream/older-prompt/retranslate. The
// project records that a person asked under the current contract, which
// holds those translations to it (jobs.OlderPromptRedraftBelow). Every stream
// of the project is then rechecked the way the Recheck action does it, with a
// check mark in every language. Each one a model wrote is drafted again, and
// a translation a person wrote stays. The stream shown starts a run
// now; the others wait for the reconciler's next pass.
func (s *Server) HandleRetranslateOlderPrompt(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageProject); err != nil {
		return err
	}
	if s.convergence == nil || s.ConvergenceRunStore == nil || s.ContentStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "convergence runs not configured")
	}
	projectID, stream := c.Param("id"), runStream(c.Param("stream"))
	ctx := c.Request().Context()
	older, err := s.ConvergenceRunStore.OlderPromptTranslations(ctx, projectID, jobs.PromptContract())
	if err != nil {
		return serverErr(c, err)
	}
	_, _, err = s.ContentStore.EditProject(ctx, projectID, func(proj *store.Project) (bool, error) {
		if proj.Properties == nil {
			proj.Properties = map[string]string{}
		}
		proj.Properties[jobs.PropertyRetranslatedThrough] = strconv.Itoa(jobs.PromptContract())
		return true, nil
	})
	switch {
	case errors.Is(err, errNoProject), errors.Is(err, sql.ErrNoRows):
		return apiErr(c, http.StatusNotFound, errNoProject.Error())
	case err != nil:
		return serverErr(c, err)
	}

	streams, err := s.ContentStore.ListStreams(ctx, projectID, false)
	if err != nil {
		return serverErr(c, err)
	}
	names := []string{stream}
	for _, st := range streams {
		if name := runStream(st.Name); name != stream {
			names = append(names, name)
		}
	}
	for _, name := range names {
		if err := s.markRecheck(ctx, projectID, name, ""); err != nil {
			return serverErr(c, err)
		}
	}
	s.emitOlderPromptDecided(c, projectID, stream, "retranslate", older.Count)

	out := OlderPromptDecision{Count: older.Count}
	run, _, err := s.convergence.StartRun(context.WithoutCancel(ctx), projectID, stream, "recheck", nil)
	if err != nil {
		slog.WarnContext(ctx, "convergence: translate again: run start failed", "project", projectID, "stream", stream, "error", err)
	} else if run != nil {
		out.RunID = run.ID
	}
	return c.JSON(http.StatusOK, out)
}

func (s *Server) emitOlderPromptDecided(c *echo.Context, projectID, stream, decision string, count int) {
	s.emitAudit(c, auditEvent{
		Type:         platev.EventWorkOlderPromptDecided,
		ProjectID:    projectID,
		ResourceType: "convergence_work",
		ResourceID:   projectID,
		Data: map[string]string{
			"workspace_slug": c.Param("ws"),
			"stream":         stream,
			"decision":       decision,
			"count":          strconv.Itoa(count),
			"contract":       strconv.Itoa(jobs.PromptContract()),
		},
	})
}
