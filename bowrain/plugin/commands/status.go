package commands

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/neokapi/neokapi/host"

	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/ref/refcache"
	"github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	"github.com/neokapi/neokapi/host/venue/project"
	bconn "github.com/neokapi/neokapi/host/venue/source"
	"github.com/spf13/cobra"
)

// serverStatusCmd is the plumbing behind the built-in `kapi status` server
// section: it emits the project's sync standing and in-flight convergence runs
// as JSON on stdout. The built-in status command shells out to this
// (`kapi-bowrain command server-status --json`) when the recipe has a server:
// block and merges the result under a "server" section: one standing report
// across the transport and convergence layers.
//
// It replaces the old top-level plugin `status` command; project standing is
// now owned by the built-in `kapi status` (derived coverage + this server
// delta), not a second differently-shaped status.
var serverStatusCmd = &cobra.Command{
	Use:    "server-status",
	Short:  "Emit the server sync + loop-run standing as JSON (plumbing for kapi status)",
	Hidden: true,
	RunE:   runServerStatus,
}

// serverStatusJSON is the exact shape the built-in `kapi status` merges under
// its "server" section.
type serverStatusJSON struct {
	ServerURL   string `json:"server_url"`
	Project     string `json:"project"`
	PendingPush int    `json:"pending_push"`
	PendingPull int    `json:"pending_pull"`
	LastSync    string `json:"last_sync,omitempty"`
	// Push is the last push of this checkout when it is not known to have
	// landed. What it sent counts under PendingPush.
	Push       *connector.OpenPush `json:"push,omitempty"`
	ActiveRuns []activeRunJSON     `json:"active_runs"`
	// Stream is the state of this checkout's stream on the server.
	Stream      *host.ServerStream `json:"stream,omitempty"`
	Terminology *terminologyJSON   `json:"terminology,omitempty"`
	Governance  *governanceJSON    `json:"governance,omitempty"`
	// Unreached is why the server could not be asked: a connector that could
	// not be built from the recipe, or a server that did not answer. The push
	// count is still this checkout's own, and the pull count is not known.
	Unreached string `json:"unreached,omitempty"`
	// MovedTo is the project at the present address of its workspace, when the
	// recipe names an address the workspace has given up. Unreached says so in
	// words.
	MovedTo string `json:"moved_to,omitempty"`
}

// governanceJSON is the governance axis of the built-in status report: the ref
// this project last observed, and the one the venue publishes now.
//
// Both refs travel; no verdict does. Comparison is core/ref's, made once where
// the report is rendered. A second comparison here would be a second answer to
// "did governance move?", and the two would part company the day one of them
// learned a component the other had not.
type governanceJSON struct {
	Observed   ref.Ref  `json:"observed"`
	Venue      *ref.Ref `json:"venue,omitempty"`
	ObservedAt string   `json:"observed_at,omitempty"`
}

// terminologyJSON is the standing of the workspace's governed terminology: the
// local snapshot a pull records into the sync cache, plus what this project has
// proposed and not yet had reviewed.
//
// The snapshot half is absent when no concept pull has ever run, and the
// built-in status renders that as never-synced. The pending half covers the
// case that matters most. A push has just submitted a change-set of governed
// edits, and the pull that would refresh the baseline cannot run until the
// change-set is reviewed. The project's terminology is then in flight, and the
// line says it is awaiting review, which "never synced" would not.
type terminologyJSON struct {
	// PulledAt is when this project last reached the server, from the
	// destination-keyed freshness refs. It reports; it decides nothing. What
	// "still current?" is answered by is the ref's terms component, which is an
	// identity of the terminology rather than a clock beside it.
	PulledAt  string `json:"pulled_at"`
	Concepts  int    `json:"concepts"`
	Relations int    `json:"relations"`

	// PendingChangesets is how many change-sets this workspace holds awaiting
	// review, with the newest one's id and a link. Read from the server, so it
	// is omitted (not zero) when the server could not be asked.
	PendingChangesets int    `json:"pending_changesets,omitempty"`
	PendingChangeset  string `json:"pending_changeset_id,omitempty"`
	PendingURL        string `json:"pending_changeset_url,omitempty"`
}

// changesetInReview is the server's status for a submitted change-set awaiting
// review (knowledge.ChangeSetInReview). A persisted status value, so it is
// spelled here exactly as the server stores it.
const changesetInReview = "in_review"

type activeRunJSON struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Passes int    `json:"passes"`
	// Stage is the loop phase the server reports the run in.
	Stage string `json:"stage,omitempty"`
}

