package commands

import (
	"errors"
	"fmt"
	"os"

	"github.com/neokapi/neokapi/host/venue/transfer"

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
	pullForce         bool
	pullDryRun        bool
	pullStream        string
	pullConceptsOnly  bool
	pullFailUnwritten bool
	pullLastKnown     string
	pullAt            string
	pullBundle        string
)

var pullCmd = &cobra.Command{
	Use:   "pull",
	Short: "Download translations and governed terminology from the server",
	Long: `Download translations from the server and update local files.

Only changed blocks are transferred. Runs the recipe's post-pull automations if any.

When the project is claimed into a workspace, pull also snapshots the
workspace's governed concepts and their relations into the project's own
terms and records a baseline, so a later 'kapi push'
can diff local terminology edits against it and 'kapi check --ship' gates its
terminology offline against the same governed vocabulary.

Pull also reports the collections the server holds and how it governs them. It
does not apply them: for a collection this recipe declares, kapi.yaml is the
authority, so a divergence is reported and resolved in git rather than pulled
down over the local governance.

A translation the project cannot take into its file is not written. Pull writes
every other translation, lists each one it could not write with its file,
block, language and the reason, and exits 0. It keeps those translations and
tries them again on every later pull of their language. --fail-on-unwritten
makes a pull that could not write one exit 1.

Before a translation is written, pull checks it against its source: it must
carry the source's inline codes and the plural or select it chooses by, its
placeholders, and its tags, links and template actions, and an ICU message
must still parse. A translation may open a plural on an argument its source
holds as a plain placeholder, and a plural may write only the forms its
language uses, plus other. A translation that fails is held back: it is not
written, its block keeps what the file held (the source, in a file no pull
wrote before), and pull lists it with the rule and the reason under "held"
in --json. A held translation never makes pull exit non-zero,
--fail-on-unwritten included.

When the server cannot be reached, or answers with a 5xx error, pull writes
the translations of the last pull that reached it, through the same checks.
With none recorded it writes nothing and every file keeps what it held. Pull
says which it wrote ("level" in --json: live, last-known or source) and exits
0; --fail-on-unwritten makes a pull that wrote none exit 1. --last-known names
the file the last known translations are kept in, for a build to cache.

--bundle pulls the translations a published bundle holds, and reads nothing
from the server: a build reads them from the delivery host, and needs no
credentials for a public project. "latest" reads the stream's latest
publication under the project's delivery root KAPI_BUNDLE_BASE names
(<delivery host>/content/<workspace id>/<project id>); a root URL reads it
under that root; a pointer or manifest URL or path reads that publication.
Every record set is verified against its digest, and each translation goes
through the same checks and writers as a pull from the server. When the
delivery host cannot be reached, pull writes the last bundle's translations.`,
	RunE: runPull,
}

