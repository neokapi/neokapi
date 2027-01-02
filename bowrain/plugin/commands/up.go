package commands

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/venue/transfer"

	"github.com/mattn/go-isatty"
	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/project"
	bconn "github.com/neokapi/neokapi/host/venue/source"
	"github.com/spf13/cobra"
)

var (
	upLocal   bool
	upTimeout time.Duration
)

// upCmd is the hidden `server-up` plumbing behind `kapi up`'s server venue.
// The built-in up owns the verb in every install (the no-shadowing rule) and
// dispatches here, with the user's flags forwarded, when the recipe declares a
// server: block. The loop runs on the Bowrain server by default (org keys,
// shared content memory/terminology, always-on); --local runs it on this
// machine and then pushes the results so the server never goes stale. The
// local paths delegate to the same ExecuteUp as the built-in, so a
// disconnected recipe behaves byte-identically either way.
var upCmd = &cobra.Command{
	Use:    "server-up",
	Hidden: true,
	Short:  "Plumbing for kapi up's server venue: push, run the loop on the server, stream progress, pull results",
	Args:   cobra.NoArgs,
	Long: `Bring the project up to date against its ship gates: run the project's default
flow over all content across every target language, looping until every gated
scope ships or waits for review.

In a server-connected project (a kapi.yaml with a server: block) the loop runs on
the Bowrain server by default, on the org's keys, against the org's Memory and
terminology, and this command pushes local changes, streams the server run's
live progress, and pulls the produced targets when the run finishes. Translations
waiting for review land in the team's review queue on the server.

The push phase sends the same payload as kapi push: content blocks, governed
terminology edits, and the voice profile kapi.yaml binds (upserted into the
workspace's voice profiles by name; kapi.yaml states whether one is bound).

  --local   run the loop on this machine instead, then push the results so the
            server stays up to date.

  --redraft keep or redraft the project's AI translations made with an older
            prompt before the run starts. It applies to the whole project
            and needs the manage-project permission. Without it the
            project's "When the AI prompt changes" setting applies.

Without a server: block the command is the local loop, identical to kapi up in
the open-source binary.

--plan is always computed locally against the working tree (no server call): it
reports the pending work, content-memory leverage, and a token estimate per locale.`,
	Example: `  kapi up            # connected project: run the loop on the server, stream progress, pull results
  kapi up --local    # run the loop on this machine, then push the results to the server
  kapi up --plan     # dry run: pending work and a token estimate (computed locally)`,
	RunE: runUp,
}

func runUp(cmd *cobra.Command, _ []string) error {
	cmd.SetContext(RepeatRequests(cmd.Context(), cmd.ErrOrStderr()))
	projectPath, err := cli.RequireProjectPath(cmd)
	if err != nil {
		return err
	}
	if !flagBool(cmd, "plan") {
		if err := refuseRedactedUp(projectPath); err != nil {
			return err
		}
		if _, err := AdoptServerIdentity(cmd.Context(), cmd.OutOrStdout(), projectPath); err != nil {
			return err
		}
	}
	proj, err := project.Load(projectPath)
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	server := proj.Recipe.Server
	connected := server != nil && server.URL != ""

	// --plan is a local dry run in every venue: the server runs the same loop,
	// so the local plan against the working tree is the honest preview.
	// The local venue (no server, or --local) is byte-identical to built-in up.
	if !connected || upLocal || flagBool(cmd, "plan") {
		if connected {
			applyProjectRedraftPolicy(cmd, proj)
		}
		// The loop drafts and checks with the context this machine holds, so
		// a local run of a connected project reads the server's first. A run
		// on this machine goes on without it.
		if connected && !flagBool(cmd, "plan") {
			report, _ := readProjectContext(cmd.Context(), proj)
			if !app.Quiet {
				connector.WriteContext(cmd.ErrOrStderr(), report)
			}
		}
		if err := app.ExecuteUp(cmd, projectPath); err != nil {
			return err
		}
		// With a server AND --local, push the freshly-produced targets so the
		// server is never left stale behind a local converge.
		if connected && upLocal && !flagBool(cmd, "plan") {
			if err := pushAfterLocalConverge(cmd, proj); err != nil {
				return err
			}
		}
		return nil
	}

	// The server runs the loop with the provider and settings its workspace
	// is configured with, so a flag outside ServerRunFlags has nothing to act
	// on there.
	if err := cli.UndeclaredServerFlagError(cli.UndeclaredFlags(cmd, ServerRunFlags)); err != nil {
		return err
	}
	if _, err := serverRedraft(cmd); err != nil {
		return err
	}
	return runServerUp(cmd, proj)
}

// refuseRedactedUp refuses a run that would push: in a connected project every
// run does, --local after its own loop. Without a server the loop stays on
// this machine and nothing is refused.
func refuseRedactedUp(projectPath string) error {
	proj, err := project.Load(projectPath)
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	if server := proj.Recipe.Server; server == nil || server.URL == "" {
		return nil
	}
	return proj.Recipe.RefuseRedactedPush()
}

