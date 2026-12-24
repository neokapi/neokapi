package server

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
)

// The correction-learning loop's events. rule_promoted lives with the
// correction handlers; rejection is its counterpart, and rule_auto_promoted
// names events the audit log holds (platev.EventVoiceRuleAutoPromoted). All carry the "voice." prefix so voice automations react.
const (
	EventVoiceRuleRejected     = platev.EventVoiceRuleRejected
	EventVoiceRuleAutoPromoted = platev.EventVoiceRuleAutoPromoted
)

// HandleListCandidates returns the correction-derived candidate rules for a
// profile, each annotated with the team's decision (pending/approved/rejected/
// promoted). Candidates are derived live from the workspace's correction stream
// and joined with this profile's recorded decisions. By default only candidates
// still needing a human (pending/approved) are returned; ?all=true includes the
// full history.
func (s *Server) HandleListCandidates(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "voice not configured"})
	}
	profileID := c.Param("id")
	wsID, _ := c.Get("workspace_id").(string)

	minCount := 3
	if mc := c.QueryParam("min_count"); mc != "" {
		if parsed, err := strconv.Atoi(mc); err == nil && parsed > 0 {
			minCount = parsed
		}
	}
	includeResolved := boolParam(c, "all")

	ctx := c.Request().Context()
	profile, err := s.requestVoice(c).GetProfile(ctx, profileID)
	if err != nil || !profileInRequestWorkspace(c, profile) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "voice profile not found"})
	}
	suggestions, err := s.VoiceStore.GetSuggestedRules(ctx, wsID, minCount)
	if err != nil {
		return serverErr(c, err)
	}
	decisions, err := s.requestVoice(c).ListRuleDecisions(ctx, profileID)
	if err != nil {
		return serverErr(c, err)
	}
	candidates := coreprofile.MergeCandidates(suggestions, decisions, includeResolved)
	return c.JSON(http.StatusOK, candidates)
}

// HandleRejectSuggestedRule records a reviewer's decision to decline a
// correction-derived candidate. The rejection persists so the same term stops
// re-surfacing in the candidate list, and emits voice.rule_rejected.
func (s *Server) HandleRejectSuggestedRule(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageVoice); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "voice not configured"})
	}
	var req PromoteRuleRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Term == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "term is required"})
	}

	profileID := c.Param("id")
	profile, err := s.requestVoice(c).GetProfile(c.Request().Context(), profileID)
	if err != nil || !profileInRequestWorkspace(c, profile) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "voice profile not found"})
	}
	userID, _ := c.Get("user_id").(string)
	wsID, _ := c.Get("workspace_id").(string)
	decision := &coreprofile.RuleDecision{
		ProfileID:       profileID,
		Term:            req.Term,
		Replacement:     req.Replacement,
		Dimension:       req.Dimension,
		Status:          coreprofile.RuleDecisionRejected,
		CorrectionCount: req.CorrectionCount,
		DecidedBy:       userID,
		DecidedAt:       time.Now().UTC(),
	}
	if err := s.requestVoice(c).RecordRuleDecision(c.Request().Context(), decision); err != nil {
		return serverErr(c, err)
	}
	s.publishVoiceRuleEvent(c, EventVoiceRuleRejected, platev.ContextOpDrop, wsID, userID, profileID, req.Term, req.Replacement)
	return c.JSON(http.StatusOK, decision)
}

// EvaluateRuleRequest is the body for a blast-radius preview: which rule, against
// which project content.
type EvaluateRuleRequest struct {
	Term        string `json:"term"`
	Replacement string `json:"replacement"`
	ProjectID   string `json:"project_id"`
	Stream      string `json:"stream,omitempty"`
}

