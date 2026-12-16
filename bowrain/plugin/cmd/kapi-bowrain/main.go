// Command kapi-bowrain is the bowrain plugin binary for kapi
// (manifest-driven plugin model, #438).
//
// kapi discovers this binary via $XDG_DATA_HOME/kapi/plugins/bowrain/ or
// the equivalent system path, reads the sibling manifest.json, and execs
// this binary in one of three modes:
//
//	kapi-bowrain command <name> [args]   # Mode A — one-shot per command
//	kapi-bowrain mcp-server               # Mode B — long-lived MCP-over-stdio
//	kapi-bowrain version                  # utility — print plugin version
//
// kapi execs Mode A itself, per command. `kapi mcp` spawns Mode B once per
// session and forwards calls to the tools this plugin declares under
// `mcp_tools` in its manifest, so an agent connected to kapi reaches them
// through the one surface. An MCP client may still address this binary
// directly, which is how the tools it serves but leaves undeclared are
// reached.
//
// All bowrain commands (push, pull, status, auth, ...) live as
// subcommands under the `command` cobra subtree.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/neokapi/neokapi/cli"
	cliconfig "github.com/neokapi/neokapi/host/config"
	venueconfig "github.com/neokapi/neokapi/host/venue/config"
	"github.com/spf13/cobra"

	// The bowrain plugin's commands package init() registers the
	// CommandFactories that build the bowrain command tree on top of the
	// shared cli.App. Blank-importing the anchor pulls in schema +
	// commands + MCP tool registrations in one go.
	_ "github.com/neokapi/neokapi/bowrain/plugin"
)

// pluginVersion is set at link time via:
//
//	-ldflags "-X main.pluginVersion=1.4.0"
var pluginVersion = "0.0.0-dev"

var app = &cli.App{}

var rootCmd = &cobra.Command{
	Use:           "kapi-bowrain",
	Short:         "Bowrain plugin for kapi",
	SilenceUsage:  true,
	SilenceErrors: true,
	Long: `kapi-bowrain is the bowrain plugin binary that kapi dispatches to
under the manifest-driven plugin model. End users typically do not run
this binary directly; instead they install it via:

  kapi plugin install bowrain
  brew install neokapi/tap/bowrain-cli

and then run bowrain commands through kapi (e.g., kapi push, kapi pull).`,
}

func main() {
	if err := rootCmd.Execute(); err != nil {
		// SilenceErrors keeps cobra from printing (so kapi can format dispatch
		// errors on its side), but when this binary runs as a Mode-A subprocess
		// its stderr is inherited by the user — so we must surface the error
		// ourselves. Without this, a bad flag or failed command exits 1 silently.
		// (ExitError from a nested exec already printed its own output, so don't
		// double-report it.)
		if _, ok := errors.AsType[*exec.ExitError](err); !ok {
			fmt.Fprintln(os.Stderr, "Error:", err)
		}
		os.Exit(1)
	}
}

func init() {
	app.InitRegistries()

	rootCmd.AddCommand(buildCommandSubtree())
	rootCmd.AddCommand(buildMCPServerCmd())
	rootCmd.AddCommand(buildDaemonCmd())
	rootCmd.AddCommand(buildVersionCmd())
}

// buildCommandSubtree returns the `command` cobra subcommand. Every
// bowrain CLI command (push, pull, status, auth, …) is attached as a
// child. kapi spawns this binary as
//
//	kapi-bowrain command push --force my/path
//
// and cobra routes that down to the push handler.
func buildCommandSubtree() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "command",
		Short:         "Run a bowrain command",
		Hidden:        true, // not relevant for human users
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			app.Config = newBowrainAppConfig()
			app.RegistryResolver = func() []cliconfig.RegistryEntry { return nil }
			if err := app.Init(); err != nil {
				return err
			}
			cli.ApplyAppInitializers(app)
			return cli.CheckCommandState(cmd)
		},
		PersistentPostRun: func(cmd *cobra.Command, args []string) {
			app.Shutdown()
		},
	}

	cli.AddPersistentFlags(app, cmd)
	cli.AddCommandGroups(app, cmd)

	// Built-in framework commands the bowrain CLI used to expose
	// alongside its own commands. We expose the full set so a power user
	// running `kapi-bowrain command run translate` has the same surface
	// as the legacy `bowrain` binary.
	runCmd := cli.NewRunCmd(app)
	runCmd.GroupID = "advanced"
	cmd.AddCommand(runCmd)
	cmd.AddCommand(cli.NewExtractCmd(app, cli.ExtractCmdOptions{}))
	cmd.AddCommand(cli.NewMergeCmd(app, cli.MergeCmdOptions{}))
	cmd.AddCommand(cli.NewFlowsCmd(app))
	cmd.AddCommand(cli.NewToolsCmd(app))
	cmd.AddCommand(cli.NewFormatsCmd(app))
	cmd.AddCommand(cli.NewRegistryCmd(app))
	cmd.AddCommand(cli.NewPresetsCmd(app))
	cmd.AddCommand(cli.NewTermsCmd(app))
	cmd.AddCommand(cli.NewMemoryCmd(app))
	cmd.AddCommand(cli.NewCredentialsCmd(app))
	cmd.AddCommand(cli.NewCompletionCmd(app))

	for _, tc := range cli.NewToolCommands(app) {
		cmd.AddCommand(tc)
	}

	// Bowrain plugin subcommands (push, pull, status, ls, add, rm, sync,
	// auth, config, diff, stream, ui, init).
	cli.ApplyCommandFactories(cmd, app)
	return cmd
}

// buildMCPServerCmd returns the mcp-server subcommand: this binary's own
// MCP-over-stdio surface (Mode B), carrying the bowrain tools alongside the
// shared cli/host registrations.
//
// `kapi mcp` spawns this per session and proxies the tools the manifest
// declares. It carries the shared registrations too, so the manifest rather
// than this server's tool list decides what joins kapi's surface: proxying
// everything here would publish a second copy of every core tool.
func buildMCPServerCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp-server",
		Short: "Run as an MCP-over-stdio server",
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			app.Config = newBowrainAppConfig()
			app.RegistryResolver = func() []cliconfig.RegistryEntry { return nil }
			if err := app.Init(); err != nil {
				return err
			}
			cli.ApplyAppInitializers(app)
			return nil
		},
		PersistentPostRun: func(cmd *cobra.Command, args []string) {
			app.Shutdown()
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			mcpCmd := cli.NewMCPCmd(app, "kapi-bowrain")
			// The built command never goes through cobra's Execute, so it
			// carries no context of its own. Hand it this one, or the server
			// runs detached from the signal handling that should stop it.
			mcpCmd.SetContext(cmd.Context())
			return mcpCmd.RunE(mcpCmd, args)
		},
	}
}

// buildVersionCmd returns the version subcommand. kapi plugin verify
// uses this to confirm the binary matches the manifest.
func buildVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print plugin version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Println(pluginVersion)
		},
	}
}

func newBowrainAppConfig() *cliconfig.AppConfig {
	return cliconfig.NewOverlayAppConfig(venueconfig.ConfigApp, func(cfg *cliconfig.AppConfig) {
		cfg.Viper().SetDefault("server.url", "http://localhost:8080")
		_ = cfg.Viper().BindEnv("server.url", venueconfig.ServerURLEnvVar)
	})
}
