package memory

import (
	"slices"

	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/model"
)

// ReuseOptions is the lookup an automatic fill makes: the exact tiers and
// cosmetic edits of an approved source (LookupOptions.ExactOrCosmetic), wide
// enough that ReuseFor finds the answer approved with the links of the text
// among the many a short sentence can have.
func ReuseOptions(point string) LookupOptions {
	return LookupOptions{ExactOrCosmetic: true, MaxResults: reuseCandidates, Point: point}
}

// reuseCandidates bounds the answers one automatic lookup returns. A store
// reads as many for one exact key (exactVariantIDs), so the bound costs no
// query.
const reuseCandidates = 200

// FirstReusable returns the best of matches that an automatic fill may write
// for a source whose text is sourceText: the first whose target in
// targetLocale writes the same placeholders as text (SameTextPlaceholders).
// matches come ranked, as a lookup returns them.
func FirstReusable(matches []Match, sourceText string, targetLocale model.LocaleID) (Match, bool) {
	want := textPlaceholders(sourceText)
	for _, m := range matches {
		if slices.Equal(want, textPlaceholders(model.RunsText(m.Entry.Variant(targetLocale)))) {
			return m, true
		}
	}
	return Match{}, false
}

// SameTextPlaceholders reports whether target writes the same placeholders as
// text ({{name}}, %s, <b>) as sourceText does. A reader that keeps a variable
// as text gives the inline-code check nothing to compare, so an automatic fill
// compares the text as well and never reuses an answer that drops, adds or
// renames one.
func SameTextPlaceholders(sourceText string, target []model.Run) bool {
	return slices.Equal(textPlaceholders(sourceText), textPlaceholders(model.RunsText(target)))
}

// textPlaceholders returns the placeholders a text writes as text
// (edit.Placeholders), sorted, so two texts compare by the set they carry.
func textPlaceholders(text string) []string {
	p := edit.Placeholders(text)
	slices.Sort(p)
	return p
}
