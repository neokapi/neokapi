package server

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/applink"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/observe"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	coreblockstore "github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
)

// registerDefaultAutomations installs the engine's rule set at startup: the
// built-in rules plus every enabled stored rule.
func (s *Server) registerDefaultAutomations() {
	if s.AutomationEngine == nil {
		return
	}
	s.reloadAutomationRules()
}

// builtInAutomationRules are the platform's own rules. They carry no project,
// so they fire for every project's events.
func builtInAutomationRules() []event.AutomationRule {
	return []event.AutomationRule{
		// Auto-extract entities and terms on push. This stays an automation:
		// entity and term extraction is not convergence. Translation on push is
		// the server convergence engine's (an on-push project starts a
		// convergence run; see subscribeConvergeOnPush), whose produce and park
		// steps cover what the former auto-translate-on-push,
		// auto-translate-new-locale and create-review-tasks-on-automation-complete
		// rules did.
		{
			ID:        event.BuiltInRuleID("auto-extract-on-push"),
			Name:      "auto-extract-on-push",
			EventType: platev.EventPushCompleted,
			Actions: []event.AutomationAction{
				{Type: "auto_extract"},
			},
		},
	}
}

// reloadAutomationRules replaces the engine's rule set with the built-in rules
// plus every enabled stored rule, each scoped to its project. It runs at
// startup and after a rule is created, updated, toggled or deleted, so a rule
// saved from the app fires without a restart.
func (s *Server) reloadAutomationRules() {
	if s.AutomationEngine == nil {
		return
	}
	rules := builtInAutomationRules()
	rules = append(rules, s.storedAutomationRules()...)
	s.AutomationEngine.ReplaceRules(rules)
}

// storedAutomationRules loads every enabled user-defined rule from the
// database as an engine rule scoped to the project it was authored on.
func (s *Server) storedAutomationRules() []event.AutomationRule {
	if s.AutomationRuleStore == nil || s.ContentStore == nil {
		return nil
	}

	// Startup wiring and rule mutations alike run outside any one request's
	// lifetime, so a fresh background context is correct here.
	ctx := context.Background()
	projects, err := s.ContentStore.ListProjects(ctx)
	if err != nil {
		slog.Warn("failed to list projects for automation rule loading", "error", err)
		return nil
	}

	var rules []event.AutomationRule
	for _, proj := range projects {
		stored, err := s.AutomationRuleStore.ListRules(ctx, proj.ID)
		if err != nil {
			slog.Warn("failed to load automation rules for project", "id", proj.ID, "error", err)
			continue
		}
		for _, r := range stored {
			if !r.Enabled {
				continue
			}
			rules = append(rules, event.AutomationRule{
				ID:         r.ID,
				Name:       r.Name,
				EventType:  r.Trigger,
				ProjectID:  proj.ID,
				Conditions: r.Conditions,
				Actions:    r.Actions,
			})
		}
	}
	if len(rules) > 0 {
		slog.Info("loaded user-defined automation rules", "count", len(rules))
	}
	return rules
}

// newRunManager builds the run manager that records a run and its steps
// around every action executeAutomationAction dispatches, reporting each
// transition to the SSE hub so a subscriber of the run sees it as it happens.
func (s *Server) newRunManager() *event.AutomationRunManager {
	rm := event.NewAutomationRunManager(s.AutomationRunStore, s.executeAutomationAction)
	if s.runHub != nil {
		rm.SetRunNotifier(s.runHub)
	}
	rm.SetJobCanceller(s.JobStore)
	rm.SetExtractionJobCanceller(s.ExtractionJobStore)
	return rm
}

// executeAutomationAction is the callback for the automation engine (via
// RunManager). ctx is the run's: it is cancelled when the run is cancelled.
func (s *Server) executeAutomationAction(ctx context.Context, action event.AutomationAction, ev platev.Event, stepID string) error {
	startedAt := ev.Timestamp
	err := s.doExecuteAction(ctx, action, ev, stepID)
	if err == nil && actionReportsOwnOutcome(action.Type) {
		// The action writes its history entry when it finishes.
		return nil
	}
	// The history entry is written even for a run that was cancelled: the
	// record of what happened is the point, so it keeps the run's values and
	// drops only its cancellation.
	s.recordAutomationHistory(context.WithoutCancel(ctx), action, ev, startedAt, ev.Timestamp, err)
	return err
}

// recordAutomationHistory writes one execution history entry for an action.
// The entry names the rule the action came from, so the history traces back
// to it. The record must always be written, so callers hand it a context that
// is not about to be cancelled.
func (s *Server) recordAutomationHistory(ctx context.Context, action event.AutomationAction, ev platev.Event, startedAt, endedAt time.Time, err error) {
	if s.AutomationRuleStore == nil {
		return
	}
	status := "success"
	errMsg := ""
	if err != nil {
		status = "failed"
		errMsg = err.Error()
	}
	_ = s.AutomationRuleStore.RecordExecution(ctx, &event.HistoryEntry{
		ID:        id.New(),
		RuleID:    action.RuleID,
		ProjectID: ev.ProjectID,
		EventID:   ev.ID,
		Status:    status,
		Error:     errMsg,
		StartedAt: startedAt,
		EndedAt:   endedAt,
	})
}

// runAction starts one automation action in the background, under the server's
// wait group and behind a recover.
//
// Nothing above these goroutines can recover for them: they are started from an
// event-bus callback, so a panic in an action (a nil store, a malformed
// payload) takes the whole server down, not the automation. And they must be
// waited on: an action that outlives Shutdown writes into stores that are
// closing under it.
func (s *Server) runAction(ctx context.Context, name string, cancel context.CancelFunc, fn func()) {
	s.actions.Go(func() {
		defer cancel()
		if observe.Contain(ctx, "automation action", func() error {
			fn()
			return nil
		}) != nil {
			slog.ErrorContext(ctx, "automation action panicked", "action", name)
		}
	})
}

