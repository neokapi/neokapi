package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/core/tool"
	appconfig "github.com/neokapi/neokapi/host/config"
	"github.com/neokapi/neokapi/host/credentials"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/memory"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// UpPlanScope is the planned work for one (collection, locale) scope: the units
// a convergence pass would spend work on, split by why they are work, how many of
// them an exact content-memory hit would cover, and what remains for AI
// translation with a rough token estimate.
//
// The three work axes partition the scope's work, so MissingTarget + Stale +
// Unanswered always equals MemoryExact + Drafts + AIRemaining + OutOfReach +
// Held: every unit the plan counts is recycled, served from a stored draft,
// drafted, beyond what the configured flow can do, or ready in a language that
// waits for a person. A unit that is none of the five is not work: it holds a
// target and no decision of its has moved. The corpus answers its source, so the
// pass fills it from the project's own record at no cost, or the pass serves the
// draft that the file has already (InFiles).
type UpPlanScope struct {
	Locale     string `json:"locale,omitempty"`
	Collection string `json:"collection,omitempty"`
	// MissingTarget is the count of translatable units with no committed
	// target for the locale.
	MissingTarget int `json:"missing_target"`
	// MemoryExact is the count of counted units the content memory answers on
	// the rule recycle fills by: an unambiguous exact match, or a cosmetic edit
	// of an approved source. The name predates cosmetic reuse and is kept
	// because it is a field of the plan's JSON.
	MemoryExact int `json:"memory_exact"`
	// Drafts is the count of counted units the pass serves from the project
	// block store instead of a provider. The drafting step already holds a
	// translation of the unit's current source, made under the configuration it
	// would send now and the governing context in force, so it reuses that
	// answer and calls nobody (blockstore.TargetOverlay.ReusableFor). A parked
	// locale's whole draft set reads this way on the run after the one that
	// drafted it. They carry no token estimate.
	//
	// The question is put to a producer built the way the run builds one
	// (tool.StoredTargetReuser), so the plan and the run answer it from one
	// function. Where no producer can be built, a unit stays under AIRemaining:
	// the plan is an upper bound on what a run can spend.
	Drafts int `json:"drafts,omitempty"`
	// OlderPrompt is the count of counted units whose stored AI translation
	// was made with an older prompt contract and would serve if kept
	// (tool.OlderPromptReuser). Kept, they are counted under Drafts as well;
	// translated again (--redraft=redraft), under AIRemaining.
	OlderPrompt int `json:"older_prompt,omitempty"`
	// OlderPromptTokens is about how many tokens translating the OlderPrompt
	// units again takes, counted as TokenEstimate is. Zero for a flow that
	// calls no provider.
	OlderPromptTokens int `json:"older_prompt_tokens,omitempty"`
	// AIRemaining is the count of counted units left for AI translation after
	// content-memory leverage and stored drafts: the provider calls a run
	// makes.
	AIRemaining int `json:"ai_remaining"`
	// Stale is the count of units with a committed target made from source
	// wording that has since changed. The run drafts
	// them again (recycle against the new wording, AI for the remainder), so
	// they are priced into MemoryExact, AIRemaining and TokenEstimate as a unit
	// with no target is. They are also reported on their own, apart from
	// MissingTarget: missing work ends when the loop finishes it, and stale
	// work also owes a review where a person had decided the unit.
	Stale int `json:"stale,omitempty"`
	// Unanswered is the count of units with a committed target that the
	// project content memory does not answer. No decision of theirs has moved,
	// but the corpus holds no exact answer for their source, so `recycle`
	// cannot fill them and the pass drafts them again over what is on disk.
	//
	// It is kept apart from Stale. Stale means a decision's basis moved, and it
	// drives `blocked: stale`, the review worklist and shipping. A produced
	// unit the record never paired is none of that, and the run summary's
	// re-draft count is the decision-based coverage tally.
	Unanswered int `json:"unanswered,omitempty"`
	// OutdatedFiles counts the translated files that still hold a text their
	// source no longer has, or have its texts in another order. The run writes
	// them from the source again, which costs nothing by itself.
	OutdatedFiles int `json:"outdated_files,omitempty"`
	// OutOfReach is the count of counted units the configured flow has no step
	// that could produce: the corpus does not answer them and the flow drafts
	// nothing, so a run would leave them exactly as they are.
	//
	// They are neither leverage nor AI work, and pricing them was the whole
	// defect: a recipe whose flow is exact-match content-memory reuse and
	// nothing else was quoted a provider bill for every unit the memory missed,
	// then made zero provider calls (#1866).
	OutOfReach int `json:"out_of_reach,omitempty"`
	// Held is the count of counted units whose translation is ready, as an
	// exact content-memory match or a stored draft, in a language whose files
	// the next run does not write because it waits for a person
	// (waitsForPerson). A run changes nothing for them, so they are counted here
	// and not under MemoryExact or Drafts.
	Held int `json:"held,omitempty"`
	// InFiles is the count of units whose stored draft is in the language file
	// already, with the source it was made for. A run writes the same
	// translation again and the unit waits for a person, so it is no work and
	// no other field counts it.
	InFiles int `json:"in_files,omitempty"`
	// inFilesOlder is how many of InFiles are in OlderPrompt too.
	inFilesOlder int
	// LeftForPerson is the count of units whose source changed after somebody
	// wrote their translation. A run leaves them as they are, so they are no work
	// of it and no other field counts them.
	LeftForPerson int `json:"left_for_person,omitempty"`
	// ToTranslate is the count of units the next run works on: the counted
	// units without Held. Every surface that offers a run states this number.
	ToTranslate int `json:"to_translate"`
	// held is Held by the kind of each unit, and heldOlder the ones of them that
	// are in OlderPrompt too.
	held, heldOlder unitKinds
	// storedReady are the units of Drafts that move to Held when the language
	// waits for a person, and olderReady the ones of them made with an older
	// prompt.
	storedReady, olderReady unitKinds
	// withheldReady is the count of units whose translation is in the workspace
	// home and needs no other: a person approved it, or the content memory has
	// it. The next run writes them to the file when the language ships, and
	// changes nothing for them before.
	withheldReady int
	// UnreadTargets is the count of units the plan cannot price. The run works
	// on them when it passes over their language. The files show no reason why
	// it should, and the checks that could give one read the project store,
	// which this checkout does not have yet. `kapi up` creates the store before
	// it prices its run, so its own line counts none.
	UnreadTargets int `json:"unread_targets,omitempty"`
	// TokenEstimate is about how many tokens the requests for the remaining AI
	// work take, input and output (aitools.RequestTokens). For machine
	// translation it counts the source text alone. It leaves out the tokens a
	// model uses to reason.
	TokenEstimate int `json:"token_estimate"`
}

