package commands

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/neokapi/neokapi/host/pluginhost"
	"github.com/neokapi/neokapi/host/venue/transfer"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/overlay"
	"github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/source"
	"github.com/spf13/cobra"
)

var (
	pushForce   bool
	pushDryRun  bool
	pushStream  string
	pushPreview bool
	pushPR      string

	pushReplaceSettings bool
)

var pushCmd = &cobra.Command{
	Use:   "push [paths...]",
	Short: "Upload local changes and terminology edits to the server",
	Long: `Upload local changes to the server.

Only changed blocks are sent. Runs the pre-push automations in kapi.yaml, if any.

One push is one transaction on the server. Beside the content it includes:

  - the translations the project's files already have, for the blocks the server
    has no translation of, and those that somebody corrected in the files. A
    translation that somebody changed or approved on the server stays, and the
    push report counts it;
  - the declared structure: the collections in kapi.yaml, the point each
    occupies in the project's context space, and the voice governing it;
  - terminology edits, when the project is claimed into a workspace. Ordinary
    edits (definitions, notes, proposed terms, non-governed relations) apply
    directly. Governed edits (a term set to forbidden or preferred, a
    REPLACED_BY relation, a concept delete) become one change-set for review;
  - the project's context, when the project is claimed into a workspace: the
    rules, notes and decisions recorded here that the server does not have
    yet. Push first reads what other members shared, and sends nothing when
    it cannot read it.

The server applies all of it or none of it. A rejected terminology edit or
ledger operation leaves the content where it was, and the push report lists
each part. The command ends once the server has applied the push, and fails
with the reason when the server rejects it. After 15 minutes it stops waiting
and prints a note: 'kapi status' then shows what became of the push.

Collections are created on first push, unchanged content is a no-op, and a
changed voice lands as a new version with server-side edits archived rather
than overwritten. A collection that is no longer in kapi.yaml is reported, never
deleted.

The project settings in kapi.yaml go along when this checkout has taken those
of the server. Otherwise the push leaves the server's and prints a note.
--replace-settings sends yours in their place.

--preview pushes the content alone into an overlay stream over main: no
translations, structure, terminology, context or decisions go with it. The server
recycles translations from content memory and checks them. Drafting with
AI is off unless the pull request opts in with the bowrain:draft label, or
a member turns it on through the stream API. Set the overlay with --stream,
or with --pr for a GitHub pull request (its overlay is pr/<n>). In a pull or
merge request's CI job the overlay is named after the request.`,
	RunE: runPush,
}

func runPush(cmd *cobra.Command, args []string) error {
	cmd.SetContext(RepeatRequests(cmd.Context(), cmd.ErrOrStderr()))
	path, err := cli.RequireProjectPath(cmd)
	if err != nil {
		return err
	}
	if err := RefuseRedactedPush(path); err != nil {
		return err
	}
	proj, err := requireServerProject(cmd, !pushDryRun && !pushPreview)
	if err != nil {
		return err
	}
	conn, err := source.NewSourceConnector(cmd.Context(), app, proj, app.FormatReg)
	if err != nil {
		return err
	}
	defer conn.Close()
	opts := transfer.PushOptions{
		Paths:   args,
		Force:   pushForce,
		DryRun:  pushDryRun,
		Stream:  pushStream,
		Preview: pushPreview,

		ReplaceSettings: pushReplaceSettings,
	}
	if pushReplaceSettings && pushPreview {
		return pluginhost.ErrPreviewCarriesNoSettings
	}
	if pushPR != "" && !pushPreview {
		return errors.New("--pr is for a --preview push, and this push is not a preview")
	}
	if pushPreview {
		t, err := overlay.Resolve(cmd.Context(), proj.Root, pushStream, pushPR)
		if err != nil {
			return err
		}
		opts.Stream, opts.Origin = t.Stream, t.Origin
		opts.Head = overlay.ContentHead(cmd.Context(), proj.Root)
	}
	_, err = PushProject(cmd, proj, conn, opts)
	return err
}

// failedPush reports a push the server took and did not apply, nil when err is
// another failure.
func failedPush(stream string, err error) *PushReport {
	refused, ok := errors.AsType[*source.PushNotAppliedError](err)
	if !ok {
		return nil
	}
	return &PushReport{Stream: stream, Ingest: connector.IngestFailed, PushID: refused.ID, Reason: refused.Reason}
}

// PushAutomationError reports a recipe automation that failed around a push.
// Trigger is pre-push (nothing was pushed) or post-push (the push report has
// been printed).
type PushAutomationError struct {
	Trigger string
	Err     error
}

