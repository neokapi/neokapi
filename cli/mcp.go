//go:build !js

package cli

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neokapi/neokapi/core/version"
	"github.com/neokapi/neokapi/host"
	"github.com/spf13/cobra"
)

// NewMCPCmd creates the shared `mcp` subcommand. It starts an MCP stdio
// server, populates it with tools from every registered MCPToolFactory,
// and serves until the connection closes.
//
// The implementation name is supplied by the caller so binaries can
// brand the server (e.g. "kapi" vs "bowrain"); both share the same
// underlying tool registry.
func NewMCPCmd(a *App, implName string) *cobra.Command {
	if implName == "" {
		implName = "kapi"
	}
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Start an MCP server (stdio) for assistants writing in this project",
		Long: `Start an MCP server over stdio.

--tools picks the tool sets it serves, as a comma-separated list:

  writing       (default) context_read and the context:// resources,
                context_search, context_note (record what the assistant
                found or a person changed), context_session_summary,
                check_file, and read_blocks, apply_edits and describe_format,
                which read a document's blocks, write change sets back with
                its structure kept, and list what a format supports
  content       check_text, voice_check, voice_rewrite, term-check,
                detect_format, redact
  translation   translate, up, up_plan, stats
  review        review_queue, review_block, and apply_edits, which records
                a pre-review
  all           every set

Two flags add tools that are in no set, for debugging:

  --all-tools   every CLI-visible registry tool (pipeline steps, format
                internals, one-off transforms)
  --all-flows   the flow-running verbs
  --all         every set and both of these`,
		Example: "  kapi mcp\n" +
			"  kapi mcp --tools writing,translation\n" +
			"  kapi mcp --tools all",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			all, _ := cmd.Flags().GetBool("all")
			allTools, _ := cmd.Flags().GetBool("all-tools")
			allFlows, _ := cmd.Flags().GetBool("all-flows")
			names, _ := cmd.Flags().GetStringSlice("tools")
			sets, err := host.ParseMCPToolSets(names)
			if err != nil {
				return err
			}
			if all {
				sets = host.AllMCPToolSets()
			}
			// Resolve project vs ad-hoc mode once for the server's lifetime so
			// the tool factories can scope the exposed surface accordingly.
			if err := a.ResolveMCPProject(cmd); err != nil {
				return err
			}
			a.MCPSurface = host.MCPSurface{
				Sets:     sets,
				AllTools: all || allTools,
				AllFlows: all || allFlows,
			}
			// The instructions reach every client at initialize, ahead of the
			// tool list and whether or not the host loads a skill. They are
			// the same for every binary that serves this surface, because
			// what they describe is the surface rather than the binary.
			server := mcp.NewServer(
				&mcp.Implementation{Name: implName, Version: version.Version},
				&mcp.ServerOptions{Instructions: host.MCPInstructionsFor(sets)},
			)
			ApplyMCPToolFactories(server, a)
			// One row in the workspace saying an agent is at work here, moved
			// forward on every request the server answers, so the desktop and
			// anything else watching the workspace can show it. Noted before
			// the first request as well: a server that starts and reads
			// nothing is still a session somebody may want to review.
			server.AddReceivingMiddleware(a.MCPSessionMiddleware())
			// How often each tool was called, for the usage data that kapi
			// sends after a yes (cli/telemetry_cmd.go).
			server.AddReceivingMiddleware(a.MCPCallsMiddleware())
			// Every call reaches only the start directory and the roots the
			// client declares (host/mcp_roots.go).
			server.AddReceivingMiddleware(a.MCPRootsMiddleware())
			a.NoteMCPSession(host.CmdContext(cmd), a.MCPRecipePath(), "")
			// host.CmdContext, not cmd.Context: a caller that builds this
			// command and invokes RunE directly (the kapi-bowrain plugin's
			// mcp-server does) never went through cobra's Execute, so its
			// context is nil and server.Run segfaults on the first line.
			return server.Run(host.CmdContext(cmd), &mcp.StdioTransport{})
		},
	}
	AddProjectFlag(cmd)
	cmd.Flags().Bool("all-tools", false, "expose every CLI-visible registry tool, not the curated set")
	cmd.Flags().Bool("all-flows", false, "expose the flow-running verbs")
	cmd.Flags().Bool("all", false, "every tool set, plus --all-tools and --all-flows")
	cmd.Flags().StringSlice("tools", nil, "tool sets to serve: writing (default), content, translation, review, all")
	return cmd
}
