package cli

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/pluginhost"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// NewUpCmd creates `kapi up`: bring the project up to date.
// The recipe is the desired state, and `up` runs the project's
// default flow over all content across every target language, looping until
// every gated scope ships or waits for review. It reuses the same engine
// as the no-argument `kapi run` (RunDefaultFlowConverge), with until-gate
// looping ON by default.
//
// up owns the verb in every install (the no-shadowing rule). The venue is
// resolved here: when the recipe binds a convergence venue, the run is
// dispatched to the plugin that provides the hidden `server-up` plumbing
// (kapi-bowrain): push, converge on the server, stream progress, pull
// results. With no such plugin the command fails, unless --local asks for the
// run on this machine. A recipe that binds none runs locally via ExecuteUp. The
// resolved venue is printed up front whenever a bound venue makes the choice
// ambiguous.
func NewUpCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "up",
		Short:   "Bring the project up to date: run the default flow and stop where a gate holds content back",
		GroupID: "work",
		Args:    cobra.NoArgs,
		Long: `Bring the project up to date: kapi.yaml declares the languages, the flow, and
the gates that decide shippable; kapi up runs the project's default flow
(defaults.flow) over every target language, looping until every gated locale is
shippable or waits for review.

Without defaults.flow, up runs the built-in default flow, Memory reuse (recycle)
followed by AI translate, so a kapi.yaml needs no flow YAML at all to catch up.
Setting defaults.flow replaces the built-in default.

Before each pass, up re-syncs the project block store with the working tree:
edited source files, a store written by another kapi version, or a missing
store trigger a re-extraction (the same shared path behind the desktop's
Re-extract). --no-extract opts out.

Each pass re-derives coverage from the working tree, runs the flow only for
the locales still short of their gate, and stops when everything ships, a pass
makes no progress (the remainder waits for review, because it needs a person), or the
pass cap is reached. After each pass the project's bound checks run over what was
produced: a translation with failing findings (dropped placeholders,
terminology violations) still counts as translated, which it is, and holds its
locale out of shipping until the finding is fixed. 'kapi status' runs the same checks and
reports the same verdict. --no-checks opts out.

The materialize policy determines whether the run owns delivery of the
target-language files. Under 'defaults.materialize: on-converge' (or the
--materialize flag) it does, and the ship gate holds it back: each pass drafts
into a run-local tree, and only a locale whose gated collections are all shippable
has its files written where kapi.yaml points, and the files of a locale
waiting for review are absent, not merely unblessed. The default ('manual') leaves delivery to
'kapi merge' and claims no gate.

Venue: in a server-connected project (a kapi.yaml with a server: block) the loop
runs on the Bowrain server by default, through the bowrain plugin, on
the org's keys, against the org's shared Memory and terminology, and this command
pushes local changes, streams the server run's live progress, and pulls the
produced targets. --local keeps the loop on this machine and then pushes the
results so the server never goes stale. Without a bowrain plugin that reads
the server: block, up fails and names the version to install; --local then
runs the loop here and pushes nothing. --server fails in a project with no
server: block. The resolved venue is printed first whenever kapi.yaml
connects to a server. Without that block, up is purely local.

--plan is a dry run in every venue: instead of running anything, up reports
the pending work per (collection, locale): blocks missing a target, exact Memory
leverage, the remaining AI work, and a rough token estimate, computed locally
against the working tree, with no provider calls and no writes. Combine with
--json for agents.

up never fails the build on target drift: target content that is pending or
waiting for review is normal toil, reported rather than thrown. Use 'kapi status' to inspect
standing without running anything, and 'kapi check --ship' to enforce the
gates (e.g. before a release tag).

--passes 1 runs a single pass (the behavior of the bare 'kapi run');
--passes N caps the loop at N passes.

--recycle-only fills the targets the content memory answers exactly and
stops: one pass, no provider calls. Near matches and the rest of the work wait
for a full run. Kapi Desktop runs the same pass when it reads a project's
files.

--pre-review, after the run, has the AI review tool score each translation
awaiting review against the voice and terms that apply to its file. A score is
advisory: it never approves a block, and 'kapi status --review' lists it.`,
		Example: `  kapi up                # run the default flow; stop where a gate holds content back
  kapi up --plan         # dry run: pending work, content-memory leverage, and a token estimate per locale
  kapi up --passes 1     # a single pass over every locale that needs work
  kapi up --recycle-only # fill exact content-memory matches only, with no provider
  kapi up --pre-review   # then have the AI model score the translations awaiting review
  kapi up --materialize  # also write target-language files for the shippable locales
  kapi up --local        # connected project: run the loop on this machine, then push the results
  kapi up -p kapi.yaml   # bring the project of this kapi.yaml up to date`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			projectPath, err := ResolveProjectPath(cmd)
			if err != nil {
				return err
			}
			if projectPath == "" {
				return errors.New("kapi up needs a project. Pass -p <path to kapi.yaml> or run from inside a kapi project directory")
			}
			return runUpWithVenue(a, cmd, projectPath)
		},
	}

	AddProjectFlag(cmd)
	a.AddUpRunFlags(cmd)
	AddUpFlags(cmd)
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return host.UpFlagError(err) })
	cmd.Flags().Bool("local", false, "run the loop on this machine even when kapi.yaml declares a server (the results are then pushed so the server stays current)")
	cmd.Flags().Bool("server", false, "require the server venue: fail when kapi.yaml has no server: block, rather than run the loop on this machine")
	cmd.Flags().Duration("timeout", 15*time.Minute, "server venue: maximum time to wait for the server run to finish before pulling available results")
	// Registered here as well as in the plumbing that acts on it: this command
	// parses argv and forwards what the user set, so a flag only the plumbing
	// declares is rejected as unknown before the plumbing ever runs.
	cmd.Flags().Bool("fail-on-incomplete-watch", false, "server venue: when the run's event stream ends before the run does, pull nothing and fail, instead of reporting it and pulling what is ready")
	cmd.Flags().Bool("fail-on-unwritten", false, "server venue: exit 1 when the pull could not write a translation, instead of reporting it and writing the rest")
	return cmd
}

