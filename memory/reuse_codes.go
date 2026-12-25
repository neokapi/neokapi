package memory

import (
	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/model"
)

// Reuse is an approved answer as a fill writes it for a text with the same
// words.
type Reuse struct {
	Match
	// Target is the approved translation with the inline codes of the text it
	// is written for, and its entity values.
	Target []model.Run
	// Recoded says that a code of the text holds something else than it did in
	// the text the translation was approved for, such as a link to another
	// address. The words of Target are approved, and Target as a whole is not.
	// Its Score is ScoreNearExact at most.
	Recoded bool
}

// ReuseFor returns the best of matches that a fill may write for the text
// source, with the codes of that text (edit.WithCodesOf). As FirstReusable does, it
// passes over a translation that writes other placeholders in its text. It
// also passes over one that changed text the source keeps as written, and one
// that would still name what another text names (Match.NamedFor).
//
// matches come ranked, as a lookup returns them. Among the exact answers, and
// among the cosmetic edits, one approved with the codes of source comes before
// one that takes them over. Several translations of the same words are
// ambiguous only where none, or more than one, was approved with these codes.
func ReuseFor(matches []Match, source []model.Run, sourceLocale, targetLocale model.LocaleID) (Reuse, bool) {
	text := model.RunsText(source)
	var best Reuse
	found := false
	sameCodes := map[string]bool{}
	for _, m := range matches {
		if found && !best.Recoded && !best.Ambiguous {
			break // no later answer ranks above it
		}
		if !model.RunsHaveContent(m.Entry.Variant(targetLocale)) || !SameTextPlaceholders(text, m.Entry.Variant(targetLocale)) {
			continue
		}
		answer, named := m.NamedFor(source, sourceLocale, targetLocale)
		if !named {
			continue
		}
		target, recoded, ok := edit.WithCodesOf(source, m.Entry.Variant(sourceLocale), answer, targetLocale)
		if !ok || len(model.MissingProtectedText(source, target)) > 0 {
			continue
		}
		exact := m.MatchType.IsExact()
		if recoded {
			m.Score = min(m.Score, ScoreNearExact)
		} else if exact {
			sameCodes[m.Entry.VariantText(targetLocale)] = true
		}
		if !found || (best.Recoded && !recoded && best.MatchType.IsExact() == exact) {
			best, found = Reuse{Match: m, Target: target, Recoded: recoded}, true
		}
	}
	if found && !best.Recoded && best.MatchType.IsExact() && len(sameCodes) == 1 {
		best.Ambiguous = false
	}
	return best, found
}
