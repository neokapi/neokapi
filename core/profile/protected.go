package profile

import "strings"

// KeepsName reports whether the rule lists a name to keep rather than a word
// to avoid: it is marked do-not-translate and has no word to write instead. A
// text may use such a name, and the check of a translation looks for it
// (ProtectedTerms). A competitor's name stays a word to avoid with the marking.
func (r TermRule) KeepsName() bool {
	return r.DoNotTranslate && !r.Competitor &&
		strings.TrimSpace(r.Term) != "" && strings.TrimSpace(r.Replacement) == ""
}

// ProtectedTerms names the terms that must survive translation verbatim at a
// point, from the term rules resolved there: a rule marked do-not-translate,
// which a terms-store concept marked DoNotTranslate yields, and a rule whose
// required rendering is the term itself. Every surface that checks a
// translation for protected terms reads them here.
func ProtectedTerms(rules []TermRule) []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range rules {
		if r.Term == "" || seen[r.Term] {
			continue
		}
		if r.DoNotTranslate || r.Term == r.Replacement {
			seen[r.Term] = true
			out = append(out, r.Term)
		}
	}
	return out
}
