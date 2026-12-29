package host

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/output"
)

// StatusOutput is the structured result of `kapi status`: per-locale coverage
// and ship-gate standing for the project's tracked content.
type StatusOutput struct {
	Project string           `json:"project,omitempty"`
	Source  *SourceCoverage  `json:"source,omitempty"`
	Locales []LocaleCoverage `json:"locales"`
	// UnreadMedia names the files read without an engine their content needs.
	UnreadMedia []UnreadMedia `json:"unread_media,omitempty"`
	// Monolingual reports a project that names no target language. Its empty
	// Locales list is then a fact about the project, not a project whose content
	// has not been tracked yet, and the two need different reports.
	Monolingual bool `json:"monolingual,omitempty"`
	// Server is the connected-server delta, contributed by the bowrain plugin's
	// server-status plumbing when the recipe binds a convergence venue. Absent
	// for a pure local project. The cli module stays platform-neutral: it is
	// populated by shelling the plugin, never by importing bowrain.
	Server *StatusServerSection `json:"server,omitempty"`
	// Venue reports where `kapi up` would run the convergence loop. Present
	// only when the recipe binds one: the venue of a plain local project is
	// unambiguous, so it stays silent.
	Venue *StatusVenue `json:"venue,omitempty"`
	// Context says how far this machine and the backend the project's context
	// is shared through were apart at the last pull or push. Absent when the
	// context stays on this machine.
	Context *check.ContextSync `json:"context,omitempty"`
	// ContextLocal reports a project whose recipe connects it to no server,
	// so its context stays on this machine.
	ContextLocal bool `json:"context_local,omitempty"`
	// HistoryNotPulled reports a checkout of a project that shares its
	// context through a backend, whose translations exist on disk and whose
	// block history records nothing: the source each was made from is in the
	// project's context, which kapi context sync reads (HistoryNotPulledNote).
	HistoryNotPulled bool `json:"history_not_pulled,omitempty"`
	// Conflicts lists what the workspace home keeps of a translation that
	// waits for a person. One kind is an edit two machines made from one
	// version of a draft, which a pull merged and which could not land because
	// both changed the same block (the edit that sorts first holds it). The
	// other is wording a person or an agent wrote into a draft whose file has
	// appeared since without it, which kapi merge writes into the file.
	Conflicts []StatusConflict `json:"conflicts,omitempty"`
	// BothChanged lists the terms and the voices that this checkout and
	// another member both changed. A push waits until somebody chooses.
	BothChanged []connector.ContextConflict `json:"both_changed,omitempty"`
	// Warnings name the source files the coverage left out because their name
	// cannot fill their collection's target template safely
	// (check.WarningUnsafeTargetName): each has no target to count.
	Warnings []check.Warning `json:"warnings,omitempty"`

	// limit is how many rows each list in the text form prints; zero prints
	// every row (output.TextLimit).
	limit int
}

// StatusConflict is an edit to a kept draft that did not land, wording a
// translation's file does not hold, or a version of a KPZ's document that did
// not land.
type StatusConflict struct {
	// Kind is "edit", "file" or "document" (ConflictEdit, ConflictFile,
	// ConflictDocument).
	Kind string `json:"kind"`
	// Doc is the source document, Locale the draft's language, and Blocks
	// the units concerned. Edit is the recorded edit (content.edit) a merge
	// left unapplied; File, set instead, is the translation's file that does
	// not hold what the workspace keeps of those units. For a "document"
	// conflict, Doc is the KPZ's document (work.kpz!guide.md), Edit the
	// version that did not land, Locale empty, and Blocks the blocks a rebase
	// left for a person, none before the rebase.
	Doc    string   `json:"doc"`
	Locale string   `json:"locale"`
	Edit   string   `json:"edit,omitempty"`
	File   string   `json:"file,omitempty"`
	Blocks []string `json:"blocks"`
	// Rebased says a rebase carried a "document" conflict's version over,
	// leaving Blocks to decide.
	Rebased bool `json:"rebased,omitempty"`
	// Next is the command line that settles the conflict, or the step that
	// does.
	Next string `json:"next"`
}

// StatusVenue names the effective convergence venue for a server-connected
// recipe: where `kapi up` would run, the recipe's server.converge policy,
// and a note when no installed plugin can run it there.
type StatusVenue struct {
	// Venue is "server".
	Venue string `json:"venue"`
	// ConvergePolicy echoes the recipe's server.converge value, when set.
	ConvergePolicy string `json:"converge_policy,omitempty"`
	// Note is why `kapi up` cannot run at the venue from this machine, and
	// the plugin to install.
	Note string `json:"note,omitempty"`
}

// StatusServerSection is the connected-server standing merged into
// `kapi status`: ahead/behind transport counts plus any in-flight convergence
// runs. It mirrors the JSON the kapi-bowrain `server-status` command emits.
type StatusServerSection struct {
	ServerURL   string `json:"server_url,omitempty"`
	Project     string `json:"project,omitempty"`
	PendingPush int    `json:"pending_push"`
	PendingPull int    `json:"pending_pull"`
	LastSync    string `json:"last_sync,omitempty"`
	// Push is this checkout's last push when it is not known to have landed.
	// What it sent counts under PendingPush.
	Push       *connector.OpenPush `json:"push,omitempty"`
	ActiveRuns []StatusActiveRun   `json:"active_runs,omitempty"`
	// Stream is the state of this checkout's stream on the server. Absent
	// from a server that predates stream state.
	Stream      *ServerStream      `json:"stream,omitempty"`
	Terminology *StatusTerminology `json:"terminology,omitempty"`
	// Governance is the second axis: where this project's governance stands
	// against the venue's. Absent when the venue could not be asked at all.
	Governance *StatusGovernance `json:"governance,omitempty"`
	// Unreached is why the server could not be asked. The push count is
	// still measured on this machine; the pull count is not known.
	Unreached string `json:"unreached,omitempty"`
	// MovedTo is the project at the present address of its workspace, when the
	// server answered that the workspace has given up the one in the recipe.
	// Unreached says so in words.
	MovedTo string `json:"moved_to,omitempty"`
}

