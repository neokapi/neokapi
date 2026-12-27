package check

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/termtext"
)

// ReportSchema is the stable contract id for the check Report shape. Consumers
// (an AI fix-loop, a CI gate) pin this version so the report format can evolve
// without silently breaking them. Bump it only on a breaking shape change.
const ReportSchema = "kapi.check/v2"

// Report is the canonical, machine-consumable result of a `kapi check` run: the
// unit an AI assistant or CI reads, acts on, and re-runs against, the way a test
// runner reports. The CLI and MCP check entry points produce this shape;
// embedded surfaces may retain their own DTOs over the shared findings.
type Report struct {
	// Schema is the stable contract id (ReportSchema). Always set.
	Schema string `json:"schema"`
	// Pass is true exactly when Verdict is VerdictPassed.
	Pass bool `json:"pass"`
	// Verdict is passed, failed or did_not_run. A check that examined no content,
	// or whose analyzers could not show they were able to fail, did not run, and
	// never reports passed. See Decide.
	Verdict Verdict `json:"verdict"`
	// DidNotRun says why the verdict is did_not_run, and is empty otherwise.
	DidNotRun []string `json:"did_not_run,omitempty"`
	// DidNotRunCause is the code a program branches on when the verdict is
	// did_not_run: CauseCheckerInvalid, CauseNothingToCheck or
	// CauseContentNotChecked. The first means a checker is broken; the second
	// means there was nothing to do. Empty otherwise.
	DidNotRunCause string `json:"did_not_run_cause,omitempty"`
	// Target describes what was checked.
	Target Target `json:"target"`
	// Summary is the roll-up (counts + score).
	Summary Summary `json:"summary"`
	// Findings are the substantive output: failing findings first, then by
	// rule, for stable diffs between loop iterations.
	Findings []Diagnostic `json:"findings"`
	// Warnings name problems in the configuration the check ran under, such as
	// a key a voice profile carries that the profile model does not define.
	// Decide never reads them, so they leave Summary and Verdict as they
	// would be without them. See Warning.
	Warnings []Warning `json:"warnings,omitempty"`
	// Execution names the analyses that ran and their measured scope. Absent
	// means coverage is unreported, not that all checks completed.
	Execution *Execution `json:"execution,omitempty"`
	// Scope is present when the check was scoped to a diff. It names every file
	// the diff touched and what became of it.
	Scope *Scope `json:"scope,omitempty"`
	// Evaluation says what this run was evaluated against: the project and the
	// state of its context, the build and plugins that ran it, and what each
	// analyzer covered. Decide never reads it, so it reports and gates nothing.
	// Absent means the producer reports no evaluation record.
	Evaluation *Evaluation `json:"evaluation,omitempty"`
}

// Scope records what a diff-scoped check covered.
type Scope struct {
	// Diff says where the diff came from: a file, "-" for standard input, or the
	// git command that produced it.
	Diff  string      `json:"diff"`
	Files []ScopeFile `json:"files"`
}

// ScopeStatus is what a diff-scoped check did with one file the diff names.
type ScopeStatus string

const (
	// ScopeChecked means the blocks the change touched were checked.
	ScopeChecked ScopeStatus = "checked"
	// ScopeUntouched means the change touched no content block: markup only, a
	// rename or a mode change.
	ScopeUntouched ScopeStatus = "untouched"
	// ScopeNoContent means the file holds no content blocks.
	ScopeNoContent ScopeStatus = "no_content"
	// ScopeOutOfScope means the file is not content the check covers: outside
	// the project's declared content, or not among the files named.
	ScopeOutOfScope ScopeStatus = "out_of_scope"
	// ScopeNoReader means no format reads the file.
	ScopeNoReader ScopeStatus = "no_reader"
	// ScopeDeleted means the change removed the file, leaving nothing to check.
	ScopeDeleted ScopeStatus = "deleted"
	// ScopeDidNotRun means the change touched content whose blocks could not be
	// located, so that content was not checked. The reason names it.
	ScopeDidNotRun ScopeStatus = "did_not_run"
)

