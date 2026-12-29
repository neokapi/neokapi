package cli

import (
	"github.com/spf13/cobra"

	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/output"
)

// `kapi context redraft`: draft one block again into one language, the
// action beside `kapi context decision`, which shows the context a decision
// was made in. host.Redraft runs it.

func newContextRedraftCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "redraft <decision:document|unit|variant | block:key>",
		Short: "Draft one block again into one language",
		Long: `Draft one block again into one language, with what governs it now and
its prior version in the prompt. Reviewers' notes on earlier drafts go in
too.

The draft is made by the project's own flow, in one pass over the block's
file: the content memory and the drafts kapi keeps are not used for it, and no
other block of the file is sent to a provider. It lands where kapi up puts a
draft, waiting for review, and the edit is recorded with the origin
flow:redraft. It replaces the translation of the block, also one that somebody
wrote.

Give the block as a decision, as kapi context neighbours lists it, which
includes the language, or as its content key with --locale. --file picks
the file when two files contain the same content key.`,
		Example: "  kapi context redraft 'decision:app/en.json|berth|nb'\n" +
			"  kapi context redraft block:5c2f64c7f21efd5fb5e3d6a499abe5eacb248ae6f6f0085387c9a056d10ef5fd --locale nb\n" +
			"  kapi context redraft block:5c2f64c7f21efd5fb5e3d6a499abe5eacb248ae6f6f0085387c9a056d10ef5fd --locale nb --provider ollama",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			projectPath, err := RequireProjectPath(cmd)
			if err != nil {
				return err
			}
			req := host.RedraftArg(args[0])
			req.Locale, _ = cmd.Flags().GetString("locale")
			req.Document, _ = cmd.Flags().GetString("file")
			req.Local, _ = cmd.Flags().GetBool("local")
			req.RunConfig = host.RunFlagToolConfig(cmd)
			res, err := a.Redraft(CmdContext(cmd), projectPath, req)
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	cmd.Flags().StringP("locale", "l", "", "the language to draft the block into (a decision includes its own)")
	cmd.Flags().String("file", "", "the project-relative file that contains the block, when two files contain its content key")
	cmd.Flags().Bool("local", false, "draft on this machine even when kapi.yaml declares a server")
	AddProjectFlag(cmd)
	host.AddRunConfigFlags(cmd)
	return cmd
}
