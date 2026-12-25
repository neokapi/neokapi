//go:build !js

package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	pb "github.com/neokapi/neokapi/core/plugin/proto/v1"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/host/venue/overlay"
	"github.com/spf13/pflag"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// connectorRPCTimeout is the deadline for the source-connector calls that
// only report (status, ls): it guards against a hung daemon. Push and pull
// move the project's content and take as long as that content does, so they
// run under the caller's context alone; interrupting kapi still stops them.
var connectorRPCTimeout = 5 * time.Minute

// SourceConnectorOpsClaimed lists the standard op names handled by the
// generic source-connector dispatcher. Plugins that follow the
// SourceConnectorService schema should register a dispatcher with these
// op names.
var SourceConnectorOpsClaimed = []string{"push", "pull", "status", "ls"}

// SourceConnectorCall is one source-connector op with its arguments read: the
// project the daemon acts on and the values the op takes.
type SourceConnectorCall struct {
	Op string
	// ProjectRoot is the absolute path the daemon receives as ProjectRef.Root.
	ProjectRoot string
	// Paths limits push and ls to these paths.
	Paths   []string
	Force   bool
	DryRun  bool
	Locales []string
	// All makes pull list each translation it held back because its source
	// changed or a reviewer rejected it (--all), rather than count them.
	All bool
	// FailOnUnwritten makes a pull that could not write a translation an
	// error, after it has listed each one.
	FailOnUnwritten bool
	// Stream is the stream push and pull act on. Empty leaves the daemon to
	// resolve it from the project's checkout on this request.
	Stream string
	// Preview makes a push a preview: the content only, into an overlay
	// stream over main that the server drafts nothing in.
	Preview bool
	// PullRequest is --pr: the GitHub pull request a preview is for, as a
	// number or "owner/repo#<n>". overlay.Resolve names the overlay from it,
	// from Stream, or from the CI job.
	PullRequest string
	// Origin is the resolved origin of a preview's overlay, and Head the
	// commit its content is built from.
	Origin venue.OverlayOrigin
	Head   string
	// ReplaceSettings makes a push write the governance and project settings
	// in kapi.yaml over the server's (--replace-settings).
	ReplaceSettings bool
	// JSON makes push and pull print their result as one JSON object (--json)
	// rather than as lines of text.
	JSON bool
	// LastKnown is the file pull keeps the last known translations in
	// (--last-known). Empty keeps them in the checkout's sync state.
	LastKnown string
	// At names the release tag pull reads the translations of (--at),
	// rather than the live ones.
	At string
	// Bundle names the published bundle pull reads the translations of
	// (--bundle): a pointer or manifest URL or path, or the project's
	// delivery root URL, under which the stream's latest pointer sits.
	// Prepare resolves "latest" to the root KAPI_BUNDLE_BASE names.
	Bundle string
	// Collections names the recipe collections pull writes (--collection,
	// repeatable). Empty writes every collection.
	Collections []string
}

// exchangesContext reports a call that reads or sends the project's context:
// a push that sends, and a pull of the live translations.
func (c SourceConnectorCall) exchangesContext() bool {
	switch c.Op {
	case "push":
		return !c.DryRun && !c.Preview
	case "pull":
		return !c.DryRun && c.At == "" && c.Bundle == ""
	}
	return false
}

// BundleBaseEnvVar names the project's delivery root `kapi pull --bundle latest`
// reads the stream's latest publication under, for example
// https://cdn.example.com.
const BundleBaseEnvVar = "KAPI_BUNDLE_BASE"

// genericSourceConnectorDispatcher routes "push", "pull", "status" and "ls" to
// the corresponding RPC on the framework's SourceConnectorService. It is the
// default dispatcher kapi installs for any plugin that declares
// source_connectors in its manifest.
//
// It resolves the project the way every kapi command does and sends the
// daemon the project's root; loading the recipe is the daemon's job.
type genericSourceConnectorDispatcher struct {
	pluginName string
}

// NewGenericSourceConnectorDispatcher returns a dispatcher that routes
// "push", "pull", "status", "ls" to the framework's
// SourceConnectorService. Most plugins want this; specialised plugins
// can implement SourceConnectorDispatcher themselves.
func NewGenericSourceConnectorDispatcher(pluginName string) SourceConnectorDispatcher {
	return &genericSourceConnectorDispatcher{pluginName: pluginName}
}

