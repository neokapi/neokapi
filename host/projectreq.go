package host

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/host/pluginhost"
	pluginreg "github.com/neokapi/neokapi/host/pluginhost/registry"
)

// LoadProjectInteractive loads a .kapi recipe and, when the host binary
// is missing one or more declared `requires:` extensions, offers an
// interactive auto-install prompt before failing.
//
// Resolution flow:
//
//  1. project.LoadWithOptions(SkipRequiresCheck: true), parse + run
//     full schema validation but skip the "extension group registered"
//     check.
//  2. For every entry in proj.MissingRequires(): if --yes is set or
//     stdin is a TTY, prompt to install. On Confirm, call
//     pluginhost.InstallFromRegistry, then re-discover plugins on the
//     App's PluginHost and register their schema_extensions so
//     project.HasExtensionGroup reports them present.
//  3. proj.ValidateRequires(), fails with the original actionable
//     error string when a missing extension wasn't installed.
//
// Non-TTY callers without --yes get the same actionable error
// kapi has always produced.
type LoadProjectInteractiveOptions struct {
	// AssumeYes short-circuits the interactive Confirm. Wired to the
	// global --yes / -y flag.
	AssumeYes bool

	// In is the source of confirmation answers. Defaults to os.Stdin.
	In io.Reader

	// Out is where the prompt is written. Defaults to os.Stderr (so
	// command output piped to a file is uncluttered).
	Out io.Writer

	// IsTTYFn lets tests override TTY detection. Defaults to checking
	// os.Stdin via mattn/go-isatty.
	IsTTYFn func() bool

	// InstallFn lets tests inject a fake installer. When nil,
	// pluginhost.InstallFromRegistry is used.
	InstallFn func(ctx context.Context, opts pluginhost.InstallOptions) (*pluginhost.InstallResult, error)

	// IndexURL overrides the registry URL kapi fetches plugin metadata
	// from for the prompt. Empty falls back to
	// pluginhost.DefaultIndexURL().
	IndexURL string

	// Channel pins the registry channel kapi looks up the plugin version
	// satisfying the recipe constraint on. Empty defaults to "stable".
	Channel string
}

