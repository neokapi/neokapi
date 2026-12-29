package host

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/host/output"
)

// The summary form of `kapi check` and `kapi check --ship`, printed in text
// output when a list in the report runs past output.SummaryRows and --all is
// not set. It opens with the verdict and the counts, groups the findings by
// rule and by file, lists the first findings in full (failing ones first),
// and folds each repeated warning or context line into one line with the
// number of files it names. The structured formats always carry the complete
// report.

const (
	// summaryRules is how many rules the by-rule table lists.
	summaryRules = 15
	// summaryFiles is how many files the most-failing table lists.
	summaryFiles = 10
)

// summaryItem is what the summary tables read from one finding.
type summaryItem struct {
	rule      string
	file      string
	fails     bool
	suggested bool
}

// summaryOrder returns the indexes of the first limit items, failing ones
// first, each group in report order.
func summaryOrder(items []summaryItem, limit int) []int {
	order := make([]int, 0, min(limit, len(items)))
	for _, failing := range []bool{true, false} {
		for i, it := range items {
			if len(order) == limit {
				return order
			}
			if it.fails == failing {
				order = append(order, i)
			}
		}
	}
	return order
}

// writeRuleCounts lists the rules the findings fall under, most failing
// first, with how many each fails and reports, and a line for advisory and
// suggested findings, which the summary counts rather than lists.
func writeRuleCounts(w io.Writer, items []summaryItem) {
	type count struct {
		rule              string
		failing, reported int
	}
	byRule := map[string]*count{}
	var rules []*count
	advisory, suggested := 0, 0
	for _, it := range items {
		c := byRule[it.rule]
		if c == nil {
			c = &count{rule: it.rule}
			byRule[it.rule] = c
			rules = append(rules, c)
		}
		switch {
		case it.fails:
			c.failing++
		case it.suggested:
			c.reported++
			suggested++
		default:
			c.reported++
			advisory++
		}
	}
	slices.SortStableFunc(rules, func(a, b *count) int {
		if d := cmp.Compare(b.failing, a.failing); d != 0 {
			return d
		}
		return cmp.Compare(b.reported, a.reported)
	})
	fmt.Fprintln(w)
	output.Title(w, fmt.Sprintf("Findings by rule (%d):", len(items)))
	t := output.NewTable(w).Headers("rule", "failing", "reported")
	for _, c := range rules[:min(len(rules), summaryRules)] {
		t.Rowf(c.rule, c.failing, c.reported)
	}
	t.Render()
	if rest := len(rules) - summaryRules; rest > 0 {
		fmt.Fprintf(w, "  and %s\n", pluralUnit(rest, "more rule", "more rules"))
	}
	if advisory+suggested > 0 {
		fmt.Fprintf(w, "  Reported without failing: %d advisory, %d suggested.\n", advisory, suggested)
	}
}

// writeTopFiles lists the files with the most failing findings.
func writeTopFiles(w io.Writer, items []summaryItem) {
	type count struct {
		file    string
		failing int
	}
	byFile := map[string]*count{}
	var files []*count
	for _, it := range items {
		if !it.fails || it.file == "" {
			continue
		}
		c := byFile[it.file]
		if c == nil {
			c = &count{file: it.file}
			byFile[it.file] = c
			files = append(files, c)
		}
		c.failing++
	}
	if len(files) == 0 {
		return
	}
	slices.SortStableFunc(files, func(a, b *count) int { return cmp.Compare(b.failing, a.failing) })
	fmt.Fprintln(w)
	output.Title(w, fmt.Sprintf("Files with the most failing findings (%d files fail):", len(files)))
	t := output.NewTable(w).Headers("file", "failing")
	s := t.Styles()
	for _, c := range files[:min(len(files), summaryFiles)] {
		t.Row(s.Dim(termtext.Path(c.file)), strconv.Itoa(c.failing))
	}
	t.Render()
}

// warningGroup is one line of the folded warnings: every warning with the
// same code, key and message once the file it names is taken out.
type warningGroup struct {
	code, key, message string
	sources            []string
}

// eachFile stands in for the file a warning names, once warnings that differ
// only in their file are folded into one line.
const eachFile = "each file"

// groupWarnings folds warnings that differ only in the file they name.
func groupWarnings(warnings []check.Warning) []*warningGroup {
	byKey := map[[3]string]*warningGroup{}
	var groups []*warningGroup
	for _, warning := range warnings {
		message := warning.Message
		if warning.Source != "" {
			message = strings.ReplaceAll(message, warning.Source, eachFile)
		}
		k := [3]string{warning.Code, warning.Key, message}
		g := byKey[k]
		if g == nil {
			g = &warningGroup{code: warning.Code, key: warning.Key, message: message}
			byKey[k] = g
			groups = append(groups, g)
		}
		g.sources = append(g.sources, warning.Source)
	}
	return groups
}