// UpPlanOutput is the structured result of `kapi up --plan`: the dry-run work
// plan per (collection, locale), with totals. No provider calls are made and
// nothing is written.
type UpPlanOutput struct {
	Flow string `json:"flow,omitempty"`
	// FlowDrafts reports whether the flow contains any step that produces a
	// target other than by content-memory recycling. False means the flow
	// recycles and nothing else, so every unit the corpus does not answer is
	// out of reach of this run.
	FlowDrafts bool `json:"flow_drafts"`
	// FlowCallsProvider reports whether producing a target under this flow
	// reaches an AI or machine-translation provider. False means the run makes
	// no provider calls and spends nothing, whatever a default provider is
	// configured to.
	FlowCallsProvider bool          `json:"flow_calls_provider"`
	Scopes            []UpPlanScope `json:"scopes"`
	Totals            UpPlanScope   `json:"totals"`
	// Provider is the AI provider a converge run would use, as the run
	// resolves it.
	Provider string `json:"provider,omitempty"`
	// Credential is what the run would say when it stops for want of that
	// provider's credential (none saved or set, or the named one missing),
	// and "" when the credential is available.
	Credential string `json:"credential,omitempty"`
	// Providers is set when target languages differ in what they use (a
	// per-language preset): one group per distinct answer. Provider and
	// Credential then summarize the groups.
	Providers []UpPlanProviderGroup `json:"providers,omitempty"`
	// Subscription is true when that provider bills a personal subscription
	// (claude-code): the token estimate is scale, not a metered API cost.
	Subscription bool `json:"subscription,omitempty"`
	// Monolingual reports a project that resolves no target locale: there is no
	// per-language work to price. An empty Scopes list otherwise means the work
	// is already done, or, with UnreadTargets set, that the plan has not been
	// able to judge it yet. The three must not read the same.
	Monolingual bool `json:"monolingual,omitempty"`
	// NoTargets reports a project that declares target languages but has no
	// collection with a target path, so a run writes no translation. An empty
	// Scopes list then means there is nowhere to write, not that the work is done.
	NoTargets bool `json:"no_targets,omitempty"`
	// Warnings name what the plan could not price, such as a declared file in a
	// format no installed reader opens (check.WarningFormatNoReader). A run sets
	// that content aside.
	Warnings []check.Warning `json:"warnings,omitempty"`
	// Drift is the project store's standing against the source files on disk:
	// the files changed or removed since the store last read them, or a store
	// that is missing or was written by another kapi version. A run reads
	// those files again before its first pass, unless it runs with
	// --no-extract. A plan reports a missing store and creates none.
	Drift project.StoreDrift `json:"drift"`
	// Redraft is what the run does with the stored AI translations made with
	// an older prompt (Totals.OlderPrompt): keep or redraft. Empty when
	// --redraft did not say, which keeps them unless a person at a terminal
	// answers otherwise.
	Redraft string `json:"redraft,omitempty"`
	// Note documents the estimation method for agents reading the JSON.
	Note string `json:"note"`
	// readNothing says every unit the plan resolved was set aside, so an empty
	// plan is one over nothing it could read rather than one with nothing to do.
	readNothing bool
	// upToDate says the run would pass over no language: each one's coverage
	// is where the run leaves it (localesNeedingPass), so an empty plan is one
	// over a project with nothing to draft, whatever the content memory holds.
	upToDate bool
	// inFilesOf is the languages with units in InFiles.
	inFilesOf []string
	// waiting counts the stale units of those languages that have a new translation
	// in place of a decided one (LocaleCoverage.StaleAwaitingReview without the
	// units in LeftForPerson). Each of them waits for a person.
	waiting int
}

// upPlanNote is the estimation-method disclosure carried in the output.
const upPlanNote = "Content-memory leverage counts exact-hash hits only. " + upPlanTokens

// upPlanTokens states what the token estimate counts.
const upPlanTokens = "The token estimate is approximate. It counts the instructions, the voice, the blocks and the translations of the AI requests. It leaves out the tokens a model uses to reason."

// upPlanSubscriptionNote replaces the metered-cost framing when the resolved
// provider bills a personal subscription instead of per-token API usage.
const upPlanSubscriptionNote = "AI work runs on your Claude subscription, so the tokens show the size of the work and are not billed one by one. " + upPlanNote

// FormatText renders the plan as a table.
func (o UpPlanOutput) FormatText(w io.Writer) error {
	defer writeSetAside(w, o.Warnings)
	defer writeDrift(w, o.Drift)
	if o.Monolingual {
		fmt.Fprintln(w, "No target languages configured: `kapi up` reconciles the source. It seeds the committed context, re-extracts the working tree and refreshes the occurrence graph. Nothing is translated and no provider is called.")
		return nil
	}
	if o.NoTargets {
		fmt.Fprintln(w, "Nothing to translate: no collection has a target path, so a run writes no translations. Add `target:` to a collection in kapi.yaml to set where its translations go.")
		return nil
	}
	if len(o.Scopes) == 0 {
		if unread, _ := setAsideCounts(o.Warnings); o.readNothing && unread > 0 {
			fmt.Fprintln(w, "Nothing was priced: no installed reader opens this project's content, so a run would converge nothing.")
			return nil
		}
		if n := o.Totals.UnreadTargets; n > 0 {
			fmt.Fprintf(w, "%d block(s) not priced: they have no match in the content memory, and this checkout "+
				"has no project store yet, so whether a run drafts them is not known. "+
				"`kapi up` creates the store and states its price before it drafts.\n", n)
			return nil
		}
		if n := o.Totals.InFiles; n > 0 {
			fmt.Fprintf(w, "Nothing to translate: %d translation(s) are in the language files, and %s. "+
				"`kapi status --review` lists them.\n", n, waitForPerson(o.inFilesOf))
			for _, note := range o.personNotes() {
				fmt.Fprintf(w, "\n  %s\n", note)
			}
			o.writeOlderPrompt(w)
			return nil
		}
		if notes := o.personNotes(); len(notes) > 0 {
			fmt.Fprintf(w, "Nothing to translate. %s\n", strings.Join(notes, "\n\n  "))
			return nil
		}
		if o.upToDate {
			fmt.Fprintln(w, "Nothing to do: every language is up to date, so a run drafts nothing.")
			return nil
		}
		if len(o.Warnings) > 0 {
			fmt.Fprintln(w, "Nothing to do in the rest of the project: every block there has a committed target with a match in the project's content memory.")
			return nil
		}
		fmt.Fprintln(w, "Nothing to do: every block has a committed target with a match in the project's content memory.")
		return nil
	}
	fmt.Fprintf(w, "Plan for flow %q (dry run: nothing written, no provider calls):\n\n", o.Flow)
	first := "locale"
	for _, s := range o.Scopes {
		if s.Collection != "" {
			first = "locale/collection"
			break
		}
	}
	t := output.NewTable(w).Accent(0).
		Headers(first, "missing", "stale", "unanswered", "content memory exact",
			"stored AI translations", "drafted by flow", "out of reach", "held", "~tokens")
	for _, s := range o.Scopes {
		scope := s.Locale
		if s.Collection != "" {
			scope = s.Locale + "/" + s.Collection
		}
		t.Rowf(scope, s.MissingTarget, s.Stale, s.Unanswered, s.MemoryExact,
			s.Drafts, s.AIRemaining, s.OutOfReach, s.Held, compactTokens(s.TokenEstimate))
	}
	t.Rowf("total", o.Totals.MissingTarget, o.Totals.Stale, o.Totals.Unanswered,
		o.Totals.MemoryExact, o.Totals.Drafts, o.Totals.AIRemaining, o.Totals.OutOfReach, o.Totals.Held, compactTokens(o.Totals.TokenEstimate))
	t.Render()
	if o.Totals.Held > 0 {
		fmt.Fprintf(w, "\n  %d translation(s) are ready and not in the language files: %s.\n",
			o.Totals.Held, o.heldWaits())
		fmt.Fprintln(w, "  `kapi status --review` lists them.")
	}
	work := o.Totals.work()
	if work.stale > 0 {
		fmt.Fprintf(w, "\n  %d block(s) stale: their source reads differently now than when the translation was made. ", work.stale)
		if o.FlowDrafts {
			fmt.Fprintln(w, "They are re-drafted against the current source (priced above) and return to review "+
				"un-approved. See `kapi status --review`.")
		} else {
			fmt.Fprintln(w, "This run drafts nothing, so they keep the earlier translation unless the content memory "+
				"has a match for the new source.")
		}
	}
	if n := o.Totals.LeftForPerson; n > 0 {
		fmt.Fprintf(w, "\n  %s\n", leftForPersonNote(n))
	}
	if o.Totals.OutdatedFiles > 0 {
		fmt.Fprintf(w, "\n  %d translated file(s) contain a block the source no longer has, or contain its blocks in another order. "+
			"The run writes them from the source again.\n", o.Totals.OutdatedFiles)
	}
	if work.unanswered > 0 {
		fmt.Fprintf(w, "\n  %d block(s) unanswered: they have a target the project's content memory does not "+
			"account for, so the pass drafts them (priced above) and the draft replaces what is on disk.\n",
			work.unanswered)
	}
	if o.Totals.Drafts > 0 {
		fmt.Fprintf(w, "\n  %d block(s) served from stored AI translations: the project store already contains a translation "+
			"of their current source, made under the configuration and governing context this run would use, "+
			"so the pass reuses it and calls no provider for them.\n", o.Totals.Drafts)
	}
	if n := o.Totals.InFiles; n > 0 {
		fmt.Fprintf(w, "\n  %d other translation(s) are in the language files already. A run leaves them as they are.\n", n)
	}
	o.writeOlderPrompt(w)
	if n := o.Totals.UnreadTargets; n > 0 {
		fmt.Fprintf(w, "\n  %d block(s) are not priced: they have no match in the content memory, and this checkout "+
			"has no project store yet, so whether a run drafts them is not known.\n", n)
	}
	if o.Totals.OutOfReach > 0 {
		fmt.Fprintf(w, "\n  %d block(s) out of reach of flow %q: it has no step that would produce them, "+
			"so this run leaves them as they are. They are not priced. Add a drafting step, or "+
			"converge them at a venue whose flow has one.\n", o.Totals.OutOfReach, o.Flow)
	}
	// The flow determines whether there is a bill at all, so it is read before the
	// configured default: naming a provider for a flow that never calls one is
	// how a run with no credentials was quoted 487k tokens (#1866).
	if !o.FlowCallsProvider {
		if o.Totals.AIRemaining > 0 {
			fmt.Fprintf(w, "\n  Flow %q produces its drafts locally: no provider is called and nothing is spent.\n", o.Flow)
		} else {
			fmt.Fprintf(w, "\n  Flow %q calls no provider, so this run spends nothing.\n", o.Flow)
		}
		fmt.Fprintf(w, "\n%s\n", o.Note)
		return nil
	}
	// Always name the provider a run would resolve. A plan exists to answer
	// "what will this do", and which provider does the work is part of that,
	// it is also the fastest way to see that a configured default is being
	// picked up, which is exactly what silently failed before.
	switch {
	case len(o.Providers) > 1:
		fmt.Fprintf(w, "\n  AI provider by language:\n")
		for _, g := range o.Providers {
			line := g.Provider
			if g.Credential != "" {
				line += ". The run would stop before drafting: " + g.Credential
			}
			fmt.Fprintf(w, "    %s: %s\n", strings.Join(g.Locales, ", "), line)
		}
	case o.Credential != "":
		fmt.Fprintf(w, "\n  AI provider: %s. The run would stop before drafting: %s\n", o.Provider, o.Credential)
	case o.Subscription:
		fmt.Fprintf(w, "\n  AI provider: %s, running on your Claude subscription (no per-token API cost).\n", o.Provider)
	case o.Provider != "":
		fmt.Fprintf(w, "\n  AI provider: %s\n", o.Provider)
	default:
		fmt.Fprintf(w, "\n  AI provider: none configured. Run `kapi models setup`, or `kapi models default <model>`.\n")
	}
	fmt.Fprintf(w, "\n%s\n", o.Note)
	return nil
}

