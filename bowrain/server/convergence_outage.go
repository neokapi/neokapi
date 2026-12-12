package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/resilience"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// Pause and resume on the platform's AI outage.
//
// The platform calls its AI service on its own account. When a job fails for
// good on a typed account-level refusal of the platform's key
// (resilience.FailurePlatformAI: an exhausted quota or spend limit, rate
// limiting past the retries, refused credentials), its run pauses instead of
// failing:
//
//   - its unstarted jobs are taken back (DeleteUnstartedPushJobs), so they
//     neither reach the service nor count as failed work;
//   - the job that met the failure is not announced to the workspace
//     (jobs.announceJobFailure), and the run shows the paused state;
//   - the worker records a suspected outage in the shared ai_outage row
//     (jobs.AIOutageStore).
//
// A suspicion pauses no other workspace. Every server runs the outage
// monitor, and on its next tick one of them probes the service: only a probe
// the service refuses on the account the same way opens the outage, which
// then pauses every run that starts. One tenant's request or content cannot
// pause the platform. A probe the service answers clears the suspicion, and
// the paused run resumes.
//
// On each tick one server, chosen by a conditional update on the row, may
// confirm a suspicion, alert the operators (once per outage), probe the open
// outage (with backoff), or resume one paused run (one per interval across
// the platform). A resumed run is the paused row driven
// again: it derives the project's pending work from the current state, so
// what was translated before the pause is not translated again. A paused run
// that a newer run of its project and stream replaced is marked superseded
// and starts nothing.

// StallAIUnavailable is the stall reason of a run paused on the platform's AI
// outage. The wire value is fixed: it is carried on run events and persisted
// on run rows.
const StallAIUnavailable convergence.StallReason = "ai_unavailable"

// pausedStall is the stop that pauses a run on the outage. cause is the raw
// failure the operator reads; the run carries only the plain sentence.
func pausedStall(cause string) *stallError {
	return &stallError{
		reason:  StallAIUnavailable,
		message: resilience.ReasonAIUnavailable,
		paused:  true,
		cause:   cause,
	}
}

// jobFailureClass is the class the worker recorded with a failed job's
// failure. A job recorded without one is the work's own: the pause decision
// never reads the error's text, which can carry the tenant's content.
func jobFailureClass(j *jobs.TranslationJob) resilience.FailureClass {
	return resilience.FailureClass(j.ErrorClass)
}

// aiOutageStop returns the stop that pauses a run when one of a pass's jobs
// failed on the platform's AI outage, or nil when every failure is the item's
// own or the workspace's own provider's.
func aiOutageStop(jobList []*jobs.TranslationJob) *stallError {
	for _, j := range jobList {
		if j.Status == jobs.StatusFailed && jobFailureClass(j) == resilience.FailurePlatformAI {
			return pausedStall(j.Error)
		}
	}
	return nil
}

// holdUnstartedJobs takes back a push's jobs that never started once its run
// has paused, so a worker does not take them to the service, and nothing
// reports them as failed. The resumed run derives its own work afresh.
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
		slog.InfoContext(ctx, "convergence: took back unstarted jobs of a paused run",
			"push_id", pushID, "jobs", n)
	}
}

