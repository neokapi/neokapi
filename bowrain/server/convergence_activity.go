package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/analytics"
	"github.com/neokapi/neokapi/bowrain/billing"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/id"
)

// The activity of a stream (#4398). Each view that ends records what it did
// (recordViewActivity). When the stream goes quiet, the reconciler publishes
// the stream's work, item and language events and one summary for all the
// views since the last summary (summarizeActivity), so a burst of pushes
// yields one event of each kind rather than one per view. A stream that
// never goes quiet is summarized when its oldest record reaches the cap.
//
// Quiet means: no view has ended for activityQuietAfter, and the stream has
// no running view, no lease held and no unread mark.
const (
	activityQuietAfter = 30 * time.Second
	activityCap        = time.Hour
)

// Activity summary endings.
const (
	endedQuiet = "quiet"
	endedCap   = "cap"
)

// viewActivity is what a view did that the needs-work set does not keep.
type viewActivity struct {
	drafted     map[string]map[string]bool // locale → items
	held        map[string]int             // hold reason → rows
	checkFailed int
	// wrote is set when a target of the stream changed while the view ran
	// (viewWork.targetsChanged), read once when the view ends, or when the
	// view drafted on another server.
	wrote bool
}

// recordWrote records that the view changed a target on another server, before
// this one read the cursor of the change log.
func (vw *viewWork) recordWrote() {
	vw.mu.Lock()
	defer vw.mu.Unlock()
	vw.act.wrote = true
}

// recordDrafted records the items the view queued drafts for in the language.
func (vw *viewWork) recordDrafted(locale string, items []string) {
	vw.mu.Lock()
	defer vw.mu.Unlock()
	if vw.act.drafted == nil {
		vw.act.drafted = map[string]map[string]bool{}
	}
	if vw.act.drafted[locale] == nil {
		vw.act.drafted[locale] = map[string]bool{}
	}
	for _, it := range items {
		vw.act.drafted[locale][it] = true
	}
}

// recordHeld records rows a gate held, with its reason.
func (vw *viewWork) recordHeld(reason string, rows int) {
	if rows <= 0 {
		return
	}
	vw.mu.Lock()
	defer vw.mu.Unlock()
	if vw.act.held == nil {
		vw.act.held = map[string]int{}
	}
	vw.act.held[reason] += rows
}

// recordCheckFailed records rows whose recheck failed.
func (vw *viewWork) recordCheckFailed(rows int) {
	if rows <= 0 {
		return
	}
	vw.mu.Lock()
	defer vw.mu.Unlock()
	vw.act.checkFailed += rows
}

// viewActivityRecord builds the record of an ended view: its outcome, what
// it drafted, held and rechecked, and the rows it found current.
func viewActivityRecord(run *bstore.ConvergenceRun, vw *viewWork, cleared []bstore.WorkRow, standing *convergence.Standing, tokens int, needsPerson int) bstore.StreamActivity {
	a := bstore.StreamActivity{
		At: time.Now(), Views: 1, Passes: run.Passes, Tokens: tokens,
		BlockedOnSource: run.BlockedOnSource, NeedsPerson: needsPerson,
		RunID: run.ID, State: run.State, StallReason: run.StallReason,
	}
	switch run.State {
	case bstore.ConvergenceRunFailed:
		a.Failed = 1
	case bstore.ConvergenceRunCanceled:
		a.Canceled = 1
	}
	if standing != nil {
		for _, ls := range standing.Locales() {
			a.ViaMemory += ls.ViaMemory
			a.ViaAI += ls.ViaAI
			if n := ls.ViaMemory + ls.ViaAI; n > 0 {
				if a.Produced == nil {
					a.Produced = map[string]int{}
				}
				a.Produced[ls.Locale] = n
			}
		}
	}
	if vw != nil {
		vw.mu.Lock()
		for l, items := range vw.act.drafted {
			if a.Drafted == nil {
				a.Drafted = map[string][]string{}
			}
			a.Drafted[l] = slices.Sorted(maps.Keys(items))
			a.DraftedCount += len(items)
		}
		if len(vw.act.held) > 0 {
			a.Held = maps.Clone(vw.act.held)
		}
		a.CheckFailed = vw.act.checkFailed
		vw.mu.Unlock()
	}
	items := map[string]bool{}
	for _, r := range cleared {
		a.ConvergedCount++
		if r.Item == "" {
			a.ConvergedAll = true
			continue
		}
		items[r.Item] = true
	}
	a.Converged = slices.Sorted(maps.Keys(items))
	// A manual run can draft the whole stream without a single work mark, so
	// a view whose drafts changed a target delivers once its jobs have ended:
	// when it converged, and when it parked, which it does only after its
	// last pass. A park on checks that a few translations fail still delivers
	// the rest; the delivery bar holds the failing ones back. A view that
	// queued drafts which changed no target (a redraft of the same text, or
	// a job over blocks it does not translate) delivers nothing, nor does a
	// failed or canceled view, which may have left jobs running.
	wrote := false
	if vw != nil {
		vw.mu.Lock()
		wrote = vw.act.wrote
		vw.mu.Unlock()
	}
	drafted := a.DraftedCount > 0 && wrote &&
		(run.State == bstore.ConvergenceRunConverged || run.State == bstore.ConvergenceRunParked)
	a.Deliver = runStream(run.Stream) == mainStream && (len(cleared) > 0 || drafted)
	return a
}