// writeOlderPrompt states what a run does with the AI translations made with an
// older prompt. It prints nothing when there are none.
func (o UpPlanOutput) writeOlderPrompt(w io.Writer) {
	n := o.Totals.OlderPrompt
	if n == 0 {
		return
	}
	if o.Redraft == string(tool.OlderPromptRedraft) {
		fmt.Fprintf(w, "\n  %d AI translation(s) made with an older prompt are translated again (--redraft=redraft, priced above).\n", n)
		return
	}
	fmt.Fprintf(w, "\n  %d AI translation(s) made with an older prompt are kept and served (counted above). "+
		"Translating them again costs ≈%s tokens: run with --redraft=redraft.\n", n, compactTokens(o.Totals.OlderPromptTokens))
}

// leftForPersonNote states what a run does with the units of
// UpPlanScope.LeftForPerson.
func leftForPersonNote(n int) string {
	return fmt.Sprintf("%d block(s) wait for a person: their source changed after somebody wrote the translation, "+
		"and a run leaves them as they are. `kapi status --review` lists them.", n)
}

// personNotes states what waits for a person in the languages that need no pass.
func (o UpPlanOutput) personNotes() []string {
	var notes []string
	if n := o.Totals.LeftForPerson; n > 0 {
		notes = append(notes, leftForPersonNote(n))
	}
	if o.waiting > 0 {
		notes = append(notes, newTranslationNote(o.waiting))
	}
	return notes
}

// newTranslationNote states what the units of UpPlanOutput.waiting wait for.
func newTranslationNote(n int) string {
	return fmt.Sprintf("%d block(s) have a new translation since their source changed, "+
		"and wait for a person. `kapi status --review` lists them.", n)
}

// heldWaits is the languages with units in Held and what they wait for.
func (o UpPlanOutput) heldWaits() string {
	var out []string
	for _, s := range o.Scopes {
		if s.Held > 0 && !slices.Contains(out, s.Locale) {
			out = append(out, s.Locale)
		}
	}
	return waitForPerson(out)
}

// waitForPerson is locales and that they wait for a person.
func waitForPerson(locales []string) string {
	verb := "waits"
	if len(locales) > 1 {
		verb = "wait"
	}
	return strings.Join(locales, ", ") + " " + verb + " for a person"
}

// writeDrift states the project store's drift from the source files, which
// a run reads again before its first pass. A store that matches the files
// prints nothing.
func writeDrift(w io.Writer, d project.StoreDrift) {
	var why string
	switch {
	case d.StoreMissing:
		why = "the project store has not read the source files yet"
	case d.VersionStale:
		why = "the project store was written by another kapi version"
	case len(d.Changed) > 0 || len(d.Removed) > 0:
		why = fmt.Sprintf("%d source file(s) changed and %d removed since the project store read them",
			len(d.Changed), len(d.Removed))
	default:
		return
	}
	fmt.Fprintf(w, "\n  Source drift: %s, so a run reads the source files before its first pass.\n", why)
}

// writeSetAside lists the content a plan or a run set aside, such as a file no
// installed reader opens, and the notes on what it wrote, after everything else
// the output reports.
func writeSetAside(w io.Writer, warnings []check.Warning) {
	if len(warnings) == 0 {
		return
	}
	fmt.Fprintln(w)
	for _, warning := range warnings {
		about := "Set aside"
		if warning.Code == check.WarningTwoSpellings {
			about = "Note"
		}
		fmt.Fprintf(w, "  %s: %s.\n", about, warning.Message)
	}
}

// runUpPlan is `kapi up --plan`: a read-only dry run of the convergence work.
// For every (collection, locale) scope it counts the units missing a target,
// estimates content-memory leverage by exact-hash lookup against the project content memory, and
// estimates the tokens of the AI requests for the remainder. It makes no
// provider calls and writes nothing, not even the block store.
func (a *App) runUpPlan(cmd Command, proj *project.KapiProject, projectPath string) error {
	if cmd.Context() == nil {
		cmd.SetContext(context.Background())
	}
	prog := a.StartProgress(cmd, "planning the run")
	defer prog.Done()
	ctx := cmd.Context()

	// The plan is priced in the language the run would work in, which is the
	// recipe's unless --source-lang names another (host/sourcelang.go).
	a.ResolveSourceLang(proj.Defaults.SourceLanguage)
	a.ResolveEncoding(proj.Defaults.Encoding)

	plan, err := a.computeProjectPlan(ctx, proj, projectPath, plannedUp(cmd))
	if err != nil {
		return err
	}
	prog.Done()
	return output.Print(cmd, plan)
}

