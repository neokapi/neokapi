package cli

import (
	"errors"

	"github.com/neokapi/neokapi/host/output"
	"github.com/spf13/cobra"
)

// NewTrustCmd creates the trust command group: the front door to the
// execution-trust record host/exectrust.go keeps.
func NewTrustCmd(a *App) *cobra.Command {
	trustCmd := &cobra.Command{
		Use:     "trust",
		Short:   "List, inspect and change which projects may run commands or use a folder",
		GroupID: "advanced",
		Long: `List, inspect and change which projects may run commands or keep their
context in a folder.

A kapi.yaml with an exec-class step (external-command, script, or the exec
format) runs the code set in that file, with your privileges and your
environment. kapi prompts you once per project before running it and records
the answer, allow or deny, with a fingerprint of the commands shown, the
project's id, and the content of every project file in the commands: a
script_file, a program given by a path, a script handed to an interpreter
(node tools/x.js). kapi prompts again after an edit of kapi.yaml that changes
what would run, after an edit to one of those files, or for another project at
the same path, and the prompt shows which file changed. A file in a command
that is a link out of the project is rejected. The prompt and kapi trust list
show the files checked by content, the paths in the commands that kapi does not
check (a directory), and the commands that run code given inline (sh -c,
node -e, python -c), whose files kapi cannot detect. kapi checks the files listed,
not what they run or read: to have a script checked, write its path in
kapi.yaml (command: ./tools/run.sh) rather than inside inline code or behind
npm run or make. Flow files in flows_dir are covered as kapi.yaml is, and the
check runs at every command run. A project's commands run in the project root,
wherever kapi is started, and relative paths are read from there; the directory
kapi was started in reaches the command as KAPI_INVOKE_DIR. kapi prompts for a
comment edit's project formatter in the same way and keeps the answer in the
same record, keyed by the configuration file that selects it.

These commands read and change that record, which is kept in the kapi config
directory, not in the project. Plugin installs and package adoption are
confirmed at the time and keep no record.

KAPI_TRUST_EXEC=1 grants trust to one process without consulting or writing
the record; it is for automation and is not shown here as a decision.`,
		Example: `  kapi trust list
  kapi trust show -p ./app
  kapi trust allow -p ./app
  kapi trust revoke ./app`,
	}

	listCmd := NoProject(&cobra.Command{
		Use:   "list",
		Short: "List every recorded decision and whether it still applies",
		Long: `List every recorded decision: the path it is keyed by, allow or deny, when it
was recorded, and how it compares with what is at the path now.

  current     kapi.yaml still runs what was decided; the next run honours it
  changed     kapi.yaml runs something else now; the next run prompts you again
  missing     nothing is at the path any more
  unreadable  the kapi.yaml at the path does not load
  unverified  a formatter decision; kapi apply checks it at the edit`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return output.Print(cmd, a.ExecTrustList())
		},
	})

	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Show what kapi.yaml would run and the decision that applies",
		Long: `Show the commands kapi.yaml would run and the decision recorded for them,
without starting a run. Inside a project no flag is needed; elsewhere, give the project with -p.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			recipePath, err := RequireProjectPath(cmd)
			if err != nil {
				return err
			}
			out, err := a.ExecTrustShow(recipePath)
			if err != nil {
				return err
			}
			return output.Print(cmd, out)
		},
	}
	AddProjectFlag(showCmd)

	allowCmd := &cobra.Command{
		Use:   "allow",
		Short: "Record that a project may run its commands",
		Long: `Record an allow for what kapi.yaml runs now, without starting a run. The
commands are shown first and confirmed at the terminal. With no terminal
attached nothing is recorded unless --yes is given.

An allow is keyed to the commands shown: after an edit of kapi.yaml that changes
them, kapi prompts you again. To grant one process trust without recording anything, set
KAPI_TRUST_EXEC=1 instead.`,
		Example: `  kapi trust allow -p ./app
  kapi trust allow -p ./app --yes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			recipePath, err := RequireProjectPath(cmd)
			if err != nil {
				return err
			}
			out, err := a.ExecTrustAllow(cmd, recipePath)
			if err != nil {
				return err
			}
			return output.Print(cmd, out)
		},
	}
	AddProjectFlag(allowCmd)

	revokeCmd := &cobra.Command{
		Use:   "revoke [path]",
		Short: "Withdraw the decision recorded for a project",
		Long: `Withdraw the decision recorded for a project, allow or deny, so the next run
prompts you again. The path is kapi.yaml or its directory; for a formatter
decision it is the configuration file kapi trust list shows. Withdrawing
a decision nobody recorded reports that and succeeds.`,
		Example: `  kapi trust revoke ./app
  kapi trust revoke -p ./app`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var path string
			if len(args) == 1 {
				path = args[0]
			} else {
				resolved, err := ResolveProjectPath(cmd)
				if err != nil {
					return err
				}
				if resolved == "" {
					return errors.New("name the project to revoke: kapi trust revoke <path>, or -p <path>")
				}
				path = resolved
			}
			out, err := a.ExecTrustRevoke(path)
			if err != nil {
				return err
			}
			return output.Print(cmd, out)
		},
	}
	AddProjectFlag(revokeCmd)

	trustCmd.AddCommand(listCmd, showCmd, allowCmd, revokeCmd)
	return trustCmd
}
