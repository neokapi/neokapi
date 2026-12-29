package commands

import (
	"errors"
	"fmt"
	"os"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host/pluginhost"
	bconn "github.com/neokapi/neokapi/host/venue/source"
	"github.com/spf13/cobra"
)

var (
	pullLocales       []string
	pullAll           bool
	pullForce         bool
	pullDryRun        bool
	pullStream        string
	pullConceptsOnly  bool
	pullFailUnwritten bool
	pullLastKnown     string
	pullAt            string
	pullBundle        string
	pullCollections   []string
)

var pullCmd = &cobra.Command{
	Use:   "pull",
	Short: "Download translations and governed terminology from the server",
	Long: `Download translations from the server and update local files.

Only changed blocks are transferred. Runs the post-pull automations in kapi.yaml, if any.

When the project is claimed into a workspace, pull also snapshots the
workspace's governed concepts and their relations into the project's own
terms and records a baseline, so a later 'kapi push'
can diff local terminology edits against it and 'kapi check --ship' gates its
terminology offline against the same governed vocabulary.

Pull first reads the project's context: the rules, notes and decisions other
members shared through the server. It then rewrites the project's rules files
(.kapi/rules.md and the files beside it) when the context changed them, and
lists each file it wrote. When the context cannot be read, pull prints why and
goes on with the context this machine read last. --dry-run, --at and --bundle
read no context.

Pull also reports the collections on the server and how it governs them. It
does not apply them: for a collection this project declares, kapi.yaml is the
authority, so a divergence is reported and resolved in git rather than pulled
down over the local governance.

A translation the project cannot take into its file is not written. Pull writes
every other translation, lists each one it could not write with its file,
block, language and the reason, and exits 0. It keeps those translations and
tries them again on every later pull of their language. --fail-on-unwritten
makes a pull that could not write one exit 1.

Before a translation is written, pull checks it against its source: it must
have the source's inline codes, the argument of its plural or select, its
placeholders, and its tags, links and template actions, and an ICU message
must still parse. A translation may open a plural on an argument that is a
plain placeholder in its source, and a plural may write only the forms its
language uses, plus other. A translation that fails is not written: its block
keeps the text already in the file (the source, in a file no pull wrote
before), and pull lists it with the rule and the reason under "held" in
--json. Such a translation never makes pull exit non-zero,
--fail-on-unwritten included.

Pull also leaves out a translation the server made from an earlier source and
has not made again, so a file never gets the translation of a sentence that is
no longer there, and a translation a reviewer rejected. The file keeps its
text, and the pull that brings a new translation writes it. Pull counts
these; --all lists them, and --json includes each one with the rule "stale" or
"rejected". An outdated translation that the file has already is not counted. A
translation with no recorded source is written.

A translation somebody approved stays in its file when the server has only a
machine's other one. Pull counts these too (rule "approved"). It writes the
server's once somebody approves it or edits it there, or the source changes.

So does a translation the server never had, such as one written in the file by
hand (rule "unsent"). Pull sends the server a hash of the wording to check this.
The next push sends the wording. When somebody changed or approved the server's in
the meantime, the push leaves both as they are: enter the wording on the server to
keep it, or remove it from the file and pull again to get the server's.

When the server cannot be reached, or returns a 5xx error, pull writes
the translations of the last pull that reached it, through the same checks.
With none recorded it writes nothing and every file stays as it is. Pull
shows which it wrote ("level" in --json: live, last-known or source) and exits
0; --fail-on-unwritten makes a pull that wrote none exit 1. --last-known sets
the file for the last known translations, for a build to cache.

--bundle pulls the translations in a published bundle, and reads nothing
from the server: a build reads them from the delivery host, and needs no
credentials for a public project. "latest" reads the stream's latest
publication under the project's delivery root, set in KAPI_BUNDLE_BASE
(<delivery host>/content/<workspace id>/<project id>); a root URL reads it
under that root; a pointer or manifest URL or path reads that publication.
Every record set is verified against its digest, and each translation goes
through the same checks and writers as a pull from the server. When the
delivery host cannot be reached, pull writes the last bundle's translations.`,
	RunE: runPull,
}

