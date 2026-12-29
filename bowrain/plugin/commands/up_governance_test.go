package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/neokapi/neokapi/host/venue/source"
	"github.com/neokapi/neokapi/host/venue/transfer"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusedPush is a push whose governance report refuses a claim of every kind
// and reason a venue reports, and whose project record was brought into line.
func refusedPush() *transfer.PushResult {
	return &transfer.PushResult{
		BlocksPushed: 3,
		Governance: &venue.PushGovernance{Refusals: []venue.DecisionRefusal{
			{Locale: "fr-FR", Kind: venue.VerdictApproval, Reason: venue.RefusedNoReviewPermission, Count: 2},
			{Locale: "de-DE", Kind: venue.VerdictApproval, Reason: venue.RefusedSeparationOfDuties, Count: 1},
			{Locale: "nb", Kind: venue.VerdictDemotion, Reason: venue.RefusedEstablishedWithdrawal, Count: 1},
			{Locale: "nb", Kind: venue.VerdictDemotion, Reason: venue.RefusedStaleRejection, Count: 1},
		}, Proposed: []venue.ProposedApprovals{{Locale: "en", Count: 2}},
			Repeated: []venue.RepeatedRejections{{ItemName: "guide.md", Variant: "nb", Count: 1}}},
		VerdictsRetired: 5,
	}
}

const refusedPushLines = "2 source approvals sent for review\n" +
	"1 rejection in guide.md (nb) also applies to another block with the same words\n" +
	"2 approvals not accepted for fr-FR: no review permission\n" +
	"1 approval not accepted for de-DE: separation of duties\n" +
	"1 demotion not accepted for nb: withdrawing an approved translation needs review permission\n" +
	"1 demotion not accepted for nb: the rejection refers to a translation the platform no longer has\n" +
	"5 local record(s) now match the platform; they will not be sent again\n"

// TestReportPushGovernance_TextMatchesPushFooter asserts up's push phase prints
// every refusal the venue reported, in the lines `kapi push` prints for them.
// The dogfood nightly runs `kapi up`, so a refusal it cannot see goes unread.
func TestReportPushGovernance_TextMatchesPushFooter(t *testing.T) {
	cmd, stdout, stderr := voiceReportCmd()
	require.NoError(t, reportPushGovernance(cmd, nil, refusedPush(), false))

	assert.Equal(t, refusedPushLines, stderr.String(), "the refusals render on stderr, next to the push messages")
	assert.Empty(t, stdout.String(), "text mode writes nothing to stdout")

	pr := refusedPush()
	var push strings.Builder
	require.NoError(t, output.PushOutput{
		UpToDate: true, VerdictsRefused: pr.Governance.Refusals, VerdictsRetired: pr.VerdictsRetired,
		SourceApprovalsProposed: pr.Governance.Proposed, RejectionsRepeated: pr.Governance.Repeated,
	}.FormatText(&push))
	assert.Contains(t, push.String(), refusedPushLines, "kapi push prints the same lines")
}

// The push of a run says what the server did with it: under --json as one
// record of type "push", in text only when it is not known to have landed.
func TestReportPushIngest(t *testing.T) {
	automationApp(t)
	landed := &transfer.PushResult{PushID: "p1", Ingest: "applied"}
	late := &transfer.PushResult{PushID: "p1", Ingest: "queued"}

	cmd, stdout, stderr := voiceReportCmd()
	require.NoError(t, reportPushIngest(cmd, nil, landed, false))
	assert.Empty(t, stderr.String())
	require.NoError(t, reportPushIngest(cmd, nil, late, false))
	assert.Equal(t, output.IngestLine("queued", "p1")+"\n", stderr.String())
	assert.Empty(t, stdout.String())

	cmd, stdout, stderr = voiceReportCmd()
	require.NoError(t, reportPushIngest(cmd, nil, landed, true))
	assert.JSONEq(t, `{"type":"push","push_id":"p1","ingest":"applied"}`, stdout.String())
	assert.Empty(t, stderr.String())

	cmd, stdout, _ = voiceReportCmd()
	require.NoError(t, reportPushIngest(cmd, nil, &transfer.PushResult{UpToDate: true}, true))
	assert.Empty(t, stdout.String(), "a run that sent nothing has no push to report")
}

