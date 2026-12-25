// How DrawingML states the look of a text: colours, fills and the properties of
// paragraphs and runs (ECMA-376-1 §20.1 and §21.1.2). Slides, their layouts and
// masters, table styles and themes all state them the same way.

package openxml

import (
	"bytes"
	"encoding/xml"
	"math"
	"strconv"
	"strings"

	"golang.org/x/image/colornames"

	"github.com/neokapi/neokapi/core/model"
)

// dmlNode is an element of a property tree. A nil one has no attributes and no
// children.
type dmlNode struct {
	name     string
	attrs    []xml.Attr
	text     string
	children []dmlNode
}

// dmlDepth is how deep a property tree is read. The deepest a document needs is
// the change of a colour in a list level of a placeholder on a master.
const dmlDepth = 10

// longestStyleID is the most bytes the id of a table's style is read from. The
// id is a GUID in braces, 38 bytes long.
const longestStyleID = 64

// dmlLookless are elements that say nothing about how a text looks.
var dmlLookless = map[string]bool{
	"extLst": true, "ln": true, "lnL": true, "lnR": true, "lnT": true, "lnB": true, "lnTlToBr": true, "lnBlToTr": true,
	"tcBdr": true, "effectLst": true, "effectDag": true, "effect": true, "scene3d": true, "sp3d": true, "cell3D": true,
	"xfrm": true, "custGeom": true, "prstGeom": true, "gsLst": true, "blip": true, "p": true,
	"latin": true, "ea": true, "cs": true, "sym": true, "font": true, "buBlip": true, "buClr": true, "tabLst": true,
	"spcBef": true, "spcAft": true, "lnSpc": true,
}

// readDMLNode reads the element start opens, to its end.
func readDMLNode(dec *xml.Decoder, start xml.StartElement, depth int) (dmlNode, error) {
	n := dmlNode{name: start.Name.Local, attrs: start.Attr}
	for {
		tok, err := dec.Token()
		if err != nil {
			return n, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth >= dmlDepth || dmlLookless[t.Name.Local] {
				if err := dec.Skip(); err != nil {
					return n, err
				}
				continue
			}
			child, err := readDMLNode(dec, t.Copy(), depth+1)
			if err != nil {
				return n, err
			}
			n.children = append(n.children, child)
		case xml.CharData:
			if n.name == "tableStyleId" && len(n.text) < longestStyleID {
				n.text += string(t[:min(len(t), longestStyleID-len(n.text))])
			}
		case xml.EndElement:
			return n, nil
		}
	}
}

// parseDMLNode reads the element raw starts with, and says how long it is. It is
// nil where raw starts with none, or with one that is malformed.
func parseDMLNode(raw []byte) (*dmlNode, int64) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, dec.InputOffset()
		}
		if t, ok := tok.(xml.StartElement); ok {
			n, err := readDMLNode(dec, t.Copy(), 0)
			if err != nil {
				return nil, dec.InputOffset()
			}
			return &n, dec.InputOffset()
		}
	}
}

// dmlNodeNamed reads the first element of a part with that local name, without
// reading the rest of the part.
func dmlNodeNamed(part []byte, name string) *dmlNode {
	const longestPrefix = 32
	for from := 0; ; {
		i := bytes.Index(part[from:], []byte(name))
		if i < 0 {
			return nil
		}
		at := from + i
		from = at + len(name)
		low := max(0, at-longestPrefix)
		open := bytes.LastIndexByte(part[low:at], '<')
		if open < 0 || from >= len(part) || !strings.ContainsRune(" \t\r\n/>", rune(part[from])) {
			continue
		}
		if prefix := part[low+open+1 : at]; len(prefix) > 0 && (prefix[len(prefix)-1] != ':' || bytes.ContainsAny(prefix, " \t\r\n/>\"'=")) {
			continue
		}
		n, _ := parseDMLNode(part[low+open:])
		return n
	}
}

func (n *dmlNode) attr(name string) string {
	if n != nil {
		for _, a := range n.attrs {
			if a.Name.Local == name {
				return a.Value
			}
		}
	}
	return ""
}

// child is the first child with that name.
func (n *dmlNode) child(name string) *dmlNode {
	if n != nil {
		for i := range n.children {
			if n.children[i].name == name {
				return &n.children[i]
			}
		}
	}
	return nil
}