// runUpWithVenue executes the run at the venue host.ResolveUpVenue picks, the
// same decision every surface offering the verb makes, an agent over MCP
// included. What is the terminal's own is here: the resolved-venue line, the
// user's flags re-rendered as argv for the plumbing subprocess, and the live
// stdio the subprocess inherits.
func runUpWithVenue(a *App, cmd *cobra.Command, projectPath string) error {
	local := BoolFlag(cmd, "local")
	forceServer := BoolFlag(cmd, "server")
	if local && forceServer {
		return errors.New("--local and --server are mutually exclusive")
	}
	if BoolFlag(cmd, host.PrintOpsFlag) {
		// The change set a pass would apply is computed where the files are:
		// on this machine, writing nothing and pushing nothing.
		if forceServer {
			return errors.New("--print-ops runs one pass on this machine; it cannot be combined with --server")
		}
		return a.WithPrintedOps(cmd, func() error { return a.ExecuteUp(cmd, projectPath) })
	}

	dec, err := a.ResolveUpVenue(projectPath, upVenueOptions(cmd))
	if err != nil {
		return err
	}

	if dec.Venue == host.UpVenueServer {
		// --local dispatches to the plumbing too, which then runs this
		// machine's loop: these two are refused only for a server run.
		if BoolFlag(cmd, "recycle-only") && !local {
			return errors.New("--recycle-only runs on this machine; add --local to run it in a server-connected project")
		}
		if BoolFlag(cmd, "pre-review") && !local {
			return errors.New("--pre-review runs on this machine; add --local to run it in a server-connected project")
		}
		// A server run forwards only the flags the plumbing's manifest declares
		// it reads, and refuses the rest here, before dispatch: the plumbing
		// parses kapi up's whole flag surface, so it would accept a flag it
		// does nothing with. A plugin whose manifest declares none predates
		// this kapi and is refused with the command that updates it. Under
		// --local the plumbing runs this machine's loop, which reads them all.
		if !local {
			declared, err := host.ServerRunFlags(dec.Route)
			if err != nil {
				return err
			}
			if err := host.UndeclaredServerFlagError(UndeclaredFlags(cmd, declared, "server")); err != nil {
				return err
			}
		}
		printUpVenue(a, cmd, local, dec.ServerURL)
		if notice := pluginhost.NoContextExchangeNotice(dec.Route.Plugin); notice != "" {
			fmt.Fprintln(cmd.ErrOrStderr(), notice)
		}
		return pluginhost.ExecPluginCommand(cmd.Context(), dec.Route, forwardedFlagArgs(cmd.Flags(), "server"))
	}

	a.WarnResultsNotPushed(cmd, dec)
	// The server venue's own flags wait on a server run, so a run on this
	// machine refuses them rather than accepting a flag it cannot honour.
	for _, name := range []string{"timeout", "fail-on-incomplete-watch", "fail-on-unwritten"} {
		if cmd.Flags().Changed(name) {
			return fmt.Errorf("--%s applies to a server run; this run is on this machine", name)
		}
	}
	return a.ExecuteUp(cmd, projectPath)
}

