package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/billing"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/reviewdeck"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// fixCandidatesResponse is what the fix sheet offers for one translation.
type fixCandidatesResponse struct {
	BlockID        string      `json:"block_id"`
	Locale         string      `json:"locale"`
	Reason         string      `json:"reason,omitempty"`
	SourceRevision string      `json:"source_revision"`
	TargetRevision string      `json:"target_revision"`
	CurrentRuns    []model.Run `json:"current_runs"`
	CurrentText    string      `json:"current_text"`
	// CurrentEditText is the draft in the placeholder form a set_content text
	// takes.
	CurrentEditText string `json:"current_edit_text"`
	reviewdeck.FixCandidatesResult
}

// HandleGetFixCandidates answers the ready-made corrections for one block's
// translation (reviewdeck.FixCandidates). They are the term fix from the
// workspace's word rules for the language, and what the content memory holds
// approved for the same words or for this text before it changed. With
// ai=true they include a rewrite for the reason given,
// drafted by the workspace's AI provider under the governance a translation
// of the block is drafted under.
// When the workspace has no credits left, a note has the reason in place of the
// rewrite.
//
// GET /:ws/:id/blocks/:ref/:bid/fix-candidates?locale=nb&reason=wrong_term&ai=false
func (s *Server) HandleGetFixCandidates(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	loc := strings.TrimSpace(c.QueryParam("locale"))
	if loc == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "locale is required"})
	}
	if err := s.requireLanguagePermission(c, platauth.PermReview, loc); err != nil {
		return err
	}
	reason, err := reviewdeck.ParseFixReason(c.QueryParam("reason"))
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	withAI := false
	if raw := c.QueryParam("ai"); raw != "" {
		if withAI, err = strconv.ParseBool(raw); err != nil {
			return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "ai is true or false"})
		}
	}
	ctx := c.Request().Context()
	pid := projectParam(c)
	stream := streamParam(c)
	ws := c.Param("ws")
	wsID, _ := c.Get("workspace_id").(string)
	sb, err := s.ContentStore.GetBlock(ctx, pid, stream, c.Param("bid"))
	if err != nil {
		return notFoundOr(c, err, "block")
	}
	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil {
		return notFoundOr(c, err, "project")
	}
	b := sb.Block
	target := model.LocaleID(loc)

	viewed, err := s.listInView(c)
	if err != nil {
		return err
	}
	req := reviewdeck.FixCandidatesRequest{
		MemoryProjects:  viewed.memory(),
		Block:           b,
		Source:          proj.DefaultSourceLanguage,
		Target:          target,
		Reason:          reason,
		MemoryProjectID: proj.ID,
		Note:            func(kind reviewdeck.FixKind, err error) string { return fixNote(ctx, proj.ID, kind, err) },
	}
	var notes []string
	// Without credits there is no rewrite. The other fixes use no AI and stay.
	if withAI && billing.OutOfCredits(c, s.BillingStore, s.billingGuardEvent()) {
		withAI = false
		notes = append(notes, noCreditsNote)
	}
	profile, perr := s.fixVoiceProfile(ctx, proj, stream, sb.ItemName, target)
	if perr != nil {
		notes = append(notes, unreadNote(ctx, "the voice", perr, "project", proj.ID))
	}
	if rules, rerr := s.workspaceWordRules(ctx, ws, proj.ID, target); rerr != nil {
		notes = append(notes, unreadNote(ctx, "the word rules", rerr, "project", proj.ID))
	} else {
		req.TermRules = append(voicescope.WordRuleSets(rules), coreprofile.CarriedRuleSets(profile)...)
	}
	if s.wsStores != nil && ws != "" {
		if tm, merr := s.wsStores.getMemory(ctx, ws); merr == nil {
			req.Memory = tm
		} else if !errors.Is(merr, errNoPgDB) {
			notes = append(notes, unreadNote(ctx, "the content memory", merr, "project", proj.ID))
		}
	}

	var usage aiprovider.TokenUsage
	if withAI {
		if issues, cerr := runChecksOnBlock(ctx, b, pointChecks{TargetLocale: target}); cerr == nil {
			for _, issue := range issues {
				req.Findings = append(req.Findings, fmt.Sprintf("[%s] %s", issue.Severity, issue.Message))
			}
		}
		req.AI = s.fixAIChain(ctx, proj, stream, sb, wsID, ws, target, &usage)
	}

	res, err := reviewdeck.FixCandidates(ctx, req)
	if err != nil {
		return serverErr(c, err)
	}
	if withAI {
		s.meterFixAI(ctx, wsID, ws, proj.ID, loc, usage)
	}
	res.Notes = append(notes, res.Notes...)

	current := b.TargetRuns(target)
	if current == nil {
		current = []model.Run{}
	}
	return c.JSON(http.StatusOK, fixCandidatesResponse{
		BlockID:             b.ID,
		Locale:              loc,
		Reason:              string(reason),
		SourceRevision:      check.SourceRevision(b, proj.DefaultSourceLanguage),
		TargetRevision:      store.TargetRevision(sb, target),
		CurrentRuns:         current,
		CurrentText:         model.RenderRunsWithData(current),
		CurrentEditText:     model.RunsEditText(current),
		FixCandidatesResult: *res,
	})
}