// writeWarningsSummary lists the configuration warnings with each repeated
// warning on one line, counting the files it names. The caller writes the
// blank line above it.
func writeWarningsSummary(w io.Writer, warnings []check.Warning, limit int) {
	if !output.Summarized(limit, len(warnings)) {
		writeWarningsBody(w, warnings)
		return
	}
	groups := groupWarnings(warnings)
	slices.SortStableFunc(groups, func(a, b *warningGroup) int { return cmp.Compare(len(b.sources), len(a.sources)) })
	output.Title(w, fmt.Sprintf("Configuration warnings (%d):", len(warnings)))
	t := output.NewTable(w).Headers("code", "location", "message")
	s := t.Styles()
	shown := groups[:min(len(groups), limit)]
	for _, g := range shown {
		location := g.sources[0]
		message := g.message
		if len(g.sources) > 1 {
			location = pluralUnit(len(g.sources), "file", "files")
		} else {
			message = strings.ReplaceAll(message, eachFile, g.sources[0])
		}
		if g.key != "" {
			location += ": " + g.key
		}
		t.Row(s.Warn.Render(g.code), s.Dim(termtext.Plain(location, 0)), termtext.Plain(message, 0))
	}
	t.Render()
	if rest := len(groups) - len(shown); rest > 0 {
		fmt.Fprintf(w, "  and %s\n", pluralUnit(rest, "more warning", "more warnings"))
	}
	fmt.Fprintln(w, "  Warnings are separate from findings: they never change the score, the gate or the verdict.")
}

// writeCheckContexts writes the context line of each file checked. Over the
// limit, files checked under the same voice, profile, channel and terms share
// one line that counts them.
func writeCheckContexts(w io.Writer, scopes []check.CheckContext, limit int) {
	if !output.Summarized(limit, len(scopes)) {
		for _, scope := range scopes {
			writeCheckContext(w, scope)
		}
		return
	}
	type group struct {
		line  string
		files int
	}
	byLine := map[string]*group{}
	var groups []*group
	for _, scope := range scopes {
		var b strings.Builder
		folded := scope
		folded.File, folded.ContextPath = "", ""
		writeCheckContext(&b, folded)
		_, rest, _ := strings.Cut(b.String(), ";")
		g := byLine[rest]
		if g == nil {
			g = &group{line: rest}
			byLine[rest] = g
			groups = append(groups, g)
		}
		g.files++
	}
	slices.SortStableFunc(groups, func(a, b *group) int { return cmp.Compare(b.files, a.files) })
	for _, g := range groups[:min(len(groups), limit)] {
		fmt.Fprintf(w, "  Context: %s;%s", pluralUnit(g.files, "file", "files"), g.line)
	}
	if rest := len(groups) - limit; rest > 0 {
		fmt.Fprintf(w, "  and %s\n", pluralUnit(rest, "more context", "more contexts"))
	}
}

// checkSummarized reports whether the report prints as a summary under limit.
func (r checkReport) checkSummarized() bool {
	contexts := 0
	if r.Execution != nil {
		contexts = len(r.Execution.Contexts)
	}
	scope := 0
	if r.Scope != nil {
		scope = len(r.Scope.Files)
	}
	for _, n := range []int{len(r.Findings), len(r.Warnings), contexts, scope, len(r.DidNotRun), len(r.Target.NoContent)} {
		if output.Summarized(r.limit, n) {
			return true
		}
	}
	return false
}

// formatSummary renders the summary form of a check report.
func (r checkReport) formatSummary(w io.Writer) error {
	r.writeVerdict(w)
	if r.Execution != nil {
		writeCoverage(w, r.Execution.Analyzers)
		writePartOfSpeech(w, r.Execution.PartOfSpeech)
	}
	if r.Scope != nil {
		writeScopeSummary(w, r.Scope, r.limit)
	}
	for _, reason := range r.DidNotRun[:min(len(r.DidNotRun), r.limit)] {
		fmt.Fprintf(w, "  did not run: %s\n", termtext.Plain(reason, 0))
	}
	if rest := len(r.DidNotRun) - r.limit; rest > 0 {
		fmt.Fprintf(w, "  and %d more that did not run\n", rest)
	}
	r.writeNoContent(w, r.limit)
	if r.Execution != nil {
		writeCheckContexts(w, r.Execution.Contexts, r.limit)
	}

	notShown, endsBlank := 0, false
	if len(r.Findings) > 0 {
		items := make([]summaryItem, len(r.Findings))
		for i, d := range r.Findings {
			items[i] = summaryItem{rule: d.Rule, file: d.Location.File, fails: d.Fails, suggested: d.Suggested}
		}
		writeRuleCounts(w, items)
		writeTopFiles(w, items)
		order := summaryOrder(items, r.limit)
		shown := make([]check.Diagnostic, len(order))
		for i, at := range order {
			shown[i] = r.Findings[at]
		}
		fmt.Fprintln(w)
		if len(shown) < len(r.Findings) {
			output.Title(w, fmt.Sprintf("First %d findings, failing first:", len(shown)))
		} else {
			output.Title(w, "Findings, failing first:")
		}
		// The table closes on a blank line of its own.
		renderFindingsTable(w, shown)
		endsBlank = true
		notShown = len(r.Findings) - len(shown)
	}
	if len(r.Warnings) > 0 {
		if !endsBlank {
			fmt.Fprintln(w)
		}
		writeWarningsSummary(w, r.Warnings, r.limit)
		endsBlank = false
	}
	if !endsBlank {
		fmt.Fprintln(w)
	}
	output.WriteNotShown(w, notShown, "finding", "findings")
	return nil
}