// planRun is what a plan knows of the run it prices: the command that names
// the project, nil for one that names projectPath with -p, and whether the run
// skips the bound checks (--no-checks).
type planRun struct {
	cmd      Command
	noChecks bool
	// materialize is the run's --materialize: it writes a language's files once
	// the language ships, whatever the recipe sets.
	materialize bool
	// spec plans this flow in place of the one `kapi up` runs (a `kapi run`
	// of a named flow), already resolved with the run's configuration.
	spec *flow.StepsSpec
	// allLocales prices every target language, for a run of a named flow. It
	// passes over all of them rather than the ones convergence's first pass
	// picks, and reads no committed translation into the content memory.
	allLocales bool
}

// plannedUp is the run `kapi up` makes under the flags cmd carries.
func plannedUp(cmd Command) planRun {
	run := planRun{cmd: cmd, noChecks: BoolFlag(cmd, "no-checks"), materialize: BoolFlag(cmd, "materialize")}
	if BoolFlag(cmd, "recycle-only") {
		run.spec = RecycleOnlyFlowSpec()
	}
	return run
}

// runConfig is the run flags' tool config the plan's flow resolves with, so
// `kapi up --plan --provider demo` prices the flow `kapi up --provider demo`
// runs. Nil without a command.
func (r planRun) runConfig() map[string]any {
	if r.cmd == nil {
		return nil
	}
	return runFlagToolConfig(r.cmd)
}

// computeProjectPlan resolves the project's units, binds the content memory a
// run would recycle from as a read-only leverage source, and derives the dry-run
// work plan. Shared by `kapi up --plan` and the exported UpPlan the desktop
// binds to.
func (a *App) computeProjectPlan(ctx context.Context, proj *project.KapiProject, projectPath string, run planRun) (UpPlanOutput, error) {
	root := filepath.Dir(projectPath)
	units, err := a.UnitsFromProject(proj, root, "")
	if err != nil {
		return UpPlanOutput{}, fmt.Errorf("resolve content: %w", err)
	}

	basis := upPlanBasis{root: root, projectPath: projectPath, runConfig: run.runConfig(), spec: run.spec}
	// A collection in a format no installed reader opens is left unpriced, and
	// the plan names it.
	basis.unread = a.newUnreadSetFor("priced")
	layout, lerr := project.LayoutFor(projectPath)
	if lerr != nil {
		return UpPlanOutput{}, fmt.Errorf("resolve project layout for %s: %w", projectPath, lerr)
	}
	// The plan checks that the store exists rather than opening it, because
	// opening creates it and a dry run leaves no `work/store.db` in the
	// checkout's state directory behind.
	held, _ := storage.Exists(layout.StorePath())
	db, err := a.planRecord(withExistingStoresOnly(ctx), &basis, proj, run, layout, held)
	if err != nil {
		return UpPlanOutput{}, err
	}
	// A project with no store has read nothing yet: every source file is
	// drift, and the run's first extraction reads them all.
	drift := project.StoreDrift{StoreMissing: true}
	if db != nil {
		basis.docs = a.documentIndexOrEmpty(ctx, layout.Root)
		// The stored drafts a pass would serve instead of calling a provider
		// live in the same store, and only there: past the stat above the store
		// exists, so asking it creates nothing.
		basis.store = a.storedTargetStore(ctx, layout.Root)
		if !run.allLocales {
			passing, cov, perr := a.planPassingLocales(ctx, run, proj, projectPath, units, basis.unread)
			if perr != nil {
				return UpPlanOutput{}, perr
			}
			basis.passing, basis.waiting = passing, map[string]int{}
			for _, c := range cov {
				if !passing[c.Locale] {
					basis.waiting[c.Locale] += c.StaleAwaitingReview + c.OriginalChanged
				}
			}
			if deliveryIsGated(proj, ConvergeOptions{materialize: run.materialize}) {
				basis.delivery = cov
				if basis.ships, err = a.keptAtTheirGate(ctx, layout.Root, cov); err != nil {
					return UpPlanOutput{}, err
				}
			}
		}
		resolved, rerr := project.NewProjectContext(proj, projectPath).ResolveContent(a.FormatReg)
		if rerr != nil {
			return UpPlanOutput{}, fmt.Errorf("resolve content: %w", rerr)
		}
		drift = db.DetectStoreDrift(ctx, resolved)
	} else if !run.allLocales {
		if basis.certain, err = a.planCertainLocales(withExistingStoresOnly(ctx), proj, root, units, basis.unread); err != nil {
			return UpPlanOutput{}, err
		}
	}

	plan, err := a.computeUpPlan(ctx, basis, proj, units)
	if err != nil {
		return plan, err
	}
	plan.Drift = drift
	plan.upToDate = basis.passing != nil && len(basis.passing) == 0
	plan.waiting = sumCounts(basis.waiting)
	plan.Warnings = basis.unread.warnings()
	// A source with no target a run can write (an unsafe name, or a target
	// that is a link out of the project) is passed over and named.
	plan.Warnings = append(plan.Warnings, a.unsafeTargetWarnings(proj, root, "")...)
	_, plan.readNothing = basis.unread.unitsSkipped(root, units)
	plan.Monolingual = !proj.DeclaresTargetLanguages()
	plan.NoTargets = !plan.Monolingual && !proj.WritesTargets()
	if err := a.applyPlanProvider(&plan, proj, projectPath, run.runConfig()); err != nil {
		return plan, err
	}
	return plan, nil
}

// keptAtTheirGate lists the languages of cov that ship, and of which the
// workspace home of the project at root keeps translations.
func (a *App) keptAtTheirGate(ctx context.Context, root string, cov []LocaleCoverage) (map[string]bool, error) {
	h, err := a.keptEditions(root).open(ctx, false)
	if err != nil || h == nil {
		return nil, err
	}
	heads, err := h.Store.Heads(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which translations wait for a delivery: %w", err)
	}
	withheld := map[string]bool{}
	for _, c := range cov {
		withheld[c.Locale] = withheld[c.Locale] || !c.Shippable
	}
	out := map[string]bool{}
	for _, head := range heads {
		if key, kerr := model.ParseEditionKey(head.Edition); kerr == nil {
			short, covered := withheld[string(key.Locale)]
			out[string(key.Locale)] = covered && !short
		}
	}
	return out, nil
}

// planRecord gives basis what the run knows of the committed translations when
// its first pass starts: the project's decisions, and the content memory with
// the committed translations in it. The run reads them into the memory first,
// so the plan takes the same reading (readCommittedRecord) and looks up in the
// memory as the reading leaves it. The two then agree on every text the memory
// answers and every text the record declines.
//
// It opens the store a checkout has and creates none. A checkout without one
// has decided nothing, and answers from the content memory and the block
// history the workspace holds for the project, if it holds any. A content
// memory that exists and cannot be read fails the plan: read as empty, it
// would price every unit as new work.
func (a *App) planRecord(ctx context.Context, basis *upPlanBasis, proj *project.KapiProject, run planRun, layout project.Layout, hasStore bool) (*projectdb.DB, error) {
	var db *projectdb.DB
	var err error
	if hasStore {
		if db, err = a.ProjectDB(ctx, layout.Root); err != nil {
			return nil, fmt.Errorf("open project store at %s: %w. The plan's "+
				"leverage, token and cost figures are computed against it, so they would understate "+
				"the work and overstate the spend; fix or remove the store before planning",
				layout.StorePath(), err)
		}
	}
	reviewed, err := a.loadReviewedCorrections(ctx, proj, layout.Root)
	if err != nil {
		return nil, fmt.Errorf("read the project's decisions: %w", err)
	}
	var view memory.Store
	if db != nil {
		view = projector.MemoryView(db)
	} else {
		shared, raw, serr := a.existingContext(ctx, layout.Root)
		if serr != nil {
			return nil, fmt.Errorf("open the project's context: %w", serr)
		}
		if shared != nil {
			view = shared.MemoryView()
			if err := reviewed.loop.readFrom(raw); err != nil {
				return nil, err
			}
		}
	}
	basis.reviewed = reviewed
	held, _ := view.(recordMemory)
	var read recordReading
	// A run that prints its change set, and a run of a named flow, draw on the
	// memory as it stands.
	if !run.allLocales && a.printOps == nil {
		if read, err = a.readCommittedRecord(ctx, db, held, reviewed, proj, basis.projectPath, layout.Root, nil); err != nil {
			return nil, fmt.Errorf("read the committed translations: %w", err)
		}
	}
	basis.memory = read.after(held)
	return db, nil
}

