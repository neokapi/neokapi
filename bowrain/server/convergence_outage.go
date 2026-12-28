package server

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/core/convergence"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// Holds on the platform's AI outage.
//
// A job that fails for good on an account-level refusal of the platform's AI
// key (resilience.FailurePlatformAI) holds its run's work instead of failing
// it. The run's unstarted jobs are taken back (DeleteUnstartedPushJobs), the
// items and language it was drafting are held with ai_unavailable, the run
// parks, and the worker records a suspected outage (jobs.AIOutageStore).
//
// On each tick one server confirms a suspicion with a probe, alerts the
// operators once per outage, probes an open outage with backoff, or releases
// one stream's held work and starts its run (convergence_holds.go).

// StallAIUnavailable is the stall reason of a run whose work is held on the
// platform's AI outage, and the hold reason of that work. The wire value is
// fixed: it is carried on run events and persisted on run rows and on the
// needs-work set.
const StallAIUnavailable convergence.StallReason = "ai_unavailable"

// outageHold is the stop that holds a run's work on the outage. cause is the
// raw failure the operator reads; the run carries only the plain sentence.
func outageHold(cause string) *stallError {
	return &stallError{
		reason:  StallAIUnavailable,
		message: resilience.ReasonAIUnavailable,
		hold:    true,
		cause:   cause,
	}
}

// jobFailureClass is the class the worker recorded with a failed job's
// failure. A job recorded without one is the work's own: the hold decision
// never reads the error's text, which can carry the tenant's content.
func jobFailureClass(j *jobs.TranslationJob) resilience.FailureClass {
	return resilience.FailureClass(j.ErrorClass)
}

// StallProviderQuota is the stall reason of a run whose work is held because
// the AI provider the workspace configured refused for a used-up quota
// (jobs.TranslationJob.ErrorQuota), and the hold reason of that work. A
// change to the workspace's provider configuration releases it. The wire
// value is fixed: it is carried on run events and persisted on run rows and
// on the needs-work set.
const StallProviderQuota convergence.StallReason = "provider_quota"

// errStallProviderQuota holds a run's work on the workspace's provider quota.
var errStallProviderQuota = &stallError{
	reason:  StallProviderQuota,
	message: "AI provider quota used up. The AI provider configured for this workspace has no quota left. Work so far is saved; it continues when the workspace's AI provider settings change",
	hold:    true,
}

// errStallNeedsAIKey holds a run's work when the AI provider the workspace
// configured refused it for any other account reason: a key it does not
// accept, a model it does not offer, a rate limit past the retries.
var errStallNeedsAIKey = &stallError{
	reason:  convergence.StallNeedsAIKey,
	message: "the AI provider configured for this workspace rejected the request. Check its key and model in the workspace's AI settings; the work continues when they change",
	hold:    true,
}

// providerHoldReasons are the hold reasons a change to a workspace's AI
// provider configuration releases.
var providerHoldReasons = []string{convergence.StallNeedsAIKey, StallProviderQuota}

// aiOutageStop returns the stop that holds a run's work when one of a pass's
// jobs failed on an account rather than on its item: the platform's AI
// outage (ai_unavailable), the workspace's own provider refusing for a quota
// (provider_quota) or for another account reason (needs_ai_key), the
// workspace's usage limit (quota_exceeded), its credits (needs_credits) or the end of
// its plan (read_only).
// The rest of the run would meet the same refusal. The outage wins over the
// others, because it alerts the operators. nil when every failure is the
// item's own.
func aiOutageStop(jobList []*jobs.TranslationJob) *stallError {
	var stop *stallError
	for _, j := range jobList {
		if j.Status != jobs.StatusFailed {
			continue
		}
		var this *stallError
		switch jobFailureClass(j) {
		case resilience.FailurePlatformAI:
			return outageHold(j.Error)
		case resilience.FailureWorkspaceAI:
			this = errStallNeedsAIKey
			if j.ErrorQuota {
				this = errStallProviderQuota
			}
		case resilience.FailureUsageLimit:
			this = errStallQuotaExceeded
		case resilience.FailureNeedsCredits:
			this = errStallNeedsCredits
		case resilience.FailureReadOnly:
			this = errStallReadOnly
		}
		if stop == nil {
			stop = this
		}
	}
	return stop
}

