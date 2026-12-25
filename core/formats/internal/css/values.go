package css

import (
	"math"
	"strconv"
	"strings"

	"golang.org/x/image/colornames"
)

// Color is a colour with its opacity, from 0 to 1.
type Color struct {
	R, G, B uint8
	Alpha   float64
}

// ParseColor reads a colour: a name, a hexadecimal value, or rgb() and hsl() in
// both of their spellings. The colours a page mixes itself, and the ones that
// depend on the reader's system, are none.
func ParseColor(v string) (Color, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	if digits, ok := strings.CutPrefix(v, "#"); ok {
		return hexColor(digits)
	}
	name, args, ok := strings.Cut(v, "(")
	if !ok {
		switch v {
		case "transparent":
			return Color{}, true
		case "rebeccapurple":
			return Color{0x66, 0x33, 0x99, 1}, true
		}
		c, ok := colornames.Map[v]
		return Color{c.R, c.G, c.B, 1}, ok
	}
	args, ok = strings.CutSuffix(args, ")")
	if !ok || strings.Contains(args, "(") {
		return Color{}, false
	}
	parts := strings.FieldsFunc(args, func(r rune) bool { return r == ',' || r == '/' || r == ' ' || r == '\t' || r == '\n' })
	if len(parts) != 3 && len(parts) != 4 {
		return Color{}, false
	}
	alpha := 1.0
	if len(parts) == 4 {
		if alpha, ok = number(parts[3], 1); !ok {
			return Color{}, false
		}
	}
	alpha = min(max(alpha, 0), 1)
	switch name {
	case "rgb", "rgba":
		var c [3]uint8
		for i := range c {
			n, ok := number(parts[i], 255)
			if !ok {
				return Color{}, false
			}
			c[i] = component(n / 255)
		}
		return Color{c[0], c[1], c[2], alpha}, true
	case "hsl", "hsla":
		hue, err := strconv.ParseFloat(strings.TrimSuffix(parts[0], "deg"), 64)
		sat, ok1 := number(parts[1], 1)
		light, ok2 := number(parts[2], 1)
		if err != nil || math.IsNaN(hue) || math.Abs(hue) > 1e6 || !ok1 || !ok2 {
			return Color{}, false
		}
		c := fromHSL(math.Mod(math.Mod(hue, 360)+360, 360), min(max(sat, 0), 1), min(max(light, 0), 1))
		c.Alpha = alpha
		return c, true
	}
	return Color{}, false
}

func hexColor(digits string) (Color, bool) {
	n, err := strconv.ParseUint(digits, 16, 32)
	if err != nil {
		return Color{}, false
	}
	c := Color{Alpha: 1}
	switch len(digits) {
	case 3, 4:
		if len(digits) == 4 {
			c.Alpha = float64(n&0xf) / 15
			n >>= 4
		}
		c.R, c.G, c.B = uint8(n>>8&0xf)*17, uint8(n>>4&0xf)*17, uint8(n&0xf)*17
	case 6, 8:
		if len(digits) == 8 {
			c.Alpha = float64(n&0xff) / 255
			n >>= 8
		}
		c.R, c.G, c.B = uint8(n>>16&0xff), uint8(n>>8&0xff), uint8(n&0xff)
	default:
		return Color{}, false
	}
	return c, true
}

// number reads a number, or a percentage of whole.
func number(v string, whole float64) (float64, bool) {
	percent, ok := strings.CutSuffix(v, "%")
	n, err := strconv.ParseFloat(percent, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	if ok {
		return n / 100 * whole, true
	}
	return n, true
}

func component(share float64) uint8 { return uint8(math.Round(min(max(share, 0), 1) * 255)) }

// fromHSL is the colour of a hue in degrees, a saturation and a lightness
// (CSS Color 4 §7.1).
func fromHSL(hue, sat, light float64) Color {
	part := func(n float64) uint8 {
		k := math.Mod(n+hue/30, 12)
		return component(light - sat*min(light, 1-light)*max(-1, min(k-3, 9-k, 1)))
	}
	return Color{R: part(0), G: part(8), B: part(4)}
}

// RootSize is the size of a text in pixels on a page that says nothing.
const RootSize = 16

// sizeNames are the sizes with a name, in pixels (CSS Fonts 4 §2.5.1).
var sizeNames = map[string]float64{
	"xx-small": 9, "x-small": 10, "small": 13, "medium": 16, "large": 18, "x-large": 24, "xx-large": 32, "xxx-large": 48,
}

// units are the units of length, in pixels.
var units = []struct {
	name string
	px   float64
}{{"px", 1}, {"pt", 4.0 / 3}, {"pc", 16}, {"in", 96}, {"cm", 96 / 2.54}, {"mm", 96 / 25.4}}

// ParseSize reads a font size in pixels. parent is the size of the text around
// it, and root the size on the outermost element.
func ParseSize(v string, parent, root float64) (float64, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	if px, ok := sizeNames[v]; ok {
		return px, true
	}
	switch v {
	case "smaller":
		return parent / 1.2, true
	case "larger":
		return parent * 1.2, true
	case "inherit", "unset":
		return parent, true
	case "initial":
		return RootSize, true
	}
	of := func(suffix string, whole float64) (float64, bool) {
		digits, ok := strings.CutSuffix(v, suffix)
		if !ok {
			return 0, false
		}
		n, ok := number(digits, 1)
		if !ok || strings.HasSuffix(digits, "%") || n < 0 || n*whole > 1e6 {
			return 0, false
		}
		return n * whole, true
	}
	// "rem" ends in "em".
	if px, ok := of("rem", root); ok {
		return px, true
	}
	if px, ok := of("em", parent); ok {
		return px, true
	}
	if px, ok := of("%", parent/100); ok {
		return px, true
	}
	for _, unit := range units {
		if px, ok := of(unit.name, unit.px); ok {
			return px, true
		}
	}
	return 0, false
}

// FontSize takes the size out of the font shorthand.
func FontSize(font string) (string, bool) {
	for word := range strings.FieldsSeq(font) {
		size, _, _ := strings.Cut(word, "/")
		if _, ok := ParseSize(size, RootSize, RootSize); ok {
			return size, true
		}
	}
	return "", false
}

// BackgroundColor takes the colour out of the background shorthand. picture says
// that something else is drawn over it, or that it cannot be read.
func BackgroundColor(background string) (color string, picture bool) {
	for i := 0; i < len(background); {
		end := until(background, i, " \t\n\r\f,/")
		word := background[i:end]
		i = end + 1
		if _, ok := ParseColor(word); ok {
			color = word
		} else if strings.Contains(word, "(") {
			picture = true
		}
	}
	return color, picture
}