// dmlColor is a colour as DrawingML states it (ECMA-376-1 §20.1.2.3): a value or
// the name of a theme colour, and what changes it.
type dmlColor struct {
	known   bool
	name    string // of a theme colour
	value   model.Color
	alpha   float64
	changes []dmlChange
}

type dmlChange struct {
	name string
	by   float64
}

// mostColorChanges is far more than an application writes on one colour.
const mostColorChanges = 16

// dmlShare reads a percentage, which a Transitional document writes in
// thousandths and a Strict one with a sign (ECMA-376-1 §22.9.2.9).
func dmlShare(v string) (float64, bool) {
	percent, signed := strings.CutSuffix(v, "%")
	n, err := strconv.ParseFloat(percent, 64)
	if err != nil || math.IsNaN(n) || math.Abs(n) > 1e9 {
		return 0, false
	}
	if signed {
		return n / 100, true
	}
	return n / 100000, true
}

// presetColor is a colour of ST_PresetColorVal (ECMA-376-1 §20.1.10.47): the
// named colours of SVG, some of them with a short form of the first word.
func presetColor(name string) (model.Color, bool) {
	name = strings.ToLower(name)
	for short, long := range map[string]string{"dk": "dark", "lt": "light", "med": "medium"} {
		if rest, ok := strings.CutPrefix(name, short); ok && !strings.HasPrefix(name, long) {
			name = long + rest
		}
	}
	c, ok := colornames.Map[name]
	return model.RGB(c.R, c.G, c.B), ok
}

// readDMLColor reads the colour among the children of n.
func readDMLColor(n *dmlNode) (dmlColor, bool) {
	if n == nil {
		return dmlColor{}, false
	}
	for i := range n.children {
		c := &n.children[i]
		out := dmlColor{known: true, alpha: 1}
		val := c.attr("val")
		switch c.name {
		case "srgbClr":
			out.value, out.known = model.ParseColor(val)
		case "schemeClr":
			out.name = val
		case "sysClr":
			if out.value, out.known = model.ParseColor(c.attr("lastClr")); !out.known {
				switch val {
				case "windowText":
					out.value, out.known = model.RGB(0, 0, 0), true
				case "window":
					out.value, out.known = model.RGB(255, 255, 255), true
				}
			}
		case "prstClr":
			out.value, out.known = presetColor(val)
		case "scrgbClr":
			var part [3]uint8
			for i, name := range []string{"r", "g", "b"} {
				share, ok := dmlShare(c.attr(name))
				out.known = out.known && ok
				part[i] = fromLinear(share)
			}
			out.value = model.RGB(part[0], part[1], part[2])
		case "hslClr":
			hue, err := strconv.ParseFloat(c.attr("hue"), 64)
			sat, ok1 := dmlShare(c.attr("sat"))
			light, ok2 := dmlShare(c.attr("lum"))
			out.known = err == nil && ok1 && ok2 && hue >= 0 && hue <= 360*60000
			if out.known {
				out.value = fromHSL(hue/60000/60, sat, light)
			}
		default:
			continue
		}
		if len(c.children) > mostColorChanges {
			out.known = false
			return out, true
		}
		for _, change := range c.children {
			by, ok := dmlShare(change.attr("val"))
			switch {
			case !ok:
				out.known = false
			case change.name == "alpha", change.name == "alphaMod":
				out.alpha *= by
			case change.name == "alphaOff":
				out.alpha += by
			default:
				out.changes = append(out.changes, dmlChange{change.name, by})
			}
		}
		return out, true
	}
	return dmlColor{}, false
}

// dmlFill is what an element says of a fill: that there is none, one colour, or
// something else, such as a gradient or a picture. style is the number of a fill
// of the theme, drawn in the colour (ECMA-376-1 §20.1.4.2.10).
type dmlFill struct {
	said  saying
	color dmlColor
	style int
}

func (f dmlFill) over(below dmlFill) dmlFill {
	if f.said == unsaid {
		return below
	}
	return f
}

