package server

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/billing"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	"github.com/neokapi/neokapi/bowrain/termscope"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// The review plan's context step proposes target terms on its own. When a
// term scan of a project completes, a target language is added to it, or a
// push lands on its default stream, the server waits for the triggers to go
// quiet and then starts the whole-project proposal job
// (enqueueTermProposals) when a concept of the project with a source term has
// no proposal and no usable term in a target language, and the AI has not been
// asked about it as it stands (termproposal.Held.Asked). A job never starts
// while another started this way is queued or processing, nor while the
// workspace cannot pay for one; the plan's context step reports the reason
// instead, and the next trigger decides again.
//
// The job is the platform's, on behalf of the project: it records no person,
// and the cards of its proposals name termcandidate.ProposerIdentity. It runs
// on the AI provider the workspace saved for its own key, when it has one.

// termProposalsGroup is the durable consumer group that proposes a project's
// target terms. Stable by design (see convergeOnPushGroup): the group's cursor
// is keyed by this name.
const termProposalsGroup = "term-proposals-auto"

// propTermProposalJob is the last whole-project proposal job the server
// started for the project.
const propTermProposalJob = "review_term_proposal_job"

// termProposalQuiet is how long the triggers for one project must stay quiet
// before its proposal job starts, so a scan that completes right after a push
// starts one job, not two. A variable so tests can shorten it.
var termProposalQuiet = 30 * time.Second

// projectDebouncer runs a function once per key after the calls for that key
// stop for a quiet period. The zero value is ready to use.
type projectDebouncer struct {
	mu     sync.Mutex
	timers map[string]*time.Timer
}