// planPassingLocales is the set of languages the run's first pass works on:
// those whose coverage, derived as the run derives it before that pass
// (deriveCoverage, with the bound checks unless the run skips them), holds
// work (localesNeedingPass). A pass drafts every unit of a language it works
// on that the content memory does not answer, and a language it does not work
// on keeps what it holds, so only the languages in this set have work to
// price. It is asked only of a project with a store: coverage reads the
// project's decisions, and opening the store to read them would create it.
//
// The coverage is returned with the set.
func (a *App) planPassingLocales(ctx context.Context, run planRun, proj *project.KapiProject, projectPath string, units []VerifyUnit, unread *UnreadSet) (map[string]bool, []LocaleCoverage, error) {
	root := filepath.Dir(projectPath)
	cmd := run.cmd
	if cmd == nil {
		cmd = projectCommand(ctx, "up", projectPath)
	}
	var excl *CheckExclusions
	if !run.noChecks {
		var err error
		if excl, err = a.loopCheckExclusions(ctx, cmd, proj, root, units, unread); err != nil {
			return nil, nil, err
		}
	}
	cov, err := a.shipCoverage(ctx, proj, root, units, excl, unread)
	if err != nil {
		return nil, nil, err
	}
	locales := unitLocales(units)
	unstamped, err := a.unstampedDrafts(ctx, root, locales)
	if err != nil {
		return nil, nil, err
	}
	return localeSet(localesNeedingWork(cov, locales, unstamped)), cov, nil
}

// planCertainLocales is the languages a run is certain to pass over in a
// checkout with no project store: those whose files alone show work. The checks
// resolve the project's terms out of the store, so the plan runs none. A
// finding only ever adds a language to the ones a run passes over, so what the
// files show stands, and of every other language the plan cannot tell.
func (a *App) planCertainLocales(ctx context.Context, proj *project.KapiProject, root string, units []VerifyUnit, unread *UnreadSet) (map[string]bool, error) {
	cov, err := a.shipCoverage(ctx, proj, root, units, nil, unread)
	if err != nil {
		return nil, err
	}
	return localeSet(localesNeedingPass(cov, unitLocales(units))), nil
}

// unitLocales is the target languages of units, each once, in their order.
func unitLocales(units []VerifyUnit) []model.LocaleID {
	var locales []model.LocaleID
	seen := map[string]bool{}
	for _, u := range units {
		if !seen[u.Locale] {
			seen[u.Locale] = true
			locales = append(locales, model.LocaleID(u.Locale))
		}
	}
	return locales
}

// localeSet is locales as a set.
func localeSet(locales []model.LocaleID) map[string]bool {
	set := make(map[string]bool, len(locales))
	for _, loc := range locales {
		set[string(loc)] = true
	}
	return set
}

// UpPlanProviderGroup is the target languages that use the same providers
// and get the same answer about their credential.
type UpPlanProviderGroup struct {
	Locales    []string `json:"locales"`
	Provider   string   `json:"provider"`
	Credential string   `json:"credential,omitempty"`
}

// applyPlanProvider annotates a plan with the AI providers the converge run's
// steps call, and with what the run would say when a step's credential is
// missing. It asks the run's own decision (specAISetup, the check `kapi up`
// makes before its first pass, then credentials.MissingCredential and
// credentials.CredentialProvider, which follow ResolveCredentials): a step's
// own config, the run flags, the recipe's presets, the stored default, a
// saved credential or a provider key in the environment, then the tool's
// default. Nothing reads a saved key: the decision reads the credential
// store's metadata only.
//
// When the one provider bills a personal subscription (claude-code), the
// plan swaps the metered-cost framing for "runs on your
// Claude subscription" in both text and JSON.
//
// A flow that reaches no provider is left unannotated: which provider the app
// would resolve is not a fact about a run that will never call one.
func (a *App) applyPlanProvider(plan *UpPlanOutput, proj *project.KapiProject, projectPath string, runConfig map[string]any) error {
	if !plan.FlowCallsProvider {
		return nil
	}
	cf, err := convergeFlowSpec(proj, filepath.Dir(projectPath), runConfig)
	if err != nil {
		return err
	}
	locales, err := a.planTargetLocales(proj, projectPath)
	if err != nil {
		return err
	}
	bindings := recipePresets(proj)
	// One group per distinct answer, in the order the languages come.
	var groups []UpPlanProviderGroup
	for _, locale := range locales {
		g := a.localeProviders(cf, bindings, locale)
		if k := slices.IndexFunc(groups, func(o UpPlanProviderGroup) bool {
			return o.Provider == g.Provider && o.Credential == g.Credential
		}); k >= 0 {
			groups[k].Locales = append(groups[k].Locales, g.Locales...)
			continue
		}
		groups = append(groups, g)
	}
	if len(groups) == 0 {
		return nil
	}
	plan.Provider, plan.Credential = groups[0].Provider, groups[0].Credential
	if len(groups) > 1 {
		plan.Providers = groups
		var all []string
		for _, g := range groups {
			for p := range strings.SplitSeq(g.Provider, ", ") {
				if !slices.Contains(all, p) {
					all = append(all, p)
				}
			}
			if plan.Credential == "" {
				plan.Credential = g.Credential
			}
		}
		plan.Provider = strings.Join(all, ", ")
		return nil
	}
	if info, ok := aiprovider.ProviderInfoFor(aiprovider.ProviderID(plan.Provider)); ok && info.Subscription {
		plan.Subscription = true
		plan.Note = upPlanSubscriptionNote
	}
	return nil
}

// planTargetLocales is the target languages a run resolves presets for, as
// ProjectFlowAISetup resolves them; [""] for a project with no per-language
// presets, where every language answers alike.
func (a *App) planTargetLocales(proj *project.KapiProject, projectPath string) ([]model.LocaleID, error) {
	if len(proj.Defaults.Locales) == 0 {
		return []model.LocaleID{""}, nil
	}
	files, err := project.NewProjectContext(proj, projectPath).ResolveContent(a.FormatReg)
	if err != nil {
		return nil, err
	}
	if targets := contentTargetLocales(proj.Defaults, files); len(targets) > 0 {
		return targets, nil
	}
	return []model.LocaleID{""}, nil
}