// LoadProjectInteractive is the wrapper every project-aware command
// uses to load a recipe. It honors auto-install UX, falls back to the
// existing actionable error on non-TTY, and re-validates after install.
func (a *App) LoadProjectInteractive(ctx context.Context, recipePath string, opts LoadProjectInteractiveOptions) (*project.KapiProject, error) {
	proj, err := project.LoadWithOptions(recipePath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, err
	}

	// A recipe that names an exec-class step runs code the recipe chose, so
	// that decision is taken before anything else happens with the project,
	// including installing the plugins it asks for. See host/exectrust.go.
	if err := a.ensureExecTrust(ctx, recipePath, proj, opts); err != nil {
		return nil, err
	}

	missing := proj.MissingRequires()
	if len(missing) == 0 {
		return proj, nil
	}

	in := opts.In
	if in == nil {
		in = os.Stdin
	}
	out := opts.Out
	if out == nil {
		out = os.Stderr
	}
	isTTY := opts.IsTTYFn
	if isTTY == nil {
		isTTY = defaultIsStdinTTY
	}
	installFn := opts.InstallFn
	if installFn == nil {
		installFn = pluginhost.InstallFromRegistry
	}

	indexURL := opts.IndexURL
	if indexURL == "" {
		indexURL = pluginhost.DefaultIndexURL()
	}
	channel := opts.Channel
	if channel == "" {
		channel = "stable"
	}

	for _, req := range missing {
		// In non-interactive mode without --yes, surface the original
		// error. Mirrors the message produced by Validate so existing
		// tooling and docs continue to point users to the same fix.
		if !opts.AssumeYes && !isTTY() {
			return nil, fmt.Errorf("kapi.yaml requires plugin %q (%s) but no matching extension is registered (install with `kapi plugin install %s`)",
				req.Plugin, req.Constraint, termtext.ShellArg(req.Plugin))
		}

		// Resolve the install directory before asking, so an install discovery
		// would never see is refused rather than offered.
		target, err := a.PluginInstallTarget()
		if err != nil {
			return nil, fmt.Errorf("auto-install %s: %w", req.Plugin, err)
		}

		// Show metadata pulled from the registry index, then prompt.
		info := lookupPluginInfo(ctx, indexURL, req.Plugin, req.Constraint, channel, KapiVersion())
		printPluginPromptHeader(out, req, info)

		if !opts.AssumeYes {
			ok, err := Confirm(ctx, in, out, fmt.Sprintf("Install %s now? [Y/n] ", req.Plugin))
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, fmt.Errorf("kapi.yaml requires plugin %q (%s) but no matching extension is registered (install with `kapi plugin install %s`)",
					req.Plugin, req.Constraint, termtext.ShellArg(req.Plugin))
			}
		}

		installOpts := pluginhost.InstallOptions{
			IndexURL:    indexURL,
			PluginName:  req.Plugin,
			Constraint:  req.Constraint,
			Channel:     channel,
			KapiVersion: KapiVersion(),
			TargetDir:   target,
			LogF: func(msg string) {
				fmt.Fprintln(out, msg)
			},
		}
		result, err := installFn(ctx, installOpts)
		if err != nil {
			return nil, fmt.Errorf("auto-install %s: %w", req.Plugin, err)
		}
		fmt.Fprintf(out, "Installed %s %s to %s\n", result.PluginName, result.Version, result.InstallDir)

		// Re-discover plugins on the host so subsequent dispatch (and
		// schema validation) sees the freshly-installed plugin.
		a.refreshPluginHost()
	}

	// Re-validate the requires block now that we've (hopefully)
	// registered every missing extension. Surfaces the original
	// actionable error if anything is still missing, e.g. the user
	// declined a follow-up prompt or the install resolved to a plugin
	// whose manifest doesn't register the expected extension group.
	if err := proj.ValidateRequires(); err != nil {
		return nil, err
	}
	return proj, nil
}

// refreshPluginHost re-runs plugin discovery and schema-extension
// registration so the framework sees plugins installed mid-execution.
// Cache is bypassed here, the install path mutates plugin dirs that
// the cache may have stamped.
func (a *App) refreshPluginHost() {
	opts := pluginhost.DiscoverOptions{
		EnvPluginsDir: os.Getenv("KAPI_PLUGINS_DIR"),
		OnWarn: func(s string) {
			if !a.Quiet {
				fmt.Fprintln(os.Stderr, "Warning: "+s)
			}
		},
	}
	plugins, refused := pluginhost.DiscoverAll(opts)
	// Best-effort cache rewrite so the next process startup sees the
	// new plugin without rescanning.
	_ = pluginhost.SaveCache(pluginhost.CacheLocation(), pluginhost.BuildCache(opts, plugins, refused))

	a.PluginHost = pluginhost.NewHost(plugins, func(s string) {
		if !a.Quiet {
			fmt.Fprintln(os.Stderr, "Warning: "+s)
		}
	})
	a.PluginHost.SetRefused(refused)
	pluginhost.RegisterSchemaExtensions(a.PluginHost, func(s string) {
		if !a.Quiet {
			fmt.Fprintln(os.Stderr, "Warning: "+s)
		}
	})
}

