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

func TestOverviewStepsFollowTheLastRun(t *testing.T) {
	steps := screens.OverviewSteps(screens.OverviewStepState{Checked: true, Failing: 2, Connected: true})
	assert.Equal(t, []screentypes.OverviewStepDTO{
		{ID: screentypes.StepDecide, Done: true},
		{ID: screentypes.StepCheck, Done: true},
		{ID: screentypes.StepFix, Count: 2},
		{ID: screentypes.StepConnect, Done: true},
		{ID: screentypes.StepShare},
	}, steps)
}

// Once decide, connect and share are done, the project is set up and draws
// no steps, whatever the last run found.
func TestOverviewStepsEndWhenTheProjectIsSetUp(t *testing.T) {
	assert.Empty(t, screens.OverviewSteps(screens.OverviewStepState{Connected: true, Shared: true}))
	assert.Empty(t, screens.OverviewSteps(screens.OverviewStepState{Checked: true, Failing: 3, Connected: true, Shared: true}))
}
