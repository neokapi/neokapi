package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/neokapi/neokapi/cli/selfupdate"
	"github.com/neokapi/neokapi/core/version"
)

// NewUpdateCmd creates the `kapi update` command, the kapi binary's own
// updater. How it behaves depends on how kapi was installed (see
// cli/selfupdate): a package-manager install is nudged toward the exact upgrade
// command (and, with --run, that command is executed); a direct/tarball install
// is self-replaced after SHA-256 + cosign verification.
func NewUpdateCmd(a *App) *cobra.Command {
	var channel string
	var run bool
	var checkOnly bool
	var refreshCache bool

	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update kapi to the latest release",
		Long: `Update the kapi binary itself.

If kapi was installed via a package manager (Homebrew, winget, apt, …), this
prints the exact upgrade command. Pass --run to execute it for you. If kapi was
installed by direct download, it downloads the latest release, verifies its
SHA-256 and cosign signature, and replaces the binary in place.

  kapi update            # check and update (or print the upgrade command)
  kapi update --check    # only report whether an update is available
  kapi update --run      # on a managed install, run the package manager for me`,
		Example: "  kapi update",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			out := cmd.OutOrStdout()
			errOut := cmd.ErrOrStderr()
			source := selfupdate.Detect()

			// An unset --channel follows the configured update.channel
			// (KAPI_UPDATE_CHANNEL), defaulting to stable.
			if channel == "" && a.Config != nil {
				channel = a.Config.UpdateChannel()
			}

			// Hidden background mode: refresh the update-check cache and exit
			// silently. StartBackgroundRefresh spawns this as a detached child
			// so the fetch survives the (typically millisecond-fast) parent.
			// Errors are irrelevant: a failed refresh means no notice.
			if refreshCache {
				ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				_, _ = selfupdate.CachedLatest(ctx, channel)
				return nil
			}

			// A build from a working tree matches no published release, so there
			// is nothing to compare it against and nothing to replace it with.
			if version.IsDevBuild() {
				fmt.Fprintf(out, "kapi %s is a local build, not a released version; self-update is disabled.\n", version.Version)
				fmt.Fprintln(out, "Install a release to get updates: https://github.com/neokapi/neokapi/releases/latest")
				return nil
			}

			rel, err := selfupdate.FetchLatest(ctx, channel)
			if errors.Is(err, selfupdate.ErrWindowsViaWinget) {
				fmt.Fprint(out, windowsWingetNotice(channel))
				return nil
			}
			if err != nil {
				return fmt.Errorf("check for updates: %w", err)
			}
			if !selfupdate.IsNewer(rel.Version) {
				fmt.Fprintf(out, "kapi %s is already the latest %s release.\n", version.Version, channelLabel(channel))
				return nil
			}

			if checkOnly {
				fmt.Fprintln(out, selfupdate.Notice(source, channel, version.Version, rel.Version))
				return nil
			}

			// Managed install: the package manager owns the binary.
			if source.Managed() {
				return runManagedUpgrade(cmd, source, channel, rel.Version, run)
			}

			// Direct install we own: self-replace, but only if writable.
			if !selfupdate.CanSelfReplace(source) {
				fmt.Fprint(out, downloadNotice(rel.Version))
				return nil
			}

			fmt.Fprintf(errOut, "Updating kapi %s → %s …\n", version.Version, rel.Version)
			tty := writerIsTTY(errOut)
			if err := selfupdate.Apply(ctx, rel, newProgress(errOut, tty)); err != nil {
				return err
			}
			if tty {
				// Close the line the redraw has been overwriting.
				fmt.Fprintln(errOut)
			}
			fmt.Fprintf(out, "Updated kapi to %s. Restart any running kapi processes.\n", rel.Version)
			return nil
		},
	}

	cmd.Flags().StringVar(&channel, "channel", "", "release channel (stable, beta); defaults to update.channel config")
	cmd.Flags().BoolVar(&run, "run", false, "on a managed install, run the package-manager upgrade for me")
	cmd.Flags().BoolVar(&checkOnly, "check", false, "only report whether an update is available")
	cmd.Flags().BoolVar(&refreshCache, "refresh-cache", false, "refresh the update-check cache and exit (internal)")
	_ = cmd.Flags().MarkHidden("refresh-cache")
	return NoProject(cmd)
}