func runPull(cmd *cobra.Command, args []string) error {
	cmd.SetContext(RepeatRequests(cmd.Context(), cmd.ErrOrStderr()))
	proj, err := requireServerProject(cmd, !pullDryRun && pullBundle == "")
	if err != nil {
		return err
	}
	if err := runLocalAutomations(cmd, proj, "pre-pull"); err != nil {
		return fmt.Errorf("pre-pull automation: %w", err)
	}

	if pullBundle != "" && pullAt != "" {
		return errors.New("--bundle and --at are two different sets of translations; give one")
	}
	if pullBundle == "latest" {
		base := os.Getenv(pluginhost.BundleBaseEnvVar)
		if base == "" {
			return fmt.Errorf("--bundle latest reads the stream's latest publication under the project's delivery root, set in %s, and it is not set", pluginhost.BundleBaseEnvVar)
		}
		pullBundle = base
	}

	// The connector is on the --stream stream, or the checkout's when none is
	// named. A pull from a bundle reads nothing from the server and needs no
	// credentials.
	newConn := bconn.NewSourceConnectorOnStream
	if pullBundle != "" {
		newConn = bconn.NewBundleConnectorOnStream
	}
	conn, err := newConn(cmd.Context(), app, proj, app.FormatReg, pullStream)
	if err != nil {
		return err
	}
	defer conn.Close()

	// --concepts: terminology-only transport. Snapshot the workspace's
	// governed concepts into the bound terms and record the baseline,
	// without moving any content blocks and without firing pull automations: the
	// explicit re-sync for stale local term checks (see `kapi status`'s
	// terms line). The deferred conn.Close() persists the baseline.
	if pullConceptsOnly {
		cres, err := pullConceptsInto(cmd.Context(), proj, conn, pullDryRun)
		if err != nil {
			return err
		}
		out := output.PullOutput{Stream: conn.Stream(), DryRun: pullDryRun}
		if cres != nil {
			out.ConceptsPulled = cres.Concepts
			out.ConceptRelationsPulled = cres.Relations
		}
		return output.Print(cmd, out)
	}

	locales := make([]model.LocaleID, len(pullLocales))
	for i, l := range pullLocales {
		locales[i] = model.LocaleID(l)
	}
	result, err := PullProject(cmd.Context(), proj, conn, connector.PullOptions{
		Locales: locales, Force: pullForce, DryRun: pullDryRun, LastKnown: pullLastKnown, At: pullAt, Bundle: pullBundle,
		Collections: pullCollections,
	})
	if err != nil {
		return err
	}
	if result.ConceptsError != nil {
		return result.ConceptsError
	}

	out := output.PullOutput{
		BlocksPulled:         result.BlocksPulled,
		DecisionsStaged:      result.DecisionsStaged,
		DecisionsSkipped:     result.DecisionsSkipped,
		LocalesCount:         result.LocalesCount,
		FilesWritten:         result.FilesWritten,
		ItemsRetired:         result.ItemsRetired,
		Skipped:              result.Skipped,
		Stream:               conn.Stream(),
		DryRun:               result.DryRun,
		UpToDate:             result.UpToDate,
		CollectionsObserved:  result.CollectionsObserved,
		GovernanceDiverged:   result.GovernanceDiverged,
		GovernanceDivergence: result.GovernanceDivergence,
		Unwritten:            result.Unwritten,
		Held:                 result.Held,
		Filled:               result.Filled,
		ListHeld:             pullAll,
		Level:                result.Level,
		LevelReason:          result.LevelReason,
		Context:              result.Context,
	}
	if result.Concepts != nil {
		out.ConceptsPulled = result.Concepts.Concepts
		out.ConceptRelationsPulled = result.Concepts.Relations
	}
	if err := output.Print(cmd, out); err != nil {
		return err
	}
	// A pull that could not reach the server changed nothing to run the
	// post-pull automations over.
	if result.Level != connector.LevelLive {
		if err := connector.LevelError(result.Level, result.LevelReason, pullFailUnwritten); err != nil {
			return err
		}
		return connector.UnwrittenError(result.Unwritten, pullFailUnwritten)
	}

	if err := runLocalAutomations(cmd, proj, "post-pull"); err != nil {
		return fmt.Errorf("post-pull automation: %w", err)
	}

	return connector.UnwrittenError(result.Unwritten, pullFailUnwritten)
}

func init() {
	addProjectFlag(pullCmd)
	pullCmd.Flags().StringSliceVar(&pullLocales, "locale", nil, "languages to download (e.g. fr,de)")
	pullCmd.Flags().BoolVar(&pullAll, "all", false, "list each translation not written because its source changed, a reviewer rejected it, or the file has an approved one or one the server never had, and each one filled in; by default text output counts them, and --json is always complete")
	pullCmd.Flags().BoolVar(&pullForce, "force", false, "Re-download everything, even unchanged content")
	pullCmd.Flags().BoolVar(&pullDryRun, "dry-run", false, "Show what would change without writing files")
	pullCmd.Flags().StringVar(&pullStream, "stream", "", "Source stream (default: auto-detect from git/CI)")
	pullCmd.Flags().BoolVar(&pullFailUnwritten, "fail-on-unwritten", false, "exit 1 when a translation could not be written, or when the server could not be reached and no last known translations were recorded")
	pullCmd.Flags().StringVar(&pullLastKnown, "last-known", "", "file the last known translations are kept in, for a build to cache (default: the checkout's sync state)")
	pullCmd.Flags().StringVar(&pullAt, "at", "", "release tag to pull the translations of, as they were when it was made (default: the live translations)")
	pullCmd.Flags().StringVar(&pullBundle, "bundle", "", "published bundle to pull the translations of, read without the server: latest (under $KAPI_BUNDLE_BASE), the project's delivery root URL, or the URL or path of a bundle pointer or manifest")
	pullCmd.Flags().StringArrayVar(&pullCollections, "collection", nil, "write only the files of this collection of kapi.yaml (repeatable); the checkout's position in the stream stays where it was")
	pullCmd.Flags().BoolVar(&pullConceptsOnly, "concepts", false, "Sync only the workspace terminology (concepts + relations) into the local terms; no content transport, no automations")
	cli.RegisterCommandFactory(func(parent *cobra.Command, _ *cli.App) { parent.AddCommand(pullCmd) })
}
