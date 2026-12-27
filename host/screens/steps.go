package screens

import "github.com/neokapi/neokapi/host/screens/screentypes"

// OverviewStepState is what OverviewSteps reads.
type OverviewStepState struct {
	// Awaiting counts the items awaiting a decision.
	Awaiting int
	// Decided reports a project somebody has decided something in: rules are in
	// force, or a suggestion was kept or dropped.
	Decided bool
	// Checked reports that somebody checked every file. A run an app starts by
	// itself is not one.
	Checked bool
	// Current reports that the last run over every file, whoever started it, ran
	// under the rules as they are, and Failing counts its findings that fail.
	Current bool
	Failing int
	// Connected reports an assistant connected to the project.
	Connected bool
	// Shared reports a recipe that shares the rules beyond this machine.
	Shared bool
}

// OverviewSteps lists the first project's steps with what each has left. A step
// is done when somebody has done it, or when the project shows that it was done
// before. A list with nothing in it is not a done step.
//
//   - decide: something is decided, and nothing waits for a decision.
//   - check: somebody has checked every file.
//   - fix: the decide and check steps were taken, and a run under the rules as
//     they are finds nothing that fails.
//   - connect: an assistant is connected.
//   - share: the recipe shares the rules beyond this machine.
//
// The list is empty when nothing waits for a decision and the project is
// connected and shared, so an established project draws none.
func OverviewSteps(s OverviewStepState) []screentypes.OverviewStepDTO {
	if s.Awaiting == 0 && s.Connected && s.Shared {
		return nil
	}
	fixed := s.Decided && s.Checked && s.Current && s.Failing == 0
	return []screentypes.OverviewStepDTO{
		{ID: screentypes.StepDecide, Done: s.Decided && s.Awaiting == 0, Count: s.Awaiting},
		{ID: screentypes.StepCheck, Done: s.Checked},
		{ID: screentypes.StepFix, Done: fixed, Count: s.Failing},
		{ID: screentypes.StepConnect, Done: s.Connected},
		{ID: screentypes.StepShare, Done: s.Shared},
	}
}