// windowsWingetNotice is what `kapi update` prints on a Windows build when the
// release index has no entry for it: the Windows build is installed and
// updated through winget.
func windowsWingetNotice(channel string) string {
	return fmt.Sprintf("The Windows build of kapi is installed and updated through winget. Update it with:\n\n    %s\n",
		selfupdate.UpgradeCommand(selfupdate.SourceWinget, channel, ""))
}

// downloadNotice is what `kapi update` prints when it leaves the program as it is
// and no package manager is known for it.
func downloadNotice(latest string) string {
	return fmt.Sprintf("kapi %s → %s is available.\nkapi update does not replace this program: its folder is not writable, or a package manager may have installed it. Install the new version from:\n\n    %s\n",
		version.Version, latest, selfupdate.ReleasePage(latest))
}

func channelLabel(channel string) string {
	if channel == "" {
		return "stable"
	}
	return channel
}

// runManagedUpgrade prints the upgrade command for a package-manager install,
// optionally executing it when --run is set and the manager supports automation.
func runManagedUpgrade(cmd *cobra.Command, source selfupdate.Source, channel, latest string, run bool) error {
	out := cmd.OutOrStdout()
	upgradeCmd := selfupdate.UpgradeCommand(source, channel, latest)
	argv := selfupdate.UpgradeArgv(source, channel)

	if !run {
		fmt.Fprintf(out, "kapi %s → %s is available.\n", version.Version, latest)
		fmt.Fprintf(out, "This kapi was installed with %s; update it with:\n\n    %s\n\n", source.Installer(), upgradeCmd)
		if len(argv) > 0 {
			fmt.Fprintln(out, "Re-run with --run to do that now.")
		}
		return nil
	}

	if len(argv) == 0 {
		// apt/dnf need sudo or a TTY, so kapi never runs those unattended.
		fmt.Fprintf(out, "Run this to update kapi (needs elevated privileges):\n\n    %s\n", upgradeCmd)
		return nil
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Running: %s\n", upgradeCmd)
	c := exec.CommandContext(cmd.Context(), argv[0], argv[1:]...)
	c.Stdout = cmd.OutOrStdout()
	c.Stderr = cmd.ErrOrStderr()
	c.Stdin = os.Stdin
	if err := c.Run(); err != nil {
		// On Windows the package manager can't replace a running kapi.exe; fall
		// back to printing the command so the user can run it from a new shell.
		fmt.Fprintf(out, "\nCould not run the upgrade automatically (%v).\nRun it yourself:\n\n    %s\n", err, upgradeCmd)
		return nil
	}
	return nil
}

// progressFunc renders the download's progress to w.
func progressFunc(w io.Writer) func(downloaded, total int64) {
	return newProgress(w, writerIsTTY(w))
}

// newProgress renders a percentage to w as the download proceeds, redrawing
// one line with a carriage return while w is a terminal.
//
// Off a terminal a redraw per read of the body lands as its own line, filling
// a CI log or a redirect with thousands of them, so the update reports that it
// started and what it did, and stays quiet in between.
func newProgress(w io.Writer, tty bool) func(downloaded, total int64) {
	if !tty {
		return func(int64, int64) {}
	}
	return func(downloaded, total int64) {
		if total <= 0 {
			return
		}
		fmt.Fprintf(w, "\rDownloading… %d%%", downloaded*100/total)
	}
}

// writerIsTTY reports whether w is a terminal. It asks about the destination
// the command writes to rather than about os.Stderr, which a test or an
// embedded run has replaced with a buffer.
func writerIsTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && (isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd()))
}
