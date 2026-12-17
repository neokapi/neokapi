package venue

import "github.com/neokapi/neokapi/core/model"

// PropertyRedraftOnContractChange is the project property that says what
// happens to AI translations made with an older prompt contract once the
// venue translates under a newer one. A person who manages the project sets
// it on the platform; a connected `kapi up` reads it for its local runs.
const PropertyRedraftOnContractChange = "redraft_on_contract_change"

// RedraftPolicy is a value of PropertyRedraftOnContractChange.
type RedraftPolicy string

const (
	// RedraftNever keeps them, and nothing asks.
	RedraftNever RedraftPolicy = "never"
	// RedraftAsk reports them with the cost of translating them again, and a
	// person who manages the project decides.
	RedraftAsk RedraftPolicy = "ask"
	// RedraftAlways translates them again on the stream's next run.
	RedraftAlways RedraftPolicy = "always"
)

// ParseRedraftPolicy reads a property value. An empty value is RedraftAsk,
// the default; ok is false for any value that is not a policy.
func ParseRedraftPolicy(v string) (p RedraftPolicy, ok bool) {
	switch RedraftPolicy(v) {
	case "":
		return RedraftAsk, true
	case RedraftNever, RedraftAsk, RedraftAlways:
		return RedraftPolicy(v), true
	}
	return "", false
}

// EditionPromptContract is the prompt contract an edition was made under,
// and whether it is an AI translation a model wrote that no person has
// decided yet: the only kind a newer contract offers for translating again.
// An AI translation recorded before contracts were stamped was made under
// contract 1.
func EditionPromptContract(e model.Edition) (contract int, ok bool) {
	if e.Origin.Kind != model.OriginAI || e.Status != model.Status(model.TargetStatusDraft) {
		return 0, false
	}
	if e.Origin.PromptContract == 0 {
		return 1, true
	}
	return e.Origin.PromptContract, true
}