// ScopeFile is one file a diff names.
type ScopeFile struct {
	Path   string      `json:"path"`
	Status ScopeStatus `json:"status"`
	Reason string      `json:"reason,omitempty"`
	// Blocks are the blocks checked, each whole, with the lines it spans. A
	// did_not_run file lists the touched blocks it could locate and check.
	Blocks []ScopeBlock `json:"blocks,omitempty"`
}

// ScopeBlock is one block a diff-scoped check covered.
type ScopeBlock struct {
	Block string           `json:"block"`
	Lines format.LineRange `json:"lines"`
}

// Target describes the thing a Report was produced for.
type Target struct {
	Kind   string `json:"kind"`             // "file" | "text" | "diff"
	File   string `json:"file,omitempty"`   // path, for kind=="file"
	Format string `json:"format,omitempty"` // detected/declared format
	// Blocks counts the content blocks checked. A document property, such as a
	// title or an author, is checked like any other block and is not counted.
	Blocks int `json:"blocks"`
	// NoContent are the files the check read and found no content in. They
	// leave the verdict to the other files; a check of such files alone did
	// not run.
	NoContent []NoContentFile `json:"no_content,omitempty"`
	// ContextPath selects the project-relative guidance for a text draft. It
	// does not identify an extracted file or assert that the file exists.
	ContextPath string `json:"context_path,omitempty"`
}

// NoContentFile is a file a check read and found no content block in: a file
// with nothing in it, or one whose text kapi does not read, such as a
// presentation made of pictures.
type NoContentFile struct {
	Path string `json:"path"`
	// Empty reports a file of no bytes.
	Empty bool `json:"empty,omitempty"`
	// Properties reports a file that holds document properties, such as a
	// title. They were checked, and their findings count.
	Properties bool `json:"properties,omitempty"`
}

// String says what the check found in the file.
func (f NoContentFile) String() string {
	switch {
	case f.Empty:
		return f.Path + " is empty"
	case f.Properties:
		return f.Path + " contains no text kapi can read, only properties such as its title"
	}
	return f.Path + " contains no text kapi can read"
}

// Summary is the count + score roll-up over a Report's findings. A check
// fails when Failing is above zero. Score is a reported metric and gates
// nothing.
type Summary struct {
	Findings  int `json:"findings"`
	Failing   int `json:"failing"`
	Reporting int `json:"reporting"`
	Score     int `json:"score"` // 0-100 roll-up (length-normalized when word count is known)
}

// Diagnostic is one finding in a Report. It enriches the producer-agnostic
// Finding with a STABLE rule id (the loop's primary key: an AI tracks it across
// iterations to confirm a fix and avoid regressions) and a block-level location
// (so the AI knows exactly which block to revise).
type Diagnostic struct {
	// Rule is the stable id "<check>.<category>" (e.g. "length.max-chars-exceeded",
	// "structure.xml-well-formedness", "terms.vocabulary"). The dedupe/track key.
	Rule string `json:"rule"`
	// Check is the producing check family (length|pattern|chars|structure|
	// hygiene|terms|voice and the target-gated families).
	Check string `json:"check"`
	// Fails says whether the finding fails the check. See Finding.Fails.
	Fails bool `json:"fails"`
	// Message is the human-readable explanation.
	Message string `json:"message"`
	// Suggestion is an optional remediation hint.
	Suggestion string `json:"suggestion,omitempty"`
	// Location anchors the finding to a block (and anchor/snippet when known).
	Location Location `json:"location"`
	// Point is the governance point the finding's block was checked at. It is
	// set when a project resolved the governance, and omitted otherwise.
	Point *Point `json:"point,omitempty"`
	// Metadata carries checker-specific detail (limit, count, matched rule id).
	Metadata map[string]string `json:"metadata,omitempty"`
	// Suggested marks a diagnostic raised by a suggested rule. It never fails
	// and weighs nothing in the score. See Finding.Suggested.
	Suggested bool `json:"suggested,omitempty"`
	// Fix is the change operation that applies the finding's replacement
	// (Fix), for a finding whose rule names one: a kapi.change/v1 operation a
	// change set carries to kapi apply as it is.
	Fix *change.Op `json:"fix,omitempty"`
}