// Confirm reads a Y/N answer from r. It accepts an empty answer (the default
// is yes) and Y, y or yes, and rejects N, n or no. It returns ctx's error when
// ctx ends first, so Ctrl+C at the prompt ends the command (ExitSignal).
func Confirm(ctx context.Context, r io.Reader, w io.Writer, prompt string) (bool, error) {
	fmt.Fprint(w, prompt)
	line, err := readAnswer(ctx, r)
	if err != nil {
		return false, err
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	switch answer {
	case "", "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

// ConfirmDefaultNo reads a Y/N answer from r, accepting only an explicit y or
// yes. Empty input, a bare Return, or a closed stdin, is no.
//
// It is the counterpart to Confirm for questions where the safe answer is the
// one a distracted person gives. Confirm's empty-means-yes suits "install the
// plugin this recipe asks for"; it does not suit granting a project the right
// to run commands.
func ConfirmDefaultNo(ctx context.Context, r io.Reader, w io.Writer, prompt string) (bool, error) {
	fmt.Fprint(w, prompt)
	line, err := readAnswer(ctx, r)
	if err != nil {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

// readAnswer reads one line from r, or returns ctx's error when ctx ends
// first. kapi runs under a context that SIGINT cancels (SignalContext), so
// Ctrl+C no longer stops the process: a prompt that only read would keep
// waiting for a line. The read runs in a goroutine because a blocked read on
// a terminal cannot be interrupted; when ctx ends first that goroutine stays
// parked on the read until the process exits, which follows at once.
func readAnswer(ctx context.Context, r io.Reader) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	type answer struct {
		line string
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		line, err := bufio.NewReader(r).ReadString('\n')
		got <- answer{line, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case a := <-got:
		if a.err != nil && !errors.Is(a.err, io.EOF) {
			return "", fmt.Errorf("read confirmation: %w", a.err)
		}
		return a.line, nil
	}
}

// pluginPromptInfo summarizes the metadata kapi shows before the
// auto-install prompt. Fields are best-effort: when the registry is
// unreachable we still prompt, just without the fancy header.
type pluginPromptInfo struct {
	Description string
	Author      string
	License     string
	Homepage    string
	Channel     string
	Version     string
}

func lookupPluginInfo(ctx context.Context, indexURL, name, constraint, channel, kapiVer string) pluginPromptInfo {
	idx, err := pluginreg.FetchOrCached(ctx, indexURL, false)
	if err != nil {
		return pluginPromptInfo{}
	}
	entry, ok := idx.Plugins[name]
	if !ok {
		return pluginPromptInfo{}
	}
	out := pluginPromptInfo{
		Description: entry.Description,
		Author:      entry.Author,
		License:     entry.License,
		Homepage:    entry.Homepage,
	}
	// Best matching version for the prompt, same semantics as install.
	if v, _, err := idx.Resolve(name, constraint, channel, kapiVer); err == nil {
		out.Version = v
		if ve, ok := entry.Versions[v]; ok && ve.Channel != "" {
			out.Channel = ve.Channel
		} else {
			out.Channel = channel
		}
	}
	return out
}

func printPluginPromptHeader(w io.Writer, req project.MissingRequirement, info pluginPromptInfo) {
	fmt.Fprintf(w, "\nkapi.yaml requires plugin %q (%s).\n", req.Plugin, req.Constraint)
	if info.Version != "" {
		fmt.Fprintf(w, "  Version:   %s\n", info.Version)
	}
	if info.Description != "" {
		fmt.Fprintf(w, "  Summary:   %s\n", info.Description)
	}
	if info.Author != "" {
		fmt.Fprintf(w, "  Author:    %s\n", info.Author)
	}
	if info.License != "" {
		fmt.Fprintf(w, "  License:   %s\n", info.License)
	}
	if info.Homepage != "" {
		fmt.Fprintf(w, "  Homepage:  %s\n", info.Homepage)
	}
	if info.Channel != "" {
		fmt.Fprintf(w, "  Channel:   %s\n", info.Channel)
	}
}

// defaultIsStdinTTY is the default IsTTYFn, checks whether os.Stdin
// is attached to a terminal. Tests can swap this via
// LoadProjectInteractiveOptions.IsTTYFn.
func defaultIsStdinTTY() bool {
	return isatty.IsTerminal(os.Stdin.Fd())
}