// localeProviders is what the converge run's AI steps use for one target
// language: the providers they call, and what the run would say when a step's
// credential is missing (with the --api-key advice kapi up prints).
func (a *App) localeProviders(cf convergeFlow, bindings *ProjectBindings, locale model.LocaleID) UpPlanProviderGroup {
	g := UpPlanProviderGroup{}
	if locale != "" {
		g.Locales = []string{string(locale)}
	}
	var providers []string
	var missing error
	for _, step := range cf.spec.Steps {
		name := registry.ToolID(step.Tool)
		cfg := a.applyBindingsFor(bindings, step.Tool, a.ToolReg.Schema(name), step.Config, string(locale))
		info := a.ToolReg.ResolveToolInfo(name, cfg)
		if info == nil || !slices.Contains(info.Requires, schema.RequiresCredentials) {
			continue
		}
		cfg = appconfig.ApplyAIToolDefaults(a.Config, step.Tool, info.Requires, maps.Clone(cfg))
		if p := credentials.CredentialProvider(a.Credentials, step.Tool, info.Requires, cfg); !slices.Contains(providers, p) {
			providers = append(providers, p)
		}
		// A step that names no provider is not refused before the run; the
		// run stops when the step is built, with the resolver's error.
		if err := credentials.MissingCredential(a.Credentials, step.Tool, info.Requires, cfg); err != nil && missing == nil {
			missing = err
		}
	}
	// A provider the recipe or a flag names is refused before the first
	// pass, in these words.
	if need := a.specAISetup(cf.spec, cf.name, bindings, []model.LocaleID{locale}); need.Kind == AISetupMissingCredential {
		missing = need.Err()
	}
	if missing != nil {
		g.Credential = credentials.WithAPIKeyFlag(missing).Error()
	}
	g.Provider = strings.Join(providers, ", ")
	return g
}

// UpPlan computes the dry-run convergence plan `kapi up --plan` reports, per
// (collection, locale): units missing a target, exact content-memory leverage, the
// remaining AI work, and an estimate of its tokens, for an embedding caller
// (the desktop's pre-flight dialog). It is read-only and self-contained: no
// provider calls, nothing written, state derived from the working tree on
// every call. sourceLang overrides the project's source language when
// non-empty.
func (a *App) UpPlan(ctx context.Context, projectPath, sourceLang string) (*UpPlanOutput, error) {
	a.InitRegistries()
	ctx = ctxOrBackground(ctx)
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	// Bounded to this call: the embedding caller's App outlives it and may plan a
	// different project next, which must not inherit this recipe's language.
	defer a.scopeSourceLang()()
	a.SourceLang = ResolveSourceLocale(sourceLang, proj.Defaults.SourceLanguage)

	plan, err := a.computeProjectPlan(ctx, proj, projectPath, planRun{})
	if err != nil {
		return nil, err
	}
	return &plan, nil
}

// upPlanFlow is what the plan needs to know about the flow a run would actually
// execute: which of the ways a unit can be produced this flow contains, and
// whether any of them costs a provider call.
//
// It is read out of the tool registry rather than matched on tool names, so a
// plugin's producer is classified by what it declares. A step that produces a
// target and reads the content memory is leverage. One that produces a target
// and calls out is spend. A flow of tools this binary does not know is planned
// the same way as the built-in one.
type upPlanFlow struct {
	// Name is the name the flow is registered as, and Spec its steps as the
	// pass executes them, from the same resolution the run makes
	// (convergeFlowSpec).
	Name string
	Spec *flow.StepsSpec
	// Label is how the run reports the flow.
	Label string
	// Recycles is true when a step fills a target from the content memory.
	Recycles bool
	// Drafts is true when a step produces a target some other way, an AI or
	// machine-translation provider, or a local transform.
	Drafts bool
	// CallsProvider is true when one of those drafting steps reaches a provider,
	// which is the only case a token estimate prices. A flow that drafts
	// locally (pseudo-translation, say) does the work and bills nothing.
	CallsProvider bool
}

// resolveUpPlanFlow resolves the flow `kapi up` would run for the project and
// reads its production capabilities off the tool registry. It resolves the flow
// exactly as RunDefaultFlowConverge does, including its errors: a plan that
// quotes figures for a run that cannot start is the same fault as a plan that
// quotes figures the run would not produce.
func (a *App) resolveUpPlanFlow(proj *project.KapiProject, projectDir string, runConfig map[string]any, spec *flow.StepsSpec) (upPlanFlow, error) {
	var cf convergeFlow
	if spec != nil {
		cf = convergeFlow{spec: spec}
	} else {
		var err error
		cf, err = convergeFlowSpec(proj, projectDir, runConfig)
		if err != nil {
			return upPlanFlow{Label: cf.label}, err
		}
	}
	out := upPlanFlow{Name: cf.name, Spec: cf.spec, Label: cf.label}

	for _, step := range cf.spec.Steps {
		s := a.ToolReg.Schema(registry.ToolID(step.Tool))
		if !toolProducesTarget(s) {
			continue
		}
		if ToolRequires(s, schema.RequiresMemory) {
			out.Recycles = true
			continue
		}
		out.Drafts = true
		if toolCallsProvider(s) {
			out.CallsProvider = true
		}
	}
	return out, nil
}

// toolProducesTarget reports whether the tool writes target-side content, the
// question that decides whether a step can close a pending unit at all.
func toolProducesTarget(s *schema.ComponentSchema) bool {
	if s == nil || s.ToolMeta == nil {
		return false
	}
	for _, p := range s.ToolMeta.Produces {
		if p.Type == schema.PortTarget && p.Side == model.SideTarget {
			return true
		}
	}
	return false
}

// toolCallsProvider reports whether running the tool reaches an external
// provider, the side effect a token estimate is an estimate of.
func toolCallsProvider(s *schema.ComponentSchema) bool {
	if s == nil || s.ToolMeta == nil {
		return false
	}
	return slices.Contains(s.ToolMeta.SideEffects, schema.SideEffectAPICall)
}

// upPlanBasis is what a plan is derived against besides the units themselves:
// the corpus a run would recycle from and the decisions it would read.
type upPlanBasis struct {
	// runConfig is the run flags' tool config the flow resolves with
	// (convergeFlowSpec).
	runConfig map[string]any
	// spec, when set, is the flow to plan in place of convergence's.
	spec *flow.StepsSpec
	// memory is the content memory as the run's first pass finds it, with the
	// committed translations read into it (planRecord).
	memory   *memory.Preview
	reviewed reviewedIndex
	// root is the project root a unit's source path is resolved against to name
	// the document its decision was recorded in.
	root string
	// projectPath is the recipe the plan is for, which the drafting producers
	// are built against when the store holds drafts to ask about.
	projectPath string
	// docs turns that path into the document's durable key, so a decision made
	// before the file was renamed still answers for it.
	docs DocumentIndex
	// store is the project block store holding the `targets/<locale>` overlays a
	// drafting step serves instead of calling out, or nil when the project has
	// none yet: nothing is stored, so nothing is reused.
	store blockstore.Store
	// unread collects the units whose source no installed reader opens. The plan
	// leaves them unpriced and names them.
	unread *UnreadSet
	// passing is the set of languages the run's first pass works on
	// (planPassingLocales), nil where the run passes over every language and
	// where the plan cannot tell.
	passing map[string]bool
	// waiting counts, for each language the pass leaves alone, the units with a
	// changed source that wait for a person.
	waiting map[string]int
	// ships are the languages that are at their gate, and of which the workspace
	// home keeps translations: the run writes them to the files, and no pass works
	// on them.
	ships map[string]bool
	// delivery is the coverage the run starts from, for a run that writes a
	// language's files only when the language ships (deliveryIsGated). It is nil
	// for a run that writes them as it goes, and where the plan cannot tell.
	delivery []LocaleCoverage
	// certain is set where the plan cannot tell, for a checkout with no project
	// store: the languages the run passes over for sure (planCertainLocales).
	certain map[string]bool
}