// Point is a governance point a project resolved for checked blocks: the
// profile and channel it resolved to, both empty at the project's default
// point. Comments marks the point a file's comments sit at when the project
// places them apart from the file's other content.
type Point struct {
	Profile  string `json:"profile,omitempty"`
	Channel  string `json:"channel,omitempty"`
	Comments bool   `json:"comments,omitempty"`
}

// Location anchors a Diagnostic. Block is the primary handle an AI uses to find
// the content to revise; anchor/snippet refine it when the checker populated
// a position.
type Location struct {
	File   string        `json:"file,omitempty"`
	Block  string        `json:"block,omitempty"`
	Anchor *model.Anchor `json:"anchor,omitempty"`
	// Lines are the lines of File the whole block spans, when the block's
	// position in the file is known. They locate the block, not the finding
	// inside it, which Anchor does.
	Lines *format.LineRange `json:"lines,omitempty"`
	// CommentSHA256 is the hex SHA-256 of the bytes of the comment a finding
	// sits on (comment.Fingerprint), set when its block is a comment. A comment
	// edit carries it back, so a comment that changed since is refused.
	CommentSHA256 string `json:"comment_sha256,omitempty"`
	Snippet       string `json:"snippet,omitempty"`
}

// RuleID builds the stable "<check>.<category>" rule id.
func RuleID(checkFamily, category string) string {
	return checkFamily + "." + category
}

// DiagnosticFrom maps a producer-agnostic Finding into a Diagnostic, given the
// check family that produced it and the block location. The run-range and
// snippet are carried through only when the checker populated them.
//
// An empty checkFamily means the caller does not know the family and is reading
// findings the checkers left behind, and the finding's own Check stamp is
// used instead. A caller that passes a family keeps it: `kapi check` groups findings
// into families of its own naming, and its rule ids are a stable contract.
func DiagnosticFrom(f Finding, checkFamily string, loc Location) Diagnostic {
	if checkFamily == "" {
		checkFamily = f.Check
	}
	d := Diagnostic{
		Rule:       RuleID(checkFamily, f.Category),
		Check:      checkFamily,
		Fails:      f.Fails && !f.Suggested,
		Message:    f.Message,
		Suggestion: f.Suggestion,
		Location:   loc,
		Metadata:   f.Metadata,
		Suggested:  f.Suggested,
	}
	if !f.Position.IsZero() {
		rr := f.Position
		d.Location.Anchor = &rr
	}
	if f.OriginalText != "" && d.Location.Snippet == "" {
		d.Location.Snippet = f.OriginalText
	}
	return d
}

// RuleUnreadable is the rule of a finding on a file a check met and could not
// read, such as a YAML file with a syntax error. The finding fails the check,
// and the check goes on to read the other files in its scope.
const RuleUnreadable = "structure.unreadable"

// DiagnosticUnreadable is the failing RuleUnreadable finding on file, with the
// error that ended the read as its message. The message names the file as
// termtext.Error writes it, so a path that holds a line break or an escape is
// shown escaped wherever the finding is printed.
func DiagnosticUnreadable(file string, err error) Diagnostic {
	return Diagnostic{
		Rule:     RuleUnreadable,
		Check:    "structure",
		Fails:    true,
		Message:  termtext.Error(err),
		Location: Location{File: file},
	}
}

