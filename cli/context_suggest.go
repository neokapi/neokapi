package cli

import (
	"github.com/spf13/cobra"

	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/output"
)

// `kapi context suggest`: what kapi can see in the project's own files, filed
// as suggestions for a person to decide. It is the CLI half of
// host.SuggestFromFiles, which reads the files the recipe declares and calls
// no model, and, with --ai, of host.DeeperLook, which asks the connected
// model about the same blocks afterwards.

func newContextSuggestCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "suggest",
		Short: "File what kapi can see in the files as suggestions for you to decide",
		Long: `Read the files this project declares and file what kapi can see in them as
suggestions:

  - a word spelled more than one way in the files, such as e-mail and email:
    the most frequent form, instead of the others
  - in a project that binds no voice, the words on a starter voice pack's
    avoid list, when three or more of them appear in the files
  - the reader addressed as you, when most blocks with a personal pronoun
    contain you and none contains we

Each suggestion is filed as suggested by kapi and waits for you in "kapi context review".
Checks report it and none fails on it until you keep it. Nothing else is
written: not kapi.yaml, not a rules file. Without --ai no AI model is used.

--ai then sends the same blocks to the connected AI model, through
term-extract and voice-infer, and files what it proposes the same way: the
terms in the files, and voice measures such as how the reader is addressed
and how long the sentences are. A term is filed only when it appears in two
or more blocks exactly as the model wrote it. In a project that binds
a voice, no voice measures are filed. These suggestions are filed as
suggested by kapi with the model's name. Without --ai the command needs no network; with it,
kapi reaches the model's provider. With no AI provider configured, or no key
for the one configured, --ai fails before anything is filed; "kapi models
setup" connects one.

Running it again files nothing new. A suggestion you dropped stays dropped,
and one the files have changed is filed again as it now stands. --dry-run
prints what it would file and records nothing; with --ai it still calls the
model.`,
		Example: "  kapi context suggest\n" +
			"  kapi context suggest --dry-run\n" +
			"  kapi context suggest --ai\n" +
			"  kapi context suggest --json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			projectPath, err := RequireProjectPath(cmd)
			if err != nil {
				return err
			}
			dry, _ := cmd.Flags().GetBool("dry-run")
			ai, _ := cmd.Flags().GetBool("ai")
			if ai {
				// Refuse before the pass files anything, so a run without a
				// model records nothing.
				if _, _, err := a.DeeperLookModel(cmd.Context(), projectPath); err != nil {
					return err
				}
			}
			res, err := a.SuggestFromFiles(cmd.Context(), host.ContextSuggestRequest{Project: projectPath, DryRun: dry})
			if err != nil {
				return err
			}
			if ai {
				deeper, err := a.DeeperLook(cmd.Context(), host.DeeperLookRequest{Project: projectPath, DryRun: dry, Pass: &res})
				if err != nil {
					return err
				}
				res.AI = &deeper
			}
			return output.Print(cmd, res)
		},
	}
	cmd.Flags().Bool("dry-run", false, "print what would be filed and record nothing")
	cmd.Flags().Bool("ai", false, "then send the blocks to the connected AI model and file what it proposes")
	AddProjectFlag(cmd)
	return cmd
}
