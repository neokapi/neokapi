package screens_test

import (
	"testing"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/host/screens"
)

func TestOverviewStepsOfANewProject(t *testing.T) {
	steps := screens.OverviewSteps(screens.OverviewStepState{Awaiting: 1})
	assert.Equal(t, []screentypes.OverviewStepDTO{
		{ID: screentypes.StepDecide, Count: 1},
		{ID: screentypes.StepCheck},
		{ID: screentypes.StepFix},
		{ID: screentypes.StepConnect},
		{ID: screentypes.StepShare},
	}, steps)
}

// A step is done when somebody did it. A list with nothing in it, a check
// nobody asked for and a run from before a decision tick nothing.
func TestOverviewStepsAreDoneBySomebody(t *testing.T) {
	for _, tt := range []struct {
		name  string
		state screens.OverviewStepState
		done  []string
	}{
		{"nothing waits, nothing was decided", screens.OverviewStepState{}, nil},
		{"only the app has run the checks", screens.OverviewStepState{Current: true}, nil},
		{"a rule is kept", screens.OverviewStepState{Decided: true}, []string{screentypes.StepDecide}},
		{"a rule is kept, and more waits", screens.OverviewStepState{Decided: true, Awaiting: 2}, nil},
		{"the files were checked before anything was decided",
			screens.OverviewStepState{Checked: true, Current: true}, []string{screentypes.StepCheck}},
		{"findings fail", screens.OverviewStepState{Decided: true, Checked: true, Current: true, Failing: 2},
			[]string{screentypes.StepDecide, screentypes.StepCheck}},
		{"no run since the last decision", screens.OverviewStepState{Decided: true, Checked: true},
			[]string{screentypes.StepDecide, screentypes.StepCheck}},
		{"nothing fails any more", screens.OverviewStepState{Decided: true, Checked: true, Current: true},
			[]string{screentypes.StepDecide, screentypes.StepCheck, screentypes.StepFix}},
		{"an assistant is connected", screens.OverviewStepState{Connected: true}, []string{screentypes.StepConnect}},
		{"the rules are shared", screens.OverviewStepState{Shared: true}, []string{screentypes.StepShare}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var done []string
			for _, step := range screens.OverviewSteps(tt.state) {
				if step.Done {
					done = append(done, step.ID)
				}
				switch step.ID {
				case screentypes.StepDecide:
					assert.Equal(t, tt.state.Awaiting, step.Count)
				case screentypes.StepFix:
					assert.Equal(t, tt.state.Failing, step.Count)
				}
			}
			assert.Equal(t, tt.done, done)
		})
	}
}

// Once nothing waits, an assistant is connected and the rules are shared, the
// project is set up and draws no steps, whatever the last run found.
func TestOverviewStepsEndWhenTheProjectIsSetUp(t *testing.T) {
	assert.Empty(t, screens.OverviewSteps(screens.OverviewStepState{Connected: true, Shared: true}))
	assert.Empty(t, screens.OverviewSteps(screens.OverviewStepState{Checked: true, Failing: 3, Connected: true, Shared: true}))
}
