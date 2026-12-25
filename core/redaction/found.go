package redaction

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/model"
)

// FoundValues is a [Detector] that finds again the values a run has withheld
// so far. A rule finds its value in any text. An entity step names a value in
// one block only, so a redact step adds it here and the policy finds it in the
// rest of a request, whichever block the text came from.
type FoundValues struct {
	mu     sync.RWMutex
	values []Match
}

// Add keeps value, which category names.
func (f *FoundValues) Add(value, category string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if slices.ContainsFunc(f.values, func(m Match) bool { return m.Original == value }) {
		return
	}
	f.values = append(f.values, Match{Original: value, Category: category})
	// Longest first, so a value inside another is found as the longer one.
	slices.SortStableFunc(f.values, func(a, b Match) int { return cmp.Compare(len(b.Original), len(a.Original)) })
}

// Name identifies the detector for diagnostics.
func (f *FoundValues) Name() string { return "found" }

// Detect returns the values that stand in text. A short value, or one with no
// letter in it, is found as a word of its own only: "Ann" is not found in
// "Announcement". A longer one is found inside a word too, since a language can
// add an ending to it or join it to another word.
func (f *FoundValues) Detect(_ context.Context, text string, _ model.LocaleID) ([]Match, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	var out []Match
	for _, v := range f.values {
		for from := 0; ; {
			i := strings.Index(text[from:], v.Original)
			if i < 0 {
				break
			}
			start := from + i
			from = start + len(v.Original)
			if joins(v.Original) || wordEndsAt(text, start, v.Original) {
				out = append(out, Match{Start: start, End: from, Category: v.Category, Original: v.Original})
			}
		}
	}
	return NormalizeMatches(out), nil
}

// joins reports whether value is long enough to be told apart inside a word.
func joins(value string) bool {
	return utf8.RuneCountInString(value) >= 5 && strings.ContainsFunc(value, unicode.IsLetter)
}

// wordEndsAt reports whether word, which stands at start in text, is not part
// of a longer word there.
func wordEndsAt(text string, start int, word string) bool {
	first, _ := utf8.DecodeRuneInString(word)
	last, _ := utf8.DecodeLastRuneInString(word)
	before, _ := utf8.DecodeLastRuneInString(text[:start])
	after, _ := utf8.DecodeRuneInString(text[start+len(word):])
	return !(isWord(before) && isWord(first)) && !(isWord(last) && isWord(after))
}

// isWord reports whether r is part of a word. A script that writes no spaces
// between words has no word ends to look for.
func isWord(r rune) bool {
	if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}