// recordPause counts a paused run against the outage. It opens nothing: the
// worker recorded the suspicion, and the monitor's probe confirms it. cause is
// empty for a run paused because the outage was already open.
func (o *convergenceOrchestrator) recordPause(ctx context.Context, run *bstore.ConvergenceRun, cause string) {
	slog.WarnContext(ctx, "convergence: run paused on the AI outage",
		"run", run.ID, "project", run.ProjectID, "stream", run.Stream, "error", cause)
	st := o.server.AIOutage
	if st == nil {
		return
	}
	if err := st.AddPausedRun(ctx); err != nil {
		slog.WarnContext(ctx, "convergence: counting a paused run failed", "run", run.ID, "error", err)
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

// errOutageOpen is the cause a run records when it pauses because the outage
// was already open: nothing new was refused, so the outage's cause stands.
const errOutageOpen = ""

// outageSettings tunes the outage monitor. Tests shorten them.
type outageSettings struct {
	// tick is how often each server looks at the outage.
	tick time.Duration
	// alertAfter is how long an outage is open before its alert goes out,
	// so the alert can say how many runs it paused.
	alertAfter time.Duration
	// probeBase and probeCeiling bound the backoff between probes.
	probeBase    time.Duration
	probeCeiling time.Duration
	// resumeEvery is the pace of resumption across the platform: at most one
	// paused run starts again per interval, whichever server starts it.
	resumeEvery time.Duration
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
		resumeEvery:  20 * time.Second,
	}
}

// StartOutageMonitor starts the loop that alerts on, probes, and recovers
// from the platform's AI outage on this server. Close stops it.
func (o *convergenceOrchestrator) StartOutageMonitor() {
	if o.server.AIOutage == nil || o.server.ConvergenceRunStore == nil || o.stopOutage != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	o.stopOutage = cancel
	o.outageDone = make(chan struct{})
	go func() {
		defer close(o.outageDone)
		ticker := time.NewTicker(o.outage.tick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				o.outageTick(ctx)
			}
		}
	}()
}

// outageTick is one look at the outage: confirm a suspicion, alert if due,
// probe if due, and resume one paused run when the service is back.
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
	o.resumePaused(ctx)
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
		slog.InfoContext(ctx, "AI outage: a job's refusal was not confirmed by the probe; nothing paused beyond its run",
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
			"paused_runs", prev.PausedRuns, "probes", prev.Probes)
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
	slog.Error("AI outage: the platform's AI service is refusing work; runs are paused until it recovers",
		"since", out.StartedAt, "paused_runs", out.PausedRuns, "error", out.LastError)
	observe.CaptureError(
		fmt.Errorf("AI outage: the platform's AI service is refusing work (%d runs paused): %s", out.PausedRuns, out.LastError),
		"ai-outage-"+strconv.FormatInt(out.StartedAt.Unix(), 10),
		map[string]string{"kind": "ai_outage", "paused_runs": strconv.Itoa(out.PausedRuns)})
}

// resumePaused resumes one paused run when this server holds the platform's
// next resume slot. Runs a newer run replaced are marked superseded on the
// way and start nothing, so the slot goes to a run that does start.
func (o *convergenceOrchestrator) resumePaused(ctx context.Context) {
	runs := o.server.ConvergenceRunStore
	paused, err := runs.ListPausedRuns(ctx, 0)
	if err != nil {
		slog.WarnContext(ctx, "AI outage: listing paused runs failed", "error", err)
		return
	}
	if len(paused) == 0 {
		return
	}
	ok, err := o.server.AIOutage.ClaimResume(ctx, o.outage.resumeEvery)
	if err != nil {
		slog.WarnContext(ctx, "AI outage: claiming a resume slot failed", "error", err)
		return
	}
	if !ok {
		return
	}
	o.resumeOne(ctx, paused)
}

// pausedScope names a project's stream.
type pausedScope struct{ project, stream string }

// resumeOne resumes at most one run, and settles every scope a newer run has
// replaced on the way. Scopes go longest paused first; in each, a newer run
// since the pause supersedes every paused run, and otherwise the newest paused
// run is the one to resume and the older ones are superseded. Superseding
// sends nothing to the AI service, so it is not paced. It returns the run it
// resumed, or nil.
func (o *convergenceOrchestrator) resumeOne(ctx context.Context, paused []*bstore.ConvergenceRun) *bstore.ConvergenceRun {
	groups := map[pausedScope][]*bstore.ConvergenceRun{}
	for _, r := range paused {
		k := pausedScope{r.ProjectID, runStream(r.Stream)}
		groups[k] = append(groups[k], r)
	}
	scopes := make([]pausedScope, 0, len(groups))
	for k := range groups {
		scopes = append(scopes, k)
	}
	// The scope paused longest goes first, which spreads the resumption over
	// the workspaces in the order the outage reached them.
	pausedAt := func(k pausedScope) time.Time {
		var at time.Time
		for _, r := range groups[k] {
			if r.FinishedAt != nil && (at.IsZero() || r.FinishedAt.Before(at)) {
				at = *r.FinishedAt
			}
		}
		return at
	}
	slices.SortFunc(scopes, func(a, b pausedScope) int { return pausedAt(a).Compare(pausedAt(b)) })

	var resumed *bstore.ConvergenceRun
	for _, k := range scopes {
		group := groups[k]
		newest := group[0]
		for _, r := range group[1:] {
			if r.CreatedAt.After(newest.CreatedAt) {
				newest = r
			}
		}
		if o.newerRunExists(ctx, k, newest) {
			for _, r := range group {
				o.supersede(ctx, r)
			}
			continue
		}
		for _, r := range group {
			if r.ID != newest.ID {
				o.supersede(ctx, r)
			}
		}
		if resumed == nil {
			resumed = o.resumeRun(ctx, k, newest)
		}
	}
	return resumed
}

