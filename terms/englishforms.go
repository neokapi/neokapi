package terms

import (
	"slices"
	"strings"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
)

// UnlistedForms is an English term with other forms that it does not list and that
// are of use to a check or a fix.
type UnlistedForms struct {
	ConceptID string
	Locale    model.LocaleID
	Term      string
	// Forms are the regular forms to list, as profile.OfferForms gives them with no
	// text to read. A word to avoid has all of them, and so has the word to write in
	// its place, since a fix writes "guests" for "clients". Any other term has those
	// of Missed.
	Forms []string
	// Missed are those of Forms that a check does not find: each form of a word to
	// avoid, which is found as it is listed, and one such as "companies" for a term
	// whose translation is required, which is found with the endings of
	// check.EnglishInflections.
	Missed []string
	// Irregular marks a term with a plural that its spelling does not give
	// ("child"). Forms does not have it.
	Irregular bool
}

// rejected reports whether a check reports each use of the term.
func rejected(t termtypes.Term) bool {
	return t.Status == model.TermForbidden || t.Status == model.TermDeprecated
}

// UnlistedEnglishForms are the English terms of concepts that list no form and
// have others, in concept order. A term marked Exact is left out, since its list
// is complete, and so are a proposed term, a name (a do-not-translate concept or a
// competitor) and a form that is a word of its own already (EnglishWords).
func UnlistedEnglishForms(concepts []termtypes.Concept) []UnlistedForms {
	words := EnglishWords(concepts)
	taken := func(form string) bool { return words[strings.ToLower(form)] }
	var out []UnlistedForms
	for _, c := range concepts {
		if c.DoNotTranslate {
			continue
		}
		replaces := map[string]bool{}
		for _, t := range c.Terms {
			if BaseLanguage(t.Locale) == "en" && (rejected(t) || t.CompetitorTerm) {
				replaces[Replacement(c, t)] = true
			}
		}
		for _, t := range c.Terms {
			if BaseLanguage(t.Locale) != "en" || t.Exact || t.CompetitorTerm || t.Status == model.TermProposed ||
				len(NormalizeForms(t.Text, t.Forms)) > 0 {
				continue
			}
			u := UnlistedForms{ConceptID: c.ID, Locale: t.Locale, Term: t.Text, Irregular: check.IrregularPlural(t.Text)}
			avoided := rejected(t)
			found := check.EnglishInflections(t.Text)
			for _, f := range profile.OfferForms(profile.TermRule{Term: t.Text}, nil, taken) {
				missed := avoided || !slices.Contains(found, f.Form)
				if missed {
					u.Missed = append(u.Missed, f.Form)
				}
				if missed || replaces[t.Text] {
					u.Forms = append(u.Forms, f.Form)
				}
			}
			if len(u.Forms) > 0 || u.Irregular {
				out = append(out, u)
			}
		}
	}
	return out
}

// isKeptName reports whether t is a name to keep: a term of a do-not-translate
// concept that a text may use.
func isKeptName(c termtypes.Concept, t termtypes.Term) bool {
	return c.DoNotTranslate && !rejected(t) && !t.CompetitorTerm
}

// EnglishNames are the English names to keep among the terms of concepts, as they
// are written, with the forms they list.
func EnglishNames(concepts []termtypes.Concept) map[string]bool {
	names := map[string]bool{}
	for _, c := range concepts {
		for _, t := range c.Terms {
			if BaseLanguage(t.Locale) != "en" || !isKeptName(c, t) {
				continue
			}
			for _, w := range t.Surfaces() {
				names[w] = true
			}
		}
	}
	return names
}

// EnglishWords are the English terms of concepts and the forms they list, in
// lower case.
func EnglishWords(concepts []termtypes.Concept) map[string]bool {
	words := map[string]bool{}
	for _, c := range concepts {
		for _, t := range c.Terms {
			if BaseLanguage(t.Locale) != "en" {
				continue
			}
			for _, w := range t.Surfaces() {
				words[strings.ToLower(w)] = true
			}
		}
	}
	return words
}
