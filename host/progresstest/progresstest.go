// Package progresstest holds test helpers for progress lines. No production
// code imports it.
package progresstest

import "github.com/neokapi/neokapi/host/internal/progressswitch"

// Hide stops commands drawing progress lines in a test binary. A command draws
// one on stderr once it has run longer than host.ProgressDelay, so a test that
// reads stdout and stderr together would depend on how long the command took.
// A package whose tests read commands that way calls it from TestMain, and a
// test there about progress lines calls Show.
func Hide() { progressswitch.SetHidden(true) }

// Show lets commands draw progress lines until the test ends, whatever
// KAPI_NO_PROGRESS says in the environment the tests run in. A test about
// progress lines calls it, so it neither fails nor passes without looking
// because a developer or a CI job hides them. A test that calls it must not run
// in parallel with one that reads a command's stderr.
func Show(t interface{ Cleanup(func()) }) {
	was := progressswitch.SetHidden(false)
	t.Cleanup(func() { progressswitch.SetHidden(was) })
}