// changePage is how many change log entries one read of targetsChanged asks
// for, and changePages how many reads it makes before it answers yes.
const (
	changePage  = 500
	changePages = 20
)

// noteTargetsChanged records whether a target of the stream changed since the
// view opened, from the change log: the store logs a target only when its
// text moved, whether a draft or a content memory recycle wrote it. A change
// another writer made while the view ran (a push, an editor save) counts too,
// and publishing a real change is never wrong. A log that cannot be read, or
// that holds more entries than the reads cover, answers yes, so a view that
// may have written still delivers; a publication of content the bundle
// already holds leaves its pointer as it is. A view that read no cursor
// answers no, and delivers only as a cleared or converged view does.
func (vw *viewWork) noteTargetsChanged(ctx context.Context) {
	if vw == nil {
		return
	}
	wrote := vw.targetsChanged(ctx)
	vw.mu.Lock()
	vw.act.wrote = vw.act.wrote || wrote
	vw.mu.Unlock()
}

func (vw *viewWork) targetsChanged(ctx context.Context) bool {
	cs := vw.o.server.ContentStore
	if !vw.changesKnown || cs == nil {
		return false
	}
	from := vw.changesFrom
	for range changePages {
		page, err := cs.GetChanges(ctx, vw.projectID, vw.stream, from, nil, changePage)
		if err != nil {
			slog.WarnContext(ctx, "convergence: reading the stream's changes failed; the view delivers",
				"project", vw.projectID, "stream", vw.stream, "error", err)
			return true
		}
		for _, c := range page.Changes {
			if strings.HasPrefix(c.ChangeType, "target_") {
				return true
			}
		}
		if !page.HasMore {
			return false
		}
		from = page.NewCursor
	}
	return true
}

// recordViewActivity records what an ended view did in its stream's
// activity. A failure is logged: the view's outcome stands without it.
func (o *convergenceOrchestrator) recordViewActivity(ctx context.Context, run *bstore.ConvergenceRun, vw *viewWork, cleared []bstore.WorkRow, standing *convergence.Standing, tokens int) {
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		return
	}
	needsPerson := 0
	if rows, err := runs.NeedsPerson(ctx, run.ProjectID, runStream(run.Stream)); err == nil {
		for _, items := range rows {
			needsPerson += len(items)
		}
	}
	vw.noteTargetsChanged(ctx)
	a := viewActivityRecord(run, vw, cleared, standing, tokens, needsPerson)
	if err := runs.RecordActivity(ctx, run.ProjectID, run.Stream, a); err != nil {
		slog.WarnContext(ctx, "convergence: recording a view's activity failed",
			"project", run.ProjectID, "stream", run.Stream, "run", run.ID, "error", err)
	}
}

// summarizeActivity publishes the activity of each stream that went quiet,
// or whose oldest record reached the cap. Every server summarizes; of two
// taking the same stream, one gets its records.
func (o *convergenceOrchestrator) summarizeActivity(ctx context.Context) {
	runs := o.server.ConvergenceRunStore
	if runs == nil || ctx.Err() != nil {
		return
	}
	now := time.Now()
	due, err := runs.ActivityToSummarize(ctx, now.Add(-o.activityQuiet), now.Add(-o.activityCap), now, streamCandidates)
	if err != nil {
		slog.WarnContext(ctx, "convergence: listing the activity to summarize failed", "error", err)
		return
	}
	for _, c := range due {
		records, err := runs.TakeActivity(ctx, c.ProjectID, c.Stream, now)
		if err != nil {
			slog.WarnContext(ctx, "convergence: taking a stream's activity failed",
				"project", c.ProjectID, "stream", c.Stream, "error", err)
			continue
		}
		if len(records) == 0 {
			continue
		}
		// A project deleted after its activity was listed has nothing to
		// report to: its feed and its workspace went with it. The records
		// taken above are dropped with it, and no event names it.
		proj, err := o.summaryProject(ctx, c.ProjectID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			slog.WarnContext(ctx, "convergence: reading a project's languages failed", "project", c.ProjectID, "error", err)
		}
		sum := bstore.MergeActivity(records)
		ended := endedQuiet
		if !c.Quiet {
			ended = endedCap
			// Delivery waits for main to go quiet: the delivery owed is
			// kept for the next summary.
			if sum.Deliver {
				if err := runs.RecordActivity(ctx, c.ProjectID, c.Stream, bstore.StreamActivity{At: now, Deliver: true}); err != nil {
					slog.WarnContext(ctx, "convergence: keeping a delivery owed failed",
						"project", c.ProjectID, "stream", c.Stream, "error", err)
				}
				sum.Deliver = false
			}
		}
		o.publishActivity(ctx, proj, c.ProjectID, c.Stream, ended, sum, now)
	}
}

