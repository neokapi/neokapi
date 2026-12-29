package cli

import (
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/kpz"
	"github.com/spf13/cobra"
)

// NewMergeCmd returns the `kapi merge` command (AD-017, issue #416).
// Applies a translator-returned bilingual file to the translations of the
// project's sources through the change service, reports stale units, and
// absorbs accepted targets into the project content memory.
func NewMergeCmd(a *App, _ MergeCmdOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "merge",
		Short:   "Apply a returned bilingual file (.kpz/XLIFF/PO) back onto the project source",
		GroupID: "advanced",
		Long: `Materialize target-language files for a project, or apply bilingual files
returned by a translator back onto the project's source locales.

With no -i in a project, merge writes the target-language files from the
project block store: a process-only "kapi run" (in a project, no -o)
commits its work as targets/<locale> overlays, and merge is the matching
sink: it gives each source's translation the stored overlays and writes
the target-language file from the source's skeleton.

With -i, merge applies one or more bilingual files returned by a
translator to the translations of the project's sources, each written from
its source's skeleton. Every block kapi extract wrote has the revision of
its translation and of its source at extraction, so merge needs nothing but
the file: a block whose source changed since is reported stale and left out,
and one whose translation changed in the project since is settled by the
conflict policy in kapi.yaml (defaults.merge.conflict_policy). Mixed target
languages in one batch are fine, and merge handles each input independently.`,
		Example: `  kapi merge                     # materialize target-language files from the project store
  kapi merge -i out/app.json.en-to-fr.xliff
  kapi merge -i file1.xliff -i file2.xliff
  kapi merge -i vendor-return/ --no-memory-update
  kapi merge work.kpz -o out/    # emit target-language files from a .kpz workspace`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := refuseMergeArgs(cmd, args); err != nil {
				return err
			}
			// A single .kpz positional arg is either a bilingual interchange
			// file (kind=kapi-interchange — ingest the translator's targets) or
			// an ad-hoc workspace (emit its target-language files).
			if len(args) == 1 && IsKpzPath(args[0]) {
				out, _ := cmd.Flags().GetString("output")
				if pkg, err := LoadWorkspace(args[0]); err == nil && pkg.Kind == kpz.KindInterchange {
					return a.MergeOneKpz(cmd, args[0])
				}
				return a.MergeFromKpz(cmd.Context(), args[0], out)
			}
			// In a project with no -i input, materialize the target-language files
			// from the project block store: a process-only `kapi run` lands its
			// work as `targets/<locale>` overlays, and this is the matching sink
			// (AD-026 §3). Explicit -i keeps the XLIFF/PO/dir merge path below.
			if inputs, _ := cmd.Flags().GetStringArray("input"); len(inputs) == 0 {
				return a.MergeFromProjectStore(cmd)
			}
			return a.RunMerge(cmd)
		},
	}
	AddProjectFlag(cmd)
	cmd.Flags().StringArrayP("input", "i", nil, "input XLIFF file, glob, or directory (repeatable)")
	cmd.Flags().StringP("output", "o", "", "output directory or template when merging a .kpz workspace")
	cmd.Flags().Bool("no-memory-update", false, "skip content-memory write-back")
	cmd.Flags().Bool("no-restore", false, "skip restoring redacted originals from the batch vault")
	AddProgressFlag(cmd)
	return cmd
}

// refuseMergeArgs rejects the file arguments that merge does not read. It reads
// one .kpz file as an argument, and each other returned file with -i.
func refuseMergeArgs(cmd *cobra.Command, args []string) error {
	inputs, _ := cmd.Flags().GetStringArray("input")
	if len(args) == 0 || len(args) == 1 && len(inputs) == 0 && IsKpzPath(args[0]) {
		return nil
	}
	run := "kapi merge"
	if p, _ := cmd.Flags().GetString("project"); p != "" {
		run += " -p " + termtext.ShellArg(p)
	}
	for _, arg := range args {
		if IsKpzPath(arg) {
			return WithExitCode(ExitUsage, fmt.Errorf("merge: nothing is merged. kapi merge takes one .kpz file at a time, without other files. Run %s %s",
				run, termtext.ShellArg(arg)))
		}
	}
	files := make([]string, 0, len(inputs)+len(args))
	for _, in := range append(inputs, args...) {
		files = append(files, "-i "+termtext.ShellArg(in))
	}
	return WithExitCode(ExitUsage, fmt.Errorf("merge: nothing is merged. kapi merge takes a returned file with -i. Run %s %s", run, strings.Join(files, " ")))
}
