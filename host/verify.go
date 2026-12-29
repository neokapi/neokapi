package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/encoding"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/preset"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/tool"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/terms"
)

// Gate names for the project gates (`kapi check --ship`).
const (
	gateVoice  = "voice"
	gateTerms  = "terminology"
	gateChecks = "qa"
	gateShip   = "ship"
	gateSource = "source"
)

// verifyFinding is a single actionable problem found by one of the verify
// gates. The shape is shared by the human and JSON renderers and is the unit
// an AI assistant reads, fixes, and re-runs against.
type verifyFinding struct {
	Gate string `json:"gate"`
	// File is the project-relative path, the way `kapi check` names it. An
	// absolute path names a machine rather than a repository: it is unusable in
	// a CI log or a recording, and it leaks the directory layout.
	File string `json:"file,omitempty"`
	// Block is the block the finding sits in, when the gate resolves one.
	Block string `json:"block,omitempty"`
	// Rule is the rule id `kapi check` reports the finding under
	// ("terms.vocabulary"), when the check that raised it names one.
	Rule string `json:"rule,omitempty"`
	// Quote is the wording the finding is about, when the check quotes it.
	Quote      string `json:"quote,omitempty"`
	Locale     string `json:"locale,omitempty"`
	Fails      bool   `json:"fails"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
	// Point is the governance point the finding's block was checked at, when a
	// project resolved it.
	Point *check.Point `json:"point,omitempty"`
}

// verifyGateResult is the outcome of one gate: whether it passed and the
// findings it produced.
type verifyGateResult struct {
	Execution *check.Execution `json:"execution,omitempty"`
	Gate      string           `json:"gate"`
	Pass      bool             `json:"pass"`
	// Verdict is passed, failed or did_not_run, decided by check.Report.Decide
	// from the gate's coverage, its outcome and its analyzers' canaries. Pass is
	// true exactly when it is passed.
	Verdict        check.Verdict   `json:"verdict"`
	DidNotRun      []string        `json:"did_not_run,omitempty"`
	DidNotRunCause string          `json:"did_not_run_cause,omitempty"`
	Findings       []verifyFinding `json:"findings"`
	Coverage       *verifyCoverage `json:"coverage,omitempty"`
}

// verifyCoverage counts files and blocks actually inspected by a content gate.
// An empty scope remains visible without implying that a checker examined text.
type verifyCoverage struct {
	Files  int `json:"files"`
	Blocks int `json:"blocks"`
	// NotGoverned counts the files the gate holds to nothing, because nothing
	// it enforces is bound at their point for their language. They are neither
	// checked nor failed.
	NotGoverned int `json:"not_governed,omitempty"`
	// NotChecked counts the governed files the gate could not read. The gate
	// does not pass while one remains.
	NotChecked int `json:"not_checked,omitempty"`
	// NoContent are the files the gate read and found no content in.
	NoContent []check.NoContentFile `json:"no_content,omitempty"`
}

// read counts a file the gate read, and names it when it holds no content.
// commentsAlone says that the gate reads the file for its comments and nothing
// else (App.readsCommentsAlone).
func (c *verifyCoverage) read(ctx context.Context, path, display string, blocks []*model.Block, commentsAlone bool) {
	c.Files++
	if commentsAlone || contentBlockCount(blocks) > 0 || slices.ContainsFunc(c.NoContent, func(f check.NoContentFile) bool { return f.Path == display }) {
		return
	}
	c.NoContent = append(c.NoContent, noContentFile(ctx, path, display, len(blocks) > 0))
}

// verifySummary carries the aggregate counts for a verify run.
type verifySummary struct {
	Gates     int `json:"gates"`
	Passed    int `json:"passed"`
	Failed    int `json:"failed"`
	DidNotRun int `json:"did_not_run"`
	Findings  int `json:"findings"`
	Failing   int `json:"failing"`   // findings that fail their gate
	Reporting int `json:"reporting"` // findings that only report
}

// verifyOutput is the single structured result of a project-gates run.
type verifyOutput struct {
	Pass bool `json:"pass"`
	// Verdict is the run's outcome across its gates: did_not_run when a checker
	// missed its canary anywhere, failed when a gate failed, did_not_run when a
	// gate had nothing it could check, and passed otherwise.
	Verdict        check.Verdict      `json:"verdict"`
	DidNotRun      []string           `json:"did_not_run,omitempty"`
	DidNotRunCause string             `json:"did_not_run_cause,omitempty"`
	Gates          []verifyGateResult `json:"gates"`
	Summary        verifySummary      `json:"summary"`
	// Warnings are the configuration warnings of the voice profiles the gates
	// loaded, each once, as a kapi.check/v2 report carries them. They never
	// change a gate's verdict or the run's.
	Warnings []check.Warning `json:"warnings,omitempty"`
	// Evaluation is what the whole run was evaluated against, assembled once
	// over every gate, as a kapi.check/v2 report carries it: the project and
	// its context revision, the build, the plugins any gate reached, and the
	// coverage of every analyzer the gates recorded. Nothing reads it to
	// decide a gate or the run.
	Evaluation *check.Evaluation `json:"evaluation,omitempty"`
	// covered are the project-relative files the terminology and checks
	// gates read, each once, in the order the run met them. The Stop hook
	// records them when it knows no better list of the files a turn edited.
	covered []string
	// limit is how many rows the text form lists before it prints the
	// summary form instead (check_summary.go). Zero lists every row.
	limit int
}

// FormatText renders the verify result as a human-readable summary,
// implementing output.TextFormatter.
func (o verifyOutput) FormatText(w io.Writer) error {
	if o.shipSummarized() {
		return o.formatSummary(w)
	}
	gs := o.writeGates(w)

	// The findings follow the gate roll-up rather than nesting inside it: one
	// aligned block per gate, so the gate column above stays a scannable list.
	for _, g := range o.Gates {
		writeGateFindings(w, g.Gate, g.Findings)
	}
	fmt.Fprintln(w)
	o.writeVerdict(w, gs)
	writeWarnings(w, o.Warnings)
	return nil
}

// writeGates writes the table of gates, one row each, and returns its styles.
func (o verifyOutput) writeGates(w io.Writer) *output.Styles {
	gates := output.NewTable(w).Accent(0).Headers("gate", "result", "findings", "content checked")
	gs := gates.Styles()
	for _, g := range o.Gates {
		result := gs.Success.Render("PASS")
		switch {
		case g.Verdict == check.VerdictDidNotRun && g.DidNotRunCause == check.CauseCheckerInvalid:
			result = gs.Error.Render("DID NOT RUN")
		case g.Verdict == check.VerdictDidNotRun:
			result = gs.Warn.Render("DID NOT RUN")
		case !g.Pass:
			result = gs.Error.Render("FAIL")
		}
		coverage := ""
		if g.Coverage != nil {
			coverage = fmt.Sprintf("%d file(s), %d block(s)", g.Coverage.Files, g.Coverage.Blocks)
			if g.Coverage.NotChecked > 0 {
				coverage += fmt.Sprintf(", %d not checked", g.Coverage.NotChecked)
			}
			if g.Coverage.NotGoverned > 0 {
				coverage += fmt.Sprintf(", %d not governed", g.Coverage.NotGoverned)
			}
		}
		gates.Rowf(gateDisplayName(g.Gate), result, len(g.Findings), coverage)
	}
	gates.Render()
	return gs
}

// writeGateFindings writes one gate's findings under its name.
func writeGateFindings(w io.Writer, gate string, findings []verifyFinding) {
	if len(findings) == 0 {
		return
	}
	fmt.Fprintln(w)
	output.Title(w, gateDisplayName(gate)+":")
	t := output.NewTable(w).Headers("outcome", "location", "message")
	s := t.Styles()
	for _, f := range findings {
		loc := termtext.Path(f.File)
		if f.Block != "" {
			if loc != "" {
				loc += ":"
			}
			loc += termtext.Plain(f.Block, 0)
		}
		if f.Locale != "" {
			if loc != "" {
				loc += " "
			}
			loc += "[" + termtext.Plain(f.Locale, 0) + "]"
		}
		t.Row(outcomeCell(s, f.Fails), s.Dim(loc), termtext.Plain(f.Message, 0))
		if f.Suggestion != "" {
			t.Row("", "", s.Muted.Render("↳ "+termtext.Plain(f.Suggestion, 0)))
		}
	}
	t.Render()
}

// writeVerdict writes the run's verdict line, and why it did not run.
func (o verifyOutput) writeVerdict(w io.Writer, gs *output.Styles) {
	verdict := gs.Success.Render("PASS")
	switch o.Verdict {
	case check.VerdictFailed:
		verdict = gs.Error.Render("FAIL")
	case check.VerdictDidNotRun:
		verdict = gs.Warn.Render("DID NOT RUN")
	}
	fmt.Fprintf(w, "%s: %d gate(s), %d passed, %d failed, %d did not run, %d finding(s) (%d failing, %d reported)\n",
		verdict, o.Summary.Gates, o.Summary.Passed, o.Summary.Failed, o.Summary.DidNotRun,
		o.Summary.Findings, o.Summary.Failing, o.Summary.Reporting)
	writePartOfSpeech(w, o.partOfSpeech())
	if o.Verdict == check.VerdictDidNotRun {
		// The causes share an exit code, so the sentence is what tells a broken
		// checker from a gate with nothing to check.
		writeDidNotRun(w, o.DidNotRunCause, o.didNotRunSummary())
		reasons := o.DidNotRun
		if output.Summarized(o.limit, len(reasons)) {
			reasons = reasons[:o.limit]
		}
		for _, reason := range reasons {
			fmt.Fprintf(w, "  did not run: %s\n", termtext.Plain(reason, 0))
		}
		if rest := len(o.DidNotRun) - len(reasons); rest > 0 {
			fmt.Fprintf(w, "  and %d more that did not run\n", rest)
		}
		if o.DidNotRunCause == check.CauseNothingToCheck {
			return
		}
	}
	files := o.noContent()
	limit := len(files)
	if output.Summarized(o.limit, limit) {
		limit = o.limit
	}
	writeNoContent(w, files, limit)
}

// noContent are the files any gate read and found no content in, each once.
func (o verifyOutput) noContent() []check.NoContentFile {
	var out []check.NoContentFile
	for _, g := range o.Gates {
		if g.Coverage == nil {
			continue
		}
		for _, f := range g.Coverage.NoContent {
			if !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	return out
}

// didNotRunSummary is the sentence a person reads for gates that did not run,
// the one a check report gives (check.Report.DidNotRunSummary).
func (o verifyOutput) didNotRunSummary() string {
	r := check.Report{DidNotRunCause: o.DidNotRunCause, Target: check.Target{NoContent: o.noContent()}}
	return r.DidNotRunSummary()
}

// outcomeCell renders what a finding does to a check: FAILS in the error
// style, REPORTS muted.
func outcomeCell(s *output.Styles, fails bool) string {
	if fails {
		return s.Error.Render("FAILS")
	}
	return s.Muted.Render("REPORTS")
}

// gateSelection records which gates the user asked to run. With no --gate, every
// gate runs (explicit is false). With at least one, only the named gates run and
// explicit is true, which turns a gate whose project binding is missing from a
// silent skip into a reported failure, so a CI user who named a gate learns it is
// misconfigured rather than seeing a false pass.
type gateSelection struct {
	voice    bool
	terms    bool
	checks   bool
	explicit bool
}

// gateFlagName is the flag that names which project gates to run. One flag
// takes gate names, in place of a boolean per gate, because the gate names
// collide with existing check flags (--voice is the style-similarity opt-in,
// --terms is the do-not-translate boolean elsewhere). A colliding selector
// would be unreadable from the help text.
const gateFlagName = "gate"

// selectableGates are the gate names --gate accepts, in the order they run.
var selectableGates = []string{gateVoice, gateTerms, gateChecks}

// gateDisplayNames maps a gate id to the label the human-readable output shows.
// The id is the contract: --gate takes it, the JSON result carries it, and a
// recipe key names it. A gate whose id reads as an abbreviation gets a label
// here rather than a rename, so a reader sees the repo's own vocabulary while
// every machine-readable surface keeps the byte-identical id.
var gateDisplayNames = map[string]string{
	gateChecks: "checks",
}

// gateDisplayName returns the label for a gate id in human-readable output, or
// the id itself when the label and the id are the same word.
func gateDisplayName(id string) string {
	if label, ok := gateDisplayNames[id]; ok {
		return label
	}
	return id
}

// CmdContext returns the command's context, or context.Background() when the
// command was invoked outside cobra's Execute (e.g. in unit tests) and has no
// context set. Format readers select on ctx.Done(), so a nil context panics.
func CmdContext(cmd Command) context.Context {
	if cmd != nil {
		if ctx := cmd.Context(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func resolveGateSelection(cmd Command) (gateSelection, error) {
	named, _ := cmd.Flags().GetStringSlice(gateFlagName)
	if len(named) == 0 {
		return gateSelection{voice: true, terms: true, checks: true}, nil
	}
	sel := gateSelection{explicit: true}
	for _, n := range named {
		switch strings.ToLower(strings.TrimSpace(n)) {
		case gateVoice:
			sel.voice = true
		case gateTerms:
			sel.terms = true
		case gateChecks:
			sel.checks = true
		default:
			return gateSelection{}, fmt.Errorf("unknown gate %q; pass one of: %s",
				n, strings.Join(selectableGates, ", "))
		}
	}
	return sel, nil
}

// RunVerify orchestrates the verify gates, emits the structured result, and
// maps the verdict to an exit code: 0 passed, 3 failed unless --no-fail, and 4
// did not run whatever the flags say.
func (a *App) RunVerify(cmd Command, args []string) error {
	out, err := a.computeVerify(cmd, args)
	if err != nil {
		return err
	}
	progressFrom(cmd.Context()).Done()
	out.limit = output.TextLimit(cmd)
	if err := output.Print(cmd, out); err != nil {
		return err
	}
	switch out.Verdict {
	case check.VerdictDidNotRun:
		// --no-fail governs what findings do to the exit code. A run that did not
		// run has none to read, and exit 0 would report it as clean.
		return fmt.Errorf("%w: %s (%s): %s", ErrCheckNotRun, out.didNotRunSummary(), out.DidNotRunCause, strings.Join(out.DidNotRun, "; "))
	case check.VerdictFailed:
		// Report mode: an assistant looping on verify reads `pass`/findings from the
		// output and fixes them, a not-yet-passing gate is expected feedback, not a
		// failure, so don't exit non-zero (which a shell or `set -e` treats as error).
		// CI gating omits --no-fail and gets the non-zero exit.
		if noFail, _ := cmd.Flags().GetBool("no-fail"); noFail {
			return nil
		}
		return ErrQualityGate
	}
	return nil
}

// computeVerify runs the selected gates and returns the structured result
// without printing or mapping to an exit code. Both `kapi check --ship` and the
// Claude Code stop hook (`kapi hook stop`) call this so they evaluate a project
// identically. The returned error is operational (no project, load failure);
// a failing gate is reported in verifyOutput.Pass, not as an error.
func (a *App) computeVerify(cmd Command, args []string) (verifyOutput, error) {
	a.InitRegistries()

	// The verify path threads cmd.Context() into ctx-aware content memory/terms lookups
	// (e.g. ResolveTermRules). When computeVerify runs outside cobra's
	// Execute, the Stop hook builds a fresh EnvCommand with the verify flags, and tests call
	// RunVerify directly, that context is nil, which panics deep in
	// database/sql and then deadlocks on the deferred store Close. Seed a real
	// context once here so every downstream cmd.Context() is non-nil.
	if cmd != nil && cmd.Context() == nil {
		cmd.SetContext(context.Background())
	}
	// Every gate derives its context from the command, so the ledger the
	// evaluation record reads its plugins from is attached there: a read any
	// gate makes under it, through any path, records the plugin it reached.
	if cmd != nil {
		cmd.SetContext(observePlugins(cmd.Context()))
	}

	projectPath, err := RequireProjectPath(cmd)
	if err != nil {
		// Operational error (no project) → exit 1, the cobra default.
		return verifyOutput{}, err
	}
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return verifyOutput{}, fmt.Errorf("load project: %w", err)
	}
	root := filepath.Dir(projectPath)
	// A gate run is where a silently-inert recipe field (automations:
	// without server:) is most misleading, surface it here and in status.
	a.WarnInertRecipeFields(cmd, proj)

	sel, err := resolveGateSelection(cmd)
	if err != nil {
		return verifyOutput{}, err
	}
	localeFilter, _ := cmd.Flags().GetString("locale")

	// The language the gates grade in: an explicit --source-lang, else the
	// project's declared source language, else the built-in default
	// (host/sourcelang.go). A gate that reads en-GB content as "en" holds it to
	// no vocabulary at all.
	sourceLang, _ := cmd.Flags().GetString(sourceLangFlag)
	a.SourceLang = ResolveSourceLocale(sourceLang, proj.Defaults.SourceLanguage)
	// And the encoding they read it in (host/encoding.go).
	a.ResolveEncoding(proj.Defaults.Encoding)

	left, err := a.leftOutOf(proj, root, args, localeFilter)
	if err != nil {
		return verifyOutput{}, err
	}
	var gates []verifyGateResult
	var covered []string
	// The warnings of every voice profile a gate loads, collected once for the
	// run however many gates and files load the same profile.
	warnings := &voiceWarnings{}
	// A run over the project's declared content skips the files no installed
	// reader opens and names them. A run over named files fails on such a file.
	var unread *UnreadSet
	if len(args) == 0 {
		unread = a.newUnreadSet()
	}

	// --- voice gate -------------------------------------------------------
	if sel.voice {
		PhaseProgress(cmd.Context(), "checking the voice", 0)
		gate, err := a.verifyVoice(cmd, proj, root, args, warnings, unread)
		if err != nil {
			return verifyOutput{}, err
		}
		switch {
		case gate != nil:
			gates = append(gates, *gate)
		case sel.explicit:
			// --voice was requested but the project binds no voice profile. Fail
			// loudly rather than skip, so the misconfiguration is visible.
			gates = append(gates, unboundGate(gateVoice, "voice bound at defaults.voice",
				"bind one under defaults.voice in kapi.yaml (`voice: {profile: <id>}`, the id `kapi voice profiles` lists)"))
		}
	}

	// --- terminology + checks gates ------------------------------------------
	if sel.terms || sel.checks {
		// Inspect source-only content and real source/target pairs, narrowed
		// to explicit files when the caller supplies them.
		units, err := a.resolveVerifyCheckUnits(cmd, proj, root, args, localeFilter)
		if err != nil {
			return verifyOutput{}, err
		}
		covered = coveredPaths(units)

		// The terminology gate runs where terms govern content: at the point
		// each unit sits at, for its language, whether the project default or a
		// profile binds them. With no governed unit in scope, a default run has
		// no terminology gate, and an explicitly requested one did not run.
		if sel.terms {
			PhaseProgress(cmd.Context(), "checking terminology", 0)
			termGate, governed, err := a.verifyTerminology(cmd, proj, units, unread)
			if err != nil {
				return verifyOutput{}, err
			}
			switch {
			case governed:
				gates = append(gates, termGate)
			case sel.explicit:
				ungoverned, err := a.ungovernedTermsGate(cmd, proj, root)
				if err != nil {
					return verifyOutput{}, err
				}
				gates = append(gates, ungoverned)
			}
		}
		if sel.checks {
			PhaseProgress(cmd.Context(), "running the bound checks", 0)
			checksGate, err := a.verifyChecks(cmd, proj, root, units, warnings, unread)
			if err != nil {
				return verifyOutput{}, err
			}
			gates = append(gates, checksGate)
		}
	}

	// --- staleness gate --------------------------------------------------
	// Part of the default gate set, and it carries no flag of its own: the
	// other gates are bars you set, and this one is a fact about provenance,
	// a target's stamp either matches the context governing its file or it
	// does not. A run that named specific gates gets only those.
	if !sel.explicit {
		units, err := a.resolveVerifyUnits(cmd, proj, root, args, localeFilter)
		if err != nil {
			return verifyOutput{}, err
		}
		PhaseProgress(cmd.Context(), "checking staleness", 0)
		staleGate, judged, err := a.verifyStaleness(cmd, proj, root, targetVerifyUnits(units), unread)
		if err != nil {
			return verifyOutput{}, err
		}
		if judged {
			gates = append(gates, staleGate)
		}
	}

	// --- ship gate (opt-in: the pre-release coverage bar) ----------------
	// By default the ship gate is *not* evaluated here, coverage is the job of
	// `kapi status`, and target drift is non-blocking. With --ship, a locale that
	// doesn't ship fails verify (exit 3), for a release/tag check. A project
	// without a ship gate has such locales too: outdated translations never ship
	// (convergence.LocaleCoverage.Shippable). A run that named specific gates
	// gets the ship gate only where the project declares one.
	if ship, _ := cmd.Flags().GetBool("ship"); ship && (proj.HasShipGates() || proj.HasSourceGate() || !sel.explicit) {
		shipUnits, err := a.resolveVerifyUnits(cmd, proj, root, args, localeFilter)
		if err != nil {
			return verifyOutput{}, err
		}
		if targets := targetVerifyUnits(shipUnits); proj.HasShipGates() || (!sel.explicit && len(targets) > 0) {
			PhaseProgress(cmd.Context(), "counting coverage", 0)
			shipGate, err := a.verifyShip(cmd, proj, root, targets, unread)
			if err != nil {
				return verifyOutput{}, err
			}
			holdForLeftOut(&shipGate, left)
			left = nil // the gate names them
			gates = append(gates, shipGate)
		}
		if proj.HasSourceGate() {
			// The source gate measures the source, so with no files named it
			// reads the project's source content directly rather than the
			// per-locale pairing: a monolingual project has a source to gate
			// even though it resolves no target unit. Named files carry their
			// source in shipUnits.
			srcUnits := shipUnits
			if len(args) == 0 {
				srcUnits, err = a.SourceUnitsFromProject(proj, root)
				if err != nil {
					return verifyOutput{}, fmt.Errorf("resolve source content: %w", err)
				}
			}
			PhaseProgress(cmd.Context(), "measuring the source", 0)
			srcGate, err := a.verifySourceGate(CmdContext(cmd), proj, root, srcUnits)
			if err != nil {
				return verifyOutput{}, err
			}
			gates = append(gates, srcGate)
		}
	}

	out := buildVerifyOutput(gates)
	out.covered = covered
	out.Warnings = check.MergeWarnings(warnings.merged(), unread.warnings(), leftOutWarnings(left))
	// After the verdict: the record reports what the run read, and nothing
	// above reads it.
	out.Evaluation = a.verifyEvaluation(CmdContext(cmd), cmd, out.Gates)
	unread.warn(a, cmd)
	return out, nil
}

// holdForLeftOut fails the ship gate for each translated file the project
// leaves out because it is in another language (leftOutTargets). The gate
// counts nothing in such a file, so its coverage says nothing about the
// language the project asks for there.
func holdForLeftOut(g *verifyGateResult, left []leftOutTarget) {
	for _, l := range left {
		g.Pass = false
		g.Findings = append(g.Findings, verifyFinding{
			Gate:    gateShip,
			File:    l.err.target,
			Locale:  string(l.err.asked),
			Fails:   true,
			Message: l.err.Error(),
		})
	}
}

// verifySourceGate evaluates the project's source-readiness gate over the
// author's content. It is the source-side counterpart of verifyShip: it gates
// the source (written→established), not the translations. Like the
// ship gate it is opt-in (--ship), source drift never blocks an ordinary build.
func (a *App) verifySourceGate(ctx context.Context, proj *project.KapiProject, root string, units []VerifyUnit) (verifyGateResult, error) {
	sc, err := a.computeSourceReadiness(ctx, proj, root, units)
	if err != nil {
		return verifyGateResult{}, err
	}
	g := verifyGateResult{Gate: gateSource, Pass: true}
	if !sc.Gated || sc.Shippable {
		return g, nil
	}
	g.Pass = false
	for _, sf := range sc.Pending {
		g.Findings = append(g.Findings, verifyFinding{
			Gate:       gateSource,
			Fails:      true,
			Message:    fmt.Sprintf("source %s readiness %d%% is below the required %d%%", model.StatusLabel(sf.State), int(sf.Actual), sf.Required),
			Suggestion: "run the source checks (e.g. voice/terminology) and resolve findings, or relax the source gate",
		})
	}
	return g, nil
}

// verifyShip fails for each locale that does not ship, by the verdict that
// `kapi status` shows (convergence.LocaleCoverage.Shippable), with a finding for
// each reason: an unmet threshold of its ship gate, and what withholds a locale
// with no ship gate as well.
//
// It runs the project's bound checks first, so the ship gate answers the same
// guardrail question the checks gate in this very command answers: one invocation
// reporting `checks FAIL` beside `ship PASS` over one tree is a contradiction
// needing no second command to see (#2024).
func (a *App) verifyShip(cmd Command, proj *project.KapiProject, root string, units []VerifyUnit, unread *UnreadSet) (verifyGateResult, error) {
	ctx := CmdContext(cmd)
	excl, err := a.loopCheckExclusions(ctx, cmd, proj, root, units, unread)
	if err != nil {
		return verifyGateResult{}, err
	}
	cov, err := a.shipCoverage(ctx, proj, root, units, excl, unread)
	if err != nil {
		return verifyGateResult{}, err
	}
	g := verifyGateResult{Gate: gateShip, Pass: true}
	for _, lc := range cov {
		scope := lc.Locale
		if lc.Collection != "" {
			scope = lc.Locale + "/" + lc.Collection
		}
		// A translation made by hand beside an earlier source can still be right.
		// The finding is reported and fails nothing.
		if lc.OriginalChanged > 0 {
			g.Findings = append(g.Findings, verifyFinding{
				Gate:       gateShip,
				Locale:     lc.Locale,
				Message:    scope + ": " + originalChangedText(lc.OriginalChanged),
				Suggestion: "check these translations against the new source (kapi status --review)",
			})
		}
		if lc.Shippable {
			continue
		}
		g.Pass = false
		// A failing guardrail fails the gate whether or not the scope declared
		// one, for the reason the stale finding below gives: a coverage
		// threshold is a bar on how much is done, and this says some of what is
		// done is wrong.
		if lc.FailingChecks > 0 {
			g.Findings = append(g.Findings, verifyFinding{
				Gate:   gateShip,
				Locale: lc.Locale,
				Fails:  true,
				Message: fmt.Sprintf("%s: %d block(s) fail the project's bound checks",
					scope, lc.FailingChecks),
				Suggestion: "fix the findings the checks gate lists for this locale, then re-run",
			})
		}
		// Stale pairings fail the gate whether or not the scope declared one.
		// A coverage threshold is a bar on how much is done; this is a statement
		// that some of what is done describes source the project has rewritten,
		// and no bar makes that shippable.
		if lc.Stale > 0 {
			g.Findings = append(g.Findings, verifyFinding{
				Gate:   gateShip,
				Locale: lc.Locale,
				Fails:  true,
				Message: fmt.Sprintf("%s: %d block(s) stale, so the source reads differently now than when the translation was made",
					scope, lc.Stale),
				Suggestion: "re-review the stale blocks (kapi status --review) or retranslate them",
			})
		}
		if lc.RejectedAwaitingDraft > 0 {
			g.Findings = append(g.Findings, verifyFinding{
				Gate:   gateShip,
				Locale: lc.Locale,
				Fails:  true,
				Message: fmt.Sprintf("%s: %d block(s) still have a translation that was rejected in review",
					scope, lc.RejectedAwaitingDraft),
				Suggestion: "run kapi up, which drafts them again",
			})
		}
		if lc.RejectedLeftForPerson > 0 {
			g.Findings = append(g.Findings, verifyFinding{
				Gate:   gateShip,
				Locale: lc.Locale,
				Fails:  true,
				Message: fmt.Sprintf("%s: %d block(s) had %d drafts rejected in review, and wait for a translation by a person",
					scope, lc.RejectedLeftForPerson, tool.MaxRejections),
				Suggestion: "write these translations (kapi status --review)",
			})
		}
		// A file with a text its source no longer holds fails the gate too: every
		// unit in it can be approved, and it is not a translation of the document.
		if lc.OutdatedFiles > 0 {
			g.Findings = append(g.Findings, verifyFinding{
				Gate:   gateShip,
				Locale: lc.Locale,
				Fails:  true,
				Message: fmt.Sprintf("%s: %d translated file(s) contain a block the source no longer has, or contain its blocks in another order",
					scope, lc.OutdatedFiles),
				Suggestion: "run kapi up, which writes them from the source again",
			})
		}
		// A unit the terms govern with no terminology result fails the gate on
		// the same footing: nothing checked whether its wording follows them.
		if lc.TermsNotChecked > 0 {
			g.Findings = append(g.Findings, verifyFinding{
				Gate:   gateShip,
				Locale: lc.Locale,
				Fails:  true,
				Message: fmt.Sprintf("%s: %d block(s) have no terminology result, because terms govern them and their targets could not be read to check",
					scope, lc.TermsNotChecked),
				Suggestion: "write these targets in a format kapi can read back, so their terminology can be checked",
			})
		}
		for _, sf := range lc.Pending {
			g.Findings = append(g.Findings, verifyFinding{
				Gate:       gateShip,
				Locale:     lc.Locale,
				Fails:      true,
				Message:    fmt.Sprintf("%s: %s coverage %d%% is below the required %d%%", scope, model.StatusLabel(sf.State), int(sf.Actual), sf.Required),
				Suggestion: "translate or review more content for this locale, or relax its ship gate",
			})
		}
	}
	skipped, readNothing := unread.unitsSkipped(root, units)
	unread.settle(&g, skipped, readNothing)
	return g, nil
}

// buildVerifyOutput aggregates per-gate results into the final structured
// output, computing the overall pass/fail and summary counts.
func buildVerifyOutput(gates []verifyGateResult) verifyOutput {
	out := verifyOutput{Gates: gates}
	out.Summary.Gates = len(gates)
	for i := range out.Gates {
		sortFindings(out.Gates[i].Findings)
		decideGate(&out.Gates[i])
	}
	for _, g := range out.Gates {
		switch g.Verdict {
		case check.VerdictPassed:
			out.Summary.Passed++
		case check.VerdictFailed:
			out.Summary.Failed++
		case check.VerdictDidNotRun:
			out.Summary.DidNotRun++
		}
		for _, f := range g.Findings {
			out.Summary.Findings++
			if f.Fails {
				out.Summary.Failing++
			} else {
				out.Summary.Reporting++
			}
		}
	}
	if out.Gates == nil {
		out.Gates = []verifyGateResult{}
	}
	decideVerifyOutput(&out)
	return out
}

// decideGate settles one gate's verdict. A gate that measured content (it
// reports coverage or analyzer runs) is judged by check.Report.Decide, the rule
// every kapi.check/v2 report follows: a missed canary makes it did_not_run, a
// failure fails it, and no blocks, or no analyzer that showed it can fail,
// leaves it did_not_run. A gate that measures something other than content
// (ship coverage, source readiness, staleness) keeps its pass or fail. A gate
// that already says it did not run keeps that.
func decideGate(g *verifyGateResult) {
	switch {
	case g.Verdict == check.VerdictDidNotRun:
	case g.Coverage == nil && g.Execution == nil:
		g.Verdict = check.VerdictFailed
		if g.Pass {
			g.Verdict = check.VerdictPassed
		}
	default:
		r := check.Report{Execution: g.Execution, Target: check.Target{Blocks: 1}}
		if g.Coverage != nil {
			r.Target.Blocks, r.Target.NoContent = g.Coverage.Blocks, g.Coverage.NoContent
		}
		if !g.Pass {
			// A gate that failed counts as one failing finding in the report
			// Decide judges.
			r.Findings = []check.Diagnostic{{Rule: g.Gate, Fails: true}}
		}
		r.Decide()
		g.Verdict, g.DidNotRun, g.DidNotRunCause = r.Verdict, r.DidNotRun, r.DidNotRunCause
	}
	g.Pass = g.Verdict == check.VerdictPassed
}

// decideVerifyOutput settles the run's verdict from its gates, in the order
// Decide uses for one report: a missed canary in any gate makes the run
// did_not_run, then any failed gate fails it, then any gate that did not run,
// or no gate at all, leaves it did_not_run.
func decideVerifyOutput(out *verifyOutput) {
	var invalid, notRun []string
	cause := ""
	for _, g := range out.Gates {
		if g.Verdict != check.VerdictDidNotRun {
			continue
		}
		for _, reason := range g.DidNotRun {
			if g.DidNotRunCause == check.CauseCheckerInvalid {
				invalid = append(invalid, g.Gate+": "+reason)
			} else {
				notRun = append(notRun, g.Gate+": "+reason)
			}
		}
		if cause == "" || g.DidNotRunCause == check.CauseContentNotChecked {
			cause = g.DidNotRunCause
		}
	}
	switch {
	case len(invalid) > 0:
		out.Verdict, out.DidNotRunCause, out.DidNotRun = check.VerdictDidNotRun, check.CauseCheckerInvalid, invalid
	case out.Summary.Failed > 0:
		out.Verdict, out.DidNotRunCause, out.DidNotRun = check.VerdictFailed, "", nil
	case out.Summary.DidNotRun > 0:
		out.Verdict, out.DidNotRunCause, out.DidNotRun = check.VerdictDidNotRun, cause, notRun
	case len(out.Gates) == 0:
		out.Verdict, out.DidNotRunCause, out.DidNotRun = check.VerdictDidNotRun, check.CauseNothingToCheck, []string{"no gate ran"}
	default:
		out.Verdict, out.DidNotRunCause, out.DidNotRun = check.VerdictPassed, "", nil
	}
	out.Pass = out.Verdict == check.VerdictPassed
}

// addExecution folds analyzer runs recorded for a gate into its result.
func (g *verifyGateResult) addExecution(e *checkExecution) {
	if len(e.Analyzers) == 0 && len(e.TermMatching) == 0 {
		return
	}
	rules := e.grammar.partOfSpeechRules()
	if g.Execution == nil {
		g.Execution = &check.Execution{Analyzers: []check.AnalyzerExecution{}}
	}
	g.Execution.Analyzers = append(g.Execution.Analyzers, e.Analyzers...)
	g.Execution.Timings.AnalyzersMS += e.Timings.AnalyzersMS
	if rules != nil {
		g.Execution.PartOfSpeech = rules
	}
	for _, m := range e.TermMatching {
		g.Execution.TermMatching = check.MergeTermMatching(g.Execution.TermMatching, m)
	}
}

// unboundGate returns the result for a gate the user explicitly named whose
// required project binding is missing. The gate has nothing to check, so it did
// not run: a CI user learns the gate is misconfigured instead of seeing a false
// pass, and --no-fail does not turn that into exit 0.
//
// missing names what the project lacks, and fix is how to give it one.
func unboundGate(gate, missing, fix string) verifyGateResult {
	flag := "--" + gateFlagName + " " + gate
	return verifyGateResult{
		Gate:           gate,
		Pass:           false,
		Verdict:        check.VerdictDidNotRun,
		DidNotRunCause: check.CauseContentNotChecked,
		DidNotRun:      []string{fmt.Sprintf("%s was requested but the project has no %s", flag, missing)},
		Findings: []verifyFinding{{
			Gate:       gate,
			Fails:      true,
			Message:    fmt.Sprintf("%s gate was requested with %s but the project has no %s, so there is nothing to check", gate, flag, missing),
			Suggestion: fmt.Sprintf("%s, or drop %s to skip this gate", fix, flag),
		}},
	}
}

// ungovernedTermsGate is the result for an explicitly requested terminology gate
// when no unit in scope sits where terms govern it for its language. A project
// that binds terms nowhere reports the missing binding. One that binds them
// somewhere reports where, and that they govern none of the content the run
// covered. Either way the gate did not run.
func (a *App) ungovernedTermsGate(cmd Command, proj *project.KapiProject, root string) (verifyGateResult, error) {
	bound, err := a.termsBindings(cmd, proj, root)
	if err != nil {
		return verifyGateResult{}, err
	}
	if len(bound) == 0 {
		return unboundGate(gateTerms, "terms",
			"read a terms file into the project with `kapi store import <dir>`, add terms with `kapi terms import`, or declare term_rules in kapi.yaml"), nil
	}
	flag := "--" + gateFlagName + " " + gateTerms
	where := strings.Join(bound, ", ")
	return verifyGateResult{
		Gate:           gateTerms,
		Pass:           false,
		Verdict:        check.VerdictDidNotRun,
		DidNotRunCause: check.CauseNothingToCheck,
		DidNotRun:      []string{fmt.Sprintf("%s was requested, and the terms from %s govern none of the content in scope", flag, where)},
		Findings: []verifyFinding{{
			Gate:       gateTerms,
			Fails:      true,
			Message:    fmt.Sprintf("%s gate was requested with %s, and no content in scope is at a point where terms govern its language (terms come from %s)", gateTerms, flag, where),
			Suggestion: "give the content a channel whose profile binds terms, or add terms for the language it is in",
		}},
	}, nil
}

// termsBindings names the places the recipe binds terms: the project default
// when terms resolve there, each profile whose own terms resolve, and the
// recipe's own term_rules.
func (a *App) termsBindings(cmd Command, proj *project.KapiProject, root string) ([]string, error) {
	var bound []string
	atDefault, err := a.projectTermsBound(cmd)
	if err != nil {
		return nil, err
	}
	if atDefault {
		bound = append(bound, "the project default")
	}
	for _, name := range slices.Sorted(maps.Keys(proj.Profiles)) {
		rc, err := proj.ResolveGovernanceFor(project.GovernancePoint{Profile: name})
		if err != nil {
			return nil, err
		}
		if rc.TermStore != "" {
			bound = append(bound, "profiles."+name)
		}
	}
	declared, err := declaredTermRules(proj, root)
	if err != nil {
		return nil, err
	}
	if where := declaredTermRulesWhere(declared); where != "" {
		bound = append(bound, where)
	}
	return bound, nil
}

// projectTermsBound reports whether terms are bound at the project's default
// point: a --termstore flag, or concepts in the project's own store. It mirrors
// the resolution the gate itself uses (ResolveTermsStore), so "bound" means the
// same thing here and there.
//
// The project store is a row question: its vocabulary tables exist from the
// store's first open, so their presence says nothing and "bound" can only mean
// the store holds a concept. Otherwise every project would report a terminology
// binding it does not have, and the gate would never be able to say there is
// nothing to check.
func (a *App) projectTermsBound(cmd Command) (bool, error) {
	sel, err := a.ResolveTermsStore(cmd, project.GovernancePoint{})
	if err != nil {
		return false, err
	}
	if sel.Path != "" {
		return true, nil
	}
	if !sel.InProject() {
		return false, nil
	}
	ctx := CmdContext(cmd)
	db, err := a.ProjectDB(ctx, sel.Root)
	if err != nil {
		return false, err
	}
	return db.HasTerms(ctx)
}

// --- voice gate -------------------------------------------------------------

// verifyVoice scores the source-language content against the project's bound
// voice profile. Returns nil (no gate) when the project binds no voice
// profile, the gate only runs when there is something to check. Reuses the
// voice check path (NewVoiceVocabCheckTool + CalculateScore).
func (a *App) verifyVoice(cmd Command, proj *project.KapiProject, root string, args []string, warnings *voiceWarnings, unread *UnreadSet) (*verifyGateResult, error) {
	// The voice is resolved per file, at the point that file sits at, so a gate
	// over a governed project scores each file against the vocabulary in force
	// there. A project binding no voice anywhere resolves none for any file and
	// contributes no gate.
	voice, err := a.newCheckVoice(cmd, warnings)
	if err != nil {
		return nil, err
	}
	defer voice.close()

	// Source files to score: explicit args, else the project's source content.
	files, err := a.voiceSourceFiles(proj, root, args)
	if err != nil {
		return nil, err
	}

	gate := verifyGateResult{Gate: gateVoice, Pass: true, Findings: []verifyFinding{}, Coverage: &verifyCoverage{}}
	execution := newCheckExecution()
	ctx := CmdContext(cmd)

	// The vocabulary decided for the project, enforced beside the profile's lists
	// and resolved at the same point the profile is.
	terminology, err := a.newCheckTerms(CmdContext(cmd), cmd)
	if err != nil {
		return nil, err
	}

	// What each file IS to this project, the format it declares and the reader
	// config it declares for it, resolved the way the file checkset resolves it.
	// A gate that reads a document differently from the loop is not gating the
	// loop: it scores blocks the convergence never extracts.
	formats, err := a.newCheckFormats(cmd)
	if err != nil {
		return nil, err
	}
	recipe, _ := ResolveProjectPath(cmd)
	grammar, err := grammarCheckFor(cmd, recipe, a.SourceLocale(), voice, terminology)
	if err != nil {
		return nil, err
	}
	defer grammar.close()

	// byLanguage is set when a voice sets patterns for a language, which the
	// translations are held to after the sources.
	governed, byLanguage := false, false
	// The governed files this machine has no reader for. A voice profile can
	// govern a collection whose format comes from a plugin, so a gate over the
	// project scores what it can read and names the rest. A gate over named
	// files fails on such a file instead.
	var skipped []string
	var allFindings []coreprofile.VoiceFinding
	for _, f := range files {
		// A file's comments may sit at a point of their own, with a voice of
		// their own, so a file is scored when either of its points binds one.
		g, gerr := a.governFile(ctx, voice, terminology, f, atPoint{})
		if gerr != nil {
			return nil, gerr
		}
		if g.content.profile == nil && g.comments.profile == nil {
			continue
		}
		fmtName, fmtCfg := formats.forFile(a, f)
		var blocks []*model.Block
		var rerr error
		if p, ok := a.commentLayerFor(ctx, f, fmtName); ok {
			// The voice governs a comment layer the way it governs any content.
			var layer *commentLayer
			locate := func(src []byte) (*commentLayer, error) { return locateComments(f, src, p, formats.directivesFor(f)) }
			if layer, rerr = a.readCommentLayerIn(ctx, root, nil, f, nil, locate); layer != nil {
				blocks = layer.blocks
			}
		} else if formats.commentsOnly(f) {
			// A file declared for its comments alone is scored on those comments.
			var layer *commentLayer
			if layer, rerr = a.readDeclaredComments(ctx, f, fmtName, checkRunOptions{formats: formats}); layer != nil {
				blocks = layer.blocks
			}
		} else {
			blocks, rerr = a.readBlocksAs(ctx, root, f, fmtName, fmtCfg, a.SourceLocale())
			if rerr == nil {
				// Comments the recipe declares beside the reader's blocks are
				// governed the same way.
				var layer *commentLayer
				if layer, rerr = a.readDeclaredComments(ctx, f, fmtName, checkRunOptions{formats: formats}); layer != nil {
					blocks = append(blocks, layer.blocks...)
				}
			}
		}
		// Findings name the file the way `kapi check` does, relative to the
		// project, with the block, so one location format reads the same in a
		// terminal, a CI log and a recording, and none of them carries the
		// machine's directory layout.
		display := f
		if rel, ok := projectRelPath(root, f); ok {
			display = rel
		}
		if rerr != nil {
			if unread.Skip(rerr, display, fmtName) {
				skipped = append(skipped, display)
				continue
			}
			return nil, fmt.Errorf("voice: read %s: %w", termtext.Path(f), rerr)
		}
		// Set only once a file has been read, so a gate that read nothing is
		// never reported as one that scored content.
		governed = true
		gate.Coverage.read(ctx, f, display, blocks, a.readsCommentsAlone(ctx, f, fmtName, formats.commentsOnly(f)))
		for _, group := range (checkRunOptions{}).govern(g).pointGroups(blocks, blocks) {
			if group.at.profile == nil {
				continue
			}
			// The voice's rules, a starter pack's terms, and the word rules the
			// terms bound at the point impose on the source. The terms gate
			// judges a translated file's target, so the source's own wording is
			// held to its word rules here.
			voice := group.at.profile
			byLanguage = byLanguage || hasLocalePatterns(voice)
			vocab := coretools.NewVoiceVocabCheckTool(voice, group.at.terms).InSourceLocale(model.LocaleID(a.SourceLocale())).
				ByPartOfSpeech(grammar.comparesPartOfSpeech())
			gate.Coverage.Blocks += contentBlockCount(group.blocks)
			start, before := time.Now(), len(gate.Findings)
			found, verr := wordRuleFindings(ctx, vocab, grammar, group.blocks, g.wording)
			if verr != nil {
				return nil, fmt.Errorf("voice: %s: %w", termtext.Path(f), verr)
			}
			execution.partOfSpeechAt(grammar, atPoint{terms: group.at.terms, profile: voice})
			for i, b := range group.blocks {
				findings, _ := coreprofile.ForSource(found[i], b, model.LocaleID(a.SourceLocale()))
				for _, fd := range findings {
					finding := voiceFindingToVerify(display, blockKey(b), fd)
					finding.Point = clonePoint(group.at.point)
					gate.Findings = append(gate.Findings, finding)
				}
				allFindings = append(allFindings, findings...)
			}
			// The profile's document-scope rules, its required patterns, are judged
			// once over the file and reported against it with no block, the way the
			// file checkset reports them. They score beside the per-block findings:
			// a rule the profile counts is a rule the ship gate applies.
			docFindings := coreprofile.DocumentFindings(voice, documentText(group.doc))
			for _, fd := range docFindings {
				finding := voiceFindingToVerify(display, "", fd)
				finding.Point = clonePoint(group.at.point)
				gate.Findings = append(gate.Findings, finding)
			}
			allFindings = append(allFindings, docFindings...)
			canary, cerr := terminology.voiceCanary(ctx, vocab, voice, group.at.terms, model.LocaleID(a.SourceLocale()))
			if cerr != nil {
				return nil, fmt.Errorf("voice: %s: %w", termtext.Path(f), cerr)
			}
			mark := execution.analyzerCount()
			execution.completed("voice.rules", display, len(gate.Findings)-before, start, canary, false)
			if group.apart {
				execution.pointAnalyzers(mark, group.at.point)
			}
		}
	}
	if byLanguage {
		found, terr := a.verifyTranslationVoice(cmd, proj, root, args, voice, execution, unread)
		if terr != nil {
			return nil, terr
		}
		gate.Findings = append(gate.Findings, found...)
		gate.Pass = !slices.ContainsFunc(found, func(f verifyFinding) bool { return f.Fails })
	}
	gate.addExecution(execution)

	if !governed {
		if len(skipped) > 0 {
			// A voice governs content here and none of it could be read, so the
			// gate did not run. Leaving it out would read as a project that binds
			// no voice.
			unread.settle(&gate, skipped, true)
			return &gate, nil
		}
		// Nothing bound a voice at any of these files, there is no gate to
		// report, which is what lets --voice say the binding is missing.
		return nil, nil
	}

	// The gate fails on a failing finding. The compliance score is a reported
	// metric and gates nothing.
	for _, f := range allFindings {
		if f.Fails && !f.Suggested {
			gate.Pass = false
			break
		}
	}
	return &gate, nil
}

// runVoiceVocabOnBlock runs the voice vocabulary check tool over a single block and
// returns the findings it recorded on the block's annotation/properties.
//
// Both failure modes are RETURNED rather than folded into "no findings". The
// caller feeds these into coreprofile.CalculateScore, where a checker that
// errored on every block would otherwise yield an empty finding set, a
// perfect score and `voice: PASS`. It shares RunCheckTool's driver, so the two
// handle errors the same way.
func runVoiceVocabOnBlock(ctx context.Context, vocab *coretools.VoiceVocabCheckTool, b *model.Block) ([]coreprofile.VoiceFinding, error) {
	if err := RunCheckTool(ctx, vocab, b); err != nil {
		return nil, err
	}
	if ann, ok := model.AnnoAs[*coreprofile.VoiceAnnotation](b, "voice"); ok {
		return ann.Findings, nil
	}
	if raw := b.Properties["voice-vocab-findings"]; raw != "" {
		var fs []coreprofile.VoiceFinding
		if err := json.Unmarshal([]byte(raw), &fs); err != nil {
			return nil, fmt.Errorf("decode voice vocabulary findings for %q: %w", blockKey(b), err)
		}
		return fs, nil
	}
	return nil, nil
}

// coveredPaths lists the files a run's units name, each once, in order.
func coveredPaths(units []VerifyUnit) []string {
	seen := map[string]bool{}
	var out []string
	for _, u := range units {
		if u.DisplayPath == "" || seen[u.DisplayPath] {
			continue
		}
		seen[u.DisplayPath] = true
		out = append(out, u.DisplayPath)
	}
	return out
}

// voiceFindingToVerify renders a voice or terminology finding for the gate
// report. Its rule id is the one `kapi check` reports: a word rule under the
// terms family ("terms.vocabulary"), every other voice rule under voice.
func voiceFindingToVerify(file, block string, f coreprofile.VoiceFinding) verifyFinding {
	family := "voice"
	if f.Category == string(coreprofile.DimensionVocabulary) {
		family = "terms"
	}
	return verifyFinding{
		Gate:       gateVoice,
		File:       file,
		Block:      block,
		Rule:       check.RuleID(family, f.Category),
		Quote:      f.OriginalText,
		Fails:      f.Fails && !f.Suggested,
		Message:    f.Message,
		Suggestion: f.Suggestion,
	}
}

// voiceSourceFiles returns the source files the voice gate should score.
func (a *App) voiceSourceFiles(proj *project.KapiProject, root string, args []string) ([]string, error) {
	if len(args) > 0 {
		return resolveFiles(args)
	}
	files, err := a.projectSourceFiles(proj, root)
	if err != nil {
		return nil, err
	}
	return files, nil
}

// projectSourceFiles resolves every source file declared by the project's
// content items (the source-side glob, with {lang} expansion not applied, the
// content path is the source).
func (a *App) projectSourceFiles(proj *project.KapiProject, root string) ([]string, error) {
	ctx := project.NewProjectContext(proj, filepath.Join(root, "x.kapi"))
	resolved, err := ctx.ResolveContent(a.FormatReg)
	if err != nil {
		return nil, err
	}
	return sourcePaths(resolved), nil
}

// sourcePaths is the path of each resolved file, once, in resolution order.
func sourcePaths(resolved []project.ResolvedFile) []string {
	var files []string
	seen := map[string]bool{}
	for _, rf := range resolved {
		if seen[rf.Path] {
			continue
		}
		seen[rf.Path] = true
		files = append(files, rf.Path)
	}
	return files
}

// --- verify units (source/target pairing) ----------------------------------

// VerifyUnit is a source file, optionally paired with a target file for a locale.
// An empty TargetPath identifies source-only content.
// The rule-based and terminology gates read the source file for source text
// and the target file for translated text, then pair blocks by name.
type VerifyUnit struct {
	SourcePath string
	TargetPath string
	Locale     string
	// collection is the parent content-collection name (empty for a bare
	// content entry). Ship-gate rules resolve against (collection, locale).
	Collection string
	// displayPath is the path reported in findings (the target file, relative
	// to the project root when possible).
	DisplayPath string

	// ProjectRoot is the directory the recipe resolved this unit from, set for
	// units that came from a project (UnitsFromProject). It is what lets a read
	// find the edition the workspace home keeps when the target file is absent
	// (host/workhome.go); a unit assembled from bare paths has no project and
	// leaves it empty.
	ProjectRoot string

	// SourceFormat/SourceConfig and TargetFormat/TargetConfig are the reader
	// binding the recipe declares for this unit's two files: the format name
	// (empty = detect by extension) and the merged reader config,
	// `defaults.formats[<format>].config` overlaid by the content item's own
	// `format.config`, item wins per key.
	//
	// Measurement must read a file the way the run that produced it read it.
	// Reader config decides which text a reader emits: a markdown reader with
	// `translate_front_matter` emits the title and description as units, and
	// without it they are configuration. A coverage path blind to the config
	// would count a different set of units than the flow produced.
	SourceFormat string
	SourceConfig map[string]any
	TargetFormat string
	TargetConfig map[string]any

	// Comments says the recipe declares the source file's comments as content
	// (`comments: true`). The source checks read them beside the reader's
	// blocks, through the comment provider the file's format supplies.
	Comments bool
	// OnlyComments narrows a source unit to those comments, and readSource reads
	// no value for it. It stands for a file whose reader blocks the bilingual
	// units already check, or a file declared for its comments alone.
	OnlyComments bool
	// Directives are the comment directives in force for the source file, set
	// aside wherever its comments are read.
	Directives []string
}

// readSource reads the unit's source file under its declared reader binding. A
// unit narrowed to its comments has no value to read.
func (a *App) readSource(ctx context.Context, u VerifyUnit) ([]*model.Block, error) {
	if u.OnlyComments {
		return nil, nil
	}
	name, cfg := a.unitFormat(u.SourceFormat, u.SourceConfig)
	return a.readBlocksAs(ctx, u.ProjectRoot, u.SourcePath, name, cfg, a.SourceLocale())
}

// readTarget reads the unit's target file under its declared reader binding.
func (a *App) readTarget(ctx context.Context, u VerifyUnit) ([]*model.Block, error) {
	name, cfg := a.unitFormat(u.TargetFormat, u.TargetConfig)
	return a.readTargetAs(ctx, u.ProjectRoot, u.TargetPath, name, cfg, a.SourceLocale(), model.LocaleID(u.Locale))
}

// unitFormat resolves the reader binding to read one of a unit's files under.
// The app-wide --format override names one format for everything the caller
// passed, so it displaces the recipe's binding entirely, config included,
// since a config belongs to the format it was declared for.
func (a *App) unitFormat(name string, cfg map[string]any) (string, map[string]any) {
	if a.FormatFlag != "" {
		return a.FormatFlag, nil
	}
	return name, cfg
}

// unitFormatBinding resolves the source- and target-side reader bindings for one
// resolved content file.
//
// The target carries the source's binding because the target is written by the
// source's writer: `merge --materialize` resolves the output format from the
// source item, so the file on disk is in that format whatever its path suggests.
// A target whose extension differs is the exception: a source read from `.po`
// and delivered as a compiled `.mo`, which is write-only through the pipeline.
// There the target is detected instead, so bilingualBlocks reaches its
// file-presence fallback rather than handing binary to a text reader. Two
// extensions the source's format both claims (a PO template, messages.pot,
// translated into po/fr.po) name one format, which reg says; a nil reg
// compares the extensions alone.
func unitFormatBinding(reg *registry.FormatRegistry, proj *project.KapiProject, rf project.ResolvedFile, targetPath string) (srcFormat string, srcCfg map[string]any, tgtFormat string, tgtCfg map[string]any) {
	srcFormat = rf.Format
	srcCfg = mergedFormatConfig(proj, srcFormat, rf.Item)
	if !sameFormatExtension(reg, srcFormat, filepath.Ext(rf.Path), filepath.Ext(targetPath)) {
		return srcFormat, srcCfg, "", nil
	}
	return srcFormat, srcCfg, srcFormat, srcCfg
}

// sameFormatExtension reports whether a file with extension a and one with
// extension b are both files of format name: the same extension, or two the
// format registers.
func sameFormatExtension(reg *registry.FormatRegistry, name, a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	if reg == nil || a == "" || b == "" {
		return false
	}
	info := reg.FormatInfo(registry.FormatID(preset.ParseFormatRef(name).RegistryName()))
	if info == nil {
		return false
	}
	claims := func(ext string) bool {
		return slices.ContainsFunc(info.Extensions, func(e string) bool { return strings.EqualFold(e, ext) })
	}
	return claims(a) && claims(b)
}

// resolveVerifyUnits expands project targets, or resolves explicit source and
// target files. Target-side callers exclude units with no TargetPath.
func (a *App) resolveVerifyUnits(cmd Command, proj *project.KapiProject, root string, args []string, localeFilter string) ([]VerifyUnit, error) {
	if len(args) > 0 {
		return a.unitsFromArgs(proj, root, args, localeFilter)
	}
	return a.UnitsFromProject(proj, root, localeFilter)
}

// UnitsFromProject expands every content item against the project's target
// languages, pairing each source file with its derived target file per locale.
func (a *App) UnitsFromProject(proj *project.KapiProject, root string, localeFilter string) ([]VerifyUnit, error) {
	// Context navigation and the review pane open an App with no registry.
	a.InitRegistries()
	if a.FormatReg == nil {
		return nil, errors.New("read the project's files: no format is registered")
	}
	ctx := project.NewProjectContext(proj, filepath.Join(root, "x.kapi"))
	resolved, err := ctx.ResolveContent(a.FormatReg)
	if err != nil {
		return nil, err
	}
	return a.unitsOf(proj, root, resolved, localeFilter), nil
}

// unitsOf is UnitsFromProject over the content the caller resolved.
func (a *App) unitsOf(proj *project.KapiProject, root string, resolved []project.ResolvedFile, localeFilter string) []VerifyUnit {
	var units []VerifyUnit
	for _, rf := range resolved {
		units = append(units, a.unitsOfFile(proj, root, rf, localeFilter)...)
	}
	return units
}

// unitsOfFile pairs one source file the recipe resolved with its target file
// in each language its item declares, or in localeFilter alone when it is set.
func (a *App) unitsOfFile(proj *project.KapiProject, root string, rf project.ResolvedFile, localeFilter string) []VerifyUnit {
	// A file read for its comments alone has no target to pair it with.
	if rf.Item == nil || rf.Item.Target == "" || rf.CommentsOnly() {
		return nil
	}
	return a.unitsOfFileIn(proj, root, rf, rf.Item.ResolvedTargetLanguages(nil, proj.Defaults), localeFilter)
}

// unitsOfFileIn is unitsOfFile over the given languages, each paired with the
// file the item's target names for it.
func (a *App) unitsOfFileIn(proj *project.KapiProject, root string, rf project.ResolvedFile, locales []model.LocaleID, localeFilter string) []VerifyUnit {
	if rf.Item == nil || rf.Item.Target == "" || rf.CommentsOnly() {
		return nil
	}
	var units []VerifyUnit
	languages := a.targetLanguagesOf(proj, root, rf)
	for _, loc := range locales {
		if localeFilter != "" && string(loc) != localeFilter {
			continue
		}
		targetPath := expandTargetTemplate(rf.Item.Path, rf.Item.Base, rf.Item.Target, rf.Relative, string(loc), root, proj.Defaults.LocaleFormat)
		if targetPath == "" {
			continue // a name the template cannot hold safely has no target
		}
		if languages.refuse(targetPath, loc) != nil {
			continue // named by unsafeTargetWarnings
		}
		rel, relErr := filepath.Rel(root, targetPath)
		if relErr != nil {
			rel = targetPath
		}
		// Inside a convergence run the pass's own output is a draft, not a
		// delivery: grade the draft where one exists, the delivered file
		// where none does (host/convergedrafts.go). DisplayPath keeps naming
		// the destination, which is what a reader is being told about.
		targetPath = a.draftedTargetPath(string(loc), targetPath)
		srcFormat, srcCfg, tgtFormat, tgtCfg := unitFormatBinding(a.FormatReg, proj, rf, targetPath)
		units = append(units, VerifyUnit{
			SourcePath:   rf.Path,
			TargetPath:   targetPath,
			Locale:       string(loc),
			Collection:   rf.Collection,
			DisplayPath:  rel,
			ProjectRoot:  root,
			SourceFormat: srcFormat,
			SourceConfig: srcCfg,
			TargetFormat: tgtFormat,
			TargetConfig: tgtCfg,
		})
	}
	return units
}

// SourceUnitsFromProject expands the project's content to one unit per declared
// SOURCE file, no target, no locale. It is what the source-side derivations
// (source readiness, the source gate) measure, because the source exists whether
// or not the project has a target language to carry it into.
//
// UnitsFromProject cannot serve them: it pairs each source with a target per
// locale, so a monolingual project resolves zero units and every source-side
// answer computed over them reported an empty corpus, a project with content
// read as having none.
func (a *App) SourceUnitsFromProject(proj *project.KapiProject, root string) ([]VerifyUnit, error) {
	return a.sourceUnits(proj, root, false)
}

// sourceUnits is SourceUnitsFromProject, with a unit narrowed to its comments
// for each file declared for its comments alone when commentsOnly is set.
func (a *App) sourceUnits(proj *project.KapiProject, root string, commentsOnly bool) ([]VerifyUnit, error) {
	ctx := project.NewProjectContext(proj, filepath.Join(root, "x.kapi"))
	resolved, err := ctx.ResolveContent(a.FormatReg)
	if err != nil {
		return nil, err
	}
	return sourceUnitsOf(proj, root, resolved, commentsOnly), nil
}

// sourceUnitsOf is sourceUnits over the content the caller resolved.
func sourceUnitsOf(proj *project.KapiProject, root string, resolved []project.ResolvedFile, commentsOnly bool) []VerifyUnit {
	seen := make(map[string]bool, len(resolved))
	units := make([]VerifyUnit, 0, len(resolved))
	for _, rf := range resolved {
		// Comments are checked, and hold no source unit to settle or translate.
		if seen[rf.Path] || (rf.CommentsOnly() && !commentsOnly) {
			continue
		}
		seen[rf.Path] = true
		rel, relErr := filepath.Rel(root, rf.Path)
		if relErr != nil {
			rel = rf.Path
		}
		units = append(units, VerifyUnit{
			SourcePath:   rf.Path,
			Collection:   rf.Collection,
			DisplayPath:  rel,
			SourceFormat: rf.Format,
			SourceConfig: mergedFormatConfig(proj, rf.Format, rf.Item),
			Comments:     rf.CommentItem != nil,
			OnlyComments: narrowedToComments(rf),
			Directives:   commentDirectives(proj, rf.CommentItem),
		})
	}
	return units
}

// unitsFromArgs resolves declared targets bilingually. Every other file is
// source content, read under its declared format and source language, and a
// file declared for its comments alone is read for them.
func (a *App) unitsFromArgs(proj *project.KapiProject, root string, args []string, localeFilter string) ([]VerifyUnit, error) {
	files, err := resolveFiles(args)
	if err != nil {
		return nil, err
	}
	sources, err := a.sourceUnits(proj, root, true)
	if err != nil {
		return nil, err
	}
	bySource := map[string]VerifyUnit{}
	for _, u := range sources {
		bySource[filepath.Clean(u.SourcePath)] = u
	}
	units := []VerifyUnit{}
	for _, f := range files {
		abs, err := filepath.Abs(f)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			rel = f
		}
		unit := VerifyUnit{SourcePath: abs, Locale: a.SourceLocale(), DisplayPath: rel, ProjectRoot: root, Directives: proj.Defaults.Comments.Directives}
		if source, ok := bySource[abs]; ok {
			unit = source
			unit.Locale = a.SourceLocale()
			unit.ProjectRoot = root
		}
		rf, loc, ok := matchTargetToSource(proj, root, abs)
		if ok && rf.Path == abs && a.holdsTranslations(registry.FormatID(a.readFormatIn(root, abs, rf.Format))) {
			// The file holds the translations of its own texts.
			units = append(units, a.unitsOfFile(proj, root, rf, localeFilter)...)
		}
		if ok && rf.Path != abs {
			if loc, ok = a.targetLanguagesOf(proj, root, rf).at(abs, loc); !ok {
				continue // named by leftOutOf
			}
			if localeFilter != "" && loc != localeFilter {
				continue
			}
			srcFormat, srcCfg, tgtFormat, tgtCfg := unitFormatBinding(a.FormatReg, proj, rf, abs)
			unit = VerifyUnit{SourcePath: rf.Path, TargetPath: abs, Locale: loc, Collection: rf.Collection,
				DisplayPath: rel, ProjectRoot: root, SourceFormat: srcFormat, SourceConfig: srcCfg,
				TargetFormat: tgtFormat, TargetConfig: tgtCfg}
		}
		units = append(units, unit)
	}
	return units, nil
}

// matchTargetToSource finds the content item whose target template (for some
// project target language) expands to the given target file, returning the
// resolved source file and the locale. Returns ok=false when no item matches.
func matchTargetToSource(proj *project.KapiProject, root, targetAbs string) (source project.ResolvedFile, locale string, ok bool) {
	ctxReg := registry.NewFormatRegistry()
	pctx := project.NewProjectContext(proj, filepath.Join(root, "x.kapi"))
	resolved, err := pctx.ResolveContent(ctxReg)
	if err != nil {
		return project.ResolvedFile{}, "", false
	}
	return matchTargetIn(proj, root, targetAbs, resolved)
}

// matchTargetIn is matchTargetToSource over content the caller has already
// resolved.
func matchTargetIn(proj *project.KapiProject, root, targetAbs string, resolved []project.ResolvedFile) (source project.ResolvedFile, locale string, ok bool) {
	for _, rf := range resolved {
		if rf.Item == nil || rf.Item.Target == "" {
			continue
		}
		for _, loc := range rf.Item.ResolvedTargetLanguages(nil, proj.Defaults) {
			candidate := expandTargetTemplate(rf.Item.Path, rf.Item.Base, rf.Item.Target, rf.Relative, string(loc), root, proj.Defaults.LocaleFormat)
			if candidate == "" {
				continue
			}
			candAbs, _ := filepath.Abs(candidate)
			if candAbs == targetAbs {
				return rf, string(loc), true
			}
		}
	}
	return project.ResolvedFile{}, "", false
}

// expandTargetTemplate resolves a content item's target template for one source
// file (relative to the project root) and locale, returning an absolute path
// rooted at the project directory. It delegates to project.ResolveTargetPath,
// the SAME resolver the write path (kapi up / run) uses, so the check and
// coverage gates look for target files exactly where up writes them, honoring
// the full token set ({lang}, {path}, {relpath}, {dir}, {name}, {ext}, "*", and
// directory-mirror targets). Resolving only {lang} here (the old behavior) made
// every {path}-templated target look "missing", falsely reporting untranslated.
func expandTargetTemplate(itemPath, base, tmpl, sourceRel, locale, root, localeFormat string) string {
	out, err := project.ResolveTargetPathIn(itemPath, base, tmpl, sourceRel, locale, localeFormat)
	if err != nil {
		// A name the template cannot hold safely has no target, and up
		// writes none for it.
		return ""
	}
	if !filepath.IsAbs(out) {
		out = filepath.Join(root, out)
	}
	if project.CheckTargetInside(root, out) != nil {
		// A target that is a link out of the project is neither read nor
		// written (unsafeTargetWarnings names it).
		return ""
	}
	return out
}

// --- terminology gate -------------------------------------------------------

// verifyTerminology term-checks each unit against the term rules governing it,
// reusing core/tools.NewTermCheckTool. The rules are resolved per target locale
// AND per point: the terms a profile binds govern that profile's content, so a
// unit whose source sits under a profile's channel, or a per-item `channel:`
// override, is checked against the vocabulary in force there.
//
// governed reports whether terms govern any unit in scope, which is what
// schedules the gate. A unit whose point binds no rules for its locale is
// counted as not governed and holds the gate to nothing. A governed unit whose
// target cannot be read back is counted as not checked, and the gate does not
// pass while one remains. A missing target file (untranslated) is flagged by
// the checks gate, so terminology skips it.
func (a *App) verifyTerminology(cmd Command, proj *project.KapiProject, units []VerifyUnit, unread *UnreadSet) (gate verifyGateResult, governed bool, err error) {
	ctx := CmdContext(cmd)
	gate = verifyGateResult{Gate: gateTerms, Pass: true, Findings: []verifyFinding{}, Coverage: &verifyCoverage{}}
	execution := newCheckExecution()
	vocab, err := a.newCheckTerms(CmdContext(cmd), cmd)
	if err != nil {
		return gate, false, err
	}

	root := ""
	if projectPath, err := ResolveProjectPath(cmd); err == nil && projectPath != "" {
		root = filepath.Dir(projectPath)
	}
	termRules := a.newUnitTermRules(cmd, proj, root)
	recipe, _ := ResolveProjectPath(cmd)
	grammar, err := grammarCheckFor(cmd, recipe, a.SourceLocale(), nil, vocab)
	if err != nil {
		return gate, false, err
	}
	defer grammar.close()

	var skipped, unchecked []string
	for _, u := range units {
		if u.TargetPath == "" {
			sourceGoverned, err := a.verifySourceTerminology(ctx, vocab, grammar, u, &gate, execution)
			governed = governed || sourceGoverned
			if err != nil {
				if unread.skipUnit(&skipped, err, root, u) {
					continue
				}
				return gate, governed, err
			}
			if !sourceGoverned {
				gate.Coverage.NotGoverned++
			}
			continue
		}
		rules, err := termRules.forUnit(u)
		if err != nil {
			return gate, governed, err
		}
		words, err := termRules.avoidedFor(ctx, u)
		if err != nil {
			return gate, governed, err
		}
		if len(rules) == 0 && words == nil {
			gate.Coverage.NotGoverned++
			continue
		}
		governed = true
		blocks, missing, err := a.bilingualBlocks(ctx, u)
		if err != nil {
			if errors.Is(err, errTargetUnreadable) {
				// The target exists and cannot be read back (a compiled
				// catalog), so the terms governing it have no result.
				reason := "its target could not be read, so its terminology was not checked"
				gate.Coverage.NotChecked++
				execution.notChecked("terms.target", u.DisplayPath, reason)
				unchecked = append(unchecked, fmt.Sprintf("%s (%s): %s", u.DisplayPath, u.Locale, reason))
				continue
			}
			if unread.skipUnit(&skipped, err, root, u) {
				continue
			}
			return gate, governed, err
		}
		if missing {
			// Untranslated target, terminology can't be checked; the checks
			// gate reports the missing file, so skip here to avoid duplicate
			// noise.
			continue
		}
		gate.Coverage.read(ctx, u.SourcePath, u.DisplayPath, blocks, false)
		gate.Coverage.Blocks += contentBlockCount(blocks)
		cfg := &coretools.TermCheckConfig{
			TermRules:    rules,
			SourceLocale: model.LocaleID(a.SourceLocale()),
			TargetLocale: model.LocaleID(u.Locale),
			Indexes:      &termRules.indexes,
		}
		tc := coretools.NewTermCheckTool(cfg)
		execution.termMatching(coretools.TermCheckMatching(cfg))
		start, before := time.Now(), len(gate.Findings)
		for _, b := range blocks {
			if cerr := RunCheckTool(ctx, tc, b); cerr != nil {
				return gate, governed, fmt.Errorf("terminology gate %s (%s): %w", termtext.Path(u.DisplayPath), u.Locale, cerr)
			}
			// A rule fails the gate unless it is advisory: the tool has already
			// sorted the violations into the two properties, so an advisory
			// rule reports here rather than blocking.
			if b.Properties[coretools.PropTermCheckPassed] == "false" {
				gate.Pass = false
			}
			for _, f := range termCheckFindings(b) {
				gate.Findings = append(gate.Findings, verifyFinding{
					Gate:       gateTerms,
					File:       u.DisplayPath,
					Block:      blockKey(b),
					Rule:       check.RuleID("terms", f.Category),
					Locale:     u.Locale,
					Fails:      f.Fails,
					Message:    f.Message,
					Suggestion: "use the term rule's required translation",
				})
			}
			avoided, cerr := avoidedWordFindings(ctx, words, b, model.LocaleID(u.Locale))
			if cerr != nil {
				return gate, governed, fmt.Errorf("terminology gate %s (%s): %w", termtext.Path(u.DisplayPath), u.Locale, cerr)
			}
			for _, f := range avoided {
				finding := voiceFindingToVerify(u.DisplayPath, blockKey(b), f)
				finding.Gate, finding.Locale = gateTerms, u.Locale
				if finding.Fails {
					gate.Pass = false
				}
				gate.Findings = append(gate.Findings, finding)
			}
		}
		canary, cerr := probeTranslationTerms(ctx, tc, cfg, words)
		if cerr != nil {
			return gate, governed, fmt.Errorf("terminology gate %s (%s): %w", termtext.Path(u.DisplayPath), u.Locale, cerr)
		}
		execution.completed("terms.target", u.DisplayPath, len(gate.Findings)-before, start, canary, false)
	}
	gate.addExecution(execution)
	unread.settle(&gate, skipped, gate.Coverage.Blocks == 0)
	if gate.Coverage.Blocks == 0 && len(unchecked) > 0 {
		// Nothing the terms govern could be read, so the gate did not run. When
		// other governed content was checked, the analyzers recorded as not run
		// leave the verdict unverified instead.
		gate.Pass = false
		gate.Verdict = check.VerdictDidNotRun
		gate.DidNotRunCause = check.CauseContentNotChecked
		gate.DidNotRun = append(gate.DidNotRun, unchecked...)
	}
	return gate, governed, nil
}

// termCheckFamily is the family of the findings of the terms, and
// termCheckCategory the category of the ones termCheckFindings maps.
const (
	termCheckFamily   = "terms"
	termCheckCategory = "terminology"
)

// termCheckFindings reads the violations the term-check tool recorded on a
// block's properties. The tool sorts them into two properties: a violation of
// a rule fails, and a violation of an advisory rule reports. `kapi check`, the
// ship gate and an exec run of term-check all map them through here, so the
// three agree about what a violation is and whether it fails.
func termCheckFindings(b *model.Block) []check.Finding {
	var out []check.Finding
	for _, v := range []struct {
		prop  string
		fails bool
	}{
		{coretools.PropTermCheckErrors, true},
		{coretools.PropTermCheckWarnings, false},
	} {
		for m := range strings.SplitSeq(b.Properties[v.prop], "; ") {
			if strings.TrimSpace(m) != "" {
				out = append(out, check.Finding{Category: termCheckCategory, Fails: v.fails, Message: m})
			}
		}
	}
	return out
}

// unitTermRules resolves the term rules a verify unit is held to through
// gateTermRules: the rules the terms bound at the unit's point give for its
// locale, and the term rules the recipe declares for that locale. The
// terminology gate, the loop checks and the coverage they feed all ask it, so
// they agree about where terms govern.
type unitTermRules struct {
	app  *App
	cmd  Command
	proj *project.KapiProject
	root string
	// cache holds the rules per profile and locale: the terms bound at a point
	// depend only on the profile it resolves to, and the recipe's rules only on
	// the locale.
	cache map[[2]string][]coreprofile.TermRule
	// indexes is shared by the term checks of the units (TermCheckConfig).
	indexes coretools.TermRuleIndexes
	// declared is the recipe's own term rules, read once per resolver.
	declared *coreprofile.RecipeTermRules
	// held says that proj is the project to read, rather than the one cmd names.
	held bool
	// vocab resolves the terms bound at a unit's point, for avoidedFor, and
	// avoided has its results by terms store and locale.
	vocab   *checkTerms
	avoided map[avoidedKey]*coretools.AvoidedWords
}

// avoidedKey is the terms store and the language of one avoidedFor result.
type avoidedKey struct {
	store  terms.Terminology
	locale string
}

func (a *App) newUnitTermRules(cmd Command, proj *project.KapiProject, root string) *unitTermRules {
	return &unitTermRules{app: a, cmd: cmd, proj: proj, root: root, cache: map[[2]string][]coreprofile.TermRule{}}
}

// newUnitTermRulesIn is newUnitTermRules for a caller that has the project and
// no command: the rules come from proj, with no --termstore to replace them,
// and a project without a store is left without one.
func (a *App) newUnitTermRulesIn(ctx context.Context, proj *project.KapiProject, root string) *unitTermRules {
	r := a.newUnitTermRules(NewEnvCommand(withExistingStoresOnly(ctx), "coverage"), proj, root)
	r.held = true
	return r
}

// forUnit returns the rules governing u, empty when neither the terms bound at
// its point nor the recipe's term rules answer for its locale.
func (r *unitTermRules) forUnit(u VerifyUnit) ([]coreprofile.TermRule, error) {
	point := r.app.unitGovernancePoint(r.root, u)
	key := [2]string{"", u.Locale}
	if r.proj != nil {
		rc, err := r.proj.ResolveGovernanceFor(point)
		if err != nil {
			return nil, err
		}
		key[0] = rc.Profile
	}
	if rules, ok := r.cache[key]; ok {
		return rules, nil
	}
	if r.declared == nil {
		declared, err := declaredTermRules(r.proj, r.root)
		if err != nil {
			return nil, err
		}
		r.declared = &declared
	}
	var rules []coreprofile.TermRule
	var err error
	if r.held {
		rules, err = r.app.resolveTermRulesIn(r.cmd, r.proj, r.root, r.app.SourceLocale(), u.Locale, point)
		rules = coreprofile.WithDeclaredTermRules(rules, r.declared.For(u.Locale))
	} else {
		rules, err = r.app.gateTermRules(r.cmd, *r.declared, r.app.SourceLocale(), u.Locale, point)
	}
	if err != nil {
		return nil, err
	}
	r.cache[key] = rules
	return rules, nil
}

// avoidedFor returns the words to avoid in u's translation: those the terms
// bound at its point record in its language, as `kapi check` resolves them. It
// is nil when they record none.
func (r *unitTermRules) avoidedFor(ctx context.Context, u VerifyUnit) (*coretools.AvoidedWords, error) {
	if r.vocab == nil {
		vocab, err := r.app.newCheckTerms(ctx, r.cmd)
		if err != nil {
			return nil, err
		}
		r.vocab, r.avoided = vocab, map[avoidedKey]*coretools.AvoidedWords{}
	}
	if !r.vocab.governs() {
		return nil, nil
	}
	store, err := r.vocab.forPoint(ctx, r.app.unitGovernancePoint(r.root, u), u.SourcePath)
	if err != nil || store == nil {
		return nil, err
	}
	key := avoidedKey{store: store, locale: u.Locale}
	if words, ok := r.avoided[key]; ok {
		return words, nil
	}
	words, err := coretools.NewAvoidedWords(ctx, store, model.LocaleID(r.app.SourceLocale()), model.LocaleID(u.Locale))
	if err != nil {
		return nil, err
	}
	r.avoided[key] = words
	return words, nil
}

// unitGovernancePoint is the point a verify unit's SOURCE file sits at, the
// place its governance is bound, honouring a content item's own `channel:`. A
// path outside the project root falls back to the unit's collection, and a unit
// with neither to the project's default point.
func (a *App) unitGovernancePoint(root string, u VerifyUnit) project.GovernancePoint {
	if root != "" && u.SourcePath != "" {
		abs := u.SourcePath
		if !filepath.IsAbs(abs) {
			if r, err := filepath.Abs(abs); err == nil {
				abs = r
			}
		}
		if rel, ok := projectRelPath(root, abs); ok {
			return a.GovernancePointFor("", rel)
		}
	}
	return a.GovernancePointFor(u.Collection, "")
}

// --- checks gate ----------------------------------------------------------------

// verifyChecks checks placeholder/tag integrity against the source and flags
// untranslated/empty targets for each target file, reusing
// core/tools.NewRuleCheckTool.
func (a *App) verifyChecks(cmd Command, proj *project.KapiProject, root string, units []VerifyUnit, warnings *voiceWarnings, unread *UnreadSet) (verifyGateResult, error) {
	ctx := CmdContext(cmd)
	gate := verifyGateResult{Gate: gateChecks, Pass: true, Findings: []verifyFinding{}, Coverage: &verifyCoverage{}}
	execution := newCheckExecution()

	// Whether a target identical to its source is a defect is settled by the
	// project's terms and its committed decisions, the same rule the loop's
	// check exclusions apply, so this gate and the convergence coverage cannot
	// give one unit two answers.
	identical, err := a.newIdenticalTargetRule(ctx, cmd, proj, root)
	if err != nil {
		return gate, err
	}

	resolvers := &sourceCheckResolvers{}
	defer resolvers.close()
	layout := a.changeLayout(proj, root)
	ship, _ := cmd.Flags().GetBool("ship")
	links := newLinkCheck(root)
	var skipped []string
	for _, u := range units {
		if u.TargetPath == "" {
			if err := a.verifySourceChecks(ctx, cmd, u, &gate, warnings, resolvers); err != nil {
				if unread.skipUnit(&skipped, err, root, u) {
					continue
				}
				return gate, err
			}
			unnamed, err := a.holdsUnnamedTranslations(ctx, layout, u)
			if err != nil {
				return gate, err
			}
			if unnamed {
				message, fix := languageUnnamed(u.DisplayPath, a.readFormatIn(u.ProjectRoot, u.SourcePath, u.SourceFormat))
				if ship {
					gate.Pass = false
					gate.Findings = append(gate.Findings, verifyFinding{Gate: gateChecks, File: u.DisplayPath, Fails: true, Message: message, Suggestion: fix})
				} else {
					warnings.add(check.Warning{Code: check.WarningNoLanguage, Source: u.DisplayPath, Message: message + ": " + fix})
				}
			}
			continue
		}
		blocks, missing, err := a.bilingualBlocks(ctx, u)
		if err != nil {
			if errors.Is(err, errTargetUnreadable) {
				continue // an unmeasurable target (e.g. a compiled .mo) cannot be checked
			}
			if unread.skipUnit(&skipped, err, root, u) {
				continue
			}
			return gate, err
		}
		if missing {
			// Distinguish "not written yet" from "cannot be written". A blocked
			// path (a directory occupying it, say) is an obstruction the user
			// must clear, and saying "translate the source content" would send
			// them the wrong way.
			message := "target file is missing, so the content is untranslated"
			suggestion := "translate the source content for this locale"
			if berr := blockedTargetPath(u.TargetPath); berr != nil {
				message = berr.Error()
				suggestion = "clear the obstruction at the target path, then re-run"
			}
			gate.Pass = false
			gate.Findings = append(gate.Findings, verifyFinding{
				Gate:       gateChecks,
				File:       u.DisplayPath,
				Locale:     u.Locale,
				Fails:      true,
				Message:    message,
				Suggestion: suggestion,
			})
			continue
		}

		gate.Coverage.read(ctx, u.SourcePath, u.DisplayPath, blocks, false)
		gate.Coverage.Blocks += contentBlockCount(blocks)
		cfg := coretools.NewRuleCheckConfig(model.LocaleID(u.Locale))
		// Check placeholder integrity so the checks gate flags dropped placeholders
		// even in plain-text formats where the reader does not extract them as
		// inline codes (e.g. {name}, {{var}}, %s, ${x}). The inline-code
		// difference check still runs for formats that do extract codes; the
		// placeholder check is additive.
		cfg.CheckPlaceholders = true
		checker := coretools.NewRuleCheckTool(cfg)
		start, before := time.Now(), len(gate.Findings)
		settled := identical.document(u.SourcePath, blocks, u.Locale)
		for _, b := range blocks {
			if cerr := RunCheckTool(ctx, checker, b); cerr != nil {
				return gate, fmt.Errorf("checks gate %s (%s): %w", termtext.Path(u.DisplayPath), u.Locale, cerr)
			}
			for _, f := range check.Findings(tool.NewBlockViewWithContext(ctx, b)) {
				if settled.suppresses(f, b) {
					continue
				}
				failing := checkFindingFails(f)
				gate.Findings = append(gate.Findings, verifyFinding{
					Gate:       gateChecks,
					File:       u.DisplayPath,
					Block:      blockKey(b),
					Rule:       check.RuleID("qa", f.Category),
					Quote:      f.OriginalText,
					Locale:     u.Locale,
					Fails:      failing,
					Message:    f.Message,
					Suggestion: checkFindingSuggestion(f),
				})
				if failing {
					gate.Pass = false
				}
			}
		}
		canaries, uncheckable := coretools.RuleCheckCanaries(cfg)
		canary, cerr := probeTool(ctx, checker, canaries, uncheckable)
		if cerr != nil {
			return gate, fmt.Errorf("checks gate %s (%s): %w", termtext.Path(u.DisplayPath), u.Locale, cerr)
		}
		execution.completed("checks.target", u.DisplayPath, len(gate.Findings)-before, start, canary, true)
		links.source(u.SourcePath, linkedBlocks(blocks))
		links.translation(u.SourcePath, u.DisplayPath, model.LocaleID(u.Locale), blocks, func(b *model.Block, f check.Finding) {
			gate.Findings = append(gate.Findings, verifyFinding{
				Gate:       gateChecks,
				File:       u.DisplayPath,
				Block:      blockKey(b),
				Rule:       check.RuleID(familyLinks, f.Category),
				Quote:      f.OriginalText,
				Locale:     u.Locale,
				Message:    f.Message,
				Suggestion: f.Suggestion,
			})
		})
	}
	if err := links.settle(ctx, a, execution); err != nil {
		return gate, err
	}
	gate.addExecution(execution)
	unread.settle(&gate, skipped, gate.Coverage.Blocks == 0)
	return gate, nil
}

// checkFindingFails reports whether a finding should fail the verify checks gate.
func checkFindingFails(f check.Finding) bool {
	return coretools.RuleCheckFails(f.Category) || f.Fails && !f.Suggested
}

// checkFindingSuggestion returns a short remediation hint for the assistant for the
// integrity finding categories verify cares about.
func checkFindingSuggestion(f check.Finding) string {
	switch f.Category {
	case "empty-target":
		return "translate the source content for this entry"
	case "pattern-mismatch", "missing-code", "non-deletable-span-missing":
		return "keep every placeholder/tag from the source in the target"
	case "placeholder":
		if f.Metadata["kind"] == "extra" {
			return "remove placeholders/tags that are not present in the source"
		}
		return "keep every placeholder/tag from the source in the target"
	case "extra-code", "non-cloneable-span-duplicated":
		return "remove placeholders/tags that are not present in the source"
	case coretools.TargetSameAsSourceCategory:
		return "translate the target; it is identical to the source"
	}
	return ""
}

// --- shared block helpers ---------------------------------------------------

// errTargetUnreadable signals that a unit's target file exists but its format
// cannot be read back to measure it (a write-only compiled catalog like .mo).
// Coverage treats such a target as present (file-presence); quality and review
// paths skip the unit. Test with errors.Is.
var errTargetUnreadable = errors.New("target format is not readable")

// bilingualBlocks reads the source file and the target file, and overlays each
// target block's text onto the matching source block as the unit's target
// locale (OverlayRecordedTargets). A source block with no matching target keeps
// an empty target, so the checks flag it as untranslated. It returns
// missing=true when the target file does not exist or its path is blocked.
//
// A blocked target path (host/targetpath.go) reads as missing, never as
// errTargetUnreadable. The file-presence fallback is for a written target that
// cannot be parsed back, such as a compiled catalog; an obstruction is not a
// translation (#1449).
func (a *App) bilingualBlocks(ctx context.Context, u VerifyUnit) ([]*model.Block, bool, error) {
	blocks, missing, _, err := a.bilingualFile(ctx, u)
	return blocks, missing, err
}

// bilingualFile is bilingualBlocks, and says how the file stands beside its
// source.
func (a *App) bilingualFile(ctx context.Context, u VerifyUnit) (blocks []*model.Block, missing bool, over Overlaid, err error) {
	return a.readBilingual(ctx, u, true)
}

// readBilingual is bilingualFile, and without withheld it reads the translations
// of the file alone, none of those in the workspace home.
func (a *App) readBilingual(ctx context.Context, u VerifyUnit, withheld bool) (blocks []*model.Block, missing bool, over Overlaid, err error) {
	// A blocked path holds no translation, whatever it holds. Report it as
	// missing so every measurement path (coverage, plan, checks, review) treats
	// the locale as untranslated. The reason is reported where a person can act
	// on it: the checks gate's finding (checksGate) and the run that refuses to
	// write the path (core/flow.OutputPathError).
	if blockedTargetPath(u.TargetPath) != nil {
		return nil, true, over, nil
	}
	if _, err := statIn(u.ProjectRoot, u.TargetPath); err != nil {
		if os.IsNotExist(err) {
			if !withheld {
				return nil, true, over, nil
			}
			// No delivered file, and under a gate that is what a parked locale
			// looks like: the pass drafted it and delivery was withheld, so its
			// home is the workspace home. Read it there, so the work is
			// measurable and reviewable where it stands (#2356).
			kept, ok, serr := a.keptTargetBlocks(ctx, u)
			if serr != nil {
				return nil, false, over, serr
			}
			if ok {
				return kept, false, over, nil
			}
			return nil, true, over, nil
		}
		return nil, false, over, fmt.Errorf("stat %s: %w", termtext.Path(u.TargetPath), err)
	}

	// A file that is its own target is read once, as the target, and its blocks
	// serve as both. That read is told the language, for a file that names none.
	inPlace := u.TargetPath == u.SourcePath
	read := a.readSource
	if inPlace {
		read = a.readTarget
	}
	sourceBlocks, err := read(ctx, u)
	if err != nil {
		return nil, false, over, fmt.Errorf("read source %s: %w", termtext.Path(u.SourcePath), err)
	}
	var targetBlocks []*model.Block
	if inPlace {
		targetBlocks = sourceBlocks
	} else {
		targetBlocks, err = a.readTarget(ctx, u)
		if err != nil {
			// The target file exists (we stat'd it above) but its format cannot
			// be read back, e.g. a compiled .mo catalog, which is write-only
			// through the pipeline. Per-unit measurement is impossible, so signal
			// the caller with a typed error: coverage falls back to file-presence
			// and the quality/review paths skip the unit, rather than the whole
			// command failing on one unmeasurable collection.
			return nil, false, over, fmt.Errorf("%w: %s: %w", errTargetUnreadable, termtext.Path(u.TargetPath), err)
		}
	}

	fileUnderSource(sourceBlocks, model.LocaleID(a.SourceLocale()))
	format, _ := a.unitFormat(u.TargetFormat, u.TargetConfig)
	file := TranslatedFile{
		Root: u.ProjectRoot, Source: u.SourcePath, Path: u.TargetPath, Format: format, Locale: model.LocaleID(u.Locale),
	}
	if !withheld {
		over = a.overlayRecorded(ctx, file, model.LocaleID(a.SourceLocale()), sourceBlocks, targetBlocks)
		return sourceBlocks, false, over, nil
	}
	if over, err = a.OverlayRecordedTargets(ctx, file, sourceBlocks, targetBlocks); err != nil {
		return nil, false, over, err
	}
	return sourceBlocks, false, over, nil
}

// fileUnderSource files each block under the project's source language, as a
// project read does whatever language the block's reader declared. A block
// whose reader declared another language keeps it as the advisory property
// model.PropReadSourceLocale. A read that kept the reader's language took a
// revision of the block's source under that key; the change service reads
// this way, and a flow's record and decisions made through it use its
// revisions. A reader of this block matches the revision there
// (model.Block.SourceRevisions).
func fileUnderSource(blocks []*model.Block, source model.LocaleID) {
	for _, b := range blocks {
		if b.SourceLocale != "" && model.NormalizeLocale(b.SourceLocale) != model.NormalizeLocale(source) {
			if b.Properties == nil {
				b.Properties = map[string]string{}
			}
			b.Properties[model.PropReadSourceLocale] = string(b.SourceLocale)
		}
		b.SourceLocale = source
	}
}

// readBlocks reads a file through its detected format reader and returns the
// translatable blocks, with sourceLang as the source locale. It does not write
// any output, verify only inspects content. The app-wide --format override
// (a.FormatFlag) applies; ReadBlocksForCheck is the per-file-format variant.
func (a *App) readBlocks(ctx context.Context, path, sourceLang string) ([]*model.Block, error) {
	return a.readBlocksAs(ctx, a.projectRoot(), path, a.FormatFlag, nil, sourceLang)
}

// readBlocksAs is readBlocks with an explicit format override (empty =
// detectReadFormat) and the project format config to read under (nil = the
// reader's defaults). It is the validation-off wrapper around
// readBlocksValidated, so every caller that does not opt into Reader
// Validation-Mode keeps the byte-identical lenient behavior.
func (a *App) readBlocksAs(ctx context.Context, root, path, fmtName string, cfg map[string]any, sourceLang string) ([]*model.Block, error) {
	return a.readTargetAs(ctx, root, path, fmtName, cfg, sourceLang, "")
}

// readTargetAs is readBlocksAs for a file of translations into target. A
// format that keeps a translation beside its source files it under target when
// the file names no language, or names target in another spelling
// (format.TranslationLocale).
func (a *App) readTargetAs(ctx context.Context, root, path, fmtName string, cfg map[string]any, sourceLang string, target model.LocaleID) ([]*model.Block, error) {
	blocks, err := a.readBlocksAsRead(ctx, root, path, fmtName, cfg, sourceLang, target)
	if err == nil {
		a.keepAsWritten(root, path, blocks)
	}
	return blocks, err
}

// readBlocksAsRead is readTargetAs before the context files' `translate:
// false` is applied.
func (a *App) readBlocksAsRead(ctx context.Context, root, path, fmtName string, cfg map[string]any, sourceLang string, target model.LocaleID) ([]*model.Block, error) {
	// The plugin the format comes from, for the evaluation record of the check
	// or gate run reading under ctx. A cached read reached it too.
	a.recordFormatPlugin(ctx, path, fmtName)
	// When the project document cache is open, serve unchanged files from it,
	// streaming the parts one at a time and projecting out the translatable
	// blocks. The read/coverage path never reconstructs output, so it never opens
	// the skeleton. The key is namespaced ("rbw|") and disjoint from the runner's.
	// A convergence run's draft tree is rebuilt on every run, so its files are
	// never cached.

	// A file a plugin reads is keyed by the plugin's identity too, so an
	// upgraded plugin's files are parsed again; one whose plugin declares no
	// version is never served from the cache. The key names the format that
	// reads the file, detected or named, so an entry another reader recorded
	// for the same bytes is never replayed.
	read := a.readFormatIn(root, path, fmtName)
	producer, cacheable := a.parseProducer(read)
	if a.docCache != nil && cacheable && !a.inConvergeDraftTree(path) {
		configKey := readBlocksConfigKey(read, cfg, sourceLang, target) + "|" + producer
		// A file no format claims holds no entry, and the read below fails
		// without opening it.
		if read == "" {
			return a.recordAndCollectBlocks(ctx, root, path, fmtName, cfg, configKey, sourceLang, target)
		}
		if doc := a.docCache.OpenDocument(path, configKey); doc != nil {
			blocks, err := streamTranslatableBlocks(ctx, doc)
			_ = doc.Close()
			if err == nil {
				return blocks, nil
			}
			// A corrupt log → fall through and re-parse (re-records the entry).
		}
		return a.recordAndCollectBlocks(ctx, root, path, fmtName, cfg, configKey, sourceLang, target)
	}
	blocks, _, err := a.readBlocksValidated(ctx, root, path, fmtName, cfg, sourceLang, target, format.ValidationOff)
	return blocks, err
}

// readBlocksConfigKey is the cache config key for the read/coverage path. It is
// namespaced ("rbw|") so it never collides with the flow runner's key for the
// same file, and read-path entries carry no skeleton (status writes no file).
// The namespace names the reading: the blocks a reader produces with a read
// skeleton wired (project.WireReadSkeleton), so an entry recorded by a read
// that wired none is never replayed.
//
// The format config is part of the key because it decides which text a reader
// even emits: the same YAML read with and without the project's
// key_path_patterns yields different blocks, and a key blind to the config would
// replay one run's blocks for the other's question. So is the language the
// translations are filed under.
func readBlocksConfigKey(formatFlag string, cfg map[string]any, sourceLang string, target model.LocaleID) string {
	return "rbw|" + formatFlag + "|" + formatConfigDigest(cfg) + "|" + sourceLang + "|" + string(target)
}

// formatConfigDigest is a stable digest of a format config map, key order in a
// Go map is randomized, so the keys are sorted before hashing and the same
// config always digests identically. An empty config digests to "".
func formatConfigDigest(cfg map[string]any) string {
	if len(cfg) == 0 {
		return ""
	}
	keys := make([]string, 0, len(cfg))
	for k := range cfg {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(h, "%s=%v\x00", k, cfg[k])
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// streamTranslatableBlocks streams a cached document's parts one at a time and
// collects the translatable blocks, never holding the whole document.
func streamTranslatableBlocks(ctx context.Context, doc flow.CachedDocument) ([]*model.Block, error) {
	ch := make(chan *model.Part, 1)
	errc := make(chan error, 1)
	go func() { errc <- doc.Feed(ctx, ch) }()
	var blocks []*model.Block
	for p := range ch {
		if b, ok := p.Resource.(*model.Block); ok && b.Translatable {
			blocks = append(blocks, b)
		}
	}
	return blocks, <-errc
}

// readFormatOf is the format a read of path uses: fmtName when given, else
// the one detectReadFormat names, as recordAndCollectBlocks detects it. ""
// when detection finds none.
func (a *App) readFormatOf(path, fmtName string) string {
	return a.readFormatIn(a.projectRoot(), path, fmtName)
}

// readFormatIn is readFormatOf for a file read through root.
func (a *App) readFormatIn(root, path, fmtName string) string {
	if fmtName != "" {
		return fmtName
	}
	detected, err := a.detectReadFormat(root, path)
	if err != nil {
		return ""
	}
	return string(detected)
}

// detectReadFormat is the format that reads path when no format is named: the
// one its extension names, and when several formats claim the extension, the
// one the file's head names. A .xlf file is XLIFF 1.2 or XLIFF 2 and a .xml
// file may be Android strings, so the extension alone would hand the file to a
// reader that finds none of its content. The head is read through root, as the
// read itself is (rootpath.Open); a file it cannot open takes the extension's
// format, and the read that follows reports why it cannot be opened.
func (a *App) detectReadFormat(root, path string) (registry.FormatID, error) {
	return a.FormatReg.Detect(path, registry.DetectOptions{
		Content: func() (io.ReadSeeker, error) { return rootpath.Open(root, path) },
	})
}

// recordAndCollectBlocks is the read-path cache miss: it parses the file once,
// streaming each part into the document-cache recorder (so the next read replays
// it) AND collecting the translatable blocks. It holds only the blocks it
// returns, not the whole document. The recorded entry has no skeleton (the reader's
// emitter writes into a store that keeps nothing): the read path never
// reconstructs output, and its "rbw|" key is disjoint from the runner's, so no
// writer ever reads a skeleton-less entry.
func (a *App) recordAndCollectBlocks(ctx context.Context, root, path, fmtName string, cfg map[string]any, configKey, sourceLang string, target model.LocaleID) ([]*model.Block, error) {
	if fmtName == "" {
		detected, err := a.detectReadFormat(root, path)
		if err != nil {
			if missing := a.missingCommentReader(path); missing != nil {
				return nil, missing
			}
			return nil, &undetectedFormatError{path: path, err: err}
		}
		fmtName = string(detected)
	}
	reader, err := a.FormatReg.NewReader(registry.FormatID(fmtName))
	if err != nil {
		return nil, fmt.Errorf("no reader for %q: %w", fmtName, err)
	}
	defer reader.Close()

	if err := applyFormatConfig(reader, cfg); err != nil {
		return nil, fmt.Errorf("apply format config for %q: %w", filepath.Base(path), err)
	}
	// The change service and the block cache read every document with this
	// wiring, so a check reports the blocks, run positions and revisions an edit
	// of them names.
	project.WireReadSkeleton(a.FormatReg, fmtName, reader)
	// Every format the reader hands embedded content to is recorded with the
	// entry, so a later read misses when a reader behind any part changed.
	trace := format.TraceSubfilters(reader, a.FormatReg)

	// A file beneath the project is read through its root (rootpath.ReadFile).
	content, err := rootpath.ReadFile(root, path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", termtext.Path(path), err)
	}
	emptyReadsFrom(ctx).read(path, content)
	doc := &model.RawDocument{
		URI:          path,
		SourceLocale: model.LocaleID(sourceLang),
		TargetLocale: target,
		Encoding:     a.InputEncoding(),
		Reader:       io.NopCloser(bytes.NewReader(content)),
	}
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		return nil, fmt.Errorf("open %q: %w", filepath.Base(path), err)
	}

	rec := a.docCache.RecordDocument(path, configKey, fmtName)
	if fr, ok := rec.(flow.FormatsRecorder); ok {
		fr.RecordFormatsFrom(trace.Formats)
	}
	return streamIntoRecorder(ctx, reader, rec, path)
}

// streamIntoRecorder reads each part once, optionally records it, and collects
// content blocks. rec may be nil when caching is disabled or another worker is
// already recording this document.
//
// An Add failure aborts recording: committing a partial document would make later
// cache reads omit blocks and inflate coverage percentages. A Commit failure
// aborts internally, leaving the next read to parse the source again.
//
// Both errors are reported without failing the command. The returned blocks come
// directly from the reader and remain complete even when recording fails.
func streamIntoRecorder(ctx context.Context, reader format.DataFormatReader, rec flow.DocumentRecorder, path string) ([]*model.Block, error) {
	var blocks []*model.Block
	for result := range reader.Read(ctx) {
		if result.Error != nil {
			if rec != nil {
				rec.Abort()
			}
			return nil, fmt.Errorf("read %q: %w", filepath.Base(path), result.Error)
		}
		if result.Part == nil {
			continue
		}
		if rec != nil {
			if err := rec.Add(result.Part); err != nil {
				rec.Abort()
				rec = nil
				warnf(nil, "Warning: not caching %s: %v\n", DisplayName(path), err)
			}
		}
		if b, ok := result.Part.Resource.(*model.Block); ok && b.Translatable {
			blocks = append(blocks, b)
		}
	}
	if rec != nil {
		if err := rec.Commit(); err != nil {
			warnf(nil, "Warning: not caching %s: %v\n", DisplayName(path), err)
		}
	}
	return blocks, nil
}

// readBlocksValidated reads a file's translatable blocks and, when mode is not
// ValidationOff, the Reader Validation-Mode diagnostics the format reader and
// the encoding scan surfaced. The reader stays lenient, mode only adds
// diagnostics. When mode is on and the reader hard-fails on a structure problem
// it also recorded as a diagnostic, the structured diagnostic supersedes the
// opaque error (the read is reported as the located finding, not as an
// operational failure). With mode ValidationOff this is byte-identical to the
// pre-RVM readBlocks: no diagnostics, errors propagate unchanged. fmtName
// overrides format detection (empty = detectReadFormat).
func (a *App) readBlocksValidated(ctx context.Context, root, path, fmtName string, cfg map[string]any, sourceLang string, target model.LocaleID, mode format.ValidationMode) ([]*model.Block, []format.Diagnostic, error) {
	a.recordFormatPlugin(ctx, path, fmtName)
	if fmtName == "" {
		detected, err := a.detectReadFormat(root, path)
		if err != nil {
			if missing := a.missingCommentReader(path); missing != nil {
				return nil, nil, missing
			}
			return nil, nil, &undetectedFormatError{path: path, err: err}
		}
		fmtName = string(detected)
	}

	reader, err := a.FormatReg.NewReader(registry.FormatID(fmtName))
	if err != nil {
		return nil, nil, fmt.Errorf("no reader for %q: %w", fmtName, err)
	}
	defer reader.Close()

	if err := applyFormatConfig(reader, cfg); err != nil {
		return nil, nil, fmt.Errorf("apply format config for %q: %w", filepath.Base(path), err)
	}
	project.WireReadSkeleton(a.FormatReg, fmtName, reader)

	// Set the validation mode on the reader's config before Open. Formats that
	// have not opted into RVM don't satisfy ValidationConfig; their ValidationMode
	// stays Off and they emit nothing.
	if vc, ok := reader.Config().(format.ValidationConfig); ok {
		vc.SetValidationMode(mode)
	}

	// A file beneath the project is read through its root (rootpath.ReadFile).
	content, err := rootpath.ReadFile(root, path)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", termtext.Path(path), err)
	}
	emptyReadsFrom(ctx).read(path, content)
	declaredEnc := a.InputEncoding()

	// Format-agnostic encoding diagnostics (invalid UTF-8, declared-vs-detected
	// charset mismatch) over the same raw bytes; no-op when mode is Off.
	diags := encoding.Diagnose(content, declaredEnc, mode)

	doc := &model.RawDocument{
		URI:          path,
		SourceLocale: model.LocaleID(sourceLang),
		TargetLocale: target,
		Encoding:     declaredEnc,
		Reader:       io.NopCloser(bytes.NewReader(content)),
	}
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		return nil, nil, fmt.Errorf("open %q: %w", filepath.Base(path), err)
	}

	var blocks []*model.Block
	var readErr error
	for result := range reader.Read(ctx) {
		if result.Error != nil {
			readErr = fmt.Errorf("read %q: %w", filepath.Base(path), result.Error)
			break
		}
		if result.Part == nil || result.Part.Type != model.PartBlock {
			continue
		}
		if b, ok := result.Part.Resource.(*model.Block); ok && b.Translatable {
			blocks = append(blocks, b)
		}
	}

	// Collect the reader's structure diagnostics (after the range loop, before
	// Close, state lives on the reader). Discovery is by assertion.
	if dr, ok := reader.(format.DiagnosticReader); ok {
		diags = append(diags, dr.Diagnostics()...)
	}

	if readErr != nil {
		// In validation mode, a hard read failure the reader also captured as a
		// structure diagnostic is reported as that located finding rather than an
		// operational error. With mode Off no diagnostics exist, so the error
		// propagates exactly as before.
		if mode != format.ValidationOff && len(diags) > 0 {
			return blocks, diags, nil
		}
		return nil, nil, readErr
	}
	return blocks, diags, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// sortFindings orders findings deterministically (by file, locale, failing
// first, message) so JSON output and tests are stable. Currently applied per gate at
// build time; exported helper kept small for reuse.
func sortFindings(fs []verifyFinding) {
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].File != fs[j].File {
			return fs[i].File < fs[j].File
		}
		if fs[i].Locale != fs[j].Locale {
			return fs[i].Locale < fs[j].Locale
		}
		if fs[i].Fails != fs[j].Fails {
			return fs[i].Fails
		}
		return fs[i].Message < fs[j].Message
	})
}