func (g *genericSourceConnectorDispatcher) Plugin() string { return g.pluginName }

// Prepare reads op's arguments. The op's own flags, -p/--project, -h/--help and
// kapi's persistent flags parse, and any other flag refuses the call. The
// daemon carries only what the op defines. Running anyway would perform a
// different operation from the one typed, such as a push of every path when an
// unknown flag took the path after it as its value. Push and ls take paths;
// status and pull take none.
//
// With no -p, the project resolves through project.ResolveRecipePath, so
// KAPI_NO_PROJECT leaves the op without a project and Prepare refuses it.
func (g *genericSourceConnectorDispatcher) Prepare(op string, args []string) (SourceConnectorCall, error) {
	call := SourceConnectorCall{Op: op}
	flags, takesPaths, err := sourceConnectorFlags(&call)
	if err != nil {
		return call, err
	}
	var explicit string
	var help bool
	flags.StringVarP(&explicit, "project", "p", "", "path to kapi.yaml or its directory (found from the working directory if omitted)")
	flags.BoolVarP(&help, "help", "h", false, "help for "+op)
	routeFlags := pflag.NewFlagSet(op, pflag.ContinueOnError)
	routeFlags.AddFlagSet(flags)
	flags.AddFlagSet(KapiPersistentFlags())

	if err := flags.Parse(args); err != nil {
		return call, fmt.Errorf("kapi %s did not run: %w. kapi %s --help lists the flags it takes", op, err, op)
	}
	if op == "pull" || op == "push" {
		call.JSON, _ = flags.GetBool("json")
	}
	if op == "pull" {
		if err := resolveBundle(&call); err != nil {
			return call, err
		}
	}
	if help {
		usage := ""
		if takesPaths {
			usage = "[paths...]"
		}
		return call, &RouteHelp{Op: op, Usage: usage, Flags: routeFlags}
	}
	positional := flags.Args()
	switch {
	case takesPaths:
		call.Paths = positional
	case len(positional) > 0:
		return call, fmt.Errorf("kapi %s did not run: it takes no paths, and was given %s", op, strings.Join(positional, " "))
	}

	root, err := sourceConnectorProjectRoot(op, explicit)
	if err != nil {
		return call, err
	}
	call.ProjectRoot = root
	if op == "push" {
		return call, refuseRedactedPush(root)
	}
	return call, nil
}

// refuseRedactedPush refuses a push of the project at root, a directory or a
// recipe, while it declares a redaction policy. The plugin asks the same
// question. kapi asks it first, since the plugin is installed on its own and
// can be older.
func refuseRedactedPush(root string) error {
	layout, err := project.LayoutFor(root)
	if err != nil {
		return err
	}
	p, err := project.LoadWithOptions(layout.RecipePath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return err
	}
	return p.RefuseRedactedPush()
}