// shipSummarized reports whether a project-gates run prints as a summary
// under its limit.
func (o verifyOutput) shipSummarized() bool {
	if output.Summarized(o.limit, len(o.Warnings)) || output.Summarized(o.limit, len(o.DidNotRun)) {
		return true
	}
	findings := 0
	for _, g := range o.Gates {
		findings += len(g.Findings)
	}
	return output.Summarized(o.limit, findings)
}

// formatSummary renders the summary form of a project-gates run: the verdict
// and the gate table first, then the findings counted by rule and by file,
// the first findings in full under their gates, and the folded warnings.
func (o verifyOutput) formatSummary(w io.Writer) error {
	s := output.NewTable(w).Styles()
	o.writeVerdict(w, s)
	fmt.Fprintln(w)
	o.writeGates(w)

	var gates []int
	var findings []verifyFinding
	var items []summaryItem
	for gi, g := range o.Gates {
		for _, f := range g.Findings {
			rule := gateDisplayName(g.Gate)
			if f.Rule != "" {
				rule += ": " + f.Rule
			}
			gates = append(gates, gi)
			findings = append(findings, f)
			items = append(items, summaryItem{rule: rule, file: f.File, fails: f.Fails})
		}
	}
	notShown := 0
	if len(items) > 0 {
		writeRuleCounts(w, items)
		writeTopFiles(w, items)
		order := summaryOrder(items, o.limit)
		// The findings shown keep the gate order of the full report, each gate
		// under its own heading and its failing findings first.
		slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(gates[a], gates[b]) })
		// Each gate's heading below opens on a blank line of its own.
		heading := "Findings, failing first:"
		if len(order) < len(items) {
			heading = fmt.Sprintf("First %d findings, failing first:", len(order))
		}
		fmt.Fprintln(w)
		fmt.Fprintln(w, output.Theme(w).Title.Render(heading))
		for start := 0; start < len(order); {
			gate := gates[order[start]]
			var shown []verifyFinding
			end := start
			for ; end < len(order) && gates[order[end]] == gate; end++ {
				shown = append(shown, findings[order[end]])
			}
			writeGateFindings(w, o.Gates[gate].Gate, shown)
			start = end
		}
		notShown = len(items) - len(order)
	}
	if len(o.Warnings) > 0 {
		fmt.Fprintln(w)
		writeWarningsSummary(w, o.Warnings, o.limit)
	}
	fmt.Fprintln(w)
	output.WriteNotShown(w, notShown, "finding", "findings")
	return nil
}

// writeScopeSummary writes the diff-scope line, and each file under it while
// they fit the limit; past it, how many files ended in each status.
func writeScopeSummary(w io.Writer, s *check.Scope, limit int) {
	if !output.Summarized(limit, len(s.Files)) {
		writeScope(w, s)
		return
	}
	checked, blocks := 0, 0
	byStatus := map[check.ScopeStatus]int{}
	var statuses []check.ScopeStatus
	for _, f := range s.Files {
		if f.Status == check.ScopeChecked {
			checked++
		}
		blocks += len(f.Blocks)
		if byStatus[f.Status] == 0 {
			statuses = append(statuses, f.Status)
		}
		byStatus[f.Status]++
	}
	fmt.Fprintf(w, "  Diff scope (%s): %d file(s) changed, %d checked, %d block(s)\n", DisplayName(s.Diff), len(s.Files), checked, blocks)
	for _, status := range statuses {
		fmt.Fprintf(w, "    %s: %s\n", strings.ReplaceAll(string(status), "_", " "), pluralUnit(byStatus[status], "file", "files"))
	}
}