// ServerRunFlags are the flags a server run of server-up reads. The manifest
// declares the same list for server-up (a test holds the two equal), and
// kapi up forwards a server run only the flags the manifest declares,
// refusing the rest before it dispatches.
var ServerRunFlags = []string{"project", "json", "local", "timeout", "fail-on-incomplete-watch", "fail-on-unwritten", "redraft"}

// pushAfterLocalConverge uploads the results of a local converge to the server
// so the remote copy never lags behind a `kapi up --local`.
func pushAfterLocalConverge(cmd *cobra.Command, proj *project.Project) error {
	if !app.Quiet {
		fmt.Fprintln(cmd.ErrOrStderr(), "Pushing produced results to the server...")
	}
	terms, proposal, exchange, err := planPush(cmd.Context(), proj, false)
	if err != nil {
		return fmt.Errorf("push after local run: %w", err)
	}
	pr, conn, err := transfer.Push(cmd.Context(), app, proj, transfer.PushOptions{Terms: terms, Waiting: sayWaiting(cmd.ErrOrStderr())})
	if err != nil {
		return pushFailed(cmd, nil, fmt.Errorf("push after local run: %w", err), flagBool(cmd, "json"))
	}
	defer conn.Close()
	advanceConceptBaseline(proj, conn, terms, pr)
	recordProposal(conn, proposal, terms, pr)
	countSent(exchange, pr)
	if flagBool(cmd, "json") {
		if err := emitContext(cmd, nil, exchange); err != nil {
			return err
		}
	} else if !app.Quiet {
		connector.WriteContext(cmd.ErrOrStderr(), exchange)
	}
	// The declared context (collections, coordinates, voice) and the
	// terminology travelled with the push itself, in one transaction.
	bres := pr.Brand
	cres := conceptResult(proj, pr.Terms, false, pr.PartsPending)
	if err := reportConceptPush(cmd, nil, cres, flagBool(cmd, "json")); err != nil {
		return err
	}
	if !app.Quiet {
		if pr.UpToDate {
			fmt.Fprintln(cmd.ErrOrStderr(), "Server already up to date.")
		} else {
			fmt.Fprintf(cmd.ErrOrStderr(), "Pushed %d block(s) to the server.\n", pr.BlocksPushed)
		}
	}
	if err := reportPushTranslations(cmd, nil, pr, flagBool(cmd, "json")); err != nil {
		return err
	}
	if err := reportPushMerges(cmd, nil, pr, flagBool(cmd, "json")); err != nil {
		return err
	}
	if err := reportPushIngest(cmd, nil, pr, flagBool(cmd, "json")); err != nil {
		return err
	}
	if err := reportVoicePush(cmd, nil, bres, flagBool(cmd, "json")); err != nil {
		return err
	}
	if err := reportPushItems(cmd, nil, pr, flagBool(cmd, "json")); err != nil {
		return err
	}
	if err := reportPushGovernance(cmd, nil, pr, flagBool(cmd, "json")); err != nil {
		return err
	}
	return reportRecipeGovernance(cmd, nil, pr, flagBool(cmd, "json"))
}

// reportConceptPush says what the terminology fold inside `kapi up`'s push
// phase amounted to.
//
// A governed terminology edit (a term banned, a concept retired) becomes a
// submitted change-set waiting on a reviewer, and the run reports it beside
// its block counts and convergence summary.
//
// Under --json the same proposal travels as one discriminated NDJSON record
// alongside brand_profile's, carrying the review link as a field. That record is
// the whole of what a non-terminal consumer can see. A CI job summary is built
// from the run's structured output, so the proposal travels there for the
// person who has to review it.
func reportConceptPush(cmd *cobra.Command, stream *output.NDJSONStream, res *PushConceptsResult, jsonOut bool) error {
	if res == nil {
		return nil
	}
	if jsonOut {
		if res.ConceptsProposed == 0 && len(res.Waiting) == 0 {
			return nil
		}
		if stream == nil {
			stream = output.NewNDJSONStream(cmd.OutOrStdout())
		}
		return stream.Encode(struct {
			Type      string   `json:"type"`
			Proposed  int      `json:"concepts_proposed"`
			Waiting   []string `json:"waiting,omitempty"`
			ID        string   `json:"changeset_id,omitempty"`
			ReviewURL string   `json:"changeset_url,omitempty"`
		}{Type: "changeset", Proposed: res.ConceptsProposed, Waiting: res.Waiting, ID: res.ChangesetID, ReviewURL: res.ChangesetURL})
	}
	if app != nil && app.Quiet {
		return nil
	}
	w := cmd.ErrOrStderr()
	if res.ConceptsApplied > 0 || res.RelationsApplied > 0 {
		fmt.Fprintf(w, "Applied %d concept edit(s) and %d relation edit(s) directly.\n",
			res.ConceptsApplied, res.RelationsApplied)
	}
	if res.Suggested > 0 {
		fmt.Fprintf(w, "Saved %d concept or relation edit(s) as suggestions. A reviewer decides them.\n", res.Suggested)
	}
	in := "in a change-set"
	if res.ChangesetID != "" {
		in = "in change-set " + res.ChangesetID
	}
	if res.ConceptsProposed > 0 {
		fmt.Fprintf(w, "Proposed %d governed terminology edit(s) %s. They take effect when reviewed.\n",
			res.ConceptsProposed, in)
	}
	if len(res.Waiting) > 0 {
		if len(res.Waiting) == 1 {
			fmt.Fprintf(w, "1 term waits for review %s: %s. It takes effect when it merges.\n", in, res.Waiting[0])
		} else {
			fmt.Fprintf(w, "%d terms wait for review %s: %s. They take effect when it merges.\n",
				len(res.Waiting), in, strings.Join(res.Waiting, ", "))
		}
	}
	if (res.ConceptsProposed > 0 || len(res.Waiting) > 0) && res.ChangesetURL != "" {
		fmt.Fprintf(w, "Review it at %s\n", res.ChangesetURL)
	}
	return nil
}

