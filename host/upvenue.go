package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host/pluginhost"
)

// Where the convergence loop runs.
//
// `kapi up` is one verb with two venues: the loop on this machine, or the loop
// on the server the recipe binds, pushed, converged on org keys against the
// shared content memory and terminology, streamed back, pulled. Which one a run
// gets is decided here, once, so every surface that offers the verb decides it
// the same way. A surface that resolved it for itself would hand its callers a
// different `up` than the terminal gives: an agent that skipped the push would
// converge a stale server copy and pull nothing back.

// UpVenue names where a convergence run executes.
type UpVenue string

const (
	// UpVenueLocal runs the loop in this process.
	UpVenueLocal UpVenue = "local"
	// UpVenueServer dispatches the run to the plugin that owns the venue's
	// plumbing (the hidden `server-up` command).
	UpVenueServer UpVenue = "server"
)

// UpVenueOptions are the venue-relevant knobs of an up run.
type UpVenueOptions struct {
	// Local keeps the loop on this machine in a connected project. The run
	// still dispatches to the plumbing, which converges locally and then
	// pushes so the server copy never goes stale. With no plugin that serves
	// the project, the loop runs in this process and nothing is pushed.
	Local bool
	// ForceServer requires the server venue: a recipe that binds none fails
	// instead of running here, whatever the other options say.
	ForceServer bool
	// Plan is a dry run, which never dispatches: the server runs the same
	// loop, so the local plan against the working tree is the honest preview.
	Plan bool
}

// UpVenueDecision is the resolved answer to "where does this run happen".
type UpVenueDecision struct {
	// Venue is where the loop runs.
	Venue UpVenue
	// HasServer reports whether the recipe binds a convergence venue at all,
	// whether or not an installed plugin reads the block.
	HasServer bool
	// ServerURL is the bound venue's URL, for the line a surface prints
	// before the run.
	ServerURL string
	// Route is the plugin command the server venue dispatches to; nil for a
	// local run.
	Route *pluginhost.CommandRoute
	// NotPushed is why the results of a Local run in a connected project stay
	// on this machine: no installed plugin serves the project. It is empty for
	// every other run, and a surface shows it before the run.
	NotPushed string
}

// ResolveUpVenue decides where an `up` run executes for the recipe at
// projectPath. A recipe that binds a convergence venue runs there, through
// the installed plugin that provides the `server-up` plumbing and reads the
// recipe's server block.
//
// With no such plugin a connected project is refused, and the error names the
// plugin to install. Running it here instead would spend this machine's
// provider and leave the server without the results. Local asks for that run,
// and a plan runs nothing.
func (a *App) ResolveUpVenue(projectPath string, opts UpVenueOptions) (UpVenueDecision, error) {
	binding, hasServer := recipeServerBinding(projectPath)
	dec := UpVenueDecision{Venue: UpVenueLocal, HasServer: hasServer, ServerURL: binding.URL}
	if !hasServer {
		if opts.ForceServer {
			// A recipe that does not load names no server either way, so say
			// what is wrong with it.
			if _, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true}); err != nil {
				return dec, err
			}
			return dec, fmt.Errorf("--server needs a project connected to a bowrain server%s. Run 'kapi init --server <url>' to connect this project", venueBlockHint())
		}
		return dec, nil
	}

	problem := a.serverPluginProblem(serverUpCommand, binding.Key)
	switch {
	case problem != "" && opts.ForceServer:
		return dec, unservedError("up", problem)
	case opts.Plan:
		return dec, nil
	case problem != "" && opts.Local:
		dec.NotPushed = problem
		return dec, nil
	case problem != "":
		return dec, unservedError("up", problem+". To do the work on this machine and push nothing, pass --local")
	}
	// Both a server run and a Local one push. The plumbing refuses this too,
	// and an older plugin does not.
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return dec, err
	}
	if err := proj.RefuseRedactedPush(); err != nil {
		return dec, err
	}
	dec.Venue, dec.Route = UpVenueServer, a.PluginHost.CommandRoute(serverUpCommand)
	return dec, nil
}

// notPushedWarning is the line a surface shows before a local run whose
// results no installed plugin can push.
func notPushedWarning(reason string) string {
	return "warning: working on this machine; its results are not pushed to the server: " + reason
}

// upLoopRunsOnServer reports whether an `up` run with opts runs its loop on
// the server: the run dispatches to the server venue, and --local does not
// keep the loop on this machine. It reads ResolveUpVenue, the decision
// RunUpDispatch and `kapi up` dispatch on, so a check made before the run
// (ConvergeAISetup) cannot disagree with where the run goes.
func (a *App) upLoopRunsOnServer(projectPath string, opts UpVenueOptions) (bool, error) {
	dec, err := a.ResolveUpVenue(projectPath, opts)
	if err != nil {
		return false, err
	}
	return dec.Venue == UpVenueServer && !opts.Local, nil
}

