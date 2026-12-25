package model

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	red    = RGB(0xff, 0, 0)
	yellow = RGB(0xff, 0xff, 0)
)

func TestParseColor(t *testing.T) {
	for in, want := range map[string]string{"FF0000": "#ff0000", "#1f3864": "#1f3864", "ABCDEF": "#abcdef"} {
		c, ok := ParseColor(in)
		require.True(t, ok, in)
		assert.Equal(t, want, c.Value)
		r, g, b, ok := c.Components()
		require.True(t, ok)
		assert.Equal(t, c, RGB(r, g, b))
	}
	for _, in := range []string{"", "auto", "red", "fff", "#fff", "##ff0000", "ff00000", "gg0000", "ff0000;x", "red;background:url(//a)", "ffﬀ", " ff0000", strings.Repeat("f", 1<<20)} {
		_, ok := ParseColor(in)
		assert.False(t, ok, "%.40q", in)
	}
}

func TestAppearance_OnlyKnownValues(t *testing.T) {
	var a AppearanceAnnotation
	require.NoError(t, json.Unmarshal([]byte(`{"align":"center;x","size":"9em","color":{"value":"red;background:url(//a)","theme":"accent1"},
		"background":{"value":"#FFFF00","theme":"accent9"},"cellBackground":{"value":"","theme":"dark1"}}`), &a))
	b := NewBlock("1", "Text")
	b.SetAnno(AnnoAppearance, &a)
	assert.Equal(t, AppearanceAnnotation{Background: yellow}, b.Appearance())
	assert.True(t, NewBlock("2", "Text").Appearance().IsZero())
}

func TestSizeAgainst(t *testing.T) {
	for ratio, want := range map[float64]TextSize{
		0: "", -1: "", 0.5: SizeXSmall, 0.7: SizeXSmall, 0.8: SizeSmall, 0.9: SizeSmall, 0.95: "", 1: "", 1.1: "",
		1.15: SizeLarge, 1.4: SizeLarge, 1.5: SizeXLarge, 1.9: SizeXLarge, 2: SizeXXLarge, 9: SizeXXLarge,
	} {
		assert.Equal(t, want, SizeAgainst(ratio), "%v", ratio)
	}
}

// drawn writes a block's appearance down: the block's own, and each span with
// its words.
func drawn(b *Block) (whole string, spans []string) {
	show := func(a AppearanceAnnotation) string {
		return strings.Join(slices.DeleteFunc([]string{string(a.Align), a.Color.Value, "on " + a.Background.Value, string(a.Size)},
			func(s string) bool { return s == "" || s == "on " }), " ")
	}
	if o := b.OverlayOf(OverlayAppearance); o != nil {
		for _, s := range o.Spans {
			spans = append(spans, RunsText(s.Range.ExtractRuns(b.SourceRuns()))+"="+show(*s.Value.(*AppearanceAnnotation)))
		}
	}
	return show(b.Appearance()), spans
}

func TestMarkAppearance(t *testing.T) {
	for _, c := range []struct {
		name  string
		looks []Look
		whole string
		spans []string
	}{
		{"nothing", nil, "", nil},
		{"the default", []Look{{End: 13}}, "", nil},
		{"all of it", []Look{{End: 13, Color: red}}, "#ff0000", nil},
		{"all of it in pieces", []Look{{End: 2, Color: red}, {End: 5, Color: red}, {End: 13, Color: red}}, "#ff0000", nil},
		{"one word", []Look{{End: 4}, {End: 7, Color: red}, {End: 13}}, "", []string{"two=#ff0000"}},
		{"a word in pieces", []Look{{End: 4}, {End: 5, Color: red}, {End: 7, Color: red}, {End: 13}}, "", []string{"two=#ff0000"}},
		{"the space between has another colour", []Look{{End: 3, Color: red}, {End: 4}, {End: 13, Color: red}}, "#ff0000", nil},
		{"the space between has no background", []Look{{End: 3, Background: yellow}, {End: 4}, {End: 13, Background: yellow}}, "",
			[]string{"one=on #ffff00", "two three=on #ffff00"}},
		{"what all words have is on the block", []Look{{End: 4, Color: red}, {End: 7, Color: red, Background: yellow}, {End: 13, Color: red}}, "#ff0000",
			[]string{"two=on #ffff00"}},
		{"past the end", []Look{{End: 4}, {End: 99, Size: SizeLarge}, {End: 100, Color: red}}, "", []string{"two three=large"}},
		{"the rest is the default", []Look{{End: 3, Color: red}}, "", []string{"one=#ff0000"}},
		{"not a colour", []Look{{End: 13, Color: Color{Value: "red"}}}, "", nil},
	} {
		b := NewBlock("1", "one two three")
		b.MarkAppearance(AppearanceAnnotation{}, c.looks)
		whole, spans := drawn(b)
		assert.Equal(t, c.whole, whole, c.name)
		assert.Equal(t, c.spans, spans, c.name)
	}
}

