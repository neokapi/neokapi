package check

import (
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// A rule on a word finds the forms it lists (TermFormsMatch), and a form that
// nobody listed is not found. For English, the regular forms follow from the
// spelling, so kapi can offer them to the person who makes the rule. The person
// decides, because a noun and a verb, or a word and a name, can have the same spelling.

// EnglishEnding is one of the regular endings of an English word.
type EnglishEnding string

// The endings that RegularForms spells.
const (
	EndingS   EnglishEnding = "s"
	EndingEd  EnglishEnding = "ed"
	EndingIng EnglishEnding = "ing"
)

// RegularForm is one regular form of an English word.
type RegularForm struct {
	Ending EnglishEnding
	Form   string
	// Likely marks a form that people use, as far as the spelling shows: the
	// ending -s of any word, and -ed and -ing of a word that is spelled as a verb
	// ("utilize"). Every word has the other forms by rule, and most of them are
	// not in use ("cliented"), so a caller looks for them in a text first.
	Likely bool
}

// RegularForms returns the regular English forms of a word or a phrase:
// "guests" for "guest", "companies" for "company", "uses", "used" and "using"
// for "use". A form is missing where the spelling gives no safe answer:
//
//   - every form of a word with a capital, a digit or a sign in it, which can
//     be a name, of a common adjective or adverb (simple, easily), and of a
//     word that is a form already (clients, updated);
//   - the plural of a word with an irregular one or none (child, analysis,
//     software), and the past form of an irregular verb (lead, buy);
//   - every form of a phrase with a preposition or a particle in it (log in,
//     point of sale), and the forms of a verb for any other phrase.
//
// A verb takes the spelling of the plural in the third person, so EndingS is
// for both.
func RegularForms(term string) []RegularForm {
	lists := formLists()
	stem, last := inflected(term, lists)
	if last == "" {
		return nil
	}
	var forms []RegularForm
	add := func(ending EnglishEnding, form string, likely bool) {
		if form != "" {
			forms = append(forms, RegularForm{Ending: ending, Form: stem + form, Likely: likely})
		}
	}
	isIng := strings.HasSuffix(last, "ing")
	add(EndingS, regularS(last, lists), !isIng)
	if !strings.Contains(stem, " ") && !isIng {
		verb := strings.HasSuffix(last, "ize") || strings.HasSuffix(last, "ify")
		if !lists.pastIrregular[last] {
			add(EndingEd, regularEd(last, lists), verb)
		}
		add(EndingIng, regularIng(last, lists), verb)
	}
	return forms
}

// IrregularPlural reports an English word or phrase whose plural does not follow
// from its spelling: "child", "team foreman". RegularForms has no plural for it.
func IrregularPlural(term string) bool {
	lists := formLists()
	_, last := inflected(term, lists)
	return hasIrregularPlural(last, lists)
}

// RegularEnding returns the ending with which form is a regular form of term, and
// false when it is none.
func RegularEnding(term, form string) (EnglishEnding, bool) {
	for _, f := range RegularForms(term) {
		if f.Form == form {
			return f.Ending, true
		}
	}
	return "", false
}

// Singular returns the word or phrase whose regular plural is term: "client" for
// "clients", "company" for "companies". It is empty for a term that is no regular
// plural, and where the spelling does not show which word it is of, as for "buses"
// beside "houses".
func Singular(term string) string {
	term = strings.TrimSpace(term)
	lists := formLists()
	last := term[strings.LastIndexAny(term, " -")+1:]
	stem, ok := strings.CutSuffix(term, "s")
	if !ok || lists.notPlural[last] || lists.singularS[last] || lists.other[last] ||
		strings.HasSuffix(last, "ss") || strings.HasSuffix(last, "us") || strings.HasSuffix(last, "is") {
		return ""
	}
	var other string
	if y, ies := strings.CutSuffix(term, "ies"); ies {
		other = y + "y"
	} else if es, ok := strings.CutSuffix(term, "es"); ok {
		other = es
	}
	isPluralOf := func(word string) bool {
		ending, ok := RegularEnding(word, term)
		return ok && ending == EndingS
	}
	withE, without := isPluralOf(stem), isPluralOf(other)
	switch {
	case !withE && !without:
		return ""
	case !without, withE && lists.pluralOfE[strings.TrimSuffix(last, "s")]:
		return stem
	case !withE:
		return other
	case strings.HasSuffix(last, "uses"), strings.HasSuffix(last, "zzes"):
		return ""
	case strings.HasSuffix(last, "zes") && len(last) > 3 && strings.IndexByte("aeiouy", last[len(last)-4]) >= 0:
		return stem
	}
	return other
}

// inflected splits a term before its last word, or the last part of a compound,
// which takes the ending: "e-mails", "sign-ups". last is empty for a term with no
// form that the spelling can give (RegularForms).
func inflected(term string, lists wordFormLists) (stem, last string) {
	term = strings.TrimSpace(term)
	for _, r := range term {
		if !unicode.IsLower(r) && r != ' ' && r != '-' {
			return "", ""
		}
	}
	words := strings.Fields(term)
	if len(words) == 0 || len(words) > 1 && slices.ContainsFunc(words, func(w string) bool { return lists.particle[w] }) {
		return "", ""
	}
	at := strings.LastIndexAny(term, " -") + 1
	stem, last = term[:at], term[at:]
	if utf8.RuneCountInString(last) < 2 || at == 0 && lists.other[last] || isAdjectiveOrAdverb(last, lists) || isForm(last, lists) {
		return "", ""
	}
	return stem, last
}

func hasIrregularPlural(w string, lists wordFormLists) bool {
	return lists.pluralIrregular[w] || strings.HasSuffix(w, "man") && !lists.regularMan[w] || strings.HasSuffix(w, "child")
}

func regularS(w string, lists wordFormLists) string {
	switch {
	case lists.noPlural[w], hasIrregularPlural(w, lists):
		return ""
	case endsInConsonantY(w):
		return w[:len(w)-1] + "ies"
	case strings.HasSuffix(w, "ness") && !lists.countedNess[w]:
		return ""
	case strings.HasSuffix(w, "quiz"):
		return w + "zes"
	case strings.HasSuffix(w, "o"):
		if lists.oes[w] {
			return w + "es"
		}
		return w + "s"
	case strings.HasSuffix(w, "ch") && lists.hardCh[w]:
		return w + "s"
	case strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss"):
		// "status" and "canvas" take an ending. Every other word in -s is a
		// plural ("clients") or has the same form for one and many ("series").
		if strings.HasSuffix(w, "us") || lists.singularS[w] {
			return w + "es"
		}
		return ""
	}
	for _, end := range []string{"ss", "x", "z", "ch", "sh"} {
		if strings.HasSuffix(w, end) {
			return w + "es"
		}
	}
	return w + "s"
}

func regularEd(w string, lists wordFormLists) string {
	switch doubling(w, lists) {
	case doubled:
		return w + w[len(w)-1:] + "ed"
	case unsure:
		return ""
	}
	switch {
	case endsInConsonantY(w):
		return w[:len(w)-1] + "ied"
	case strings.HasSuffix(w, "e"):
		return w + "d"
	}
	return w + "ed"
}

func regularIng(w string, lists wordFormLists) string {
	switch doubling(w, lists) {
	case doubled:
		return w + w[len(w)-1:] + "ing"
	case unsure:
		return ""
	}
	switch {
	case strings.HasSuffix(w, "ie"):
		return w[:len(w)-2] + "ying"
	case strings.HasSuffix(w, "ee"), strings.HasSuffix(w, "oe"), strings.HasSuffix(w, "ye"):
		return w + "ing"
	case strings.HasSuffix(w, "e") && len(w) > 2:
		return w[:len(w)-1] + "ing"
	}
	return w + "ing"
}

// consonantDoubling is what -ed and -ing do to the last letter of a word.
type consonantDoubling int

const (
	single  consonantDoubling = iota // "visited"
	doubled                          // "stopped"
	unsure                           // "canceled" and "cancelled" are both in use
)

func doubling(w string, lists wordFormLists) consonantDoubling {
	n := len(w)
	if n < 3 || !isASCII(w) {
		return single
	}
	last, vowel, before := w[n-1], w[n-2], w[n-3]
	if isVowel(last) || strings.IndexByte("wxy", last) >= 0 || !isVowel(vowel) || isVowel(before) && !strings.HasSuffix(w[:n-1], "qu"+string(vowel)) {
		return single
	}
	switch {
	case lists.doubles[w]:
		return doubled
	case vowelGroups(w) == 1:
		return doubled
	case last == 'l':
		return unsure
	}
	// The stress of a longer word is on an earlier syllable, except for the
	// words of the list ("refer", "submit").
	return single
}

// isForm reports whether a word is a form of another word: "updated". "feed" and
// "embed" are words of their own.
func isForm(w string, lists wordFormLists) bool {
	return strings.HasSuffix(w, "ed") && !strings.HasSuffix(w, "eed") && !lists.inEd[w]
}

func isAdjectiveOrAdverb(w string, lists wordFormLists) bool {
	if lists.adjective[w] {
		return true
	}
	if lists.notAdjective[w] {
		return false
	}
	for _, end := range []string{"ly", "ful", "less", "ous", "able", "ible", "ical", "ional"} {
		if len(w) > len(end)+1 && strings.HasSuffix(w, end) {
			return true
		}
	}
	return false
}

func isVowel(b byte) bool { return strings.IndexByte("aeiou", b) >= 0 }

func isASCII(w string) bool {
	for i := range len(w) {
		if w[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func vowelGroups(w string) int {
	n, in := 0, false
	for i := range len(w) {
		v := isVowel(w[i]) || w[i] == 'y' && i > 0 && !isVowel(w[i-1])
		if v && !in {
			n++
		}
		in = v
	}
	return n
}

// englishForms are the words that the spelling rules get wrong, in one section
// for each reason.
//
//go:embed englishforms.txt
var englishForms string

// wordFormLists are the sections of englishforms.txt.
type wordFormLists struct {
	noPlural, pluralIrregular, pastIrregular                 map[string]bool
	other, adjective, notAdjective                           map[string]bool
	regularMan, countedNess, oes, hardCh, singularS, doubles map[string]bool
	inEd, particle, pluralOfE, notPlural                     map[string]bool
}

// sections gives each section of the file with the list it fills.
func (l *wordFormLists) sections() map[string]*map[string]bool {
	return map[string]*map[string]bool{
		"no-plural":        &l.noPlural,
		"plural-irregular": &l.pluralIrregular,
		"past-irregular":   &l.pastIrregular,
		"no-form":          &l.other,
		"adjective":        &l.adjective,
		"not-adjective":    &l.notAdjective,
		"regular-man":      &l.regularMan,
		"counted-ness":     &l.countedNess,
		"plural-oes":       &l.oes,
		"hard-ch":          &l.hardCh,
		"singular-s":       &l.singularS,
		"plural-of-e":      &l.pluralOfE,
		"not-a-plural":     &l.notPlural,
		"doubled-letter":   &l.doubles,
		"word-in-ed":       &l.inEd,
		"particle":         &l.particle,
	}
}

// formLists reads the file once. A test reports what parseFormLists finds wrong
// in it.
var formLists = sync.OnceValue(func() wordFormLists {
	lists, _ := parseFormLists(englishForms)
	return lists
})

// parseFormLists reads a file of sections: "[name]" on a line of its own, and
// then the words of that section. A line that starts with # is a comment.
func parseFormLists(text string) (wordFormLists, error) {
	var lists wordFormLists
	var errs []error
	sections := lists.sections()
	var words map[string]bool
	name := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		if inner, ok := strings.CutPrefix(line, "["); ok {
			name = strings.TrimSuffix(inner, "]")
			words = map[string]bool{}
			if list, known := sections[name]; !known {
				errs = append(errs, fmt.Errorf("section %q is unknown", name))
			} else if *list != nil {
				errs = append(errs, fmt.Errorf("section %q is there twice", name))
			} else {
				*list = words
			}
			continue
		}
		for w := range strings.FieldsSeq(line) {
			switch {
			case words == nil:
				errs = append(errs, fmt.Errorf("the word %q is in no section", w))
				continue
			case words[w]:
				errs = append(errs, fmt.Errorf("%q is twice in section %q", w, name))
			}
			words[w] = true
		}
	}
	for name, list := range sections {
		if len(*list) == 0 {
			errs = append(errs, fmt.Errorf("section %q has no word", name))
		}
	}
	return lists, errors.Join(errs...)
}
