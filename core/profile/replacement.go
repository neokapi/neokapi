package profile

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/check"
)

// ReplacementFor is what to write in place of matched, words of a text the
// rule matched, or "" when the rule does not give it.
//
// The term itself, and another spelling of the term or of the replacement
// ("Quick Cast" for "QuickCast"), take the replacement. A declared form takes
// the form of the replacement with the same ending, "guests" for "clients", and
// only one that ReplacementForms lists: a form nobody has listed is a guess,
// and the replacement itself in its place is a wrong word ("Guest book online"
// for "Clients book online"). A person edits such a place.
//
// Words in WordForms take the replacement beside them.
func (r TermRule) ReplacementFor(matched string) string {
	replacement := strings.TrimSpace(r.Replacement)
	if replacement == "" {
		return ""
	}
	if form, ok := r.wordForm(matched); ok {
		return form.Replacement
	}
	// The matcher that found the words also tells the term from its forms, so
	// a term matched across a line break or in another case is the term. A form
	// that contains the term ("client base") is a form.
	if hits := check.FindTermForms(matched, []string{r.Term}); len(hits) == 1 && hits[0] == [2]int{0, len(matched)} {
		return replacement
	}
	switch SpellingKey(matched) {
	case SpellingKey(r.Term), SpellingKey(replacement):
		return replacement
	}
	want := endingOf(r.Term, matched)
	found := ""
	for _, form := range r.ReplacementForms {
		form = strings.TrimSpace(form)
		if form == "" || endingOf(replacement, form) != want {
			continue
		}
		if found != "" && !strings.EqualFold(found, form) {
			return ""
		}
		found = form
	}
	return found
}

// SpellingKey folds a form to compare spellings: lower case, with spaces,
// hyphens, underscores and dots taken out.
func SpellingKey(form string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(form) {
		switch r {
		case ' ', '-', '_', '.', '\u00a0':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// endingOf is the change that turns word into form: what form drops from the
// end of word and what it adds. The regular English endings are named as one
// ending whichever way they are spelled, so "companies" has the ending of
// "firms" and "commenced" the ending of "started".
func endingOf(word, form string) string {
	word, form = strings.ToLower(strings.TrimSpace(word)), strings.ToLower(form)
	n := 0
	for n < len(word) && n < len(form) {
		w, size := utf8.DecodeRuneInString(word[n:])
		if f, _ := utf8.DecodeRuneInString(form[n:]); f != w {
			break
		}
		n += size
	}
	drops, adds := word[n:], form[n:]
	last, _ := utf8.DecodeLastRuneInString(word)
	doubled, _ := utf8.DecodeRuneInString(adds)
	if drops == "" && doubled == last && unicode.IsLetter(last) {
		// "stopped" and "stopping" repeat the last letter of "stop".
		switch rest := adds[utf8.RuneLen(doubled):]; rest {
		case "ed", "ing":
			adds = rest
		}
	}
	switch {
	case drops == "" && (adds == "s" || adds == "es"), drops == "y" && adds == "ies":
		return "s"
	case drops == "" && (adds == "ed" || adds == "d" && last == 'e'), drops == "y" && adds == "ied":
		return "ed"
	case (drops == "" || drops == "e") && adds == "ing":
		return "ing"
	}
	return drops + "|" + adds
}
