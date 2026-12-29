package server

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
)

// OlderPromptView is the answer of GET /:ws/:id/convergence/older-prompt: the
// project's AI translations made with an older prompt contract, which a model
// wrote and no person has decided yet, with what translating them again
// costs and what the project does with them.
type OlderPromptView struct {
	Count int `json:"count"`
	// Tokens and Credits are about what translating them again bills
	// (Server.olderPromptTokens).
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
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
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
	tokens, err := s.olderPromptTokens(ctx, proj, older)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, olderPromptView(proj, older, tokens))
}

// olderPromptSample is how many texts olderPromptTokens counts at most. It is a
// multiple of the texts a request and a job of a run take, so the mean of the
// sample is the mean of all.
const olderPromptSample = 1000

// olderPromptTokens is about how many tokens the requests that translate the
// texts again bill. The query gives how many texts there are and how long they
// are together. So the count is of texts of the mean length in one document,
// with the project's voice. Texts in many small files bill more.
func (s *Server) olderPromptTokens(ctx context.Context, proj *store.Project, older bstore.OlderPrompt) (int, error) {
	if older.Count == 0 {
		return 0, nil
	}
	target := model.LocaleID("")
	if len(proj.TargetLanguages) > 0 {
		target = proj.TargetLanguages[0]
	}
	count, err := s.draftBinding(proj, "main").CountRequests(ctx, nil, target)
	if err != nil {
		return 0, err
	}
	n := min(older.Count, olderPromptSample)
	text := model.NewBlock("", strings.Repeat("a", older.Chars/older.Count))
	for range n {
		count.Add("", text)
	}
	return count.Total() * older.Count / n, nil
}

func olderPromptView(proj *store.Project, older bstore.OlderPrompt, tokens int) OlderPromptView {
	policy, _ := venue.ParseRedraftPolicy(proj.Properties[venue.PropertyRedraftOnContractChange])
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
// POST /:ws/:id/convergence/streams/:stream/older-prompt/retranslate. See
// retranslateOlderPrompt. The stream shown starts a run now; the others wait
// for the reconciler's next pass.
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
	if err := s.retranslateOlderPrompt(ctx, projectID, stream); err != nil {
		return olderPromptErr(c, err)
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

// retranslateOlderPrompt records that a person asked, under the current
// contract, to translate again the project's AI translations made with an
// older prompt. That holds those translations to the contract
// (jobs.OlderPromptRedraftBelow). Every stream of the project is then
// rechecked the way the Recheck action does it, with a check mark in every
// language, stream first. Each translation a model wrote is drafted again,
// and one a person wrote stays.
func (s *Server) retranslateOlderPrompt(ctx context.Context, projectID, stream string) error {
	_, _, err := s.ContentStore.EditProject(ctx, projectID, func(proj *store.Project) (bool, error) {
		if proj.Properties == nil {
			proj.Properties = map[string]string{}
		}
		proj.Properties[jobs.PropertyRetranslatedThrough] = strconv.Itoa(jobs.PromptContract())
		return true, nil
	})
	if err != nil {
		return err
	}
	streams, err := s.ContentStore.ListStreams(ctx, projectID, false)
	if err != nil {
		return err
	}
	names := []string{stream}
	for _, st := range streams {
		if name := runStream(st.Name); name != stream {
			names = append(names, name)
		}
	}
	for _, name := range names {
		if err := s.markRecheck(ctx, projectID, name, "", ""); err != nil {
			return err
		}
	}
	return nil
}

// olderPromptErr answers a failed decision: a project that does not exist is
// a 404, anything else is ours.
func olderPromptErr(c *echo.Context, err error) error {
	if errors.Is(err, errNoProject) || errors.Is(err, sql.ErrNoRows) {
		return apiErr(c, http.StatusNotFound, errNoProject.Error())
	}
	return serverErr(c, err)
}

// RunOlderPrompt is what a run start did with the project's AI translations
// made with an older prompt, when the request named a decision (`kapi up
// --redraft`). Decision is keep or redraft; Count is how many it covered.
type RunOlderPrompt struct {
	Decision tool.OlderPrompt `json:"decision"`
	Count    int              `json:"count"`
}

// Why applyRunRedraft refused a decision.
var (
	errRedraftValue   = errors.New(`redraft must be "keep" or "redraft"`)
	errRedraftManager = errors.New("--redraft applies to the whole project, which needs the manage-project permission. " +
		"Run without it, or ask a project manager to decide on the project's Home page or to set " +
		`"When the AI prompt changes" in the project settings`)
)

// applyRunRedraft carries out the decision a run start names. keep stamps the
// project's AI translations made with an older prompt with the current
// contract, as Keep does. redraft translates them again, as Translate again
// does, and the run being started drafts them. Either is the project's
// decision for the current contract, so it needs the manage-project
// permission, and it is recorded with the person when it covered a
// translation. An empty decision does nothing.
func (s *Server) applyRunRedraft(c *echo.Context, projectID, stream, decision string) (*RunOlderPrompt, error) {
	if decision == "" {
		return nil, nil
	}
	d := tool.OlderPrompt(decision)
	if d != tool.OlderPromptKeep && d != tool.OlderPromptRedraft {
		return nil, errRedraftValue
	}
	if p, ok := principalOf(c); !ok || !p.Project.Has(platauth.PermManageProject) {
		s.emitAuthzDenied(c, platauth.PermManageProject, "insufficient_permissions")
		return nil, errRedraftManager
	}
	ctx := c.Request().Context()
	stream = runStream(stream)
	out := &RunOlderPrompt{Decision: d}
	label := "keep"
	if d == tool.OlderPromptKeep {
		n, err := s.ConvergenceRunStore.KeepOlderPromptTranslations(ctx, projectID, jobs.PromptContract())
		if err != nil {
			return nil, err
		}
		out.Count = n
	} else {
		label = "retranslate"
		older, err := s.ConvergenceRunStore.OlderPromptTranslations(ctx, projectID, jobs.PromptContract())
		if err != nil {
			return nil, err
		}
		if out.Count = older.Count; out.Count > 0 {
			if err := s.retranslateOlderPrompt(ctx, projectID, stream); err != nil {
				return nil, err
			}
		}
	}
	if out.Count > 0 {
		s.emitOlderPromptDecided(c, projectID, stream, label, out.Count)
	}
	return out, nil
}

// runRedraftErr answers a run start whose decision failed.
func runRedraftErr(c *echo.Context, err error) error {
	switch {
	case errors.Is(err, errRedraftValue):
		return apiErr(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, errRedraftManager):
		return deny(c, err.Error())
	}
	return olderPromptErr(c, err)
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
