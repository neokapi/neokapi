package host

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/host/output"
)

// setAsideCounts counts what the warnings of a plan leave out: files no
// installed reader opens, and targets a run does not write
// (unsafeTargetWarnings).
func setAsideCounts(warnings []check.Warning) (unread, left int) {
	for _, w := range warnings {
		if w.Code == check.WarningFormatNoReader {
			unread++
		} else {
			left++
		}
	}
	return unread, left
}

// formatPlanLine compresses the up-plan into the one-line header a run prints
// before executing, cost visibility before any tokens burn.
func formatPlanLine(plan UpPlanOutput) string {
	t := plan.Totals
	if plan.Monolingual {
		return "plan: no target languages, reconciling the source only"
	}
	if plan.NoTargets {
		return "plan: no collection has a target path, reconciling the source only"
	}
	unread, left := setAsideCounts(plan.Warnings)
	if plan.readNothing && unread > 0 {
		return fmt.Sprintf("plan: nothing priced: no installed reader opens this project's content (%d file(s) set aside)",
			unread)
	}
	// What the run leaves out is named on every other line, so a plan over part
	// of the project never reads as a plan over all of it.
	aside := ""
	if unread > 0 {
		aside = fmt.Sprintf(" · %d file(s) set aside: no reader installed", unread)
	}
	if left > 0 {
		aside += fmt.Sprintf(" · %d translated file(s) left as they are, named at the end", left)
	}
	if t.LeftForPerson > 0 {
		aside = fmt.Sprintf(" · %d wait for a person: their source changed after somebody wrote the translation", t.LeftForPerson) + aside
	}
	if t.MissingTarget == 0 && t.Stale == 0 && t.Unanswered == 0 && t.OutdatedFiles == 0 {
		if t.UnreadTargets > 0 {
			return "plan: " + unpriced(t.UnreadTargets) + aside
		}
		if plan.waiting > 0 {
			aside = fmt.Sprintf(" · %d have a new translation since their source changed, and wait for a person", plan.waiting) + aside
		}
		if t.InFiles > 0 {
			return fmt.Sprintf("plan: nothing to translate · %d translation(s) in the language files: %s",
				t.InFiles, waitForPerson(plan.inFilesOf)) + olderPromptNote(plan) + aside
		}
		if t.LeftForPerson > 0 || plan.waiting > 0 {
			return "plan: nothing to translate" + aside
		}
		if plan.upToDate {
			return "plan: every language is up to date, so this run drafts nothing and verifies gates" + aside
		}
		if aside != "" {
			return "plan: every block it could read has a committed target with a match in the content memory, so this run verifies gates" + aside
		}
		return "plan: every block has a committed target with a match in the content memory, so this run verifies gates"
	}
	if t.ToTranslate == 0 && t.OutdatedFiles == 0 && t.Held > 0 {
		return fmt.Sprintf("plan: nothing to translate · %d translation(s) ready, not written: %s", t.Held, plan.heldWaits()) + aside
	}
	// The kinds of work the run will do, then what it costs. Each kind is named
	// on its own. A stale unit holds a translation of an earlier source, and
	// the run spends a provider call replacing it. An unanswered unit holds a
	// translation the record does not stand behind, and the draft replaces it.
	// The leverage and token figures cover all of them, because the run treats
	// them alike.
	var work []string
	of := t.work()
	if of.missing > 0 {
		work = append(work, fmt.Sprintf("%d block(s) missing", of.missing))
	}
	if of.stale > 0 {
		// A run whose flow drafts nothing leaves the ones the content memory
		// does not answer as they are.
		doing := "re-drafting "
		if !plan.FlowDrafts {
			doing = ""
		}
		work = append(work, fmt.Sprintf("%s%d stale block(s): their source reads differently now than when the translation was made", doing, of.stale))
	}
	if t.OutdatedFiles > 0 {
		work = append(work, fmt.Sprintf("writing %d translated file(s) again: their source lost a block or has its blocks in another order", t.OutdatedFiles))
	}
	if of.unanswered > 0 {
		doing := "drafting "
		if !plan.FlowDrafts {
			doing = ""
		}
		work = append(work, fmt.Sprintf("%s%d block(s) with no match in the content memory", doing, of.unanswered))
	}
	// Stored AI translations are named the way the run's own per-locale line
	// names them, and only when there are any: a run that serves nothing from
	// the store reads as it always has.
	drafts := ""
	if t.Drafts > 0 {
		drafts = fmt.Sprintf(" · %d stored", t.Drafts)
	}
	line := fmt.Sprintf("plan: %s · %d recycled%s · %d AI · ≈%s tokens%s",
		strings.Join(work, " · "), t.MemoryExact, drafts, t.AIRemaining, compactTokens(t.TokenEstimate), olderPromptNote(plan))
	if t.UnreadTargets > 0 {
		line += " · " + unpriced(t.UnreadTargets)
	}
	if t.OutOfReach > 0 {
		line += fmt.Sprintf(" · %d left as they are: this run drafts nothing", t.OutOfReach)
	}
	if t.Held > 0 {
		line += fmt.Sprintf(" · %d ready, not written: %s", t.Held, plan.heldWaits())
	}
	if plan.Provider != "" {
		if plan.Subscription {
			line += fmt.Sprintf(" · %s (your subscription)", plan.Provider)
		} else {
			line += " · " + plan.Provider
		}
	}
	return line + aside
}