// awaitActions blocks until every running automation action has finished, or
// until ctx says the shutdown budget is spent. Actions that outrun the budget
// are named, so a slow one is diagnosable rather than merely late.
func (s *Server) awaitActions(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.actions.Wait()
	}()
	select {
	case <-done:
	case <-ctx.Done():
		slog.Warn("shutdown: automation actions still running when the budget ran out")
	}
}

// doExecuteAction dispatches one action under the run's context.
//
// ctx is the run's, not the triggering event's or the request's: an action
// runs in a background goroutine and outlives both, and it stops for one
// reason only, which is that the run was cancelled. The timeout bounds it so a
// stuck action releases its step.
func (s *Server) doExecuteAction(ctx context.Context, action event.AutomationAction, ev platev.Event, stepID string) error {
	actionCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)

	switch action.Type {
	case "auto_translate":
		// The event of a sync of a repository. The project's setting for new
		// content (subscribeConvergeOnPush) drafts after it, and a rule beside
		// it could have one text drafted, and paid, twice.
		if ev.Data["connector_id"] != "" {
			cancel()
			s.appendAutomationLog(ctx, stepID, "info",
				"Nothing is drafted: this rule does not apply to a sync of a repository. The project's setting for new content does.", nil)
			if s.runManager != nil {
				s.runManager.CompleteStep(ctx, stepID, nil)
			}
			return nil
		}
		items := ev.Data["items"]
		pushID := ev.Data["push_id"]
		wsSlug := ev.Data["workspace_slug"]
		if items == "" || pushID == "" {
			cancel()
			return nil
		}
		itemNames := strings.Split(items, ",")
		s.runAction(actionCtx, action.Type, cancel, func() {
			s.triggerAutoTranslate(actionCtx, ev.ProjectID, itemNames, nil, pushID, wsSlug, stepID)
		})

	case "auto_extract":
		// The jobs it starts end the step. With no job, it ends here.
		done := func(err error) {
			if s.runManager != nil {
				s.runManager.CompleteStep(ctx, stepID, err)
			}
		}
		if left := jobs.FilesLeftOut(ev.Data); len(left) > 0 {
			s.runAction(actionCtx, action.Type, cancel, func() {
				done(s.leaveFilesOut(actionCtx, ev.ProjectID, ev.Data["connector_id"], left))
			})
			return nil
		}
		items := ev.Data["items"]
		pushID := ev.Data["push_id"]
		wsSlug := ev.Data["workspace_slug"]
		if items == "" || pushID == "" {
			cancel()
			done(nil)
			return nil
		}
		itemNames := strings.Split(items, ",")
		s.runAction(actionCtx, action.Type, cancel, func() {
			if s.triggerAutoExtract(actionCtx, ev.ProjectID, itemNames, pushID, wsSlug, stepID) == 0 {
				done(nil)
			}
		})

	case "notify":
		cancel()
		s.executeNotifyAction(ctx, action, ev)

	case "create_review_tasks":
		s.runAction(actionCtx, action.Type, cancel, func() {
			s.createReviewTasks(actionCtx, action, ev, stepID)
		})

	case "create_source_review":
		s.runAction(actionCtx, action.Type, cancel, func() {
			s.createSourceReviewTask(actionCtx, ev, stepID)
		})

	case "write_overlay":
		s.runAction(actionCtx, action.Type, cancel, func() {
			s.executeWriteOverlay(actionCtx, action, ev, stepID)
		})

	case "run_flow":
		s.runAction(actionCtx, action.Type, cancel, func() {
			s.executeRunFlow(actionCtx, action, ev, stepID)
		})

	default:
		cancel()
		return fmt.Errorf("unsupported action type %q", action.Type)
	}
	return nil
}

// executeWriteOverlay persists an overlay (annotations / plugin kinds)
// against one or more blocks through the in-process blockstore adapter (#385
// foundation). Config keys:
//
//	kind      required, e.g. "annotations/qa"
//	payload   required, JSON object written verbatim to the overlay
//	stream    optional, defaults to "main"
//	block     optional explicit block id; falls back to ev.Data["block_id"]
//
// A translation (a targets/<locale> kind) is content, which a stream takes
// only through its change service, so the action refuses it; a flow run
// (run_flow) writes translations.
//
// This is the reference automation action that exercises the adapter
// end-to-end: no HTTP round-trip, AutomationRun log entries match the
// CLI flow-run UI shape.
func (s *Server) executeWriteOverlay(ctx context.Context, action event.AutomationAction, ev platev.Event, stepID string) {
	kind := action.Config["kind"]
	payload := action.Config["payload"]
	if kind == "" || payload == "" {
		s.appendAutomationLog(ctx, stepID, "error", "write_overlay: missing kind or payload", nil)
		return
	}
	if prefix, _, _ := strings.Cut(kind, "/"); prefix == "targets" {
		s.appendAutomationLog(ctx, stepID, "error",
			"write_overlay: "+kind+" is a translation, which a stream takes only through its change service; run a flow to write translations", nil)
		return
	}
	stream := action.Config["stream"]
	if stream == "" {
		stream = "main"
	}
	blockID := action.Config["block"]
	if blockID == "" {
		blockID = ev.Data["block_id"]
	}
	if blockID == "" {
		s.appendAutomationLog(ctx, stepID, "error", "write_overlay: no block id (check action config or event data)", nil)
		return
	}

	bs, err := s.OpenBlockstore(ev.ProjectID, stream)
	if err != nil {
		s.overlayStepFailed(ctx, stepID, "open the block store", err)
		return
	}
	defer func() { _ = bs.Close() }()

	sess, err := bs.Begin(ctx)
	if err != nil {
		s.overlayStepFailed(ctx, stepID, "begin a session", err)
		return
	}
	defer func() { _ = sess.Close() }()

	if err := sess.PutOverlay(coreblockstore.Overlay{
		Kind:      kind,
		BlockHash: blockID,
		Payload:   []byte(payload),
	}); err != nil {
		s.overlayStepFailed(ctx, stepID, "write the overlay", err)
		_ = sess.Rollback()
		return
	}
	if err := sess.Commit(); err != nil {
		s.overlayStepFailed(ctx, stepID, "commit the overlay", err)
		return
	}
	s.appendAutomationLog(ctx, stepID, "info", "write_overlay: wrote "+kind+" on "+blockID, map[string]string{
		"kind": kind, "block": blockID, "stream": stream,
	})
}

