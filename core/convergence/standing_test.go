package convergence_test

import (
	"testing"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A run that clears every gate: each locale's standing follows its coverage,
// and the terminal event settles the run as converged.
func TestStanding_ConvergedRun(t *testing.T) {
	s := convergence.NewStanding()
	for _, ev := range []convergence.Event{
		{Type: convergence.EventPassStart, Pass: 1, Pending: []string{"fr-FR", "de-DE"}},
		{Type: convergence.EventLocaleStart, Pass: 1, Locale: "fr-FR", Units: 10},
		{Type: convergence.EventLocaleStart, Pass: 1, Locale: "de-DE", Units: 4},
		{Type: convergence.EventUnitProgress, Pass: 1, Locale: "fr-FR", Done: 6, ViaMemory: 2, ViaAI: 4},
		{Type: convergence.EventLocaleDone, Pass: 1, Locale: "fr-FR", Units: 10, Done: 10, ViaMemory: 3, ViaAI: 7},
		{Type: convergence.EventLocaleDone, Pass: 1, Locale: "de-DE", Units: 4, Done: 4, ViaAI: 4},
		{Type: convergence.EventPassDone, Pass: 1, Produced: 14, ProducedDelta: 14},
		{Type: convergence.EventMaterialized, Files: 2},
		{Type: convergence.EventDone, State: convergence.RunConverged},
	} {
		s.Observe(ev)
	}

	state, done := s.RunState()
	assert.Equal(t, convergence.RunConverged, state)
	assert.True(t, done)
	assert.Equal(t, 1, s.Passes())
	assert.Equal(t, 2, s.MaterializedFiles())

	locales := s.Locales()
	require.Len(t, locales, 2)
	// Arrival order, not map order.
	assert.Equal(t, "fr-FR", locales[0].Locale)
	assert.Equal(t, "de-DE", locales[1].Locale)
	assert.Equal(t, convergence.LocaleShippable, locales[0].State)
	assert.Equal(t, convergence.LocaleStanding{
		Locale: "fr-FR", State: convergence.LocaleShippable,
		Units: 10, Produced: 10, ViaMemory: 3, ViaAI: 7,
	}, locales[0])
}

// The engine's locale_done carries no per-locale state — the verdict is the
// pass's post-derivation. A locale left in pass_done's Pending is pending, and
// once the loop stalls (done: parked) it is parked work for a human.
func TestStanding_PendingLocaleParksOnStall(t *testing.T) {
	s := convergence.NewStanding()
	for _, ev := range []convergence.Event{
		{Type: convergence.EventPassStart, Pass: 1, Pending: []string{"fr-FR", "de-DE"}},
		// fr-FR fully covered; de-DE short of its gate.
		{Type: convergence.EventLocaleDone, Pass: 1, Locale: "fr-FR", Units: 10, Done: 10},
		{Type: convergence.EventLocaleDone, Pass: 1, Locale: "de-DE", Units: 10, Done: 6},
		// Post-derivation: de-DE still fails a bound check, fr-FR cleared.
		{Type: convergence.EventPassDone, Pass: 1, Produced: 16, FailingChecks: 4, Pending: []string{"de-DE"}},
		{Type: convergence.EventDone, State: convergence.RunParked},
	} {
		s.Observe(ev)
	}

	assert.Equal(t, 4, s.FailingChecks())
	locales := s.Locales()
	require.Len(t, locales, 2)
	assert.Equal(t, convergence.LocaleShippable, locales[0].State, "fr-FR cleared its gate")
	assert.Equal(t, convergence.LocaleParked, locales[1].State, "de-DE was pending when the loop stalled")
}

// A locale fully covered by the pass's flow run but demoted by the post-pass
// check derivation reads pending, not shippable: the coverage-derived verdict
// on locale_done is provisional, and pass_done is authoritative.
func TestStanding_PassDerivationOverridesCoverage(t *testing.T) {
	s := convergence.NewStanding()
	s.Observe(convergence.Event{Type: convergence.EventPassStart, Pass: 1, Pending: []string{"fr-FR"}})
	s.Observe(convergence.Event{Type: convergence.EventLocaleDone, Pass: 1, Locale: "fr-FR", Units: 10, Done: 10})
	require.Equal(t, convergence.LocaleShippable, s.Locales()[0].State)

	s.Observe(convergence.Event{Type: convergence.EventPassDone, Pass: 1, FailingChecks: 2, Pending: []string{"fr-FR"}})
	assert.Equal(t, convergence.LocalePending, s.Locales()[0].State)
}

// A stream cut before its terminal event reports done=false, so a caller knows
// to fall back to whatever the run row persisted rather than trusting a
// half-folded standing.
func TestStanding_CutStreamIsNotDone(t *testing.T) {
	s := convergence.NewStanding()
	s.Observe(convergence.Event{Type: convergence.EventLocaleStart, Pass: 1, Locale: "fr-FR", Units: 10})

	state, done := s.RunState()
	assert.Empty(t, state)
	assert.False(t, done)
	assert.Equal(t, convergence.LocalePending, s.Locales()[0].State)
}

// A venue that does carry an explicit per-locale state on locale_done wins over
// the coverage-derived one.
func TestStanding_ExplicitLocaleStateWins(t *testing.T) {
	s := convergence.NewStanding()
	s.Observe(convergence.Event{
		Type: convergence.EventLocaleDone, Pass: 1, Locale: "fr-FR",
		Units: 10, Done: 10, State: convergence.LocaleParked,
	})
	assert.Equal(t, convergence.LocaleParked, s.Locales()[0].State)
}

// A run of several passes keeps what each of them drafted and recycled, and
// counts a unit drafted again once. A server run reports the units an earlier
// pass recycled as drafts it found. A local run recycles them again.
func TestStanding_PassesAddUp(t *testing.T) {
	locale := func(typ convergence.EventType, pass, done, memory, ai, drafts int) convergence.Event {
		return convergence.Event{Type: typ, Pass: pass, Locale: "de", Units: 40,
			Done: done, ViaMemory: memory, ViaAI: ai, ViaDraft: drafts}
	}
	const progress, done = convergence.EventUnitProgress, convergence.EventLocaleDone
	first := locale(done, 1, 35, 20, 10, 5)
	for _, tc := range []struct {
		name               string
		events             []convergence.Event
		produced           int
		memory, ai, drafts int
	}{
		{"one pass", nil, 35, 20, 10, 5},
		{"a pass that has only begun", []convergence.Event{locale(progress, 2, 5, 0, 0, 5)}, 35, 20, 10, 5},
		{"a pass with nothing to do", []convergence.Event{locale(done, 2, 0, 0, 0, 0)}, 35, 20, 10, 5},
		{"three drafted again, server", []convergence.Event{locale(done, 2, 35, 0, 3, 32)}, 35, 20, 13, 2},
		{"three drafted again, local", []convergence.Event{locale(done, 2, 35, 20, 3, 12)}, 35, 20, 13, 2},
		{"nine drafted again", []convergence.Event{locale(done, 2, 35, 0, 9, 26)}, 35, 20, 15, 0},
		{"two more drafted, server", []convergence.Event{locale(done, 2, 37, 0, 2, 35)}, 37, 20, 12, 5},
		{"two more drafted, local", []convergence.Event{locale(done, 2, 37, 20, 2, 15)}, 37, 20, 12, 5},
		{"four more recycled, server", []convergence.Event{locale(done, 2, 39, 4, 0, 35)}, 39, 24, 10, 5},
		{"four more recycled, local", []convergence.Event{locale(done, 2, 39, 24, 0, 15)}, 39, 24, 10, 5},
		{"one drafted again from memory", []convergence.Event{locale(done, 2, 35, 1, 0, 34)}, 35, 21, 10, 4},
		{"four recycled and three drafted again", []convergence.Event{locale(done, 2, 39, 4, 3, 32)}, 39, 24, 13, 2},
		{"more drafted again than were recycled", []convergence.Event{locale(done, 2, 35, 0, 15, 20)}, 35, 20, 15, 0},
		{"three passes", []convergence.Event{
			locale(done, 2, 37, 0, 2, 35),
			{Type: convergence.EventPassStart, Pass: 3},
			locale(done, 3, 40, 1, 2, 37),
		}, 40, 21, 14, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := convergence.NewStanding()
			for _, ev := range append([]convergence.Event{
				{Type: convergence.EventPassStart, Pass: 1},
				first,
				{Type: convergence.EventPassStart, Pass: 2},
			}, tc.events...) {
				s.Observe(ev)
			}
			got := s.Locales()[0]
			assert.Equal(t, []int{tc.produced, tc.memory, tc.ai, tc.drafts},
				[]int{got.Produced, got.ViaMemory, got.ViaAI, got.ViaDraft}, "produced, recycled, with AI, from before")
		})
	}
}

// pass_done says in which languages a translation fails a check, and a pass
// that clears one takes its count away.
func TestStanding_FailingChecksByLocale(t *testing.T) {
	s := convergence.NewStanding()
	failing := func() map[string]int {
		out := map[string]int{}
		for _, l := range s.Locales() {
			out[l.Locale] = l.FailingChecks
		}
		return out
	}
	for _, ev := range []convergence.Event{
		{Type: convergence.EventPassStart, Pass: 1, Pending: []string{"de", "fr"}},
		{Type: convergence.EventLocaleDone, Pass: 1, Locale: "de", Units: 10, Done: 10},
		{Type: convergence.EventLocaleDone, Pass: 1, Locale: "fr", Units: 10, Done: 10},
		{Type: convergence.EventPassDone, Pass: 1, FailingChecks: 3, FailingByLocale: map[string]int{"de": 1, "fr": 2}},
	} {
		s.Observe(ev)
	}
	assert.Equal(t, map[string]int{"de": 1, "fr": 2}, failing())
	s.Observe(convergence.Event{Type: convergence.EventPassDone, Pass: 2, FailingChecks: 1, FailingByLocale: map[string]int{"fr": 1}})
	assert.Equal(t, map[string]int{"de": 0, "fr": 1}, failing())
}
