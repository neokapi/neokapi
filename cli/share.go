package cli

import (
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/output"
)

// NewShareCmd creates `kapi share`: how far the project's rules reach, and a
// sync through the Bowrain server that keeps them. It is the person's spelling
// of `kapi context sync`, which stays the assistant's and CI's; --via bowrain
// connects the project to a server. The assembly is host.Share.
func NewShareCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "share [server-url]",
		Short:   "Share the rules with your team",
		GroupID: "work",
		Long: `Share this project's rules, terms and decisions with the people who work on
it, and read what they shared.

The rules reach as far as one of two rungs:

  On this machine      your rules, your assistants
  Managed on Bowrain   a team queue, who kept what, the same screens in a browser

With no flags, share syncs through the Bowrain server kapi.yaml connects the
project to: it reads what the others shared, merges it here, and shares what
was kept on this machine. A project that is not connected prints the rungs,
with the command that connects it.

--via bowrain connects the project to a Bowrain server and syncs once. It
needs the kapi-bowrain plugin, and runs the plugin's connect, which prints
what it prints, so its output is not JSON under --json:

  kapi share --via bowrain <server-url>

A folder with no kapi.yaml gets the one kapi init writes. Commit kapi.yaml so
every checkout connects to the same project.

A project on Bowrain keeps its context there. --via bowrain writes
context: {backend: bowrain} and syncs, so the context this machine holds moves
with the project. A project already connected moves its context with
kapi share --via bowrain and no server. A recipe connected to Bowrain that
keeps its context on this machine is refused with that command.

--status prints the rung and the last sync without syncing. --no-push,
--files-only, --merged, --pr and --merger mean what they mean for
kapi context sync, the spelling an assistant or a CI job uses.

It exits with status 5 when the server cannot be reached, and nothing
changes here.`,
		Example: "  kapi share\n" +
			"  kapi share --via bowrain https://app.bowrain.cloud\n" +
			"  kapi share --status",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			recipe, err := shareRecipePath(cmd)
			if err != nil {
				return err
			}
			req := host.ShareRequest{Project: recipe}
			req.Via, _ = cmd.Flags().GetString("via")
			if len(args) == 1 {
				req.Location = args[0]
			}
			req.Status, _ = cmd.Flags().GetBool("status")
			req.Merged, _ = cmd.Flags().GetString("merged")
			req.PR, _ = cmd.Flags().GetInt("pr")
			req.Merger, _ = cmd.Flags().GetString("merger")
			req.NoPush, _ = cmd.Flags().GetBool("no-push")
			req.FilesOnly, _ = cmd.Flags().GetBool("files-only")
			res, err := a.Share(CmdContext(cmd), req)
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	cmd.Flags().String("via", "", "the place to share through: bowrain <server-url>")
	cmd.Flags().Bool("status", false, "print the rung and the last sync, without syncing")
	cmd.Flags().Bool("no-push", false, "read what others shared and share nothing back")
	cmd.Flags().Bool("files-only", false, "write the project's rules files (.kapi/rules.md, .claude/rules/) from this machine's context, load them from AGENTS.md and CLAUDE.md, and do nothing else")
	cmd.Flags().String("merged", "", "a range of commits that reached the default branch, counted as a person's signal")
	cmd.Flags().Int("pr", 0, "the pull request that merged the range (read from the commit subject when unset)")
	cmd.Flags().String("merger", "", "who merged it (the last commit's committer when unset)")
	cmd.MarkFlagsMutuallyExclusive("status", "merged")
	cmd.MarkFlagsMutuallyExclusive("status", "no-push")
	cmd.MarkFlagsMutuallyExclusive("status", "files-only")
	cmd.MarkFlagsMutuallyExclusive("files-only", "merged")
	cmd.MarkFlagsMutuallyExclusive("files-only", "no-push")
	AddProjectFlag(cmd)
	return cmd
}

// shareRecipePath is the recipe `kapi share` reads and writes: the project
// kapi resolves, or kapi.yaml in the working directory when it resolves none.
// The file may not exist yet. With KAPI_NO_PROJECT set and no -p, it refuses
// as `kapi context sync` does, so an isolated run inside a project never
// reads or syncs that project's recipe.
func shareRecipePath(cmd *cobra.Command) (string, error) {
	recipe, err := ResolveNewProjectPath(cmd)
	if err != nil || recipe != "" {
		return recipe, err
	}
	if os.Getenv(project.NoProjectEnvVar) != "" {
		return RequireProjectPath(cmd)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(cwd, project.RecipeFileName), nil
}