func (e *PushAutomationError) Error() string { return e.Trigger + " automation: " + e.Err.Error() }

func (e *PushAutomationError) Unwrap() error { return e.Err }

// PushProject is the one push of a project, whichever route it arrives by:
// `kapi-bowrain push`, and the daemon that serves `kapi push`. It runs the
// recipe's pre-push automations, pushes the content with the recipe's declared
// context, the project's terminology edits and (when the context lives on the
// server) its context ledger in one transaction, prints the push report to
// cmd, then runs the post-push automations. Automations and the flows they run
// print to cmd as well.
//
// A push the server took and did not apply returns a *PushNotAppliedError
// beside a report that names it, which is printed in the structured formats
// alone. The report is nil when nothing was sent. A failed automation returns
// a *PushAutomationError. The caller owns conn.
func PushProject(cmd *cobra.Command, proj *project.Project, conn *source.Connector, opts transfer.PushOptions) (*PushReport, error) {
	if err := proj.Recipe.RefuseRedactedPush(); err != nil {
		return nil, err
	}
	if err := runLocalAutomations(cmd, proj, project.HookPrePush); err != nil {
		return nil, &PushAutomationError{Trigger: project.HookPrePush, Err: err}
	}

	// The workspace terminology travels in the push: local concept and
	// relation edits are classified against the pulled baseline here, and the
	// server applies them in the push's transaction. Skipped silently only
	// when the project is not claimed into a workspace.
	//
	// The project's context is read first: what is sent rests on what the
	// server holds. A dry run sends nothing and reads nothing, and a preview
	// carries the content alone.
	var (
		exchange *connector.ContextExchange
		proposal *project.TermsProposal
		err      error
	)
	switch {
	case opts.Preview:
	case opts.DryRun:
		if opts.Terms, proposal, err = conceptEdits(cmd.Context(), proj); err != nil {
			return nil, fmt.Errorf("terminology: %w", err)
		}
	default:
		if opts.Terms, proposal, exchange, err = planPush(cmd.Context(), proj); err != nil {
			return nil, err
		}
	}

	if opts.Waiting == nil {
		opts.Waiting = sayWaiting(cmd.ErrOrStderr())
	}
	pr, err := transfer.PushProject(cmd.Context(), app, proj, conn, opts)
	if err != nil {
		report := failedPush(conn.Stream(), err)
		if report != nil && output.ResolveFormat(cmd) != output.FormatText {
			return report, errors.Join(err, output.Print(cmd, report.PushOutput))
		}
		return report, err
	}
	advanceConceptBaseline(proj, conn, opts.Terms, pr)
	recordProposal(conn, proposal, opts.Terms, pr)

	out := output.PushOutput{
		BlocksPushed:          pr.BlocksPushed,
		BlocksUploaded:        pr.BlocksUploaded,
		WordCount:             pr.WordCount,
		FilesScanned:          pr.FilesScanned,
		Stream:                conn.Stream(),
		DryRun:                pr.DryRun,
		UpToDate:              pr.UpToDate,
		UndeclaredCollections: pr.UndeclaredCollections,
		AssetsPushed:          pr.AssetsPushed,
		AssetsFailed:          pr.AssetsFailed,
		AssetErrors:           pr.AssetErrors,
		AssetsFirst:           pr.AssetsFirst,
		AssetsTooLarge:        pr.AssetsTooLarge,
		Ingest:                pr.Ingest,
		PushID:                sentPushID(pr),
		VerdictsRetired:       pr.VerdictsRetired,
		RecipeGovernance:      recipeGovernanceOutput(pr),
		Translations:          pr.Translations,
		Merges:                pr.Merges,
		PushItems:             pushItems(pr),
	}
	if pr.Governance != nil {
		out.VerdictsRefused = pr.Governance.Refusals
		out.SourceApprovalsProposed = pr.Governance.Proposed
		out.RejectionsRepeated = pr.Governance.Repeated
	}
	if pr.Brand != nil {
		out.VoiceProfile = pr.Brand.Name
		out.VoiceAction = pr.Brand.Action
		out.VoiceVersion = pr.Brand.Version
		out.VoiceReason = pr.Brand.Reason
	}

	if cres := conceptResult(proj, pr.Terms, pr.DryRun, pr.PartsPending); cres != nil {
		out.ConceptsApplied = cres.ConceptsApplied
		out.RelationsApplied = cres.RelationsApplied
		out.ConceptsProposed = cres.ConceptsProposed
		out.ChangesetID = cres.ChangesetID
		out.ChangesetURL = cres.ChangesetURL
		out.ChangesetUnchanged = cres.ChangesetUnchanged
		out.TermsSuggested = cres.Suggested
		out.TermsWaiting = cres.Waiting
	}
	if pr.Ledger != nil {
		out.ContextObjects = pr.Ledger.Objects
		out.ContextOperations = pr.Ledger.Operations
		out.ContextBound = pr.Ledger.Bound
	}
	countSent(exchange, pr)
	out.Context = exchange
	out.PartsPending = pr.PartsPending && !pr.DryRun
	out.CollectionsDeclared = pr.CollectionsDeclared
	applyLoopStatus(&out, proj, conn.Stream(), opts.Preview)

	report := &PushReport{PushOutput: out, ChunkCount: pr.ChunkCount}
	if err := output.Print(cmd, out); err != nil {
		return report, err
	}

	if err := runLocalAutomations(cmd, proj, project.HookPostPush); err != nil {
		return report, &PushAutomationError{Trigger: project.HookPostPush, Err: err}
	}
	return report, nil
}