// StatusGovernance is the governance axis of the status report: the freshness
// ref this project last observed, and the one the venue publishes now.
//
// Two refs rather than one verdict, because the comparison belongs to core/ref
// and is made once, where it is rendered. A plugin that shipped its own verdict
// would be a second implementation of `moved`, and the two would answer
// differently the day one of them learned about a new component.
type StatusGovernance struct {
	// Observed is what this project recorded at its last contact with the
	// venue. The zero value is a project that has never observed one.
	Observed ref.Ref `json:"observed"`
	// Venue is the ref the venue publishes now. nil when it could not be read:
	// an unreachable server, or one too old to publish a ref. That is a
	// different report from "nothing moved", so it is a different value.
	Venue *ref.Ref `json:"venue,omitempty"`
	// ObservedAt is when the venue was last reached (RFC 3339), empty when it
	// never was. It dates the observation; it decides nothing, because a clock
	// cannot say whether what it timed has moved since.
	ObservedAt string `json:"observed_at,omitempty"`

	// answered marks a comparison that was not made although the server
	// answered: its workspace has moved. The content line gives the reason.
	answered bool
}

// Divergence compares what this project observed against what the venue holds
// now, and reports whether the comparison could be made at all.
func (g *StatusGovernance) Divergence() (ref.Divergence, bool) {
	if g == nil || g.Venue == nil {
		return ref.Divergence{}, false
	}
	return ref.Compare(g.Observed, *g.Venue), true
}

// StatusTerminology is the standing of the workspace's governed terminology:
// when the last concept pull ran and what it carried, plus what this project
// has proposed and not yet had reviewed. nil when neither is known, and then
// rendered as never-synced so stale local term checks are visible.
type StatusTerminology struct {
	PulledAt  string `json:"pulled_at"`
	Concepts  int    `json:"concepts"`
	Relations int    `json:"relations"`

	// PendingChangesets is how many governed terminology change-sets are
	// awaiting review, with the newest one's id and review link. A pushed
	// governed edit lives here until a reviewer merges it, and no pull can
	// bring it down as a baseline in the meantime. This count keeps the terms
	// line from reporting "never synced" about terminology that has been sent,
	// received, and is sitting in someone's queue.
	PendingChangesets int    `json:"pending_changesets,omitempty"`
	PendingChangeset  string `json:"pending_changeset_id,omitempty"`
	PendingURL        string `json:"pending_changeset_url,omitempty"`
}

// StatusActiveRun is one in-flight server convergence run in the status report.
type StatusActiveRun struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Passes int    `json:"passes"`
	// Stage is the loop phase the server reports the run in, such as
	// settle_source, and empty when it reports none.
	Stage string `json:"stage,omitempty"`
}

// statusLadder is the column order for the human grid.
var statusLadder = gate.TargetLadder()

// FormatText renders the coverage grid, implementing output.TextFormatter.
func (o StatusOutput) FormatText(w io.Writer) error {
	// Source readiness, how far the author's own content has progressed, is
	// shown above the translation grid (the source feeds every target).
	//
	// A project that names no target language has no grid, and the source line
	// is its whole standing, so nothing is printed in the grid's place. With no
	// source content measured, the source line says so and names the next
	// step, so the report is never empty. The JSON still carries `monolingual`
	// for scripts.
	noGrid := len(o.Locales) == 0 && o.Monolingual
	switch {
	case o.Source != nil && o.Source.Total > 0:
		writeSourceLine(w, *o.Source)
		if !noGrid {
			fmt.Fprintln(w)
		}
	case noGrid:
		writeNoSourceLine(w, o.Source)
	}
	if len(o.Locales) > 0 {
		o.writeCoverageGrid(w)
	} else if !o.Monolingual {
		// The server and venue standing still render below: a connected
		// project with nothing tracked yet must not hide where `up` would run.
		fmt.Fprintln(w, "No target content tracked (no content collections with target locales).")
	}
	writeUnreadMedia(w, o.UnreadMedia)
	if o.Server != nil {
		writeServerLine(w, *o.Server)
	}
	if o.Venue != nil {
		writeVenueLine(w, *o.Venue)
	}
	if o.Context != nil {
		fmt.Fprintln(w, o.Context.Line)
	}
	if o.ContextLocal {
		fmt.Fprintln(w, ContextLocalLine)
	}
	if o.HistoryNotPulled {
		fmt.Fprintln(w, HistoryNotPulledNote+".")
	}
	if len(o.BothChanged) > 0 {
		fmt.Fprintln(w, connector.ConflictsLine(o.BothChanged))
	}
	conflicts := o.Conflicts
	if output.Summarized(o.limit, len(conflicts)) {
		conflicts = conflicts[:o.limit]
	}
	for _, c := range conflicts {
		units := strings.Join(c.Blocks, ", ")
		switch {
		case c.Kind == ConflictDocument && !c.Rebased:
			fmt.Fprintf(w, "Conflict: %s contains another version, written from an earlier one, that did not land (write %s). Next: %s\n",
				c.Doc, workspace.ShortOpID(c.Edit), c.Next)
			continue
		case c.Kind == ConflictDocument:
			fmt.Fprintf(w, "Conflict: the rebase of write %s left %s of %s, which the document changed too. Next: %s\n",
				workspace.ShortOpID(c.Edit), units, c.Doc, c.Next)
			continue
		}
		if c.File != "" {
			fmt.Fprintf(w, "Conflict: the workspace keeps an edit to %s of the %s translation of %s that %s does not contain; kapi merge writes it into the file.\n",
				units, c.Locale, c.Doc, c.File)
			continue
		}
		fmt.Fprintf(w, "Conflict: the %s draft of %s contains another edit to %s; edit %s did not land, and a new edit to %s settles it.\n",
			c.Locale, c.Doc, units, workspace.ShortOpID(c.Edit), units)
	}
	folded := output.Summarized(o.limit, len(o.Warnings))
	if folded {
		for _, g := range groupWarnings(o.Warnings) {
			if len(g.sources) == 1 {
				fmt.Fprintf(w, "Warning: %s\n", strings.ReplaceAll(g.message, eachFile, g.sources[0]))
				continue
			}
			fmt.Fprintf(w, "Warning (%d files): %s\n", len(g.sources), g.message)
		}
	} else {
		for _, warn := range o.Warnings {
			fmt.Fprintf(w, "Warning: %s\n", warn.Message)
		}
	}
	notShown := len(o.Conflicts) - len(conflicts) + o.gridRowsNotShown()
	if notShown > 0 || folded {
		fmt.Fprintln(w)
		output.WriteNotShown(w, notShown, "line", "lines")
	}
	return nil
}