// sourceConnectorFlags returns the flags call.Op takes, bound to call, and
// whether the op takes paths.
func sourceConnectorFlags(call *SourceConnectorCall) (flags *pflag.FlagSet, takesPaths bool, err error) {
	flags = pflag.NewFlagSet(call.Op, pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	switch call.Op {
	case "status":
	case "ls":
		takesPaths = true
	case "push":
		takesPaths = true
		flags.BoolVar(&call.Force, "force", false, "re-upload everything, even unchanged blocks")
		flags.BoolVar(&call.DryRun, "dry-run", false, "show what would be uploaded without sending it")
		flags.StringVar(&call.Stream, "stream", "", "stream to push to (default: the checkout's branch or CI branch)")
		flags.BoolVar(&call.Preview, "preview", false, "push the content only, into a preview stream over main, with AI drafting off unless the pull request has the bowrain:draft label: name it with --stream or --pr (default: the pull or merge request of the CI job)")
		flags.StringVar(&call.PullRequest, "pr", "", "GitHub pull request a --preview is for, as a number or owner/repo#<n>; its overlay is pr/<n>")
		flags.BoolVar(&call.ReplaceSettings, "replace-settings", false, "send the languages, rules and other project settings in kapi.yaml in place of the server's, also when this checkout never took those; --dry-run names what they replace")
	case "pull":
		flags.BoolVar(&call.Force, "force", false, "re-download everything, even unchanged content")
		flags.BoolVar(&call.DryRun, "dry-run", false, "show what would change without writing files")
		flags.StringSliceVar(&call.Locales, "locale", nil, "languages to download (e.g. fr,de)")
		flags.BoolVar(&call.All, output.AllFlag, false, "list each translation held back because its source changed, a reviewer rejected it, or the file has an approved one or one the server never had, and each one filled in; by default text output counts them, and --json is always complete")
		flags.BoolVar(&call.FailOnUnwritten, "fail-on-unwritten", false, "exit 1 when a translation could not be written, or when the server could not be reached and no last known translations were recorded")
		flags.StringVar(&call.Stream, "stream", "", "stream to pull from (default: the checkout's branch or CI branch)")
		flags.StringVar(&call.LastKnown, "last-known", "", "file the last known translations are kept in, for a build to cache (default: the checkout's sync state)")
		flags.StringVar(&call.At, "at", "", "release tag to pull the translations of, as they stood when it was made (default: the live translations)")
		flags.StringVar(&call.Bundle, "bundle", "", "published bundle to pull the translations of, read without the server: latest (under $"+BundleBaseEnvVar+"), the project's delivery root URL, or the URL or path of a bundle pointer or manifest")
		flags.StringArrayVar(&call.Collections, "collection", nil, "write only the files of this collection of kapi.yaml (repeatable); the checkout's position in the stream stays where it was")
	default:
		return nil, false, fmt.Errorf("unknown source-connector op %q", call.Op)
	}
	return flags, takesPaths, nil
}

// sourceConnectorProjectRoot resolves the project op acts on from explicit, the
// -p value, and returns the root the daemon receives: the absolute directory
// holding kapi.yaml, as ProjectRef documents, or the recipe's own path when it
// has another name, which the daemon loads directly.
func sourceConnectorProjectRoot(op, explicit string) (string, error) {
	recipe, err := project.ResolveRecipePath(explicit)
	if err != nil {
		return "", err
	}
	if recipe == "" {
		if os.Getenv(project.NoProjectEnvVar) != "" {
			return "", fmt.Errorf("kapi %s did not run: %s is set and no -p was given, so it has no project. Pass -p <path to kapi.yaml>",
				op, project.NoProjectEnvVar)
		}
		return "", fmt.Errorf("kapi %s did not run: no kapi project found. Pass -p <path to kapi.yaml> or run from inside a kapi project directory", op)
	}
	if filepath.Base(recipe) == project.RecipeFileName {
		return filepath.Dir(recipe), nil
	}
	return recipe, nil
}

// daemonError is the failure of a call to the daemon. A daemon answers with
// FailedPrecondition when its message is an instruction to the person, and
// that message stands alone.
func daemonError(op string, err error) error {
	if st, ok := status.FromError(err); ok && st.Code() == codes.FailedPrecondition {
		if both := bothChangedIn(st); both != nil {
			return both
		}
		return errors.New(st.Message())
	}
	return fmt.Errorf("daemon %s: %w", op, err)
}

// Dispatch runs a prepared call against the daemon.
func (g *genericSourceConnectorDispatcher) Dispatch(ctx context.Context, client *DaemonClient, call SourceConnectorCall) error {
	if client == nil || client.Conn == nil {
		return errors.New("daemon client has no gRPC connection")
	}
	ref := &pb.ProjectRef{Root: call.ProjectRoot}

	sc := pb.NewSourceConnectorServiceClient(client.Conn)

	// Each RPC call gets a per-call deadline derived from the caller's context.
	// This guards against a hung daemon without cancelling the outer command ctx.
	rpcCtx := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, connectorRPCTimeout)
	}

	switch call.Op {
	case "status":
		callCtx, cancel := rpcCtx()
		defer cancel()
		resp, err := sc.Status(callCtx, &pb.StatusRequest{Project: ref}) //nolint:contextcheck // callCtx derives from the caller ctx via the rpcCtx closure
		if err != nil {
			return daemonError("Status", err)
		}
		fmt.Printf("connector: %s\n", resp.GetConnectorId())
		fmt.Printf("files: %d  blocks: %d  words: %d\n", resp.GetFileCount(), resp.GetItemCount(), resp.GetWordCount())
		fmt.Printf("pending push: %d  pending pull: %d\n", resp.GetPendingPush(), resp.GetPendingPull())
		if last := resp.GetLastSync(); last != "" {
			fmt.Printf("last sync: %s\n", last)
		}
		for _, e := range resp.GetErrors() {
			fmt.Fprintf(os.Stderr, "warning: %s\n", e)
		}
		return nil

	case "ls":
		callCtx, cancel := rpcCtx()
		defer cancel()
		resp, err := sc.ListFiles(callCtx, &pb.ListFilesRequest{Project: ref, Paths: call.Paths}) //nolint:contextcheck // callCtx derives from the caller ctx via the rpcCtx closure
		if err != nil {
			return daemonError("ListFiles", err)
		}
		for _, f := range resp.GetFiles() {
			fmt.Printf("%s\t%s\t%d blocks\t%d words\t%d dirty\n",
				f.GetPath(), f.GetFormat(), f.GetBlockCount(), f.GetWordCount(), f.GetDirtyCount())
		}
		return nil

	case "push":
		if call.PullRequest != "" && !call.Preview {
			return errors.New("--pr names the pull request of a --preview push, and this push is no preview")
		}
		if call.ReplaceSettings {
			if call.Preview {
				return ErrPreviewCarriesNoSettings
			}
			if err := replaceSettingsTaken(ctx, pb.NewDaemonControlServiceClient(client.Conn)); err != nil {
				return err
			}
		}
		if call.Preview {
			if err := previewTaken(ctx, pb.NewDaemonControlServiceClient(client.Conn)); err != nil {
				return err
			}
			if err := previewStream(ctx, &call); err != nil {
				return err
			}
		}
		resp, err := sc.Push(ctx, &pb.PushRequest{
			Project:           ref,
			Paths:             call.Paths,
			Force:             call.Force,
			DryRun:            call.DryRun,
			Stream:            call.Stream,
			Preview:           call.Preview,
			OverlayOriginKind: call.Origin.Kind,
			OverlayOriginRef:  call.Origin.Ref,
			OverlayHead:       call.Head,
			ReplaceSettings:   call.ReplaceSettings,
		})
		if err != nil {
			if refused := refusedPushReport(err); refused != nil && call.JSON {
				if perr := printPushJSON(os.Stdout, os.Stderr, refused); perr != nil {
					return errors.Join(daemonError("Push", err), perr)
				}
			}
			return daemonError("Push", err)
		}
		if err := streamHonoured("push", call.Stream, resp.GetStream()); err != nil {
			return err
		}
		if call.JSON {
			if err := printPushJSON(os.Stdout, os.Stderr, resp); err != nil {
				return err
			}
		} else if report := resp.GetReport(); report != "" {
			fmt.Print(report)
		} else {
			fmt.Printf("pushed %d blocks (%d words) across %d files; uploaded: %d; assets: %d; push_id: %s\n",
				resp.GetBlocksPushed(), resp.GetWordCount(), resp.GetFilesScanned(), resp.GetBlocksUploaded(), resp.GetAssetsPushed(), resp.GetPushId())
			printPushExtras(resp)
		}
		if te := resp.GetTerminologyError(); te != "" {
			return fmt.Errorf("the content above was pushed; its terminology was not: %s", te)
		}
		if ae := resp.GetAutomationError(); ae != "" {
			return errors.New(ae)
		}
		return nil

	case "pull":
		if len(call.Collections) > 0 {
			if err := collectionsTaken(ctx, pb.NewDaemonControlServiceClient(client.Conn)); err != nil {
				return err
			}
		}
		resp, err := sc.Pull(ctx, &pb.PullRequest{
			Project: ref,
			Locales: call.Locales,
			Force:   call.Force,
			DryRun:  call.DryRun,
			// This kapi prints the translations the pull could not write.
			ListsUnwritten: true,
			Stream:         call.Stream,
			LastKnown:      call.LastKnown,
			At:             call.At,
			Bundle:         call.Bundle,
			ListsContext:   true,
			Collections:    call.Collections,
		})
		if err != nil {
			return daemonError("Pull", err)
		}
		if err := bundleHonoured(call.Bundle, resp.GetLevel()); err != nil {
			return err
		}
		if err := streamHonoured("pull", call.Stream, resp.GetStream()); err != nil {
			return err
		}
		if err := atHonoured(call.At, resp.GetLevel()); err != nil {
			return err
		}
		unwritten, held := unwrittenEditions(resp.GetUnwritten()), unwrittenEditions(resp.GetHeld())
		if call.JSON {
			if err := printPullJSON(os.Stdout, resp, unwritten, held); err != nil {
				return err
			}
			if te := resp.GetTerminologyError(); te != "" {
				return fmt.Errorf("the content was pulled; the workspace terminology was not: %s", te)
			}
			if err := connector.LevelError(resp.GetLevel(), resp.GetLevelReason(), call.FailOnUnwritten); err != nil {
				return err
			}
			return connector.UnwrittenError(unwritten, call.FailOnUnwritten)
		}
		// A pull that fell back says so first: a build log reads it as the
		// reason its languages show what they show.
		connector.WriteLevel(os.Stdout, resp.GetLevel(), resp.GetLevelReason())
		if lvl := resp.GetLevel(); lvl == connector.LevelLastKnown || lvl == connector.LevelSource {
			if n := resp.GetFilesWritten(); n > 0 {
				fmt.Printf("wrote %d files\n", n)
			}
		} else {
			fmt.Printf("pulled %d blocks across %d locales; wrote %d files\n",
				resp.GetBlocksPulled(), resp.GetLocalesCount(), resp.GetFilesWritten())
		}
		if n := resp.GetDecisionsStaged(); n > 0 {
			fmt.Printf("recorded %d block-state update(s) from the server ledger\n", n)
		}
		connector.WriteFilled(os.Stdout, filledEditions(resp.GetFilled()), call.All)
		printPullExtras(resp)
		// A translation the project could not take into its file does not
		// fail the pull: every other one was written, and each of these is
		// listed. --fail-on-unwritten asks for the failure.
		connector.WriteUnwritten(os.Stdout, unwritten)
		// A translation the pull gate held back does not fail the pull, with
		// or without --fail-on-unwritten: its language lags for that string.
		connector.WriteHeld(os.Stdout, held, call.All)
		connector.WriteContext(os.Stdout, contextExchange(resp.GetContext()))
		if te := resp.GetTerminologyError(); te != "" {
			return fmt.Errorf("the content above was pulled; the workspace terminology was not: %s", te)
		}
		if err := connector.LevelError(resp.GetLevel(), resp.GetLevelReason(), call.FailOnUnwritten); err != nil {
			return err
		}
		return connector.UnwrittenError(unwritten, call.FailOnUnwritten)
	}
	return fmt.Errorf("unknown source-connector op %q", call.Op)
}