// readDMLFill reads the fill among the children of n.
func readDMLFill(n *dmlNode) dmlFill {
	if n == nil {
		return dmlFill{}
	}
	for i := range n.children {
		switch c := &n.children[i]; c.name {
		case "noFill":
			return dmlFill{said: saidNone}
		case "solidFill":
			return dmlSolid(c)
		case "gradFill", "blipFill", "pattFill", "grpFill":
			return dmlFill{said: saidUnknown}
		case "fillRef":
			f := dmlSolid(c)
			switch n, err := strconv.Atoi(c.attr("idx")); {
			case err != nil || n < 0 || n > 1000:
				return dmlFill{said: saidUnknown}
			case n == 0 || n == 1000:
				return dmlFill{said: saidNone}
			default:
				f.style = n
			}
			return f
		}
	}
	return dmlFill{}
}

// dmlSolid is a fill in the colour among the children of n.
func dmlSolid(n *dmlNode) dmlFill {
	if c, ok := readDMLColor(n); ok && c.known {
		return dmlFill{said: saidColor, color: c}
	}
	return dmlFill{said: saidUnknown}
}

// dmlTheme is the colours of a theme part and the fills it numbers from 1. None
// of the fills has a style: a reference to the theme is resolved once.
type dmlTheme struct {
	theme theme
	fills []dmlFill
}

// palette is what the colours of a slide stand for: the theme of its master, and
// the names its colour map gives them (ECMA-376-1 §19.3.1.6).
type palette struct {
	dmlTheme
	names map[string]model.ThemeColor
}

// themeColor is the role of a colour name in the theme, "" for none.
func (p *palette) themeColor(name string) model.ThemeColor {
	if slot, ok := p.names[name]; ok {
		return slot
	}
	switch name {
	case "bg1":
		return model.ThemeLight1
	case "tx1":
		return model.ThemeDark1
	case "bg2":
		return model.ThemeLight2
	case "tx2":
		return model.ThemeDark2
	}
	return themeSlots[name]
}

// readColorNames reads a <p:clrMap> or an <a:overrideClrMapping>, nil for none.
func readColorNames(n *dmlNode) map[string]model.ThemeColor {
	if n == nil {
		return nil
	}
	out := map[string]model.ThemeColor{}
	for _, a := range n.attrs {
		if slot, ok := themeSlots[a.Value]; ok {
			out[a.Name.Local] = slot
		}
	}
	return out
}

// resolve gives the colour c states. in is what phClr stands for in a fill of the
// theme.
func (p *palette) resolve(c dmlColor, in model.Color) (model.Color, bool) {
	color := c.value
	if c.name == "phClr" {
		color = in
	} else if c.name != "" {
		color = p.theme[p.themeColor(c.name)]
	}
	if !c.known || color == (model.Color{}) {
		return model.Color{}, false
	}
	for _, change := range c.changes {
		by := change.by
		switch change.name {
		case "lumMod":
			color = withHSL(color, func(s, l float64) (float64, float64) { return s, l * by })
		case "lumOff":
			color = withHSL(color, func(s, l float64) (float64, float64) { return s, l + by })
		case "satMod":
			color = withHSL(color, func(s, l float64) (float64, float64) { return s * by, l })
		case "satOff":
			color = withHSL(color, func(s, l float64) (float64, float64) { return s + by, l })
		case "tint":
			color = withLinear(color, func(v float64) float64 { return 1 - (1-v)*by })
		case "shade":
			color = withLinear(color, func(v float64) float64 { return v * by })
		default:
			return model.Color{}, false
		}
	}
	return color, true
}

// shade is what a fill comes to. One that lets something through is a colour
// nobody can tell.
func (p *palette) shade(f dmlFill, in model.Color) shade {
	if f.said != saidColor {
		return shade{said: f.said}
	}
	color, ok := p.resolve(f.color, in)
	switch {
	case !ok:
		return shade{said: saidUnknown}
	case f.style > 0 && f.style <= len(p.fills):
		return p.shade(p.fills[f.style-1], color)
	case f.style > 0:
		return shade{said: saidUnknown}
	case f.color.alpha <= 0:
		return shade{said: saidNone}
	case f.color.alpha < 1:
		return shade{said: saidUnknown}
	}
	return shade{saidColor, color}
}

// ink is the colour of a text with that fill. How much of what is behind it shows
// through is left out.
func (p *palette) ink(f dmlFill) shade {
	if f.said != saidColor {
		return shade{said: f.said}
	}
	if color, ok := p.resolve(f.color, model.Color{}); ok {
		return shade{saidColor, color}
	}
	return shade{said: saidUnknown}
}