// serverUpCommand is the hidden plumbing command a venue plugin contributes to
// own the server half of `kapi up`.
const serverUpCommand = "server-up"

// venueBlockHint names the recipe block a user would add to connect a project,
// as the registered venue extension spells it. A binary linking no platform has
// no key to name and gets no hint, the caller's next case tells it to install
// the plugin, which is the honest first step there.
func venueBlockHint() string {
	if key, ok := project.VenueKey(); ok {
		return fmt.Sprintf(" (a `%s:` block)", key)
	}
	return ""
}

// RunUpDispatch is the embedded `kapi up` with its venue resolved: a connected
// project runs on the server through the plugin plumbing, everything else runs
// the loop here. It is what an embedded surface (the MCP `up` tool, a UI)
// calls instead of RunUp, so an agent gets the run a human gets (push,
// converge at the venue, pull) rather than a local loop that leaves the server
// stale and the results unpulled.
//
// Both venues return the same ConvergeOutput: the plumbing speaks the same
// NDJSON document `kapi up --json` writes, and its closing result record is
// this function's return value.
func (a *App) RunUpDispatch(ctx context.Context, projectPath, sourceLang string, opts UpOptions) (*ConvergeOutput, error) {
	dec, err := a.ResolveUpVenue(projectPath, opts.VenueOptions())
	if err != nil {
		return nil, err
	}
	if dec.Venue != UpVenueServer {
		if dec.NotPushed != "" && opts.LogWriter != nil {
			fmt.Fprintln(opts.LogWriter, notPushedWarning(dec.NotPushed))
		}
		return a.RunUp(ctx, projectPath, sourceLang, opts)
	}
	// Local dispatches to the plumbing too, which then runs this machine's
	// loop and reads these three (venueArgs): they are refused only for a
	// server run.
	if opts.RecycleOnly && !opts.Local {
		return nil, errors.New("a recycle-only pass runs locally; this project converges on its server, so pass local to run it here")
	}
	if opts.PreReview && !opts.Local {
		return nil, errors.New("a pre-review runs locally; this project converges on its server, so pass local to run it here")
	}
	if len(opts.RunConfig) > 0 && !opts.Local {
		return nil, errors.New("a run with its own provider, credential or model runs locally; this project converges on its server, so pass local to run it here")
	}
	if notice := pluginhost.NoContextExchangeNotice(dec.Route.Plugin); notice != "" && opts.LogWriter != nil {
		fmt.Fprintln(opts.LogWriter, notice)
	}
	return runUpAtVenue(ctx, dec.Route, projectPath, opts)
}

// VenueOptions projects an embedded run's options onto the venue decision.
func (o UpOptions) VenueOptions() UpVenueOptions {
	return UpVenueOptions{Local: o.Local, ForceServer: o.ForceServer}
}

// runUpAtVenue dispatches the run to the venue plumbing and reads the result
// out of its NDJSON document. It always passes --json, which makes the
// subprocess's stdout a structured document. The flag also tells the plumbing
// not to prompt, since an embedded run has no one to answer.
func runUpAtVenue(ctx context.Context, route *pluginhost.CommandRoute, projectPath string, opts UpOptions) (*ConvergeOutput, error) {
	args, err := venueArgs(route, projectPath, opts)
	if err != nil {
		return nil, err
	}
	return runVenueArgs(ctx, route, args, opts)
}

// venueArgs renders opts as the plumbing's argv. A server run (opts.Local
// unset) takes only the flags the plumbing's manifest declares
// (ServerRunFlags); an option it does not read is refused here.
func venueArgs(route *pluginhost.CommandRoute, projectPath string, opts UpOptions) ([]string, error) {
	args := []string{"--project=" + projectPath, "--json"}
	if opts.MaxPasses > 0 && !opts.UntilGate {
		args = append(args, "--passes=1")
	} else if opts.MaxPasses > 0 {
		args = append(args, "--passes="+strconv.Itoa(opts.MaxPasses))
	}
	if opts.Jobs > 0 {
		args = append(args, "--jobs="+strconv.Itoa(opts.Jobs))
	}
	if opts.NoChecks {
		args = append(args, "--no-checks=true")
	}
	if opts.Materialize {
		args = append(args, "--materialize=true")
	}
	if opts.Local {
		if opts.RecycleOnly {
			args = append(args, "--recycle-only=true")
		}
		if opts.PreReview {
			args = append(args, "--pre-review=true")
		}
		args = append(args, runConfigArgs(opts.RunConfig)...)
		return append(args, "--local=true"), nil
	}
	declared, err := ServerRunFlags(route)
	if err != nil {
		return nil, err
	}
	var undeclared []string
	for _, arg := range args {
		name, _, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if !slices.Contains(declared, name) {
			undeclared = append(undeclared, "--"+name)
		}
	}
	if err := UndeclaredServerFlagError(undeclared); err != nil {
		return nil, err
	}
	return args, nil
}

