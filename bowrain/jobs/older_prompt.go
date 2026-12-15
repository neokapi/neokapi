package jobs

import (
	"strconv"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// PromptContract is the prompt contract the server translates under: the
// one the translate tools stamp on what they make.
func PromptContract() int { return tools.PromptContract() }

// PropertyRetranslatedThrough is the project property a person who manages
// the project sets by asking to translate again the AI translations made with
// an older prompt: the prompt contract they asked it under. It answers for
// that contract only, so a later contract asks again.
const PropertyRetranslatedThrough = "redraft_on_contract_change_retranslated"

// OlderPromptRedraftBelow is the prompt contract below which an AI
// translation a model wrote in the project is owed a new draft:
// PromptContract when the project translates them again, by its
// policy (venue.RedraftAlways) or because a person asked under the current
// contract, and 0 when it keeps them.
func OlderPromptRedraftBelow(props map[string]string) int {
	policy, _ := venue.ParseRedraftPolicy(props[venue.PropertyRedraftOnContractChange])
	switch {
	case policy == venue.RedraftAlways:
		return PromptContract()
	case policy == venue.RedraftNever:
		return 0
	case props[PropertyRetranslatedThrough] == strconv.Itoa(PromptContract()):
		return PromptContract()
	}
	return 0
}

// madeWithOlderPrompt reports whether the block's target in the locale is an
// AI translation a model wrote, not yet decided, made under a contract below
// below. A below of 0 owes nothing.
func madeWithOlderPrompt(b *model.Block, locale model.LocaleID, below int) bool {
	if below == 0 || b == nil {
		return false
	}
	e, ok := b.TargetEdition(locale)
	if !ok {
		return false
	}
	contract, ok := venue.EditionPromptContract(e)
	return ok && contract < below
}