// readDMLTheme reads a theme part. A fill that refers to a fill of the theme,
// itself or another, is one nobody can tell.
func readDMLTheme(themeXML []byte) dmlTheme {
	out := dmlTheme{theme: parseTheme(themeXML)}
	list := dmlNodeNamed(themeXML, "fillStyleLst")
	if list == nil {
		return out
	}
	for i := range list.children {
		f := readDMLFill(&dmlNode{children: list.children[i : i+1]})
		if f.style > 0 {
			f = dmlFill{said: saidUnknown}
		}
		out.fills = append(out.fills, f)
	}
	return out
}

// withLinear changes each component of c in linear light, which is where
// DrawingML mixes a tint and a shade.
func withLinear(c model.Color, change func(float64) float64) model.Color {
	r, g, b, ok := c.Components()
	if !ok {
		return c
	}
	part := func(v uint8) uint8 { return fromLinear(change(toLinear(v))) }
	out := model.RGB(part(r), part(g), part(b))
	out.Theme = c.Theme
	return out
}

func toLinear(v uint8) float64 {
	s := float64(v) / 255
	if s <= 0.04045 {
		return s / 12.92
	}
	return math.Pow((s+0.055)/1.055, 2.4)
}

func fromLinear(v float64) uint8 {
	v = min(max(v, 0), 1)
	if v <= 0.0031308 {
		v *= 12.92
	} else {
		v = 1.055*math.Pow(v, 1/2.4) - 0.055
	}
	return uint8(math.Round(v * 255))
}

// dmlText is what the properties of a paragraph and of its runs say.
type dmlText struct {
	// align is ST_TextAlignType, by the sides of the page, and rtl is "1" for a
	// paragraph that runs from right to left.
	align, rtl     string
	ink, highlight dmlFill
	size           int // in hundredths of a point
	link           bool
}

func (t dmlText) over(below dmlText) dmlText {
	if t.align == "" {
		t.align = below.align
	}
	if t.rtl == "" {
		t.rtl = below.rtl
	}
	if t.size == 0 {
		t.size = below.size
	}
	t.ink, t.highlight = t.ink.over(below.ink), t.highlight.over(below.highlight)
	return t
}

// readRun takes the properties of a run (<a:rPr>, <a:defRPr>).
func (t *dmlText) readRun(n *dmlNode) {
	if n == nil {
		return
	}
	if size, err := strconv.Atoi(n.attr("sz")); err == nil && size > 0 {
		t.size = size
	}
	t.ink = readDMLFill(n)
	if h := n.child("highlight"); h != nil {
		t.highlight = dmlSolid(h)
	}
	t.link = n.child("hlinkClick") != nil
}

// alignment reads the alignment by the direction of the text.
func (t dmlText) alignment() model.Align {
	switch t.align {
	case "ctr":
		return model.AlignCenter
	case "just", "justLow", "dist", "thaiDist":
		return model.AlignJustify
	case "l":
		if dmlTrue(t.rtl) {
			return model.AlignEnd
		}
	case "r":
		if !dmlTrue(t.rtl) {
			return model.AlignEnd
		}
	}
	return ""
}

// dmlListStyle is an <a:lstStyle>, or one of a master's text styles
// (ECMA-376-1 §21.1.2.4.12): what holds for every level, and then for each of
// the nine.
type dmlListStyle [10]dmlText

// readDMLListStyle is nil for a list style that says nothing.
func readDMLListStyle(n *dmlNode) *dmlListStyle {
	if n == nil || len(n.children) == 0 {
		return nil
	}
	out := &dmlListStyle{}
	for i := range n.children {
		c := &n.children[i]
		level := 0
		if c.name != "defPPr" {
			digit, ok := strings.CutPrefix(strings.TrimSuffix(c.name, "pPr"), "lvl")
			if !ok || len(digit) != 1 || digit < "1" || digit > "9" {
				continue
			}
			level = int(digit[0] - '0')
		}
		t := dmlText{align: c.attr("algn"), rtl: c.attr("rtl")}
		t.readRun(c.child("defRPr"))
		out[level] = t
	}
	return out
}

// at is what the style says of a level, counted from 0.
func (s *dmlListStyle) at(level int) dmlText {
	if s == nil {
		return dmlText{}
	}
	return s[level+1].over(s[0])
}
