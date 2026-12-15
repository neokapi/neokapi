// Package pseudo holds the pseudo-translation transform shared by every
// surface that draws a pseudo locale: the pseudo-translate tool, the pseudo-ai
// provider, and the TypeScript runtimes, whose tables are generated from this
// package (see gen.go).
//
// Two pseudo locales are told apart by where the accent sits. qps, written by
// the local pseudo-translate tool, carries its marks above the letter and is
// wrapped in ▒ markers. qpa, written through the AI path by the pseudo-ai
// provider, carries its marks below the letter and is wrapped in ⟦ ⟧ markers.
// A string on screen therefore says where it came from.
package pseudo

import "maps"

// Style selects an accent table, a wrapper pair and an expansion rule.
type Style string

const (
	// Above is the qps style: marks above the letter, ▒ markers, no expansion
	// unless the caller asks for it.
	Above Style = "qps"
	// Below is the qpa style: marks below the letter, ⟦ ⟧ markers, and an
	// expansion that falls from 30% on short strings to 15% on long ones.
	Below Style = "qpa"
)

// The combining marks used for letters with no precomposed form in a style.
const (
	CombiningDotAbove = "̇"
	CombiningDotBelow = "̣"
)

// aboveTable maps an ASCII letter to a form with its mark above the letter.
// Every entry is a precomposed letter except q and Q, which have none and take
// the combining dot above.
var aboveTable = map[rune]string{
	'a': "à", // à
	'b': "ḃ", // ḃ
	'c': "ć", // ć
	'd': "ḋ", // ḋ
	'e': "é", // é
	'f': "ḟ", // ḟ
	'g': "ĝ", // ĝ
	'h': "ĥ", // ĥ
	'i': "î", // î
	'j': "ĵ", // ĵ
	'k': "ḱ", // ḱ
	'l': "ĺ", // ĺ
	'm': "ḿ", // ḿ
	'n': "ñ", // ñ
	'o': "ö", // ö
	'p': "ṕ", // ṕ
	'q': "q" + CombiningDotAbove,
	'r': "ŕ", // ŕ
	's': "š", // š
	't': "ť", // ť
	'u': "ü", // ü
	'v': "ṽ", // ṽ
	'w': "ŵ", // ŵ
	'x': "ẋ", // ẋ
	'y': "ý", // ý
	'z': "ž", // ž
	'A': "À", // À
	'B': "Ḃ", // Ḃ
	'C': "Ć", // Ć
	'D': "Ḋ", // Ḋ
	'E': "É", // É
	'F': "Ḟ", // Ḟ
	'G': "Ĝ", // Ĝ
	'H': "Ĥ", // Ĥ
	'I': "Î", // Î
	'J': "Ĵ", // Ĵ
	'K': "Ḱ", // Ḱ
	'L': "Ĺ", // Ĺ
	'M': "Ḿ", // Ḿ
	'N': "Ñ", // Ñ
	'O': "Ö", // Ö
	'P': "Ṕ", // Ṕ
	'Q': "Q" + CombiningDotAbove,
	'R': "Ŕ", // Ŕ
	'S': "Š", // Š
	'T': "Ť", // Ť
	'U': "Ü", // Ü
	'V': "Ṽ", // Ṽ
	'W': "Ŵ", // Ŵ
	'X': "Ẋ", // Ẋ
	'Y': "Ý", // Ý
	'Z': "Ž", // Ž
}