// AddGateFlag registers the project-gate selector. It is registered separately
// because `kapi check` carries the rest of the gate configuration under its own
// flags and needs only this one.
func AddGateFlag(cmd Command) {
	cmd.Flags().StringSlice(gateFlagName, nil,
		"with --ship: run only the named project gates ("+strings.Join(selectableGates, ", ")+"); repeatable")
}

// AddVerifyFlags registers the verify/check gate flags on cmd, shared by
// the cobra factory and embedded surfaces (the Stop hook) so flag defaults
// stay identical everywhere.
func AddVerifyFlags(cmd Command) {
	cmd.Flags().String("source-lang", "", "source language (overrides the project's source_language)")
	AddGateFlag(cmd)
	cmd.Flags().String("locale", "", "scope terminology and the rule-based checks to a single target locale (e.g. fr)")
	cmd.Flags().String("termstore", "", TermstoreFlagUsage)
	cmd.Flags().Bool("json", false, "output the structured result as JSON")
	cmd.Flags().Bool("ship", false, "also enforce the project's ship gates: fail if any locale's coverage is below its gate (the pre-release bar). Off by default, because target drift is non-blocking; see 'kapi status'.")
	cmd.Flags().Bool("no-fail", false, "report only: exit 0 even when a gate fails (verdict is in the output/--json). Use inside an assistant fix-loop; omit for CI gating.")
}