// summaryProject reads the project a summary is for. It answers
// sql.ErrNoRows, as the stores do, for a project that no longer exists.
func (o *convergenceOrchestrator) summaryProject(ctx context.Context, projectID string) (*platstore.Project, error) {
	cs := o.server.ContentStore
	if cs == nil {
		return nil, nil
	}
	proj, err := cs.GetProject(ctx, projectID)
	if err == nil && proj == nil {
		return nil, sql.ErrNoRows
	}
	return proj, err
}

// languageStates returns each target language's state on the stream now,
// and the languages that passed and fell behind since the stream last went
// quiet, sorted. The states are recorded for the next comparison. proj is
// the project the stream belongs to; with none, no language is compared.
func (o *convergenceOrchestrator) languageStates(ctx context.Context, proj *platstore.Project, stream string) (passed, behind, newlyPassed, fellBehind []string) {
	runs := o.server.ConvergenceRunStore
	if runs == nil || proj == nil {
		return nil, nil, nil, nil
	}
	projectID := proj.ID
	owed, all, err := runs.LanguagesOwed(ctx, projectID, stream)
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the languages owed failed", "project", projectID, "stream", stream, "error", err)
		return nil, nil, nil, nil
	}
	prev, err := runs.StreamLanguages(ctx, projectID, stream)
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading a stream's language states failed", "project", projectID, "stream", stream, "error", err)
		prev = map[string]string{}
	}
	covered, err := runs.CoveredLanguages(ctx, projectID, stream)
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the languages a stream's full passes covered failed", "project", projectID, "stream", stream, "error", err)
		return nil, nil, nil, nil
	}
	states := map[string]string{}
	for _, loc := range proj.TargetLanguages {
		l := string(loc)
		// A language no whole-stream derive has answered for is behind,
		// whatever the needs-work set names: no derive has measured it.
		// One announced as passed is announced as fallen behind.
		if all || owed[l] || !covered[l] {
			states[l] = bstore.LanguageBehind
			behind = append(behind, l)
			if prev[l] == bstore.LanguagePassed {
				fellBehind = append(fellBehind, l)
			}
			continue
		}
		states[l] = bstore.LanguagePassed
		passed = append(passed, l)
		if prev[l] != bstore.LanguagePassed {
			newlyPassed = append(newlyPassed, l)
		}
	}
	if !maps.Equal(states, prev) {
		if err := runs.SetStreamLanguages(ctx, projectID, stream, states); err != nil {
			slog.WarnContext(ctx, "convergence: recording a stream's language states failed", "project", projectID, "stream", stream, "error", err)
		}
	}
	for _, s := range [][]string{passed, behind, newlyPassed, fellBehind} {
		slices.Sort(s)
	}
	return passed, behind, newlyPassed, fellBehind
}

