package constraint

import (
	"encoding/json"
	"testing"

	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/surface"
	_ "github.com/neokapi/neokapi/core/surface/fit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestDecodeRecipeForm(t *testing.T) {
	var c Constraint
	require.NoError(t, yaml.Unmarshal([]byte(`
max_chars: 40
max_lines: 2
kind: button
allowance:
  nb: +15%
  de: 30
  "*": 10%
`), &c))
	assert.Equal(t, 40, c.MaxChars)
	assert.Equal(t, 2, c.MaxLines)
	assert.Equal(t, Percent(15), c.Allowance["nb"])
	assert.Equal(t, Percent(30), c.Allowance["de"])
	assert.Equal(t, Percent(10), c.Allowance["*"])
	require.Error(t, c.ValidateAllowance("defaults.constraints"), "a limit is not set under defaults")
	require.Error(t, c.ValidateSlot("collections[0].content[0].constraints"), "an allowance is not set on an item")
	require.NoError(t, Constraint{Allowance: c.Allowance}.ValidateAllowance("defaults.constraints"))
	require.NoError(t, Constraint{MaxChars: 40, Kind: "button"}.ValidateSlot("collections[0].content[0].constraints"))

	out, err := yaml.Marshal(c)
	require.NoError(t, err)
	assert.Contains(t, string(out), "nb: 15%")

	js, err := json.Marshal(c)
	require.NoError(t, err)
	var back Constraint
	require.NoError(t, json.Unmarshal(js, &back))
	assert.Equal(t, c, back)
}

