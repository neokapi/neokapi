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

// Whoever read a rule read the terms that carry it out, where those say no more
// than the rule.
func TestDifference_StatedBy(t *testing.T) {
	ledger := func(subject string) admission.Difference {
		return admission.Difference{Key: admission.RuleKey{Kind: admission.RuleLedger, ID: "r"}, After: `{"subject":{"kind":"term",` + subject + `},"scope":{}}`}
	}
	term := func(before, after string) admission.Difference {
		return admission.Difference{Key: admission.RuleKey{Kind: admission.RuleTerm, ID: "c", Locale: "en", Text: "x"}, Before: before, After: after}
	}
	puts := func(text, rest string) admission.Difference {
		return term("", `[{"where":{"projects":["p"]},"text":"`+text+`","locale":"en",`+rest+`}]`)
	}
	avoid := ledger(`"term":{"term":"utilise","forms":["utilize"],"replacement":"use"}`)
	for _, tt := range []struct {
		name string
		rule admission.Difference
		d    admission.Difference
		want bool
	}{
		{"the word to avoid", avoid, puts("utilise", `"status":"forbidden"`), true},
		{"another form of it", avoid, puts("Utilize", `"status":"forbidden"`), true},
		{"the word to write", avoid, puts("use", `"status":"preferred"`), true},
		{"another word", avoid, puts("apply", `"status":"preferred"`), false},
		{"the word to avoid as one to write", avoid, puts("utilise", `"status":"preferred"`), false},
		{"the word to write as one to avoid", avoid, puts("use", `"status":"forbidden"`), false},
		{"a rival's name that the rule does not call one", avoid, puts("utilise", `"status":"forbidden","competitor":true`), false},
		{"a word that had a standing", avoid, term(`[{"text":"utilise","status":"preferred"}]`, `[{"where":{"projects":["p"]},"text":"utilise","locale":"en","status":"forbidden"}]`), false},
		{"a term that goes", avoid, term(`[{"text":"utilise","status":"forbidden"}]`, ""), false},
		{"a term of another project too", avoid, term("", `[{"where":{"projects":["p","q"]},"text":"utilise","locale":"en","status":"forbidden"}]`), false},
		{"a term of the whole workspace", avoid, term("", `[{"where":{"projects":["p"],"widened":true},"text":"utilise","locale":"en","status":"forbidden"}]`), false},
		{"a term that only reports", avoid, puts("utilise", `"status":"forbidden","advisory":true`), false},
		{"another language", ledger(`"term":{"term":"utilise"},"entry":{"locale":"nb"}`), puts("utilise", `"status":"forbidden"`), false},
		{"a word to write", ledger(`"term":{"replacement":"use"}`), puts("use", `"status":"preferred"`), true},
		{"a rule that goes", admission.Difference{Key: avoid.Key, Before: avoid.After}, puts("utilise", `"status":"forbidden"`), false},
		{"no rule", puts("utilise", `"status":"forbidden"`), puts("utilise", `"status":"forbidden"`), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.d.StatedBy(tt.rule, "p"))
		})
	}
}
