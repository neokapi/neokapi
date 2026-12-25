package redaction

import (
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/neokapi/neokapi/core/model"
)

// visibleSeg is one stretch of the text VisibleText draws: text the source
// reads as well (mapped), or a token or a structure holding one, which has
// no place in the source's text.
type visibleSeg struct {
	vStart, vEnd int // byte span in the visible text
	sStart       int // byte offset in model.RunsText, for a mapped segment
	mapped       bool
}

// VisibleSource returns the text VisibleText draws for runs and a function
// that maps a byte span of it to the same span of model.RunsText(runs), the
// text an overlay on the runs is anchored in. A reader that reports spans in
// the text it was given (an entity extractor) reads the tokens and anchors
// what it found in the runs. The function reports false for an empty span, a
// span that touches a token, and a span inside a plural form or select case
// that holds one.
func VisibleSource(runs []model.Run) (string, func(start, end int) (int, int, bool)) {
	text, segs := visibleSegs(runs)
	toSource := func(start, end int) (int, int, bool) {
		if start >= end {
			return 0, 0, false
		}
		sStart, sEnd, found := -1, -1, false
		for _, sg := range segs {
			if sg.vEnd <= start || sg.vStart >= end {
				continue
			}
			if !sg.mapped {
				return 0, 0, false
			}
			found = true
			if start >= sg.vStart && start < sg.vEnd {
				sStart = sg.sStart + (start - sg.vStart)
			}
			if end > sg.vStart && end <= sg.vEnd {
				sEnd = sg.sStart + (end - sg.vStart)
			}
		}
		if !found || sStart < 0 || sEnd < 0 {
			return 0, 0, false
		}
		return sStart, sEnd, true
	}
	return text, toSource
}

func visibleSegs(runs []model.Run) (string, []visibleSeg) {
	var (
		text strings.Builder
		segs []visibleSeg
		src  int
	)
	add := func(s string, mapped bool, srcLen int) {
		if s == "" && srcLen == 0 {
			return
		}
		v := text.Len()
		text.WriteString(s)
		segs = append(segs, visibleSeg{vStart: v, vEnd: text.Len(), sStart: src, mapped: mapped})
		src += srcLen
	}
	for _, r := range runs {
		switch {
		case r.Text != nil:
			add(r.Text.Text, true, len(r.Text.Text))
		case r.Ph != nil && isRedactionPh(r.Ph):
			add(r.Ph.Disp, false, 0)
		case r.Plural != nil || r.Select != nil:
			one := []model.Run{r}
			read := model.RunsText(one)
			shown, _ := VisibleText(one)
			add(shown, shown == read, len(read))
		}
	}
	return text.String(), segs
}

// BesideTokens returns the parts of a span of the text VisibleSource draws that
// lie outside its tokens and hold a word, in a plural form that holds a token
// too. An ending right after a token (isEnding) is no part.
func BesideTokens(runs []model.Run, start, end int) [][2]int {
	text, _ := visibleSegs(runs)
	var tokens []RedactedValue
	for _, tok := range Tokens(runs) {
		tokens = append(tokens, RedactedValue{Disp: tok})
	}
	var parts [][2]int
	for from := max(start, 0); from < min(end, len(text)); {
		at, after, _, ok := nextTokenMatch(text, from, tokens)
		if !ok || at >= end {
			parts = append(parts, [2]int{from, min(end, len(text))})
			break
		}
		if at > from {
			parts = append(parts, [2]int{from, at})
		}
		from = after
	}
	isEdge := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) }
	out := parts[:0]
	for _, p := range parts {
		part := text[p[0]:p[1]]
		words := strings.TrimLeftFunc(part, isEdge)
		from := p[1] - len(words)
		words = strings.TrimRightFunc(words, isEdge)
		to := from + len(words)
		if words == "" || p[0] > start && isEnding(text[p[0]:to]) {
			continue
		}
		out = append(out, [2]int{from, to})
	}
	return out
}

// isEnding reports whether s, which follows a token directly, is an ending of the
// name behind it: one to three small letters, or an apostrophe and one or two.
// Anything else can be a name.
func isEnding(s string) bool {
	s, most := norm.NFC.String(s), 3
	for _, apostrophe := range []string{"'", "’"} {
		if letters, ok := strings.CutPrefix(s, apostrophe); ok {
			s, most = letters, 2
			break
		}
	}
	return utf8.RuneCountInString(s) <= most && !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsLower(r) || !hasCase(r) })
}

// hasCase reports whether r is of a script with capital and small letters. Only
// there does the length of a word, or a small letter, say that it is no name.
func hasCase(r rune) bool {
	return unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic, unicode.Armenian)
}

// VisibleForms returns the text VisibleSource draws and, on lines of their own,
// the plural forms and select cases that text does not show. A reader that looks
// for names reads it, so a name in any form is seen.
func VisibleForms(runs []model.Run) string {
	text, _ := visibleSegs(runs)
	lines := []string{text}
	var read func(runs []model.Run)
	form := func(runs []model.Run) {
		shown, _ := visibleSegs(runs)
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, shown) }) {
			lines = append(lines, shown)
		}
		read(runs)
	}
	read = func(runs []model.Run) {
		for _, r := range runs {
			if r.Plural != nil {
				for _, f := range slices.Sorted(maps.Keys(r.Plural.Forms)) {
					form(r.Plural.Forms[f])
				}
			}
			if r.Select != nil {
				for _, c := range slices.Sorted(maps.Keys(r.Select.Cases)) {
					form(r.Select.Cases[c])
				}
			}
		}
	}
	read(runs)
	return strings.Join(lines, "\n")
}
