package rulesview

import (
	"cmp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextop"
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
// ones to add, of those that were shown, and with Exact that the rule has no other
// ones. The zero answer adds none and leaves the offer open. The forms that the
// author listed stay in the rule then: only an answer with Exact leaves one out.
type FormAnswer struct {
	Forms []profile.FormOffer
	Exact bool
}

// OfferedForms are the forms to ask about with the rule subject states, in a
// project written in language. used reports a form that the project's texts
// write, and may be nil. known are the words that the project has already. The forms
// that the rule has come first. A subject in another language than English gets none,
// and neither does a rule that avoids a name to keep or writes one.
func OfferedForms(subject optypes.Subject, language model.LocaleID, used func(form string) bool, known KnownWords) []profile.FormOffer {
	rule, ok := subject.Rule()
	if !ok || !inEnglish(subject, language) || slices.ContainsFunc(append(rule.AllForms(), rule.Replacement), known.isName) {
		return nil
	}
	return append(slices.Clone(rule.WordForms), profile.OfferForms(rule, used, known.isTaken)...)
}

// AsAsked is r as a question states it, in a project written in language, and
// reports whether that differs from the record. A suggested rule can list a word and
// a regular form of it as two words to avoid. The question then asks about the word
// and offers the form with it (profile.TermRule.WithListedForms). A correction has
// the two words a person wrote, and stays as it is, and so does a rule that somebody
// has decided about.
func AsAsked(r contextop.Record, language model.LocaleID) (contextop.Record, bool) {
	if r.Kind != contextop.KindObserve || r.Established || r.Subject.Kind != optypes.SubjectTerm || r.Subject.Term == nil || !inEnglish(r.Subject, language) {
		return r, false
	}
	rule, changed := r.Subject.Term.WithListedForms()
	if changed {
		r.Subject.Term = &rule
	}
	return r, changed
}

// AllAsAsked is AsAsked for each of records, which stay as they are.
func AllAsAsked(records []contextop.Record, language model.LocaleID) []contextop.Record {
	out := make([]contextop.Record, len(records))
	for i, r := range records {
		out[i], _ = AsAsked(r, language)
	}
	return out
}

// AsKept is r as a keep of it starts from: as its question states it, with the forms
// that again list, the records that say the same (Waiting.Others) and that the keep
// settles. It reports whether that differs from the record.
func AsKept(r contextop.Record, again []contextop.Record, language model.LocaleID) (contextop.Record, bool) {
	r, changed := AsAsked(r, language)
	if r.Subject.Kind != optypes.SubjectTerm || r.Subject.Term == nil {
		return r, changed
	}
	rule := *r.Subject.Term
	for _, other := range again {
		other, _ = AsAsked(other, language)
		if other.Subject.Kind != optypes.SubjectTerm || other.Subject.Term == nil {
			continue
		}
		for _, f := range other.Subject.Term.WordForms {
			if slices.Contains(rule.AllForms(), f.Word) && !slices.Contains(rule.Wordings(), f.Form) {
				rule.WordForms, changed = append(slices.Clip(rule.WordForms), f), true
			}
		}
	}
	r.Subject.Term = &rule
	return r, changed
}

// wordsAlone is subject without the other forms of its rule's words.
func wordsAlone(subject optypes.Subject) optypes.Subject {
	if subject.Kind != optypes.SubjectTerm || subject.Term == nil || len(subject.Term.WordForms) == 0 {
		return subject
	}
	rule := *subject.Term
	rule.WordForms = nil
	subject.Term = &rule
	return subject
}

// WithForms is subject with the forms a person accepted in its rule, beside the ones
// the rule has, and reports whether that changed it. With Exact, the rule has the
// accepted ones alone. A form that is none of the rule's words is left out, and so is
// one that was shown with another word to write (profile.AcceptForms).
func WithForms(subject optypes.Subject, language model.LocaleID, answer FormAnswer) (optypes.Subject, bool) {
	if subject.Kind != optypes.SubjectTerm || subject.Term == nil || !inEnglish(subject, language) || len(subject.Term.AllForms()) == 0 {
		return subject, false
	}
	rule, had := *subject.Term, subject.Term.WordForms
	rule.WordForms, rule.Exact = nil, false
	accepted := profile.AcceptForms(rule, answer.Forms)
	if !answer.Exact {
		for _, f := range had {
			if !slices.ContainsFunc(accepted, func(a profile.FormOffer) bool { return a.Form == f.Form }) {
				accepted = append(accepted, f)
			}
		}
		if len(accepted) == len(had) {
			return subject, false
		}
	}
	rule.WordForms, rule.Exact = accepted, answer.Exact || subject.Term.Exact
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
// write another one of them. Each form that a question offers is one of these.
// With none, nothing is offered.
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

// KnownWords are the English words that a project has already. The zero value has
// none.
type KnownWords struct {
	// taken are the words, in lower case, that are not offered as a form of
	// another one, and names are the names to keep, as they are written.
	taken, names map[string]bool
}

func (k KnownWords) isTaken(form string) bool { return k.taken[strings.ToLower(form)] }

func (k KnownWords) isName(word string) bool { return k.names[strings.TrimSpace(word)] }

// Known are the words of concepts with the forms they list, and the words that the
// questions avoid or write instead. concepts are the project's, or the ones among
// them with a word of WordsToLookUp.
func Known(concepts []termtypes.Concept, questions []Decision) KnownWords {
	known := KnownWords{taken: terms.EnglishWords(concepts), names: terms.EnglishNames(concepts)}
	for _, w := range questionWords(questions) {
		known.taken[strings.ToLower(w)] = true
	}
	return known
}

// WordsToLookUp are the words, in lower case, whose concepts determine which forms
// the questions offer: PossibleForms, and the words of the questions, since a
// name to keep gets no forms. Empty when no question can offer one.
func WordsToLookUp(questions []Decision, language model.LocaleID) []string {
	words := PossibleForms(questions, language)
	if len(words) == 0 {
		return nil
	}
	for _, w := range questionWords(questions) {
		words = append(words, strings.ToLower(w))
	}
	slices.Sort(words)
	return slices.Compact(words)
}

// questionWords are the words that the questions avoid or write instead.
func questionWords(questions []Decision) []string {
	var words []string
	add := func(subject optypes.Subject) {
		if rule, ok := subject.Rule(); ok {
			for _, w := range append(rule.AllForms(), rule.Replacement) {
				if w = strings.TrimSpace(w); w != "" {
					words = append(words, w)
				}
			}
		}
	}
	for _, d := range questions {
		add(d.Subject)
		for _, o := range d.Options {
			add(o.Subject)
		}
	}
	return words
}

// offered are the forms to ask about with an answer.
func (c Counter) offered(a answer) []profile.FormOffer {
	used := func(form string) bool {
		for range c.usesOf(a.scope, []string{form}, false) {
			return true
		}
		return false
	}
	return OfferedForms(a.subject, c.Language, used, c.Known)
}