// publishActivity publishes a stream's summarized activity: one event of
// each kind with something to report, then the summary. proj is the project
// read for the summary, nil when it could not be read; its languages are
// then not compared and the events name no workspace.
func (o *convergenceOrchestrator) publishActivity(ctx context.Context, proj *platstore.Project, projectID, stream, ended string, sum bstore.StreamActivity, now time.Time) {
	stream = runStream(stream)
	var passed, behind, newlyPassed, fellBehind []string
	// Language states are compared only when the stream is quiet: a busy
	// stream's languages owe the work in flight.
	if ended == endedQuiet {
		passed, behind, newlyPassed, fellBehind = o.languageStates(ctx, proj, stream)
	}
	// The summary's outcome is the stream's state now, worded as a run
	// outcome; the last view's stays when the state cannot be read.
	if !sum.Empty() {
		sum.State, sum.StallReason = o.summaryOutcome(ctx, projectID, stream, ended, sum)
	}
	bus := o.server.EventBus
	if bus == nil {
		return
	}
	var wsID string
	if proj != nil {
		wsID = proj.WorkspaceID
	}
	slug := o.workspaceSlugFor(ctx, wsID)
	// An overlay's events say so, and stay out of the feed (#4487).
	overlay := o.server.overlayStream(ctx, projectID, stream)
	publish := func(t platev.EventType, data map[string]string) {
		base := map[string]string{
			"workspace_id":   wsID,
			"workspace_slug": slug,
			"stream":         stream,
			"ended":          ended,
			"since":          sum.Since.UTC().Format(time.RFC3339),
			"until":          now.UTC().Format(time.RFC3339),
		}
		if overlay {
			base[platev.DataStreamKind] = platev.StreamKindOverlay
		}
		maps.Copy(base, data)
		bus.Publish(platev.Event{
			ID: id.New(), Type: t, Source: "convergence", ProjectID: projectID,
			Timestamp: now.UTC(), Data: base,
		})
	}

	if sum.DraftedCount > 0 {
		items := sum.DraftedItems()
		publish(platev.EventWorkDrafted, map[string]string{
			"items":         strings.Join(items, ","),
			"items_count":   strconv.Itoa(len(items)),
			"locales":       strings.Join(sum.DraftedLocales(), ","),
			"drafted_count": strconv.Itoa(sum.DraftedCount),
		})
	}
	if sum.CheckFailed > 0 {
		publish(platev.EventWorkCheckFailed, map[string]string{"count": strconv.Itoa(sum.CheckFailed)})
	}
	if held := sum.HeldCount(); held > 0 {
		raw, _ := json.Marshal(sum.Held)
		publish(platev.EventWorkHeld, map[string]string{
			"reasons":           strings.Join(slices.Sorted(maps.Keys(sum.Held)), ","),
			"held_count":        strconv.Itoa(held),
			"held":              string(raw),
			"blocked_on_source": strconv.Itoa(sum.BlockedOnSource),
		})
	}
	if sum.NeedsPerson > 0 {
		publish(platev.EventWorkNeedsPerson, map[string]string{"count": strconv.Itoa(sum.NeedsPerson)})
	}
	if sum.ConvergedCount > 0 {
		publish(platev.EventItemConverged, map[string]string{
			"items":       strings.Join(sum.Converged, ","),
			"items_count": strconv.Itoa(len(sum.Converged)),
			"rows_count":  strconv.Itoa(sum.ConvergedCount),
			"all_items":   strconv.FormatBool(sum.ConvergedAll),
		})
	}
	// The language events say how many rows converged beside them, so a
	// consumer of both kinds can act once per summary.
	converged := strconv.Itoa(sum.ConvergedCount)
	if len(newlyPassed) > 0 {
		publish(platev.EventLanguagePassedCheck, map[string]string{"locales": strings.Join(newlyPassed, ","), "converged_count": converged})
	}
	if len(fellBehind) > 0 {
		publish(platev.EventLanguageFellBehind, map[string]string{
			"locales": strings.Join(fellBehind, ","), "converged_count": converged,
			"also_passed": strconv.FormatBool(len(newlyPassed) > 0),
		})
	}

	deliver := ended == endedQuiet && sum.Deliver
	if sum.Empty() && !deliver {
		return
	}
	if !sum.Empty() {
		o.server.trackEvent(convergenceDistinctID(wsID, projectID), analytics.EventConvergenceActivitySummarized,
			activitySummarizedProps(sum, wsID, projectID, stream, ended, len(passed), len(behind), now))
	}
	locales := slices.Sorted(maps.Keys(sum.Produced))
	if len(locales) == 0 {
		locales = append(sum.DraftedLocales(), behind...)
		slices.Sort(locales)
		locales = slices.Compact(locales)
	}
	publish(platev.EventConvergenceActivitySummarized, map[string]string{
		"run_id":            sum.RunID,
		"standing":          languageStandingJSON(passed, behind, sum),
		"views":             strconv.Itoa(sum.Views),
		"failed":            strconv.Itoa(sum.Failed),
		"canceled":          strconv.Itoa(sum.Canceled),
		"state":             sum.State,
		"stall_reason":      sum.StallReason,
		"passes":            strconv.Itoa(sum.Passes),
		"produced_count":    strconv.Itoa(sum.ViaMemory + sum.ViaAI),
		"via_memory":        strconv.Itoa(sum.ViaMemory),
		"via_ai":            strconv.Itoa(sum.ViaAI),
		"tokens":            strconv.Itoa(sum.Tokens),
		"blocked_on_source": strconv.Itoa(sum.BlockedOnSource),
		"drafted_count":     strconv.Itoa(sum.DraftedCount),
		"converged_count":   strconv.Itoa(sum.ConvergedCount),
		"check_failed":      strconv.Itoa(sum.CheckFailed),
		"held_count":        strconv.Itoa(sum.HeldCount()),
		"needs_person":      strconv.Itoa(sum.NeedsPerson),
		"locales":           strings.Join(locales, ","),
		"locales_count":     strconv.Itoa(len(locales)),
		"languages_passed":  strings.Join(passed, ","),
		"languages_behind":  strings.Join(behind, ","),
		"deliver":           strconv.FormatBool(deliver),
	})
}