// DiagnosticFromReader maps a format reader's validation Diagnostic (RVM) into a
// check Diagnostic, so `kapi check --validate` folds reader-surfaced structure
// and encoding problems into the same kapi.check/v2 Report as content findings.
// The check family is the prefix before the first dot in the category
// ("structure" | "encoding"); the rule is the full category (already in
// "<check>.<category>" form). The reader's line/column/byte offset ride in
// Metadata so the AI/CI can pinpoint the byte without a Report shape change.
//
// A critical reader problem fails the check. With strict set, a major one
// fails too: a structurally broken or mis-encoded document cannot pass. A
// relabeled-charset mismatch is minor and only reports.
func DiagnosticFromReader(fd format.Diagnostic, file string, strict bool) Diagnostic {
	family := fd.Category
	if i := strings.IndexByte(family, '.'); i >= 0 {
		family = family[:i]
	}
	d := Diagnostic{
		Rule:     fd.Category,
		Check:    family,
		Fails:    fd.Severity == format.SeverityCritical || (strict && fd.Severity == format.SeverityMajor),
		Message:  fd.Message,
		Location: Location{File: file, Snippet: fd.Snippet},
	}
	meta := map[string]string{}
	if fd.Line > 0 {
		meta["line"] = strconv.Itoa(fd.Line)
	}
	if fd.Column > 0 {
		meta["column"] = strconv.Itoa(fd.Column)
	}
	if fd.ByteOffset > 0 {
		meta["byte_offset"] = strconv.Itoa(fd.ByteOffset)
	}
	if len(meta) > 0 {
		d.Metadata = meta
	}
	return d
}

// BuildReport assembles a Report from diagnostics and a target. It computes
// the count summary and the length-normalizable score (pass WithWordCount to
// normalize), sorts findings deterministically (failing first, then rule), and
// decides the verdict.
func BuildReport(target Target, diags []Diagnostic, scoreOpts ...ScoreOption) Report {
	scoreFindings := make([]Finding, 0, len(diags))
	for _, d := range diags {
		// Reuse the score kernel: rule as the category key.
		scoreFindings = append(scoreFindings, Finding{Category: d.Rule, Fails: d.Fails, Suggested: d.Suggested})
	}

	sorted := make([]Diagnostic, len(diags))
	copy(sorted, diags)
	SortDiagnostics(sorted)

	report := Report{
		Schema:   ReportSchema,
		Target:   target,
		Findings: sorted,
	}
	report.Summary.Score = CalculateScore(scoreFindings, scoreOpts...).Overall
	report.Decide()
	return report
}

// countFindings sets the summary's counts from the report's findings. The
// score is left as it was computed.
func (r *Report) countFindings() {
	r.Summary.Findings = len(r.Findings)
	r.Summary.Failing, r.Summary.Reporting = 0, 0
	for _, d := range r.Findings {
		if d.Fails {
			r.Summary.Failing++
		} else {
			r.Summary.Reporting++
		}
	}
}

// The causes of a did_not_run verdict. They share an exit code and must never
// be read as one another: a loop that took a broken checker for an empty scope
// would carry on past it.
const (
	// CauseCheckerInvalid means an analyzer reported nothing on its canary. A
	// checker is broken, and no result of this run can be trusted.
	CauseCheckerInvalid = "checker_invalid"
	// CauseNothingToCheck means no content was in scope: no blocks, or a diff
	// that touches none.
	CauseNothingToCheck = "nothing_to_check"
	// CauseContentNotChecked means content in scope was not checked: a changed
	// file whose blocks could not be located, an analyzer that was asked for and
	// had nothing to catch, or one that completed without a canary.
	CauseContentNotChecked = "content_not_checked"
)

// CauseSummary is the sentence a person reads for a did_not_run cause.
func CauseSummary(cause string) string {
	switch cause {
	case CauseCheckerInvalid:
		return "a checker failed its canary, so this run's result cannot be trusted"
	case CauseNothingToCheck:
		return "there was nothing in scope to check"
	case CauseContentNotChecked:
		return "content in scope was not checked"
	}
	return ""
}

// DidNotRunSummary is the sentence a person reads for a report that did not
// run: CauseSummary of its cause, or, when the check found no text in a file
// that is not empty, one that does not read as a clean result.
func (r *Report) DidNotRunSummary() string {
	if r.DidNotRunCause == CauseNothingToCheck && slices.ContainsFunc(r.Target.NoContent, func(f NoContentFile) bool { return !f.Empty }) {
		return "kapi found no text it can read"
	}
	return CauseSummary(r.DidNotRunCause)
}

// Verdict is the outcome of a check.
type Verdict string

