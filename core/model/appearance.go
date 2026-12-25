package model

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/bidi"
)

// Appearance is how a document shows a text: its alignment, its colours and its
// size. It stands beside the text and never in it. It adds no inline code, and
// no content hash, block key, memory key or prompt holds it.
//
// What a text shows as a whole is a payload on the block (AnnoAppearance). What
// only some of its words show is an overlay over them (OverlayAppearance) whose
// spans carry the same payload. Both describe the edition the block was read
// in. A reader records the colours and sizes that apply after the document's
// styles and theme, and leaves out what the document shows by default, so a
// plain text has no appearance at all. MarkAppearance does the recording for
// every reader.

// AnnoAppearance is the block annotation that carries an *AppearanceAnnotation.
const AnnoAppearance = "appearance"

// OverlayAppearance marks words that look different from the rest of their
// block. Each span carries an *AppearanceAnnotation under Value.
const OverlayAppearance OverlayType = "appearance"

// Align is the alignment of a block, by the direction its text runs in.
type Align string

// The alignments. An absent one is the default, the start.
const (
	AlignStart   Align = "start"
	AlignCenter  Align = "center"
	AlignEnd     Align = "end"
	AlignJustify Align = "justify"
)

// Aligns lists the alignments, in the order they are documented.
var Aligns = []Align{AlignStart, AlignCenter, AlignEnd, AlignJustify}

// AlignAt names the alignment of a text at the left or the right of its place, by
// the direction the text runs in. The side it starts at is the default, "".
func AlignAt(right bool, text string) Align {
	if right == RunsFromRight(text) {
		return ""
	}
	return AlignEnd
}

// RunsFromRight reports whether the first letter of text is of a script that runs
// from right to left. It gives up on a text that has none for long, because a
// text can be asked about for each of its cells.
func RunsFromRight(text string) bool {
	for i, r := range text {
		if i >= 200 {
			return false
		}
		p, _ := bidi.LookupRune(r)
		switch p.Class() {
		case bidi.L:
			return false
		case bidi.R, bidi.AL:
			return true
		}
	}
	return false
}

// TextSize is the size of a text against the body text of its document.
type TextSize string

// The sizes. An absent one is about the size of the body text. A heading has
// its size from its role, so its reader records none for it.
const (
	SizeXSmall  TextSize = "x-small"
	SizeSmall   TextSize = "small"
	SizeLarge   TextSize = "large"
	SizeXLarge  TextSize = "x-large"
	SizeXXLarge TextSize = "xx-large"
)

// TextSizes lists the sizes from the smallest to the largest.
var TextSizes = []TextSize{SizeXSmall, SizeSmall, SizeLarge, SizeXLarge, SizeXXLarge}

// SizeAgainst names a size by its ratio to the body text, or gives "" for one
// that is about the same.
func SizeAgainst(ratio float64) TextSize {
	switch {
	case ratio <= 0:
		return ""
	case ratio <= 0.7:
		return SizeXSmall
	case ratio <= 0.9:
		return SizeSmall
	case ratio >= 2:
		return SizeXXLarge
	case ratio >= 1.5:
		return SizeXLarge
	case ratio >= 1.15:
		return SizeLarge
	}
	return ""
}

// ThemeColor is the role a colour has in the theme of its document.
type ThemeColor string

// The theme colours, by the names every reader uses for them whatever its format
// calls them.
const (
	ThemeDark1             ThemeColor = "dark1"
	ThemeLight1            ThemeColor = "light1"
	ThemeDark2             ThemeColor = "dark2"
	ThemeLight2            ThemeColor = "light2"
	ThemeAccent1           ThemeColor = "accent1"
	ThemeAccent2           ThemeColor = "accent2"
	ThemeAccent3           ThemeColor = "accent3"
	ThemeAccent4           ThemeColor = "accent4"
	ThemeAccent5           ThemeColor = "accent5"
	ThemeAccent6           ThemeColor = "accent6"
	ThemeHyperlink         ThemeColor = "hyperlink"
	ThemeFollowedHyperlink ThemeColor = "followed-hyperlink"
)