// summaryOutcome words the stream's state as the outcome of its summarized
// activity (streamOutcome). A summary at the cap finds the stream busy, and
// says so.
func (o *convergenceOrchestrator) summaryOutcome(ctx context.Context, projectID, stream, ended string, sum bstore.StreamActivity) (string, string) {
	if ended == endedCap {
		return bstore.ConvergenceRunRunning, ""
	}
	st, reason, err := o.server.streamState(ctx, projectID, stream)
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading a stream's state for its summary failed",
			"project", projectID, "stream", stream, "error", err)
		return sum.State, sum.StallReason
	}
	return streamOutcome(streamStateWord(st), reason, sum)
}

// activitySummarizedProps builds the convergence_activity_summarized payload:
// the period's outcome, its magnitude, what it spent and how much of its work
// content memory covered. Every size is bucketed and nothing carries content.
func activitySummarizedProps(sum bstore.StreamActivity, workspaceID, projectID, stream, ended string, passed, behind int, until time.Time) map[string]any {
	props := analytics.Props(workspaceID, projectID)
	props["outcome"] = sum.State
	props["stall_reason"] = sum.StallReason
	props["ended"] = ended
	props["main_stream"] = runStream(stream) == mainStream
	props["passes"] = sum.Passes
	props["views"] = analytics.CountBucket(sum.Views)
	props["failed_views"] = analytics.CountBucket(sum.Failed)
	props["via_memory"] = analytics.CountBucket(sum.ViaMemory)
	props["via_ai"] = analytics.CountBucket(sum.ViaAI)
	props["drafted"] = analytics.CountBucket(sum.DraftedCount)
	props["converged"] = analytics.CountBucket(sum.ConvergedCount)
	props["check_failed"] = analytics.CountBucket(sum.CheckFailed)
	props["held"] = analytics.CountBucket(sum.HeldCount())
	props["needs_person"] = analytics.CountBucket(sum.NeedsPerson)
	props["blocked_on_source"] = analytics.CountBucket(sum.BlockedOnSource)
	props["languages_passed"] = analytics.CountBucket(passed)
	props["languages_behind"] = analytics.CountBucket(behind)
	duration := time.Duration(0)
	if !sum.Since.IsZero() && until.After(sum.Since) {
		duration = until.Sub(sum.Since)
	}
	props["duration_bucket"] = analytics.DurationBucket(duration)
	// Grant sizing: what the period's drafts cost (1 token is about 1
	// credit) and the share of its work content memory covered.
	props[analytics.PropConsumedCreditsBucket] = analytics.CreditBucket(billing.TokensToCredits(sum.Tokens))
	props[analytics.PropMemoryLeveragePctBucket] = analytics.SharePercentBucket(sum.ViaMemory, sum.ViaMemory+sum.ViaAI)
	return props
}

// languageStandingJSON renders each language's state on a quiet stream as the
// per-language standing the feed shows, with how many translations the views
// produced in it: a language that passed is shippable, one behind is pending,
// or parked when the last view parked. While the stream is busy, the languages
// something was produced in are pending. "" is no language.
func languageStandingJSON(passed, behind []string, sum bstore.StreamActivity) string {
	var standing []bstore.ConvergenceLocaleStanding
	add := func(state string, languages []string) {
		for _, l := range languages {
			standing = append(standing, bstore.ConvergenceLocaleStanding{Locale: l, State: state, Produced: sum.Produced[l]})
		}
	}
	add("shippable", passed)
	if sum.State == bstore.ConvergenceRunParked {
		add("parked", behind)
	} else {
		add("pending", behind)
	}
	if len(standing) == 0 {
		add("pending", slices.Sorted(maps.Keys(sum.Produced)))
	}
	return standingJSON(standing)
}
