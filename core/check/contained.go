package check

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// FindContained returns the byte ranges of every occurrence of term in text,
// inside a longer word too: "Arbeidsområder" contains "arbeidsområde". It is
// how a translation is checked for the wording of a term.
// Without caseSensitive a letter matches any of its cases (strings.EqualFold).
// Any white space between two words of the term matches, as it does for a use
// of a term (TermMatcher): a translation can put a line break or a
// no-break space there. A blank term occurs nowhere.
func FindContained(text, term string, caseSensitive bool) [][2]int {
	words := strings.Fields(term)
	if len(words) == 0 {
		return nil
	}
	var hits [][2]int
	for i := 0; i+len(words[0]) <= len(text); {
		if end, ok := wordsAt(text, i, words, caseSensitive); ok {
			hits = append(hits, [2]int{i, end})
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		i += size
	}
	return hits
}

// wordsAt reports whether words, with white space between them, start at byte
// offset i of text, and where they end.
func wordsAt(text string, i int, words []string, caseSensitive bool) (int, bool) {
	for n, w := range words {
		if n > 0 {
			rest := strings.TrimLeftFunc(text[i:], unicode.IsSpace)
			if len(rest) == len(text)-i {
				return 0, false
			}
			i = len(text) - len(rest)
		}
		if i+len(w) > len(text) {
			return 0, false
		}
		if window := text[i : i+len(w)]; window != w && (caseSensitive || !strings.EqualFold(window, w)) {
			return 0, false
		}
		i += len(w)
	}
	return i, true
}
