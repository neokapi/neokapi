package cli

import (
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/host/output"
	"github.com/spf13/cobra"
)

// NewPackCmd creates the "pack" command: snapshot an in-progress .kapi
// project's working state (block-store overlays + content) into a portable
// .kpz, for hand-off or backup.
func NewPackCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "pack -o <snapshot.kpz>",
		Short:   "Snapshot a kapi project's working state into a .kpz",
		GroupID: "advanced",
		Long: `Snapshot a kapi project's working state (the block-store overlays, the
authoritative content memory, and the terms store) into a portable .kpz.
Regenerable caches and secrets are excluded. Move the snapshot to another
machine and "kapi unpack" it to resume work there.

--dry-run writes nothing and reports what a snapshot would capture: the
project's languages, how many files it tracks, and each part with whether it
is present and how many items it contains, plus what the snapshot deliberately
leaves out (regenerable caches, credentials, sync tokens). "kapi unpack
--list" reports an archive in the same words, so comparing the two is the
round-trip check.`,
		Example: `  kapi pack -o snapshot.kpz   # a kapi project
  kapi pack --dry-run         # what a snapshot would capture
  kapi pack work.kpz          # eject a .kpz workspace's cache`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if dry, _ := cmd.Flags().GetBool("dry-run"); dry {
				if len(args) == 1 {
					return WithExitCode(ExitUsage, errors.New("--dry-run reports the project; to see what is in a .kpz, run kapi unpack --list <file.kpz>"))
				}
				return a.RunProjectInfo(cmd)
			}
			// Ad-hoc workspace: `kapi pack work.kpz` ejects the .kpz's working
			// cache into the file (the git-bundle hand-off boundary).
			if len(args) == 1 && IsKpzPath(args[0]) {
				return a.PackKpz(cmd.Context(), args[0])
			}
			return a.RunPack(cmd)
		},
	}
	AddProjectFlag(cmd)
	cmd.Flags().StringP("output", "o", "", "output .kpz snapshot path")
	cmd.Flags().Bool("log", false, "stamp a tamper-evident provenance line into the snapshot's advisory history")
	cmd.Flags().Bool("with-source", false, "embed raw source bytes in the .kpz (default: identity + skeleton only)")
	cmd.Flags().Bool("dry-run", false, "write nothing; report what a snapshot would capture and what it leaves out")
	output.AddFlags(cmd.Flags())
	return cmd
}

// NewUnpackCmd creates the "unpack" command: rehydrate a project's working
// state from a .kpz snapshot into the local .kapi/ state dir.
func NewUnpackCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "unpack <snapshot.kpz>",
		Short:   "Rehydrate a project's working state from a .kpz snapshot",
		GroupID: "advanced",
		Long: `Rehydrate a project's working state from a .kpz snapshot into the local
state directory.

--list writes nothing and reports what the archive contains. A project snapshot
is reported as the parts "kapi pack --dry-run" lists, in the same words, so
comparing the two is the round-trip check. A workspace .kpz (the ad-hoc parcel
with a working cache) instead reports its documents, locales, and whether the
cache contains work not yet packed back.`,
		Example: `  kapi unpack snapshot.kpz
  kapi unpack --list handoff.kpz   # what the archive contains`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if list, _ := cmd.Flags().GetBool("list"); list {
				if !IsKpzPath(args[0]) {
					return WithExitCode(ExitUsage, fmt.Errorf("--list expects a .kpz archive, got %s", args[0]))
				}
				return a.InfoKpz(cmd, args[0])
			}
			return a.RunUnpack(cmd, args[0])
		},
	}
	AddProjectFlag(cmd)
	cmd.Flags().Bool("list", false, "write nothing; report what the archive contains")
	output.AddFlags(cmd.Flags())
	return cmd
}