// runServerUp is the server-venue up: push local changes, start (or join) a
// server convergence run, stream its event feed through the same renderer the
// local venue uses, then pull the produced targets. The event protocol is
// identical to a local run, so a remote run is indistinguishable in the
// terminal (and as NDJSON under --json).
func runServerUp(cmd *cobra.Command, proj *project.Project) (retErr error) {
	ctx := cmd.Context()
	jsonOut := flagBool(cmd, "json")
	stderr := cmd.ErrOrStderr()

	// One stream for the whole NDJSON document (the brand-push record, every
	// re-emitted server event, and the closing result), so a write that fails
	// part-way is reported once at the end rather than leaving the consumer with a
	// truncated stream that looks complete. nil in text mode.
	var jsonStream *output.NDJSONStream
	if jsonOut {
		jsonStream = output.NewNDJSONStream(cmd.OutOrStdout())
	}

	// Recipe pre-push automations run before the push, as they do for
	// `kapi push`: a project that drives CI through up keeps its guardrails.
	if err := runLocalAutomations(cmd, proj, "pre-push"); err != nil {
		return fmt.Errorf("pre-push automation: %w", err)
	}

	// Phase 1: transport. Push local changes (pure, no implicit translate).
	if !app.Quiet && !jsonOut {
		fmt.Fprintln(stderr, "Pushing local changes...")
	}
	terms, proposal, exchange, err := planPush(ctx, proj, false)
	if err != nil {
		return err
	}
	pr, conn, err := transfer.Push(ctx, app, proj, transfer.PushOptions{Terms: terms, Waiting: sayWaiting(stderr)})
	if err != nil {
		return pushFailed(cmd, jsonStream, fmt.Errorf("push: %w", err), jsonOut)
	}
	defer conn.Close()
	advanceConceptBaseline(proj, conn, terms, pr)
	recordProposal(conn, proposal, terms, pr)
	countSent(exchange, pr)
	if !app.Quiet && !jsonOut {
		connector.WriteContext(stderr, exchange)
	}
	// The declared context (collections, coordinates, voice) and the
	// terminology travelled with the push itself, in one transaction.
	bres := pr.Brand
	cres := conceptResult(proj, pr.Terms, false, pr.PartsPending)
	if err := reportConceptPush(cmd, jsonStream, cres, jsonOut); err != nil {
		return err
	}
	client := conn.Client()
	if client == nil {
		return errors.New("bowrain: project is not connected to a server")
	}
	if !app.Quiet && !jsonOut {
		if pr.UpToDate {
			fmt.Fprintln(stderr, "Server already up to date.")
		} else {
			fmt.Fprintf(stderr, "Pushed %d block(s).\n", pr.BlocksPushed)
		}
	}
	if err := reportPushTranslations(cmd, jsonStream, pr, jsonOut); err != nil {
		return err
	}
	if err := reportPushMerges(cmd, jsonStream, pr, jsonOut); err != nil {
		return err
	}
	if err := reportPushIngest(cmd, jsonStream, pr, jsonOut); err != nil {
		return err
	}
	if err := reportVoicePush(cmd, jsonStream, bres, jsonOut); err != nil {
		return err
	}
	if err := reportPushItems(cmd, jsonStream, pr, jsonOut); err != nil {
		return err
	}
	if err := reportPushGovernance(cmd, jsonStream, pr, jsonOut); err != nil {
		return err
	}
	if err := reportRecipeGovernance(cmd, jsonStream, pr, jsonOut); err != nil {
		return err
	}

	// Phase 2: pre-flight. Show the estimate (source readiness FIRST, then the
	// credit/scope estimate) and gate a large run behind confirmation. --yes and
	// --json skip the prompt; a non-TTY without --yes proceeds (CI must not hang).
	proceed, err := confirmServerRun(cmd, client, jsonOut)
	if err != nil {
		return err
	}
	if !proceed {
		if !app.Quiet && !jsonOut {
			fmt.Fprintln(stderr, "Aborted, no run started.")
		}
		return nil
	}

	// Phase 2b: start (or join) the server convergence run. Scope defaults to
	// "all" (the CLI gates via the confirm above, not a subset); Confirmed records
	// that the estimate was shown and accepted.
	redraft, _ := serverRedraft(cmd)
	run, err := client.StartConvergenceRun(ctx, apiclient.StartConvergenceRunRequest{
		Trigger:   "cli",
		Confirmed: true,
		Redraft:   redraft,
	})
	if err != nil {
		return fmt.Errorf("start server run: %w", err)
	}
	if !app.Quiet && !jsonOut {
		fmt.Fprintf(stderr, "Server run %s started.\n", runName(run.ID))
	}
	reportRunOlderPrompt(cmd, jsonStream, redraft, run.OlderPrompt)
	// The id travels as data too. A consumer that loses the stream still holds
	// the handle `kapi status` takes, and it holds it from the start rather than
	// only in the closing record.
	emitRunStarted(jsonStream, run, client.Stream())

	// Phase 3: subscribe to the run's event stream and re-emit it locally.
	acc := newRunAccumulator()
	watch, streamErr := watchServerRun(cmd, jsonStream, client, run, acc, upTimeout)
	if streamErr != nil {
		return streamErr
	}
	// The stream may need another view to converge: a push that landed while
	// this one worked marks work the next view takes. Follow it.
	for i := 0; watch.Complete && i < maxFollowedViews; i++ {
		next := nextView(ctx, client, run.ID)
		if next == nil {
			break
		}
		if !app.Quiet && !jsonOut {
			fmt.Fprintln(stderr, followingLine(next.ID, run.ID))
		}
		emitRunStarted(jsonStream, next, client.Stream())
		run = next
		if watch, streamErr = watchServerRun(cmd, jsonStream, client, run, acc, upTimeout); streamErr != nil {
			return streamErr
		}
	}

	// Phases 4 and 5: pull the produced targets back down, and close with the
	// result.
	if jsonOut && skipsPull(cmd, watch) {
		if err := emitContext(cmd, jsonStream, exchange); err != nil {
			return err
		}
	}
	return concludeServerRun(cmd, jsonStream, client, run, acc, watch, func() ([]connector.UnwrittenEdition, error) {
		return pullServerResults(cmd, jsonStream, proj, conn, exchange)
	})
}

