// How the cells of a workbook look. A cell names an entry of the stylesheet
// (cellXfs, ECMA-376-1 §18.8.10), and that entry names a font and a fill by their
// numbers. The parts of a text can state a font of their own. As for a Word
// document it is recorded beside the text and never written back.
//
// Nothing here refers on: the entry's own font and fill are what a spreadsheet
// shows, whatever named style (cellStyleXfs) the entry came from, and a colour of
// the theme or the palette is a value. What a conditional format or the style of
// an Excel table adds is not read.

package openxml

import (
	"encoding/xml"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/bidi"

	"github.com/neokapi/neokapi/core/model"
)

// smlColor is a colour as a workbook states one (CT_Color, ECMA-376-1 §18.8.3):
// a value, a place in the palette or a colour of the theme, made lighter or
// darker by tint. The zero smlColor says nothing.
type smlColor struct {
	from  smlColorSource
	value model.Color
	at    int
	tint  float64
}

type smlColorSource int

const (
	_ smlColorSource = iota
	smlColorAuto
	smlColorValue
	smlColorPalette
	smlColorTheme
)

func readSMLColor(a attrs) smlColor {
	c := smlColor{}
	c.tint, _ = strconv.ParseFloat(a("tint"), 64)
	number := func(from smlColorSource, v string) smlColor {
		n, err := strconv.Atoi(v)
		if err != nil {
			n = -1 // stated, and nothing this reader can tell
		}
		c.from, c.at = from, n
		return c
	}
	switch theme, indexed, rgb := a("theme"), a("indexed"), a("rgb"); {
	case theme != "":
		return number(smlColorTheme, theme)
	case rgb != "":
		// Eight digits begin with an opacity, which a spreadsheet does not use.
		if len(rgb) == 8 {
			rgb = rgb[2:]
		}
		c.from = smlColorValue
		c.value, _ = model.ParseColor(rgb)
		return c
	case indexed != "":
		return number(smlColorPalette, indexed)
	case xsdBoolean(a("auto")):
		c.from = smlColorAuto
	}
	return c
}

// smlThemeColors are the theme colours by the numbers a workbook gives them. The
// first two pairs are the other way round from the order of the theme.
var smlThemeColors = []model.ThemeColor{
	model.ThemeLight1, model.ThemeDark1, model.ThemeLight2, model.ThemeDark2,
	model.ThemeAccent1, model.ThemeAccent2, model.ThemeAccent3, model.ThemeAccent4, model.ThemeAccent5, model.ThemeAccent6,
	model.ThemeHyperlink, model.ThemeFollowedHyperlink,
}

// smlPalette is the palette of a workbook that has none of its own (ECMA-376-1
// §18.8.27), from number 8. The first eight numbers name the same colours as the
// eight after them.
var smlPalette = strings.Fields(`000000 FFFFFF FF0000 00FF00 0000FF FFFF00 FF00FF 00FFFF
	800000 008000 000080 808000 800080 008080 C0C0C0 808080 9999FF 993366 FFFFCC CCFFFF 660066 FF8080 0066CC CCCCFF
	000080 FF00FF FFFF00 00FFFF 800080 800000 008080 0000FF 00CCFF CCFFFF CCFFCC FFFF99 99CCFF FF99CC CC99FF FFCC99
	3366FF 33CCCC 99CC00 FFCC00 FF9900 FF6600 666699 969696 003366 339966 003300 333300 993300 993366 333399 333333`)

// The numbers after the palette are the text and the background of the window.
const (
	smlSystemText       = 64
	smlSystemBackground = 65
)

// color is what c shows.
func (s *cellStyles) color(c smlColor) shade {
	var out model.Color
	switch c.from {
	case 0:
		return shade{}
	case smlColorAuto:
		return shade{said: saidNone}
	case smlColorValue:
		out = c.value
	case smlColorTheme:
		if c.at >= 0 && c.at < len(smlThemeColors) {
			out = s.theme[smlThemeColors[c.at]]
		}
	case smlColorPalette:
		switch {
		case c.at == smlSystemText:
			return shade{said: saidNone}
		case c.at == smlSystemBackground:
			out = model.RGB(255, 255, 255)
		case c.at >= 0 && c.at < len(s.palette):
			out = s.palette[c.at]
		case c.at >= 0 && c.at < len(smlPalette)+8:
			out, _ = model.ParseColor(smlPalette[max(c.at-8, c.at%8)])
		}
	}
	if out == (model.Color{}) {
		return shade{said: saidUnknown}
	}
	return shade{saidColor, tinted(out, c.tint)}
}

