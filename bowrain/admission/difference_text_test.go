package admission_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/bowrain/admission"
)

// A reader reads a ledger rule by what it says, never by its id. A term
// keeps its own text, and a removed rule is named from before.
func TestDifference_Text(t *testing.T) {
	const rule = `{"subject":{"kind":"term","term":{"term":"log in page","replacement":"login"}},"scope":{}}`
	ledger := admission.RuleKey{Kind: admission.RuleLedger, ID: "0waz1h7kgy"}
	assert.Equal(t, `"login", not "log in page"`, admission.Difference{Key: ledger, After: rule}.Text())
	assert.Equal(t, `"login", not "log in page"`, admission.Difference{Key: ledger, Before: rule}.Text())
	assert.Empty(t, admission.Difference{Key: ledger, After: "not json"}.Text())
	term := admission.RuleKey{Kind: admission.RuleTerm, ID: "c1", Text: "dashbord"}
	assert.Equal(t, "dashbord", admission.Difference{Key: term, After: "{}"}.Text())
}
