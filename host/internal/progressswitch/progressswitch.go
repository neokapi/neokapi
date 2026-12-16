// Package progressswitch holds whether commands draw progress lines. They
// do in every binary. Only progresstest hides them, so a test that compares a
// command's stderr does not depend on how long the command took.
package progressswitch

import "sync/atomic"

var hidden atomic.Bool

// Hidden reports whether progress lines are hidden.
func Hidden() bool { return hidden.Load() }

// SetHidden hides progress lines, or shows them, and returns what it replaced.
func SetHidden(h bool) bool { return hidden.Swap(h) }