// upVenueOptions reads the venue knobs off the command's flags.
func upVenueOptions(cmd *cobra.Command) host.UpVenueOptions {
	return host.UpVenueOptions{
		Local:       BoolFlag(cmd, "local"),
		ForceServer: BoolFlag(cmd, "server"),
		Plan:        BoolFlag(cmd, "plan"),
	}
}

// printUpVenue names the resolved venue on stderr before the run starts.
// Printed only when a bound venue makes the choice ambiguous; a plain
// local project gets no banner. Suppressed under --quiet and --json (the
// NDJSON stream is the machine surface; agents read the plan/events).
func printUpVenue(a *App, cmd *cobra.Command, local bool, serverURL string) {
	if a.Quiet || BoolFlag(cmd, "json") {
		return
	}
	target := serverURL
	if target == "" {
		target = "server"
	}
	if local {
		fmt.Fprintf(cmd.ErrOrStderr(), "Venue: local (--local), running the loop on this machine; results push to %s.\n", target)
		return
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Venue: server, running the loop on %s (use --local to run it on this machine).\n", target)
}

// UndeclaredFlags names, as typed, each of cmd's own flags that is set and is
// neither in declared nor in consumed. Flags cmd inherits from the root are
// not its own and are left out.
func UndeclaredFlags(cmd *cobra.Command, declared []string, consumed ...string) []string {
	var set []string
	// VisitAll and Changed: the local set is a copy, whose own record of
	// what was set is empty.
	cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if f.Changed && !slices.Contains(declared, f.Name) && !slices.Contains(consumed, f.Name) {
			set = append(set, "--"+f.Name)
		}
	})
	return set
}

// forwardedFlagArgs re-renders the flags the user set as argv for the plugin
// plumbing subprocess, which parses the same flag surface itself. Flags named
// in except are venue-resolution flags the core owns and the plumbing does
// not know.
func forwardedFlagArgs(fs *pflag.FlagSet, except ...string) []string {
	skip := map[string]bool{}
	for _, name := range except {
		skip[name] = true
	}
	var args []string
	fs.Visit(func(f *pflag.Flag) {
		if skip[f.Name] {
			return
		}
		if sv, ok := f.Value.(pflag.SliceValue); ok {
			for _, v := range sv.GetSlice() {
				args = append(args, "--"+f.Name, v)
			}
			return
		}
		// --name=value survives every value shape (bools, negatives,
		// empty strings) without argv ambiguity.
		args = append(args, "--"+f.Name+"="+f.Value.String())
	})
	return args
}
