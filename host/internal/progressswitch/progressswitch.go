// Package progressswitch holds whether commands draw progress lines. They do
// unless the process starts with KAPI_NO_PROGRESS set to any non-empty value,
// or a test hides them through progresstest. Either way a run that compares a
// command's stderr does not depend on how long the command took.
package progressswitch

import (
	"os"
	"sync/atomic"
)

// NoProgressEnvVar names the environment variable that hides progress lines
// for the whole process. Any non-empty value hides them, as KAPI_NO_PROJECT
// does for discovery.
const NoProgressEnvVar = "KAPI_NO_PROGRESS"

var hidden atomic.Bool

func init() {
	if os.Getenv(NoProgressEnvVar) != "" {
		hidden.Store(true)
	}
}

// Hidden reports whether progress lines are hidden.
func Hidden() bool { return hidden.Load() }

// SetHidden hides progress lines, or shows them, and returns what it replaced.
func SetHidden(h bool) bool { return hidden.Swap(h) }
