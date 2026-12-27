package host

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/neokapi/neokapi/core/surface"
	"github.com/neokapi/neokapi/core/termtext"
)

// A design system often states its typography and component sizes in a W3C
// Design Tokens (DTCG) file. `kapi context surface tokens` reads one and
// proposes a surface profile from it: the measure from the body text's font
// family, font size and line width, and slot guidance from component tokens
// that state a character or line limit. It writes the proposal as the YAML
// `kapi context surface import` reads, each number with the token it came
// from, for a person to review before importing it. Nothing is stored.

// SurfaceTokenSource is one number of a proposed profile and the token it
// came from.
type SurfaceTokenSource struct {
	// Field is the profile field, as the YAML names it (measure.font_size,
	// slots.button.max_chars).
	Field string `json:"field"`
	// Token is the token's path in the file, dot-separated.
	Token string `json:"token"`
	// Value is the value the field takes.
	Value string `json:"value"`
	// Note says how the value was read, when it was converted.
	Note string `json:"note,omitempty"`
}

// SurfaceTokenProposal is a surface profile proposed from a design tokens
// file, with where each number came from.
type SurfaceTokenProposal struct {
	// File is the tokens file read, as the person named it.
	File string `json:"file"`
	// Out is the file the proposal was written to, empty for stdout.
	Out     string               `json:"out,omitempty"`
	Profile *surface.Profile     `json:"profile"`
	Sources []SurfaceTokenSource `json:"sources"`
	// Skipped names tokens that looked relevant and could not be read.
	Skipped []string `json:"skipped,omitempty"`
}

// FormatText writes the proposal as the YAML document import reads, headed by
// comments naming the token behind each number.
func (p SurfaceTokenProposal) FormatText(w io.Writer) error {
	data, err := p.Document()
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// Document is the proposal as a commented YAML surface profile.
func (p SurfaceTokenProposal) Document() ([]byte, error) {
	body, err := EncodeSurface(p.Profile)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# A surface profile proposed from %s.\n", p.File)
	b.WriteString("# Review every number against the design, then:\n")
	target := "<this file>"
	if p.Out != "" {
		target = termtext.ShellArg(p.Out)
	}
	fmt.Fprintf(&b, "#   kapi context surface import %s\n#\n", target)
	for _, s := range p.Sources {
		fmt.Fprintf(&b, "# %s = %s, from %s", s.Field, s.Value, s.Token)
		if s.Note != "" {
			fmt.Fprintf(&b, " (%s)", s.Note)
		}
		b.WriteString("\n")
	}
	for _, s := range p.Skipped {
		fmt.Fprintf(&b, "# not read: %s\n", s)
	}
	b.WriteString(string(body))
	return []byte(b.String()), nil
}

// SurfaceTokenOptions names the profile a tokens file is read into.
type SurfaceTokenOptions struct {
	ID, Name, FormFactor string
}

// remPx is the pixel size a rem or an em is read as. DTCG dimensions are px
// or rem, and a browser's default root font size is 16px; the proposal says
// so beside every number it converted, for the person to check.
const remPx = 16

// designToken is one token of a DTCG file: its path, its type (its own or
// the nearest group's) and its value.
type designToken struct {
	path  []string
	typ   string
	value any
}

func (t designToken) name() string { return strings.Join(t.path, ".") }

// ProposeSurfaceFromTokens reads a DTCG design tokens file and proposes a
// surface profile from it. file names the file in the messages and in the
// proposal. It fails when the file states nothing a surface profile holds.
func ProposeSurfaceFromTokens(data []byte, file string, opts SurfaceTokenOptions) (SurfaceTokenProposal, error) {
	out := SurfaceTokenProposal{File: file, Sources: []SurfaceTokenSource{}}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return out, fmt.Errorf("read %s as a design tokens file: %w", file, err)
	}
	var tokens []designToken
	collectTokens(root, nil, "", &tokens)
	if len(tokens) == 0 {
		return out, fmt.Errorf("%s contains no design tokens: a token is an object with a $value", file)
	}
	slices.SortFunc(tokens, func(a, b designToken) int { return strings.Compare(a.name(), b.name()) })
	byPath := make(map[string]designToken, len(tokens))
	for _, t := range tokens {
		byPath[t.name()] = t
	}
	r := tokenReader{byPath: byPath}

	p := &surface.Profile{ID: opts.ID, Name: opts.Name, FormFactor: opts.FormFactor}
	m := &surface.Measure{}
	r.readMeasure(tokens, m, &out)
	if *m != (surface.Measure{}) {
		p.Measure = m
	}
	r.readSlots(tokens, p, &out)
	out.Skipped = r.skipped
	if p.Measure == nil && len(p.Slots) == 0 {
		return out, fmt.Errorf("%s states no font family, font size, line width or component character or line limit", file)
	}
	if !surface.IsSlug(p.ID) {
		return out, fmt.Errorf("surface profile id %q is not a slug (lowercase letters, digits and hyphens, starting with a letter); name one with --id", p.ID)
	}
	if err := p.Validate("surface " + p.ID); err != nil {
		return out, err
	}
	out.Profile = p
	return out, nil
}