// streamHonoured reports a --stream the daemon did not act on. A plugin older
// than the request's stream field ignores it, acts on its checkout's stream,
// and answers with no stream at all.
func streamHonoured(op, asked, answered string) error {
	if asked == "" || answered != "" {
		return nil
	}
	return fmt.Errorf("kapi %s ran on the stream of the project's checkout, not on --stream %s: the plugin serving it predates --stream. Update the plugin with kapi plugin update", op, asked)
}

// FeaturePushPreview is the HealthResponse feature of a daemon that acts on
// PushRequest.preview and its overlay origin. A daemon that names only the
// older "push.preview" sends a pull request number the server now refuses.
const FeaturePushPreview = "push.preview.origin"

// previewTaken refuses a preview push before anything is sent when the daemon
// does not say it acts on PushRequest.preview and its origin. A daemon older
// than either would push normally, or send a preview the server refuses.
func previewTaken(ctx context.Context, dc pb.DaemonControlServiceClient) error {
	callCtx, cancel := context.WithTimeout(ctx, connectorRPCTimeout)
	defer cancel()
	h, err := dc.Health(callCtx, &pb.HealthRequest{})
	if err != nil {
		return fmt.Errorf("daemon Health: %w", err)
	}
	if slices.Contains(h.GetFeatures(), FeaturePushPreview) {
		return nil
	}
	return errors.New("kapi push --preview did not run: the plugin serving it predates overlay origins. Update the plugin with kapi plugin update")
}

