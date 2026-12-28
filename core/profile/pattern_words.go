package profile

import (
	"regexp/syntax"
	"slices"
	"strings"
	"unicode"
)

// A pattern is matched against every text of a project, and most texts have no
// match. A substring search costs a small part of a regex search, so a pattern
// runs only on a text that contains one of the words its matches need.
//
// The words come from the parsed expression, and only where every match contains
// one of them. A pattern without such words runs on every text.

// maxNeededWords is the most words a pattern is searched by. With more, the
// searches cost as much as the regex.
const maxNeededWords = 32

// neededWords returns words, in lower case, of which every match of the regex
// source contains at least one. It returns nil when the source has none.
func neededWords(src string) []string {
	re, err := syntax.Parse(src, syntax.Perl)
	if err != nil {
		return nil
	}
	words := wordsOf(re)
	if len(words) > maxNeededWords {
		return nil
	}
	return words
}

func wordsOf(re *syntax.Regexp) []string {
	switch re.Op {
	case syntax.OpLiteral:
		// A letter outside ASCII can have more than two cases (Σ, σ, ς), and
		// lower case is not one form for all of them.
		if re.Flags&syntax.FoldCase != 0 && slices.ContainsFunc(re.Rune, func(r rune) bool { return r > unicode.MaxASCII }) {
			return nil
		}
		return []string{strings.ToLower(string(re.Rune))}
	case syntax.OpCapture, syntax.OpPlus:
		return wordsOf(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min > 0 {
			return wordsOf(re.Sub[0])
		}
		return nil
	case syntax.OpConcat:
		// A match contains every part. The part whose shortest word is longest
		// is in the fewest texts.
		var best []string
		for _, sub := range re.Sub {
			if words := wordsOf(sub); words != nil && (best == nil || shortest(words) > shortest(best)) {
				best = words
			}
		}
		return best
	case syntax.OpAlternate:
		// A match contains one of the branches, so every branch needs a word.
		var all []string
		for _, sub := range re.Sub {
			words := wordsOf(sub)
			if words == nil {
				return nil
			}
			all = append(all, words...)
		}
		return all
	default:
		return nil
	}
}

func shortest(words []string) int {
	least := len(words[0])
	for _, w := range words[1:] {
		least = min(least, len(w))
	}
	return least
}

// wordText is a text prepared for the search of needed words.
type wordText struct {
	lower string
	// longS is set when the text contains ſ. A regex that ignores case matches
	// it as s, which its lower case is not, so every pattern runs on the text.
	// Every other character that matches an ASCII letter has it as lower case.
	longS bool
}

func newWordText(text string) wordText {
	return wordText{lower: strings.ToLower(text), longS: strings.ContainsRune(text, 'ſ')}
}

// mayMatch reports whether a pattern that needs one of words can match in t.
func (t wordText) mayMatch(words []string) bool {
	return len(words) == 0 || t.longS ||
		slices.ContainsFunc(words, func(w string) bool { return strings.Contains(t.lower, w) })
}