// unpriced names the blocks a plan cannot price (UpPlanScope.UnreadTargets).
func unpriced(n int) string {
	return fmt.Sprintf("%d block(s) not priced: this checkout has no project store yet", n)
}

// compactTokens renders a token estimate with two significant digits (61k,
// 1.2M).
func compactTokens(n int) string {
	n = tool.RoundEstimate(n)
	unit, scale := "", 1
	switch {
	case n >= 1_000_000:
		unit, scale = "M", 1_000_000
	case n >= 1_000:
		unit, scale = "k", 1_000
	}
	return strconv.FormatFloat(float64(n)/float64(scale), 'f', -1, 64) + unit
}

// AddUpFlags registers the `kapi up` flag set. Exported so a plugin that owns
// the up verb in a server-connected install (kapi-bowrain) presents the exact
// same local surface and delegates to ExecuteUp for the local venue.
func AddUpFlags(cmd Command) {
	cmd.Flags().Int("passes", 0, "maximum reconciliation passes (0 = loop until up to date or waiting for review, capped at 5; 1 = single pass)")
	cmd.Flags().Int("jobs", 0, "how many languages to catch up concurrently per pass (0 = defaults.jobs in kapi.yaml, else 4)")
	cmd.Flags().Bool("no-extract", false, "skip the pre-pass source-drift check and block-store re-extraction")
	cmd.Flags().Bool("no-checks", false, "skip the bound checks in the loop (produced blocks count as translated even when failing guardrails)")
	cmd.Flags().Bool("recycle-only", false, "fill only the targets with an exact match in the content memory, in one pass, with no provider calls")
	cmd.Flags().Bool("materialize", false, "after the loop, write target-language files from the project store for every shippable locale (forces defaults.materialize: on-converge)")
	cmd.Flags().Bool("pre-review", false, "after the run, have the AI review tool score each translation awaiting review; a score is advisory and never approves a block")
	cmd.Flags().String(redraftFlag, "", "what to do with stored AI translations made with an older prompt: keep (serve them) or redraft (translate them again); unset prompts at a terminal and keeps elsewhere")
	cmd.Flags().Bool("plan", false, "dry run: report pending work, content-memory leverage, and a token estimate per (collection, locale), with no provider calls and no writes")
	cmd.Flags().Bool("json", false, "output the structured result as JSON")
}

// WarnResultsNotPushed prints the warning a local run of a connected project
// gets when no installed plugin can push its results (UpVenueDecision.
// NotPushed). It prints nothing for any other run, and under --quiet.
func (a *App) WarnResultsNotPushed(cmd Command, dec UpVenueDecision) {
	if a.Quiet || dec.NotPushed == "" {
		return
	}
	fmt.Fprintln(cmd.ErrOrStderr(), notPushedWarning(dec.NotPushed))
}