// collectTokens walks a DTCG group, appending every token under it. A token
// is an object with a $value; any other object is a group, whose $type its
// tokens inherit. Keys starting with $ are properties, never children.
func collectTokens(group map[string]any, path []string, typ string, out *[]designToken) {
	if t, ok := group["$type"].(string); ok {
		typ = t
	}
	for key, v := range group {
		if strings.HasPrefix(key, "$") {
			continue
		}
		child, ok := v.(map[string]any)
		if !ok {
			continue
		}
		at := append(slices.Clone(path), key)
		if value, ok := child["$value"]; ok {
			ttyp := typ
			if t, ok := child["$type"].(string); ok {
				ttyp = t
			}
			*out = append(*out, designToken{path: at, typ: ttyp, value: value})
			continue
		}
		collectTokens(child, at, typ, out)
	}
}

// tokenReader resolves values and records what it could not read.
type tokenReader struct {
	byPath  map[string]designToken
	skipped []string
}

// resolve follows an alias ("{group.token}") to the value it names, through
// at most a few aliases, and returns the token the value came from.
func (r *tokenReader) resolve(v any) (any, bool) {
	for range 8 {
		s, ok := v.(string)
		if !ok || !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
			return v, true
		}
		t, ok := r.byPath[strings.TrimSuffix(strings.TrimPrefix(s, "{"), "}")]
		if !ok {
			return nil, false
		}
		v = t.value
	}
	return nil, false
}

// px reads a dimension as CSS pixels: "16px", "1rem", or the object form
// {"value": 16, "unit": "px"}. note says how a rem or an em was converted.
func (r *tokenReader) px(v any) (value float64, note string, ok bool) {
	v, ok = r.resolve(v)
	if !ok {
		return 0, "", false
	}
	var n float64
	var unit string
	switch d := v.(type) {
	case string:
		s := strings.TrimSpace(d)
		i := strings.IndexFunc(s, func(c rune) bool { return unicode.IsLetter(c) || c == '%' })
		if i <= 0 {
			return 0, "", false
		}
		f, err := strconv.ParseFloat(s[:i], 64)
		if err != nil {
			return 0, "", false
		}
		n, unit = f, s[i:]
	case map[string]any:
		f, fok := d["value"].(float64)
		u, uok := d["unit"].(string)
		if !fok || !uok {
			return 0, "", false
		}
		n, unit = f, u
	case float64:
		n, unit = d, "px"
	default:
		return 0, "", false
	}
	switch strings.ToLower(unit) {
	case "px":
		return n, "", true
	case "rem", "em":
		return n * remPx, fmt.Sprintf("%g%s read as %gpx, at %dpx to the %s", n, unit, n*remPx, remPx, unit), true
	}
	return 0, "", false
}