// gridRowsNotShown counts the rows of the coverage grid the text form leaves
// out under its limit.
func (o StatusOutput) gridRowsNotShown() int {
	rows := len(o.Locales) + len(unreadMediaRows(o.UnreadMedia, o.Locales))
	if !output.Summarized(o.limit, rows) {
		return 0
	}
	return rows - o.limit
}

// writeCoverageGrid renders the per-locale coverage table. The first column
// is the locale, or "locale/collection" when the project has named
// collections with their own gates, and its header names which.
//
// Ship is a verdict, not a percentage. A percentage there would invite the
// question "is 80% shippable?", whose answer is always no: a gate either holds
// or it does not. So the column reads the ship state (`approved` or
// `translated`) or `blocked: <rung>`, naming the
// first unmet gate so it points at the work; the numbers live in the stage
// columns, and the progress bar carries distance-to-the-bar at a glance.
func (o StatusOutput) writeCoverageGrid(w io.Writer) {
	headers := make([]string, 0, len(statusLadder)+4)
	headers = append(headers, coverageRowHeader(o.Locales), "blocks")
	for _, rung := range statusLadder {
		headers = append(headers, model.StatusLabel(rung))
	}
	headers = append(headers, "progress", "ship")

	t := output.NewTable(w).Accent(0).Headers(headers...)
	s := t.Styles()
	bars := shipBars(w)
	// Under a limit the grid lists its first rows; the lines below it count
	// every row.
	room := len(o.Locales) + len(unreadMediaRows(o.UnreadMedia, o.Locales))
	if output.Summarized(o.limit, room) {
		room = o.limit
	}
	for _, lc := range o.Locales {
		if room == 0 {
			break
		}
		room--
		cells := make([]string, 0, len(headers))
		cells = append(cells, scopeLabel(lc), strconv.Itoa(lc.Total))
		for _, rung := range statusLadder {
			cells = append(cells, fmt.Sprintf("%d%%", lc.Pct[rung]))
		}
		cells = append(cells, pipelineCell(lc, bars))
		t.Row(append(cells, shipCell(lc, s))...)
	}
	for _, row := range unreadMediaRows(o.UnreadMedia, o.Locales) {
		if room == 0 {
			break
		}
		room--
		cells := make([]string, 0, len(headers))
		cells = append(cells, row[0], "—")
		for range statusLadder {
			cells = append(cells, "—")
		}
		t.Row(append(cells, row[1], s.Warn.Render("not read"))...)
	}
	t.Render()
	o.writeBasisLines(w)
	o.writeShipSummary(w, s)
}

// writeBasisLines reports the two things a percentage cannot say: how many units
// carry a decision whose source has since been rewritten (stale: withheld), and
// how many carry one recorded before the basis was tracked (unknown: counted as
// current). Silent when there are none.
//
// The unknown line exists because the alternative postures are both wrong:
// treating a missing basis as drift would demote every decision a project made
// before it was recorded, and treating it as nothing at all would leave the
// assumption invisible. It is counted, named, and it clears itself: the next
// decision on the unit records a basis.
func (o StatusOutput) writeBasisLines(w io.Writer) {
	stale, unknown, failing, termsNotChecked, outdated := 0, 0, 0, 0, 0
	var unpaired []string
	var decisions staleByFile
	// A locale is named as ungoverned only when terms govern none of its scopes.
	var locales []string
	scopes, ungovernedScopes := map[string]int{}, map[string]int{}
	awaitingDraft, awaitingReview, redrafted, rejected, leftForPerson, byHand := 0, 0, 0, 0, 0, 0
	for _, lc := range o.Locales {
		stale += lc.Stale - lc.StaleRedrafted
		unknown += lc.BasisUnknown
		failing += lc.FailingChecks
		awaitingDraft += lc.StaleAwaitingDraft
		awaitingReview += lc.StaleAwaitingReview - lc.StaleRedrafted
		redrafted += lc.StaleRedrafted
		byHand += lc.OriginalChanged
		rejected += lc.RejectedAwaitingDraft
		leftForPerson += lc.RejectedLeftForPerson
		termsNotChecked += lc.TermsNotChecked
		outdated += lc.OutdatedFiles
		unpaired = append(unpaired, lc.UnpairedFiles...)
		decisions.add(lc)
		if scopes[lc.Locale] == 0 {
			locales = append(locales, lc.Locale)
		}
		scopes[lc.Locale]++
		if slices.Contains(lc.NotGoverned, "terms") {
			ungovernedScopes[lc.Locale]++
		}
	}
	var ungoverned []string
	for _, locale := range locales {
		if ungovernedScopes[locale] == scopes[locale] {
			ungoverned = append(ungoverned, locale)
		}
	}
	if stale > 0 {
		fmt.Fprintf(w, "\n%d block(s) stale: the source reads differently now than when the translation was made. "+
			"They do not ship.\n", stale)
		writeStaleSplit(w, awaitingDraft, awaitingReview)
	}
	if redrafted > 0 {
		fmt.Fprintln(w)
		writeRedrafted(w, redrafted)
	}
	if stale+redrafted > 0 {
		decisions.write(w, o.limit)
	}
	if byHand > 0 {
		fmt.Fprintln(w)
		writeOriginalChanged(w, byHand)
	}
	if outdated > 0 {
		fmt.Fprintf(w, "\n%d translated file(s) contain a block the source no longer has, or contain its blocks in another order. "+
			"They do not ship. `kapi up` writes them from the source again.\n", outdated)
	}
	if len(unpaired) > 0 {
		fmt.Fprintln(w)
		writeUnpairedFiles(w, unpaired)
	}
	// A rejection on a source nobody has rewritten gets its own line rather than
	// a third half of the stale split. Its basis names the source the project
	// holds, so the grading reads the unit as settled, and what stands between
	// it and the gate is a reviewer's refusal.
	if rejected > 0 {
		fmt.Fprintf(w, "\n%d block(s) were turned down in review and still have the rejected wording. "+
			"They do not ship. `kapi up` drafts them again, with the reasons and note in the AI prompt.\n", rejected)
	}
	if leftForPerson > 0 {
		fmt.Fprintf(w, "\n%d block(s) had %d drafts turned down, so the loop drafts them no more. "+
			"They wait for a person to write the translation, and do not ship until then.\n", leftForPerson, tool.MaxRejections)
	}
	// Named as units, because `kapi check` counts findings over the same tree and
	// one unit can carry several. The percentages above are unaffected: these
	// units are translated, and some are reviewed.
	if failing > 0 {
		fmt.Fprintf(w, "\n%d block(s) fail the project's bound checks. They do not ship until the "+
			"findings are fixed. `kapi check --ship` lists them.\n", failing)
	}
	if termsNotChecked > 0 {
		fmt.Fprintf(w, "\n%d block(s) have no terminology result: the project's terms govern their language, "+
			"but their targets could not be read to check. They do not ship.\n", termsNotChecked)
	}
	if len(ungoverned) > 0 {
		fmt.Fprintf(w, "\nNo terms govern %s: neither the terms bound at its content's point nor the "+
			"term_rules in kapi.yaml have a rule for it, so terminology is not a bar to shipping there.\n", strings.Join(ungoverned, ", "))
	}
	if unknown > 0 {
		fmt.Fprintf(w, "\n%d block(s) have a decision recorded before its source basis; they count as current "+
			"until the block is decided again.\n", unknown)
	}
}