// ExecuteUp is the local-venue `kapi up` execution behind the command: load
// the project, honor --plan, ensure an AI provider, then run the convergence
// loop with the live UX (plan-first header, per-locale TTY progress, NDJSON
// under --json). Exported so the kapi-bowrain plugin's `up`, which owns the
// verb in a connected install and adds the server venue, can delegate the
// local venue here and stay byte-identical with the built-in behavior.
func (a *App) ExecuteUp(cmd Command, projectPath string) error {
	proj, perr := a.LoadProjectInteractive(cmd.Context(), projectPath, LoadProjectInteractiveOptions{AssumeYes: a.AssumeYes})
	if perr != nil {
		return fmt.Errorf("load project: %w", perr)
	}
	a.InitRegistries()

	// Rows keyed by a locale spelling the lookups no longer ask for would read
	// as leverage the project lacks; say so before the plan prices the work.
	a.WarnStoreLocaleDrift(cmd, projectPath)

	olderPrompt, decided, err := olderPromptFlag(cmd)
	if err != nil {
		return err
	}
	if !decided {
		olderPrompt, decided = a.projectRedraft()
	}
	a.olderPrompt = olderPrompt

	preReview := BoolFlag(cmd, "pre-review")
	if BoolFlag(cmd, "plan") {
		if preReview {
			return errors.New("--pre-review scores translations after a run; --plan runs nothing")
		}
		return a.runUpPlan(cmd, proj, projectPath)
	}
	if preReview && a.printOps != nil {
		return errors.New("--pre-review scores translations after a run; --print-ops writes nothing")
	}

	passes, _ := cmd.Flags().GetInt("passes")
	if passes < 0 {
		return fmt.Errorf("--passes must be >= 0 (0 = loop until up to date), got %d", passes)
	}
	// --passes 1 is a single pass (no loop); 0 loops to the default cap;
	// N > 1 loops with N as the cap.
	untilGate := passes != 1
	maxPasses := passes
	if maxPasses == 0 {
		maxPasses = ConvergeMaxPassesDefault
	}
	// A recycle-only pass has nothing to loop on: a second pass would find
	// the same exact matches already filled.
	recycleOnly := BoolFlag(cmd, "recycle-only")
	if recycleOnly {
		untilGate, maxPasses = false, 1
	}
	if a.printOps == nil {
		// The run writes to the project store. Created before the run is priced,
		// the plan knows which languages the run passes over.
		layout, err := project.LayoutFor(projectPath)
		if err != nil {
			return err
		}
		if _, err := a.ProjectDB(cmd.Context(), layout.Root); err != nil {
			return fmt.Errorf("open the project store: %w", err)
		}
	}
	tty := a.DefaultAISetupIO(cmd).IsTTY()
	needsSetup := tty && preReview && proj.DeclaresTargetLanguages() && proj.WritesTargets()
	if !preReview && !recycleOnly {
		// Asked only when the run would call a provider, from the plan the
		// run's first pass works from, so an up-to-date project runs without a
		// model or a key. The plan reads the recipe's source language.
		a.ResolveSourceLang(proj.Defaults.SourceLanguage)
		need, err := a.convergeAISetup(cmd.Context(), proj, projectPath,
			planRun{cmd: cmd, noChecks: BoolFlag(cmd, "no-checks")}, runFlagToolConfig(cmd))
		if err != nil {
			return err
		}
		// The wizard sets the stored default, which never overrides a
		// provider the recipe names, so a missing key for one fails here,
		// before the run starts, on a terminal and off one alike.
		if err := need.Err(); err != nil {
			return err
		}
		needsSetup = need.Kind == AISetupChooseModel
		if needsSetup && !tty {
			// Nobody can choose a model here, and without one each file of the
			// first pass fails.
			return need.cause
		}
	}
	if needsSetup {
		if err := a.EnsureAIProviderInteractive(cmd); err != nil {
			return err
		}
	}
	jobs, _ := cmd.Flags().GetInt("jobs")
	if jobs <= 0 {
		jobs = proj.Defaults.Jobs
	}
	// A run that prints its change set (--print-ops) runs one pass and writes
	// nothing, so a second pass would find the same work pending.
	printing := a.printOps != nil
	if printing {
		untilGate, maxPasses = false, 1
	} else {
		// The rules files state the context this run converged under, so
		// they are written once the run is over.
		defer a.refreshRulesFilesAfterUp(cmd, projectPath)
	}

	// The recipe's source language governs the run, whatever the run prints,
	// so it is adopted here, before the branch that chooses the output mode,
	// rather than inside one of its arms. The plan preamble below and the loop
	// itself then read the same language (host/sourcelang.go).
	a.ResolveSourceLang(proj.Defaults.SourceLanguage)
	a.ResolveEncoding(proj.Defaults.Encoding)

	// The run is live by default: --json streams the convergence
	// events as NDJSON (one event per line, a final result record) for
	// agents and CI; otherwise a renderer paints per-locale progress
	// on stderr, in place on a TTY, line-per-event on plain streams.
	// --quiet keeps today's summary-only behavior.
	planned := plannedUp(cmd)
	jsonOut := BoolFlag(cmd, "json") && !printing
	var onEvent func(convergence.Event)
	var stream *output.NDJSONStream
	if jsonOut {
		// One stream for the whole NDJSON document, every progress line and the
		// closing result record, so a truncation anywhere in it is reported once,
		// at the end, instead of failing per event or vanishing.
		stream = output.NewNDJSONStream(cmd.OutOrStdout())
		onEvent = func(ev convergence.Event) { stream.Emit(ev) }
	} else if !a.Quiet {
		// Plan-first: one line of scope before any tokens burn (the
		// full dry-run table stays under --plan).
		//
		// The preamble is a courtesy line, so a plan that cannot be computed must
		// not stop a run that is otherwise fine, the converge below opens its own
		// content memory and does its own resolution. But it is REPORTED: the
		// preamble silently vanishing looks identical to a build where it was
		// never printed, and the usual cause (a memory store that will not open)
		// is the same fault that would make the plan's leverage figure wrong.
		if plan, perr := a.computeProjectPlan(cmd.Context(), proj, projectPath, planned); perr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: up: cannot show the plan preamble: %v (the run continues)\n", perr)
		} else {
			if !decided {
				if err := a.decideOlderPrompt(cmd, plan); err != nil {
					return err
				}
				plan = planUnder(plan, a.olderPrompt)
			}
			fmt.Fprintln(cmd.ErrOrStderr(), formatPlanLine(plan))
		}
		renderer := NewConvergeRenderer(cmd.ErrOrStderr(), isatty.IsTerminal(os.Stderr.Fd()))
		onEvent = renderer.OnEvent
	}
	// --json and --quiet print no plan line, so the stored AI translations
	// made with an older prompt are counted here: the result record carries
	// them, and --quiet notes them on stderr. With no line to answer, a run
	// that --redraft and the project left undecided keeps them.
	var olderOutcome *OlderPromptOutcome
	var olderPlan UpPlanOutput
	if (jsonOut || a.Quiet) && !printing {
		if plan, perr := a.computeProjectPlan(cmd.Context(), proj, projectPath, planned); perr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: up: cannot count the AI translations made with an older prompt: %v (the run continues)\n", perr)
		} else {
			olderPlan = planUnder(plan, a.olderPrompt)
			olderOutcome = a.olderPromptOutcome(olderPlan)
		}
	}

	var result ConvergeOutput
	if err := a.RunDefaultFlowConverge(cmd, proj, projectPath, ConvergeOptions{
		UntilGate:   untilGate,
		MaxPasses:   maxPasses,
		noExtract:   BoolFlag(cmd, "no-extract"),
		noChecks:    BoolFlag(cmd, "no-checks"),
		materialize: BoolFlag(cmd, "materialize"),
		jobs:        jobs,
		onEvent:     onEvent,
		capture:     &result,
		recycleOnly: recycleOnly,
	}); err != nil {
		// A run that left blocks unchanged because a program changed their
		// redaction placeholders completed: its summary carries the findings,
		// so it is printed before the run fails as a failed check does.
		if result.Findings != nil && !printing {
			if perr := PrintUpResultStream(cmd, stream, result); perr != nil {
				return perr
			}
		}
		return err
	}
	if printing {
		// The change set is the run's output (WithPrintedOps).
		writeSetAside(cmd.ErrOrStderr(), result.Warnings)
		return leftOutError(result.leftOut())
	}
	result.OlderPrompt = olderOutcome
	if olderOutcome != nil && a.Quiet && !jsonOut {
		fmt.Fprintln(cmd.ErrOrStderr(), "Note:"+strings.TrimPrefix(olderPromptNote(olderPlan), " ·"))
	}
	if preReview {
		pre, err := a.RunAIPreReview(cmd.Context(), projectPath, a.SourceLang, PreReviewOptions{})
		if err != nil {
			return fmt.Errorf("ai pre-review: %w", err)
		}
		result.PreReview = pre
	}
	if err := PrintUpResultStream(cmd, stream, result); err != nil {
		return err
	}
	return leftOutError(result.leftOut())
}

