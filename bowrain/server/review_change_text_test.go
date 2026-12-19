package server

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/bowrain/admission"
)

// A reviewer reads a ledger rule by what it states, never by its id. A
// term keeps its own text, and a removed rule is named from before.
func TestChangeText(t *testing.T) {
	const rule = `{"subject":{"kind":"term","term":{"term":"log in page","replacement":"login"}},"scope":{}}`
	ledger := admission.RuleKey{Kind: admission.RuleLedger, ID: "0waz1h7kgy"}
	assert.Contains(t, changeText(admission.Difference{Key: ledger, After: rule}), "login")
	assert.Contains(t, changeText(admission.Difference{Key: ledger, Before: rule}), "log in page")
	assert.Empty(t, changeText(admission.Difference{Key: ledger, After: "not json"}))
	term := admission.RuleKey{Kind: admission.RuleTerm, ID: "c1", Text: "dashbord"}
	assert.Equal(t, "dashbord", changeText(admission.Difference{Key: term, After: "{}"}))
}
