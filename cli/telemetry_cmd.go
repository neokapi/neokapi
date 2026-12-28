package cli

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/version"
	"github.com/neokapi/neokapi/host/config"
	"github.com/neokapi/neokapi/host/telemetry"
)

// telemetryDocsURL is the page that lists every event and property, what is
// never sent, and how to say yes or no.
const telemetryDocsURL = "https://neokapi.github.io/reference/telemetry"

// NewTelemetryCmd builds the `kapi telemetry` command group: status shows
// whether usage data is sent, and why; on and off store the answer in the
// global configuration file. telemetryDocsURL documents the events.
func NewTelemetryCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "telemetry",
		Short:   "Show or change whether kapi sends usage data (status, on, off)",
		GroupID: "advanced",
		Long: `kapi sends usage data only after you say yes. You get the question in a terminal
or in Kapi Desktop, and one answer counts for both. 'kapi telemetry on' and
'kapi telemetry off' change it at any time.

After a yes, kapi sends the name of the built-in command that ran and the names
of the options you set, the built-in formats it read and wrote, the tools that
an assistant called in 'kapi mcp', a coarse duration, the exit class, the kapi
version, the operating system and the architecture, with a random identifier.
Kapi Desktop sends the pages you open, the actions you use, such as "approve",
the built-in flows you run, and where you click on three of its screens as well.
Neither sends arguments, option values, file paths, file contents, or the names
of your projects or of your own flows, formats and checks. The data goes to an
address of ours, and from there to PostHog in the EU.

Nothing is sent with KAPI_TELEMETRY=0 or DO_NOT_TRACK=1, in a CI environment,
from a build made with -tags notelemetry, or from a build without a telemetry
key, such as one that you compile yourself.

See ` + telemetryDocsURL + ` for every event and property.`,
		Example: "  kapi telemetry status\n  kapi telemetry off",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newTelemetryStatusCmd(a), newTelemetryOnCmd(a), newTelemetryOffCmd(a))
	return NoProject(cmd)
}

func newTelemetryStatusCmd(a *App) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show whether kapi sends usage data, why, and what an event contains",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := telemetryConfig(a)
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Telemetry: %s\n", telemetryState(cfg))
			fmt.Fprintf(out, "Your answer: %s\n", telemetryAnswer(cfg))
			id := cfg.GetString(telemetry.KeyMachineID)
			if id == "" {
				id = "none"
			}
			fmt.Fprintf(out, "Random identifier: %s\n", id)
			fmt.Fprintf(out, "Events go to: %s\n\nEvents:\n", telemetryReceiver())
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			for _, e := range telemetry.Events {
				fields := make([]string, 0, len(e.Fields))
				for _, f := range e.Fields {
					fields = append(fields, f.Name)
				}
				fmt.Fprintf(tw, "  %s\t%s\t%s\n", e.Name, e.When, strings.Join(fields, ", "))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			fmt.Fprintf(out, "Every event also has: %s, the time and the random identifier.\n", strings.Join(telemetry.CommonFields, ", "))
			fmt.Fprint(out, `
Never sent: arguments, option values, file paths, file contents, and the names
of your projects and of your own flows, formats and checks.
Change your answer: kapi telemetry on, kapi telemetry off
Details: `+telemetryDocsURL+"\n")
			return nil
		},
	}
}

// telemetryReceiver is the address that events go to, with what follows it when
// it is ours.
func telemetryReceiver() string {
	if address := telemetry.Endpoint(); address != telemetry.DefaultEndpoint {
		return address
	}
	return telemetry.DefaultEndpoint + ", an address of ours, and from there to PostHog in the EU"
}

// telemetryState is "on" or "off" with the reason, in one line.
func telemetryState(cfg *config.AppConfig) string {
	st := telemetry.Resolve(cfg)
	if st.Enabled {
		return "on (" + st.Reason + ")"
	}
	return "off (" + st.Reason + ")"
}