// pullServerResults is the transport back. It reads the project's context and
// pulls the translations the server holds into the project's files, then the
// terminology. It runs the recipe's post-pull automations, and sends the
// context recorded here since the run began. exchange is what the run's opening push
// did with the context, and the report of both ends closes the context part
// of the run's output.
//
// It returns the translations the project could not take into their files.
// Those do not fail the pull: every other one is written, and the result
// names the ones that were not. Neither does context that could not be sent.
func pullServerResults(cmd *cobra.Command, stream *output.NDJSONStream, proj *project.Project, conn *bconn.Connector, exchange *connector.ContextExchange) ([]connector.UnwrittenEdition, error) {
	ctx := cmd.Context()
	jsonOut := flagBool(cmd, "json")
	if !app.Quiet && !jsonOut {
		fmt.Fprintln(cmd.ErrOrStderr(), "Pulling results...")
	}
	pull, err := PullProject(ctx, proj, conn, connector.PullOptions{})
	if err != nil {
		return nil, fmt.Errorf("pull: %w", err)
	}
	if pull.ConceptsError != nil {
		return nil, pull.ConceptsError
	}

	// Recipe post-pull automations run after the pull (sync parity: e.g.
	// reformat/regenerate the pulled locale files).
	if err := runLocalAutomations(cmd, proj, "post-pull"); err != nil {
		return nil, fmt.Errorf("post-pull automation: %w", err)
	}
	sendProjectContext(ctx, proj, pull.Context)
	if !app.Quiet {
		connector.WriteFilled(cmd.ErrOrStderr(), pull.Filled, false)
	}
	if jsonOut {
		return pull.Unwritten, emitContext(cmd, stream, joinExchanges(exchange, pull.Context))
	}
	if !app.Quiet {
		connector.WriteContext(cmd.ErrOrStderr(), pull.Context)
	}
	return pull.Unwritten, nil
}

// concludeServerRun pulls what the run produced, through pull, and closes
// with the result: the run's own state, read again so the record says what
// the server holds rather than the last frame this client saw.
//
// A watch that ended before the run did is pulled all the same: what has
// landed is finished work. Under --fail-on-incomplete-watch it is not
// (skipsPull): the caller asked for all of the run or nothing, so nothing is
// written and the command fails.
func concludeServerRun(cmd *cobra.Command, stream *output.NDJSONStream, client *apiclient.Client, run *apiclient.ConvergenceRun, acc *runAccumulator, watch watchOutcome, pull func() ([]connector.UnwrittenEdition, error)) error {
	var unwritten []connector.UnwrittenEdition
	if !skipsPull(cmd, watch) {
		var err error
		if unwritten, err = pull(); err != nil {
			return err
		}
	}
	final := runStateNow(cmd.Context(), client, run, &watch)
	out := acc.output(final)
	out.Stream = streamStateNow(cmd.Context(), client)
	if err := writeServerUpResult(cmd, stream, out, final, watch, unwritten); err != nil {
		return err
	}
	// A run that ended failed/canceled is not ordinary parked work: surface it
	// as a non-zero exit so CI on `kapi up` does not read a broken run as
	// success. The summary above still prints for context.
	if err := acc.terminalError(final); err != nil {
		return err
	}
	// Translations that could not be written are reported in the record, and
	// fail the command only for a caller that asked for that.
	if err := connector.UnwrittenError(unwritten, flagBool(cmd, "fail-on-unwritten")); err != nil {
		return err
	}
	// A watch that ended early is reported in the record. It fails the command
	// only for a caller that asked for that, and then nothing was pulled.
	return incompleteWatchError(watch, flagBool(cmd, "fail-on-incomplete-watch"))
}