// overlayStepFailed records on a write_overlay step that the server could not
// do what it names, and logs the cause against the step.
func (s *Server) overlayStepFailed(ctx context.Context, stepID, what string, err error) {
	slog.ErrorContext(ctx, "automation: write_overlay failed", "step", stepID, "doing", what, "error", err)
	s.appendAutomationLog(ctx, stepID, "error",
		"write_overlay: the server could not "+what+". The cause is in its log, under this step.", nil)
}

// appendAutomationLog records one AutomationLog entry against a step
// when the AutomationRunStore is wired up. Safe no-op otherwise.
func (s *Server) appendAutomationLog(ctx context.Context, stepID, level, message string, data map[string]string) {
	if s.AutomationRunStore == nil || stepID == "" {
		return
	}
	step, err := s.AutomationRunStore.GetStep(ctx, stepID)
	runID := ""
	if err == nil && step != nil {
		runID = step.RunID
	}
	_ = s.AutomationRunStore.AppendLogs(ctx, []bstore.AutomationLog{{
		ID:        id.New(),
		StepID:    stepID,
		RunID:     runID,
		Level:     level,
		Message:   message,
		Data:      data,
		Timestamp: time.Now().UTC(),
	}})
}

// triggerAutoTranslate creates translation jobs for each (item, locale) pair.
func (s *Server) triggerAutoTranslate(ctx context.Context, projectID string, itemNames, locales []string, pushID, wsSlug, stepID string) {
	if s.JobStore == nil || s.JobQueue == nil || s.ContentStore == nil {
		return
	}

	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		slog.Info("auto-translate: failed to load project", "id", projectID, "error", err)
		return
	}

	// Check opt-out.
	if proj.Properties != nil && proj.Properties["auto_translate"] == "false" {
		return
	}

	if len(locales) == 0 {
		for _, l := range proj.TargetLanguages {
			locales = append(locales, string(l))
		}
	}
	if len(locales) == 0 {
		return
	}

	if wsSlug == "" {
		wsSlug = "_anon"
	}

	// The automation path treats a credit refusal as a silent no-op (it has no
	// run row to label); the convergence orchestrator inspects the returned
	// error instead. See createTranslationJobs.
	// The automation trigger predates stream scoping and fires for main-line
	// pushes; jobs it spawns keep writing to main.
	jobIDs, _ := s.createTranslationJobs(ctx, proj, "main", itemNames, locales, pushID, wsSlug, stepID)

	// Register spawned jobs on the automation step for visibility tracking.
	//
	// Tracking a step whose registration failed is worse than not tracking it:
	// the tracker reads TotalJobs == 0 as "not registered yet", waits thirty
	// minutes, then marks the step failed and bills the wait as container time,
	// for jobs that ran perfectly well. So a failed registration means no
	// tracking, and the step stays untracked rather than becoming a false
	// failure with an invoice attached.
	if stepID != "" && s.AutomationRunStore != nil && len(jobIDs) > 0 {
		if err := s.AutomationRunStore.RegisterStepJobs(ctx, stepID, jobIDs); err != nil {
			slog.ErrorContext(ctx, "automation: failed to register step jobs; leaving the step untracked",
				"step", stepID, "jobs", len(jobIDs), "error", err)
		} else if s.stepCompletionTracker != nil {
			s.stepCompletionTracker.TrackStep(stepID, "", false)
		}
	}
}