// HandleEvaluateRulePromotion computes the blast radius of promoting a candidate
// rule. It runs the workspace terms store's word rules over the project's stored
// content with and without the rule. It reports how many blocks the change would
// newly flag, what it resolves, and the per-item breakdown: the number a
// reviewer sees before the rule lands. Nothing is persisted.
func (s *Server) HandleEvaluateRulePromotion(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageVoice); err != nil {
		return err
	}
	if s.VoiceStore == nil || s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "voice or content store not configured"})
	}
	var req EvaluateRuleRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	if req.Term == "" || req.ProjectID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "term and project_id are required"})
	}

	ctx := c.Request().Context()
	profile, err := s.requestVoice(c).GetProfile(ctx, c.Param("id"))
	if err != nil || !profileInRequestWorkspace(c, profile) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "voice profile not found"})
	}
	project, err := s.ContentStore.GetProject(ctx, req.ProjectID)
	if err != nil || project == nil || project.WorkspaceID != profile.Scope {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
	}
	// The evaluation reads the project's content, so the caller needs view
	// permission on it.
	if err := s.requireLandingPermission(c, project.ID, platauth.PermViewContent); err != nil {
		return err
	}
	rules, err := s.workspaceWordRules(ctx, c.Param("ws"), project.ID, project.DefaultSourceLanguage)
	if err != nil {
		return serverErr(c, err)
	}
	baseline := voicescope.WordRuleSets(rules)
	candidate := coreprofile.CandidateWithRule(baseline, coreprofile.SuggestedRule{Term: req.Term, Replacement: req.Replacement})

	// Walked a batch at a time, projecting as it goes: the evaluation wants an
	// id, a name, the source text and, where they hold a character reference,
	// the source runs (coreprofile.EvalBlockFor). Holding the stored blocks
	// those came from (runs, every target, properties, annotations) alongside
	// the projection meant paying for the corpus twice to look at part of it
	// once.
	var blocks []coreprofile.EvalBlock
	err = store.EachBlockBatch(ctx, s.ContentStore,
		store.BlockQuery{ProjectID: req.ProjectID, Stream: req.Stream},
		store.DefaultBlockBatch,
		func(batch []*venue.StoredBlock) error {
			for _, sb := range batch {
				if sb == nil || sb.Block == nil {
					continue
				}
				blocks = append(blocks, coreprofile.EvalBlockFor(sb.Block, sb.ItemName, sb.ItemName))
			}
			return nil
		})
	if err != nil {
		return serverErr(c, err)
	}
	radius := coreprofile.EvaluateBlastRadius(blocks, baseline, candidate)
	return c.JSON(http.StatusOK, radius)
}

// publishVoiceRuleEvent emits a voice rule lifecycle event, if an event bus is
// configured. Shared by the reject/promote/auto-promote paths. The event
// carries the context change it makes (platev.ContextChange), so the activity
// recorder files it as one.
func (s *Server) publishVoiceRuleEvent(c *echo.Context, t platev.EventType, op platev.ContextOperation, wsID, userID, profileID, term, replacement string) {
	if s.EventBus == nil {
		return
	}
	change := voiceRuleChange(c, op, term)
	change.Extra = map[string]string{
		"profile_id":  profileID,
		"term":        term,
		"replacement": replacement,
	}
	meta := requestMeta(c)
	s.EventBus.Publish(platev.Event{
		ID:           id.New(),
		Type:         t,
		Source:       "brand",
		ProjectID:    wsID,
		WorkspaceID:  wsID,
		Actor:        userID,
		Data:         change.Data(),
		ResourceType: "voice_profile",
		ResourceID:   profileID,
		Timestamp:    time.Now().UTC(),
		RequestID:    meta.RequestID,
		IP:           meta.IP,
		UserAgent:    meta.UserAgent,
	})
}

// driftConfigFromQuery reads drift-detection settings from query params, falling
// back to the analyzer's defaults (7-day recent window, 10-point drop).
func driftConfigFromQuery(c *echo.Context) (coreprofile.DriftConfig, int) {
	cfg := coreprofile.DriftConfig{}
	days := 30
	if v := c.QueryParam("days"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			days = n
		}
	}
	if v := c.QueryParam("recent_days"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.RecentDays = n
		}
	}
	if v := c.QueryParam("min_score"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.MinScore = n
		}
	}
	if v := c.QueryParam("drop_points"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.DropPoints = n
		}
	}
	return cfg, days
}

// HandleGetVoiceDrift returns the current voice compliance drift analysis
// for a project, the recent vs. baseline average and whether compliance has
// drifted. Safe/read-only: it never fires an alert (use drift-check for that).
func (s *Server) HandleGetVoiceDrift(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "voice not configured"})
	}
	projectID := c.Param("id")
	cfg, days := driftConfigFromQuery(c)
	trends, err := s.VoiceStore.GetScoreTrends(c.Request().Context(), projectID, days)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, coreprofile.AnalyzeDrift(trends, cfg))
}