// after runs fn once quiet has passed with no other call for key. A call
// while one waits replaces it and starts the wait again.
func (d *projectDebouncer) after(key string, quiet time.Duration, fn func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timers == nil {
		d.timers = map[string]*time.Timer{}
	}
	if t, ok := d.timers[key]; ok {
		t.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(quiet, func() {
		d.mu.Lock()
		if d.timers[key] == t {
			delete(d.timers, key)
		}
		d.mu.Unlock()
		fn()
	})
	d.timers[key] = t
}

// termProposalTrigger reports whether an event can leave a project's
// concepts waiting for a target term: a completed term scan, a target
// language added (by a member, not proposed for the recipe), or a push.
func termProposalTrigger(ev platev.Event) bool {
	switch ev.Type {
	case platev.EventContextScanCompleted, platev.EventPushCompleted:
		return true
	case platev.EventRecipeChanged:
		rc := platev.ParseRecipeChange(ev.Data)
		return rc.Source != recipeChangeSourceProposal && rc.Targets != nil && len(rc.Targets.Added()) > 0
	}
	return false
}

// subscribeTermProposals proposes a project's target terms after the events
// termProposalTrigger names. The handler always acknowledges: the job starts
// after a quiet period, and a job that could not start is logged; the next
// trigger decides again.
func (s *Server) subscribeTermProposals() {
	if s.EventBus == nil || s.ContentStore == nil {
		return
	}
	s.EventBus.SubscribeGroup(termProposalsGroup, func(ev platev.Event) error {
		if ev.ProjectID == "" || !termProposalTrigger(ev) {
			return nil
		}
		if ev.Type == platev.EventPushCompleted && ev.Data["stream"] != "" {
			// A push to another stream changes no concept the job reads.
			if proj, err := s.ContentStore.GetProject(context.Background(), ev.ProjectID); err != nil || proj == nil ||
				pushedStream(ev.Data["stream"], proj) != pushedStream("", proj) {
				return nil
			}
		}
		projectID, wsSlug := ev.ProjectID, ev.Data["workspace_slug"]
		s.proposeLater.after(projectID, termProposalQuiet, func() {
			// Timer callback: the job outlives the event that asked for it,
			// so no request context applies.
			s.maybeProposeTerms(context.Background(), projectID, wsSlug)
		})
		return nil
	})
}

// termProposalsWaiting counts the concept and language pairs of the project
// with no usable term and no proposal (termproposal.Held.Question), over the
// concepts that apply in the project (termscope.AppliesIn), and those among
// them the AI has not been asked about.
func termProposalsWaiting(concepts []termtypes.Concept, held termproposal.Held, proj *platstore.Project) (waiting, unasked int) {
	for i := range concepts {
		if !termscope.AppliesIn(concepts[i], proj.ID) {
			continue
		}
		for _, loc := range proj.TargetLanguages {
			q, ok := held.Question(concepts[i], proj.DefaultSourceLanguage, loc)
			if !ok {
				continue
			}
			waiting++
			if !held.Asked(q, "") {
				unasked++
			}
		}
	}
	return waiting, unasked
}

// lastTermProposals reads the project's last proposal job the server started.
func (s *Server) lastTermProposals(ctx context.Context, proj *platstore.Project, wsID string) *planScanDTO {
	id := proj.Properties[propTermProposalJob]
	if id == "" || s.ContextScanStore == nil {
		return nil
	}
	job, err := s.ContextScanStore.GetContextScanJob(ctx, id)
	if err != nil || job == nil || job.WorkspaceID != wsID {
		return nil
	}
	out := &planScanDTO{
		ID: job.ID, Status: string(job.Status), Progress: job.Progress,
		CreatedAt: job.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: job.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if job.Status == jobs.ContextScanStatusFailed && job.ErrorClass != "" {
		out.Error = resilience.PublicReason(resilience.FailureClass(job.ErrorClass), job.Error)
	}
	return out
}

// maybeProposeTerms starts the project's proposal job when a pair waits that
// the AI has not been asked about, and nothing holds the job back, records it on the project, and answers the job
// id, or "".
func (s *Server) maybeProposeTerms(ctx context.Context, projectID, wsSlug string) string {
	if s.ContextScanStore == nil || s.ContextScanQueue == nil || s.TermProposals == nil {
		return ""
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil || proj == nil {
		slog.WarnContext(ctx, "term proposals: could not load the project", "project", projectID, "error", err)
		return ""
	}
	if len(proj.TargetLanguages) == 0 {
		return ""
	}
	if last := s.lastTermProposals(ctx, proj, proj.WorkspaceID); last != nil && scanRunning(last.Status) {
		return ""
	}
	tb, err := s.projectTermsByID(ctx, proj.WorkspaceID, proj.ID)
	if err != nil || tb == nil {
		return ""
	}
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		slog.WarnContext(ctx, "term proposals: could not read the concepts", "project", proj.ID, "error", err)
		return ""
	}
	held, err := s.TermProposals.In(ctx, proj.WorkspaceID)
	if err != nil {
		slog.WarnContext(ctx, "term proposals: could not read what is proposed", "project", proj.ID, "error", err)
		return ""
	}
	_, unasked := termProposalsWaiting(concepts, held, proj)
	if unasked == 0 {
		return ""
	}
	wsSlug = s.workspaceSlug(ctx, wsSlug, proj.WorkspaceID)
	if reason, _ := s.termProposalsBlocked(ctx, proj.WorkspaceID, wsSlug); reason != "" {
		slog.InfoContext(ctx, "term proposals: due but waiting", "project", proj.ID, "pairs", unasked, "reason", reason)
		return ""
	}
	jobID, started, err := s.enqueueTermProposals(ctx, proj.WorkspaceID, wsSlug, proj, jobs.TermProposalRequest{})
	if err != nil || !started {
		slog.WarnContext(ctx, "term proposals: could not start", "project", proj.ID, "error", err)
		return ""
	}
	if err := s.updatePlanProperties(ctx, proj.ID, map[string]string{propTermProposalJob: jobID}); err != nil {
		slog.WarnContext(ctx, "term proposals: could not record the job", "project", proj.ID, "job", jobID, "error", err)
	}
	slog.InfoContext(ctx, "term proposals: started", "project", proj.ID, "pairs", unasked, "job", jobID)
	return jobID
}

// termProposalsBlocked returns what keeps a job that proposes terms from
// running now, as termScanBlocked does for a scan. The job runs on the provider
// the workspace saved for its own key when it has one. It then needs neither
// the platform's provider nor credits, and the AI limit counts only for a
// provider that costs something.
func (s *Server) termProposalsBlocked(ctx context.Context, wsID, wsSlug string) (string, time.Time) {
	cfg, own := s.workspaceProviderConfig(ctx, wsID)
	switch {
	case !own:
		return s.termScanBlocked(ctx, wsID, wsSlug)
	case aiprovider.IsMetered(aiprovider.ProviderID(cfg.Type)) && s.aiLimitSpent(ctx, wsID):
		return scanWaitingQuota, jobs.QuotaResetsAt(time.Now())
	}
	return "", time.Time{}
}

// termProposalsNeedCredits reports whether a job that proposes terms would run
// on the platform's provider in a workspace with no credits left.
func (s *Server) termProposalsNeedCredits(ctx context.Context, wsID string) bool {
	if _, own := s.workspaceProviderConfig(ctx, wsID); own {
		return false
	}
	return s.insufficientPlatformCredits(ctx, wsID, "platform")
}

// guardTermProposalCredits is billing.QuotaGuard for the route that starts
// such a job. A workspace with its own key passes.
func (s *Server) guardTermProposalCredits() echo.MiddlewareFunc {
	guard := billing.QuotaGuard(s.BillingStore)
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		guarded := guard(next)
		return func(c *echo.Context) error {
			wsID, _ := c.Get("workspace_id").(string)
			if _, own := s.workspaceProviderConfig(c.Request().Context(), wsID); own {
				return next(c)
			}
			return guarded(c)
		}
	}
}

// planProposals sets the context's proposal job and, while pairs wait for a
// proposed term and no job runs, why none starts: waiting_quota (with
// quota_resets_at), waiting_credits or no_ai. The error of a job that failed
// on the workspace's own provider stays only while pairs wait.
func (s *Server) planProposals(ctx context.Context, wsID, wsSlug string, proj *platstore.Project, k *planContextDTO) {
	k.Proposals = s.lastTermProposals(ctx, proj, wsID)
	if k.Proposals != nil && k.Proposable == 0 {
		k.Proposals.Error = ""
	}
	if k.Proposable == 0 || (k.Proposals != nil && scanRunning(k.Proposals.Status)) {
		return
	}
	reason, resets := s.termProposalsBlocked(ctx, wsID, wsSlug)
	if reason == "" {
		return
	}
	k.ProposalsWaiting = reason
	if reason == scanWaitingQuota {
		k.QuotaResetsAt = resets.UTC().Format(time.RFC3339)
	}
}
