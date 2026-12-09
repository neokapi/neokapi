// Package fit measures rendered fit for surface profiles: how many lines a
// text wraps to at a surface's line width and font size (surface.Measure).
// Importing it registers its measurer with core/surface.
//
// The glyph widths come from a reference face rather than the surface's own
// font, which kapi does not have: Go Mono for a family whose name reads as
// monospace, Go Regular (a proportional sans) for any other. A glyph neither
// face holds is one em wide when East Asian width marks it wide or
// full-width, and half an em otherwise. Text wraps the way a browser wraps
// `white-space: normal` text: at spaces, between two wide characters, and
// inside a word only when the word alone is wider than the line.
package fit

import (
	"errors"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/width"

	"github.com/neokapi/neokapi/core/surface"
)

func init() { surface.RegisterMeasurer(Measurer{}) }

// Measurer wraps text at a surface's measure and counts the lines.
type Measurer struct{}

// Lines returns how many lines text wraps to under m. Lines are counted as
// constraint.Count counts them: a single trailing line break opens no line,
// and empty text has none. It errors when m states no width or font size.
func (Measurer) Lines(text string, m surface.Measure) (int, error) {
	if m.WidthPx <= 0 || m.FontSize <= 0 {
		return 0, errors.New("fit: the measure needs a width and a font size")
	}
	text = strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
	if text == "" {
		return 0, nil
	}
	f, err := faceFor(m.FontFamily)
	if err != nil {
		return 0, err
	}
	lines := 0
	for para := range strings.SplitSeq(text, "\n") {
		lines += f.wrap(strings.TrimSuffix(para, "\r"), float64(m.WidthPx)/m.FontSize)
	}
	return lines, nil
}

// face is a reference face's advances in ems, cached per rune.
type face struct {
	font *sfnt.Font
	upem float64

	mu  sync.Mutex
	buf sfnt.Buffer
	em  map[rune]float64
}

var (
	regular, mono       *face
	loadOnce            sync.Once
	errRegular, errMono error
)

func load(data []byte) (*face, error) {
	f, err := sfnt.Parse(data)
	if err != nil {
		return nil, err
	}
	return &face{font: f, upem: float64(f.UnitsPerEm()), em: map[rune]float64{}}, nil
}

// monoNames are the parts of a family name that read as monospace.
var monoNames = []string{"mono", "courier", "consol", "menlo", "code", "fixed", "typewriter"}

func faceFor(family string) (*face, error) {
	loadOnce.Do(func() {
		regular, errRegular = load(goregular.TTF)
		mono, errMono = load(gomono.TTF)
	})
	lower := strings.ToLower(family)
	for _, n := range monoNames {
		if strings.Contains(lower, n) {
			return mono, errMono
		}
	}
	return regular, errRegular
}

// advance is r's width in ems.
func (f *face) advance(r rune) float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.em[r]; ok {
		return a
	}
	a := fallbackAdvance(r)
	if idx, err := f.font.GlyphIndex(&f.buf, r); err == nil && idx != 0 {
		ppem := fixed.Int26_6(f.upem * 64)
		if adv, err := f.font.GlyphAdvance(&f.buf, idx, ppem, font.HintingNone); err == nil {
			a = float64(adv) / 64 / f.upem
		}
	}
	f.em[r] = a
	return a
}

// fallbackAdvance is the width in ems of a glyph the reference face lacks.
func fallbackAdvance(r rune) float64 {
	if wide(r) {
		return 1
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	return 0.5
}

// wide reports whether r is East Asian wide or full-width, so a line may
// break before or after it.
func wide(r rune) bool {
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return true
	}
	return false
}

// wrap counts the lines one paragraph takes at a line width of lineEm ems.
// An empty paragraph is one line.
func (f *face) wrap(para string, lineEm float64) int {
	const epsilon = 1e-9
	lines, used := 1, 0.0
	space := f.advance(' ')
	pendingSpace := false
	// place puts a segment that may not break inside on the line, opening a
	// new line when it does not fit after what is there.
	place := func(seg []rune) {
		w := 0.0
		for _, r := range seg {
			w += f.advance(r)
		}
		gap := 0.0
		if pendingSpace && used > 0 {
			gap = space
		}
		pendingSpace = false
		switch {
		case used+gap+w <= lineEm+epsilon:
			used += gap + w
		case w <= lineEm+epsilon:
			lines++
			used = w
		default:
			// A word wider than the line breaks between its characters.
			if used > 0 {
				lines++
				used = 0
			}
			for _, r := range seg {
				a := f.advance(r)
				if used > 0 && used+a > lineEm+epsilon {
					lines++
					used = 0
				}
				used += a
			}
		}
	}
	var word []rune
	flush := func() {
		if len(word) > 0 {
			place(word)
			word = word[:0]
		}
	}
	for _, r := range para {
		switch {
		case r == ' ' || r == '\t' || r == '　' || (unicode.IsSpace(r) && r != ' '):
			flush()
			pendingSpace = true
		case wide(r):
			flush()
			place([]rune{r})
		default:
			word = append(word, r)
		}
	}
	flush()
	return lines
}