// staleDecisions is LocaleCoverage.StaleDecisions of one document over the languages
// that have some.
type staleDecisions struct {
	convergence.StaleDecisions
	locales []string
}

// staleByFile lists the documents that have some, in the order they came.
type staleByFile struct {
	files []staleDecisions
	at    map[string]int // the index of each document in files
}

// add adds what lc has to the documents of the languages before it.
func (b *staleByFile) add(lc LocaleCoverage) {
	for _, d := range lc.StaleDecisions {
		i, ok := b.at[d.File]
		if !ok {
			if b.at == nil {
				b.at = map[string]int{}
			}
			i = len(b.files)
			b.at[d.File] = i
			b.files = append(b.files, staleDecisions{File: d.File})
		}
		f := &b.files[i]
		f.Approved += d.Approved
		f.Rejected += d.Rejected
		if !slices.Contains(f.locales, lc.Locale) {
			f.locales = append(f.locales, lc.Locale)
		}
	}
}

// write names the documents with decisions that no longer count, so a person knows
// where to decide again. The document can be the same file as before: a newer kapi can
// read text in it that an earlier one left out.
func (b *staleByFile) write(w io.Writer, limit int) {
	decisions := b.files
	if len(decisions) == 0 {
		return
	}
	fmt.Fprint(w, "  Decisions that no longer count, by source file:\n")
	rest := 0
	if output.Summarized(limit, len(decisions)) {
		rest, decisions = len(decisions)-limit, decisions[:limit]
	}
	for _, d := range decisions {
		var counts []string
		if d.Approved > 0 {
			counts = append(counts, fmt.Sprintf("%d approved", d.Approved))
		}
		if d.Rejected > 0 {
			counts = append(counts, fmt.Sprintf("%d rejected", d.Rejected))
		}
		fmt.Fprintf(w, "    %s: %s (%s)\n", termtext.Path(d.File), strings.Join(counts, ", "), strings.Join(d.locales, ", "))
	}
	if rest > 0 {
		fmt.Fprintf(w, "    and %d more file(s): `kapi status --all`\n", rest)
	}
	fmt.Fprint(w, "  If nobody edited a file, this version of kapi reads it differently than the one before.\n")
}

// writeUnpairedFiles names the translated files kapi cannot pair with their
// sources, and what a person can do about them. kapi status and a run say the
// same.
func writeUnpairedFiles(w io.Writer, files []string) {
	if len(files) == 0 {
		return
	}
	fmt.Fprintf(w, "%d translated file(s) contain more or fewer blocks than their source, and no record shows which block each translation belongs to. "+
		"A run without a provider leaves them as they are:\n", len(files))
	for _, f := range files {
		fmt.Fprintf(w, "  %s\n", termtext.Path(f))
	}
	fmt.Fprintln(w, filehome.SettlePairs+".")
}

// writeShipSummary closes the grid with the one number a release decision needs:
// how many gated rows clear their bar, with the rows no gate matches counted
// beside it. The grid's first column names what a row is, so the line carries
// no noun of its own. A grid with no gated row says that no ship gates are
// declared, since "0 of 0 ready" says nothing.
func (o StatusOutput) writeShipSummary(w io.Writer, s *output.Styles) {
	gated, ready, notGated := 0, 0, 0
	for _, lc := range o.Locales {
		if lc.ShipState == ShipStateNotGated {
			notGated++
		}
		if !lc.Gated {
			continue
		}
		gated++
		if lc.Shippable {
			ready++
		}
	}
	if gated == 0 {
		if len(o.Locales) > 0 {
			fmt.Fprintf(w, "\n%s\n", s.Dim("No ship gates are declared."))
		}
		return
	}
	line := fmt.Sprintf("%d of %d ready to ship", ready, gated)
	if notGated > 0 {
		line += fmt.Sprintf(" · %d not gated", notGated)
	}
	if ready == gated {
		fmt.Fprintf(w, "\n%s\n", s.Success.Render(line))
		return
	}
	fmt.Fprintf(w, "\n%s\n", line)
}

// shipBarWidth is the progress bar's width on a normal terminal.
const shipBarWidth = 10

// shipGridMinWidth is the terminal width below which the progress column drops
// its bar and shows the percentage alone.
const shipGridMinWidth = 100

// shipBars decides whether the progress column draws a block bar. A narrow
// terminal gets the percentage alone rather than a bar squeezed to noise; the
// number is the information, the bar is the affordance.
func shipBars(w io.Writer) bool {
	if !writerIsTerminal(w) {
		// A pipe or a captured buffer keeps the bar: it is plain UTF-8, not an
		// escape sequence, so a log or a golden file reads fine. Only width is
		// a reason to drop it, and a non-terminal has no width to respect.
		return true
	}
	return output.TerminalWidth(w) >= shipGridMinWidth
}

// pipelineCell renders the distance-to-ship column: a block bar plus the
// percentage, or the percentage alone when there is no room. An ungated scope
// has no bar to fill, so it reads as a dash, and the ship column names the
// scope not gated.
func pipelineCell(lc LocaleCoverage, bars bool) string {
	if !lc.Gated {
		return "—"
	}
	if !bars {
		return fmt.Sprintf("%3d%%", lc.ShipProgress)
	}
	return fmt.Sprintf("%s %3d%%", ProgressBar(lc.ShipProgress, 100, shipBarWidth), lc.ShipProgress)
}