// ErrPreviewCarriesNoSettings refuses --replace-settings on a preview push,
// which sends the content alone.
var ErrPreviewCarriesNoSettings = errors.New("--replace-settings sends the project settings in kapi.yaml, and a --preview push sends only the content")

// FeaturePushReplaceSettings is the HealthResponse feature of a daemon that
// acts on PushRequest.replace_settings.
const FeaturePushReplaceSettings = "push.replace_settings"

// replaceSettingsTaken refuses a push that replaces the server's settings
// before anything is sent when the daemon does not say it acts on
// PushRequest.replace_settings. A daemon older than the field would send the
// content and leave the settings.
func replaceSettingsTaken(ctx context.Context, dc pb.DaemonControlServiceClient) error {
	callCtx, cancel := context.WithTimeout(ctx, connectorRPCTimeout)
	defer cancel()
	h, err := dc.Health(callCtx, &pb.HealthRequest{})
	if err != nil {
		return fmt.Errorf("daemon Health: %w", err)
	}
	if slices.Contains(h.GetFeatures(), FeaturePushReplaceSettings) {
		return nil
	}
	return errors.New("kapi push --replace-settings did not run: the plugin serving it predates --replace-settings. Update the plugin with kapi plugin update")
}

// FeaturePullCollections is the HealthResponse feature of a daemon that acts
// on PullRequest.collections.
const FeaturePullCollections = "pull.collections"