// computeUpPlan derives the per-scope work plan from the verify units, against
// the flow a run would execute: what that flow can produce is what the plan
// counts as work, and what it cannot is reported rather than priced.
func (a *App) computeUpPlan(ctx context.Context, basis upPlanBasis, proj *project.KapiProject, units []VerifyUnit) (UpPlanOutput, error) {
	fl, ferr := a.resolveUpPlanFlow(proj, basis.root, basis.runConfig, basis.spec)
	if ferr != nil {
		return UpPlanOutput{}, ferr
	}
	reuse := a.newPlanReuse(ctx, basis, proj, fl)
	defer reuse.close()
	tokens := a.newDraftTokens(ctx, proj, basis.projectPath, fl)

	type scopeKey struct{ Locale, Collection string }
	scopes := map[scopeKey]*UpPlanScope{}
	scopeFor := func(k scopeKey) *UpPlanScope {
		if s, ok := scopes[k]; ok {
			return s
		}
		s := &UpPlanScope{Locale: k.Locale, Collection: k.Collection}
		scopes[k] = s
		return s
	}

	rf := a.newReviewFeedbackIndex(proj, basis.root)
	source := model.LocaleID(a.SourceLocale())
	points := planPoints{app: a, proj: proj, root: basis.root, held: map[string]string{}}
	for _, u := range units {
		idle := basis.passing != nil && !basis.passing[u.Locale]
		if idle && basis.waiting[u.Locale] == 0 && !basis.ships[u.Locale] {
			// The run does not pass over this language, so nothing in it is
			// drafted, recycled or priced.
			continue
		}
		blocks, missing, over, berr := a.bilingualFile(ctx, u)
		if berr != nil {
			if errors.Is(berr, errTargetUnreadable) {
				continue // an unmeasurable target: coverage counts it by presence
			}
			if basis.unread.skipUnit(nil, berr, basis.root, u) {
				continue
			}
			return UpPlanOutput{}, berr
		}
		if missing {
			// No target file yet: every translatable source unit is pending.
			srcs, serr := a.readSource(ctx, u)
			if basis.unread.skipUnit(nil, serr, basis.root, u) {
				continue
			}
			if serr != nil {
				return UpPlanOutput{}, serr
			}
			blocks = srcs
		}
		s := scopeFor(scopeKey{Locale: u.Locale, Collection: u.Collection})
		if over.Outdated {
			s.OutdatedFiles++
		}
		// inFile says that the language has a file. The translation of one of its
		// blocks can be in the workspace home all the same (over.Withheld).
		inFile := false
		if !missing {
			_, serr := statIn(u.ProjectRoot, u.TargetPath)
			inFile = serr == nil
		}
		target := model.LocaleID(u.Locale)
		point, perr := points.of(u)
		if perr != nil {
			return UpPlanOutput{}, perr
		}
		recorded := basis.reviewed.document(basis.docs.Scope(basis.root, u.SourcePath), blocks, u.Locale)
		recorded.guessed = over.Guessed
		if idle {
			left := 0
			for _, b := range blocks {
				switch {
				case missing || !b.AsksForTranslation():
				case recorded.leftForPerson(b):
					left++
				case basis.ships[u.Locale] && over.Withheld[b]:
					s.withheldReady++
				}
			}
			// The coverage counts these among the units that wait too. The plan has
			// a note of its own for them, so each unit is in one note.
			s.LeftForPerson += left
			basis.waiting[u.Locale] = max(0, basis.waiting[u.Locale]-left)
			continue
		}
		// A unit a reviewer rejected is owed a new draft: recycling leaves it
		// for the drafter, so the corpus answering it changes nothing. One
		// rejected tool.MaxRejections times is left for a person.
		feedback, ferr := rf.forInputs(ctx, u.Locale, []string{u.SourcePath})
		if ferr != nil {
			return UpPlanOutput{}, ferr
		}
		feedbackRel := blockstore.SourceNamespace(basis.root, u.SourcePath)
		drafted, olderDrafted := tokens.forUnit(u, blocks), tokens.forUnit(u, blocks)
		for _, b := range blocks {
			if !b.AsksForTranslation() {
				continue
			}
			// "Already produced" is the shared run-aware presence question
			// (model.RunsHaveContent). Under TargetText() a target whose only run
			// is an inline code flattened to "" and counted as missing, so every
			// `kapi up` pass re-planned and re-translated a unit that was already
			// done, billed AI work on content that needed none.
			produced := !missing && model.RunsHaveContent(b.TargetRuns(target))
			// The pass is driven by the corpus, not by the target files: a recycle
			// step fills what the content memory answers exactly and a drafting
			// step produces the remainder (skip_matched). So this is the question
			// that decides what a unit costs, and it is put to every unit the plan
			// counts. It is a fact about the corpus alone, what the configured
			// flow does with the answer is decided below.
			answered := planMemoryExactHit(ctx, basis.memory, b, source, target, point)
			unitFeedback := feedback[tool.FeedbackUnitKey(feedbackRel, blockKey(b))]
			if unitFeedback.Held {
				continue
			}
			if produced && recorded.leftForPerson(b) {
				s.LeftForPerson++
				continue
			}
			if len(unitFeedback.Rejections) > 0 {
				answered = false
			} else if e, _, applies := recorded.grade(b); !missing && approvesTarget(e, applies) {
				answered = true // recycling keeps the approved translation the file holds
			}
			// A provider step leaves a text made of inline codes alone as it is
			// and asks for nothing, so such a unit is no work either.
			if !answered && fl.CallsProvider && aitools.NothingToDraft(b.SourceRuns()) {
				continue
			}
			if basis.certain != nil && !basis.certain[u.Locale] {
				// The run may leave this language alone.
				if !produced || !answered {
					s.UnreadTargets++
				}
				continue
			}
			var kind unitKinds
			switch {
			case !produced:
				kind.missing = 1
				s.MissingTarget++
			case recorded.basisFor(b) == basisStale:
				// A unit whose decision blessed wording that has since been
				// rewritten is drift the plan owes the reader, and reporting only
				// presence is what let an edited sentence read as converged while
				// its translation said something else.
				kind.stale = 1
				s.Stale++
			case answered:
				// Produced, current, and the corpus answers it: `recycle` fills the
				// unit from the project's own record and the AI step skips it.
				// Nothing to do, so nothing to price.
				if over.Withheld[b] {
					s.withheldReady++
				}
				continue
			default:
				// Produced, and the record does not pair it with its source, a
				// rewritten source, an identical pair no approval stands behind, a
				// pair refused for asymmetric codes. `recycle` has nothing to fill
				// it with, so the pass drafts it and the draft replaces what is on
				// disk. Counting it by target presence quoted zero for exactly this
				// work.
				kind.unanswered = 1
				s.Unanswered++
			}
			// Leverage is only leverage for a flow that recycles. A flow with no
			// recycle step reaches the corpus's answer in no way at all, so
			// counting the hit would credit this run with work another flow
			// would do.
			if answered && fl.Recycles {
				s.MemoryExact++
				continue
			}
			// Nothing in this flow can produce the unit: it has no step that
			// writes a target other than by recycling, and recycling is not on
			// offer here. A run would leave the unit as it is, so it is reported
			// as out of reach rather than quoted.
			if !fl.Drafts {
				s.OutOfReach++
				continue
			}
			// The drafting step asks the block store before it calls out, and
			// serves a stored translation of this exact source made under its
			// current configuration and context (#2356). That is the reuse
			// question put to a producer built as the run builds one, so what it
			// says yes to costs nothing here, and nothing at run time.
			// A run takes the translation that needs a new one from the text, and
			// does not reuse a stored copy of it (App.owedHook).
			var replaced []model.Run
			if produced && samePath(u.SourcePath, u.TargetPath) {
				if was, ok := over.InFile[b]; ok {
					replaced = was.Runs
				} else if recorded.owed(b) {
					replaced = b.TargetRuns(target)
				}
			}
			reused, older, wording, rerr := reuse.reuses(ctx, u, b, feedback, replaced)
			if rerr != nil {
				return UpPlanOutput{}, rerr
			}
			if older {
				s.OlderPrompt++
				if fl.CallsProvider {
					olderDrafted.add(b)
				}
			}
			// made is true for a block with a translation of its present original:
			// an unanswered one, or a new one beside a decision on an earlier
			// original.
			made := kind.unanswered > 0 || kind.stale > 0 && recorded.translatedAgain(b)
			if reused && inFile && !over.Withheld[b] && made && wording == blockstore.TranslationStamp(b.TargetRuns(target)) {
				// The run serves the draft that the file has already.
				s.Unanswered -= kind.unanswered
				s.Stale -= kind.stale
				s.InFiles++
				if older {
					s.inFilesOlder++
				}
				continue
			}
			if reused {
				s.Drafts++
				// A gated run keeps its drafts in the workspace home, where a
				// person reviews them (keepDrafts), so a draft it does not keep yet
				// is work. One that is made already is there.
				if made {
					s.storedReady.add(kind)
					if older {
						s.olderReady.add(kind)
					}
				}
				continue
			}
			s.AIRemaining++
			// Only a provider call costs tokens. A flow that drafts locally
			// produces the same units and bills nothing, and quoting it a token
			// figure would invite approval of a spend that cannot happen.
			if fl.CallsProvider {
				drafted.add(b)
			}
		}
		s.TokenEstimate += drafted.total()
		s.OlderPromptTokens += olderDrafted.total()
	}

	// A run delivers a language whole, so one scope that waits for a person
	// withholds the others of its language.
	waiting := map[string]bool{}
	for _, c := range basis.delivery {
		s := UpPlanScope{}
		if counted := scopes[scopeKey{Locale: c.Locale, Collection: c.Collection}]; counted != nil {
			s = *counted
		}
		if waitsForPerson(c, s) {
			waiting[c.Locale] = true
		}
	}

	out := UpPlanOutput{Flow: fl.Label, FlowDrafts: fl.Drafts, Redraft: string(a.olderPrompt),
		FlowCallsProvider: fl.CallsProvider, Note: upPlanNote}
	for _, s := range scopes {
		if waiting[s.Locale] {
			s.hold()
		} else {
			s.MissingTarget += s.withheldReady
			s.Drafts += s.withheldReady
		}
		s.ToTranslate = s.work().total()
		// Unread targets are totalled from every scope, priced or not: a scope
		// with no work to show still owes the reader the reason it has nothing
		// to say about the units it holds.
		out.Totals.UnreadTargets += s.UnreadTargets
		// So does one whose drafts are in its files already, and the ones of them
		// made with an older prompt can still be translated again.
		if s.InFiles > 0 && !slices.Contains(out.inFilesOf, s.Locale) {
			out.inFilesOf = append(out.inFilesOf, s.Locale)
		}
		out.Totals.InFiles += s.InFiles
		out.Totals.inFilesOlder += s.inFilesOlder
		out.Totals.OlderPrompt += s.OlderPrompt
		out.Totals.OlderPromptTokens += s.OlderPromptTokens
		out.Totals.LeftForPerson += s.LeftForPerson
		if s.MissingTarget == 0 && s.Stale == 0 && s.Unanswered == 0 && s.OutdatedFiles == 0 {
			continue
		}
		out.Scopes = append(out.Scopes, *s)
		out.Totals.MissingTarget += s.MissingTarget
		out.Totals.Stale += s.Stale
		out.Totals.Unanswered += s.Unanswered
		out.Totals.OutdatedFiles += s.OutdatedFiles
		out.Totals.MemoryExact += s.MemoryExact
		out.Totals.Drafts += s.Drafts
		out.Totals.AIRemaining += s.AIRemaining
		out.Totals.OutOfReach += s.OutOfReach
		out.Totals.Held += s.Held
		out.Totals.held.add(s.held)
		out.Totals.heldOlder.add(s.heldOlder)
		out.Totals.ToTranslate += s.ToTranslate
		out.Totals.TokenEstimate += s.TokenEstimate
	}
	slices.Sort(out.inFilesOf)
	sort.Slice(out.Scopes, func(i, j int) bool {
		if out.Scopes[i].Locale != out.Scopes[j].Locale {
			return out.Scopes[i].Locale < out.Scopes[j].Locale
		}
		return out.Scopes[i].Collection < out.Scopes[j].Collection
	})
	return out, nil
}