// tinted is c with the share tint of its lightness taken away, for a negative
// one, or of its distance to white (ECMA-376-1 §18.8.19).
func tinted(c model.Color, tint float64) model.Color {
	switch {
	case tint < 0:
		return shaded(c, 1, 1+max(tint, -1))
	case tint > 0:
		return shaded(c, 1-min(tint, 1), 1)
	}
	return c
}

// smlFont is what a font says of a text: its colour, and its size in points, 0
// where it does not say.
type smlFont struct {
	ink  smlColor
	size float64
}

func (f *smlFont) read(name string, a attrs) {
	switch name {
	case "color":
		f.ink = readSMLColor(a)
	case "sz":
		// The largest size a spreadsheet takes is 409 points.
		if n, err := strconv.ParseFloat(a("val"), 64); err == nil && n > 0 && n <= 409 {
			f.size = n
		}
	}
}

// smlFill is a <fill> (ECMA-376-1 §18.8.20). pattern is "" for one that is no
// pattern, such as a gradient.
type smlFill struct {
	pattern  string
	fore, by smlColor
}

// smlPatterns are the patterns of ST_PatternType (ECMA-376-1 §18.18.55) by the
// share of a cell their lines and dots cover.
var smlPatterns = map[string]float64{
	"solid": 1, "gray0625": 0.0625, "gray125": 0.125, "lightGray": 0.25, "mediumGray": 0.5, "darkGray": 0.75,
	"lightHorizontal": 0.25, "lightVertical": 0.25, "lightDown": 0.25, "lightUp": 0.25, "lightGrid": 0.4375, "lightTrellis": 0.375,
	"darkHorizontal": 0.5, "darkVertical": 0.5, "darkDown": 0.5, "darkUp": 0.5, "darkGrid": 0.5, "darkTrellis": 0.75,
}

// shading is the colour behind the text of a cell. White is the colour of the
// sheet, and says nothing.
func (s *cellStyles) shading(f smlFill) shade {
	if f.pattern == "none" {
		return shade{said: saidNone}
	}
	part, known := smlPatterns[f.pattern]
	fore, by := s.color(f.fore), s.color(f.by)
	if part < 1 {
		// The pattern is drawn in the colour of the text on the colour of the
		// window where the fill names neither.
		fore = fore.or(model.RGB(0, 0, 0))
		by = by.or(model.RGB(255, 255, 255))
	} else {
		by = fore
	}
	if !known || fore.said != saidColor || by.said != saidColor {
		return shade{said: saidUnknown}
	}
	c := fore.color
	if part < 1 {
		c = blend(c, by.color, part)
	}
	if c.Value == "#ffffff" {
		return shade{said: saidNone}
	}
	return shade{saidColor, c}
}

// or is s, or c where s leaves the colour to the spreadsheet.
func (s shade) or(c model.Color) shade {
	if s.said == unsaid || s.said == saidNone {
		return shade{saidColor, c}
	}
	return s
}

// cellXf is an entry of cellXfs.
type cellXf struct {
	numFmt, font, fill int
	// align is ST_HorizontalAlignment, by the sides of the page, and order the
	// direction the text of the cell runs in: "1" from the left, "2" from the
	// right, and by its first letter otherwise.
	align, order string
}

// cellLook is how a cell shows a text that states nothing itself.
type cellLook struct {
	behind shade
	ink    model.Color
	size   model.TextSize
	xf     cellXf
}

// look is the look of the cells that name the entry style of the stylesheet.
func (s *cellStyles) look(style string) cellLook {
	i := 0
	if style != "" {
		n, err := strconv.Atoi(strings.TrimSpace(style))
		if err != nil {
			return cellLook{}
		}
		i = n
	}
	if i < 0 || i >= len(s.xfs) {
		return cellLook{}
	}
	return s.looks.get(i, func() cellLook {
		l := cellLook{xf: s.xfs[i], behind: shade{said: saidUnknown}}
		if l.xf.fill >= 0 && l.xf.fill < len(s.fills) {
			l.behind = s.shading(s.fills[l.xf.fill])
		} else if len(s.fills) == 0 {
			l.behind = shade{said: saidNone}
		}
		if l.xf.font >= 0 && l.xf.font < len(s.fonts) {
			f := s.fonts[l.xf.font]
			l.ink, l.size = s.ink(f.ink, l.behind), s.sizeOf(f.size)
		}
		return l
	})
}

// bodyFont is the font every other one is measured against: the first, which is
// the one of the workbook's normal style.
func (s *cellStyles) bodyFont() smlFont {
	f := smlFont{}
	if len(s.fonts) > 0 {
		f = s.fonts[0]
	}
	if f.size == 0 {
		f.size = 11
	}
	return f
}

