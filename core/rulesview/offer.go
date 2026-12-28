package rulesview

import (
	"cmp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The other forms of a word, asked about with its rule.
//
// A check finds only the forms a rule lists, so a rule on "client" passes "Two
// clients". A question therefore shows the regular forms the rule leaves out,
// each with the matching form of the word to write. A person keeps the rule with
// them, leaves some out, or keeps the word alone.
//
// A screen sends the forms it showed back with the answer, and a rule gets no
// other one. `kapi rules --keep <id>` has no screen before it: its answer is the
// forms offered at that moment, which can differ from a list printed earlier when
// the texts or the terms changed since. The command prints the forms it added.

// Offer is the forms a question offers with a rule, and what keeping the rule
// with all of them does. The question's own consequence is for the words alone.
type Offer struct {
	Forms       []profile.FormOffer `json:"forms"`
	Consequence string              `json:"consequence"`
	Reported    Reported            `json:"reported"`
}

// String lists the forms as a line shows them: "clients → guests, client
// portals → guest portals".
func (o *Offer) String() string {
	if o == nil {
		return ""
	}
	return FormList(o.Forms)
}

// FormList lists forms with what to write in their place.
func FormList(forms []profile.FormOffer) string {
	shown := make([]string, len(forms))
	for i, f := range forms {
		shown[i] = f.String()
	}
	return strings.Join(shown, ", ")
}

// FormAnswer is what a person decided about the forms offered with a rule: the
// ones to add, of those that were shown, and with Exact that no more are to be
// offered. The zero answer keeps the words alone and leaves the offer open.
type FormAnswer struct {
	Forms []profile.FormOffer
	Exact bool
}

// OfferedForms are the forms to ask about with the rule subject states, in a
// project written in language. used reports a form that the project's texts
// write, and taken one that is not offered (TakenForms); either may be nil. A
// subject in another language than English gets none.
func OfferedForms(subject optypes.Subject, language model.LocaleID, used, taken func(form string) bool) []profile.FormOffer {
	rule, ok := subject.Rule()
	if !ok || !inEnglish(subject, language) {
		return nil
	}
	return profile.OfferForms(rule, used, taken)
}

// WithForms is subject with the forms a person accepted in its rule, and reports
// whether that changed it. A form that is none of the rule's words is left out, and so is
// one that was shown with another word to write (profile.AcceptForms).
func WithForms(subject optypes.Subject, language model.LocaleID, answer FormAnswer) (optypes.Subject, bool) {
	if subject.Kind != optypes.SubjectTerm || subject.Term == nil || !inEnglish(subject, language) || len(subject.Term.AllForms()) == 0 {
		return subject, false
	}
	accepted := profile.AcceptForms(*subject.Term, answer.Forms)
	if len(accepted) == 0 && !answer.Exact {
		return subject, false
	}
	rule := *subject.Term
	rule.WordForms, rule.Exact = accepted, answer.Exact
	subject.Term = &rule
	return subject, true
}

// inEnglish reports whether the rule subject states is about an English word, in
// a project written in language.
func inEnglish(subject optypes.Subject, language model.LocaleID) bool {
	return terms.BaseLanguage(cmp.Or(subject.Language(), language)) == "en"
}

// PossibleForms are the regular forms, in lower case, of the English words in the
// questions: the words to avoid and the one to write, since a person can decide to
// write another one of them. Each form that a question offers is one of these, so
// they are the words to look up in the project's terms (TakenForms). With none,
// nothing is offered.
func PossibleForms(questions []Decision, language model.LocaleID) []string {
	var forms []string
	add := func(subject optypes.Subject) {
		rule, ok := subject.Rule()
		if !ok || !inEnglish(subject, language) {
			return
		}
		for _, w := range append(rule.AllForms(), rule.Replacement) {
			for _, f := range check.RegularForms(w) {
				forms = append(forms, strings.ToLower(f.Form))
			}
		}
	}
	for _, d := range questions {
		add(d.Subject)
		for _, o := range d.Options {
			add(o.Subject)
		}
	}
	slices.Sort(forms)
	return slices.Compact(forms)
}

// TakenForms reports the English forms that are words already, and so are not
// offered as a form of another one: each term of concepts and each of its forms,
// and each word that a question avoids or writes instead. concepts are the
// project's, or the ones among them with a word of PossibleForms.
func TakenForms(concepts []termtypes.Concept, questions []Decision) func(form string) bool {
	taken := terms.EnglishWords(concepts)
	add := func(subject optypes.Subject) {
		if rule, ok := subject.Rule(); ok {
			for _, w := range append(rule.AllForms(), rule.Replacement) {
				taken[strings.ToLower(strings.TrimSpace(w))] = true
			}
		}
	}
	for _, d := range questions {
		add(d.Subject)
		for _, o := range d.Options {
			add(o.Subject)
		}
	}
	return func(form string) bool { return taken[strings.ToLower(form)] }
}

// offered are the forms to ask about with an answer.
func (c Counter) offered(a answer) []profile.FormOffer {
	used := func(form string) bool {
		for range c.usesOf(a.scope, []string{form}, false) {
			return true
		}
		return false
	}
	return OfferedForms(a.subject, c.Language, used, c.Taken)
}
