package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/host/output"
	"github.com/spf13/cobra"
)

// NewExplainCmd creates the command that shows the project as a person sees it
// (the Overview), or one file with its findings drawn under the words they are
// about and the rules that hold there (the Reader). It is the person's
// spelling of what `kapi context <path>` answers for an assistant. The data
// assembly is host.LookProject and host.LookFile, so the desktop can draw the
// same. The name is kapiverb.Explain.
func NewExplainCmd(a *App) *cobra.Command {
	v := CmdExplain
	cmd := &cobra.Command{
		Use:     ExplainVerb + " [path]",
		Short:   "Show the project's files, rules and findings, or one file with the rules that apply and each finding in place",
		GroupID: "work",
		Long: `Show where the project stands, or one file with what applies to it.

With no path, ` + v + ` prints the project: the files kapi reads, the blocks in
them, the rules in force, the findings kapi check reports, and the
suggestions waiting for you in kapi rules. The first run on a project with
no rules files the patterns in its files as suggestions. Inside a project,
kapi with no command prints the same. The last line names the next step: the
first of deciding the suggestions, fixing what fails, connecting an assistant
and sharing the rules that is left, or kapi check once all are done.

With a path, ` + v + ` prints the file's blocks in order, each one named the way
kapi check and kapi inspect name it. A finding is marked with carets under the
words it is about, and the rules that hold in the file follow the blocks. A
file the project does not read as content is shown too, without rules.

--json gives the same as data.`,
		Example: "  " + v + "\n" +
			"  " + v + " docs/guide.md\n" +
			"  " + v + " docs/guide.md --json",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				reader, err := a.LookFile(cmd, args[0])
				if err != nil {
					return err
				}
				return output.Print(cmd, reader)
			}
			m, err := a.LookProject(cmd)
			if err != nil {
				return err
			}
			return output.Print(cmd, m)
		},
	}
	AddProjectFlag(cmd)
	return cmd
}

// retiredVerb is a command name kapi no longer answers to. It stays registered,
// hidden, for one release so that a script or a habit that types it learns the
// replacement instead of reaching the unknown-command path.
type retiredVerb struct {
	name string
	// replacement names the command that does the same work for args, the
	// words typed after the retired verb, flags included.
	replacement func(args []string) (typed, now string)
}

// firstPositional returns the first argument that is not a flag, skipping the
// value of each flag in valued.
func firstPositional(args []string, valued ...string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if strings.HasPrefix(a, "-") {
			if slices.Contains(valued, a) {
				i++
			}
			continue
		}
		return a
	}
	return ""
}

// valuedFlags lists the flags the retired verbs took that carry a value.
var valuedFlags = []string{"-p", "--project", "--output-format", "--jq"}

var retiredVerbs = []retiredVerb{
	{name: "look", replacement: func([]string) (string, string) {
		return "kapi look", CmdExplain
	}},
	{name: "info", replacement: func(args []string) (string, string) {
		if firstPositional(args, valuedFlags...) != "" {
			return "kapi info <file.kpz>", "kapi unpack --list <file.kpz>"
		}
		return "kapi info", "kapi pack --dry-run"
	}},
	{name: "stats", replacement: func([]string) (string, string) {
		return "kapi stats", "kapi inspect --stats"
	}},
}

// NewRetiredVerbCmds returns the hidden commands for the verbs folded into
// others. Each does one thing: fail, with one line naming the command that
// replaces what was typed. Flag parsing is off, so any flag the old verb took
// reaches the replacement lookup instead of an unknown-flag error.
func NewRetiredVerbCmds() []*cobra.Command {
	cmds := make([]*cobra.Command, 0, len(retiredVerbs))
	for _, rv := range retiredVerbs {
		cmds = append(cmds, NoProject(&cobra.Command{
			Use:                rv.name,
			Short:              "Retired: prints the command that replaces it",
			Hidden:             true,
			DisableFlagParsing: true,
			SilenceUsage:       true,
			Args:               cobra.ArbitraryArgs,
			RunE: func(_ *cobra.Command, args []string) error {
				typed, now := rv.replacement(args)
				return WithExitCode(ExitUsage, fmt.Errorf("%s is now %s", typed, now))
			},
		}))
	}
	return cmds
}