// collectionsTaken refuses a pull that names collections before anything is
// read when the daemon does not say it acts on them. A daemon older than the
// field would pull every collection and move the checkout's position.
func collectionsTaken(ctx context.Context, dc pb.DaemonControlServiceClient) error {
	callCtx, cancel := context.WithTimeout(ctx, connectorRPCTimeout)
	defer cancel()
	h, err := dc.Health(callCtx, &pb.HealthRequest{})
	if err != nil {
		return fmt.Errorf("daemon Health: %w", err)
	}
	if slices.Contains(h.GetFeatures(), FeaturePullCollections) {
		return nil
	}
	return errors.New("kapi pull --collection did not run: the plugin serving it predates --collection. Update the plugin with kapi plugin update")
}

// previewStream names the overlay a preview push writes, from --stream, --pr
// or the CI job, and its origin. The push's stream is the overlay, so the
// daemon resolves it rather than the checkout's branch.
func previewStream(ctx context.Context, call *SourceConnectorCall) error {
	t, err := overlay.Resolve(ctx, call.ProjectRoot, call.Stream, call.PullRequest)
	if err != nil {
		return err
	}
	call.Stream, call.Origin = t.Stream, t.Origin
	call.Head = overlay.ContentHead(ctx, call.ProjectRoot)
	return nil
}

// atHonoured reports an --at the daemon did not act on. A plugin older than the
// request's at field ignores it and pulls the live translations, which are
// not the tag's.
func atHonoured(at, level string) error {
	if at == "" || level == connector.LevelPinned || level == connector.LevelLastKnown || level == connector.LevelSource {
		return nil
	}
	return fmt.Errorf("kapi pull wrote the live translations, not those of --at %s: the plugin serving it predates --at. Update the plugin with kapi plugin update", at)
}

// resolveBundle checks --bundle against the flag it does not combine with,
// and resolves latest to the project's delivery root KAPI_BUNDLE_BASE names.
func resolveBundle(call *SourceConnectorCall) error {
	if call.Bundle == "" {
		return nil
	}
	if call.At != "" {
		return errors.New("kapi pull did not run: --bundle and --at name two different sets of translations; give one")
	}
	if call.Bundle == "latest" {
		base := os.Getenv(BundleBaseEnvVar)
		if base == "" {
			return fmt.Errorf("kapi pull did not run: --bundle latest reads the stream's latest publication under the project's delivery root %s names, and it is not set. Set it, or give --bundle the root URL", BundleBaseEnvVar)
		}
		call.Bundle = base
	}
	return nil
}

// bundleHonoured reports a --bundle the daemon did not act on. A plugin older
// than the request's bundle field ignores it and pulls from the server.
func bundleHonoured(bundle, level string) error {
	if bundle == "" || level == connector.LevelBundle || level == connector.LevelLastKnown || level == connector.LevelSource {
		return nil
	}
	return fmt.Errorf("kapi pull wrote the server's translations, not those of --bundle %s: the plugin serving it predates --bundle. Update the plugin with kapi plugin update", bundle)
}

// unwrittenEditions reads a pull response's list of translations: the ones it
// could not write, or the ones its gate held back.
func unwrittenEditions(list []*pb.UnwrittenEdition) []connector.UnwrittenEdition {
	var out []connector.UnwrittenEdition
	for _, u := range list {
		out = append(out, connector.UnwrittenEdition{File: u.GetFile(), Block: u.GetBlock(), Language: u.GetLanguage(), Reason: u.GetReason(), Rule: u.GetRule()})
	}
	return out
}

// filledEditions reads the translations a pull filled in.
func filledEditions(list []*pb.FilledEdition) []connector.FilledEdition {
	var out []connector.FilledEdition
	for _, f := range list {
		out = append(out, connector.FilledEdition{File: f.GetFile(), Block: f.GetBlock(), Language: f.GetLanguage()})
	}
	return out
}