// skipsPull reports that this run's results are not pulled: the watch ended
// before the run did, and the caller set --fail-on-incomplete-watch.
func skipsPull(cmd *cobra.Command, watch watchOutcome) bool {
	return !watch.Complete && flagBool(cmd, "fail-on-incomplete-watch")
}

// watchServerRun follows the run's event stream and re-emits it: as NDJSON on
// stream under --json, and through the live renderer on standard error
// otherwise. It returns when the run ends, when timeout passes, or when the
// stream is lost.
//
// Whether this client watched the run is a different question from whether
// the run happened, and the exit code answers the second. The caller's own
// --timeout has always meant "pull what landed", and a gateway closing an
// idle connection says as little about the run as that does, so both end the
// watch and nothing else. A person pressing Ctrl-C is the exception: they
// asked this command to stop.
//
// A watch that ended early is said when it ends, before the pull: as a
// watch_ended record under --json, and on standard error in both modes, where
// a person reading a log looks.
func watchServerRun(cmd *cobra.Command, stream *output.NDJSONStream, client *apiclient.Client, run *apiclient.ConvergenceRun, acc *runAccumulator, timeout time.Duration) (watchOutcome, error) {
	jsonOut := flagBool(cmd, "json")
	quiet := app != nil && app.Quiet
	stderr := cmd.ErrOrStderr()

	var sink func(convergence.Event)
	if jsonOut {
		sink = func(ev convergence.Event) { stream.Emit(ev) }
	} else if !quiet {
		sink = cli.NewConvergeEventRenderer(stderr, isatty.IsTerminal(os.Stderr.Fd()))
	}
	onEvent := func(ev convergence.Event) {
		acc.observe(ev)
		if sink != nil {
			sink(ev)
		}
	}

	streamCtx := cmd.Context()
	if timeout > 0 {
		var cancel context.CancelFunc
		streamCtx, cancel = context.WithTimeout(streamCtx, timeout)
		defer cancel()
	}
	watch, err := watchResult(client.StreamConvergenceRunEvents(streamCtx, run.ID, onEvent))
	if err != nil {
		return watchOutcome{}, err
	}
	if watch.Complete {
		return watch, nil
	}
	watch.Stage = acc.stage
	if jsonOut {
		emitWatchEnded(stream, run, watch, skipsPull(cmd, watch))
	}
	if !quiet {
		fmt.Fprintln(stderr, watchEndedLine(watch, run.ID, skipsPull(cmd, watch)))
	}
	return watch, nil
}

// reportVoicePush surfaces the voice profile result of up's push phase the way
// `kapi push` reports it: the same footer line (via output.PushOutput) next to
// the push messages on stderr, or (under --json) one discriminated NDJSON
// line on stdout carrying the same field names as push's JSON output. Silent
// when no profile travelled (nil result) or, for text, under --quiet.
//
// stream is the caller's NDJSON document, so this record shares the run's
// sticky-error accounting; a nil stream gets one of its own (the local-venue
// push, which happens after the local run has closed its stream).
func reportVoicePush(cmd *cobra.Command, stream *output.NDJSONStream, res *transfer.PushVoiceResult, jsonOut bool) error {
	if res == nil {
		return nil
	}
	if jsonOut {
		if stream == nil {
			stream = output.NewNDJSONStream(cmd.OutOrStdout())
		}
		// Unlike host's PrintUpResult this record's error is returned, not
		// dropped. Encode returns nil when the consumer merely went away.
		return stream.Encode(struct {
			Type    string `json:"type"`
			Profile string `json:"voice_profile"`
			Action  string `json:"voice_profile_action"`
			Version int    `json:"voice_profile_version,omitempty"`
			Reason  string `json:"voice_profile_reason,omitempty"`
		}{Type: "voice_profile", Profile: res.Name, Action: res.Action, Version: res.Version, Reason: res.Reason})
	}
	if app != nil && app.Quiet {
		return nil
	}
	out := output.PushOutput{
		VoiceProfile: res.Name,
		VoiceAction:  res.Action,
		VoiceVersion: res.Version,
		VoiceReason:  res.Reason,
	}
	out.FormatVoice(cmd.ErrOrStderr())
	return nil
}

