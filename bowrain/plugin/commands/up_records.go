package commands

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// The run's id travels as data, not only as a sentence on stderr. A consumer
// that loses the stream still holds the handle `kapi status` takes, and both
// surfaces spell a run the same way: id, state, passes.

// emitRunStarted names the run on the NDJSON document as soon as the server has
// one, so a consumer holds the handle before anything can interrupt the watch.
// The stream is the one this client is working on, which the client answers for.
func emitRunStarted(stream *output.NDJSONStream, run *apiclient.ConvergenceRun, streamName string) {
	if stream == nil || run == nil {
		return
	}
	stream.Emit(struct {
		Type   string `json:"type"`
		ID     string `json:"id"`
		Stream string `json:"stream,omitempty"`
	}{Type: "run_started", ID: run.ID, Stream: streamName})
}

// emitWatchEnded records on the NDJSON document that this client stopped
// watching the run before the run ended, when that happens. The closing result
// says so too, and this record is there for a document the pull never lets
// reach a result.
func emitWatchEnded(stream *output.NDJSONStream, run *apiclient.ConvergenceRun, watch watchOutcome, pullSkipped bool) {
	if stream == nil || run == nil {
		return
	}
	stream.Emit(struct {
		Type   string `json:"type"`
		ID     string `json:"id"`
		Reason string `json:"reason"`
		Stage  string `json:"stage,omitempty"`
		Detail string `json:"detail,omitempty"`
		// PullSkipped says the run's results are not pulled, which is so
		// under --fail-on-incomplete-watch.
		PullSkipped bool `json:"pull_skipped,omitempty"`
	}{Type: "watch_ended", ID: run.ID, Reason: watch.Reason, Stage: watch.Stage, Detail: watch.Detail, PullSkipped: pullSkipped})
}

// emitContext writes the run's context exchange as one NDJSON record of type
// "context". A context that could not be sent is in its send_error, because a
// sent count of 0 also means there was nothing to send. host.RunUpDispatch
// reads the record back onto the run's result.
func emitContext(cmd *cobra.Command, stream *output.NDJSONStream, exchange *connector.ContextExchange) error {
	if exchange == nil {
		return nil
	}
	if stream == nil {
		stream = output.NewNDJSONStream(cmd.OutOrStdout())
	}
	return stream.Encode(struct {
		Type string `json:"type"`
		*connector.ContextExchange
	}{Type: "context", ContextExchange: exchange})
}

// writeServerUpResult closes the document the way cli.PrintUpResultStream does,
// with the run and the watch beside the result.
//
// The body is the cli.ConvergeOutput a local run produces, because that type
// is shared with the local venue and every field a CI consumer reads lives in
// it. What a server run knows on top is in the same type: who the run was,
// whether this client saw all of it, and what the pull could not write. An
// embedded caller reads the result out of this record, so a field kept beside
// the type would never reach it.
func writeServerUpResult(cmd *cobra.Command, stream *output.NDJSONStream, out cli.ConvergeOutput, run *apiclient.ConvergenceRun, watch watchOutcome, unwritten []connector.UnwrittenEdition) error {
	// The server's reason a run stopped short, so the result says why rather
	// than reading every stop as work waiting for review.
	if run != nil && out.StallReason == "" {
		out.StallReason = run.StallReason
		// A parked run's error is the plain sentence of the stop that parked
		// it (a usage limit, an outage, drafting that is off), never a
		// provider's text, so the closing line and the CI log can name it.
		if run.State == convergence.RunParked && run.StallReason != "" {
			out.StallMessage = run.Error
		}
	}
	if !flagBool(cmd, "json") {
		if err := out.FormatText(cmd.OutOrStdout()); err != nil {
			return err
		}
		connector.WriteUnwritten(cmd.OutOrStdout(), unwritten)
		if line := out.Stream.Line(); line != "" {
			fmt.Fprintln(cmd.OutOrStdout(), "The server's "+line+".")
		}
		if line := watchClosingLine(watch, run, skipsPull(cmd, watch)); line != "" {
			fmt.Fprintln(cmd.OutOrStdout(), line)
		}
		return nil
	}
	if stream == nil {
		stream = output.NewNDJSONStream(cmd.OutOrStdout())
	}
	if run != nil {
		out.Run = &runRef{ID: run.ID, State: run.State, Passes: run.Passes, Stage: run.CurrentStage}
	}
	out.Watch = &watch
	out.Unwritten = unwritten
	out.PullSkipped = skipsPull(cmd, watch)
	// The record's own failure is carried by the stream; Report renders it with
	// the count of what got through, for every path.
	_ = stream.Encode(struct {
		Type string `json:"type"`
		cli.ConvergeOutput
	}{Type: "result", ConvergeOutput: out})
	return stream.Report("kapi up --json")
}