// belowTable maps an ASCII letter to a form with its mark below the letter. A
// letter with a precomposed dot-below form uses it; c and C take the cedilla,
// G takes the cedilla, and the letters with neither (f, g, j, p, q, x) take
// the combining dot below. Lowercase ģ is left out on purpose: most fonts draw
// its cedilla as a comma above the letter.
var belowTable = map[rune]string{
	'a': "ạ", // ạ
	'b': "ḅ", // ḅ
	'c': "ç", // ç
	'd': "ḍ", // ḍ
	'e': "ẹ", // ẹ
	'f': "f" + CombiningDotBelow,
	'g': "g" + CombiningDotBelow,
	'h': "ḥ", // ḥ
	'i': "ị", // ị
	'j': "j" + CombiningDotBelow,
	'k': "ḳ", // ḳ
	'l': "ḷ", // ḷ
	'm': "ṃ", // ṃ
	'n': "ṇ", // ṇ
	'o': "ọ", // ọ
	'p': "p" + CombiningDotBelow,
	'q': "q" + CombiningDotBelow,
	'r': "ṛ", // ṛ
	's': "ṣ", // ṣ
	't': "ṭ", // ṭ
	'u': "ụ", // ụ
	'v': "ṿ", // ṿ
	'w': "ẉ", // ẉ
	'x': "x" + CombiningDotBelow,
	'y': "ỵ", // ỵ
	'z': "ẓ", // ẓ
	'A': "Ạ", // Ạ
	'B': "Ḅ", // Ḅ
	'C': "Ç", // Ç
	'D': "Ḍ", // Ḍ
	'E': "Ẹ", // Ẹ
	'F': "F" + CombiningDotBelow,
	'G': "Ģ", // Ģ
	'H': "Ḥ", // Ḥ
	'I': "Ị", // Ị
	'J': "J" + CombiningDotBelow,
	'K': "Ḳ", // Ḳ
	'L': "Ḷ", // Ḷ
	'M': "Ṃ", // Ṃ
	'N': "Ṇ", // Ṇ
	'O': "Ọ", // Ọ
	'P': "P" + CombiningDotBelow,
	'Q': "Q" + CombiningDotBelow,
	'R': "Ṛ", // Ṛ
	'S': "Ṣ", // Ṣ
	'T': "Ṭ", // Ṭ
	'U': "Ụ", // Ụ
	'V': "Ṿ", // Ṿ
	'W': "Ẉ", // Ẉ
	'X': "X" + CombiningDotBelow,
	'Y': "Ỵ", // Ỵ
	'Z': "Ẓ", // Ẓ
}

// Wrapper markers per style. Each marker carries the space that separates it
// from the text, so an empty marker adds nothing.
const (
	AbovePrefix = "▒ " // ▒
	AboveSuffix = " ▒"
	BelowPrefix = "⟦ " // ⟦
	BelowSuffix = " ⟧" // ⟧
)

// The expansion rule of the Below style: AutoExpansionShort percent up to
// AutoExpansionShortRunes runes of text, AutoExpansionLong percent from
// AutoExpansionLongRunes runes, and a straight line between the two.
const (
	AutoExpansionShort      = 30
	AutoExpansionLong       = 15
	AutoExpansionShortRunes = 20
	AutoExpansionLongRunes  = 100
)

// PadRune is the character expansion padding is made of.
const PadRune = '~'

// table returns the accent table for a style. An unknown style falls back to
// Above, the style of the existing qps locale.
func table(s Style) map[rune]string {
	if s == Below {
		return belowTable
	}
	return aboveTable
}

// Table returns a copy of the accent table for a style.
func Table(s Style) map[rune]string {
	return maps.Clone(table(s))
}

// Wrap returns the default markers for a style.
func Wrap(s Style) (prefix, suffix string) {
	if s == Below {
		return BelowPrefix, BelowSuffix
	}
	return AbovePrefix, AboveSuffix
}

// AutoExpansionPercent is the expansion the Below style applies to a text of n
// runes: about 30% for short strings, falling to about 15% for long ones.
func AutoExpansionPercent(n int) int {
	switch {
	case n <= AutoExpansionShortRunes:
		return AutoExpansionShort
	case n >= AutoExpansionLongRunes:
		return AutoExpansionLong
	}
	span := AutoExpansionLongRunes - AutoExpansionShortRunes
	drop := AutoExpansionShort - AutoExpansionLong
	return AutoExpansionShort - (drop*(n-AutoExpansionShortRunes))/span
}