// PrintUpResult renders a convergence result the way `kapi up` does. Callers that
// streamed events into an NDJSONStream should use PrintUpResultStream instead, so
// the closing record joins the same stream and a truncation anywhere in the
// document is reported once.
func PrintUpResult(cmd Command, result ConvergeOutput) error {
	return PrintUpResultStream(cmd, nil, result)
}

// PrintUpResultStream renders a convergence result: the text summary, or, under
// --json, the NDJSON stream's closing record (the structured result, flat,
// discriminated like every other line), written to stream. A nil stream gets a
// fresh one, so a caller with no event phase needs no ceremony. Exported for the
// plugin's up verb, whose remote venue produces the same ConvergeOutput.
//
// The returned error carries the stream's verdict, not just this record's: an
// encode that failed 200 events ago left the consumer with a truncated document
// and must fail the command, while a consumer that closed the pipe must not
// (`kapi up --json | head` is ordinary use).
func PrintUpResultStream(cmd Command, stream *output.NDJSONStream, result ConvergeOutput) error {
	if !BoolFlag(cmd, "json") {
		return result.FormatText(cmd.OutOrStdout())
	}
	if stream == nil {
		stream = output.NewNDJSONStream(cmd.OutOrStdout())
	}
	// The record's own failure is already recorded on the stream; Report renders
	// it, with the count of what got through, for every path.
	_ = stream.Encode(struct {
		Type string `json:"type"`
		ConvergeOutput
	}{Type: "result", ConvergeOutput: result})
	return stream.Report("kapi up --json")
}