// runConfigArgs renders a run's AI settings (RunFlagToolConfig shape) as the
// run flags `kapi up` takes, in runConfigFlags order. The plumbing's --local
// run parses those flags as `kapi up --local --provider …` forwards them.
func runConfigArgs(runConfig map[string]any) []string {
	var args []string
	for _, f := range runConfigFlags {
		if v, ok := runConfig[f.key]; ok && v != nil && fmt.Sprint(v) != "" {
			args = append(args, "--"+f.flag+"="+fmt.Sprint(v))
		}
	}
	return args
}

// runVenueArgs runs the plumbing with args and reads the result out of its
// NDJSON document.
func runVenueArgs(ctx context.Context, route *pluginhost.CommandRoute, args []string, opts UpOptions) (*ConvergeOutput, error) {

	// Streamed, not captured: the plumbing writes one event per line as the run
	// makes progress, and a caller with an OnEvent renders those lines live. A
	// buffered read would hand it the same events after the run finished, which
	// is a transcript rather than progress.
	fold := newUpResultFold(opts.OnEvent)
	if err := route.StreamStdout(ctx, fold.line, args...); err != nil {
		return nil, err
	}
	out, err := fold.result()
	if err != nil {
		return nil, fmt.Errorf("run on the server: %w", err)
	}
	return out, nil
}

// parseUpResultStream reads the closing result record out of an NDJSON `up`
// document. Every other line is a progress event; the record is discriminated
// by its type and carries the ConvergeOutput flat, so the same line decodes
// into the result a local run returns.
//
// The `context` record says what the run did with the project's context, and
// the `changeset` record what it proposed. A venue emits both apart from the
// result, because a proposal is made in the run's push phase, long before the
// result is known. Both are folded onto the result, so an embedded caller
// receives one object that describes the whole run, with a governed edit that
// waits for a reviewer among it.
func parseUpResultStream(raw []byte) (*ConvergeOutput, error) {
	fold := newUpResultFold(nil)
	for line := range strings.SplitSeq(string(raw), "\n") {
		fold.line([]byte(line))
	}
	return fold.result()
}

// upResultFold reads an NDJSON `up` document one line at a time, forwarding the
// run's progress events and keeping the records that make up its result. The
// same fold serves a buffered document and a streamed one, so a venue run is
// read identically whether or not the caller wanted live progress.
type upResultFold struct {
	onEvent   func(convergence.Event)
	found     *ConvergeOutput
	decodeErr error
	context   *connector.ContextExchange
	proposed  struct {
		ConceptsProposed int    `json:"concepts_proposed"`
		ChangesetID      string `json:"changeset_id"`
		ChangesetURL     string `json:"changeset_url"`
	}
}

func newUpResultFold(onEvent func(convergence.Event)) *upResultFold {
	return &upResultFold{onEvent: onEvent}
}

// line folds one NDJSON line. Records are discriminated by their type, which
// the run's progress events share with the framing records: an event's own
// EventType occupies the same `type` key.
func (f *upResultFold) line(raw []byte) {
	line := bytes.TrimSpace(raw)
	if len(line) == 0 {
		return
	}
	var kind struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(line, &kind); err != nil {
		return // a plugin line that is not part of the document
	}
	switch kind.Type {
	case "changeset":
		// Best-effort: a malformed proposal record must not fail a run whose
		// content half succeeded.
		_ = json.Unmarshal(line, &f.proposed)
	case "context":
		// Best-effort too: the run's content half stands without it.
		var exchange connector.ContextExchange
		if json.Unmarshal(line, &exchange) == nil {
			f.context = &exchange
		}
	case "result":
		var out ConvergeOutput
		if err := json.Unmarshal(line, &out); err != nil {
			f.decodeErr = fmt.Errorf("decode the run's result record: %w", err)
			return
		}
		f.found = &out
	default:
		if f.onEvent == nil || !convergence.KnownEventType(convergence.EventType(kind.Type)) {
			return
		}
		var ev convergence.Event
		if err := json.Unmarshal(line, &ev); err != nil {
			// A malformed event costs a progress line, never the run.
			return
		}
		f.onEvent(ev)
	}
}

