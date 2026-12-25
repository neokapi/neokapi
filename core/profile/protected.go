package profile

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
