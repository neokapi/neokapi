package profile

import (
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/check"
)

// FormOffer is a form of a word to avoid that a person can add to its rule,
// with the matching form of the word to use: "clients" with "guests". A check
// finds only the forms a rule lists, so without the offer a rule on "client"
// passes "Two clients".
type FormOffer struct {
	// Word is the word to avoid that Form is a form of: the rule's term, or one
	// of the other words the rule avoids.
	Word string `json:"word"`
	Form string `json:"form"`
	// Replacement is what to write in its place. Empty when the rule has no word
	// to use instead, or when the spelling does not give the form of that word
	// ("purchased" for a rule that writes "buy").
	Replacement string `json:"replacement,omitempty"`
}

// String is the offer as a list shows it: "clients → guests", or the form alone
// when there is nothing to write in its place.
func (o FormOffer) String() string {
	if o.Replacement == "" {
		return o.Form
	}
	return o.Form + " → " + o.Replacement
}

// OfferForms returns the regular English forms that the rule does not list, in
// the order of the words of the rule and then -s, -ed and -ing. It is for a rule
// in English: the caller knows the language of the rule.
//
// The spelling alone gives the offer, with no model, so the result is the same
// on every computer. It is an offer to a person and never a part of a rule on
// its own. used reports whether a form is in the project's texts. A form that is
// not likely ("cliented", check.RegularForm) is offered only when it is there,
// and -ed and -ing together when one of the two is. With a nil used, only the
// likely forms are offered. taken, when set, reports a form that is a word of
// another rule already, which is not offered again.
//
// A rule that matches its own casing (MatchesCase), a do-not-translate rule and
// the name of a competitor are about a name, and a name gets no offer. A rule
// marked Exact gets none either.
func OfferForms(rule TermRule, used, taken func(form string) bool) []FormOffer {
	if rule.Exact || rule.DoNotTranslate || rule.Competitor || rule.MatchesCase() {
		return nil
	}
	replacement := strings.TrimSpace(rule.Replacement)
	listed := map[string]bool{strings.ToLower(replacement): true}
	for _, forms := range [][]string{rule.Wordings(), rule.ReplacementForms} {
		for _, form := range forms {
			listed[strings.ToLower(strings.TrimSpace(form))] = true
		}
	}
	write := map[check.EnglishEnding]string{}
	for _, f := range check.RegularForms(replacement) {
		write[f.Ending] = f.Form
	}
	var offers []FormOffer
	for _, word := range rule.AllForms() {
		forms := check.RegularForms(word)
		verb := false
		for _, f := range forms {
			verb = verb || f.Ending != check.EndingS && used != nil && used(f.Form)
		}
		for _, f := range forms {
			inUse := verb
			if f.Ending == check.EndingS {
				inUse = !f.Likely && used != nil && used(f.Form)
			}
			if listed[f.Form] || !f.Likely && !inUse || taken != nil && taken(f.Form) {
				continue
			}
			listed[f.Form] = true
			offers = append(offers, FormOffer{Word: word, Form: f.Form, Replacement: write[f.Ending]})
		}
	}
	return offers
}

// WithListedForms is the rule with each listed word that is a regular English form
// of another one in WordForms, and reports whether that changed it. An author writes
// such a list when a text has both: "guest", not "client" and not "clients". Each
// word of a rule takes the same replacement, so the rule would write "guest" for
// "clients" too. As a form of "client", the word has a replacement of its own,
// "guests", or none where the spelling gives none.
//
// A plural that is listed without its singular becomes a form of the singular, for
// the same reason. When the word to use is a plural itself, a plural stays as it is:
// "guests" is right for "clients". It is for a rule in English that nobody has
// decided about. A rule that gets no offer stays as it is, and no listed word is
// left out.
func (r TermRule) WithListedForms() (TermRule, bool) {
	replacement := strings.TrimSpace(r.Replacement)
	if replacement == "" || r.Exact || r.DoNotTranslate || r.Competitor || r.MatchesCase() || len(r.WordForms) > 0 {
		return r, false
	}
	toPlural := check.Singular(replacement) != ""
	hasPlural := slices.ContainsFunc(check.RegularForms(replacement), func(f check.RegularForm) bool { return f.Ending == check.EndingS })
	listed := r.AllForms()
	isForm := func(word string) bool {
		return slices.ContainsFunc(listed, func(other string) bool {
			ending, ok := check.RegularEnding(other, word)
			return ok && (ending != check.EndingS || !toPlural)
		})
	}
	var words []string
	for _, word := range listed {
		if isForm(word) {
			continue
		}
		if one := check.Singular(word); hasPlural && one != "" && one != replacement {
			word = one
		}
		if !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	if len(words) == 0 || slices.Equal(words, listed) {
		return r, false
	}
	r.Term, r.Forms = words[0], words[1:]
	for _, o := range OfferForms(r, func(string) bool { return true }, nil) {
		if slices.Contains(listed, o.Form) {
			r.WordForms = append(r.WordForms, o)
		}
	}
	covered := append(r.Wordings(), replacement)
	for _, word := range listed {
		if !slices.Contains(covered, word) {
			r.Forms = append(r.Forms, word)
		}
	}
	return r, true
}

// AcceptForms returns the forms of chosen that belong to the rule: each one a
// regular form of one of its words, with the replacement that the rule gives it.
// chosen is what a person accepted in a list a client showed. A form that the
// rule would not offer is left out, and so is one that was shown with another
// replacement, since the person saw something else than the rule has now.
func AcceptForms(rule TermRule, chosen []FormOffer) []FormOffer {
	if len(chosen) == 0 {
		return nil
	}
	possible := OfferForms(rule, func(string) bool { return true }, nil)
	return slices.DeleteFunc(possible, func(o FormOffer) bool { return !slices.Contains(chosen, o) })
}

// WithReplacement is the rule with another word to use: its WordForms get the
// matching forms of that word.
func (r TermRule) WithReplacement(replacement string) TermRule {
	r.Replacement = replacement
	if len(r.WordForms) == 0 {
		return r
	}
	bare := r
	bare.WordForms, bare.Exact = nil, false
	possible := OfferForms(bare, func(string) bool { return true }, nil)
	forms := make([]FormOffer, len(r.WordForms))
	for i, f := range r.WordForms {
		f.Replacement = ""
		for _, o := range possible {
			if o.Word == f.Word && o.Form == f.Form {
				f.Replacement = o.Replacement
			}
		}
		forms[i] = f
	}
	r.WordForms = forms
	return r
}

// wordForm finds matched, words of a text, among the accepted forms.
func (r TermRule) wordForm(matched string) (FormOffer, bool) {
	for _, f := range r.WordForms {
		if hits := check.FindTermForms(matched, []string{f.Form}); len(hits) == 1 && hits[0] == [2]int{0, len(matched)} {
			return f, true
		}
	}
	return FormOffer{}, false
}