// ThemeColors lists the theme colours, in the order they are documented.
var ThemeColors = []ThemeColor{
	ThemeDark1, ThemeLight1, ThemeDark2, ThemeLight2,
	ThemeAccent1, ThemeAccent2, ThemeAccent3, ThemeAccent4, ThemeAccent5, ThemeAccent6,
	ThemeHyperlink, ThemeFollowedHyperlink,
}

// Color is a colour a document shows. The zero value is none.
type Color struct {
	// Value is the colour as "#rrggbb" in lower case, with every tint and shade
	// of the document worked out.
	Value string `json:"value"`
	// Theme is the colour's role in the document's theme, where it has one.
	Theme ThemeColor `json:"theme,omitempty"`
}

// RGB is the colour of three components, with no role in a theme.
func RGB(r, g, b uint8) Color {
	return Color{Value: fmt.Sprintf("#%02x%02x%02x", r, g, b)}
}

// ParseColor reads six hexadecimal digits, with or without a leading "#", as a
// colour. Anything else is none.
func ParseColor(s string) (Color, bool) {
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 {
		return Color{}, false
	}
	for i := range len(s) {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return Color{}, false
		}
	}
	return Color{Value: "#" + strings.ToLower(s)}, true
}

// Components returns the three components of the colour, and false for a value
// that is no colour.
func (c Color) Components() (r, g, b uint8, ok bool) {
	checked, ok := ParseColor(c.Value)
	if !ok {
		return 0, 0, 0, false
	}
	hex := func(i int) uint8 {
		digit := func(c byte) uint8 {
			if c >= 'a' {
				return c - 'a' + 10
			}
			return c - '0'
		}
		return digit(checked.Value[i])<<4 | digit(checked.Value[i+1])
	}
	return hex(1), hex(3), hex(5), true
}

// checked returns the colour as ParseColor writes it, without a theme role that
// is none, or the zero colour.
func (c Color) checked() Color {
	out, ok := ParseColor(c.Value)
	if !ok {
		return Color{}
	}
	if slices.Contains(ThemeColors, c.Theme) {
		out.Theme = c.Theme
	}
	return out
}

// AppearanceAnnotation is how a text looks where that differs from the
// document's default. See the start of this file for where it stands.
type AppearanceAnnotation struct {
	// Align is the alignment of the block. A span has none.
	Align Align `json:"align,omitempty"`
	// Color is the colour of the text.
	Color Color `json:"color,omitzero"`
	// Background is the colour behind the text: a highlight or a shading.
	Background Color `json:"background,omitzero"`
	// Size is the size of the text against the body text.
	Size TextSize `json:"size,omitempty"`
	// CellBackground is the colour of the table cell the block stands in, on
	// each of its blocks. A span has none.
	CellBackground Color `json:"cellBackground,omitzero"`
}

// TypeName implements Payload.
func (*AppearanceAnnotation) TypeName() string { return AnnoAppearance }

// IsZero reports whether a says nothing.
func (a AppearanceAnnotation) IsZero() bool { return a == AppearanceAnnotation{} }

// Checked returns a without any value that is none of the names and colours
// this file defines. A payload can come from a file, a plugin or another
// machine, so everything that draws one takes it through here.
func (a AppearanceAnnotation) Checked() AppearanceAnnotation {
	if !slices.Contains(Aligns, a.Align) {
		a.Align = ""
	}
	if !slices.Contains(TextSizes, a.Size) {
		a.Size = ""
	}
	a.Color, a.Background, a.CellBackground = a.Color.checked(), a.Background.checked(), a.CellBackground.checked()
	return a
}

// Appearance returns what the block shows as a whole, checked.
func (b *Block) Appearance() AppearanceAnnotation {
	if a, ok := AnnoAs[*AppearanceAnnotation](b, AnnoAppearance); ok && a != nil {
		return a.Checked()
	}
	return AppearanceAnnotation{}
}

// TextLook is how a part of a text looks, where it differs from the rest.
type TextLook struct {
	// Span is where the part is in the runs.
	Span       Anchor   `json:"span"`
	Color      Color    `json:"color,omitzero"`
	Background Color    `json:"background,omitzero"`
	Size       TextSize `json:"size,omitempty"`
}