// pushItems is the push's answer about files the server holds and the checkout
// does not have, as the output reports it.
func pushItems(pr *transfer.PushResult) output.PushItems {
	return output.PushItems{
		ItemsRetired: len(pr.Retired), RetiredItems: pr.Retired,
		ItemsReturned: len(pr.Returned), ReturnedItems: pr.Returned,
		ItemsKept: len(pr.Kept), KeptItems: pr.Kept,
		OutsideRecipe: pr.Outside,
	}
}

// PushReport is what PushProject pushed: the report it printed, and the
// transport details a daemon response carries beside it.
type PushReport struct {
	output.PushOutput
	ChunkCount int
}

// sentPushID names the push on the server, "" when nothing was sent.
func sentPushID(pr *transfer.PushResult) string {
	if pr.PushID == apiclient.PushUnchanged {
		return ""
	}
	return pr.PushID
}

// sayWaiting says on w, once, that a push waits for the server to apply it.
func sayWaiting(w io.Writer) func(string) {
	if app.Quiet {
		return func(string) {}
	}
	return func(pushID string) { fmt.Fprintln(w, output.WaitingLine(pushID)) }
}

// applyLoopStatus fills the push output's loop footer from the recipe's server
// block: the effective convergence policy (server.converge; on-push when unset)
// and the project's web destinations. URLs derive from the compound project URL
// the way changesetURL does; they need a workspace slug, since the web surfaces
// live under /<workspace>/. What needs a person is in the workspace's Review.
func applyLoopStatus(out *output.PushOutput, proj *project.Project, stream string, preview bool) {
	if proj.Recipe == nil || proj.Recipe.Server == nil || proj.Recipe.Server.URL == "" {
		return
	}
	server := proj.Recipe.Server
	out.Converge = string(server.ResolvedConverge())
	if preview {
		out.Converge = output.ConvergePreview
	}

	base := strings.TrimRight(server.ServerURL(), "/")
	ws := server.Workspace()
	pid := server.ProjectID()
	if base == "" || ws == "" || pid == "" {
		return
	}
	if stream == "" {
		stream = "main"
	}
	out.ProjectURL = fmt.Sprintf("%s/%s/p/%s/s/%s", base, ws, pid, stream)
	out.ReviewURL = fmt.Sprintf("%s/%s/review", base, ws)
}

func init() {
	addProjectFlag(pushCmd)
	pushCmd.Flags().BoolVar(&pushForce, "force", false, "Re-upload everything, even unchanged blocks")
	pushCmd.Flags().BoolVar(&pushDryRun, "dry-run", false, "Show what would be uploaded without sending")
	pushCmd.Flags().StringVar(&pushStream, "stream", "", "Target stream (default: auto-detect from git/CI)")
	pushCmd.Flags().BoolVar(&pushPreview, "preview", false, "Push the content only, into a preview stream over main, with AI drafting off unless the pull request has the bowrain:draft label: set it with --stream or --pr (default: the pull or merge request of the CI job)")
	pushCmd.Flags().StringVar(&pushPR, "pr", "", "GitHub pull request a --preview is for, as a number or owner/repo#<n>; its overlay is pr/<n>")
	pushCmd.Flags().BoolVar(&pushReplaceSettings, "replace-settings", false, "Send the languages, rules and other project settings in kapi.yaml in place of the server's, also when this checkout never took those; --dry-run lists what they replace")
	cli.RegisterCommandFactory(func(parent *cobra.Command, _ *cli.App) { parent.AddCommand(pushCmd) })
}
