package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/neokapi/neokapi/core/termtext"
)

// NewRunCmd creates the "run" command for executing composed flows.
//
//	kapi run translate-qa -i file.xliff --target-lang fr
//	kapi run my-custom-flow -p kapi.yaml
func NewRunCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run [flow-name] [flags]",
		Short: "Run a composed flow (a named multi-tool pipeline)",
		Long: `Run a composed flow that chains multiple tools together.

Flows are multi-tool pipelines. For single-tool operations, use the
tool directly (e.g. "kapi translate" instead of "kapi run translate").
To bring the whole project up to date, use 'kapi up': the kapi loop
lives there; run is the escape hatch for one named pipeline, one pass.

Built-in flows:
  translate-qa    Translate + quality check using AI/LLM

Custom flows are defined inline in kapi.yaml under flows:, or one
YAML file per flow in the directory set with flows_dir: in kapi.yaml. A
project's flow runs in place of a built-in flow of the same name.

Use -p to name the kapi.yaml to run a flow from:
  kapi run translate -p kapi.yaml`,
		Example: `  kapi run translate-qa -i app.xliff --target-lang fr
  kapi run translate-qa -i messages.json --target-lang de
  kapi run pseudo -p kapi.yaml         # a project-defined flow`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			projectPath, err := ResolveProjectPath(cmd)
			if err != nil {
				return err
			}

			// run takes a flow name; the loop lives in `kapi up` (looped to
			// the gates, venue-aware). No bare-run fallback.
			if len(args) == 0 {
				return errors.New("kapi run needs a flow name (see 'kapi flows'). To bring the project up to date, use 'kapi up' ('kapi up --passes 1' for a single pass)")
			}

			flowName := args[0]

			// If a project file is specified (or auto-discovered), apply its defaults.
			if projectPath != "" {
				return a.WithPrintedOps(cmd, func() error {
					return a.RunFromProject(cmd, flowName, projectPath, RunCmdOptions{})
				})
			}

			// Outside a project there is nothing but the built-in catalog.
			if BuiltinFlowNames()[flowName] {
				return a.WithPrintedOps(cmd, func() error { return a.RunFlow(cmd.Context(), cmd, flowName) })
			}

			return fmt.Errorf("unknown flow: %q\nUse \"flows\" to list available flows, or execute a tool directly (\"kapi exec %s\")", flowName, termtext.ShellArg(flowName))
		},
	}

	AddProjectFlag(cmd)
	a.AddFlowRunFlags(cmd)
	AddProgressFlag(cmd)
	return cmd
}