// statusLabel writes a standing line's label in the report's gutter. One width
// for every standing line, so the values line up in a column a reader can scan
// down. The axes are labelled rather than run together for that reason.
func statusLabel(w io.Writer, label string) {
	fmt.Fprintf(w, "%-*s", statusLabelWidth, label)
}

// statusLabelWidth is the gutter the standing lines share. It is set by the
// longest label rather than by the shortest that fits, so adding an axis does
// not re-flow the report.
const statusLabelWidth = 12

// ContextLocalLine is what kapi status says of a project whose context stays
// on this machine.
const ContextLocalLine = "Context: on this machine only. Connect the project to a server with `kapi init --server` to share it."

// writeVenueLine says where `kapi up` works for a project connected to a
// server, and what a push starts there when kapi.yaml sets it.
func writeVenueLine(w io.Writer, v StatusVenue) {
	statusLabel(w, "kapi up")
	fmt.Fprintf(w, "runs on the %s", v.Venue)
	switch v.ConvergePolicy {
	case "":
	case "on-push":
		fmt.Fprint(w, " · every push starts a run")
	case "manual":
		fmt.Fprint(w, " · a push starts no run")
	default:
		fmt.Fprintf(w, " · server.converge: %s", termtext.Plain(v.ConvergePolicy, unreachedTextLimit))
	}
	if v.Note != "" {
		fmt.Fprintf(w, " (%s)", v.Note)
	}
	fmt.Fprintln(w)
}

// writeServerLine renders the connected-venue standing beneath the coverage
// grid, on the report's two axes.
//
// CONTENT is a position: what is here and not there, and what is there and not
// here. It counts, and it resolves itself: a push or a pull moves it.
//
// GOVERNANCE is an identity: which context, terminology and decisions are in
// force. It does not count, because two unequal identity hashes carry no
// distance and no direction. Rendering them on one line taught the reader that
// "behind" means the same thing on both, and it does not: content behind is
// work a transfer finishes, governance moved is a question for someone who can
// decide what the new context means for what was written under the old one.
func writeServerLine(w io.Writer, s StatusServerSection) {
	url := s.ServerURL
	if url == "" {
		url = "(connected)"
	}
	fmt.Fprintln(w)
	statusLabel(w, "content")
	if s.MovedTo != "" {
		fmt.Fprintf(w, "%s · %d to push · %s", url, s.PendingPush, termtext.Plain(s.Unreached, unreachedTextLimit))
	} else if s.Unreached != "" {
		fmt.Fprintf(w, "%s · %d to push · server not reached: %s", url, s.PendingPush, termtext.Plain(s.Unreached, unreachedTextLimit))
	} else {
		fmt.Fprintf(w, "%s · %d to push · %d to pull", url, s.PendingPush, s.PendingPull)
	}
	for _, r := range s.ActiveRuns {
		fmt.Fprintf(w, " · run %s %s%s", termtext.Plain(r.ID, runTextLimit), termtext.Plain(r.State, runTextLimit), activeRunPlace(r))
	}
	if line := s.Stream.Line(); line != "" && len(s.ActiveRuns) == 0 {
		fmt.Fprint(w, " · ", line)
	}
	fmt.Fprintln(w)
	writeOpenPushLine(w, s.Push)
	governance := s.Governance
	if governance != nil && s.MovedTo != "" {
		g := *governance
		g.answered = true
		governance = &g
	}
	writeGovernanceLine(w, governance)
	writeTermsLine(w, s.Terminology)
}

// writeOpenPushLine says what became of the last push, when it is not known to
// have landed.
func writeOpenPushLine(w io.Writer, p *connector.OpenPush) {
	if p == nil {
		return
	}
	statusLabel(w, "")
	id := termtext.Plain(p.ID, runTextLimit)
	switch p.State {
	case connector.IngestQueued:
		fmt.Fprintf(w, "the server is still applying push %s, sent %s\n", id, p.SentAt)
	case connector.IngestFailed:
		fmt.Fprintf(w, "push %s was not applied: %s\n", id, termtext.Plain(p.Reason, unreachedTextLimit))
	default:
		fmt.Fprintf(w, "could not reach the server to check whether it applied push %s, sent %s\n", id, p.SentAt)
	}
}

// unreachedTextLimit is the longest the reason a server was not reached is
// printed, in characters. The reason is a transport or server error.
const unreachedTextLimit = 200

// runTextLimit is the longest a run's id, state or stage is printed, in
// characters. All three are the server's text.
const runTextLimit = 60