// noCreditsNote is the note of a review without AI credits. The phone app shows it, so
// it does not lead to a purchase (App Store Review Guidelines 3.1.1(a)).
const noCreditsNote = "no AI rewrite: this workspace has no AI credits left"

// fixNote words why a kind of candidate is missing. A refusal and a model that
// answered with nothing say so themselves, and a provider's failure gets the
// reason a failed job gets.
func fixNote(ctx context.Context, projectID string, kind reviewdeck.FixKind, err error) string {
	if kind == reviewdeck.FixMemory {
		return unreadNote(ctx, "the content memory", err, "project", projectID)
	}
	if why, ok := refusal.Of(err); ok {
		return "no AI rewrite: " + why.Error()
	}
	if errors.Is(err, reviewdeck.ErrEmptyRewrite) {
		return "no AI rewrite: " + reviewdeck.ErrEmptyRewrite.Error()
	}
	if class := resilience.ClassifyFailure(err, true); class != resilience.FailureOwn {
		slog.WarnContext(ctx, "fix candidates: the AI provider made no rewrite", "project", projectID, "error", err)
		return "no AI rewrite: " + resilience.PublicReason(class, "")
	}
	slog.ErrorContext(ctx, "fix candidates: no AI rewrite was made", "project", projectID, "error", err)
	return "no AI rewrite could be made; try again"
}

// fixVoiceProfile is the voice in force where the block's item sits, the one
// the ship gate holds the fixed translation to. It is nil where none is bound.
func (s *Server) fixVoiceProfile(ctx context.Context, proj *store.Project, stream, item string, loc model.LocaleID) (*coreprofile.VoiceProfile, error) {
	if s.VoiceStore == nil {
		return nil, nil
	}
	noWords := func(model.LocaleID) []coreprofile.TermRule { return nil }
	voices, err := s.readGateVoices(ctx, proj, stream, proj.WorkspaceID, []model.LocaleID{loc}, noWords)
	if err != nil {
		return nil, err
	}
	at := voices.in(voices.collection(item), loc)
	if at.unusable {
		return nil, refusal.New(at.why)
	}
	return at.profile, nil
}

// fixAIChain builds the one-block translate an AI fix candidate is drafted
// with: the workspace's platform AI provider, and the translate config an
// editor translation of the block is built with (voice, terms, memory, the blocks
// beside the block), with the fix instruction on top. Its tokens are added to
// usage.
func (s *Server) fixAIChain(ctx context.Context, proj *store.Project, stream string, sb *venue.StoredBlock, wsID, ws string, target model.LocaleID, usage *aiprovider.TokenUsage) reviewdeck.FixAIChain {
	return func(ctx2 context.Context, instruction string) ([]tool.Tool, func(), error) {
		prov, err := s.flowAIProvider(ctx2, wsID, "")
		if err != nil {
			return nil, nil, err
		}
		if prov == nil {
			return nil, nil, refusal.New("no AI provider is configured for this workspace")
		}
		cfg, err := editorTranslateConfig(ctx, s.ContentStore, s.editorVoiceContext(), proj, proj.ID, stream, sb.ItemName, wsID, ws,
			TranslateRequest{TargetLocale: string(target), BatchSize: 1}, nil)
		if err != nil {
			return nil, nil, err
		}
		if cfg.Document, err = jobs.DocumentAround(ctx2, s.checkBinding(ws), proj, stream, sb, target); err != nil {
			return nil, nil, err
		}
		cfg.Instruction = instruction
		cfg.SourceLocale = proj.DefaultSourceLanguage
		cfg.TargetLocale = target
		tl := tools.NewAITranslateTool(prov, cfg)
		return []tool.Tool{tl}, func() { *usage = usage.Add(tl.TotalUsage()) }, nil
	}
}

// meterFixAI records the tokens an AI fix candidate spent, as an editor
// translation records them: the abuse cap sees every call, and the platform
// key's tokens are deducted from the workspace's credits.
func (s *Server) meterFixAI(ctx context.Context, wsID, ws, projectID, loc string, usage aiprovider.TokenUsage) {
	if usage.TotalTokens() == 0 {
		return
	}
	if s.QuotaStore != nil {
		if err := s.QuotaStore.RecordUsage(ctx, jobs.AIUsageRecord{
			WorkspaceID: wsID, ProjectID: projectID, Operation: "fix",
			PromptTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, TotalTokens: usage.TotalTokens(),
			ReasoningTokens: usage.ReasoningTokens,
		}); err != nil {
			slog.WarnContext(ctx, "fix candidates: record AI usage failed", "workspace", ws, "error", err)
		}
	}
	refID := fmt.Sprintf("%s:fix:%s:%s", projectID, loc, id.New())
	s.BillingHooks.DeductTokens(ctx, wsID, usage.TotalTokens(), "ai_fix", refID)
}
