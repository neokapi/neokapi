package screentypes

// The step ids, in the order the first project takes them. They match the
// steps of "Your first project" in the kapi docs.
const (
	StepDecide  = "decide"
	StepCheck   = "check"
	StepFix     = "fix"
	StepConnect = "connect"
	StepShare   = "share"
)

// OverviewStepDTO is one step of a first project: what it is, whether it is done,
// and the count that says how much of it is left.
type OverviewStepDTO struct {
	ID   string `json:"id"`
	Done bool   `json:"done"`
	// Count is what is left: the items awaiting a decision for decide, the
	// failing findings for fix. Zero for a step that counts nothing.
	Count int `json:"count,omitempty"`
}