// reportPushGovernance surfaces what the venue's review gate did not accept in
// up's push phase, the way `kapi push` reports it: the same lines (via
// output.PushOutput) on stderr, or, under --json, one discriminated NDJSON line
// on stdout with the field names of push's JSON output. Silent when the venue
// accepted every claim the push carried. --quiet keeps the lines, as it does for
// `kapi push`: a refused verdict is a result of the push, not its progress.
//
// stream is the caller's NDJSON document, as for reportVoicePush.
func reportPushGovernance(cmd *cobra.Command, stream *output.NDJSONStream, pr *transfer.PushResult, jsonOut bool) error {
	if pr == nil || ((pr.Governance == nil || pr.Governance.Empty()) && pr.VerdictsRetired == 0) {
		return nil
	}
	out := output.PushOutput{VerdictsRetired: pr.VerdictsRetired}
	if pr.Governance != nil {
		out.VerdictsRefused = pr.Governance.Refusals
		out.SourceApprovalsProposed = pr.Governance.Proposed
		out.RejectionsRepeated = pr.Governance.Repeated
	}
	if jsonOut {
		if stream == nil {
			stream = output.NewNDJSONStream(cmd.OutOrStdout())
		}
		return stream.Encode(struct {
			Type     string                     `json:"type"`
			Refused  []venue.DecisionRefusal    `json:"verdicts_refused,omitempty"`
			Retired  int                        `json:"verdicts_retired,omitempty"`
			Proposed []venue.ProposedApprovals  `json:"source_approvals_proposed,omitempty"`
			Repeated []venue.RepeatedRejections `json:"rejections_repeated,omitempty"`
		}{Type: "governance", Refused: out.VerdictsRefused, Retired: out.VerdictsRetired, Proposed: out.SourceApprovalsProposed,
			Repeated: out.RejectionsRepeated})
	}
	out.FormatGovernance(cmd.ErrOrStderr())
	return nil
}

// reportRecipeGovernance says what the push did with the recipe's governance and
// project settings (output.FormatRecipeGovernance). Silent when they agree
// with the server. Under --json it is one NDJSON record of type
// "recipe_governance".
func reportRecipeGovernance(cmd *cobra.Command, stream *output.NDJSONStream, pr *transfer.PushResult, jsonOut bool) error {
	g := recipeGovernanceOutput(pr)
	if g == nil || (g.State != "written" && g.State != "behind") {
		return nil
	}
	if jsonOut {
		if stream == nil {
			stream = output.NewNDJSONStream(cmd.OutOrStdout())
		}
		return stream.Encode(struct {
			Type string `json:"type"`
			*output.RecipeGovernance
		}{Type: "recipe_governance", RecipeGovernance: g})
	}
	output.PushOutput{RecipeGovernance: g}.FormatRecipeGovernance(cmd.ErrOrStderr())
	return nil
}

// reportPushTranslations writes what the push did with the translations the
// project's files have and the server had none of, and with those that somebody
// corrected in the files (output.WriteTranslations).
// Silent when there were none. Under --json it is one NDJSON record of type
// "translations".
func reportPushTranslations(cmd *cobra.Command, stream *output.NDJSONStream, pr *transfer.PushResult, jsonOut bool) error {
	if pr.Translations.Empty() {
		return nil
	}
	if jsonOut {
		if stream == nil {
			stream = output.NewNDJSONStream(cmd.OutOrStdout())
		}
		return stream.Encode(struct {
			Type string `json:"type"`
			*connector.PushedTranslations
		}{Type: "translations", PushedTranslations: pr.Translations})
	}
	if app == nil || !app.Quiet {
		output.WriteTranslations(cmd.ErrOrStderr(), pr.Translations, pr.DryRun)
	}
	return nil
}

// reportPushMerges writes what the push left of the originals that somebody
// changed on the server (output.WriteMerges). Silent when there were none.
// Under --json it is one NDJSON record of type "merges". --quiet keeps the
// lines, as it does for `kapi push`: a text that the server did not take is a
// result of the push, not its progress.
func reportPushMerges(cmd *cobra.Command, stream *output.NDJSONStream, pr *transfer.PushResult, jsonOut bool) error {
	if pr.Merges.Empty() {
		return nil
	}
	if jsonOut {
		if stream == nil {
			stream = output.NewNDJSONStream(cmd.OutOrStdout())
		}
		return stream.Encode(struct {
			Type string `json:"type"`
			*venue.PushMerges
		}{Type: "merges", PushMerges: pr.Merges})
	}
	output.WriteMerges(cmd.ErrOrStderr(), pr.Merges)
	return nil
}

// reportPushItems says what became of the files the server holds and the
// checkout does not have (output.FormatItems). Silent when there are none.
// Under --json it is one NDJSON record of type "items".
func reportPushItems(cmd *cobra.Command, stream *output.NDJSONStream, pr *transfer.PushResult, jsonOut bool) error {
	items := pushItems(pr)
	if items.ItemsRetired == 0 && items.ItemsReturned == 0 && items.ItemsKept == 0 && items.OutsideRecipe == nil {
		return nil
	}
	if jsonOut {
		if stream == nil {
			stream = output.NewNDJSONStream(cmd.OutOrStdout())
		}
		return stream.Encode(struct {
			Type string `json:"type"`
			output.PushItems
		}{Type: "items", PushItems: items})
	}
	if app != nil && app.Quiet {
		return nil
	}
	output.PushOutput{PushItems: items, DryRun: pr.DryRun, Ingest: pr.Ingest}.FormatItems(cmd.ErrOrStderr())
	return nil
}

