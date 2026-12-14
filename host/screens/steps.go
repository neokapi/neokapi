package screens

import "github.com/neokapi/neokapi/host/screens/screentypes"

// OverviewStepState is what OverviewSteps reads.
type OverviewStepState struct {
	// Awaiting counts the items awaiting a decision.
	Awaiting int
	// Checked reports a checks run over the whole project, and Failing the
	// findings of that run that fail.
	Checked bool
	Failing int
	// Connected reports an assistant connected to the project.
	Connected bool
	// Shared reports a recipe that shares the rules beyond this machine.
	Shared bool
}

// OverviewSteps lists the first project's steps with what each has left. Decide,
// connect and share stay done once done; check and fix follow each run. The
// list is empty when the three that stay done are done, so an established
// project draws none.
func OverviewSteps(s OverviewStepState) []screentypes.OverviewStepDTO {
	decided := s.Awaiting == 0
	if decided && s.Connected && s.Shared {
		return nil
	}
	return []screentypes.OverviewStepDTO{
		{ID: screentypes.StepDecide, Done: decided, Count: s.Awaiting},
		{ID: screentypes.StepCheck, Done: s.Checked},
		{ID: screentypes.StepFix, Done: s.Checked && s.Failing == 0, Count: s.Failing},
		{ID: screentypes.StepConnect, Done: s.Connected},
		{ID: screentypes.StepShare, Done: s.Shared},
	}
}
