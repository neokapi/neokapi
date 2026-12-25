package tools

// TargetSameAsSourceCategory is the category of the rule check's finding that a
// translation is its source's text.
const TargetSameAsSourceCategory = "target-same-as-source"

// ruleCheckFailing are the categories of the rule check that fail a
// translation: it lost or gained a placeholder or a tag, breaks a required
// pattern, is empty, or is its source's text. The others, such as whitespace,
// a doubled word or a length ratio, report.
var ruleCheckFailing = map[string]bool{
	"empty-target":                  true,
	"pattern-mismatch":              true,
	"placeholder":                   true,
	"missing-code":                  true,
	"extra-code":                    true,
	"code-order":                    true,
	"non-deletable-span-missing":    true,
	"non-cloneable-span-duplicated": true,
	TargetSameAsSourceCategory:      true,
}

// RuleCheckFails reports whether a finding of the rule check in this category
// fails the translation it was found on. `kapi check`, the loop and a venue ask
// it, so a translation that fails in one fails in all.
//
// Two things answer for a translation that is its source's text, and a caller
// leaves the finding out when either does: the project's terms keep the text
// (profile.ProtectedTerms), or a person approved the pair.
func RuleCheckFails(category string) bool { return ruleCheckFailing[category] }