// White space at the start takes the look of the first words.
func TestMarkAppearance_SpaceFirst(t *testing.T) {
	b := NewBlock("1", "  one two")
	b.MarkAppearance(AppearanceAnnotation{}, []Look{{End: 1}, {End: 2, Size: SizeSmall}, {End: 9, Color: red}})
	whole, spans := drawn(b)
	assert.Equal(t, "#ff0000", whole)
	assert.Empty(t, spans)
}

// The ranges are those RangeAnchor gives, with codes between the words.
func TestMarkAppearance_Ranges(t *testing.T) {
	b := NewRunsBlock("1", []Run{
		{Text: &TextRun{Text: "ønæ "}}, {PcOpen: &PcOpenRun{ID: "1", Type: "fmt:bold"}}, {Text: &TextRun{Text: "two"}},
		{PcClose: &PcCloseRun{ID: "1", Type: "fmt:bold"}}, {Ph: &PlaceholderRun{ID: "2", Type: "struct:tab"}}, {Text: &TextRun{Text: " three"}},
	})
	b.MarkAppearance(AppearanceAnnotation{Align: AlignEnd}, []Look{{End: 2}, {End: 4, Color: red}, {End: 7, Color: yellow}, {End: 9}, {End: 13, Color: red}})
	var got []Anchor
	for _, s := range b.OverlayOf(OverlayAppearance).Spans {
		got = append(got, s.Range)
		assert.True(t, s.Range.InBounds(b.SourceRuns()))
	}
	runs := b.SourceRuns()
	assert.Equal(t, []Anchor{RangeAnchor(runs, 2, 4), RangeAnchor(runs, 4, 7), RangeAnchor(runs, 9, 13)}, got)
	assert.Equal(t, AlignEnd, b.Appearance().Align)
}

// The appearance changes nothing a text is known by.
func TestMarkAppearance_BesideTheText(t *testing.T) {
	plain, colored := NewBlock("1", "one two three"), NewBlock("1", "one two three")
	colored.MarkAppearance(AppearanceAnnotation{Align: AlignCenter, CellBackground: yellow}, []Look{{End: 3, Color: red}, {End: 13}})
	assert.Equal(t, ComputeIdentity(plain), ComputeIdentity(colored))
	assert.Equal(t, plain.SourceRuns(), colored.SourceRuns())
}

func TestAppearance_JSON(t *testing.T) {
	a := &AppearanceAnnotation{Align: AlignCenter, Color: Color{Value: "#1f3864", Theme: ThemeAccent1}, Size: SizeLarge, CellBackground: yellow}
	data, err := json.Marshal(a)
	require.NoError(t, err)
	assert.JSONEq(t, `{"align":"center","color":{"value":"#1f3864","theme":"accent1"},"size":"large","cellBackground":{"value":"#ffff00"}}`, string(data))
	assert.Equal(t, a, DecodePayload(AnnoAppearance, data))
}

// What a reader draws is checked again: a payload can come from a file, a
// plugin or another machine.
func TestTextLooks(t *testing.T) {
	b := NewRunsBlock("1", []Run{{Text: &TextRun{Text: "ønæ "}}, {Ph: &PlaceholderRun{ID: "1"}}, {Text: &TextRun{Text: "two"}}})
	at := func(from, to RunPos) Anchor { return SpanAnchor(from, to) }
	b.Overlays = append(b.Overlays, Overlay{Type: OverlayAppearance, Spans: []Span{
		{Range: at(RunPos{Run: 0, Offset: 1}, RunPos{Run: 0, Offset: 3}), Value: &AppearanceAnnotation{Color: red, Align: AlignEnd}},
		{Range: at(RunPos{Run: 0}, RunPos{Run: 0, Offset: 5}), Value: &AppearanceAnnotation{Color: red}},
		{Range: at(RunPos{Run: 7}, RunPos{Run: 9}), Value: &AppearanceAnnotation{Color: red}},
		{Range: at(RunPos{Run: 2}, RunPos{Run: 2, Offset: 3}), Value: &AppearanceAnnotation{
			Background: Color{Value: "red;background:url(https://example.com/x)"}, Size: "9000px"}},
		{Range: at(RunPos{Run: 2}, RunPos{Run: 2, Offset: 3}), Value: &NoteAnnotation{Text: "no look"}},
		{Range: at(RunPos{Run: 2}, RunPos{Run: 2, Offset: 3})},
		{Range: at(RunPos{Run: 2}, RunPos{Run: 2, Offset: 3}), Value: &AppearanceAnnotation{Background: Color{Value: "#FFFF00", Theme: "javascript:"}}},
	}})
	assert.Equal(t, []TextLook{
		{Span: at(RunPos{Run: 0, Offset: 1}, RunPos{Run: 0, Offset: 3}), Color: red},
		{Span: at(RunPos{Run: 2}, RunPos{Run: 2, Offset: 3}), Background: yellow},
	}, b.TextLooks())
	assert.Nil(t, NewBlock("1", "plain").TextLooks())
}
