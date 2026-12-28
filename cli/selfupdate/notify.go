package selfupdate

import (
	"fmt"
	"runtime"
)

// Package-manager identifiers used in the upgrade commands we print. These
// must match how the artifacts are actually published (the Homebrew formula
// name, the winget package Id, etc.).
const (
	brewFormula = "kapi-cli"
	// wingetID is the CLI's winget package Id (see .github/workflows/winget.yml).
	// "Neokapi.Kapi" is reserved for the desktop app (matching the Homebrew
	// cask), so the CLI is KapiCli.
	wingetID = "Neokapi.KapiCli"
	scoopApp = "kapi"
	releases = "https://github.com/neokapi/neokapi/releases/"
)

// brewFormulaFor returns the Homebrew formula name for a channel. A non-stable
// channel ships as a separate "-<channel>" formula (e.g. kapi-cli-beta), NOT an
// "@<channel>" formula: Homebrew only maps "@" to "AT" before a digit, so an
// "@beta" formula is unloadable. So a beta user must be upgraded against the
// "-beta" formula, not the stable one.
func brewFormulaFor(channel string) string {
	if channel == "" || channel == "stable" {
		return brewFormula
	}
	return brewFormula + "-" + channel
}

// packageFile returns the name of the Linux package of a release, as the release
// workflow writes it.
func packageFile(latest, format string) string {
	return fmt.Sprintf("kapi-cli_%s_%s.%s", latest, runtime.GOARCH, format)
}

// packageURL returns the address of the Linux package of a release.
func packageURL(latest, format string) string {
	return releases + "download/v" + latest + "/" + packageFile(latest, format)
}

// ReleasePage returns the address of the page with the files of a release.
func ReleasePage(latest string) string {
	return releases + "tag/v" + latest
}

// UpgradeCommand returns the exact shell command a user should run to upgrade a
// managed install on the given channel to the version latest, or "" for sources
// the CLI updates itself (run `kapi update`). Only Homebrew currently publishes a
// beta variant; other managers ignore the channel. A .deb or .rpm install has no
// package repository, so its command installs the file of the release.
func UpgradeCommand(s Source, channel, latest string) string {
	switch s {
	case SourceHomebrew:
		return "brew upgrade " + brewFormulaFor(channel)
	case SourceWinget:
		return "winget upgrade " + wingetID
	case SourceScoop:
		return "scoop update " + scoopApp
	case SourceDeb:
		return "curl -fLO " + packageURL(latest, "deb") + " && sudo apt install ./" + packageFile(latest, "deb")
	case SourceRPM:
		return "sudo dnf install " + packageURL(latest, "rpm")
	default:
		return ""
	}
}

// UpgradeArgv returns the argv to execute for an opt-in `kapi update --run` on a
// managed install, or nil for sources we won't auto-run (apt/dnf need sudo/a TTY,
// so we only print those). Returns nil for self-updating sources too.
func UpgradeArgv(s Source, channel string) []string {
	switch s {
	case SourceHomebrew:
		return []string{"brew", "upgrade", brewFormulaFor(channel)}
	case SourceWinget:
		return []string{"winget", "upgrade", wingetID}
	case SourceScoop:
		return []string{"scoop", "update", scoopApp}
	default:
		return nil
	}
}

// Notice is the one-line "update available" message shown after a command runs.
// It is tailored to the install source + channel so the user can act without
// guessing.
func Notice(s Source, channel, current, latest string) string {
	head := fmt.Sprintf("Update available: kapi %s → %s.", current, latest)
	if cmd := UpgradeCommand(s, channel, latest); cmd != "" {
		return head + " Run: " + cmd
	}
	return head + " Run: kapi update"
}
