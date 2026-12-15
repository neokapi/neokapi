package pseudo

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/model"
)

// AutoExpansion asks for the expansion rule of the Below style
// (AutoExpansionPercent) instead of a fixed percentage.
const AutoExpansion = -1

// Options configures one transform.
type Options struct {
	// Style selects the accent table.
	Style Style
	// Prefix and Suffix wrap the whole text or run sequence once. They are
	// used as given, so empty markers add nothing; DefaultOptions fills in
	// the style's own.
	Prefix string
	Suffix string
	// ExpansionPercent pads the text by this share of its length. Zero adds
	// no padding; AutoExpansion uses AutoExpansionPercent.
	ExpansionPercent int
	// DoNotTranslate lists strings that pass through unchanged wherever they
	// occur as whole words, matched without regard to case.
	DoNotTranslate []string
}

// DefaultOptions returns the markers and expansion a style uses by default:
// ▒ markers and no padding for Above, ⟦ ⟧ markers and the falling expansion
// for Below.
func DefaultOptions(s Style) Options {
	prefix, suffix := Wrap(s)
	o := Options{Style: s, Prefix: prefix, Suffix: suffix}
	if s == Below {
		o.ExpansionPercent = AutoExpansion
	}
	return o
}

// Text transforms one string: accents, padding and markers. Arguments, printf
// conversions and markup tags inside it pass through (see Accent), and so do
// the do-not-translate terms.
func Text(text string, o Options) string {
	var body strings.Builder
	for _, piece := range ProtectTerms(text, sortedTerms(o.DoNotTranslate)) {
		if piece.Text.NoTranslate {
			body.WriteString(piece.Text.Text)
			continue
		}
		body.WriteString(Accent(piece.Text.Text, o.Style))
	}
	accented := body.String()
	return o.Prefix + accented + Padding(VisibleLen(accented), o.ExpansionPercent) + o.Suffix
}

// Runs transforms a run sequence. Text runs are accented; a text run marked
// no-translate, a placeholder, a paired code, a sub-block reference and every
// other non-text run pass through unchanged. Plural and select forms are
// transformed recursively, each form wrapped on its own. The markers wrap the
// whole sequence exactly once, and the padding sits inside them.
func Runs(runs []model.Run, o Options) []model.Run {
	if len(runs) == 0 {
		return runs
	}
	terms := sortedTerms(o.DoNotTranslate)

	out := make([]model.Run, 0, len(runs)+2)
	visible := 0
	for _, r := range runs {
		switch {
		case r.Text != nil && r.Text.NoTranslate:
			// A code span, a <kbd>, a <samp>: carried through untouched, flag
			// and all, so the writer puts back what it read.
			out = append(out, model.Run{Text: &model.TextRun{Text: r.Text.Text, NoTranslate: true}})
		case r.Text != nil:
			// A do-not-translate term inside ordinary prose splits the run.
			// Protected text is left out of the expansion count: it is not
			// going to grow in a real translation either.
			for _, piece := range ProtectTerms(r.Text.Text, terms) {
				if piece.Text.NoTranslate {
					out = append(out, piece)
					continue
				}
				accented := Accent(piece.Text.Text, o.Style)
				visible += VisibleLen(accented)
				out = append(out, model.TextR(accented))
			}
		case r.Plural != nil:
			forms := make(map[model.PluralForm][]model.Run, len(r.Plural.Forms))
			for k, v := range r.Plural.Forms {
				forms[k] = Runs(v, o)
			}
			out = append(out, model.PluralR(model.PluralRun{Pivot: r.Plural.Pivot, Forms: forms}))
		case r.Select != nil:
			cases := make(map[string][]model.Run, len(r.Select.Cases))
			for k, v := range r.Select.Cases {
				cases[k] = Runs(v, o)
			}
			out = append(out, model.SelectR(model.SelectRun{Pivot: r.Select.Pivot, Cases: cases}))
		default:
			out = append(out, r)
		}
	}

	if pad := Padding(visible, o.ExpansionPercent); pad != "" {
		last := out[len(out)-1]
		if last.Text != nil && !last.Text.NoTranslate {
			last.Text.Text += pad
			out[len(out)-1] = last
		} else {
			out = append(out, model.TextR(pad))
		}
	}

	// An empty marker adds no run: a wrap run carrying "" still changes the
	// run sequence, and a consumer that compares a target's shape against its
	// source rejects the target for it.
	if o.Prefix != "" {
		out = append([]model.Run{model.TextR(o.Prefix)}, out...)
	}
	if o.Suffix != "" {
		out = append(out, model.TextR(o.Suffix))
	}
	return out
}

