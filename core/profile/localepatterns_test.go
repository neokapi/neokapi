package profile

import (
	"encoding/json"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// languageVoice is a voice with patterns of its own and what it sets for German,
// Norwegian and French.
const languageVoice = `name: House
style:
  sentence_length: short
  contractions: always
  active_voice: true
  prohibited_patterns:
    - regex: '\bleverage\b'
  required_patterns:
    - regex: 'Example Ltd'
locales:
  de:
    sentence_length: medium
    contractions: never
    active_voice: false
    prohibited_patterns:
      - regex: '\bsynergie\b'
        description: Say what it does
        fails: true
  nb:
    prohibited_patterns: []
  fr:
    formality: formal
channels:
  push:
    style:
      sentence_length: short
`

func parsedVoice(t *testing.T, src string) *VoiceProfile {
	t.Helper()
	var p VoiceProfile
	require.NoError(t, yaml.Unmarshal([]byte(src), &p))
	require.Empty(t, Blocking(ValidateProfile(&p)))
	return &p
}

func regexes(patterns []Pattern) []string {
	out := []string{}
	for _, p := range patterns {
		out = append(out, p.Regex)
	}
	return out
}

func TestResolveProfile_StyleOfALanguage(t *testing.T) {
	p := parsedVoice(t, languageVoice)
	for name, tc := range map[string]struct {
		locale, channel              string
		sentences, contractions      string
		active                       bool
		prohibited, required, forLoc []string
	}{
		"no language":           {"", "", "short", "always", true, []string{`\bleverage\b`}, []string{"Example Ltd"}, []string{}},
		"a list of its own":     {"de", "", "medium", "never", false, []string{`\bsynergie\b`}, []string{"Example Ltd"}, []string{`\bsynergie\b`}},
		"an empty list":         {"nb", "", "short", "always", true, []string{}, []string{"Example Ltd"}, []string{}},
		"nothing for the style": {"fr", "", "short", "always", true, []string{`\bleverage\b`}, []string{"Example Ltd"}, []string{}},
		"a region":              {"de-CH", "", "short", "always", true, []string{`\bleverage\b`}, []string{"Example Ltd"}, []string{}},
		"a channel's own style": {"de", "push", "short", "", false, []string{}, []string{}, []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			got := ResolveProfile(p, model.LocaleID(tc.locale), tc.channel, "")
			assert.Equal(t, tc.sentences, got.Style.SentenceLength)
			assert.Equal(t, tc.contractions, got.Style.Contractions)
			assert.Equal(t, tc.active, got.Style.ActiveVoice)
			assert.Equal(t, tc.prohibited, regexes(got.Style.ProhibitedPatterns))
			assert.Equal(t, tc.required, regexes(got.Style.RequiredPatterns))
			// The patterns for words in the language are the same ones, with the
			// voice resolved for the language of the text.
			assert.Equal(t, tc.forLoc, regexes(ResolveProfile(p, "", tc.channel, "").LocalePatterns(model.LocaleID(tc.locale))))
		})
	}
}

func TestLocaleOverride_EmptyListIsKept(t *testing.T) {
	p := parsedVoice(t, languageVoice)
	viaYAML, err := yaml.Marshal(p)
	require.NoError(t, err)
	viaJSON, err := json.Marshal(p)
	require.NoError(t, err)
	for name, read := range map[string]func(*VoiceProfile) error{
		"yaml": func(into *VoiceProfile) error { return yaml.Unmarshal(viaYAML, into) },
		"json": func(into *VoiceProfile) error { return json.Unmarshal(viaJSON, into) },
	} {
		t.Run(name, func(t *testing.T) {
			var again VoiceProfile
			require.NoError(t, read(&again))
			assert.NotNil(t, again.Locales["nb"].ProhibitedPatterns, "an empty list turns the voice's list off")
			assert.Empty(t, again.Locales["nb"].ProhibitedPatterns)
			assert.Nil(t, again.Locales["fr"].ProhibitedPatterns, "a list that is not set stays so")
			assert.Equal(t, p.Locales, again.Locales)
		})
	}
	assert.Equal(t, p.Locales, p.Clone().Locales)
}