// pullJSON is what `kapi pull --json` prints on the daemon route: the same
// field names as the plugin's own pull command.
type pullJSON struct {
	BlocksPulled           int                          `json:"blocks_pulled"`
	LocalesCount           int                          `json:"locales_count"`
	FilesWritten           int                          `json:"files_written"`
	DecisionsStaged        int                          `json:"decisions_staged,omitempty"`
	ConceptsPulled         int                          `json:"concepts_pulled,omitempty"`
	ConceptRelationsPulled int                          `json:"concept_relations_pulled,omitempty"`
	CollectionsObserved    int                          `json:"collections_observed,omitempty"`
	GovernanceDiverged     []string                     `json:"governance_diverged,omitempty"`
	Stream                 string                       `json:"stream,omitempty"`
	Level                  string                       `json:"level,omitempty"`
	LevelReason            string                       `json:"level_reason,omitempty"`
	Unwritten              []connector.UnwrittenEdition `json:"unwritten"`
	Held                   []connector.UnwrittenEdition `json:"held"`
	Filled                 []connector.FilledEdition    `json:"filled,omitempty"`
	Context                *connector.ContextExchange   `json:"context,omitempty"`
	Skipped                []connector.SkippedItem      `json:"skipped,omitempty"`
}

// printPullJSON writes a pull's result to w as one JSON object. Both lists
// are always present, empty when there is nothing in them, so a build script
// can read them without testing for the key.
func printPullJSON(w io.Writer, resp *pb.PullResponse, unwritten, held []connector.UnwrittenEdition) error {
	out := pullJSON{
		BlocksPulled:           int(resp.GetBlocksPulled()),
		LocalesCount:           int(resp.GetLocalesCount()),
		FilesWritten:           int(resp.GetFilesWritten()),
		DecisionsStaged:        int(resp.GetDecisionsStaged()),
		ConceptsPulled:         int(resp.GetConceptsPulled()),
		ConceptRelationsPulled: int(resp.GetConceptRelationsPulled()),
		CollectionsObserved:    int(resp.GetCollectionsObserved()),
		GovernanceDiverged:     resp.GetGovernanceDiverged(),
		Stream:                 resp.GetStream(),
		Level:                  resp.GetLevel(),
		LevelReason:            resp.GetLevelReason(),
		Unwritten:              nonNil(unwritten),
		Held:                   nonNil(held),
		Filled:                 filledEditions(resp.GetFilled()),
		Context:                contextExchange(resp.GetContext()),
		Skipped:                skippedItems(resp.GetSkipped()),
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// skippedItems reads the items a pull skipped because their source file is
// not in the checkout.
func skippedItems(list []*pb.SkippedItem) []connector.SkippedItem {
	var out []connector.SkippedItem
	for _, s := range list {
		out = append(out, connector.SkippedItem{Item: s.GetItem(), Language: s.GetLanguage(), Collection: s.GetCollection(), Reason: s.GetReason()})
	}
	return out
}

// contextExchange reads a pull response's context report, nil when the
// response carries none.
func contextExchange(c *pb.ContextExchange) *connector.ContextExchange {
	if c == nil {
		return nil
	}
	out := &connector.ContextExchange{
		Read: int(c.GetRead()), Sent: int(c.GetSent()), Skipped: c.GetSkipped(), NotRead: c.GetNotRead(),
		SendError: c.GetSendError(), RulesFilesError: c.GetRulesFilesError(), LeftToReview: c.GetLeftToReview(),
		OutsideRegion: c.GetOutsideRegion(), InEffect: c.GetInEffect(), Conflicts: conflictsIn(c.GetConflicts()),
	}
	for _, w := range c.GetWaiting() {
		out.Waiting = append(out.Waiting, connector.WaitingChange{Kind: w.GetKind(), Name: w.GetName(), Change: w.GetChange()})
	}
	for _, f := range c.GetRulesFiles() {
		out.RulesFiles = append(out.RulesFiles, connector.RulesFileChange{Path: f.GetPath(), Action: f.GetAction()})
	}
	return out
}

// nonNil is list, or an empty list when it is nil, so it encodes as [].
func nonNil(list []connector.UnwrittenEdition) []connector.UnwrittenEdition {
	if list == nil {
		return []connector.UnwrittenEdition{}
	}
	return list
}

// refusedPushReport is the report of a push the server took and did not
// apply, which the daemon sends with the failure. Nil for another failure.
func refusedPushReport(err error) *pb.PushResponse {
	st, ok := status.FromError(err)
	if !ok {
		return nil
	}
	for _, d := range st.Details() {
		if resp, ok := d.(*pb.PushResponse); ok {
			return resp
		}
	}
	return nil
}

// printPushJSON writes a push's result to w as one JSON object. What the
// project's automations printed is in the text report alone, so a push one of
// them failed writes that report to errw. A daemon older than the JSON report
// answers with its counts, which make a shorter object under the same names.
func printPushJSON(w, errw io.Writer, resp *pb.PushResponse) error {
	if resp.GetAutomationError() != "" {
		fmt.Fprint(errw, resp.GetReport())
	}
	raw := []byte(resp.GetReportJson())
	if len(raw) == 0 {
		var err error
		if raw, err = json.Marshal(map[string]any{
			"blocks_pushed":   resp.GetBlocksPushed(),
			"blocks_uploaded": resp.GetBlocksUploaded(),
			"word_count":      resp.GetWordCount(),
			"files_scanned":   resp.GetFilesScanned(),
			"ingest":          resp.GetIngest(),
			"push_id":         resp.GetPushId(),
			"stream":          resp.GetStream(),
		}); err != nil {
			return fmt.Errorf("render the push report: %w", err)
		}
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return fmt.Errorf("read the push report: %w", err)
	}
	out.WriteByte('\n')
	_, err := out.WriteTo(w)
	return err
}

// printPushExtras reports the parts of a push that are not blocks: the media
// that failed, what the server did with the upload, and what the terminology
// fold amounted to.
//
// The daemon computes all of them, and a response field nobody prints is
// indistinguishable, from where the user stands, from work that never
// happened: a submitted change-set of governed terminology edits sitting
// awaiting review, under a push that reported only a block count.
func printPushExtras(resp *pb.PushResponse) {
	if n := resp.GetAssetsFailed(); n > 0 {
		fmt.Fprintf(os.Stderr, "warning: %d media asset(s) failed to upload and will be retried by the next push\n", n)
		for _, e := range resp.GetAssetErrors() {
			fmt.Fprintf(os.Stderr, "  %s\n", e)
		}
	}
	if in := resp.GetIngest(); in == connector.IngestQueued || in == connector.IngestUnknown {
		fmt.Println("the server has not said yet that it applied this push. `kapi status` shows what became of it")
	}
	if a, r := resp.GetConceptsApplied(), resp.GetConceptRelationsApplied(); a > 0 || r > 0 {
		fmt.Printf("applied %d concept edit(s) and %d relation edit(s) directly\n", a, r)
	}
	if n := resp.GetConceptsProposed(); n > 0 {
		fmt.Printf("proposed %d governed terminology edit(s) in change-set %s. They take effect when reviewed\n",
			n, resp.GetChangesetId())
		if u := resp.GetChangesetUrl(); u != "" {
			fmt.Printf("review it at %s\n", u)
		}
	}
}

// printPullExtras reports what a pull carried besides blocks: the terminology
// snapshot, the collections the server governs differently, and any decision it
// could not record.
func printPullExtras(resp *pb.PullResponse) {
	if n := resp.GetDecisionsSkipped(); n > 0 {
		fmt.Fprintf(os.Stderr,
			"warning: %d server decision(s) could not be read and were not recorded; the server does not offer them again\n", n)
	}
	if c, r := resp.GetConceptsPulled(), resp.GetConceptRelationsPulled(); c > 0 || r > 0 {
		fmt.Printf("snapshotted %d concept(s) and %d relation(s) from the workspace terminology\n", c, r)
	}
	// The terminology return leg. Empty when the merge produced the bytes
	// already in git, which is the ordinary pull, a projection that changed
	// nothing must read as silence, not as a line saying zero.
	if p := resp.GetTermsProjection(); p != "" {
		fmt.Println(p)
	}
	if d := resp.GetGovernanceDiverged(); len(d) > 0 {
		fmt.Printf("the server governs these collections differently from this project's kapi.yaml: %s\n", strings.Join(d, ", "))
		fmt.Println("kapi.yaml still decides locally. Reconcile them there rather than by pulling")
	}
}
