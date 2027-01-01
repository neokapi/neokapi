package billing

import (
	"time"

	"github.com/neokapi/neokapi/bowrain/apierror"
)

// MemberLimitError is the answer for a person too many for a plan. Its text is the
// sentence for the person who reads it.
type MemberLimitError struct {
	Plan Plan
	// Max is how many people can be in the workspace, and Members how many are.
	Max, Members int
	// From is the day on which the plan starts, when it is planned, and nil otherwise.
	From *time.Time
	// Choosing is true for an owner who wants the plan.
	Choosing bool
}

// Error implements error.
func (e *MemberLimitError) Error() string {
	return apierror.MessageFor(apierror.CodeMemberLimit, e.Details())
}

// Details is what the answer of an API has beside the code and the sentence.
func (e *MemberLimitError) Details() map[string]any {
	details := map[string]any{"plan": e.Plan.Spec().Name, "max_members": e.Max, "members": e.Members}
	if e.From != nil {
		details["from"] = e.From.UTC()
	}
	if e.Choosing {
		details["choosing"] = true
	}
	return details
}

// MemberLimit returns the limit on the members of a workspace with this billing record,
// without their number, or nil when there is none. The lower of the present plan and the
// planned one counts.
func (s *Subscription) MemberLimit() *MemberLimitError {
	var limit *MemberLimitError
	if most := s.Plan.Spec().MaxMembers; most != Unlimited {
		limit = &MemberLimitError{Plan: s.Plan, Max: most}
	}
	if s.PlannedPlan != "" {
		most := s.PlannedPlan.Spec().MaxMembers
		if most != Unlimited && (limit == nil || most < limit.Max) {
			limit = &MemberLimitError{Plan: s.PlannedPlan, Max: most, From: &s.CurrentPeriodEnd}
		}
	}
	return limit
}