func runPull(cmd *cobra.Command, args []string) error {
	proj, err := requireProject(cmd)
	if err != nil {
		return err
	}
	if err := runLocalAutomations(cmd, proj, "pre-pull"); err != nil {
		return fmt.Errorf("pre-pull automation: %w", err)
	}

	if pullBundle != "" && pullAt != "" {
		return errors.New("--bundle and --at name two different sets of translations; give one")
	}
	if pullBundle == "latest" {
		base := os.Getenv(pluginhost.BundleBaseEnvVar)
		if base == "" {
			return fmt.Errorf("--bundle latest reads the stream's latest publication under the project's delivery root %s names, and it is not set", pluginhost.BundleBaseEnvVar)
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
		cres, baseline, cerr := conceptPull(cmd.Context(), proj, pullDryRun)
		if cerr != nil {
			return cerr
		}
		if baseline != nil {
			conn.SetConceptBaseline(baseline)
		}
		out := output.PullOutput{Stream: conn.Stream(), DryRun: pullDryRun}
		if cres != nil {
			conn.ObserveTermsRef(cres.TermsRef)
			out.ConceptsPulled = cres.Concepts
			out.ConceptRelationsPulled = cres.Relations
		}
		return output.Print(cmd, out)
	}

	locales := make([]model.LocaleID, len(pullLocales))
	for i, l := range pullLocales {
		locales[i] = model.LocaleID(l)
	}
	result, err := transfer.PullWith(cmd.Context(), conn, connector.PullOptions{
		Locales: locales, Force: pullForce, DryRun: pullDryRun, LastKnown: pullLastKnown, At: pullAt, Bundle: pullBundle,
	})
	if err != nil {
		return err
	}

	out := output.PullOutput{
		BlocksPulled:         result.BlocksPulled,
		DecisionsStaged:      result.DecisionsStaged,
		LocalesCount:         result.LocalesCount,
		FilesWritten:         result.FilesWritten,
		ItemsRetired:         result.ItemsRetired,
		Stream:               conn.Stream(),
		DryRun:               result.DryRun,
		UpToDate:             result.UpToDate,
		CollectionsObserved:  result.CollectionsObserved,
		GovernanceDiverged:   result.GovernanceDiverged,
		GovernanceDivergence: result.GovernanceDivergence,
		Unwritten:            result.Unwritten,
		Held:                 result.Held,
		Level:                result.Level,
		LevelReason:          result.LevelReason,
	}
	// A pull that could not reach the server reports what it wrote, and
	// nothing more is read from it: the terminology waits for the next pull
	// that reaches it.
	if result.Level != connector.LevelLive {
		if err := output.Print(cmd, out); err != nil {
			return err
		}
		if err := connector.LevelError(result.Level, result.LevelReason, pullFailUnwritten); err != nil {
			return err
		}
		return connector.UnwrittenError(result.Unwritten, pullFailUnwritten)
	}

	// Fold the workspace's governed terminology into the pull: fetch the
	// concepts + relations into the project's bound terms (skipped silently
	// when the project is not workspace-claimed). The baseline is recorded on the
	// connector's in-memory cache so the single deferred conn.Close() below
	// persists it together with the block-sync state. Writing it to disk here
	// would be overwritten by that Close().
	cres, baseline, cerr := conceptPull(cmd.Context(), proj, pullDryRun)
	if cerr != nil {
		return cerr
	}
	if baseline != nil {
		conn.SetConceptBaseline(baseline)
	}
	if cres != nil {
		conn.ObserveTermsRef(cres.TermsRef)
		out.ConceptsPulled = cres.Concepts
		out.ConceptRelationsPulled = cres.Relations
	}

	if err := output.Print(cmd, out); err != nil {
		return err
	}

	if err := runLocalAutomations(cmd, proj, "post-pull"); err != nil {
		return fmt.Errorf("post-pull automation: %w", err)
	}

	return connector.UnwrittenError(result.Unwritten, pullFailUnwritten)
}

func init() {
	addProjectFlag(pullCmd)
	pullCmd.Flags().StringSliceVar(&pullLocales, "locale", nil, "languages to download (e.g. fr,de)")
	pullCmd.Flags().BoolVar(&pullForce, "force", false, "Re-download everything, even unchanged content")
	pullCmd.Flags().BoolVar(&pullDryRun, "dry-run", false, "Show what would change without writing files")
	pullCmd.Flags().StringVar(&pullStream, "stream", "", "Source stream (default: auto-detect from git/CI)")
	pullCmd.Flags().BoolVar(&pullFailUnwritten, "fail-on-unwritten", false, "exit 1 when a translation could not be written, or when the server could not be reached and no last known translations were recorded")
	pullCmd.Flags().StringVar(&pullLastKnown, "last-known", "", "file the last known translations are kept in, for a build to cache (default: the checkout's sync state)")
	pullCmd.Flags().StringVar(&pullAt, "at", "", "release tag to pull the translations of, as they stood when it was made (default: the live translations)")
	pullCmd.Flags().StringVar(&pullBundle, "bundle", "", "published bundle to pull the translations of, read without the server: latest (under $KAPI_BUNDLE_BASE), the project's delivery root URL, or the URL or path of a bundle pointer or manifest")
	pullCmd.Flags().BoolVar(&pullConceptsOnly, "concepts", false, "Sync only the workspace terminology (concepts + relations) into the local terms; no content transport, no automations")
	cli.RegisterCommandFactory(func(parent *cobra.Command, _ *cli.App) { parent.AddCommand(pullCmd) })
}