// holdUnstartedJobs takes back a push's jobs that never started once its run
// has stopped, so a worker does not take them to the service, and nothing
// reports them as failed. The run that comes next derives its own work afresh.
func (o *convergenceOrchestrator) holdUnstartedJobs(ctx context.Context, pushID string) {
	store := o.server.JobStore
	if store == nil || pushID == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	n, err := store.DeleteUnstartedPushJobs(ctx, pushID)
	if err != nil {
		slog.WarnContext(ctx, "convergence: taking back unstarted jobs failed", "push_id", pushID, "error", err)
		return
	}
	if n > 0 {
		slog.InfoContext(ctx, "convergence: took back unstarted jobs of a stopped run",
			"push_id", pushID, "jobs", n)
	}
}

// recordOutageHold counts a run whose work the outage held. It opens nothing:
// the worker recorded the suspicion, and the monitor's probe confirms it.
// cause is empty for a hold because the outage was already open.
func (o *convergenceOrchestrator) recordOutageHold(ctx context.Context, projectID, stream, cause string) {
	slog.WarnContext(ctx, "convergence: work held on the AI outage",
		"project", projectID, "stream", stream, "error", cause)
	st := o.server.AIOutage
	if st == nil {
		return
	}
	if err := st.AddHold(ctx); err != nil {
		slog.WarnContext(ctx, "convergence: counting a hold failed", "project", projectID, "error", err)
	}
}

// aiOutageOpen reports whether the platform's AI outage is open. A read that
// fails reports closed: the worker meets the outage again if it is real.
func (s *Server) aiOutageOpen(ctx context.Context) bool {
	if s.AIOutage == nil {
		return false
	}
	open, err := s.AIOutage.Open(ctx)
	if err != nil {
		slog.WarnContext(ctx, "reading the AI outage failed; treating the service as available", "error", err)
		return false
	}
	return open
}

// errOutageOpen is the cause a hold records when the outage was already open:
// nothing new was refused, so the outage's cause stands.
const errOutageOpen = ""

// outageSettings tunes the outage monitor. Tests shorten them.
type outageSettings struct {
	// tick is how often each server looks at the outage.
	tick time.Duration
	// alertAfter is how long an outage is open before its alert goes out,
	// so the alert can say how many runs it held.
	alertAfter time.Duration
	// probeBase and probeCeiling bound the backoff between probes.
	probeBase    time.Duration
	probeCeiling time.Duration
	// releaseEvery is the pace of the outage's release across the platform:
	// at most one stream's held work starts again per interval, whichever
	// server starts it.
	releaseEvery time.Duration
	// budgetEvery is how often each server rechecks the credits and quota
	// of the workspaces with held work.
	budgetEvery time.Duration
	// probe asks the AI service for the least it can answer. nil uses the
	// platform's configured provider.
	probe func(ctx context.Context) error
	// alert tells the operators an outage began. nil logs it at error level
	// and reports it to Sentry.
	alert func(jobs.AIOutage)
}

func defaultOutageSettings() outageSettings {
	return outageSettings{
		tick:         15 * time.Second,
		alertAfter:   time.Minute,
		probeBase:    30 * time.Second,
		probeCeiling: 15 * time.Minute,
		releaseEvery: 20 * time.Second,
		budgetEvery:  time.Minute,
	}
}

// StartHoldMonitor starts the loop that alerts on, probes, and recovers from
// the platform's AI outage on this server, and releases held work whose gate
// has opened. Close stops it.
func (o *convergenceOrchestrator) StartHoldMonitor() {
	if o.server.ConvergenceRunStore == nil || o.stopOutage != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	o.stopOutage = cancel
	o.outageDone = make(chan struct{})
	go func() {
		defer close(o.outageDone)
		ticker := time.NewTicker(o.outage.tick)
		defer ticker.Stop()
		var budgetAt time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				_ = observe.Contain(ctx, "convergence outage watch", func() error {
					o.outageTick(ctx)
					if now.Sub(budgetAt) >= o.outage.budgetEvery {
						budgetAt = now
						o.releaseBudgetHolds(ctx, "")
					}
					return nil
				})
			}
		}
	}()
}