// Padding returns the expansion padding for a text of n visible characters: a
// space and one PadRune per percent share, or "" when there is none.
func Padding(n, percent int) string {
	if percent == AutoExpansion {
		percent = AutoExpansionPercent(n)
	}
	if percent <= 0 || n <= 0 {
		return ""
	}
	k := (n * percent) / 100
	if k <= 0 {
		return ""
	}
	return " " + strings.Repeat(string(PadRune), k)
}

// VisibleLen counts the characters of s a reader sees: runes, less the
// combining marks that sit on another letter. The two styles then pad the
// same source to the same length.
func VisibleLen(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.Is(unicode.Mn, r) {
			n++
		}
	}
	return n
}

// Accent replaces ASCII letters with the style's accented forms and leaves
// every other rune untouched.
//
// A `{...}` argument is passed through verbatim: its braces and name are keys
// the runtime uses for parameter substitution, and accenting them would break
// the lookup. An ICU plural, selectordinal or select argument is the
// exception: its name, keyword and selectors stay as written and the message
// of each form is transformed, so an untranslated form shows like any other
// text.
//
// A printf conversion and an HTML or XML tag pass through the same way. A
// catalog read as plain text carries `%d` and `<b>` as text rather than as
// placeholder runs, and the runtime reads them: Go prints an accented `%đ` as
// `%!đ(int=3)`.
func Accent(text string, s Style) string {
	tbl := table(s)
	var b strings.Builder
	b.Grow(len(text) + len(text)/2)
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		switch {
		case r == '{':
			end := closingBrace(text, i)
			if end < 0 {
				// Unbalanced braces are no argument a runtime reads; the rest
				// is copied as written.
				b.WriteString(text[i:])
				return b.String()
			}
			b.WriteString(accentArgument(text[i:end+1], s))
			i = end + 1
			continue
		case r == '%':
			if verb := printfVerb.FindString(text[i:]); verb != "" {
				b.WriteString(verb)
				i += len(verb)
				continue
			}
		case r == '<':
			if tag := markupTag.FindString(text[i:]); tag != "" {
				b.WriteString(tag)
				i += len(tag)
				continue
			}
		default:
			if replacement, ok := tbl[r]; ok {
				b.WriteString(replacement)
				i += size
				continue
			}
		}
		b.WriteRune(r)
		i += size
	}
	return b.String()
}

