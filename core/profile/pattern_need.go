package profile

import (
	"regexp/syntax"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A pattern is matched against every text of a project, and most texts have no
// match. patternNeed is what a text must contain for a pattern to match in it:
// one of a few words, found with a substring search. Only a text that has one
// is given to the regex, which costs many times as much.
//
// Every match meets the condition, and a text that meets it may have no match.
// A pattern without such a condition is matched against every text.
type patternNeed struct {
	// words are texts of which every match contains at least one, folded as
	// foldText folds.
	words []string
	// nonASCII is set when a match may instead contain a character outside
	// ASCII.
	nonASCII bool
}

// met reports whether text may contain a match. folded is foldText(text).
func (n *patternNeed) met(folded string, ascii bool) bool {
	if n == nil || (n.nonASCII && !ascii) {
		return true
	}
	for _, w := range n.words {
		if strings.Contains(folded, w) {
			return true
		}
	}
	return false
}

// maxNeededWords bounds the words of one pattern. Beyond it the searches cost
// as much as the regex saves.
const maxNeededWords = 32

// needOf returns what a match of the regex source needs, or nil when the
// source has no such condition or a long one.
func needOf(src string) *patternNeed {
	re, err := syntax.Parse(src, syntax.Perl)
	if err != nil {
		return nil
	}
	n := needOfNode(re)
	if n == nil || len(n.words) > maxNeededWords {
		return nil
	}
	return n
}

func needOfNode(re *syntax.Regexp) *patternNeed {
	switch re.Op {
	case syntax.OpLiteral:
		if len(re.Rune) == 0 {
			return nil
		}
		return &patternNeed{words: []string{foldText(string(re.Rune))}}
	case syntax.OpCharClass:
		// Rune holds the class as ranges, in ascending order.
		if len(re.Rune) > 0 && re.Rune[0] > unicode.MaxASCII {
			return &patternNeed{nonASCII: true}
		}
		return nil
	case syntax.OpCapture, syntax.OpPlus:
		return needOfNode(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min > 0 {
			return needOfNode(re.Sub[0])
		}
		return nil
	case syntax.OpConcat:
		// A match contains every part, so the best part stands for all.
		var best *patternNeed
		for _, sub := range re.Sub {
			if n := needOfNode(sub); n != nil && (best == nil || n.weight() > best.weight()) {
				best = n
			}
		}
		return best
	case syntax.OpAlternate:
		// A match contains one of the branches, so each must need something.
		all := &patternNeed{}
		for _, sub := range re.Sub {
			n := needOfNode(sub)
			if n == nil {
				return nil
			}
			all.words = append(all.words, n.words...)
			all.nonASCII = all.nonASCII || n.nonASCII
		}
		return all
	default:
		return nil
	}
}

// weight orders the needs of the parts of one match: the longer the shortest
// word, the fewer texts have it. Text outside ASCII is as common as a letter.
func (n *patternNeed) weight() int {
	if n.nonASCII || len(n.words) == 0 {
		return 0
	}
	least := len(n.words[0])
	for _, w := range n.words[1:] {
		least = min(least, len(w))
	}
	return least
}

// foldText writes every character of text as one character for all its cases,
// as a case-insensitive regex compares them (unicode.SimpleFold): ſ, s and S
// are one letter. A byte that is no UTF-8 is written as U+FFFD, as a regex
// reads it.
func foldText(text string) string {
	if isASCII(text) {
		return strings.ToLower(text)
	}
	return strings.Map(foldRune, text)
}

func foldRune(r rune) rune {
	if r < utf8.RuneSelf && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') {
		return r
	}
	least := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		least = min(least, f)
	}
	return unicode.ToLower(least)
}

func isASCII(text string) bool {
	for i := range len(text) {
		if text[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}
