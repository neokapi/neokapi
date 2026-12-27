package telemetry

import (
	"os"
	"path/filepath"

	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/host/config"
)

// Every build shares the folder of stored events, so this file carries no
// build tag: a person who turns telemetry off deletes the events with any
// build, a notelemetry one included.

// SpoolDir is the directory that holds the events not yet sent:
// $XDG_CACHE_HOME/kapi/telemetry, or ~/.cache/kapi/telemetry. It is empty
// when neither can be found, and then nothing is recorded.
func SpoolDir() string {
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		home, err := dataroot.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "kapi", "telemetry")
}

// DiscardSpool deletes every recorded event that has not been sent.
func DiscardSpool() {
	dir := SpoolDir()
	if dir == "" {
		return
	}
	parent, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return
	}
	defer parent.Close()
	if _, err := parent.Lstat(filepath.Base(dir)); err != nil {
		return
	}
	_ = parent.RemoveAll(filepath.Base(dir))
}

// discardsStored reports whether a command that runs with telemetry disabled
// deletes the stored events. It does when a person turned telemetry off, and
// when a build that can send events runs in a CI environment or without a yes.
// A build that cannot send events leaves them for the build that stored them.
func discardsStored(cfg *config.AppConfig) bool {
	return turnedOff(cfg) || (!compiledOut && apiKey != "")
}
