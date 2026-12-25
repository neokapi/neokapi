package host

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/host/output"
)

// Default text output is a summary for a person: a list that grows with the
// project prints at most output.SummaryRows rows, with counts and a closing
// line for the rest. These tests feed each list-shaped renderer a large
// report and hold its text to a bounded number of lines; the same report
// with no limit (--all) prints every row.

const bigReport = 10000

// summaryLineBudget is the most lines a summarized report may print. The
// rows listed in full, and the suggestion line each may carry, stay within
// it with room for the counts around them.
const summaryLineBudget = 3 * output.SummaryRows

func formatted(t *testing.T, f output.TextFormatter) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, f.FormatText(&b))
	return b.String()
}

func lineCount(s string) int { return strings.Count(s, "\n") }

func bigFindings(n int) []check.Diagnostic {
	out := make([]check.Diagnostic, n)
	for i := range out {
		out[i] = check.Diagnostic{
			Rule:     fmt.Sprintf("rule.r%d", i%20),
			Fails:    i%3 != 0,
			Message:  fmt.Sprintf("finding %d", i),
			Location: check.Location{File: fmt.Sprintf("docs/f%04d.md", i%700), Block: fmt.Sprintf("b%d", i)},
		}
	}
	return out
}

func bigWarnings(n int) []check.Warning {
	out := make([]check.Warning, n)
	for i := range out {
		file := fmt.Sprintf("web/src/c%05d.tsx", i)
		out[i] = check.Warning{
			Code:    check.WarningFormatNoReader,
			Source:  file,
			Message: fmt.Sprintf("no reader for TSX comments is installed, so %s was not checked; install the plugin that supplies it (kapi plugins install sourcecode)", file),
		}
	}
	return out
}

func TestCheckTextSummaryIsBounded(t *testing.T) {
	report := check.Report{
		Verdict:  check.VerdictFailed,
		Findings: bigFindings(bigReport),
		Warnings: bigWarnings(3000),
		Summary:  check.Summary{Findings: bigReport, Failing: 6666, Reporting: 3334},
	}
	summary := formatted(t, checkReport{Report: report, limit: output.SummaryRows})
	assert.LessOrEqual(t, lineCount(summary), summaryLineBudget)
	assert.True(t, strings.HasPrefix(summary, "FAIL configured checks: 6666 failing, 3334 reported"), "the verdict comes first:\n%s", summary)
	assert.Contains(t, summary, "Findings by rule (10000):")
	assert.Contains(t, summary, "Files with the most failing findings")
	assert.Contains(t, summary, "First 50 findings, failing first:")
	assert.Contains(t, summary, "9950 more findings not shown. Add --all to list every one, or --json for the complete report.")
	assert.Contains(t, summary, "3000 files", "the repeated warning folds into one line")
	assert.Contains(t, summary, "install the plugin that supplies it (kapi plugins install sourcecode)", "the folded warning keeps its remedy")
	// The failing findings are listed before the ones that only report.
	_, listed, ok := strings.Cut(summary, "First 50 findings")
	require.True(t, ok)
	listed, _, ok = strings.Cut(listed, "Configuration warnings")
	require.True(t, ok)
	assert.NotContains(t, listed, "REPORTS")

	all := formatted(t, checkReport{Report: report})
	assert.Greater(t, lineCount(all), bigReport+3000)
	assert.NotContains(t, all, "not shown")
}

func TestCheckTextUnderTheLimitIsUnchanged(t *testing.T) {
	report := check.Report{
		Verdict:  check.VerdictFailed,
		Findings: bigFindings(output.SummaryRows),
		Warnings: bigWarnings(3),
		Summary:  check.Summary{Findings: output.SummaryRows, Failing: 33, Reporting: 17},
	}
	assert.Equal(t, formatted(t, checkReport{Report: report}), formatted(t, checkReport{Report: report, limit: output.SummaryRows}))
}

func TestCheckJSONIgnoresTheTextLimit(t *testing.T) {
	report := check.Report{Verdict: check.VerdictFailed, Findings: bigFindings(200)}
	full, err := json.Marshal(checkReport{Report: report})
	require.NoError(t, err)
	limited, err := json.Marshal(checkReport{Report: report, limit: output.SummaryRows})
	require.NoError(t, err)
	assert.Equal(t, string(full), string(limited))
}