// ServerRun names a server convergence run the way `kapi status --json` names
// one: its id, its state, the passes it has run, and the loop phase the
// server reports it in while it is going.
type ServerRun struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Passes int    `json:"passes"`
	Stage  string `json:"stage,omitempty"`
}

// ServerStream is the state of a stream on the server: what its needs-work
// set owes when the command reads it. `kapi up` and `kapi status` report it
// beside the run.
type ServerStream struct {
	Name string `json:"name"`
	// State is working, held, needs_person, behind or converged.
	State string `json:"state"`
	// HoldReason is why a held stream holds work: ai_unavailable,
	// needs_credits, quota_exceeded, provider_quota, needs_ai_key, read_only,
	// source_not_ready or first_import.
	HoldReason string `json:"hold_reason,omitempty"`
	// Owed counts the item and language pairs owed and not held; Held those
	// held; NeedsPerson those left to a person.
	Owed        int `json:"owed"`
	Held        int `json:"held"`
	NeedsPerson int `json:"needs_person"`
	// Behind names the languages that owed work when the stream last went
	// quiet.
	Behind []string `json:"behind,omitempty"`
}

// streamTextLimit is the longest a stream's name, state or reason is
// printed, in characters. All are the server's text.
const streamTextLimit = 60

// Line says where the stream stands when it owes work, in one line: "stream
// main held (needs_credits) · 3 held · 2 owed". Empty for a converged stream,
// a stream being worked and a nil one.
func (s *ServerStream) Line() string {
	if s == nil || (s.State != "held" && s.State != "needs_person" && s.State != "behind") {
		return ""
	}
	parts := []string{"stream " + termtext.Plain(s.Name, streamTextLimit) + " " + termtext.Plain(s.State, streamTextLimit)}
	if s.HoldReason != "" {
		parts[0] += " (" + termtext.Plain(s.HoldReason, streamTextLimit) + ")"
	}
	if s.Held > 0 {
		parts = append(parts, fmt.Sprintf("%d held", s.Held))
	}
	if s.NeedsPerson > 0 {
		parts = append(parts, fmt.Sprintf("%d need a person", s.NeedsPerson))
	}
	if s.Owed > 0 {
		parts = append(parts, fmt.Sprintf("%d owed", s.Owed))
	}
	return strings.Join(parts, " · ")
}

// RunWatch is what happened to the caller's view of a server run.
type RunWatch struct {
	// Complete reports that the event stream reached the run's terminal event.
	Complete bool `json:"complete"`
	// Reason is done, timeout or stream_error.
	Reason string `json:"reason"`
	// Stage is the loop phase of the last event the caller saw, for a watch
	// that ended early. It is empty when no event named one.
	Stage string `json:"stage,omitempty"`
	// Detail carries what went wrong when the state could not be re-read, so a
	// reader knows the state beside it is the last one seen.
	Detail string `json:"detail,omitempty"`
}

// The longest a piece of a server run's text is kept in an embedded result,
// in characters.
const (
	venueNameLimit   = 200
	venueReasonLimit = 400
)

// plainVenueResult makes plain the text of a server run's result that the
// server wrote: the run's id, state and stage, what ended the watch, and each
// unwritten translation's file, block, language and reason. An embedded
// caller shows them to a person, and they follow the rule a terminal line
// gets (termtext.Plain).
func plainVenueResult(out *ConvergeOutput) {
	if out.Run != nil {
		out.Run.ID = termtext.Plain(out.Run.ID, venueNameLimit)
		out.Run.State = termtext.Plain(out.Run.State, venueNameLimit)
		out.Run.Stage = termtext.Plain(out.Run.Stage, venueNameLimit)
	}
	if out.Stream != nil {
		out.Stream.Name = termtext.Plain(out.Stream.Name, venueNameLimit)
		out.Stream.State = termtext.Plain(out.Stream.State, venueNameLimit)
		out.Stream.HoldReason = termtext.Plain(out.Stream.HoldReason, venueNameLimit)
		for i, l := range out.Stream.Behind {
			out.Stream.Behind[i] = termtext.Plain(l, venueNameLimit)
		}
	}
	if out.Watch != nil {
		out.Watch.Reason = termtext.Plain(out.Watch.Reason, venueNameLimit)
		out.Watch.Stage = termtext.Plain(out.Watch.Stage, venueNameLimit)
		out.Watch.Detail = termtext.Plain(out.Watch.Detail, venueReasonLimit)
	}
	for i, u := range out.Unwritten {
		out.Unwritten[i] = connector.UnwrittenEdition{
			File:     termtext.Plain(u.File, venueNameLimit),
			Block:    termtext.Plain(u.Block, venueNameLimit),
			Language: termtext.Plain(u.Language, venueNameLimit),
			Reason:   termtext.Plain(u.Reason, venueReasonLimit),
		}
	}
}