// unitKinds counts units by why the plan counts them: no translation, a
// translation of an earlier source, or one without a match in the content
// memory.
type unitKinds struct{ missing, stale, unanswered int }

func (k *unitKinds) add(o unitKinds) {
	k.missing += o.missing
	k.stale += o.stale
	k.unanswered += o.unanswered
}

func (k unitKinds) without(o unitKinds) unitKinds {
	return unitKinds{k.missing - o.missing, k.stale - o.stale, k.unanswered - o.unanswered}
}

func (k unitKinds) total() int { return k.missing + k.stale + k.unanswered }

// hold moves the units that have a translation ready, and that the next run
// leaves as they are, to Held.
func (s *UpPlanScope) hold() {
	s.held.add(s.storedReady)
	s.heldOlder = s.olderReady
	s.Held = s.held.total()
	s.Drafts -= s.storedReady.total()
}

// work is the units the next run works on, by kind.
func (s UpPlanScope) work() unitKinds {
	return unitKinds{s.MissingTarget, s.Stale, s.Unanswered}.without(s.held)
}

// waitsForPerson reports whether a scope stays withheld after the next run,
// whatever the run translates, because only a person can clear what withholds
// it. That is a review the ship gate requires, a new draft of a decided text, a
// text whose drafts were all rejected, or a failing check on a translation that
// the run keeps. s is the scope's planned work.
//
// It is false where the run could still clear the scope, so a unit that a run
// may deliver is counted as work.
func waitsForPerson(c LocaleCoverage, s UpPlanScope) bool {
	if c.Shippable {
		return false
	}
	if c.StaleAwaitingReview > 0 || c.RejectedLeftForPerson > 0 {
		return true
	}
	// The run gives the stale and the unanswered units a new translation, and
	// recycles every other one as it is.
	if c.FailingChecks > s.Stale+s.Unanswered {
		return true
	}
	for _, short := range c.Pending {
		if model.TargetStatus(short.State).Rank() <= model.TargetStatusTranslated.Rank() {
			continue
		}
		// A recycled translation can be one a person approved.
		if 100*(c.AtLeast[short.State]+s.MemoryExact) < short.Required*c.Total {
			return true
		}
	}
	return false
}

// planMemoryExactHit reports whether the content memory answers the block's
// source the way recycle fills it: an unambiguous exact match or a cosmetic
// edit of an approved source, whose target can take the inline codes of the
// block (memory.ReuseOptions, memory.ReuseFor).
//
// point is where the unit asks from, which settles a source two collections
// answer differently.
func planMemoryExactHit(ctx context.Context, tm *memory.Preview, b *model.Block, source, target model.LocaleID, point string) bool {
	if tm == nil {
		return false
	}
	matches, err := tm.ReuseLookup(ctx, b, source, target, point)
	if err != nil {
		return false
	}
	m, ok := memory.ReuseFor(matches, b.SourceRuns(), source, target)
	return ok && !m.Ambiguous
}

// planPoints is the point each source file's fills ask the content memory
// from, resolved once per file.
type planPoints struct {
	app  *App
	proj *project.KapiProject
	root string
	held map[string]string
}

func (p planPoints) of(u VerifyUnit) (string, error) {
	if at, ok := p.held[u.SourcePath]; ok {
		return at, nil
	}
	if p.proj == nil {
		return "", nil
	}
	gov, err := p.proj.ResolveGovernanceFor(p.app.unitGovernancePoint(p.root, u))
	if err != nil {
		return "", err
	}
	at := fillPoint(gov)
	p.held[u.SourcePath] = at
	return at, nil
}

// fillPoint is the point a fill under gov asks the content memory from.
func fillPoint(gov *project.ResolvedGovernance) string {
	return memory.NewPoint(gov.Profile, gov.Channel, "")
}

// EstimateTokens approximates the token count of a text as chars/4, rounded
// up (tool.EstimateTokens).
func EstimateTokens(text string) int { return tool.EstimateTokens(text) }