// activeRunPlace says where an active run is: its pass and the phase the
// server reports, in parentheses with a leading space, and empty when the
// report gives neither. A phase with no words in this build is printed as the
// server names it, quoted and plain (termtext.Quoted).
func activeRunPlace(r StatusActiveRun) string {
	var parts []string
	if r.Passes > 0 {
		parts = append(parts, fmt.Sprintf("pass %d", r.Passes))
	}
	switch words := convergence.StageWords(r.Stage); {
	case words != "":
		parts = append(parts, words)
	case r.Stage != "":
		parts = append(parts, "stage "+termtext.Quoted(r.Stage, runTextLimit))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// writeGovernanceLine renders the governance axis: each identity component's
// standing against the venue's published ref.
//
// Silent for a project with no governance standing to report at all. A line
// that said "in sync" about a comparison never made would be the one report
// worse than no report: it is the answer a reader would act on.
func writeGovernanceLine(w io.Writer, g *StatusGovernance) {
	if g == nil {
		return
	}
	statusLabel(w, "governance")
	div, compared := g.Divergence()
	if !compared {
		if g.ObservedAt == "" {
			fmt.Fprintln(w, "never observed; a push or pull records the governance on the server")
			return
		}
		if g.answered {
			fmt.Fprintf(w, "not checked (last observed %s)\n", g.ObservedAt)
			return
		}
		fmt.Fprintf(w, "not checked; the venue could not be reached (last observed %s)\n", g.ObservedAt)
		return
	}

	parts := make([]string, 0, len(ref.GovernanceComponents()))
	moved := false
	for _, d := range div.All() {
		if d.Component == ref.ComponentContent {
			continue
		}
		if d.Status == ref.StatusMoved {
			moved = true
		}
		parts = append(parts, fmt.Sprintf("%s %s", d.Component, governanceWord(d.Status)))
	}
	fmt.Fprintln(w, strings.Join(parts, " · "))
	if moved {
		statusLabel(w, "")
		fmt.Fprintln(w, "run `kapi pull` to take down the governance that moved")
	}
}

// governanceWord renders one component's standing as the sentence a reader
// needs. `moved` deliberately names no direction: an identity hash cannot say
// which side changed, and inventing "behind" would promise an ordering that
// does not exist.
func governanceWord(s ref.Status) string {
	switch s {
	case ref.StatusMoved:
		return "moved"
	case ref.StatusCurrent:
		return "in sync"
	default:
		return "not observed"
	}
}

// writeTermsLine renders the terminology standing beneath the server line.
//
// It has three states: synced, never synced, and the state a user is most
// likely to be in right after a push, governed edits proposed and awaiting
// review. Those edits cannot appear in the local baseline, because a
// change-set holds them until a reviewer merges it. Without the third state a
// project that has just sent its terminology upstream would read that it never
// sent any, and someone would redo work already queued in front of a
// colleague.
func writeTermsLine(w io.Writer, t *StatusTerminology) {
	statusLabel(w, "terms")
	switch {
	case t == nil:
		fmt.Fprintln(w, "never synced; kapi pull snapshots the workspace terminology for offline checks")
		return
	case t.PulledAt != "":
		fmt.Fprintf(w, "synced %s · %d concepts · %d relations", t.PulledAt, t.Concepts, t.Relations)
	default:
		fmt.Fprint(w, "never snapshotted locally")
	}
	if t.PendingChangesets > 0 {
		noun := "change-sets"
		if t.PendingChangesets == 1 {
			noun = "change-set"
		}
		fmt.Fprintf(w, " · %d %s proposed, awaiting review", t.PendingChangesets, noun)
	}
	fmt.Fprintln(w)
	if t.PendingURL != "" {
		statusLabel(w, "")
		fmt.Fprintf(w, "review: %s\n", t.PendingURL)
	}
}

// sourceLadder is the column order for the source-readiness line.
var sourceLadder = gate.SourceLadder()

// writeSourceLine renders the one-line source-readiness summary: per-rung
// coverage of the author's content (labeled, since its ladder differs from the
// translation grid) plus its source-gate standing: `ready` when the source
// gate is met, `blocked: <rung>` when it is not.
func writeSourceLine(w io.Writer, sc SourceCoverage) {
	cells := make([]string, 0, len(sourceLadder))
	for _, s := range sourceLadder {
		cells = append(cells, fmt.Sprintf("%s %d%%", model.StatusLabel(s), sc.Pct[s]))
	}
	var standing string
	switch {
	case !sc.Gated:
		standing = ""
	case sc.Shippable:
		standing = " · ready"
	default:
		standing = " · blocked: " + model.StatusLabel(sc.Pending[0].State)
	}
	statusLabel(w, "source")
	fmt.Fprintf(w, "%d blocks · %s%s\n", sc.Total, strings.Join(cells, " · "), standing)
}

// writeNoSourceLine renders the source line of a project with no source
// content measured. sc carries the formats no installed reader opens, when
// those are the reason; otherwise the project has no content yet, and the
// line names the command that adds some.
func writeNoSourceLine(w io.Writer, sc *SourceCoverage) {
	statusLabel(w, "source")
	if sc != nil && len(sc.Unreadable) > 0 {
		fmt.Fprintf(w, "no content read: no reader for %s\n", strings.Join(sc.Unreadable, ", "))
		return
	}
	fmt.Fprintln(w, "no content yet: add files with `kapi add <pattern>`")
}

// scopeLabel renders a coverage row's scope: the locale, or "locale/collection"
// when the row is collection-scoped.
func scopeLabel(lc LocaleCoverage) string {
	if lc.Collection != "" {
		return lc.Locale + "/" + lc.Collection
	}
	return lc.Locale
}

// coverageRowHeader names the grid's first column for the rows it holds:
// "locale", or "locale/collection" when any row is a collection's.
func coverageRowHeader(rows []LocaleCoverage) string {
	for _, lc := range rows {
		if lc.Collection != "" {
			return "locale/collection"
		}
	}
	return "locale"
}

// shipCell renders the ship verdict: the state the scope ships at
// (`approved`, or `translated` as AI translation), `blocked: <rung>`
// naming the first unmet gate, or `not gated` when no gate matches the scope
// and nothing withholds it.
//
// The blocking rung is the *lowest* unmet one (gate.Result.Blocking), so the
// verdict points at the work that unblocks the rest. "blocked: review" while
// translation is also short would send someone to the wrong task.
func shipCell(lc LocaleCoverage, s *output.Styles) string {
	// Staleness is read before the gate, and whether or not one applies: a stale
	// unit is a translation of wording the project no longer has, which no bar
	// measures, and an ungated scope has nothing else to catch it. A unit that has
	// a new translation waits for a review, which is the label further down.
	if lc.Stale > lc.StaleRedrafted {
		return s.Warn.Render("blocked: stale")
	}
	// A rejection is read there too. The wording is present and at the `draft`
	// rung, so a coverage bar can be satisfied over it, and a person has said it
	// will not do.
	if lc.RejectedAwaitingDraft > 0 || lc.RejectedLeftForPerson > 0 {
		return s.Warn.Render("blocked: rejected")
	}
	// A failing guardrail is read the same way, and for the same reason: the
	// content is there, it is just wrong, which no coverage threshold expresses.
	if lc.FailingChecks > 0 {
		return s.Warn.Render("blocked: checks")
	}
	// So is a file whose source lost or moved a text: every unit in it can be
	// approved.
	if lc.OutdatedFiles > 0 {
		return s.Warn.Render("blocked: outdated file")
	}
	// A unit the project's terms govern with no terminology result is read the
	// same way: a check that did not run is not one that passed.
	if lc.TermsNotChecked > 0 {
		return s.Warn.Render("blocked: terms not checked")
	}
	switch lc.ShipState {
	case ShipStateEstablished:
		return s.Success.Render(model.StatusLabel(string(ShipStateEstablished)))
	case ShipStateTranslated:
		return s.Success.Render(string(ShipStateTranslated))
	case ShipStateNotGated:
		return s.Dim("not gated")
	}
	return s.Warn.Render("blocked: " + shipBlockingLabel(lc))
}

// shipBlockingLabel names the blocking gate in the CLI's own vocabulary: the
// ladder rungs are lifecycle states ("approved"), but a verdict reads as the
// action that clears them ("review").
func shipBlockingLabel(lc LocaleCoverage) string {
	blocking := lc.Blocking
	if blocking == "" && len(lc.Pending) > 0 {
		blocking = lc.Pending[0].State
	}
	switch blocking {
	case "":
		if lc.StaleRedrafted > 0 {
			// Every threshold is met, and a new translation of a decided unit has
			// no decision yet.
			return "review"
		}
		return "gate"
	case string(model.TargetStatusEstablished):
		return "review"
	case string(model.TargetStatusTranslated):
		return "translate"
	case string(model.TargetStatusDraft):
		return "draft"
	default:
		return blocking
	}
}

func (a *App) RunStatus(cmd Command, _ []string) error {
	if cmd.Context() == nil {
		cmd.SetContext(context.Background())
	}
	prog := a.StartProgress(cmd, "reading the project")
	defer prog.Done()
	// One command lists the folders for context files once, however many
	// times it loads the recipe.
	defer project.HoldContextDiscovery()()
	a.InitRegistries()

	projectPath, err := RequireProjectPath(cmd)
	if err != nil {
		return err
	}
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	root := filepath.Dir(projectPath)

	sourceLang, _ := cmd.Flags().GetString(sourceLangFlag)
	a.SourceLang = ResolveSourceLocale(sourceLang, proj.Defaults.SourceLanguage)

	localeFilter, _ := cmd.Flags().GetString("locale")
	units, err := a.resolveVerifyUnits(cmd, proj, root, nil, localeFilter)
	if err != nil {
		return fmt.Errorf("resolve content: %w", err)
	}

	return a.withParseCache(root, func() error {
		// --review lists the units awaiting a person in one queue across the
		// project's languages: the translations not yet approved, and the source
		// units translate_after holds. It is the review surface, the
		// derived counterpart of the convergence loop's "parked" outcome.
		review, _ := cmd.Flags().GetBool("review")
		if earlier, _ := cmd.Flags().GetBool(earlierOriginalFlag); earlier {
			if !review {
				return fmt.Errorf("--%s is a filter of --review: run `kapi status --review --%s`", earlierOriginalFlag, earlierOriginalFlag)
			}
			langs, _ := cmd.Flags().GetStringSlice("lang")
			unread := a.newUnreadSetFor("listed for review")
			prog.Phase("reading the approved translations", 0)
			approved, lerr := a.earlierApprovals(cmd.Context(), proj, projectPath, units, ReviewQueueOptions{Languages: langs}, unread)
			if lerr != nil {
				return fmt.Errorf("list the approved translations: %w", lerr)
			}
			prog.Done()
			unread.warn(a, cmd)
			return output.Print(cmd, earlierOriginalOutput{
				Project: proj.Name, Approved: approved, Warnings: unread.warnings(), limit: output.TextLimit(cmd),
			})
		}
		if review {
			srcUnits, serr := a.SourceUnitsFromProject(proj, root)
			if serr != nil {
				return fmt.Errorf("resolve source content: %w", serr)
			}
			langs, _ := cmd.Flags().GetStringSlice("lang")
			// A collection in a format with no installed reader is left out of
			// the queue and named, never listed as having nothing to review.
			unread := a.newUnreadSetFor("listed for review")
			opts := ReviewQueueOptions{Languages: langs, MarkFindings: true}
			prog.Phase("building the review queue", 0)
			queue, qerr := a.computeUnifiedReviewQueue(cmd.Context(), proj, projectPath, units, srcUnits,
				opts, unread, a.newFindingMarks(cmd, root, opts))
			if qerr != nil {
				return fmt.Errorf("compute review queue: %w", qerr)
			}
			prog.Done()
			unread.warn(a, cmd)
			_, readNothing := unread.unitsSkipped(root, append(append([]VerifyUnit{}, units...), srcUnits...))
			return output.Print(cmd, reviewQueueOutput{
				Project: proj.Name, Pending: reviewQueueRows(queue.Pending), Languages: queue.Languages,
				Warnings: queue.Warnings, readNothing: readNothing, filter: langs,
				limit: output.TextLimit(cmd),
			})
		}

		// The project's bound checks run here for the same reason `kapi up` runs
		// them: this command publishes a ship verdict, and a verdict reached
		// without the guardrails can tell a delivery step to ship a catalog
		// `kapi up` parked. The findings withhold the verdict only, and the
		// percentages below are the units' true rungs either way, so running
		// them changes what `ship` says and nothing else (#2024).
		//
		// A collection in a format with no installed reader is left out of the
		// checks and the coverage. The source readiness below names its format
		// under source.unreadable and warns about it.
		ship, _ := cmd.Flags().GetBool("ship")
		// Source readiness is measured over the project's SOURCE files rather
		// than the target units: the author's content stands whether or not a
		// target language carries it anywhere. A monolingual project has no
		// target units, and the source is the one axis it has.
		var srcUnits []VerifyUnit
		if !ship {
			if srcUnits, err = a.SourceUnitsFromProject(proj, root); err != nil {
				return fmt.Errorf("resolve source content: %w", err)
			}
		}
		// The coverage and the source readiness are kept in the project
		// snapshot and served again while nothing they are computed from has
		// changed. The ship manifest is computed each time.
		var snap *projectSnapshot
		if !ship {
			snap = a.openProjectSnapshot(cmd.Context(), snapshotInputs{
				purpose: "status", recipe: projectPath,
				files: statusInputFiles(units, srcUnits),
				run:   []string{digestJSON(units), digestJSON(srcUnits), localeFilter},
			})
			defer snap.close()
		}
		var kept statusKept
		if !snap.lookup(&kept) {
			unread := a.newUnreadSet()
			prog.Phase("running the project's checks", 0)
			excl, err := a.loopCheckExclusions(cmd.Context(), cmd, proj, root, units, unread)
			if err != nil {
				return fmt.Errorf("run project checks: %w", err)
			}
			prog.Phase("counting coverage", len(units))
			kept.Locales, err = a.shipCoverage(cmd.Context(), proj, root, units, excl, unread)
			if err != nil {
				return fmt.Errorf("compute coverage: %w", err)
			}

			// --ship emits the minimal picker manifest (locale → {shippable,
			// state}) and stops. A build redirects it to ship.json, or writes it
			// with --emit. The richer coverage report is skipped: this shape is for a
			// language picker, not a dashboard.
			if ship {
				prog.Done()
				unread.warn(a, cmd)
				return a.emitShipManifest(cmd, BuildShipManifest(kept.Locales))
			}

			prog.Phase("measuring the source", 0)
			kept.Source, err = a.computeSourceReadiness(cmd.Context(), proj, root, srcUnits)
			if err != nil {
				return fmt.Errorf("compute source readiness: %w", err)
			}
			a.recordProjectSnapshot(cmd.Context(), snap, kept)
		}
		cov, src := kept.Locales, kept.Source

		out := StatusOutput{Project: proj.Name, Locales: cov, Monolingual: !proj.DeclaresTargetLanguages()}
		// Unreadable alone is reason enough to emit the source block: a project
		// whose every collection needs an uninstalled plugin has Total 0, and
		// omitting the block would report that as "no source content" rather than
		// "nothing could be opened".
		if src.Total > 0 || len(src.Unreadable) > 0 {
			out.Source = &src
		}
		prog.Done()
		a.warnUnreadableFormats(cmd, src.Unreadable)
		if db, derr := a.ProjectDB(CmdContext(cmd), root); derr == nil {
			out.UnreadMedia = unreadMedia(CmdContext(cmd), db, a.collectionsOf(proj, projectPath))
		}
		a.appendServerStatus(cmd, projectPath, proj, &out)
		out.Venue = a.statusVenue(proj)
		_, connected := serverBinding(proj)
		out.ContextLocal = !connected
		if st := a.ContextSyncStatus(CmdContext(cmd), root); st != nil {
			out.Context = &check.ContextSync{
				Backend: describeRemote(st.Remote), ToPush: st.ToPush, ToPull: st.ToPull, Line: SyncLine(st),
			}
		}
		out.HistoryNotPulled = a.historyNotPulled(CmdContext(cmd), root, units)
		out.Conflicts = a.statusConflicts(CmdContext(cmd), projectPath)
		if out.BothChanged, err = a.ContextConflicts(CmdContext(cmd), root); err != nil {
			return err
		}
		out.Warnings = a.unsafeTargetWarnings(proj, root, localeFilter)
		a.WarnInertRecipeFields(cmd, proj)
		a.WarnStoreLocaleDrift(cmd, projectPath)
		out.limit = output.TextLimit(cmd)
		return output.Print(cmd, out)
	})
}

// statusKept is what the project snapshot keeps of a status report: the
// coverage of each language and the source readiness, computed from the
// content, the checks and the stores.
type statusKept struct {
	Locales []LocaleCoverage `json:"locales"`
	Source  SourceCoverage   `json:"source"`
}

// statusInputFiles are the files a status report reads: each unit's source and
// translation, present or not, and each source unit's file.
func statusInputFiles(units, srcUnits []VerifyUnit) []string {
	files := make([]string, 0, 2*len(units)+len(srcUnits))
	for _, u := range units {
		files = append(files, u.SourcePath)
		if u.TargetPath != "" {
			files = append(files, u.TargetPath)
		}
	}
	for _, u := range srcUnits {
		files = append(files, u.SourcePath)
	}
	return files
}

// appendServerStatus merges the connected-server delta into the status output
// when the recipe binds a convergence venue and the bowrain plugin is
// installed. It shells the plugin's `server-status --json --project=<recipe>`
// (subprocess dispatch: the cli module never imports bowrain) and folds the
// result under out.Server. The plugin is handed the recipe status resolved,
// so it reports on that project and never looks for one of its own. Any
// failure degrades to a one-line stderr warning and leaves the local report
// intact: a status command must never fail on a server hiccup.
func (a *App) appendServerStatus(cmd Command, recipePath string, proj *project.KapiProject, out *StatusOutput) {
	if _, ok := proj.Venue(); !ok {
		return
	}
	if a.PluginHost == nil {
		return
	}
	route := a.PluginHost.CommandRoute("server-status")
	if route == nil {
		return
	}
	raw, err := route.CaptureStdout(cmd.Context(), "--json", "--project="+recipePath)
	if err != nil {
		if !a.Quiet {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not read server status: %v\n", err)
		}
		return
	}
	var section StatusServerSection
	if err := json.Unmarshal(raw, &section); err != nil {
		if !a.Quiet {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not parse server status: %v\n", err)
		}
		return
	}
	out.Server = &section
}

// statusVenue derives the effective convergence venue for the status report.
// nil for a recipe that binds none (no ambiguity to report). With one bound,
// the venue is the server, and a note says when no installed plugin serves it,
// in which case `kapi up` fails.
func (a *App) statusVenue(proj *project.KapiProject) *StatusVenue {
	binding, ok := serverBinding(proj)
	if !ok {
		return nil
	}
	v := &StatusVenue{Venue: string(UpVenueServer), ConvergePolicy: binding.Converge}
	if problem := a.serverPluginProblem(serverUpCommand, binding.Key); problem != "" {
		v.Note = "this machine cannot start it: " + problem
	}
	return v
}

// AddStatusFlags registers the status command's flag surface on cmd. The
// cobra factory and embedded surfaces (tests, review queue readers) share it,
// so flag defaults stay identical everywhere.
func AddStatusFlags(cmd Command) {
	cmd.Flags().String("locale", "", "limit to a single target locale")
	cmd.Flags().String("source-lang", "", "source language (overrides the project's source_language)")
	cmd.Flags().Bool("review", false, "list the blocks awaiting review in every language, the source language among them, instead of the coverage grid; approve one with a decide operation sent to `kapi apply`")
	cmd.Flags().StringSlice("lang", nil, "with --review, list only these languages (repeatable, or comma-separated); the source language is one of them")
	cmd.Flags().Bool(earlierOriginalFlag, false, "with --review, list the approved translations that were made for an earlier version of the original, each beside both originals, instead of the blocks awaiting review")
	cmd.Flags().Bool("json", false, "output the structured result as JSON")
	output.AddAllFlag(cmd.Flags())
	cmd.Flags().Bool("ship", false, "emit the minimal ship.json picker manifest (locale → {shippable, state, not_governed}) instead of the coverage grid; state is established (approved by a person), translated, withheld or not_gated, and a language picker offers only shippable locales and badges the ones not approved as AI-translated")
	cmd.Flags().String("emit", "", "with --ship, write the manifest to this path (e.g. ship.json) instead of stdout")
}
