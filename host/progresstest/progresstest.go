// Package progresstest holds test helpers for progress lines. No production
// code imports it.
package progresstest

import "github.com/neokapi/neokapi/host/internal/progressswitch"

// Hide stops commands drawing progress lines until the test ends. A command
// draws one on stderr once it has run longer than host.ProgressDelay, so a
// test that compares the stderr of two runs hides it to compare what the
// runs say rather than how long they took. A test that calls it must not run
// in parallel with one that reads a progress line.
func Hide(t interface{ Cleanup(func()) }) {
	was := progressswitch.SetHidden(true)
	t.Cleanup(func() { progressswitch.SetHidden(was) })
}