// incompleteWatchError fails the command for a watch that ended early, and only
// when the caller asked for that.
//
// It is off by default because an incomplete watch is not a bad outcome: the
// run goes on, the result record says what the server holds, and kapi-action
// treats any non-zero exit as a failed run and stops delivering what did land.
// A pipeline that would rather stop than proceed on a partial view opts in.
func incompleteWatchError(watch watchOutcome, failOnIncomplete bool) error {
	if watch.Complete || !failOnIncomplete {
		return nil
	}
	return fmt.Errorf("the run's event stream ended before the run did (%s), and --fail-on-incomplete-watch is set, so nothing was pulled; the run may still be going, and `kapi status` reports where it got to", watch.Reason)
}

// watchEndedLine tells a person what to do with a run this command stopped
// watching, and whether its results are pulled. A CI log is often the only
// thing a reader has.
func watchEndedLine(watch watchOutcome, runID string, pullSkipped bool) string {
	lead := "Lost the event stream for run"
	if watch.Reason == watchTimeout {
		lead = "Stopped waiting for run"
	}
	pulling := "pulling what has landed"
	if pullSkipped {
		pulling = "pulling nothing, because --fail-on-incomplete-watch is set"
	}
	return fmt.Sprintf("%s %s%s; %s. The run goes on, and `kapi status` reports where it got to.",
		lead, runName(runID), whileItWas(watch.Stage), pulling)
}

// The longest a run's id and an unknown stage's name are printed, in
// characters. Both are the server's text.
const (
	runIDLimit = 80
	stageLimit = 40
)

// runName is a run's id as a line of terminal output shows it.
func runName(id string) string { return termtext.Plain(id, runIDLimit) }

// watchClosingLine is the sentence beside the closing summary for a watch that
// ended early, and empty for one that saw the run end. The summary's figures
// are what had landed when the pull ran, so the sentence says whether the run
// has ended since, and that nothing was pulled when the pull was skipped.
func watchClosingLine(watch watchOutcome, run *apiclient.ConvergenceRun, pullSkipped bool) string {
	if watch.Complete || run == nil {
		return ""
	}
	ended := false
	switch run.State {
	case convergence.RunConverged, convergence.RunParked, convergence.RunFailed, convergence.RunCanceled:
		ended = true
	}
	if pullSkipped {
		const nothing = "Nothing was pulled, because --fail-on-incomplete-watch is set."
		if ended {
			return fmt.Sprintf("Run %s ended (%s) after this command stopped watching it. %s `kapi pull` brings what the run wrote.",
				runName(run.ID), run.State, nothing)
		}
		return fmt.Sprintf("Run %s was still going when this command stopped watching it%s. %s "+
			"`kapi status` reports where the run is, and a later `kapi up` or `kapi pull` brings what it writes.",
			runName(run.ID), whileItWas(watch.Stage), nothing)
	}
	if ended {
		return fmt.Sprintf("Run %s ended (%s) after this command stopped watching it. "+
			"The pull may have run before the run's last translations landed; `kapi pull` brings any that did.",
			runName(run.ID), run.State)
	}
	return fmt.Sprintf("Run %s was still going when this command stopped watching it%s. "+
		"The figures above are what had landed by then. `kapi status` reports where the run is, "+
		"and a later `kapi up` or `kapi pull` brings what it writes after this.",
		runName(run.ID), whileItWas(watch.Stage))
}

// whileItWas is the clause that names the phase a run was in, with a leading
// space, and empty when no phase is known. A phase with no words here is one a
// newer server named, so its name is the server's text: it is printed quoted,
// plain and cut short (termtext.Quoted).
func whileItWas(stage string) string {
	if stage == "" {
		return ""
	}
	if words := convergence.StageWords(stage); words != "" {
		return " while it was " + words
	}
	return " while it was at the stage " + termtext.Quoted(stage, stageLimit)
}