// outageTick is one look at the outage: confirm a suspicion, alert if due,
// probe if due, and release one stream's held work when the service is back.
func (o *convergenceOrchestrator) outageTick(ctx context.Context) {
	st := o.server.AIOutage
	if st == nil {
		return
	}
	if out, ok, err := st.ClaimAlert(ctx, o.outage.alertAfter); err != nil {
		slog.WarnContext(ctx, "AI outage: claiming the alert failed", "error", err)
	} else if ok {
		o.alertOutage(out)
	}
	o.confirmSuspicion(ctx)

	open, err := st.Open(ctx)
	if err != nil {
		slog.WarnContext(ctx, "AI outage: reading the state failed", "error", err)
		return
	}
	if open && !o.probeOutage(ctx) {
		return
	}
	o.releaseOutageHolds(ctx)
}

// confirmSuspicion probes the service when a job recorded a suspected outage
// and this server claimed the confirming probe. Only a probe the service
// refuses on the account (resilience.FailurePlatformAI, read from the probe
// error's types) opens the outage; any other answer clears the suspicion.
func (o *convergenceOrchestrator) confirmSuspicion(ctx context.Context) {
	st := o.server.AIOutage
	cause, ok, err := st.ClaimConfirm(ctx, o.outage.probeBase)
	if err != nil {
		slog.WarnContext(ctx, "AI outage: claiming the confirming probe failed", "error", err)
		return
	}
	if !ok {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	perr := o.probeAI(pctx)
	if resilience.ClassifyFailure(perr, true) != resilience.FailurePlatformAI {
		slog.InfoContext(ctx, "AI outage: a job's refusal was not confirmed by the probe; nothing held beyond its run",
			"job_error", cause, "probe_error", perr)
		return
	}
	entered, err := st.Enter(ctx, cause)
	if err != nil {
		slog.WarnContext(ctx, "AI outage: opening the outage failed", "error", err)
		return
	}
	if entered {
		slog.WarnContext(ctx, "AI outage began: the probe confirmed a job's refusal",
			"job_error", cause, "probe_error", perr)
	}
}

// probeOutage probes the service when a probe is due and this server claimed
// it, and closes the outage when the service answers. It reports whether the
// outage is closed.
func (o *convergenceOrchestrator) probeOutage(ctx context.Context) bool {
	st := o.server.AIOutage
	out, ok, err := st.ClaimProbe(ctx, o.outage.probeBase, o.outage.probeCeiling)
	if err != nil {
		slog.WarnContext(ctx, "AI outage: claiming a probe failed", "error", err)
		return false
	}
	if !ok {
		return false
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if perr := o.probeAI(pctx); perr != nil {
		slog.InfoContext(ctx, "AI outage: the service still refuses",
			"probe", out.Probes, "error", perr)
		return false
	}
	prev, ok, err := st.Recover(ctx)
	if err != nil {
		slog.WarnContext(ctx, "AI outage: recording the recovery failed", "error", err)
		return false
	}
	if ok {
		slog.WarnContext(ctx, "AI outage ended",
			"lasted", time.Since(prev.StartedAt).Round(time.Second).String(),
			"held_runs", prev.Holds, "probes", prev.Probes)
	}
	return true
}

// probeAI asks the AI service for the least it can answer.
func (o *convergenceOrchestrator) probeAI(ctx context.Context) error {
	if o.outage.probe != nil {
		return o.outage.probe(ctx)
	}
	cfg := o.server.platformProviderConfig()
	prov, _, err := cfg.Build("")
	if err != nil {
		return fmt.Errorf("build the platform provider: %w", err)
	}
	_, err = prov.Chat(ctx, []aiprovider.Message{aiprovider.TextMessage(aiprovider.RoleUser, "Reply with OK.")})
	return err
}

// alertOutage tells the operators an outage began, once per outage.
func (o *convergenceOrchestrator) alertOutage(out jobs.AIOutage) {
	if o.outage.alert != nil {
		o.outage.alert(out)
		return
	}
	slog.Error("AI outage: the platform's AI service is refusing work; work is held until it recovers",
		"since", out.StartedAt, "held_runs", out.Holds, "error", out.LastError)
	observe.CaptureError(
		fmt.Errorf("AI outage: the platform's AI service is refusing work (%d runs held): %s", out.Holds, out.LastError),
		"ai-outage-"+strconv.FormatInt(out.StartedAt.Unix(), 10),
		map[string]string{"kind": "ai_outage", "held_runs": strconv.Itoa(out.Holds)})
}
