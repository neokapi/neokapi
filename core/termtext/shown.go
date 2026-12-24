package termtext

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The characters that act on their neighbours and draw nothing themselves.
const (
	zeroWidthNonJoiner = '\u200c'
	zeroWidthJoiner    = '\u200d'
	textStyle          = '\ufe0e'
	emojiStyle         = '\ufe0f'
	keycap             = '\u20e3'
)

// blank holds the characters that draw nothing though no Unicode property says
// so: the empty Braille cell, the null notehead and the Khitan filler.
var blank = &unicode.RangeTable{
	R16: []unicode.Range16{{Lo: 0x2800, Hi: 0x2800, Stride: 1}},
	R32: []unicode.Range32{{Lo: 0x16fe4, Hi: 0x16fe4, Stride: 1}, {Lo: 0x1d159, Hi: 0x1d159, Stride: 1}},
}

// joined holds the scripts whose letters a joiner shapes: the ones written
// joined up, and the ones that form conjuncts.
var joined = []*unicode.RangeTable{
	unicode.Adlam, unicode.Arabic, unicode.Hanifi_Rohingya, unicode.Mandaic,
	unicode.Mongolian, unicode.Nko, unicode.Syriac,
	unicode.Balinese, unicode.Bengali, unicode.Devanagari, unicode.Gujarati,
	unicode.Gurmukhi, unicode.Javanese, unicode.Kannada, unicode.Khmer,
	unicode.Malayalam, unicode.Myanmar, unicode.Oriya, unicode.Sinhala,
	unicode.Tamil, unicode.Telugu,
}

// Shown returns s with each character a reader would not see written as a Go
// escape: a control character as \x1b, a line break as \n, a bidirectional
// override as \u202e, a zero-width space as \u200b, a Hangul filler as \u3164.
// It is for text a person reads before they accept it, which has to look like
// what it says, so it cuts and removes nothing. Every space stays as it is.
//
// A joiner or a variation selector stays where it acts on the character before
// it, as in a Persian word or an emoji, and is written as an escape elsewhere.
//
// testdata/shown.json holds the cases, for this function and for the one the
// web and desktop pages draw such a text with.
func Shown(s string) string {
	var b strings.Builder
	var before, base rune // the character before, and the last one that is no mark
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		after, _ := utf8.DecodeRuneInString(s[i+size:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case drawn(r) || acts(r, before, base, after):
			b.WriteRune(r)
		default:
			b.WriteString(code(r))
		}
		before = r
		if !unicode.IsMark(r) {
			base = r
		}
		i += size
	}
	return b.String()
}

// code returns the Go escape for r. strconv writes one only for a character
// that does not print, and some that draw nothing do.
func code(r rune) string {
	switch {
	case !strconv.IsPrint(r):
		q := strconv.QuoteRune(r)
		return q[1 : len(q)-1]
	case r > 0xffff:
		return fmt.Sprintf(`\U%08x`, r)
	}
	return fmt.Sprintf(`\u%04x`, r)
}

// drawn reports whether a reader sees r: it prints, and it is a space or draws
// something.
func drawn(r rune) bool {
	if !strconv.IsPrint(r) {
		return unicode.Is(unicode.Zs, r)
	}
	return !unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector, blank)
}

// acts reports whether r is a joiner or a variation selector with something to
// act on. before is the character before it, base the last one before it that is
// no mark, and after the one that follows.
func acts(r, before, base, after rune) bool {
	switch {
	case r == zeroWidthNonJoiner:
		return joins(base)
	case r == zeroWidthJoiner:
		return joins(base) || pictures(base) && pictures(after)
	case r == textStyle || r == emojiStyle:
		return pictures(before) || after == keycap && strings.ContainsRune("0123456789#*", before)
	case !unicode.Is(unicode.Variation_Selector, r):
		return false
	case unicode.Is(unicode.Mongolian, r):
		return unicode.Is(unicode.Mongolian, before) && unicode.IsLetter(before)
	}
	// The selectors of an ideograph: three for the forms Unicode lists, and the
	// supplement for the forms a font registers.
	return (r <= '\ufe02' || r >= 0xe0100) && unicode.Is(unicode.Ideographic, before)
}

func joins(r rune) bool { return unicode.IsLetter(r) && unicode.In(r, joined...) }

func pictures(r rune) bool { return unicode.Is(pictographic, r) }