// reportPushIngest says what the server did with the push of a run. In text it
// speaks only of a push not known to have landed. Under --json it is one
// NDJSON record of type "push" for every push that sent something.
func reportPushIngest(cmd *cobra.Command, stream *output.NDJSONStream, pr *transfer.PushResult, jsonOut bool) error {
	id := sentPushID(pr)
	if id == "" {
		return nil
	}
	if jsonOut {
		return emitPush(cmd, stream, id, pr.Ingest, "")
	}
	if line := output.IngestLine(pr.Ingest, id); line != "" && !app.Quiet {
		fmt.Fprintln(cmd.ErrOrStderr(), line)
	}
	return nil
}

// emitPush writes the record of a run's push to stream, or to a stream of its
// own when stream is nil.
func emitPush(cmd *cobra.Command, stream *output.NDJSONStream, id, ingest, reason string) error {
	if stream == nil {
		stream = output.NewNDJSONStream(cmd.OutOrStdout())
	}
	return stream.Encode(struct {
		Type   string `json:"type"`
		PushID string `json:"push_id"`
		Ingest string `json:"ingest"`
		Reason string `json:"reason,omitempty"`
	}{Type: "push", PushID: id, Ingest: ingest, Reason: reason})
}

// pushFailed returns err, the failure of a run's push. Under --json a push
// the server took and did not apply is on record in the stream too.
func pushFailed(cmd *cobra.Command, stream *output.NDJSONStream, err error, jsonOut bool) error {
	if report := failedPush("", err); report != nil && jsonOut {
		return errors.Join(err, emitPush(cmd, stream, report.PushID, report.Ingest, report.Reason))
	}
	return err
}

// recipeGovernanceOutput is the push's governance stage as the output
// reports it, nil when nothing travels for it.
func recipeGovernanceOutput(pr *transfer.PushResult) *output.RecipeGovernance {
	if pr == nil || pr.RecipeGovernance.State == host.GovernanceNone {
		return nil
	}
	g := pr.RecipeGovernance
	out := &output.RecipeGovernance{State: string(g.State), Write: g.Op, Base: g.Base, Head: g.Head, MissingCommit: g.HeadCommit, DryRun: pr.DryRun}
	for _, c := range g.Replaced {
		out.Replaced = append(out.Replaced, c.OnVenue())
	}
	return out
}

func init() {
	// The run flags need the live *cli.App (AddUpRunFlags is a method), which
	// isn't captured until the app initializer fires, after init(). So wire the
	// app-independent flags now and add the run flags in the command factory,
	// which receives the App.
	cli.AddProjectFlag(upCmd)
	cli.AddUpFlags(upCmd)
	upCmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cli.UpFlagError(err) })
	upCmd.Flags().BoolVar(&upLocal, "local", false, "run the loop on this machine instead of the server, then push the results")
	upCmd.Flags().Bool("fail-on-incomplete-watch", false, "when the run's event stream ends before the run does, pull nothing and fail, instead of reporting it and pulling what is ready")
	upCmd.Flags().Bool("fail-on-unwritten", false, "exit 1 when the pull could not write a translation, instead of reporting it and writing the rest")
	upCmd.Flags().DurationVar(&upTimeout, "timeout", 15*time.Minute, "maximum time to wait for a server run to finish before pulling available results")
	cli.RegisterCommandFactory(func(parent *cobra.Command, a *cli.App) {
		// Match the built-in `kapi up` flag surface exactly (NewUpCmd adds the
		// same run flags): kapi dispatches raw argv to this cobra tree, so a
		// flag only one of the two registered would break, or be accepted, the
		// moment the plugin is installed.
		if a != nil {
			a.AddUpRunFlags(upCmd)
		}
		parent.AddCommand(upCmd)
	})
}

// flagBool reads a bool flag, defaulting to false when the flag is absent.
func flagBool(cmd *cobra.Command, name string) bool {
	v, _ := cmd.Flags().GetBool(name)
	return v
}

// confirmAITokenThreshold is the AI-work size above which `kapi up` asks for
// confirmation even when the balance covers it, so a large paid run is never
// started blind. Below it, a covered run proceeds without a prompt.
const confirmAITokenThreshold = 50_000

// confirmServerRun fetches the provider-free pre-flight estimate and shows it
// before a server run: source readiness FIRST ("N blocks held on source: settle
// your source first"), then the credit/scope estimate. It returns whether the
// run should proceed. A run is gated behind an interactive y/N confirmation when
// the AI work exceeds the workspace balance OR a size threshold; --yes, --quiet,
// and --json skip the prompt (assume yes), and a non-interactive terminal
// without --yes proceeds rather than hanging CI. A best-effort estimate error
// never blocks the run (the run itself is the source of truth).
func confirmServerRun(cmd *cobra.Command, client *apiclient.Client, jsonOut bool) (bool, error) {
	stderr := cmd.ErrOrStderr()
	est, err := client.EstimateConvergence(cmd.Context())
	if err != nil {
		// Estimate is advisory: an older server or a transient error must not stop
		// the run. Proceed silently (the run still gates source-first server-side).
		return true, nil
	}

	if !jsonOut && !app.Quiet {
		printEstimate(stderr, est)
	}

	if !runNeedsConfirm(est) || app.AssumeYes || jsonOut {
		return true, nil
	}
	// Non-interactive without --yes: proceed rather than hang (CI safety), but say
	// so, so the surprise-spend guard is at least visible in logs.
	if !isatty.IsTerminal(os.Stdin.Fd()) {
		fmt.Fprintln(stderr, "Proceeding without confirmation (non-interactive; pass --yes to silence this, or run interactively to confirm).")
		return true, nil
	}
	fmt.Fprintf(stderr, "\nStart this run? [y/N] ")
	reader := bufio.NewReader(cmd.InOrStdin())
	line, _ := reader.ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes", nil
}

