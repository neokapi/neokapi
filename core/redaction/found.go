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
	values []withheldWording
}

// Add keeps value, which category names.
func (f *FoundValues) Add(value, category string) {
	w := wordingOf(value)
	if w.text == "" {
		return
	}
	w.apart = !joins(w.text)
	f.mu.Lock()
	defer f.mu.Unlock()
	if slices.ContainsFunc(f.values, func(v withheldWording) bool { return v.text == w.text }) {
		return
	}
	f.values = append(f.values, withheldWording{w, category})
	// Longest first, so a value inside another is found as the longer one.
	slices.SortStableFunc(f.values, func(a, b withheldWording) int { return cmp.Compare(len(b.text), len(a.text)) })
}

// Name identifies the detector for diagnostics.
func (f *FoundValues) Name() string { return "found" }

// Detect returns the values that stand in text. A short value, or one with no
// letter in it, is found as a word of its own only: "Ann" is not found in
// "Announcement". A longer one is found inside a word too, since a language can
// add an ending to it or join it to another word. So is one in a script without
// capitals, where two letters are a whole name.
func (f *FoundValues) Detect(_ context.Context, text string, _ model.LocaleID) ([]Match, error) {
	return NormalizeMatches(f.detectIn(fold(&reading{text: text}))), nil
}

func (f *FoundValues) detectIn(text *folded) []Match {
	f.mu.RLock()
	defer f.mu.RUnlock()
	var out []Match
	for _, v := range f.values {
		out = append(out, text.find(v.wording, v.category)...)
	}
	return out
}

// joins reports whether value can be told apart inside a word.
func joins(value string) bool {
	return utf8.RuneCountInString(value) >= 5 && strings.ContainsFunc(value, unicode.IsLetter) ||
		strings.ContainsFunc(value, func(r rune) bool { return unicode.IsLetter(r) && !hasCase(r) })
}