func TestValidate(t *testing.T) {
	for name, tc := range map[string]struct {
		c    Constraint
		want string
	}{
		"negative chars": {Constraint{MaxChars: -1}, "max_chars"},
		"negative lines": {Constraint{MaxLines: -1}, "max_lines"},
		"bad language":   {Constraint{Allowance: map[string]Percent{"no such": 5}}, "not a language tag"},
		"no room":        {Constraint{Allowance: map[string]Percent{"ja": -100}}, "leaves no room"},
		"bad kind":       {Constraint{Kind: "Big Button"}, "kind"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.c.ValidateSlot("x")
			if len(tc.c.Allowance) > 0 {
				err = tc.c.ValidateAllowance("x")
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
	var p Percent
	require.Error(t, p.UnmarshalYAML(&yaml.Node{Kind: yaml.ScalarNode, Value: "lots"}))

	var c Constraint
	err := yaml.Unmarshal([]byte("modality: screen"), &c)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write it on the channel")
}

func TestForAppliesTheLanguageAllowance(t *testing.T) {
	c := Constraint{MaxChars: 40, MaxLines: 2, Allowance: map[string]Percent{"nb": 15, "pt-BR": 20, "*": 5}}
	assert.Equal(t, 40, c.For("").MaxChars, "the source takes no allowance")
	assert.Equal(t, 46, c.For("nb").MaxChars)
	assert.Equal(t, 46, c.For("nb-NO").MaxChars, "a regional tag falls back to its language")
	assert.Equal(t, 48, c.For("pt_br").MaxChars, "tags compare case- and separator-insensitively")
	assert.Equal(t, 42, c.For("fr").MaxChars, "an unnamed language takes the * entry")
	assert.Equal(t, 2, c.For("nb").MaxLines, "the allowance leaves lines alone")
	assert.Equal(t, "at most 46 characters (40 + 15% for nb), at most 2 lines", c.For("nb").Describe())

	none := Constraint{MaxChars: 40, Allowance: map[string]Percent{"nb": 15}}
	assert.Equal(t, 40, none.For("fr").MaxChars)
}

func TestOverLayersFieldByField(t *testing.T) {
	coarse := Constraint{MaxChars: 60, Modality: ModalityScreen, Allowance: map[string]Percent{"nb": 15, "de": 30}}
	fine := Constraint{MaxChars: 30, Kind: "button", Allowance: map[string]Percent{"de": 35}}
	got := fine.Over(coarse)
	assert.Equal(t, Constraint{
		MaxChars: 30, Kind: "button", Modality: ModalityScreen,
		Allowance: map[string]Percent{"nb": 15, "de": 35},
	}, got)
	assert.Equal(t, Percent(30), coarse.Allowance["de"], "Over leaves its inputs alone")
}

// TestStrictestComparesPerLanguage is the case a field-by-field minimum gets
// wrong: the smallest source limit carries the larger Norwegian allowance, so
// the strictest Norwegian limit comes from the other point.
func TestStrictestComparesPerLanguage(t *testing.T) {
	mobile := Constraint{MaxChars: 40, Allowance: map[string]Percent{"nb": 30}} // nb 52
	desktop := Constraint{MaxChars: 45, MaxLines: 1}                            // nb 45
	got := Strictest(mobile, desktop)

	assert.Equal(t, 40, got.For("").MaxChars)
	assert.Equal(t, 45, got.For("nb").MaxChars)
	assert.Equal(t, 40, got.For("fr").MaxChars)
	assert.Equal(t, 1, got.MaxLines)

	// Either order, the same answer.
	assert.Equal(t, got.For("nb"), Strictest(desktop, mobile).For("nb"))
}

func TestStrictestKeepsEveryKind(t *testing.T) {
	got := Strictest(
		Constraint{Kind: "button", Modality: ModalityScreen},
		Constraint{Kind: "label", Modality: ModalityScreen},
		Constraint{},
	)
	assert.Equal(t, "button, label", got.Kind)
	assert.Equal(t, ModalityScreen, got.Modality)
	assert.True(t, Strictest().IsZero())
	assert.True(t, Strictest(Constraint{}, Constraint{}).IsZero())
}

func TestStrictestRecomputedAllowanceRoundsExactly(t *testing.T) {
	// 7 → 10 is +42.857…%; floor(7 * 0.42857…) must come back as 3, not 2.
	got := Strictest(Constraint{MaxChars: 7, Allowance: map[string]Percent{"de": 100}}, Constraint{MaxChars: 10})
	assert.Equal(t, 10, got.For("de").MaxChars)
}

func TestCountAndExceeds(t *testing.T) {
	chars, lines := Count("Lagre endringer\nnå\n")
	assert.Equal(t, 19, chars)
	assert.Equal(t, 2, lines)
	_, lines = Count("")
	assert.Equal(t, 0, lines)

	l := Constraint{MaxChars: 10, MaxLines: 1}.For("nb")
	assert.Equal(t, []Violation{{Measure: "chars", Count: 18, Max: 10, Fails: true}, {Measure: "lines", Count: 2, Max: 1, Fails: true}}, l.Exceeds("Lagre endringer\nnå"))
	assert.Empty(t, l.Exceeds("Lagre"))
}

func TestFingerprintIsEmptyWithoutConstraints(t *testing.T) {
	assert.Empty(t, Constraint{}.For("nb").Fingerprint())
	a := Constraint{MaxChars: 40, Allowance: map[string]Percent{"nb": 15}}
	b := Constraint{MaxChars: 40, Allowance: map[string]Percent{"nb": 20}}
	assert.NotEqual(t, a.For("nb").Fingerprint(), b.For("nb").Fingerprint())
	assert.Equal(t, a.For("de").Fingerprint(), b.For("de").Fingerprint(), "another language's allowance does not move this one")
}

func TestFromBlock(t *testing.T) {
	b := &model.Block{DisplayHint: &model.DisplayHint{MaxLength: 24, ContentType: "Button"}}
	assert.Equal(t, Constraint{MaxChars: 24, Kind: "button"}, FromBlock(b))

	xliff := &model.Block{Properties: map[string]string{PropMaxWidth: "12", PropSizeUnit: "char"}}
	assert.Equal(t, 12, FromBlock(xliff).MaxChars)

	pixels := &model.Block{Properties: map[string]string{PropMaxWidth: "120"}}
	assert.True(t, FromBlock(pixels).IsZero(), "a maxwidth with no size-unit is pixels in XLIFF 1.2")

	jsonUnit := &model.Block{Properties: map[string]string{PropMaxWidth: "8", PropJSONSizeUnit: "char"}}
	assert.Equal(t, 8, FromBlock(jsonUnit).MaxChars)

	both := &model.Block{DisplayHint: &model.DisplayHint{MaxLength: 24}, Properties: map[string]string{PropMaxWidth: "12", PropSizeUnit: "char"}}
	assert.Equal(t, 12, FromBlock(both).MaxChars, "the smaller of two facts")

	got := ForBlock(Constraint{MaxChars: 30, Allowance: map[string]Percent{"nb": 15}}, xliff)
	assert.Equal(t, 12, got.For("").MaxChars, "the block fact is stricter than the point")
	assert.Equal(t, 13, got.For("nb").MaxChars, "and the point's allowance applies to it")
	assert.True(t, FromBlock(nil).IsZero())
}

func phone() *surface.Profile {
	return &surface.Profile{
		ID: "phone", FormFactor: "phone", Modality: surface.ModalityScreen,
		Slots: map[string]surface.Slot{
			"button":  {MaxChars: 20, MaxLines: 1},
			"heading": {MaxChars: 30, Fails: true},
			"toast":   {MaxChars: 30, Fails: true, Advisory: true},
		},
	}
}

func TestGuidanceReportsAndHardLimitsFail(t *testing.T) {
	point := Constraint{Surface: "phone", Profile: phone(), Allowance: map[string]Percent{"nb": 15}}

	button := Resolve(point, Constraint{}, BlockRef{Key: "button.save"}).For("nb")
	assert.Equal(t, "button", button.Kind, "the kind read from the key, among the kinds the surface declares")
	require.NotNil(t, button.Guide)
	assert.Equal(t, 23, button.Guide.MaxChars)
	v := button.Exceeds("Lagre alle endringene nå")
	require.Len(t, v, 1)
	assert.Equal(t, Violation{Measure: MeasureChars, Count: 24, Max: 23, Guidance: true}, v[0], "guidance reports")

	hard := Resolve(point, Constraint{MaxChars: 20}, BlockRef{Key: "button.save"}).For("nb")
	v = hard.Exceeds("Lagre alle endringene nå")
	require.Len(t, v, 1, "one overrun is one violation")
	assert.True(t, v[0].Fails)
	assert.False(t, v[0].Guidance)

	heading := Resolve(point, Constraint{Kind: "heading"}, BlockRef{}).For("")
	assert.True(t, heading.Exceeds(strings.Repeat("x", 31))[0].Fails, "a slot marked fails: true fails")
	toast := Resolve(point, Constraint{Kind: "toast"}, BlockRef{}).For("")
	assert.False(t, toast.Exceeds(strings.Repeat("x", 31))[0].Fails, "advisory beside fails still wins")

	assert.Empty(t, Resolve(point, Constraint{}, BlockRef{Key: "greeting.hello"}).Kind, "a key naming no declared kind")
	assert.Equal(t, "button", Resolve(Constraint{Kind: "label"}, Constraint{Kind: "button"}, BlockRef{}).Kind, "the element's kind outranks a context file's")
}

func TestSpeechGuidanceCountsWordsAndSeconds(t *testing.T) {
	p := &surface.Profile{ID: "speaker", Modality: surface.ModalitySpeech, WordsPerMinute: 120,
		Slots: map[string]surface.Slot{"body": {MaxWords: 10, MaxSeconds: 4}}}
	l := Constraint{Kind: "body", Surface: "speaker", Profile: p}.For("")
	v := l.Exceeds("one two three four five six seven eight nine")
	require.Len(t, v, 1)
	assert.Equal(t, MeasureSeconds, v[0].Measure, "9 words at 120 per minute is 5 seconds")
	assert.Contains(t, l.Describe(), "about 4 seconds spoken")
}

func TestDescribeNamesSurfaceKindAndGuidance(t *testing.T) {
	c := Constraint{MaxChars: 20, Kind: "button", Surface: "phone", Profile: phone(), Allowance: map[string]Percent{"nb": 15}}
	assert.Equal(t, "at most 23 characters (20 + 15% for nb); element: button, surface: phone, modality: screen; "+
		"guidance for a button on this surface: about 23 characters (20 + 15% for nb), 1 line", c.For("nb").Describe())

	a := c.For("nb").Fingerprint()
	c.Profile.Slots["button"] = surface.Slot{MaxChars: 18}
	assert.NotEqual(t, a, c.For("nb").Fingerprint(), "a changed guidance moves the fingerprint")
}

// With a surface measure and the fit measurer registered, a slot's max_lines
// is held to the lines the text wraps to; without a measure, to its breaks.
func TestLineGuidanceMeasuresRenderedFit(t *testing.T) {
	// Go Mono is a little over 0.6em a glyph: 121px at 10px holds 20 of them.
	measured := &surface.Profile{ID: "watch", Measure: &surface.Measure{WidthPx: 121, FontFamily: "Menlo", FontSize: 10},
		Slots: map[string]surface.Slot{"label": {MaxLines: 1}}}
	l := Constraint{Kind: "label", Surface: "watch", Profile: measured}.For("")
	require.NotNil(t, l.Guide.Measure)
	assert.Empty(t, l.Exceeds("Twenty glyphs fit ok"), "twenty glyphs fill the line exactly")
	v := l.Exceeds("Twenty-one glyphs, no")
	require.Len(t, v, 1)
	assert.Equal(t, Violation{Measure: MeasureLines, Count: 2, Max: 1, Guidance: true, Rendered: true}, v[0])

	counted := measured.Clone()
	counted.Measure = nil
	l = Constraint{Kind: "label", Surface: "watch", Profile: counted}.For("")
	assert.Nil(t, l.Guide.Measure)
	assert.Empty(t, l.Exceeds("Twenty-one glyphs, no"), "without a measure, one line is one line however long")

	assert.Contains(t, Constraint{Kind: "label", Surface: "watch", Profile: measured}.For("").GuideText(), "1 line at 121px in Menlo 10px")
	assert.NotEqual(t, measured.Digest(), counted.Digest(), "the measure is part of the guidance a fingerprint covers")
}