// HandleRunVoiceDriftCheck runs the drift analysis and, when compliance has
// drifted, publishes voice.drift so automations and notifications react.
// This is the action a scheduled job (or a dashboard "check now") invokes; the
// GET variant is the safe read.
func (s *Server) HandleRunVoiceDriftCheck(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageVoice); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "voice not configured"})
	}
	projectID := c.Param("id")
	cfg, days := driftConfigFromQuery(c)
	trends, err := s.VoiceStore.GetScoreTrends(c.Request().Context(), projectID, days)
	if err != nil {
		return serverErr(c, err)
	}
	result := coreprofile.AnalyzeDrift(trends, cfg)
	if result.Drifted && s.EventBus != nil {
		userID, _ := c.Get("user_id").(string)
		s.EventBus.Publish(platev.Event{
			ID:        id.New(),
			Type:      platev.EventVoiceDrift,
			Source:    "brand",
			ProjectID: projectID,
			Actor:     userID,
			Data: map[string]string{
				"project_id":   projectID,
				"recent_avg":   strconv.FormatFloat(result.RecentAvg, 'f', 1, 64),
				"baseline_avg": strconv.FormatFloat(result.BaselineAvg, 'f', 1, 64),
				"drop":         strconv.FormatFloat(result.Drop, 'f', 1, 64),
				"reason":       result.Reason,
			},
			Timestamp: time.Now().UTC(),
		})
	}
	return c.JSON(http.StatusOK, result)
}

// maybeProposeRule acts on the profile's autonomy threshold after a
// correction is stored: when the corrections behind its term reach the
// threshold and no decision on the term is recorded, the rule is filed as a
// candidate of the project the correction was made in
// (termcandidate.FileRule). The candidate is a suggestion. It fails no check
// until a person keeps it on the review deck, which records the decision
// (recordRuleKept). It returns the rule's term when it filed one. A failure
// is logged and never fails the correction already stored.
func (s *Server) maybeProposeRule(ctx *echo.Context, profile *coreprofile.VoiceProfile, wsID, projectID string, correction *coreprofile.Correction) (string, bool) {
	if profile == nil || profile.Autonomy.AutoPromoteAtCount <= 0 || s.wsStores == nil || s.ContentStore == nil {
		return "", false
	}
	rctx := ctx.Request().Context()
	suggestions, err := s.VoiceStore.GetSuggestedRules(rctx, wsID, profile.Autonomy.AutoPromoteAtCount)
	if err != nil {
		return "", false
	}
	for _, sug := range suggestions {
		if sug == nil || !strings.EqualFold(sug.Term, correction.OriginalText) {
			continue
		}
		if !profile.ShouldAutoPromote(*sug) {
			return "", false
		}
		// A term a person already decided is not proposed again.
		if existing, _ := s.voiceIn(wsID).GetRuleDecision(rctx, profile.ID, sug.Term); existing != nil {
			return "", false
		}
		project, err := s.ContentStore.GetProject(rctx, projectID)
		if err != nil || project == nil || project.WorkspaceID != wsID {
			return "", false
		}
		tb, err := s.wsStores.getTerms(rctx, ctx.Param("ws"))
		if err != nil {
			slog.WarnContext(rctx, "voice: open the terms store to propose a rule", "profile_id", profile.ID, "error", err)
			return "", false
		}
		rule := *sug
		rule.Term, rule.Replacement = strings.TrimSpace(rule.Term), strings.TrimSpace(rule.Replacement)
		// The candidate is filed on the server's own account, as the context
		// scan files its own, and names the members whose corrections
		// produced it.
		sysCtx := principal.WithContext(rctx, principal.SystemOf(project.ID))
		res, err := termcandidate.FileRule(sysCtx, tb, project.ID, projectSourceLocale(project), profile.ID, rule,
			sug.CorrectedBy, termcandidate.Rejected(project.Properties), time.Now().UTC())
		if err != nil {
			slog.WarnContext(rctx, "voice: propose a rule", "profile_id", profile.ID, "term", sug.Term, "error", err)
			return "", false
		}
		if res.Filed == "" {
			return "", false
		}
		s.publishKnowledgeEvents(ctx, []knowledge.MergeEvent{
			conceptEvent(knowledge.EventConceptCreated, wsID, res.Filed, ""),
		})
		return rule.Term, true
	}
	return "", false
}

// projectSourceLocale is a project's source language, English when it names
// none, as the context scan files its candidates in.
func projectSourceLocale(p *store.Project) model.LocaleID {
	if p.DefaultSourceLanguage != "" {
		return p.DefaultSourceLanguage
	}
	return model.LocaleEnglish
}