func telemetryAnswer(cfg *config.AppConfig) string {
	switch telemetry.ConsentOf(cfg) {
	case telemetry.Yes:
		return "yes"
	case telemetry.No:
		return "no"
	default:
		return "not asked"
	}
}

func newTelemetryOnCmd(a *App) *cobra.Command {
	return &cobra.Command{
		Use:   "on",
		Short: "Let kapi and Kapi Desktop send usage data",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := telemetryConfig(a)
			if err := telemetry.SetConsent(cfg, true); err != nil {
				return fmt.Errorf("turn telemetry on: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Your answer is stored: yes.\nTelemetry: %s\n", telemetryState(cfg))
			return nil
		},
	}
}

func newTelemetryOffCmd(a *App) *cobra.Command {
	return &cobra.Command{
		Use:   "off",
		Short: "Stop kapi and Kapi Desktop from sending usage data, and delete what is not sent yet",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := telemetryConfig(a)
			if err := telemetry.SetConsent(cfg, false); err != nil {
				return fmt.Errorf("turn telemetry off: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Your answer is stored: no. The random identifier and the events that were not sent are deleted.\nTelemetry: %s\n", telemetryState(cfg))
			return nil
		},
	}
}

// StartTelemetryFlush sends the events earlier commands recorded, in the
// background, when telemetry is enabled. When a person turned telemetry off it
// deletes them (telemetry.StartFlush).
// The command never waits for it: what is unsent at exit stays recorded for
// the next command.
//
// `kapi telemetry off` starts no send: it deletes the events itself, and a
// send beside it could deliver them first. The returned channel is closed when
// the send has finished.
func StartTelemetryFlush(a *App, cmd *cobra.Command) <-chan struct{} {
	if turnsTelemetryOff(cmd) {
		done := make(chan struct{})
		close(done)
		return done
	}
	return telemetry.StartFlush(telemetryConfig(a))
}

// turnsTelemetryOff reports whether cmd is `kapi telemetry off`.
func turnsTelemetryOff(cmd *cobra.Command) bool {
	return cmd != nil && cmd.Name() == "off" && cmd.HasParent() && cmd.Parent().Name() == "telemetry"
}

// telemetryConfig returns the loaded app config, falling back to a fresh
// load when the App hasn't initialized one (e.g. the command failed before
// PersistentPreRunE ran).
func telemetryConfig(a *App) *config.AppConfig {
	if a != nil && a.Config != nil {
		return a.Config
	}
	cfg := config.NewAppConfig()
	_ = cfg.Load()
	return cfg
}

// NewTelemetryReporter returns the CommandReporter that kapi/cmd/kapi wires
// into Run. After each command it records cli_command_run, and mcp_tool_used
// for the tools of a kapi mcp session, in the folder that a later command sends
// (StartTelemetryFlush). Without an answer yet, it shows the question to a person at
// a terminal instead (askTelemetry).
//
// It collects the formats that the command reads and writes from the app's registry, so
// it must be made after InitRegistries.
func NewTelemetryReporter(a *App) func(CommandReport) {
	var formats telemetry.FormatUse
	if a != nil && a.FormatReg != nil {
		a.FormatReg.SetOnUse(func(id registry.FormatID, write bool) { formats.Used(string(id), write) })
	}
	return func(r CommandReport) {
		label := telemetryCommandLabel(r.Root, r.Executed, r.Err)
		if label == "" {
			return // help, completion, or the telemetry group itself
		}
		cfg := telemetryConfig(a)
		client := telemetry.New(cfg, telemetry.Options{
			Surface: telemetry.SurfaceCLI,
			Version: version.Version,
		})
		if client == nil {
			if mayAskTelemetry(a, r, terminalIsFree(), os.Getenv) && telemetry.ShouldAsk(cfg) {
				// Ctrl-C ends the wait. The command has ended already, so its
				// exit code stays.
				interrupt := make(chan os.Signal, 1)
				signal.Notify(interrupt, os.Interrupt)
				defer signal.Stop(interrupt)
				askTelemetry(cfg, os.Stdin, os.Stderr, telemetryAnswerWait, interrupt)
			}
			return
		}
		defer client.Close()
		read, written := formats.Take()
		client.Capture(telemetry.EventCommandRun, map[string]any{
			"command":         label,
			"options":         telemetryOptions(r.Executed),
			"formats_read":    read,
			"formats_written": written,
			"duration_bucket": telemetry.DurationBucket(r.Duration),
			"exit_class":      telemetryExitClass(r.ExitCode),
		})
		for _, call := range a.MCPToolCalls() {
			tool := call.Tool
			if call.Plugin != "" {
				tool = telemetry.PluginMCPTool(call.Plugin, call.Tool)
			}
			client.Capture(telemetry.EventMCPToolUsed, map[string]any{"tool": tool, "calls": call.Calls})
		}
	}
}