// family reads a font family: a name, or the first of a list.
func (r *tokenReader) family(v any) (string, bool) {
	v, ok := r.resolve(v)
	if !ok {
		return "", false
	}
	switch f := v.(type) {
	case string:
		return strings.TrimSpace(f), f != ""
	case []any:
		if len(f) > 0 {
			if s, ok := r.resolve(f[0]); ok {
				name, isString := s.(string)
				return strings.TrimSpace(name), isString && name != ""
			}
		}
	}
	return "", false
}

// tokenSegment is a path segment compared without case, hyphens, underscores or
// spaces: "font-size", "fontSize" and "Font Size" read alike.
func tokenSegment(s string) string {
	return strings.Map(func(c rune) rune {
		if c == '-' || c == '_' || c == ' ' {
			return -1
		}
		return unicode.ToLower(c)
	}, s)
}

// bodyRank ranks a token by how likely it states the body text: one whose
// path names the body comes first, then a base or default style.
func bodyRank(t designToken) int {
	rank := 0
	for _, seg := range t.path {
		switch tokenSegment(seg) {
		case "body", "paragraph", "bodytext":
			rank = max(rank, 3)
		case "base", "default", "text", "md", "medium", "regular":
			rank = max(rank, 2)
		}
	}
	return rank
}

// best returns the highest-ranked token, the first in path order among
// equals.
func best(ts []designToken) (designToken, bool) {
	if len(ts) == 0 {
		return designToken{}, false
	}
	top := ts[0]
	for _, t := range ts[1:] {
		if bodyRank(t) > bodyRank(top) {
			top = t
		}
	}
	return top, true
}

// hasSegment reports whether the token's path holds a segment that reads as
// one of names.
func hasSegment(t designToken, names ...string) bool {
	for _, seg := range t.path {
		if slices.Contains(names, tokenSegment(seg)) {
			return true
		}
	}
	return false
}

// lineWidthNames are the segments a line-width token is named by.
var lineWidthNames = []string{"measure", "linewidth", "linelength", "contentwidth", "maxwidth", "textwidth", "readingwidth"}

// readMeasure fills m from the body typography: a typography token's font
// family and size, else fontFamily and font-size tokens, and a dimension
// named as a line width.
func (r *tokenReader) readMeasure(tokens []designToken, m *surface.Measure, out *SurfaceTokenProposal) {
	var typography, families, sizes, widths []designToken
	for _, t := range tokens {
		switch {
		case t.typ == "typography":
			typography = append(typography, t)
		case t.typ == "fontFamily":
			families = append(families, t)
		case t.typ == "dimension" && hasSegment(t, lineWidthNames...):
			widths = append(widths, t)
		case t.typ == "dimension" && hasSegment(t, "fontsize", "fontsizes", "size", "sizes") && hasSegment(t, "font", "fontsize", "fontsizes", "typography", "type", "text"):
			sizes = append(sizes, t)
		}
	}
	if t, ok := best(typography); ok {
		if v, isObject := t.value.(map[string]any); isObject {
			if f, ok := r.family(v["fontFamily"]); ok {
				m.FontFamily = f
				out.Sources = append(out.Sources, SurfaceTokenSource{Field: "measure.font_family", Token: t.name(), Value: f})
			}
			if px, note, ok := r.px(v["fontSize"]); ok {
				m.FontSize = px
				out.Sources = append(out.Sources, SurfaceTokenSource{Field: "measure.font_size", Token: t.name(), Value: formatNumber(px), Note: note})
			}
		}
	}
	if m.FontFamily == "" {
		if t, ok := best(families); ok {
			if f, ok := r.family(t.value); ok {
				m.FontFamily = f
				out.Sources = append(out.Sources, SurfaceTokenSource{Field: "measure.font_family", Token: t.name(), Value: f})
			}
		}
	}
	if m.FontSize == 0 {
		if t, ok := best(sizes); ok {
			if px, note, ok := r.px(t.value); ok {
				m.FontSize = px
				out.Sources = append(out.Sources, SurfaceTokenSource{Field: "measure.font_size", Token: t.name(), Value: formatNumber(px), Note: note})
			} else {
				r.skipped = append(r.skipped, t.name()+" (a font size in a unit other than px, rem or em)")
			}
		}
	}
	if t, ok := best(widths); ok {
		if px, note, ok := r.px(t.value); ok && px > 0 {
			m.WidthPx = int(math.Round(px))
			out.Sources = append(out.Sources, SurfaceTokenSource{Field: "measure.width_px", Token: t.name(), Value: strconv.Itoa(m.WidthPx), Note: note})
		} else {
			r.skipped = append(r.skipped, t.name()+" (a line width in a unit other than px, rem or em)")
		}
	}
}