// result reports what the document said the run produced.
func (f *upResultFold) result() (*ConvergeOutput, error) {
	if f.decodeErr != nil {
		return nil, f.decodeErr
	}
	if f.found == nil {
		return nil, errors.New("the run produced no result record")
	}
	plainVenueResult(f.found)
	if f.context != nil {
		plain := f.context.Plain()
		f.found.Context = &plain
	}
	if f.proposed.ConceptsProposed > 0 {
		f.found.ConceptsProposed = f.proposed.ConceptsProposed
		f.found.ChangesetID = f.proposed.ChangesetID
		f.found.ChangesetURL = f.proposed.ChangesetURL
	}
	return f.found, nil
}

// ServerRunFlags returns the flags the venue plumbing's manifest declares a
// server run reads: the only flags kapi forwards to a server run. A manifest
// with no declaration comes from a plugin older than this kapi, and a server
// run through it is refused with the command that updates it.
func ServerRunFlags(route *pluginhost.CommandRoute) ([]string, error) {
	if !route.Command.DeclaresFlags() {
		return nil, outdatedVenuePluginError(route.Plugin)
	}
	names := make([]string, 0, len(route.Command.Flags))
	for _, f := range route.Command.Flags {
		names = append(names, f.Name)
	}
	return names, nil
}

// outdatedVenuePluginError says that p predates the flag declaration a
// server run needs, and how to update it.
func outdatedVenuePluginError(p *pluginhost.Plugin) error {
	return fmt.Errorf("the %s plugin %s (%s) is older than this kapi: its manifest does not declare the flags a server run reads, so kapi up cannot hand it the run. %s",
		p.Name(), p.Version(), p.Dir, pluginUpdateAdvice(p))
}

// pluginUpdateAdvice says how to update p, from how it was installed. A
// plugin in a Homebrew Cellar gets the formula's upgrade, and one kapi's own
// installer manages (kapiManagedPlugin) gets the command that installs the
// version released with this kapi, or `kapi plugin update` when this build
// names no release or the plugin has its own. An update keeps the version a
// plugin was pinned to, so it is not the advice where a version is known. Any
// other gets the directory that holds it and the advice to replace it, with no
// command that would not apply.
func pluginUpdateAdvice(p *pluginhost.Plugin) string {
	if formula := brewFormulaOf(p.Dir); formula != "" {
		return "Update the plugin: brew upgrade " + formula
	}
	if kapiManagedPlugin(p) {
		if hint, ok := PluginHintFor(p.Name()); ok {
			if version, ok := releaseOf(KapiVersion()); ok && version != p.Version() {
				return fmt.Sprintf("Install version %s, released with this kapi: %s", version, pluginInstallCommand(hint.Plugin, version))
			}
		}
		return "Update the plugin: kapi plugin update " + termtext.ShellArg(p.Name())
	}
	return "Replace the plugin in " + p.Dir + " with a newer release; kapi's installer does not manage " + p.Source.Label
}

// kapiManagedPlugin reports whether kapi's plugin installer manages p: it
// recorded the install (installed.json), or p sits in the user plugin root.
func kapiManagedPlugin(p *pluginhost.Plugin) bool {
	if _, err := pluginhost.ReadInstalledMetadata(p.Dir); err == nil {
		return true
	}
	return p.Source.Order == pluginhost.UserSourceOrder
}

// UndeclaredServerFlagError refuses the flags set, which a server run does
// not read, or is nil when there are none.
func UndeclaredServerFlagError(set []string) error {
	if len(set) == 0 {
		return nil
	}
	return fmt.Errorf("%s applies to a run on this machine; the server runs its own loop with its workspace's settings. Add --local to run here with %s",
		strings.Join(set, ", "), strings.Join(set, ", "))
}

// brewFormulaOf is the Homebrew formula that installed the plugin in dir,
// read off the Cellar path the plugin directory links into
// (.../Cellar/<formula>/<version>/...), or "" when dir is not in a Cellar.
// A beta install (bowrain-cli-beta) is named as such.
func brewFormulaOf(dir string) string {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(real), "/")
	for i, part := range parts {
		if part == "Cellar" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}
