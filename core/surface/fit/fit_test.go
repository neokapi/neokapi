package fit

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/surface"
)

func TestImportRegistersTheMeasurer(t *testing.T) {
	assert.IsType(t, Measurer{}, surface.RegisteredMeasurer())
}

func TestLines(t *testing.T) {
	// Go Mono: a glyph is 0.6001em, so 121px at 10px holds 20 glyphs.
	mono := surface.Measure{WidthPx: 121, FontFamily: "JetBrains Mono", FontSize: 10}
	// Go Regular: "i" is about 0.25em and "M" about 0.83em.
	sans := surface.Measure{WidthPx: 100, FontFamily: "Inter", FontSize: 10}
	for _, tc := range []struct {
		name string
		text string
		m    surface.Measure
		want int
	}{
		{"empty text has no lines", "", mono, 0},
		{"a trailing break opens no line", "short\n", mono, 1},
		{"twenty glyphs fill one line", strings.Repeat("x", 20), mono, 1},
		{"a word wider than the line breaks inside", strings.Repeat("x", 41), mono, 3},
		{"wraps at the space", "Twenty glyphs fit ok and then more", mono, 2},
		{"a break starts a line, and an empty line counts", "one\n\nthree", mono, 3},
		{"runs of spaces collapse", "aaaaaaaaaa          bbbbbbbbb", mono, 1},
		{"narrow glyphs fit more", strings.Repeat("i", 40), sans, 1},
		{"wide glyphs fit fewer", strings.Repeat("M", 13), sans, 2},
		{"a wide character breaks anywhere", strings.Repeat("漢", 25), sans, 3},
		{"a larger font wraps sooner", "Twenty glyphs fit ok", surface.Measure{WidthPx: 121, FontFamily: "Menlo", FontSize: 12}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, err := Measurer{}.Lines(tc.text, tc.m)
			require.NoError(t, err)
			assert.Equal(t, tc.want, n)
		})
	}
}

func TestLinesNeedsAWidthAndAFontSize(t *testing.T) {
	_, err := Measurer{}.Lines("x", surface.Measure{FontSize: 16})
	require.Error(t, err)
	_, err = Measurer{}.Lines("x", surface.Measure{WidthPx: 320})
	require.Error(t, err)
}