// resumeRun moves one paused run back to running on this server and drives
// it. It returns the run, or nil when another server moved it first or a
// running run of the project holds the guard.
func (o *convergenceOrchestrator) resumeRun(ctx context.Context, k pausedScope, paused *bstore.ConvergenceRun) *bstore.ConvergenceRun {
	runs := o.server.ConvergenceRunStore
	ok, err := runs.ResumePausedRun(ctx, paused.ID, o.instanceID, time.Now())
	if errors.Is(err, bstore.ErrActiveRunExists) {
		// Another run of the project is running. On this stream it is newer
		// than the paused one and replaces it; on another stream the paused
		// run waits for the next slot.
		if active, aerr := runs.ActiveRun(ctx, k.project); aerr == nil && active != nil && runStream(active.Stream) == k.stream {
			o.supersede(ctx, paused)
		}
		return nil
	}
	if err != nil {
		slog.WarnContext(ctx, "AI outage: resuming a paused run failed", "run", paused.ID, "error", err)
		return nil
	}
	if !ok {
		return nil // another server resumed or ended it first
	}
	run := *paused
	run.State = bstore.ConvergenceRunRunning
	run.Owner = o.instanceID
	run.Error, run.StallReason, run.CurrentStage, run.CurrentLocale = "", convergence.StallNone, "", ""
	run.FinishedAt = nil

	// The run outlives the monitor tick that resumed it.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	o.mu.Lock()
	o.cancels[run.ID] = cancel
	o.mu.Unlock()
	slog.InfoContext(ctx, "AI outage: resumed a paused run",
		"run", run.ID, "project", run.ProjectID, "stream", run.Stream)
	go o.drive(runCtx, &run, nil)
	return &run
}

// newerRunExists reports whether a run of the scope that is neither paused nor
// superseded started after the paused run did. A push during the outage
// starts one, and it derives from the same current state the paused run
// would resume against.
func (o *convergenceOrchestrator) newerRunExists(ctx context.Context, k pausedScope, paused *bstore.ConvergenceRun) bool {
	recent, err := o.server.ConvergenceRunStore.ListRuns(ctx, k.project, 50)
	if err != nil {
		slog.WarnContext(ctx, "AI outage: listing a project's runs failed", "project", k.project, "error", err)
		return false
	}
	for _, r := range recent {
		if r.ID == paused.ID || runStream(r.Stream) != k.stream {
			continue
		}
		if r.State == bstore.ConvergenceRunPaused || r.State == bstore.ConvergenceRunSuperseded {
			continue
		}
		if r.CreatedAt.After(paused.CreatedAt) {
			return true
		}
	}
	return false
}

// supersededReason is what a superseded run says, in the run view.
const supersededReason = "A newer run replaced this one."

func (o *convergenceOrchestrator) supersede(ctx context.Context, r *bstore.ConvergenceRun) {
	ok, err := o.server.ConvergenceRunStore.EndPausedRun(ctx, r.ID, bstore.ConvergenceRunSuperseded, supersededReason)
	if err != nil {
		slog.WarnContext(ctx, "AI outage: superseding a paused run failed", "run", r.ID, "error", err)
		return
	}
	if ok {
		slog.InfoContext(ctx, "AI outage: a newer run replaced a paused run; it does not resume",
			"run", r.ID, "project", r.ProjectID, "stream", r.Stream)
	}
}