// A run whose push the server did not apply ends with that failure, and under
// --json its record says so.
func TestPushFailed(t *testing.T) {
	refused := fmt.Errorf("push: %w", &source.PushNotAppliedError{ID: "p1", Reason: "kapi.yaml was changed"})
	cmd, stdout, _ := voiceReportCmd()
	require.ErrorIs(t, pushFailed(cmd, nil, refused, true), refused)
	assert.JSONEq(t, `{"type":"push","push_id":"p1","ingest":"failed","reason":"kapi.yaml was changed"}`, stdout.String())

	cmd, stdout, _ = voiceReportCmd()
	require.ErrorIs(t, pushFailed(cmd, nil, refused, false), refused)
	other := errors.New("offline")
	require.ErrorIs(t, pushFailed(cmd, nil, other, true), other)
	assert.Empty(t, stdout.String())
}

// TestReportPushGovernance_JSONLine asserts the --json venue carries the report
// as one discriminated NDJSON line with the field names `kapi push --json` uses.
func TestReportPushGovernance_JSONLine(t *testing.T) {
	cmd, stdout, stderr := voiceReportCmd()
	require.NoError(t, reportPushGovernance(cmd, nil, refusedPush(), true))

	assert.Empty(t, stderr.String(), "JSON mode writes nothing to stderr")
	assert.Equal(t, 1, strings.Count(stdout.String(), "\n"), "one NDJSON line")
	var line map[string]any
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &line))
	assert.Equal(t, "governance", line["type"])

	pr := refusedPush()
	raw, err := json.Marshal(output.PushOutput{VerdictsRefused: pr.Governance.Refusals, VerdictsRetired: pr.VerdictsRetired,
		SourceApprovalsProposed: pr.Governance.Proposed, RejectionsRepeated: pr.Governance.Repeated})
	require.NoError(t, err)
	var push map[string]any
	require.NoError(t, json.Unmarshal(raw, &push))
	require.Contains(t, push, "verdicts_refused")
	assert.Equal(t, push["verdicts_refused"], line["verdicts_refused"])
	assert.Equal(t, push["verdicts_retired"], line["verdicts_retired"])
	require.Contains(t, push, "source_approvals_proposed")
	assert.Equal(t, push["source_approvals_proposed"], line["source_approvals_proposed"])
	require.Contains(t, push, "rejections_repeated")
	assert.Equal(t, push["rejections_repeated"], line["rejections_repeated"])
}

// TestReportPushGovernance_NothingRefusedIsSilent covers a push the venue
// accepted whole: nothing renders in either venue.
func TestReportPushGovernance_NothingRefusedIsSilent(t *testing.T) {
	for _, pr := range []*transfer.PushResult{nil, {BlocksPushed: 3}, {Governance: &venue.PushGovernance{}}} {
		for _, jsonOut := range []bool{false, true} {
			cmd, stdout, stderr := voiceReportCmd()
			require.NoError(t, reportPushGovernance(cmd, nil, pr, jsonOut))
			assert.Empty(t, stdout.String())
			assert.Empty(t, stderr.String())
		}
	}
}

// TestReportPushGovernance_QuietStillPrintsRefusals asserts --quiet keeps the
// refusals, as `kapi push --quiet` does: a verdict the platform did not accept
// is a result of the push, not progress chatter.
func TestReportPushGovernance_QuietStillPrintsRefusals(t *testing.T) {
	prev := app
	app = &cli.App{Quiet: true}
	t.Cleanup(func() { app = prev })

	cmd, _, stderr := voiceReportCmd()
	require.NoError(t, reportPushGovernance(cmd, nil, refusedPush(), false))
	assert.Equal(t, refusedPushLines, stderr.String())
}

// TestReportPushGovernance_SharesTheRunStream asserts the record joins the
// run's NDJSON document, so a truncation at this line is reported by the run's
// closing check too.
func TestReportPushGovernance_SharesTheRunStream(t *testing.T) {
	cmd := &cobra.Command{Use: "server-up"}
	w := &nthWriteFailer{n: 1, err: &os.PathError{Op: "write", Path: "/out.ndjson", Err: syscall.ENOSPC}}
	cmd.SetOut(w)
	stream := output.NewNDJSONStream(cmd.OutOrStdout())

	err := reportPushGovernance(cmd, stream, refusedPush(), true)
	require.ErrorIs(t, err, syscall.ENOSPC, "a record the consumer never received must not be reported as sent")
	require.Error(t, stream.Report("kapi up --json"))
}

// TestReportPushGovernance_ClosedConsumerIsQuiet: a consumer that closed the
// pipe must not fail the push.
func TestReportPushGovernance_ClosedConsumerIsQuiet(t *testing.T) {
	cmd := &cobra.Command{Use: "server-up"}
	cmd.SetOut(&nthWriteFailer{n: 1, err: &os.PathError{Op: "write", Path: "/dev/stdout", Err: syscall.EPIPE}})

	assert.NoError(t, reportPushGovernance(cmd, nil, refusedPush(), true))
}
