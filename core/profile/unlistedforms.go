package profile

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
)

// UnlistedForms finds the forms that no rule lists, in the parse of an English
// text: "clients" for a rule on "client". What it finds only reports, because a
// parser makes mistakes and is not on every computer. A rule fails a check only
// on the words it lists.
type UnlistedForms struct {
	search *check.ParsedForms
	// words has the rule of each phrase of the search.
	words []unlistedWord
}

// unlistedWord is a word to avoid with its rule.
type unlistedWord struct {
	rule TermRule
	from string
	word string
	// listed has the wordings of the rule and what it asks for, in lower case.
	listed map[string]bool
	// use marks a wording that the rule asks for and that has the word in it, such
	// as "shopping cart" for "cart". Its forms are no use of the word.
	use bool
}

// NewUnlistedForms returns the search for the words of the rule sets, or nil when
// there is nothing to look for. The rules are in English. A rule marked Exact, the
// name of a product or a competitor, and a suggested rule are left out, as in
// OfferForms.
func NewUnlistedForms(sets []TermRuleSet) *UnlistedForms {
	x := &UnlistedForms{}
	var phrases []string
	for _, set := range sets {
		if set.Suggested {
			continue
		}
		for _, rule := range set.Rules {
			if strings.TrimSpace(rule.Term) == "" || rule.Exact || rule.DoNotTranslate || rule.Competitor || rule.MatchesCase() {
				continue
			}
			words := []string{strings.TrimSpace(rule.Term)}
			if set.OtherWords {
				words = rule.AllForms()
			}
			listed := map[string]bool{}
			var uses []string
			for _, wording := range slices.Concat(rule.Wordings(), rule.Preferred(), rule.ReplacementForms) {
				listed[formKey(wording)] = true
			}
			for _, r := range rule.Renderings() {
				uses = append(uses, r.Text)
				for _, form := range r.Forms {
					listed[formKey(form)] = true
				}
			}
			for _, word := range words {
				phrases = append(phrases, word)
				x.words = append(x.words, unlistedWord{rule: rule, from: set.From, word: word, listed: listed})
				for _, use := range uses {
					if len(check.FindTerm(use, word)) > 0 {
						phrases = append(phrases, use)
						x.words = append(x.words, unlistedWord{word: word, use: true})
					}
				}
			}
		}
	}
	if len(phrases) == 0 {
		return nil
	}
	x.search = check.NewParsedForms(phrases)
	return x
}

// CanOccur reports whether the text can have an unlisted form. Any other text
// needs no parse. A nil search finds none.
func (x *UnlistedForms) CanOccur(t *check.GrammarText) bool {
	return x != nil && slices.ContainsFunc(x.search.Candidates(t), func(f check.ParsedForm) bool {
		w := x.words[f.Phrase]
		return !w.use && !w.listed[formKey(t.Text[f.Start:f.End])]
	})
}

// Findings returns the unlisted forms in one text, in its order. runs are those
// that the text was built from, and the words fit the text
// ([check.GrammarText.Check]).
func (x *UnlistedForms) Findings(t *check.GrammarText, runs []model.Run, words []check.GrammarWord) []check.Finding {
	if x == nil {
		return nil
	}
	found := x.search.Find(t, words)
	if len(found) == 0 {
		return nil
	}
	scoped := NewScopedText(model.RunsText(runs), runs)
	var out []check.Finding
	seen := map[[2]int]bool{}
	for _, f := range found {
		w, form := x.words[f.Phrase], formKey(t.Text[f.Start:f.End])
		at := [2]int{f.Start, f.End}
		if w.use || w.listed[form] || seen[at] || x.used(found, f) || check.InURL(t.Text, f.Start, f.End) {
			continue
		}
		if pos := check.ComparedPartOfSpeech(w.rule.PartOfSpeech); pos != "" && !f.HasPartOfSpeech(pos) {
			continue
		}
		anchor := t.Range(f.Start, f.End)
		if start, _ := anchor.ByteSpan(runs); !scoped.Applies(w.rule.Scope, start) {
			continue
		}
		seen[at] = true
		out = append(out, w.finding(t.Text[f.Start:f.End], form, anchor, f.Ending))
	}
	return out
}

// used reports whether a form is in a wording that its rule asks for.
func (x *UnlistedForms) used(found []check.ParsedForm, f check.ParsedForm) bool {
	return slices.ContainsFunc(found, func(o check.ParsedForm) bool {
		w := x.words[o.Phrase]
		return w.use && w.word == x.words[f.Phrase].word && o.Start <= f.Start && f.End <= o.End
	})
}

// formKey is a wording in lower case, with one space between its words.
func formKey(wording string) string {
	return strings.Join(strings.Fields(strings.ToLower(wording)), " ")
}

func (w unlistedWord) finding(words, form string, at model.Anchor, ending check.EnglishEnding) check.Finding {
	f := check.Finding{
		Category: check.CategoryUnlistedForm,
		Message:  fmt.Sprintf("%q is an unlisted form of %q", strings.Join(strings.Fields(words), " "), w.word),
		Position: at, OriginalText: words,
		Metadata: map[string]string{"term": w.word, "form": form},
	}
	add := fmt.Sprintf("add %q to the forms of the rule so that every check finds it", form)
	switch write := w.write(ending); {
	case write != "":
		f.Suggestion = fmt.Sprintf("Use %q instead, and %s", write, add)
	case w.rule.Replacement != "":
		f.Suggestion = fmt.Sprintf("Use the matching form of %q instead, and %s", w.rule.Replacement, add)
	default:
		f.Suggestion = strings.ToUpper(add[:1]) + add[1:]
	}
	if w.rule.ConceptID != "" {
		f.Metadata["concept_id"] = w.rule.ConceptID
	}
	if w.from != "" {
		f.Metadata["from"] = w.from
	}
	return f
}

// write is the form of the replacement with a regular ending, or empty when the
// spelling does not give it.
func (w unlistedWord) write(ending check.EnglishEnding) string {
	if ending == "" {
		return ""
	}
	for _, f := range check.RegularForms(w.rule.Replacement) {
		if f.Ending == ending {
			return f.Form
		}
	}
	return ""
}
