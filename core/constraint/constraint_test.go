package constraint

import (
	"encoding/json"
	"testing"

	"github.com/neokapi/neokapi/core/model"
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
modality: screen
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
	require.NoError(t, c.Validate("defaults.constraints"))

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
		"negative chars":   {Constraint{MaxChars: -1}, "max_chars"},
		"negative lines":   {Constraint{MaxLines: -1}, "max_lines"},
		"bad language":     {Constraint{MaxChars: 10, Allowance: map[string]Percent{"no such": 5}}, "not a language tag"},
		"no room":          {Constraint{MaxChars: 10, Allowance: map[string]Percent{"ja": -100}}, "leaves no room"},
		"bad kind":         {Constraint{Kind: "Big Button"}, "kind"},
		"unknown modality": {Constraint{Modality: "print"}, "modality"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.c.Validate("x")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
	var p Percent
	require.Error(t, p.UnmarshalYAML(&yaml.Node{Kind: yaml.ScalarNode, Value: "lots"}))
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
	assert.Equal(t, []Violation{{Measure: "chars", Count: 18, Max: 10}, {Measure: "lines", Count: 2, Max: 1}}, l.Exceeds("Lagre endringer\nnå"))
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
	assert.Equal(t, 12, got.For("nb").MaxChars, "the block fact is stricter than the point")
	assert.True(t, FromBlock(nil).IsZero())
}