func TestValidateProfile_LanguagePart(t *testing.T) {
	src := `name: House
locales:
  de:
    sentence_length: endless
    contractions: often
    person_pov: fourth
    formality: stately
    prohibited_patterns:
      - regex: '('
    required_patterns:
      - regex: ''
channels:
  push:
    style:
      sentence_length: short
`
	var p VoiceProfile
	require.NoError(t, yaml.Unmarshal([]byte(src), &p))
	var blocking, advisory []string
	for _, problem := range ValidateProfile(&p) {
		if problem.Warning {
			advisory = append(advisory, problem.Field)
		} else {
			blocking = append(blocking, problem.Field)
		}
	}
	assert.Equal(t, []string{
		"locales.de.sentence_length", "locales.de.contractions",
		"locales.de.prohibited_patterns[0].regex", "locales.de.required_patterns[0].regex",
	}, blocking)
	assert.Equal(t, []string{"channels.push.style", "locales.de.formality", "locales.de.person_pov"}, advisory)
}

// markedBlock is an English block with German words that a reader marked, and
// English words inside those.
func markedBlock() *model.Block {
	b := model.NewBlock("b1", "We leverage Die Synergie und leverage hier now")
	runs := b.SourceRuns()
	b.MarkSpanLanguage(model.RangeAnchorForBytes(runs, len("We leverage "), len("We leverage Die Synergie und leverage hier")), "de")
	b.MarkSpanLanguage(model.RangeAnchorForBytes(runs, len("We leverage Die Synergie und "), len("We leverage Die Synergie und leverage")), "en")
	return b
}

func TestSpanPatternFindings(t *testing.T) {
	p := parsedVoice(t, languageVoice)
	p.Locales["de"].ProhibitedPatterns[0].Regex = `(?i)\b(synergie|leverage)\b`
	b := markedBlock()

	found := SpanPatternFindings(p, b.SourceRuns(), b.SpanFacts(), "en")
	require.Len(t, found, 1, "words of a third language inside the German ones are not German")
	assert.Equal(t, "Synergie", found[0].OriginalText)
	assert.Equal(t, "Prohibited pattern: Say what it does (de)", found[0].Message)
	assert.Equal(t, "de", found[0].Metadata[MetaLanguage])
	assert.True(t, found[0].Fails)
	start, end := found[0].Position.TextSpan(b.SourceRuns())
	assert.Equal(t, "Synergie", b.SourceText()[start:end])

	assert.True(t, HasSpanPatterns(p, b, "en"))
	assert.False(t, HasSpanPatterns(p, b, "de"), "German words in a German text are not in another language")
	assert.Empty(t, SpanPatternFindings(p, b.SourceRuns(), b.SpanFacts(), "de-AT"))
	assert.False(t, HasSpanPatterns(ResolveProfile(p, "", "push", ""), b, "en"), "the channel has a style of its own")
}

func TestForSource(t *testing.T) {
	p := parsedVoice(t, languageVoice)
	b := markedBlock()
	found := PatternFindings(p, b.SourceText(), b.SourceRuns())
	require.Len(t, found, 2, "the voice's own pattern matches both")
	found = append(found, SpanPatternFindings(p, b.SourceRuns(), b.SpanFacts(), "en")...)

	kept, left := ForSource(found, b, "en")
	require.Len(t, kept, 1)
	assert.Equal(t, "leverage", kept[0].OriginalText)
	start, _ := kept[0].Position.TextSpan(b.SourceRuns())
	assert.Equal(t, len("We "), start)
	assert.Equal(t, []string{"de"}, left)
}

func TestTranslationPatternFindings(t *testing.T) {
	p := parsedVoice(t, languageVoice)
	p.Locales["de"].ProhibitedPatterns[0].Regex = `(?i)\bsynergie\b`
	text := func(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }

	found := TranslationPatternFindings(p, []model.Run{text("Wir leverage die Synergie")}, "de")
	require.Len(t, found, 1, "the voice's own list is not applied to a translation")
	assert.Equal(t, "Synergie", found[0].OriginalText)
	assert.Equal(t, "Prohibited pattern: Say what it does (de)", found[0].Message)

	plural := []model.Run{text("Mehr Synergie: "), {Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
		model.PluralOne:   {text("eine Datei")},
		model.PluralOther: {text("Dateien mit Synergie")},
	}}}}
	assert.Len(t, TranslationPatternFindings(p, plural, "de"), 2, "each form is read, and the text around it once")

	for _, lang := range []model.LocaleID{"nb", "fr", "de-CH", ""} {
		assert.Empty(t, TranslationPatternFindings(p, plural, lang), lang)
	}
	assert.Empty(t, TranslationPatternFindings(nil, plural, "de"))
}