func TestShipTextSummaryIsBounded(t *testing.T) {
	findings := make([]verifyFinding, bigReport)
	for i := range findings {
		findings[i] = verifyFinding{Gate: gateVoice, File: fmt.Sprintf("docs/f%04d.md", i%700), Rule: "voice.style", Fails: i%2 == 0, Message: fmt.Sprintf("finding %d", i), Suggestion: "write it plainly"}
	}
	out := verifyOutput{
		Verdict:  check.VerdictFailed,
		Gates:    []verifyGateResult{{Gate: gateVoice, Verdict: check.VerdictFailed, Findings: findings[:6000]}, {Gate: gateChecks, Verdict: check.VerdictFailed, Findings: findings[6000:]}},
		Summary:  verifySummary{Gates: 2, Failed: 2, Findings: bigReport, Failing: 5000, Reporting: 5000},
		Warnings: bigWarnings(500),
		limit:    output.SummaryRows,
	}
	summary := formatted(t, out)
	assert.LessOrEqual(t, lineCount(summary), summaryLineBudget)
	assert.True(t, strings.HasPrefix(summary, "FAIL: 2 gate(s)"), "the verdict comes first:\n%s", summary)
	assert.Contains(t, summary, "9950 more findings not shown. Add --all")
	assert.Contains(t, summary, "500 files")

	out.limit = 0
	assert.Greater(t, lineCount(formatted(t, out)), bigReport)
}

func TestStatusTextSummaryIsBounded(t *testing.T) {
	locales := make([]LocaleCoverage, bigReport)
	for i := range locales {
		locales[i] = LocaleCoverage{Locale: fmt.Sprintf("l%d", i%40), Collection: fmt.Sprintf("c%d", i), Total: 10, Pct: map[string]int{}}
	}
	out := StatusOutput{Locales: locales, Warnings: bigWarnings(300), limit: output.SummaryRows}
	summary := formatted(t, out)
	assert.LessOrEqual(t, lineCount(summary), summaryLineBudget)
	assert.Contains(t, summary, "9950 more lines not shown. Add --all")
	assert.Contains(t, summary, "Warning (300 files)")

	out.limit = 0
	assert.Greater(t, lineCount(formatted(t, out)), bigReport)
}

func TestReviewQueueTextSummaryIsBounded(t *testing.T) {
	pending := make([]ReviewQueueItem, bigReport)
	for i := range pending {
		pending[i] = ReviewQueueItem{Locale: "nb", File: "docs/a.md", Key: fmt.Sprintf("k%d", i), Source: "Some text"}
	}
	out := reviewQueueOutput{Pending: reviewQueueRows(pending), Warnings: bigWarnings(400), limit: output.SummaryRows}
	summary := formatted(t, out)
	assert.LessOrEqual(t, lineCount(summary), summaryLineBudget)
	assert.Contains(t, summary, "10000 block(s) awaiting review:")
	assert.Contains(t, summary, "9950 more blocks not shown. Add --all")
	assert.Contains(t, summary, "Set aside (400 files)")

	out.limit = 0
	assert.Greater(t, lineCount(formatted(t, out)), bigReport)
}

func TestRulesListTextSummaryIsBounded(t *testing.T) {
	words := make([]RuleLine, bigReport)
	for i := range words {
		words[i] = RuleLine{Group: "words", Sentence: fmt.Sprintf("Write w%d", i), From: []string{"terms"}}
	}
	tone := []RuleLine{{Group: "tone", Sentence: "Short sentences"}, {Group: "tone", Sentence: "No em dashes"}}
	listing := RulesListing{
		Counts: RulesCounts{Rules: bigReport + len(tone)},
		Groups: []RulesGroup{{Group: "words", Title: "Words", Rules: words}, {Group: "tone", Title: "Tone", Rules: tone}},
	}
	summary := formatted(t, listing.WithTextLimit(output.SummaryRows))
	assert.LessOrEqual(t, lineCount(summary), summaryLineBudget)
	assert.Contains(t, summary, "No em dashes", "a short group is listed whole")
	assert.Contains(t, summary, "9952 more rules not shown. Add --all")

	assert.Greater(t, lineCount(formatted(t, listing)), bigReport)
}

func TestContextLogTextSummaryIsBounded(t *testing.T) {
	ops := make([]ContextOperation, bigReport)
	at := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	for i := range ops {
		ops[i] = ContextOperation{ID: fmt.Sprintf("0op%07d", i), At: at, Kind: contextop.KindEdit, Status: optypes.StatusEstablished}
	}
	list := ContextOperationList{Operations: ops}
	summary := formatted(t, list.WithTextLimit(output.SummaryRows))
	assert.LessOrEqual(t, lineCount(summary), summaryLineBudget)
	assert.Contains(t, summary, "9950 more operations not shown. Add --all")

	assert.GreaterOrEqual(t, lineCount(formatted(t, list)), bigReport)
}

func TestShareRows(t *testing.T) {
	assert.Equal(t, []int{48, 2}, shareRows([]int{10000, 2}, 50))
	assert.Equal(t, []int{25, 25}, shareRows([]int{100, 100}, 50))
	assert.Equal(t, []int{3, 4}, shareRows([]int{3, 4}, 50))
}