// telemetryOptions lists the names of the options that were set for a built-in
// command. A plugin reads its own options, and kapi reports none of them.
func telemetryOptions(executed *cobra.Command) []string {
	if executed == nil || commandPlugin(executed) != "" {
		return nil
	}
	var names []string
	executed.Flags().Visit(func(f *pflag.Flag) { names = append(names, f.Name) })
	return names
}

// commandPlugin returns the plugin that adds cmd, or "" for a built-in command
// (cli/pluginattach marks each command it attaches).
func commandPlugin(cmd *cobra.Command) string {
	for c := cmd; c != nil; c = c.Parent() {
		if name := c.Annotations["plugin"]; name != "" {
			return name
		}
	}
	return ""
}

// telemetryExitClass buckets a process exit code into ok/usage/error. Gate
// failures, silent exits, and signals all class as "error"; the code
// itself is never reported.
func telemetryExitClass(code int) string {
	switch code {
	case ExitOK:
		return "ok"
	case ExitUsage:
		return "usage"
	default:
		return "error"
	}
}

// telemetryCommandLabel returns what cli_command_run reports as "command": the
// dotted path of a built-in command ("memory.import"), the name of a command of
// our own plugins ("bowrain.push"), "plugin" for any other plugin's command,
// "other" for a command that kapi does not have, and "root" for kapi without a
// command. It is empty for a run that is not reported: help, shell completion
// and the telemetry group itself.
//
// The path comes from the command tree, so a renamed command starts a new
// series. The `memory.*` and `terms.*` series start where the retired `tm.*`
// and `termbase.*` labels end. A dashboard that spans the rename unions both
// spellings.
func telemetryCommandLabel(root, executed *cobra.Command, err error) string {
	if root == nil {
		return ""
	}
	// A --help/-h run of any command prints help and exits (cobra marks the
	// flag Changed).
	if executed != nil {
		if f := executed.Flags().Lookup("help"); f != nil && f.Changed {
			return ""
		}
	}
	if executed == nil || executed == root {
		// A verb that matched no command never reaches a subcommand: cobra
		// reports it as an unknown-command error on the root.
		if err != nil && strings.HasPrefix(err.Error(), "unknown command") {
			return "other"
		}
		if root.Name() == "kapi" || root.Name() == FilesAliasName {
			return "root"
		}
		// Multi-call (busybox) roots: kcat, kgrep and the others are built-in
		// commands under their own name.
		return root.Name()
	}

	// The path without the root's own name.
	path := strings.Fields(executed.CommandPath())[1:]
	switch path[0] {
	case "help", "completion", "telemetry",
		cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		return ""
	}
	if plugin := commandPlugin(executed); plugin != "" {
		// `kapi push` and `kapi bowrain push` are one command.
		name := telemetry.PluginCommand(plugin, strings.Join(path, "."))
		if name == telemetry.OtherPlugin {
			name = telemetry.PluginCommand(plugin, strings.Join(path[1:], "."))
		}
		return name
	}
	return strings.Join(path, ".")
}