const (
	VerdictPassed    Verdict = "passed"
	VerdictFailed    Verdict = "failed"
	VerdictDidNotRun Verdict = "did_not_run"
)

// Decide sets Verdict, Pass and DidNotRun from the report's target, findings
// and execution, recounting the summary first. A producer calls it again after
// changing any of them.
//
// The rules apply in order:
//
//  1. An analyzer that missed its canary makes the run invalid, so the verdict
//     is did_not_run, even when a finding failed: an analyzer that passed a
//     known-bad input cannot be trusted about the rest either.
//  2. A run with at least one failing finding is failed.
//  3. A run that checked no content did not run, whatever it found in a
//     document's properties.
//  4. A run did not run when a file its diff changed could not be checked,
//     and, with execution reported, when no analyzer completed with its canary
//     caught, when an analyzer completed without a canary, or when a required
//     analyzer had nothing it could catch.
//  5. Anything else passed.
func (r *Report) Decide() {
	r.countFindings()
	var invalid, unproven []string
	proven := false
	if r.Scope != nil {
		for _, f := range r.Scope.Files {
			if f.Status == ScopeDidNotRun {
				unproven = append(unproven, fmt.Sprintf("%s changed but was not checked: %s", f.Path, f.Reason))
			}
		}
	}
	if r.Execution != nil {
		for _, a := range r.Execution.Analyzers {
			switch a.Status {
			case AnalyzerInvalid:
				invalid = append(invalid, fmt.Sprintf("%s reported no finding on its canary%s, so its result cannot be trusted", a.ID, onFile(a.File)))
			case AnalyzerPassed, AnalyzerFindings:
				if a.Canary == nil || a.Canary.Status != CanaryCaught {
					unproven = append(unproven, fmt.Sprintf("%s reported a result%s without a caught canary", a.ID, onFile(a.File)))
					continue
				}
				proven = true
			case AnalyzerDidNotRun:
				if a.Required {
					unproven = append(unproven, fmt.Sprintf("%s did not run%s: %s", a.ID, onFile(a.File), a.Reason))
				}
			}
		}
	}
	switch {
	case len(invalid) > 0:
		r.setVerdict(VerdictDidNotRun, CauseCheckerInvalid, invalid)
	case r.Summary.Failing > 0:
		r.setVerdict(VerdictFailed, "", nil)
	case r.Target.Blocks == 0 && r.Scope != nil && len(unproven) == 0:
		r.setVerdict(VerdictDidNotRun, CauseNothingToCheck, []string{"the diff touches no content block"})
	case r.Target.Blocks == 0 && r.Scope == nil:
		reasons := []string{"no content blocks were checked"}
		if len(r.Target.NoContent) > 0 {
			reasons = nil
			for _, f := range r.Target.NoContent {
				reasons = append(reasons, f.String())
			}
		}
		r.setVerdict(VerdictDidNotRun, CauseNothingToCheck, reasons)
	case len(unproven) > 0:
		r.setVerdict(VerdictDidNotRun, CauseContentNotChecked, unproven)
	case r.Execution != nil && !proven:
		r.setVerdict(VerdictDidNotRun, CauseContentNotChecked, []string{"no analyzer completed a check"})
	default:
		r.setVerdict(VerdictPassed, "", nil)
	}
}

func (r *Report) setVerdict(v Verdict, cause string, reasons []string) {
	r.Verdict = v
	r.Pass = v == VerdictPassed
	r.DidNotRunCause = cause
	r.DidNotRun = reasons
}

func onFile(file string) string {
	if file == "" {
		return ""
	}
	return " on " + file
}

// SortDiagnostics orders diagnostics failing first, then by rule and block,
// for stable output and stable diffs between fix-loop iterations.
func SortDiagnostics(ds []Diagnostic) {
	sort.SliceStable(ds, func(i, j int) bool {
		if ds[i].Fails != ds[j].Fails {
			return ds[i].Fails
		}
		if ds[i].Rule != ds[j].Rule {
			return ds[i].Rule < ds[j].Rule
		}
		return ds[i].Location.Block < ds[j].Location.Block
	})
}