func runServerStatus(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	out := serverStatusJSON{ActiveRuns: []activeRunJSON{}}

	proj, err := requireProject(cmd)
	if err != nil {
		return err
	}
	if proj.Recipe.Server != nil {
		out.ServerURL = proj.Recipe.Server.ServerURL()
		out.Project = proj.Recipe.Server.ProjectID()
	}

	// Terminology snapshot standing, read straight from the local caches so it
	// costs no server round-trip and reports even when the server is down.
	if b := project.LoadSyncCache(proj.Layout).ConceptBaseline; b != nil {
		out.Terminology = &terminologyJSON{
			Concepts:  len(b.Concepts),
			Relations: len(b.Relations),
		}
		if proj.Recipe.Server != nil {
			refs := refcache.Load(proj.Layout,
				config.NormalizeServerURL(proj.Recipe.Server.ServerURL()),
				proj.Recipe.Server.ProjectID())
			if !refs.ObservedAt.IsZero() {
				out.Terminology.PulledAt = refs.ObservedAt.Format(timeRFC3339)
			}
		}
	}
	// And what this workspace has proposed and not had reviewed. This half does
	// cost a round-trip, and is best-effort for that reason: a server that
	// cannot be reached leaves the local snapshot standing exactly as before.
	addPendingChangesets(ctx, proj, &out)

	conn, err := bconn.NewSourceConnector(cmd.Context(), app, proj, app.FormatReg)
	if err != nil {
		if !proj.Recipe.HasServer() {
			// No server is configured: the empty standing, so the built-in
			// status degrades gracefully.
			return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
		}
		// The recipe names a server this checkout cannot reach. What waits to
		// be pushed is still measured here, the way `kapi ls` measures it.
		out.Unreached = err.Error()
		if local, lerr := bconn.NewLocalConnector(ctx, app, proj, app.FormatReg); lerr == nil {
			defer local.Close()
			readLocalStanding(ctx, local, &out)
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
	}
	defer conn.Close()

	readLocalStanding(ctx, conn, &out)

	// The governance axis. It costs one round trip, which is why it is taken
	// here and not on every read path: a status report is a question asked on
	// purpose, and the retrieval surfaces answer from what this one records.
	// The same round trip says whether the server answered at all.
	observed, venue, observedAt, unreached := conn.Governance(ctx)
	out.Governance = &governanceJSON{Observed: observed, Venue: venue}
	if !observedAt.IsZero() {
		out.Governance.ObservedAt = observedAt.Format(timeRFC3339)
	}
	if unreached != nil {
		out.Unreached = unreached.Error()
		if moved, ok := errors.AsType[*apiclient.WorkspaceMovedError](unreached); ok {
			out.MovedTo = moved.URL
		}
		out.PendingPull = 0
		return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
	}

	// The state of this checkout's stream, and its view in flight. A server
	// that predates stream state answers none, and its in-flight runs are
	// listed instead (best-effort; a server that predates convergence runs
	// reports none).
	if client := conn.Client(); client != nil {
		st, serr := client.GetConvergenceStream(ctx, "")
		if serr == nil && st != nil {
			out.Stream = toServerStream(st)
			if r := st.LatestRun; r != nil && r.State == "running" {
				out.ActiveRuns = append(out.ActiveRuns, activeRunJSON{ID: r.ID, State: r.State, Passes: r.Passes, Stage: r.CurrentStage})
			}
		} else if runs, rerr := client.ListConvergenceRuns(ctx, 10); rerr == nil {
			for _, r := range runs {
				if r.State == "running" {
					out.ActiveRuns = append(out.ActiveRuns, activeRunJSON{ID: r.ID, State: r.State, Passes: r.Passes, Stage: r.CurrentStage})
				}
			}
		}
	}

	return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
}

const timeRFC3339 = "2006-01-02T15:04:05Z07:00"

// readLocalStanding fills in the counts a connector's status measures. The
// push count compares this checkout with its sync cache, so it needs no
// server. A push this checkout has not seen applied is asked about first: one
// that has landed since counts as sent.
func readLocalStanding(ctx context.Context, conn *bconn.Connector, out *serverStatusJSON) {
	push, err := conn.SettleOpenPush(ctx)
	if err != nil {
		slog.WarnContext(ctx, "could not record what became of the last push", "error", err)
	}
	out.Push = push
	status, err := conn.Status(ctx)
	if err != nil {
		return
	}
	out.PendingPush = status.PendingPush
	out.PendingPull = status.PendingPull
	if !status.LastSync.IsZero() {
		out.LastSync = status.LastSync.Format(timeRFC3339)
	}
}

// addPendingChangesets fills in the terminology awaiting review.
//
// It is what makes the terms line able to say "proposed, awaiting review"
// rather than "never synced". The two are easy to confuse from the client's
// side, because they look identical in the sync cache: a governed edit becomes
// a change-set, the change-set holds it until a reviewer merges it, and until
// then no pull can bring it back down as a baseline. The distinction only
// exists on the server, so the client has to ask.
//
// Best-effort throughout: an unreachable server, an unclaimed project, or a
// server too old for the endpoint leaves the local snapshot standing as it was.
// Status must report what it can from a laptop on a train.
func addPendingChangesets(ctx context.Context, proj *project.Project, out *serverStatusJSON) {
	client, err := knowledgeClient(proj)
	if err != nil || client == nil {
		return
	}
	sets, err := client.ListChangesets(ctx, changesetInReview)
	if err != nil || len(sets) == 0 {
		return
	}
	if out.Terminology == nil {
		out.Terminology = &terminologyJSON{}
	}
	out.Terminology.PendingChangesets = len(sets)
	// Newest first, per the endpoint's contract: the head is the one a user
	// who just pushed is looking for.
	out.Terminology.PendingChangeset = sets[0].ID
	out.Terminology.PendingURL = changesetURL(proj, sets[0].ID)
}

func init() {
	addProjectFlag(serverStatusCmd)
	cli.RegisterCommandFactory(func(parent *cobra.Command, _ *cli.App) { parent.AddCommand(serverStatusCmd) })
}