// createTranslationJobs creates and enqueues one translation job per
// (item, locale), returning the enqueued job IDs. The automation path and the
// convergence orchestrator's Produce step both produce through it, with the
// same model resolution and provider binding.
//
// A workspace that has saved its own AI provider key runs these jobs on that
// key: the job names the workspace's most recently updated provider config (see
// draftProvider), takes that config's model or the provider's default model, and
// is never charged credits. Every other workspace runs on the platform provider
// ("platform").
//
// On a zero-credit workspace it spawns no platform jobs and returns
// errStallNeedsCredits, so the convergence orchestrator can label the run's
// stall_reason (strategy 2026-07-dogfood doc 06, theme C). A workspace over
// its monthly AI usage limit is refused the same way, with
// errStallQuotaExceeded. The automation caller discards the error: a refusal
// there is a legitimate no-op.
func (s *Server) createTranslationJobs(ctx context.Context, proj *store.Project, stream string, itemNames, locales []string, pushID, wsSlug, stepID string) ([]string, error) {
	if s.JobStore == nil || s.JobQueue == nil {
		return nil, nil
	}
	providerConfigID, model := s.translationJobProvider(ctx, proj)
	// An overlay (#4487) recycles from content memory and calls
	// no provider (the worker refuses to), so the AI gates below have nothing
	// to guard on it.
	overlay, err := jobs.DraftsNothing(ctx, s.ContentStore, proj.ID, stream)
	if err != nil {
		return nil, fmt.Errorf("read the stream: %w", err)
	}
	// Credit pre-check (Epic 004): refuse to spawn platform-key jobs for a
	// zero-credit workspace so automation (and the convergence orchestrator)
	// can't drive the ledger deeply negative. BYO jobs and self-hosted/unbilled
	// deployments are never blocked.
	if !overlay && s.insufficientPlatformCredits(ctx, proj.WorkspaceID, providerConfigID) {
		slog.Warn("translation jobs: skipped, workspace out of credits",
			"workspace_id", proj.WorkspaceID, "project", proj.ID)
		return nil, errStallNeedsCredits
	}
	// While the platform's AI service is out, a platform-key job would only
	// meet the same refusal. The run holds its work here instead, and the
	// outage's end releases it; a workspace's own key is not affected.
	if !overlay && isPlatformProviderConfig(providerConfigID) && s.aiOutageOpen(ctx) {
		slog.Info("translation jobs: skipped, the platform's AI service is out",
			"workspace_id", proj.WorkspaceID, "project", proj.ID)
		return nil, outageHold(errOutageOpen)
	}
	if wsSlug == "" {
		wsSlug = "_anon"
	}
	// Usage-limit pre-check: the worker refuses every AI job of a workspace
	// over its monthly limit (jobs.QuotaStore), so jobs spawned now would each
	// fail on arrival and each be announced as a failure. Refuse once here
	// instead. A check that errors lets the jobs through; the worker checks
	// again. A provider that costs nothing is not refused.
	if !overlay && s.projectAIMetered(ctx, proj) && s.overAIQuota(ctx, proj.WorkspaceID) {
		slog.Warn("translation jobs: skipped, workspace over its AI usage limit",
			"workspace", wsSlug, "project", proj.ID)
		return nil, errStallQuotaExceeded
	}
	return s.queueTranslationJobs(ctx, proj, stream, itemNames, locales, pushID, wsSlug, stepID, providerConfigID, model, false)
}

// queueTranslationJobs queues one translation job per (item, locale) past the
// gates createTranslationJobs applies, and returns the queued job IDs. A
// recycleOnly job recycles what content memory holds and calls no provider
// (jobs.TranslationJob.RecycleOnly): the orchestrator queues those when a
// budget gate refused drafting (recycleBeforeHold), so they pass no gate.
func (s *Server) queueTranslationJobs(ctx context.Context, proj *store.Project, stream string, itemNames, locales []string, pushID, wsSlug, stepID, providerConfigID, model string, recycleOnly bool) ([]string, error) {
	if wsSlug == "" {
		wsSlug = "_anon"
	}
	// A source-only collection's items have no target language to draft.
	var skip map[string]bool
	var err error
	if s.ContentStore != nil {
		skip, err = sourceOnlyItems(ctx, s.ContentStore, proj.ID, stream)
	}
	if err != nil {
		slog.Warn("translation jobs: could not read source-only collections; drafting every item",
			"project", proj.ID, "error", err)
	}
	var jobIDs []string
	for _, itemName := range itemNames {
		// A job with no item would read the whole stream (jobs.errNoItem).
		if itemName == "" || skip[itemName] {
			continue
		}
		for _, locale := range locales {
			job := &jobs.TranslationJob{
				ID:               id.New(),
				WorkspaceSlug:    wsSlug,
				WorkspaceID:      proj.WorkspaceID,
				ProjectID:        proj.ID,
				ItemName:         itemName,
				Stream:           stream,
				TargetLocale:     locale,
				ProviderConfigID: providerConfigID,
				Model:            model,
				PushID:           pushID,
				StepID:           stepID,
				Status:           jobs.StatusQueued,
				RecycleOnly:      recycleOnly,
			}
			// A job already queued for the item and language reads the
			// item's blocks when it runs, so it covers this request too: the
			// request joins it, and is enqueued once.
			joined, err := s.JobStore.QueueDraftJob(ctx, job)
			if err != nil {
				slog.Info("translation jobs: failed to create job", "name", itemName, "locale", locale, "error", err)
				continue
			}
			if joined {
				jobIDs = append(jobIDs, job.ID)
				continue
			}
			if err := s.JobQueue.Enqueue(ctx, job.ID); err != nil {
				slog.Info("translation jobs: failed to enqueue job", "id", job.ID, "error", err)
				_ = s.JobStore.DeleteJob(ctx, job.ID)
				continue
			}
			jobIDs = append(jobIDs, job.ID)
		}
	}
	return jobIDs, nil
}

// executeNotifyAction sends the notification an automation rule asks for: to the
// user the rule or its event names, as long as they are a member who may view
// the project, and to every member of the project otherwise. A rule made in the
// rule editor names nobody. It runs inline, under the run's context.
func (s *Server) executeNotifyAction(ctx context.Context, action event.AutomationAction, ev platev.Event) {
	if s.NotificationDispatcher == nil {
		return
	}

	// Bounded by its own timeout, under the run's context.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	body := "This automation rule ran after " + string(ev.Type) + "."
	project, err := s.notifiedProject(ctx, ev.ProjectID)
	if err != nil {
		slog.WarnContext(ctx, "automation notify: cannot read the project; the notification has no link",
			"project", ev.ProjectID, "rule", action.Name, "error", err)
	} else {
		body = project.Name + ": this automation rule ran after " + string(ev.Type) + "."
	}
	n := bstore.Notification{
		Type:      bstore.NotificationType(cmp.Or(action.Config["notification_type"], string(bstore.NotificationGeneral))),
		Title:     cmp.Or(action.Config["title"], action.Name, "An automation rule ran"),
		Body:      cmp.Or(action.Config["body"], body),
		ProjectID: ev.ProjectID,
		LinkURL:   applink.Project(project.WorkspaceSlug, ev.ProjectID, ev.Data["stream"]),
		Category:  string(bstore.CategoryAutomation),
		Priority:  "normal",
	}

	if userID := cmp.Or(action.Config["user_id"], ev.Data["user_id"]); userID != "" {
		ok, err := s.memberMayView(ctx, userID, ev.WorkspaceID, ev.ProjectID)
		if ok && err == nil {
			s.NotificationDispatcher.DispatchToUsers(ctx, []string{userID}, n)
			return
		}
		slog.WarnContext(ctx, "automation notify: the person the rule names is not a member who may view the project; its members are told instead",
			"project", ev.ProjectID, "rule", action.Name, "error", err)
	}
	s.NotificationDispatcher.DispatchToProject(ctx, ev.ProjectID, "", n)
}

