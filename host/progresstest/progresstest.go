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

// Show lets commands draw progress lines until the test ends, whatever
// KAPI_NO_PROGRESS says in the environment the tests run in. A test about
// progress lines calls it, so it neither fails nor passes without looking
// because a developer or a CI job hides them. The same rule on parallel
// tests applies as for Hide.
func Show(t interface{ Cleanup(func()) }) {
	was := progressswitch.SetHidden(false)
	t.Cleanup(func() { progressswitch.SetHidden(was) })
}
