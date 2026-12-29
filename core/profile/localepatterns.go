package profile

import (
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/core/model"
)

// MetaLanguage is the metadata key of a finding in words that a reader marked
// as another language than the text's. Its value is the language of the rule
// that raised the finding, which is the language of the words.
const MetaLanguage = "language"

// LocalePatterns returns the prohibited patterns the profile sets for words in
// lang inside a text of another language. The profile's own list is written for
// the language of the text, so it does not apply to them. A channel or a
// persona that supplies its own style replaces every pattern of the profile,
// these included, so the profile sets none where one is in force.
//
// A key of `locales` is one language or one region: `de` sets nothing for words
// in `de-CH`.
func (p *VoiceProfile) LocalePatterns(lang model.LocaleID) []Pattern {
	if p == nil || lang == "" || p.styleReplaced() {
		return nil
	}
	o, _ := matchLocaleOverride(p.Locales, lang)
	return o.ProhibitedPatterns
}

// styleReplaced reports whether the channel or the persona the profile was
// resolved for supplies its own style.
func (p *VoiceProfile) styleReplaced() bool {
	return p.Channels[p.constraintScope.Channel].Style != nil || p.Personas[p.constraintScope.Persona].Style != nil
}

// SpanPatternFindings holds the words of a text that a reader marked as another
// language to the patterns the profile sets for that language (LocalePatterns).
// facts are the span facts of runs and source the language of the text. A
// finding has the language in its metadata (MetaLanguage) and its message, and
// its position is over runs.
func SpanPatternFindings(p *VoiceProfile, runs []model.Run, facts []model.SpanFact, source model.LocaleID) []VoiceFinding {
	var out []VoiceFinding
	text := ""
	for _, f := range facts {
		if !otherLanguage(f, source) {
			continue
		}
		patterns := p.LocalePatterns(model.LocaleID(f.Language))
		if len(patterns) == 0 {
			continue
		}
		if text == "" {
			text = model.RunsText(runs)
		}
		start, _ := f.Range.TextSpan(runs)
		hits := MatchPatternsInRuns(&VoiceProfile{Style: StyleRules{ProhibitedPatterns: patterns}}, f.Range.ExtractRuns(runs))
		for i := range hits {
			hits[i].Start += start
			hits[i].End += start
		}
		// Words in a third language inside these belong to that language.
		hits = slices.DeleteFunc(hits, func(h PatternHit) bool {
			return innermostLanguage(facts, runs, h.Start, h.End) != f.Language
		})
		for _, found := range PatternHitsToFindings(hits, text, runs) {
			out = append(out, inLanguage(found, f.Language))
		}
	}
	return out
}

// HasSpanPatterns reports whether the block has words in another language than
// source that the profile sets patterns for (SpanPatternFindings).
func HasSpanPatterns(p *VoiceProfile, b *model.Block, source model.LocaleID) bool {
	if p == nil || b == nil || len(p.Locales) == 0 {
		return false
	}
	return slices.ContainsFunc(b.SpanFacts(), func(f model.SpanFact) bool {
		return otherLanguage(f, source) && len(p.LocalePatterns(model.LocaleID(f.Language))) > 0
	})
}

// TranslationPatternFindings holds the translation runs, which is in lang, to
// the patterns the profile sets for that language (LocalePatterns). The
// profile's own list is written for the language of the source and does not
// apply here. Every form of a plural and of a select is read. A finding has the
// language in its metadata (MetaLanguage) and its message, and its position is
// over runs.
func TranslationPatternFindings(p *VoiceProfile, runs []model.Run, lang model.LocaleID) []VoiceFinding {
	patterns := p.LocalePatterns(lang)
	if len(patterns) == 0 {
		return nil
	}
	own := &VoiceProfile{Style: StyleRules{ProhibitedPatterns: patterns}}
	var out []VoiceFinding
	for _, r := range model.FormReadings(runs) {
		read := r.Runs()
		hits := MatchPatternsInRuns(own, read)
		// A reading that varies one form repeats the text around it, which is
		// already read in the default reading.
		if r.Varied != nil {
			hits = slices.DeleteFunc(hits, func(h PatternHit) bool {
				return !slices.ContainsFunc(r.ChoicesIn(h.Start, h.End), func(c model.FormChoice) bool { return c.Run == r.Varied.Run })
			})
		}
		for i, f := range PatternHitsToFindings(hits, model.RunsText(read), nil) {
			if hits[i].Spelled == "" {
				f.Position = r.Anchor(hits[i].Start, hits[i].End)
			}
			out = append(out, inLanguage(f, string(lang)))
		}
	}
	return out
}

// inLanguage is the finding f of a rule for lang, with the language in its
// metadata and its message.
func inLanguage(f VoiceFinding, lang string) VoiceFinding {
	f.Metadata[MetaLanguage] = lang
	f.Message = fmt.Sprintf("%s (%s)", f.Message, lang)
	return f
}

// ForSource returns the findings of found that apply to the language of the
// text, and the language of each one it leaves out. A rule written for the
// language of the text says nothing about words in another one, so a finding
// inside such words is left out unless a rule for that language raised it
// (MetaLanguage). found are findings in the source of b.
func ForSource(found []VoiceFinding, b *model.Block, source model.LocaleID) (kept []VoiceFinding, left []string) {
	kept = found[:0:0]
	for _, f := range found {
		if f.Metadata[MetaLanguage] == "" {
			if lang, ok := InOtherLanguage(b, f.Position, source); ok {
				left = append(left, lang)
				continue
			}
		}
		kept = append(kept, f)
	}
	return kept, left
}

// otherLanguage reports whether f marks words in another language than source: a
// different primary language, so words in en-GB belong to a text in en.
func otherLanguage(f model.SpanFact, source model.LocaleID) bool {
	return f.Language != "" && len(f.Range.Path) == 0 && primaryLanguage(f.Language) != primaryLanguage(string(source))
}

// innermostLanguage is the language of the shortest span that holds the bytes
// from start to end of the text of runs.
func innermostLanguage(facts []model.SpanFact, runs []model.Run, start, end int) string {
	lang, size := "", 0
	for _, f := range facts {
		if f.Language == "" || len(f.Range.Path) > 0 {
			continue
		}
		if s, e := f.Range.TextSpan(runs); s <= start && end <= e && (lang == "" || e-s < size) {
			lang, size = f.Language, e-s
		}
	}
	return lang
}
