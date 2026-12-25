package openxml

import (
	"bytes"
	"encoding/xml"
	"math"
	"strconv"

	"github.com/neokapi/neokapi/core/model"
)

// theme is the colours of a document's theme (ECMA-376-1 §20.1.6.2). A nil one
// has none.
type theme map[model.ThemeColor]model.Color

// themeSlots names the colours of a <a:clrScheme> by the model's names.
var themeSlots = map[string]model.ThemeColor{
	"dk1": model.ThemeDark1, "lt1": model.ThemeLight1, "dk2": model.ThemeDark2, "lt2": model.ThemeLight2,
	"accent1": model.ThemeAccent1, "accent2": model.ThemeAccent2, "accent3": model.ThemeAccent3,
	"accent4": model.ThemeAccent4, "accent5": model.ThemeAccent5, "accent6": model.ThemeAccent6,
	"hlink": model.ThemeHyperlink, "folHlink": model.ThemeFollowedHyperlink,
}

// parseTheme reads the colour scheme of a theme part. A slot that states no
// RGB value is left out.
func parseTheme(data []byte) theme {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var out theme
	slot := model.ThemeColor("")
	for {
		tok, err := dec.Token()
		if err != nil {
			return out // the end, or a malformed rest
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "srgbClr", "sysClr":
				value := attrLocalVal(t, "val")
				if t.Name.Local == "sysClr" {
					value = attrLocalVal(t, "lastClr")
				}
				if c, ok := model.ParseColor(value); ok && slot != "" {
					if out == nil {
						out = theme{}
					}
					c.Theme = slot
					out[slot] = c
				}
			default:
				if s, ok := themeSlots[t.Name.Local]; ok {
					slot = s
				}
			}
		case xml.EndElement:
			if t.Name.Local == "clrScheme" {
				return out
			}
			if _, ok := themeSlots[t.Name.Local]; ok {
				slot = ""
			}
		}
	}
}

// wmlThemeNames maps the theme colours of WordprocessingML (ST_ThemeColor,
// ECMA-376-1 §17.18.97) to the model's names. text and background stand for the
// slots Word gives them by default; w:clrSchemeMapping, which can exchange them,
// is not read.
var wmlThemeNames = map[string]model.ThemeColor{
	"dark1": model.ThemeDark1, "light1": model.ThemeLight1, "dark2": model.ThemeDark2, "light2": model.ThemeLight2,
	"text1": model.ThemeDark1, "background1": model.ThemeLight1, "text2": model.ThemeDark2, "background2": model.ThemeLight2,
	"accent1": model.ThemeAccent1, "accent2": model.ThemeAccent2, "accent3": model.ThemeAccent3,
	"accent4": model.ThemeAccent4, "accent5": model.ThemeAccent5, "accent6": model.ThemeAccent6,
	"hyperlink": model.ThemeHyperlink, "followedHyperlink": model.ThemeFollowedHyperlink,
}

// wmlColor is a colour the way WordprocessingML states one: a value, and in
// its place the theme colour with a tint or a shade of it.
type wmlColor struct{ value, theme, tint, shade string }

// resolve gives the colour c states. A theme colour comes from the theme, and
// from the value Word writes beside it where the theme has none.
func (th theme) resolve(c wmlColor) (model.Color, bool) {
	name := wmlThemeNames[c.theme]
	if color, ok := th[name]; ok && name != "" {
		return shaded(color, hexPart(c.tint), hexPart(c.shade)), true
	}
	color, ok := model.ParseColor(c.value)
	color.Theme = name
	return color, ok
}

// hexPart reads a ST_UcharHexNumber as a share of the whole, and 1 where there
// is none.
func hexPart(s string) float64 {
	n, err := strconv.ParseUint(s, 16, 8)
	if err != nil {
		return 1
	}
	return float64(n) / 255
}

// shaded is c with only the share tint of its distance to white left, and then
// the share shade of its lightness (ECMA-376-1 §17.3.2.6).
func shaded(c model.Color, tint, shade float64) model.Color {
	if tint == 1 && shade == 1 {
		return c
	}
	return withHSL(c, func(s, l float64) (float64, float64) { return s, (1 - (1-l)*tint) * shade })
}

// withHSL changes the saturation and the lightness of c in the HSL colour space.
func withHSL(c model.Color, change func(sat, light float64) (float64, float64)) model.Color {
	red, green, blue, ok := c.Components()
	if !ok {
		return c
	}
	r, g, b := float64(red)/255, float64(green)/255, float64(blue)/255
	high, low := max(r, g, b), min(r, g, b)
	l := (high + low) / 2
	hue, sat := 0.0, 0.0
	if d := high - low; d > 0 {
		sat = d / (1 - math.Abs(2*l-1))
		switch high {
		case r:
			hue = math.Mod((g-b)/d+6, 6)
		case g:
			hue = (b-r)/d + 2
		default:
			hue = (r-g)/d + 4
		}
	}
	sat, l = change(sat, l)
	out := fromHSL(hue, sat, l)
	out.Theme = c.Theme
	return out
}

// fromHSL is the colour of a hue, counted in sixths of the circle, a saturation
// and a lightness.
func fromHSL(hue, sat, l float64) model.Color {
	sat, l = min(max(sat, 0), 1), min(max(l, 0), 1)
	chroma := (1 - math.Abs(2*l-1)) * sat
	x := chroma * (1 - math.Abs(math.Mod(hue, 2)-1))
	r, g, b := 0.0, 0.0, 0.0
	switch int(hue) % 6 {
	case 0:
		r, g = chroma, x
	case 1:
		r, g = x, chroma
	case 2:
		g, b = chroma, x
	case 3:
		g, b = x, chroma
	case 4:
		r, b = x, chroma
	default:
		r, b = chroma, x
	}
	m := l - chroma/2
	part := func(v float64) uint8 { return uint8(math.Round(min(max(v+m, 0), 1) * 255)) }
	return model.RGB(part(r), part(g), part(b))
}

// blend is c with the share part of over drawn on it, for a pattern of two
// colours.
func blend(over, c model.Color, part float64) model.Color {
	r1, g1, b1, _ := over.Components()
	r2, g2, b2, _ := c.Components()
	mix := func(a, b uint8) uint8 { return uint8(math.Round(float64(a)*part + float64(b)*(1-part))) }
	return model.RGB(mix(r1, r2), mix(g1, g2), mix(b1, b2))
}