// Unaccent reverses Accent for both styles: accented letters go back to ASCII
// and the combining dots the tables add are dropped. Markers and padding are
// left in place.
func Unaccent(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if orig, ok := reverseTable[r]; ok {
			b.WriteRune(orig)
			continue
		}
		if string(r) == CombiningDotAbove || string(r) == CombiningDotBelow {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

var reverseTable = func() map[rune]rune {
	rev := map[rune]rune{}
	for _, tbl := range []map[rune]string{aboveTable, belowTable} {
		for ascii, form := range tbl {
			r, size := utf8.DecodeRuneInString(form)
			if size == len(form) && r != ascii {
				rev[r] = ascii
			}
		}
	}
	return rev
}()

// closingBrace returns the index of the `}` that closes the `{` at open, or -1
// when the braces do not balance.
func closingBrace(text string, open int) int {
	depth := 0
	for i := open; i < len(text); i++ {
		switch text[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// accentArgument transforms one `{...}` argument. A plural, selectordinal or
// select argument keeps its name, keyword, offset and selectors, and the
// message of each form is transformed. Any other argument (`{name}`,
// `{n, number}`, `{{name}}`, a brace in a code sample) is returned unchanged.
func accentArgument(arg string, s Style) string {
	inner := arg[1 : len(arg)-1]
	name, rest, ok := strings.Cut(inner, ",")
	if !ok || strings.ContainsAny(name, "{}") {
		return arg
	}
	kind, forms, ok := strings.Cut(rest, ",")
	if !ok {
		return arg
	}
	switch strings.TrimSpace(kind) {
	case "plural", "selectordinal", "select":
	default:
		return arg
	}
	transformed, ok := accentForms(forms, s)
	if !ok {
		return arg
	}
	return "{" + name + "," + kind + "," + transformed + "}"
}

// accentForms transforms the `selector {message}` pairs of a plural or select
// argument. Whitespace and selectors (`=0`, `one`, `offset:1`) are kept as
// written. It reports false when the text is not a sequence of such pairs, and
// the caller then leaves the argument alone.
func accentForms(forms string, s Style) (string, bool) {
	var b strings.Builder
	b.Grow(len(forms))
	sawForm := false
	for i := 0; i < len(forms); {
		switch c := forms[i]; c {
		case ' ', '\t', '\n', '\r':
			b.WriteByte(c)
			i++
		case '{':
			end := closingBrace(forms, i)
			if end < 0 {
				return "", false
			}
			b.WriteByte('{')
			b.WriteString(Accent(forms[i+1:end], s))
			b.WriteByte('}')
			sawForm = true
			i = end + 1
		case '}':
			return "", false
		default:
			// A selector or an offset, up to the next space or brace.
			j := i
			for j < len(forms) && !strings.ContainsRune(" \t\n\r{}", rune(forms[j])) {
				j++
			}
			b.WriteString(forms[i:j])
			i = j
		}
	}
	return b.String(), sawForm
}

// printfVerb matches one printf conversion at the start of a string: `%%`, a
// Python mapping key (`%(name)s`), Go's explicit argument index (`%[1]d`), a
// positional argument (`%1$s`), flags, width and precision, a C length
// modifier (`%lld`) and Objective-C's `%@`. A space is not read as a flag, so
// the `% o` in "50% of" stays prose.
var printfVerb = regexp.MustCompile(`^%(?:%|(?:\([^)]+\))?(?:\[\d+\])?[-+#0]*(?:\d+\$)?(?:\*|\d+)?(?:\.(?:\*|\d+)?)?(?:hh|h|ll|l|L|q|j|z|t)?[A-Za-z@])`)

// markupTag matches one HTML or XML tag at the start of a string: an opening
// tag with optional attributes, a closing tag, or a self-closing tag. The name
// must start right after `<` (or `</`) with a letter, so prose such as
// "a < b" or "<3" stays text and is accented.
var markupTag = regexp.MustCompile(`^</?[A-Za-z][A-Za-z0-9:_-]*(?:\s+[^<>]*?)?\s*/?>`)

// PrintfPattern and MarkupPattern are the source of the two patterns above,
// for the generated TypeScript tables.
var (
	PrintfPattern = printfVerb.String()[1:]
	MarkupPattern = markupTag.String()[1:]
)

// sortedTerms returns the terms longest first, so a term that contains another
// is matched whole: "neokapi" before "kapi".
func sortedTerms(terms []string) []string {
	if len(terms) == 0 {
		return nil
	}
	out := make([]string, 0, len(terms))
	for _, t := range terms {
		if t != "" {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// ProtectTerms splits text around every do-not-translate term it contains,
// marking each match no-translate so the accent pass leaves it alone. terms
// should be longest first.
//
// Matching is case-insensitive and keeps the source's own casing: "Kapi" in a
// navbar and "kapi" in prose both name the product. A match must be a whole
// word, so a longer word that merely starts with a product name is ordinary
// prose.
func ProtectTerms(text string, terms []string) []model.Run {
	if text == "" || len(terms) == 0 {
		return []model.Run{{Text: &model.TextRun{Text: text}}}
	}
	lower := strings.ToLower(text)

	var runs []model.Run
	add := func(s string, dnt bool) {
		if s == "" {
			return
		}
		runs = append(runs, model.Run{Text: &model.TextRun{Text: s, NoTranslate: dnt}})
	}

	cursor := 0
	for i := 0; i < len(text); {
		matched := 0
		for _, term := range terms {
			if !strings.HasPrefix(lower[i:], strings.ToLower(term)) {
				continue
			}
			if !boundedAt(text, i, len(term)) {
				continue
			}
			matched = len(term)
			break
		}
		if matched == 0 {
			i++
			continue
		}
		add(text[cursor:i], false)
		add(text[i:i+matched], true)
		i += matched
		cursor = i
	}
	add(text[cursor:], false)

	if len(runs) == 0 {
		return []model.Run{{Text: &model.TextRun{Text: text}}}
	}
	return runs
}

// boundedAt reports whether the slice of length n at i is a whole word: neither
// neighbour may be a letter or a digit.
func boundedAt(text string, i, n int) bool {
	if i > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:i])
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	if i+n < len(text) {
		r, _ := utf8.DecodeRuneInString(text[i+n:])
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