func (s *cellStyles) sizeOf(points float64) model.TextSize {
	return model.SizeAgainst(points / s.bodyFont().size)
}

// ink is the colour of a text on the background behind, and none where it says
// nothing. One is the colour of the workbook's normal text. On a background that
// is not recorded so are black and white, because which of the two a text has
// follows from what stands behind it. A colour that was chosen for a background
// nobody can tell is left out with it.
func (s *cellStyles) ink(c smlColor, behind shade) model.Color {
	said := s.color(c)
	if said.said != saidColor || behind.said == saidUnknown {
		return model.Color{}
	}
	if body := s.color(s.bodyFont().ink).or(model.RGB(0, 0, 0)); body.color.Value == said.color.Value {
		return model.Color{}
	}
	if behind.said != saidColor {
		switch said.color.Value {
		case "#000000", "#ffffff", s.theme[model.ThemeDark1].Value, s.theme[model.ThemeLight1].Value:
			return model.Color{}
		}
	}
	return said.color
}

// smlStretch is a stretch of a text up to its rune end, and the font its run
// states. font is nil where the stretch has the font of the cell.
type smlStretch struct {
	end  int
	font *smlFont
}

// smlStretches is nil for a text none of whose runs states a font.
func smlStretches(runs []textRun) []smlStretch {
	var out []smlStretch
	end, stated := 0, false
	for _, r := range runs {
		end += utf8.RuneCountInString(r.text)
		st := smlStretch{end: end}
		if len(r.props.smlRPr) > 0 {
			st.font, stated = &smlFont{}, true
			for _, c := range r.props.smlRPr {
				if c.name != "color" && c.name != "sz" {
					continue
				}
				if tok, err := newRawDecoderString(c.xml).Token(); err == nil {
					if t, ok := tok.(xml.StartElement); ok {
						st.font.read(c.name, attrsOf(t))
					}
				}
			}
		}
		out = append(out, st)
	}
	if !stated {
		return nil
	}
	return out
}

// commonFont is the font all of a text is in, nil for the one of the cell. Of a
// text in several it is one that says nothing.
func commonFont(stretches []smlStretch) *smlFont {
	if len(stretches) == 0 {
		return nil
	}
	first := stretches[0].font
	for _, st := range stretches[1:] {
		if (st.font == nil) != (first == nil) || first != nil && *st.font != *first {
			return &smlFont{}
		}
	}
	return first
}

// markWhole records how a cell of the entry style shows text, the words of b, all
// of it in the font f, nil for the one of the cell.
func (s *cellStyles) markWhole(b *model.Block, style, text string, f *smlFont) {
	if s == nil {
		return
	}
	cell := s.look(style)
	a := model.AppearanceAnnotation{Align: cell.alignment(text), CellBackground: cell.behind.color}
	a.Color, a.Size = s.in(cell, f)
	b.MarkAppearance(a, nil)
}

// in is the colour and the size of a text in the font f in the cell.
func (s *cellStyles) in(cell cellLook, f *smlFont) (model.Color, model.TextSize) {
	if f == nil {
		return cell.ink, cell.size
	}
	size := cell.size
	if f.size > 0 {
		size = s.sizeOf(f.size)
	}
	// A font that states no colour has the default one, whatever the cell has.
	return s.ink(f.ink, cell.behind), size
}

// mark is markWhole for a text whose stretches state fonts of their own.
func (s *cellStyles) mark(b *model.Block, style, text string, stretches []smlStretch) {
	if s == nil || len(stretches) == 0 {
		s.markWhole(b, style, text, nil)
		return
	}
	cell := s.look(style)
	looks := make([]model.Look, 0, len(stretches))
	for _, st := range stretches {
		l := model.Look{End: st.end}
		l.Color, l.Size = s.in(cell, st.font)
		looks = append(looks, l)
	}
	b.MarkAppearance(model.AppearanceAnnotation{Align: cell.alignment(text), CellBackground: cell.behind.color}, looks)
}

// alignment reads the alignment by the direction text runs in.
func (l cellLook) alignment(text string) model.Align {
	switch l.xf.align {
	case "center", "centerContinuous":
		return model.AlignCenter
	case "justify", "distributed":
		return model.AlignJustify
	case "left", "right":
		fromRight := l.xf.order == "2" || l.xf.order != "1" && startsFromRight(text)
		if fromRight == (l.xf.align == "left") {
			return model.AlignEnd
		}
	}
	return ""
}

// startsFromRight reports whether the first letter of text is of a script that
// runs from right to left. It gives up on a text that has none for long, because a
// text is asked about for each of its cells.
func startsFromRight(text string) bool {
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