// The last segment of a component token that states a character limit, and
// one that states a line limit.
var (
	charLimitNames = []string{"maxchars", "maxlength", "maxcharacters", "charlimit", "characterlimit", "charcount", "maxcharcount"}
	lineLimitNames = []string{"maxlines", "lineclamp", "linelimit", "maxlinecount"}
)

// groupNames are path segments that group components rather than name one.
var groupNames = []string{"component", "components", "comp", "ui", "tokens", "limit", "limits", "content", "text", "copy", "size", "sizes"}

// readSlots fills p's slots from component tokens whose name states a
// character or line limit, under the component the nearest group names.
func (r *tokenReader) readSlots(tokens []designToken, p *surface.Profile, out *SurfaceTokenProposal) {
	for _, t := range tokens {
		last := tokenSegment(t.path[len(t.path)-1])
		chars, lines := slices.Contains(charLimitNames, last), slices.Contains(lineLimitNames, last)
		if !chars && !lines {
			continue
		}
		kind := slotKindOf(t.path[:len(t.path)-1])
		if kind == "" {
			r.skipped = append(r.skipped, t.name()+" (no component named above it)")
			continue
		}
		v, ok := r.resolve(t.value)
		n, isNumber := v.(float64)
		if !ok || !isNumber || n <= 0 || n != math.Trunc(n) {
			r.skipped = append(r.skipped, t.name()+" (not a positive whole number)")
			continue
		}
		if p.Slots == nil {
			p.Slots = map[string]surface.Slot{}
		}
		s := p.Slots[kind]
		field := "slots." + kind + ".max_chars"
		if chars {
			s.MaxChars = int(n)
		} else {
			s.MaxLines = int(n)
			field = "slots." + kind + ".max_lines"
		}
		p.Slots[kind] = s
		out.Sources = append(out.Sources, SurfaceTokenSource{Field: field, Token: t.name(), Value: strconv.Itoa(int(n))})
	}
}

// slotKindOf names the slot kind a component token's groups name: the
// outermost that is a conventional slot kind (or its plural), so a button's
// label (button.label) reads as the button; else the nearest that is not a
// grouping word, as a slug.
func slotKindOf(groups []string) string {
	for _, g := range groups {
		k := kebab(g)
		for _, cand := range []string{k, strings.TrimSuffix(k, "s")} {
			if slices.Contains(surface.SlotKinds(), cand) {
				return cand
			}
		}
	}
	for _, g := range slices.Backward(groups) {
		if k := kebab(g); surface.IsSlug(k) && !slices.Contains(groupNames, tokenSegment(g)) {
			return k
		}
	}
	return ""
}

// kebab writes a token segment as a slug: "notificationTitle" and
// "Notification Title" become "notification-title".
func kebab(s string) string {
	var b strings.Builder
	prevLower := false
	for _, c := range s {
		switch {
		case c == '_' || c == ' ' || c == '-':
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
			prevLower = false
		case unicode.IsUpper(c):
			if prevLower {
				b.WriteByte('-')
			}
			b.WriteRune(unicode.ToLower(c))
			prevLower = false
		default:
			b.WriteRune(c)
			prevLower = unicode.IsLower(c) || unicode.IsDigit(c)
		}
	}
	return strings.Trim(b.String(), "-")
}

// formatNumber writes a size without a trailing ".0".
func formatNumber(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
