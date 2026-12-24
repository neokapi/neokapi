package model

import (
	"slices"
	"unicode"
)

// NarrowTextEdit returns e over the words it changes: without the whole words
// that the text it replaces and its replacement both start with or end with. A
// code beside a word that stays then stays with it. text is the sequence's own
// text (SequenceText), which e's offsets index.
//
// Words are compared as they are written, and no character is cut from its
// combining marks. A script without spaces does not show its words, so its text
// between two spaces or punctuation marks counts as one word. A part of that is
// left out only when it is all that is left of one side.
//
// An edit that only adds words at one end of its range keeps the character at
// that end, so the new words stand with it: "Desktop" to "Kapi Desktop" under
// a mark stays under it. An edit that changes nothing comes back empty.
func NarrowTextEdit(text []rune, e TextEdit) TextEdit {
	if e.Start < 0 || e.End > len(text) || e.Start >= e.End {
		return e
	}
	old, repl := text[e.Start:e.End], []rune(e.Replacement)
	head := sharedWords(old, repl, false)
	old, repl = old[head:], repl[head:]
	tail := sharedWords(old, repl, true)
	old, repl = old[:len(old)-tail], repl[:len(repl)-tail]

	// What is left of one side may be the start or the end of the other in a
	// script without spaces.
	if n := min(len(old), len(repl)); n > 0 {
		long := old
		if len(repl) > n {
			long = repl
		}
		switch {
		case slices.Equal(old[:n], repl[:n]) && spacelessCut(long, n):
			head += n
			old, repl = old[n:], repl[n:]
		case slices.Equal(old[len(old)-n:], repl[len(repl)-n:]) && spacelessCut(long, len(long)-n):
			old, repl = old[:len(old)-n], repl[:len(repl)-n]
		}
	}

	start := e.Start + head
	end := start + len(old)
	if start == end && len(repl) > 0 {
		switch start {
		case e.Start:
			end++
			repl = append(slices.Clone(repl), text[start])
		case e.End:
			start--
			repl = append([]rune{text[start]}, repl...)
		}
	}
	return TextEdit{Start: start, End: end, Replacement: string(repl)}
}

// sharedWords returns the length of the whole words that a and b both start
// with, or end with.
func sharedWords(a, b []rune, atEnd bool) int {
	at := func(s []rune, i int) rune {
		if atEnd {
			i = len(s) - 1 - i
		}
		return s[i]
	}
	n := 0
	for n < min(len(a), len(b)) && at(a, n) == at(b, n) {
		n++
	}
	edge := func(s []rune) bool {
		if atEnd {
			return wordEdge(s, len(s)-n)
		}
		return wordEdge(s, n)
	}
	for n > 0 && (!edge(a) || !edge(b)) {
		n--
	}
	return n
}

// wordEdge reports whether no word and no character of s crosses position i.
// An apostrophe between two letters is part of the word, as in "don't". A period
// is not: a line break has no width in the text, so the period in front of one
// may stand directly before the next word.
func wordEdge(s []rune, i int) bool {
	if i == 0 || i == len(s) {
		return true
	}
	a, b := s[i-1], s[i]
	switch {
	case joinedRunes(a, b), wordRune(a) && wordRune(b):
		return false
	case apostrophe(b) && wordRune(a) && i+1 < len(s) && wordRune(s[i+1]):
		return false
	case apostrophe(a) && wordRune(b) && i > 1 && wordRune(s[i-2]):
		return false
	}
	return true
}

func wordRune(r rune) bool {
	return unicode.In(r, unicode.L, unicode.N, unicode.M, unicode.Pc)
}

func apostrophe(r rune) bool { return r == '\'' || r == '\u2019' }

// joinedRunes reports whether a and b may be parts of one character as a reader
// sees it: a letter and its combining mark, or the parts of an emoji sequence.
// It says so for every format character, a zero-width joiner among them, and
// for any two regional indicators, which are flags in pairs.
func joinedRunes(a, b rune) bool {
	const (
		firstSkinTone, lastSkinTone = 0x1F3FB, 0x1F3FF
		halfVoiced, halfSemiVoiced  = 0xFF9E, 0xFF9F
	)
	switch {
	case unicode.In(b, unicode.M, unicode.Cf), unicode.Is(unicode.Cf, a):
		return true
	case b >= firstSkinTone && b <= lastSkinTone, b == halfVoiced, b == halfSemiVoiced:
		return true
	case a == '\r' && b == '\n':
		return true
	}
	return unicode.Is(unicode.Regional_Indicator, a) && unicode.Is(unicode.Regional_Indicator, b)
}

// spacelessCut reports whether position i of s lies beside a letter of a script
// without spaces and inside no character.
func spacelessCut(s []rune, i int) bool {
	if i == 0 || i == len(s) {
		return false
	}
	return (spaceless(s[i-1]) || spaceless(s[i])) && !joinedRunes(s[i-1], s[i])
}

// spaceless reports whether r belongs to a script that writes no space between
// words.
func spaceless(r rune) bool {
	return r > unicode.MaxLatin1 && unicode.In(r,
		unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Bopomofo,
		unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar, unicode.Tibetan,
		unicode.Tai_Le, unicode.New_Tai_Lue, unicode.Tai_Tham, unicode.Tai_Viet)
}