// extractionOverUsageLimit reports whether the workspace is over its monthly AI
// usage limit, as createTranslationJobs asks it. A check that errors answers
// no: the worker checks again.
func (s *Server) extractionOverUsageLimit(ctx context.Context, workspaceID string) bool {
	if s.QuotaStore == nil {
		return false
	}
	remaining, err := s.QuotaStore.CheckQuota(ctx, workspaceID)
	if err != nil {
		slog.Warn("extraction jobs: usage-limit check failed; spawning anyway", "workspace", workspaceID, "error", err)
		return false
	}
	return remaining <= 0
}

// triggerAutoExtract creates extraction jobs for each item pushed.
//
// A workspace over its AI usage limit gets none: the worker would refuse each
// on arrival and each refusal would be recorded and announced as a failure. It
// is refused once, in one line, and each file is held (jobs.HeldExtractionStore)
// so the next trigger that finds the limit lifted does the work. A file is held
// once however often it is pushed meanwhile.
//
// It returns how many jobs it started.
func (s *Server) triggerAutoExtract(ctx context.Context, projectID string, itemNames []string, pushID, wsSlug, stepID string) int {
	if s.ExtractionJobStore == nil || s.ExtractionQueue == nil || s.ContentStore == nil {
		return 0
	}

	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		slog.Info("auto-extract: failed to load project", "id", projectID, "error", err)
		return 0
	}

	if !readsNewContent(proj) {
		return 0
	}
	shared := s.extractionJob(ctx, proj, pushID)
	if wsSlug != "" {
		shared.WorkspaceSlug = wsSlug
	}
	wsSlug = shared.WorkspaceSlug
	newJob := func(itemName string) *jobs.ExtractionJob {
		job := *shared
		job.ID, job.ItemName, job.StepID = id.New(), itemName, stepID
		return &job
	}
	holder, _ := s.ExtractionJobStore.(jobs.HeldExtractionStore)

	// Extraction runs on the project's provider only when the project names
	// none of its own; one it names is counted.
	ownProvider := proj.Properties["extraction_provider"]
	extractionMetered := (ownProvider != "" && ownProvider != "platform") || s.projectAIMetered(ctx, proj)
	if extractionMetered && s.extractionOverUsageLimit(ctx, proj.WorkspaceID) {
		held := 0
		for _, itemName := range itemNames {
			if holder == nil {
				break
			}
			ok, err := holder.HoldExtractionJob(ctx, newJob(itemName))
			if err != nil {
				slog.Warn("extraction jobs: could not hold a file for later", "project", projectID, "error", err)
				break
			}
			if ok {
				held++
			}
		}
		slog.Warn("extraction jobs: skipped, workspace over its AI usage limit",
			"workspace", wsSlug, "project", projectID, "skipped", len(itemNames), "newly_held", held)
		return 0
	}

	var jobIDs []string
	// The limit allows work again: what an earlier trigger held is released
	// first, and a file this push carries too gets that one job.
	released := map[string]bool{}
	if holder != nil {
		waiting, err := holder.ReleaseHeldExtractionJobs(ctx, projectID, pushID, stepID)
		if err != nil {
			slog.Warn("extraction jobs: could not release held files", "project", projectID, "error", err)
		}
		for _, job := range waiting {
			released[job.ItemName] = true
			if err := s.ExtractionQueue.Enqueue(ctx, job.ID); err != nil {
				slog.Info("auto-extract: failed to enqueue job", "id", job.ID, "error", err)
				_ = s.ExtractionJobStore.UpdateExtractionJobStatus(ctx, job.ID, jobs.ExtractionStatusFailed, "enqueue failed")
				continue
			}
			jobIDs = append(jobIDs, job.ID)
		}
		if len(waiting) > 0 {
			slog.Info("extraction jobs: released files held while the workspace was over its AI usage limit",
				"workspace", wsSlug, "project", projectID, "released", len(waiting))
		}
	}
	for _, itemName := range itemNames {
		if released[itemName] {
			continue
		}
		job := newJob(itemName)

		if err := s.ExtractionJobStore.CreateExtractionJob(ctx, job); err != nil {
			slog.Info("auto-extract: failed to create job for", "id", itemName, "error", err)
			continue
		}

		if err := s.ExtractionQueue.Enqueue(ctx, job.ID); err != nil {
			slog.Info("auto-extract: failed to enqueue job", "id", job.ID, "error", err)
			_ = s.ExtractionJobStore.UpdateExtractionJobStatus(ctx, job.ID, jobs.ExtractionStatusFailed, "enqueue failed")
		} else {
			jobIDs = append(jobIDs, job.ID)
		}
	}

	if stepID != "" && s.AutomationRunStore != nil && len(jobIDs) > 0 {
		// See triggerAutoTranslate: tracking an unregistered step turns into a
		// billed thirty-minute false failure.
		if err := s.AutomationRunStore.RegisterStepJobs(ctx, stepID, jobIDs); err != nil {
			slog.ErrorContext(ctx, "auto-extract: failed to register step jobs; leaving the step untracked",
				"step", stepID, "jobs", len(jobIDs), "error", err)
		} else if s.stepCompletionTracker != nil {
			s.stepCompletionTracker.TrackStep(stepID, "", true)
		}
	}
	return len(jobIDs)
}