// TextLooks returns how the parts of the block's source text look, checked. A
// span that does not fit the text is left out.
func (b *Block) TextLooks() []TextLook {
	o := b.OverlayOf(OverlayAppearance)
	if o == nil {
		return nil
	}
	runs := b.SourceRuns()
	widths := make([]int, len(runs))
	for i, r := range runs {
		widths[i] = textWidth(r)
	}
	var out []TextLook
	for _, s := range o.Spans {
		a, ok := s.Value.(*AppearanceAnnotation)
		if !ok || a == nil || !s.Range.within(len(runs), func(i int) int { return widths[i] }) {
			continue
		}
		c := a.Checked()
		if c.Color != (Color{}) || c.Background != (Color{}) || c.Size != "" {
			out = append(out, TextLook{Span: s.Range, Color: c.Color, Background: c.Background, Size: c.Size})
		}
	}
	return out
}

// Look is how one stretch of a block's text looks. End is the rune of the text
// the stretch ends before. It starts where the one before it ends.
type Look struct {
	End        int
	Color      Color
	Background Color
	Size       TextSize
}

// MarkAppearance records what the block shows: whole for all of it, and looks
// for its words, in order. Stretches that look the same are one, and what every
// stretch has goes on the block, so a text that looks the same is recorded the
// same however the document cut it into pieces. Nothing is recorded for a block
// that looks like the document's default.
func (b *Block) MarkAppearance(whole AppearanceAnnotation, looks []Look) {
	runs := b.SourceRuns()
	if len(looks) > 0 {
		looks = joinLooks(RunsText(runs), looks)
	}
	liftCommon(looks, &whole.Color, func(l *Look) *Color { return &l.Color })
	liftCommon(looks, &whole.Background, func(l *Look) *Color { return &l.Background })
	liftCommon(looks, &whole.Size, func(l *Look) *TextSize { return &l.Size })
	if whole = whole.Checked(); !whole.IsZero() {
		b.SetAnno(AnnoAppearance, &whole)
	}

	var spans []Span
	at := NewRunCursor(runs)
	start := 0
	for i, l := range looks {
		if i+1 < len(looks) && l.like(looks[i+1]) {
			continue
		}
		a := AppearanceAnnotation{Color: l.Color, Background: l.Background, Size: l.Size}.Checked()
		if !a.IsZero() {
			from := at.Position(start)
			spans = append(spans, Span{Range: SpanAnchor(from, at.Position(l.End)), Value: &a})
		}
		start = l.End
	}
	if len(spans) > 0 {
		b.Overlays = append(b.Overlays, Overlay{Type: OverlayAppearance, Spans: spans})
	}
}

// like reports whether two stretches look the same.
func (l Look) like(o Look) bool {
	return l.Color == o.Color && l.Background == o.Background && l.Size == o.Size
}

// joinLooks cuts looks to text, checked. A stretch of white space takes the
// colour and the size of the text before it, or after it at the start, because
// nobody sees either on it.
func joinLooks(text string, looks []Look) []Look {
	out := make([]Look, 0, len(looks))
	inked := -1 // the last stretch with something to see
	end, at := 0, 0
	for _, l := range looks {
		from := at
		for end < l.End && at < len(text) {
			_, size := utf8.DecodeRuneInString(text[at:])
			at += size
			end++
		}
		if from == at {
			continue
		}
		l.End, l.Color, l.Background = end, l.Color.checked(), l.Background.checked()
		if strings.TrimSpace(text[from:at]) != "" {
			for i := range out[inked+1:] {
				if inked < 0 {
					out[i].Color, out[i].Size = l.Color, l.Size
				}
			}
			inked = len(out)
		} else if inked >= 0 {
			l.Color, l.Size = out[inked].Color, out[inked].Size
		}
		out = append(out, l)
	}
	if len(out) > 0 && at < len(text) {
		out = append(out, Look{End: end + utf8.RuneCountInString(text[at:])})
	}
	return out
}

// liftCommon moves what every stretch has of one field to the block, where
// nothing in the block overrides it.
func liftCommon[T comparable](looks []Look, whole *T, field func(*Look) *T) {
	var none T
	if len(looks) == 0 {
		return
	}
	common := *field(&looks[0])
	for i := range looks {
		if *field(&looks[i]) != common {
			return
		}
	}
	if common == none {
		return
	}
	*whole = common
	for i := range looks {
		*field(&looks[i]) = none
	}
}