// runNeedsConfirm reports whether the estimate warrants an explicit y/N
// confirmation: the run does paid AI work (ViaAI > 0) AND either the workspace
// balance does not cover it OR the AI work is large (over the token threshold).
// A run with no AI work (all recycled, or all source held) never prompts. Pure
// so the gating decision is unit-tested without a live server.
func runNeedsConfirm(est *apiclient.ConvergenceEstimate) bool {
	if est == nil || est.Totals.ViaAI == 0 {
		return false
	}
	exceedsBalance := est.Credits != nil && !est.Credits.CoversAllAI
	large := est.Totals.TokenEstimate >= confirmAITokenThreshold
	return exceedsBalance || large
}

// printEstimate renders the pre-flight estimate to w: source readiness first,
// then the per-locale/credit estimate for the ready source.
func printEstimate(w io.Writer, est *apiclient.ConvergenceEstimate) {
	src := est.Source
	fmt.Fprintln(w, "\nPre-flight estimate:")
	// Source readiness FIRST (epic 019): held source is the honest, cheap message.
	if src.Held > 0 {
		fmt.Fprintf(w, "  Source: %d of %d blocks ready; %d waiting on source. Settle your source first (terminology, brand, source checks), or set defaults.translate_after: none to translate anyway.\n",
			src.Ready, src.Total, src.Held)
	} else if src.Total > 0 {
		fmt.Fprintf(w, "  Source: all %d blocks ready.\n", src.Total)
	}

	printEstimatedWork(w, est)
	if n := est.Totals.NeedsPerson; n == 1 {
		fmt.Fprintln(w, "  Left for a person: 1 block that AI could not draft. Translate it yourself, or change the original.")
	} else if n > 1 {
		fmt.Fprintf(w, "  Left for a person: %s blocks that AI could not draft. Translate them yourself, or change the originals.\n", grouped(n))
	}
}

// printEstimatedWork renders what the run translates and what that costs.
func printEstimatedWork(w io.Writer, est *apiclient.ConvergenceEstimate) {
	if est.Totals.Pending == 0 {
		fmt.Fprintln(w, "  Translate: nothing pending over the ready source.")
		return
	}
	fmt.Fprintf(w, "  Translate (ready source): %s pending · content memory %s (free) · AI %s · ~%s tokens.\n",
		grouped(est.Totals.Pending), grouped(est.Totals.ViaMemory), grouped(est.Totals.ViaAI), rounded(est.Totals.TokenEstimate))
	if est.Totals.ViaAI == 0 {
		return
	}
	if est.OwnAI {
		fmt.Fprintln(w, "  Credits: none needed. The workspace uses its own AI.")
		return
	}
	c := est.Credits
	if c == nil {
		return
	}
	if c.Unlimited {
		fmt.Fprintf(w, "  Credits: ~%s credits for the AI work. This workspace has no credit limit.\n", rounded(c.EstimatedCredits))
		return
	}
	fmt.Fprintf(w, "  Credits: ~%s credits for the AI work (~$%.2f at the price of a credit pack)",
		rounded(c.EstimatedCredits), c.EstimatedUSD)
	remedy := "add an AI key of your own in the workspace settings"
	if c.Purchasable {
		remedy = "buy credits, or " + remedy
	}
	switch {
	case c.CoversAllAI:
		fmt.Fprintf(w, "; balance %s, covering all AI work.\n", grouped(c.Balance))
	case c.Balance <= 0:
		fmt.Fprintf(w, ". The credits of this workspace are used up, and ~%s are missing. To translate, %s.\n",
			rounded(c.EstimatedCredits-c.Balance), remedy)
	default:
		fmt.Fprintf(w, "; balance %s, covering ~%s of %s AI translations. To translate the rest, %s.\n",
			grouped(c.Balance), grouped(c.CoversAIUnits), grouped(est.Totals.ViaAI), remedy)
	}
}

// rounded formats an estimate of tokens or credits with two significant digits.
func rounded[N int | int64](n N) string {
	return grouped(tool.RoundEstimate(n))
}

// grouped formats a count with a comma between each three digits.
func grouped[N int | int64](n N) string {
	s := strconv.FormatInt(int64(n), 10)
	digits := len(strings.TrimPrefix(s, "-"))
	for i := len(s) - 3; digits > 3; i, digits = i-3, digits-3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