// extractionJob is what the extraction jobs of a push have in common.
func (s *Server) extractionJob(ctx context.Context, proj *store.Project, pushID string) *jobs.ExtractionJob {
	return &jobs.ExtractionJob{
		WorkspaceSlug: cmp.Or(s.workspaceSlugOf(ctx, proj.WorkspaceID), "_anon"),
		// The abuse cap and the credit deduction both go by the id.
		WorkspaceID: proj.WorkspaceID,
		ProjectID:   proj.ID,
		Locale:      string(proj.DefaultSourceLanguage),
		PushID:      pushID,
		Model:       cmp.Or(proj.Properties["extraction_model"], "gpt-4o-mini"),
		Status:      jobs.ExtractionStatusQueued,
	}
}

// workflowReviewEnabled reports whether human review fan-out is enabled for a
// project. Governed review is the default: a missing or empty workflow_enabled
// property means enabled; only an explicit "false" opts a project out.
func workflowReviewEnabled(proj *store.Project) bool {
	return proj.Properties["workflow_enabled"] != "false"
}

// createReviewTasks creates per-locale review or translate tasks for project members (Bowrain AD-014).
func (s *Server) createReviewTasks(ctx context.Context, action event.AutomationAction, ev platev.Event, stepID string) {
	if s.ContentStore == nil || s.TaskStore == nil || s.AuthStore == nil {
		return
	}

	proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID)
	if err != nil {
		slog.Info("create-review-tasks: failed to load project", "id", ev.ProjectID, "error", err)
		return
	}

	if !workflowReviewEnabled(proj) {
		return
	}

	s.createReviewTasksForLocales(ctx, proj, proj.TargetLanguages, action, ev, stepID)
}

// createReviewTasksForLocales creates review/translate tasks for a specific set
// of `locales` of an already-loaded governed project (the caller owns the
// workflowReviewEnabled gate). createReviewTasks fans out to every configured
// target language; RV-E's re-check (recheckProjectTargets) reuses this to
// re-queue only the locales whose approved targets it demoted. A language in
// which nothing waits gets no task, and one whose task is still open no second
// one. That and the owner-reach fallback are shared, so both callers route work
// to a person the same way.
func (s *Server) createReviewTasksForLocales(ctx context.Context, proj *store.Project, locales []model.LocaleID, action event.AutomationAction, ev platev.Event, stepID string) {
	if s.TaskStore == nil || s.AuthStore == nil {
		return
	}

	mode := action.Config["mode"]
	if mode == "" {
		mode = "review"
	}
	taskType := bstore.TaskReview
	if mode == "translate" {
		taskType = bstore.TaskTranslate
	}

	priority := bstore.TaskPriority(action.Config["priority"])
	if priority == "" {
		priority = bstore.TaskPriorityNormal
	}

	members, err := s.AuthStore.ListProjectMembers(ctx, proj.ID)
	if err != nil {
		slog.Info("create-review-tasks: failed to list members for", "id", proj.ID, "error", err)
		return
	}

	pushID := ev.Data["push_id"]
	items := ev.Data["items"]
	runID := ev.Data["run_id"] // set when a convergence run fans out review tasks

	// The points this push touched, so the work reaches whoever holds them
	// rather than everyone who happens to speak the language. Empty when the
	// push named no items or none resolve to a collection, which routes exactly
	// as it did before regions existed.
	points := s.pushPoints(ctx, proj.ID, items)

	// taskData builds the per-locale linkage carried on each task, preserving
	// run_id when present so a convergence-run task points back at its run.
	taskData := func(localeStr string) map[string]string {
		d := map[string]string{"push_id": pushID, "locale": localeStr, "items": items, "mode": mode}
		if runID != "" {
			d["run_id"] = runID
		}
		return d
	}

	// A language of the stream whose task is still open is not announced again.
	stream := runStream(ev.Data["stream"])
	open, err := s.openTasks(ctx, proj, taskType)
	if err != nil {
		slog.WarnContext(ctx, "create-review-tasks: could not list the open tasks", "project", proj.ID, "error", err)
		return
	}
	announced := map[string]bool{}
	for _, t := range open {
		if runStream(t.Stream) == stream {
			announced[t.Data["locale"]] = true
		}
	}

	waits := s.waitingWork(proj)
	var taskIDs []string
	for _, locale := range locales {
		localeStr := string(locale)

		if announced[localeStr] {
			continue
		}
		// Nobody is told about a language in which nothing waits.
		if some, err := waits(ctx, &bstore.Task{Type: taskType, Stream: stream, Data: map[string]string{"locale": localeStr}}); err != nil {
			slog.WarnContext(ctx, "create-review-tasks: could not tell whether a language has work; its task is opened",
				"project", proj.ID, "locale", localeStr, "error", err)
		} else if !some {
			continue
		}

		var assigneeIDs []string
		chosen, everyPart := s.findMembersForLocale(ctx, members, localeStr, mode, points)
		for _, m := range chosen {
			assigneeIDs = append(assigneeIDs, m.UserID)
		}
		// No project member covers this locale in some part of the push, the
		// common case for a project created without explicit members (the
		// onboarding gap that made governed review invisible: an unassigned task
		// never surfaces on the assignee=me dashboard). Route the review to the
		// workspace owner / review-capable workspace members too, so the work
		// always reaches a person.
		if !everyPart && taskType == bstore.TaskReview {
			for _, uid := range s.fallbackReviewAssignees(ctx, proj, mode) {
				if !slices.Contains(assigneeIDs, uid) {
					assigneeIDs = append(assigneeIDs, uid)
				}
			}
		}

		if len(assigneeIDs) == 0 {
			// Truly nobody can take it. Record an unassigned task so the work is
			// not lost, and WARN: a governed run must never silently produce a
			// review task no one can act on.
			slog.Warn("create-review-tasks: no eligible assignee; creating unassigned task",
				"project", proj.ID, "locale", localeStr, "mode", mode)
			task := &bstore.Task{
				WorkspaceID: proj.WorkspaceID,
				ProjectID:   proj.ID,
				Stream:      stream,
				Type:        taskType,
				Status:      bstore.TaskStatusOpen,
				Priority:    priority,
				Title:       fmt.Sprintf("Review %s translations (unassigned)", localeStr),
				CreatedBy:   "system",
				Data:        taskData(localeStr),
			}
			if err := s.TaskStore.Create(ctx, task); err == nil {
				taskIDs = append(taskIDs, task.ID)
			}
			continue
		}

		for _, uid := range assigneeIDs {
			task := &bstore.Task{
				WorkspaceID: proj.WorkspaceID,
				ProjectID:   proj.ID,
				Stream:      stream,
				Type:        taskType,
				Status:      bstore.TaskStatusOpen,
				Priority:    priority,
				Title:       fmt.Sprintf("Review %s translations", localeStr),
				AssigneeID:  uid,
				CreatedBy:   "system",
				Data:        taskData(localeStr),
			}
			if err := s.TaskStore.Create(ctx, task); err != nil {
				slog.Info("create-review-tasks: failed to create task for", "name", localeStr, "locale", uid, "error", err)
				continue
			}
			taskIDs = append(taskIDs, task.ID)
			if s.NotificationDispatcher != nil {
				s.NotificationDispatcher.DispatchTaskNotification(
					ctx, task, bstore.NotificationTaskAssigned,
					reviewTaskText(taskType, localeStr),
					proj.Name+": the content is ready for you.",
				)
			}
		}
	}

	// Register created tasks on the automation step.
	if stepID != "" && s.AutomationRunStore != nil && len(taskIDs) > 0 {
		_ = s.AutomationRunStore.RegisterStepTasks(ctx, stepID, taskIDs)
	}
}

// reviewTaskText is the title of the notification that a language's review or
// translation task was opened.
func reviewTaskText(taskType bstore.TaskType, locale string) string {
	if taskType == bstore.TaskTranslate {
		return "Translate into " + event.LanguageInSentence(locale)
	}
	return "Review the " + event.LanguageName(locale) + " translations"
}

// createSourceReviewTask creates a source review task before language fan-out (Bowrain AD-014).
func (s *Server) createSourceReviewTask(ctx context.Context, ev platev.Event, stepID string) {
	if s.ContentStore == nil || s.TaskStore == nil {
		return
	}

	proj, err := s.ContentStore.GetProject(ctx, ev.ProjectID)
	if err != nil {
		slog.Info("create-source-review: failed to load project", "id", ev.ProjectID, "error", err)
		return
	}

	if !workflowReviewEnabled(proj) {
		return
	}

	// While the stream's source still waits, it is not announced again.
	stream := runStream(ev.Data["stream"])
	open, err := s.openTasks(ctx, proj, bstore.TaskSourceReview)
	if err != nil {
		slog.WarnContext(ctx, "create-source-review: could not list the open tasks", "project", proj.ID, "error", err)
		return
	}
	if slices.ContainsFunc(open, func(t bstore.Task) bool {
		return t.Data["proposal_id"] == "" && runStream(t.Stream) == stream
	}) {
		return
	}

	// The summons reaches every member entitled to edit the source, with the
	// first of them carrying the assignment. A run held below the
	// translate_after level is blocked until somebody settles the source, so
	// the hold must not depend on one member being available.
	owners := s.sourceOwners(ctx, proj)
	reviewer := ""
	if len(owners) > 0 {
		reviewer = owners[0]
	}

	task := &bstore.Task{
		WorkspaceID: proj.WorkspaceID,
		ProjectID:   proj.ID,
		Stream:      stream,
		Type:        bstore.TaskSourceReview,
		Status:      bstore.TaskStatusOpen,
		Priority:    bstore.TaskPriorityNormal,
		Title:       "Review source content before translation",
		AssigneeID:  reviewer,
		CreatedBy:   "system",
		Data:        ev.Data, // carries push_id, items, workspace_slug
	}

	if err := s.TaskStore.Create(ctx, task); err != nil {
		slog.Info("create-source-review: failed to create task", "error", err)
		return
	}

	s.notifySourceOwners(ctx, task, owners,
		"Source review needed",
		proj.Name+": new content needs a source review before it is translated.",
	)

	if stepID != "" && s.AutomationRunStore != nil {
		_ = s.AutomationRunStore.RegisterStepTasks(ctx, stepID, []string{task.ID})
	}
}

// fallbackReviewAssignees resolves who should receive a locale's review task
// when no project member covers it (a project created without explicit members).
// It routes to the workspace owner(s) first, so a solo founder's governed
// review always reaches them, and failing an owner to any workspace member whose
// role carries the mode's required permission (review needs PermReview). This is
// what makes governed review never invisible: the assignee=me dashboard has
// someone to surface the task to. Returns user IDs.
func (s *Server) fallbackReviewAssignees(ctx context.Context, proj *store.Project, mode string) []string {
	if s.AuthStore == nil || proj.WorkspaceID == "" {
		return nil
	}
	requiredPerm := platauth.PermReview
	if mode == "translate" {
		requiredPerm = platauth.PermTranslate
	}
	members, err := s.AuthStore.ListMembers(ctx, proj.WorkspaceID)
	if err != nil {
		slog.Info("create-review-tasks: workspace member lookup failed", "workspace", proj.WorkspaceID, "error", err)
		return nil
	}
	var owners, others []string
	for _, m := range members {
		// Workspace-role default permissions (owner/admin = full, member =
		// translate-capable) decide review capability when no project membership
		// narrows it, the same fallback the permission layer resolves with.
		if !platauth.DefaultPermissionsForRole(m.Role).Permissions.Has(requiredPerm) {
			continue
		}
		if m.Role == platauth.RoleOwner {
			owners = append(owners, m.UserID)
		} else {
			others = append(others, m.UserID)
		}
	}
	if len(owners) > 0 {
		return owners
	}
	return others
}

// findMembersForLocale returns the project members who get the task for a
// language of a push: those whose role has the permission for the mode, whose
// languages include the locale, and whose part of the content the push touched.
// A member without a limit on the content is considered for every push.
//
// The members are chosen for each point the push touched, and taken together: a
// reviewer of one brand does not take the place of the people of another. Each
// member is in the result once. everyPart is false when a point has nobody, and
// the caller sends review work to the workspace owners too
// (fallbackReviewAssignees).
//
// At a point, members who are not editors come first. The editors
// (auth.IsEditor), with a limited reach or without one, get the task only when
// there is nobody else. This queue grows with the content pushed, and an
// editor's own work is the voice and the terms: a team with reviewers does not
// fill an editor's list, and a team of editors alone still gets its tasks.
//
// No points means that the collections of the push did not resolve. Every member
// is then considered: a push must not reach nobody because its place is unknown.
func (s *Server) findMembersForLocale(ctx context.Context, members []*platauth.ProjectMembership, locale, mode string, points []map[string]string) (chosen []*platauth.ProjectMembership, everyPart bool) {
	if s.AuthStore == nil {
		return nil, false
	}
	requiredPerm := platauth.PermReview
	if mode == "translate" {
		requiredPerm = platauth.PermTranslate
	}

	var others, editors []*platauth.ProjectMembership
	for _, m := range members {
		// An empty list of languages is all of them.
		if len(m.Languages) > 0 && !slices.Contains(m.Languages, locale) {
			continue
		}
		rt, err := s.AuthStore.GetRoleTemplate(ctx, m.WorkspaceID, m.RoleID)
		if err != nil || !rt.Permissions.Has(requiredPerm) {
			continue
		}
		if platauth.IsEditor(rt.Permissions) {
			editors = append(editors, m)
		} else {
			others = append(others, m)
		}
	}
	if len(points) == 0 {
		if len(others) == 0 {
			others = editors
		}
		return others, len(others) > 0
	}

	everyPart = true
	taken := map[string]bool{}
	for _, point := range points {
		here := membersAt(others, point)
		if len(here) == 0 {
			here = membersAt(editors, point)
		}
		if len(here) == 0 {
			everyPart = false
		}
		for _, m := range here {
			if !taken[m.UserID] {
				taken[m.UserID] = true
				chosen = append(chosen, m)
			}
		}
	}
	return chosen, everyPart
}

// membersAt returns the members whose reach covers the point.
func membersAt(members []*platauth.ProjectMembership, point map[string]string) []*platauth.ProjectMembership {
	var here []*platauth.ProjectMembership
	for _, m := range members {
		if (platauth.CoordinateReach{}).Add(m.Coordinates).Reaches(point) {
			here = append(here, m)
		}
	}
	return here
}

// pushPoints resolves the distinct points a push touched, by walking its items
// to the collections that hold them and reading the coordinates each collection
// recorded. Returns nil when nothing resolves, which routes as before.
func (s *Server) pushPoints(ctx context.Context, projectID, items string) []map[string]string {
	if s.ContentStore == nil || items == "" {
		return nil
	}
	wanted := map[string]bool{}
	for name := range strings.SplitSeq(items, ",") {
		if name = strings.TrimSpace(name); name != "" {
			wanted[name] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}

	all, err := s.ContentStore.ListItems(ctx, projectID, "main")
	if err != nil {
		slog.InfoContext(ctx, "push points: cannot list items; routing to everyone",
			"project", projectID, "error", err)
		return nil
	}
	collectionIDs := map[string]bool{}
	for _, it := range all {
		if it != nil && wanted[it.Name] && it.CollectionID != "" {
			collectionIDs[it.CollectionID] = true
		}
	}
	if len(collectionIDs) == 0 {
		return nil
	}

	collections, err := s.ContentStore.ListCollections(ctx, projectID, "main")
	if err != nil {
		slog.InfoContext(ctx, "push points: cannot list collections; routing to everyone",
			"project", projectID, "error", err)
		return nil
	}
	seen := map[string]bool{}
	var points []map[string]string
	for _, col := range collections {
		if col == nil || !collectionIDs[col.ID] {
			continue
		}
		// The default point (a collection that declared no coordinates) is a
		// real place content sits, so it is carried as an empty point rather
		// than skipped. Only a member limited to some other region misses it.
		key := platauth.CoordinateFilter(col.Context).String()
		if seen[key] {
			continue
		}
		seen[key] = true
		points = append(points, col.Context)
	}
	return points
}
