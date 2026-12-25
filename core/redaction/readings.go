package redaction

import (
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/neokapi/neokapi/core/model"
)

// A text can write a value in more than one way: over two lines, with a soft
// hyphen in it, escaped in a JSON payload, with formatting inside. A search for
// a value reads the text in each of these ways (readingsOf), and compares in
// each what a reader sees (folded). What it finds is a span of the text as it
// stands, so the token replaces all of it and a restore gives it all back.

// A reading is a text as one way of reading it shows it.
type reading struct {
	text string
	// from is the reading this one was made from, and parts say which stretch
	// of its text each stretch of text stands for. Both are nil for the text
	// itself.
	from  *reading
	parts []part
	// escaped counts how many times over the text is read as the inside of a
	// JSON string. bare says that marks the text writes are left out or read as
	// something else, so a value found here is kept as from writes it.
	escaped int
	bare    bool
}

// part says that the text of a reading from the byte at on, up to where the next
// part begins, stands for in. same says that it is written there byte for byte.
type part struct {
	at   int
	in   span
	same bool
}

type span struct{ from, to int }

// match returns m, a span of the reading's text, as a span of the text itself.
//
// Original is what the token stands for, so it holds the value with the tags,
// the emphasis marks and the character references written in it. A value in a
// JSON string is kept without the escapes, which whoever reads the JSON decodes.
func (r *reading) match(m Match) Match {
	out, at := m, span{m.Start, m.End}
	out.escaped = r.escaped
	for kept := false; r.from != nil; r = r.from {
		at = r.under(at)
		if kept {
			continue
		}
		plain := r.escaped > 0 && r.from.escaped == 0 && !inJSONString(r.from.text, at)
		if kept = !r.bare && !plain; kept {
			continue
		}
		if plain {
			out.escaped = 0
		}
		if written := r.from.text[at.from:at.to]; written != m.Original {
			out.Original, out.whole = written, m.Original
		}
	}
	out.Start, out.End = at.from, at.to
	return out
}

// inJSONString reports whether the span at of s sits in a string of a JSON
// value: between two quotation marks that stand where JSON has them.
func inJSONString(s string, at span) bool {
	quote := func(i int) bool {
		n := 0
		for i-n > 0 && s[i-n-1] == '\\' {
			n++
		}
		return s[i] == '"' && n%2 == 0
	}
	from, to := at.from-1, at.to
	for from >= 0 && !quote(from) {
		from--
	}
	for to < len(s) && !quote(to) {
		to++
	}
	if from < 0 || to == len(s) {
		return false
	}
	before, after := strings.TrimSpace(s[:from]), strings.TrimSpace(s[to+1:])
	return (before == "" || strings.ContainsRune(":,[{", rune(before[len(before)-1]))) &&
		(after == "" || strings.ContainsRune(":,]}", rune(after[0])))
}

// under returns the span of from's text that the span at of r's text covers.
func (r *reading) under(at span) span {
	return span{r.source(at.from).from, r.source(at.to - 1).to}
}

// source returns the span of from's text that the byte i of r's text stands for.
func (r *reading) source(i int) span {
	p := r.parts[sort.Search(len(r.parts), func(k int) bool { return r.parts[k].at > i })-1]
	if p.same {
		return span{p.in.from + i - p.at, p.in.from + i - p.at + 1}
	}
	return p.in
}

// A rewriter makes a reading from another one, stretch by stretch.
type rewriter struct {
	from  *reading
	at    int
	text  strings.Builder
	parts []part
}

// put adds text for the bytes [from, to) of the reading it is made from. The
// bytes before them are kept as they are.
func (w *rewriter) put(text string, from, to int) {
	w.keep(from)
	if text != "" {
		w.parts = append(w.parts, part{at: w.text.Len(), in: span{from, to}})
		w.text.WriteString(text)
	}
	w.at = to
}

func (w *rewriter) keep(to int) {
	if to > w.at {
		w.parts = append(w.parts, part{at: w.text.Len(), in: span{w.at, to}, same: true})
		w.text.WriteString(w.from.text[w.at:to])
		w.at = to
	}
}

// done returns the new reading, or nil when it reads the text as it stands.
func (w *rewriter) done() *reading {
	if w.at == 0 {
		return nil
	}
	w.keep(len(w.from.text))
	return &reading{text: w.text.String(), from: w.from, parts: w.parts, escaped: w.from.escaped}
}

// decodings bounds how often one text is decoded in the same way. A string of a
// JSON payload can hold JSON of its own, and a page can write `&amp;nbsp;`.
const decodings = 2

// readingsOf returns the ways a text can show a value. tokens are the tags the
// text shows a withheld value as.
//
// A text is read without its JSON escapes, since a JSON payload writes `Jane "JJ"
// Doe` as `Jane \"JJ\" Doe`, without its character references (`AT&amp;T`), and
// without the percent signs of an address (`jane%20doe`).
//
// Formatting splits a value, as a tag (`Jane <b>Doe</b>`) or as Markdown emphasis
// (`Jane **Doe**`), so each of these is also read without it. A key or an address
// joins words with marks (`jane_doe`), so each is also read with a space for each
// mark. A line break is a tag (`Jane<br>Doe`), so a text with tags is read once
// more with a space for each. A token stays: the text on its two sides belongs to
// no one value.
func readingsOf(texts []*reading, tokens map[string]bool) []*reading {
	out := slices.Clone(texts)
	for _, decode := range []func(*reading) *reading{(*reading).unescaped, (*reading).dereferenced, (*reading).unquoted} {
		for _, r := range slices.Clone(out) {
			for range decodings {
				if r = decode(r); r == nil {
					break
				}
				out = append(out, r)
			}
		}
	}
	for _, r := range slices.Clone(out) {
		if bare := r.unformatted(tokens); bare != nil {
			out = append(out, bare)
		}
		if words := r.separated(joints, tokens); words != nil {
			out = append(out, words)
		}
		if tag.MatchString(r.text) {
			if words := r.separated(separators, tokens); words != nil {
				out = append(out, words)
			}
		}
	}
	return out
}

var (
	references = regexp.MustCompile(`&(?:#[0-9]+|#[xX][0-9a-fA-F]+|[A-Za-z][A-Za-z0-9]*);`)
	percents   = regexp.MustCompile(`(?:%[0-9a-fA-F]{2})+`)
	tag        = regexp.MustCompile(`</?[A-Za-z][^<>]*>`)
	// formatting is what readers and prompts draw inside a value: a tag, a run
	// of Markdown emphasis or code marks, or the hyphen of a word divided at the
	// end of a line.
	formatting = regexp.MustCompile(tag.String() + "|[*_~`]+|-[ \t]*\r?\n[ \t>]*")
	// joints are the marks that can join two words, with the emphasis marks
	// beside them, and separators are these and the tags.
	joints     = regexp.MustCompile("[*~`]+|[-_./+]")
	separators = regexp.MustCompile(tag.String() + "|" + joints.String())
)

// jsonEscapes are the single-character JSON string escapes and what each
// stands for.
var jsonEscapes = map[byte]string{'"': `"`, '\\': `\`, '/': "/", 'b': "\b", 'f': "\f", 'n': "\n", 'r': "\r", 't': "\t"}

// unescaped returns r with each JSON string escape decoded, or nil when it holds
// none. An escape it cannot decode is kept as written.
func (r *reading) unescaped() *reading {
	w := rewriter{from: r}
	s := r.text
	for i := 0; ; {
		k := strings.IndexByte(s[i:], '\\')
		if k < 0 || i+k+1 >= len(s) {
			break
		}
		i += k
		if dec, ok := jsonEscapes[s[i+1]]; ok {
			w.put(dec, i, i+2)
			i += 2
			continue
		}
		c, ok := unicodeEscape(s[i:])
		if !ok {
			i++
			continue
		}
		n := 6
		if low, ok := unicodeEscape(s[i+n:]); ok && utf16.IsSurrogate(c) {
			if both := utf16.DecodeRune(c, low); both != unicode.ReplacementChar {
				c, n = both, 2*n
			}
		}
		w.put(string(c), i, i+n)
		i += n
	}
	out := w.done()
	if out != nil {
		// A value in a string of a string is kept as the outer one writes it.
		out.bare = r.escaped > 0
		out.escaped++
	}
	return out
}

// unicodeEscape decodes the \uXXXX that s begins with.
func unicodeEscape(s string) (rune, bool) {
	if len(s) < 6 || s[0] != '\\' || s[1] != 'u' {
		return 0, false
	}
	c, err := strconv.ParseUint(s[2:6], 16, 32)
	return rune(c), err == nil
}

// jsonEscape returns token as it reads inside a JSON string.
func jsonEscape(token string) string {
	raw, err := json.Marshal(token)
	if err != nil || len(raw) < 2 {
		return token
	}
	return string(raw[1 : len(raw)-1])
}

// dereferenced returns r with each character reference decoded, or nil.
func (r *reading) dereferenced() *reading {
	out := r.replaced(references, func(from, to int) string { return html.UnescapeString(r.text[from:to]) })
	if out != nil {
		out.bare = true
	}
	return out
}

// unquoted returns r with the percent signs of an address decoded, or nil.
func (r *reading) unquoted() *reading {
	out := r.replaced(percents, func(from, to int) string {
		quoted := r.text[from:to]
		if dec, err := url.PathUnescape(quoted); err == nil && utf8.ValidString(dec) {
			return dec
		}
		return quoted
	})
	if out != nil {
		out.bare = true
	}
	return out
}

// unformatted returns r without the formatting in it, or nil when it has none.
func (r *reading) unformatted(tokens map[string]bool) *reading {
	out := r.replaced(formatting, func(from, to int) string {
		if mark := r.text[from:to]; tokens[mark] {
			return mark
		}
		return ""
	})
	if out != nil {
		out.bare = true
	}
	return out
}

// separated returns r with a space for each of marks, or nil. A mark beside white
// space joins no words: it ends a sentence or stands for a dash.
func (r *reading) separated(marks *regexp.Regexp, tokens map[string]bool) *reading {
	out := r.replaced(marks, func(from, to int) string {
		switch mark := r.text[from:to]; mark[0] {
		case '<':
			if tokens[mark] {
				return mark
			}
			return " "
		case '*', '~', '`':
			return ""
		default:
			before, _ := utf8.DecodeLastRuneInString(r.text[:from])
			after, _ := utf8.DecodeRuneInString(r.text[to:])
			if unicode.IsSpace(before) || unicode.IsSpace(after) {
				return mark
			}
			return " "
		}
	})
	if out != nil {
		out.bare = true
	}
	return out
}

// replaced returns r with each part marks finds read as decode reads it, or nil
// when that changes nothing.
func (r *reading) replaced(marks *regexp.Regexp, decode func(from, to int) string) *reading {
	w := rewriter{from: r}
	for _, at := range marks.FindAllStringIndex(r.text, -1) {
		if dec := decode(at[0], at[1]); dec != r.text[at[0]:at[1]] {
			w.put(dec, at[0], at[1])
		}
	}
	return w.done()
}

// runsReadings returns the text of runs (TextOf) as a search reads it: with
// nothing where an inline code stands, since a code can stand inside a word,
// and with a space there, since it can be a line break or a no-break space. No
// value goes on across a withheld one, or across a plural or a select.
func runsReadings(runs []model.Run) []*reading {
	text := &reading{text: TextOf(runs)}
	w := rewriter{from: text}
	at, between := 0, ""
	for _, r := range runs {
		switch {
		case r.Text != nil:
			if between != "" && at > 0 {
				w.put(between, at, at)
			}
			at, between = at+len(r.Text.Text), ""
		case r.Plural != nil, r.Select != nil, r.Ph != nil && isRedactionPh(r.Ph):
			between = "\uFFFC"
		case between == "":
			between = " "
		}
	}
	if len(w.parts) == 0 {
		return []*reading{text}
	}
	w.keep(len(text.text))
	return []*reading{text, {text: w.text.String(), from: text, parts: w.parts, bare: true}}
}

// folded is a text under search, and what a reader sees of it, which is what a
// search compares.
type folded struct {
	text *reading
	// shown is the text without the characters that show nothing, with each
	// letter as one character.
	shown *reading
	// words is shown with one space for each run of white space, and one form
	// for each letter, hyphen and apostrophe.
	words *reading
	// anyCase is words with upper and lower case read alike.
	anyCase *reading
}

func fold(r *reading) *folded { return &folded{text: r} }

// forPatterns returns what a regular expression is matched against. It keeps
// white space as the text has it, since an expression says which it means.
func (f *folded) forPatterns() *reading {
	if f.shown == nil {
		f.shown = f.text.each(func(c rune) (string, bool) { return "", invisible(c) }).normal(norm.NFC)
	}
	return f.shown
}

// forWords returns what a term or a withheld value is looked for in.
func (f *folded) forWords() *reading {
	if f.words == nil {
		f.words = f.text.each(plainForm).normal(norm.NFKC).singleSpaced()
	}
	return f.words
}

// find returns each place where the text writes w.
func (f *folded) find(w wording, category string) []Match {
	r := f.forWords()
	if w.anyCase {
		if f.anyCase == nil {
			f.anyCase = r.inAnyCase()
		}
		r = f.anyCase
	}
	if w.text == "" {
		return nil
	}
	var out []Match
	for from := 0; ; {
		i := strings.Index(r.text[from:], w.text)
		if i < 0 {
			return out
		}
		at := span{from + i, from + i + len(w.text)}
		if w.apart && !f.standsApart(r, at) {
			_, n := utf8.DecodeRuneInString(r.text[at.from:])
			from = at.from + n
			continue
		}
		out = append(out, f.match(r, at, category))
		from = at.to
	}
}

// standsApart reports whether at, a span of r, is no part of a longer word. Each
// of its ends is one when r has one there, or when the text has. Folding can join
// what a reader sees apart: ™ is read as TM, ² as 2, and a character that shows
// nothing is left out.
func (f *folded) standsApart(r *reading, at span) bool {
	text, own := f.text.text, f.written(r, at)
	if joined(r.text, at.from) && (f.written(r, span{at.from - 1, at.from}).to > own.from || joined(text, own.from)) {
		return false
	}
	return !joined(r.text, at.to) || f.written(r, span{at.to, at.to + 1}).from >= own.to && !joined(text, own.to)
}

// joined reports whether a word of text goes on across the byte at.
func joined(text string, at int) bool {
	before, _ := utf8.DecodeLastRuneInString(text[:at])
	after, _ := utf8.DecodeRuneInString(text[at:])
	return isWord(before) && isWord(after)
}

// written returns the span of the text under search that at, a span of r, covers.
func (f *folded) written(r *reading, at span) span {
	for ; r != f.text; r = r.from {
		at = r.under(at)
	}
	return at
}

// match returns the span at of r as a match in the text under search.
func (f *folded) match(r *reading, at span, category string) Match {
	at = f.written(r, at)
	return Match{Start: at.from, End: at.to, Category: category, Original: f.text.text[at.from:at.to]}
}

// each returns r with read applied to each character that is not plain ASCII
// text, where read says how to read it, or that it stays.
func (r *reading) each(read func(rune) (string, bool)) *reading {
	w := rewriter{from: r}
	for i := 0; i < len(r.text); {
		c, n := rune(r.text[i]), 1
		if c >= ' ' && c < 0x7f {
			i++
			continue
		}
		if c >= utf8.RuneSelf {
			c, n = utf8.DecodeRuneInString(r.text[i:])
		}
		if text, ok := read(c); ok {
			w.put(text, i, i+n)
		}
		i += n
	}
	return w.or(r)
}

// or returns the new reading, or r when it reads the text as it stands.
func (w *rewriter) or(r *reading) *reading {
	if out := w.done(); out != nil {
		return out
	}
	return r
}

// invisible reports whether c shows nothing in a text: a soft hyphen, a space
// or a joiner without width, a mark of writing direction, a control character.
func invisible(c rune) bool {
	switch {
	case unicode.IsSpace(c), unicode.Is(unicode.Prepended_Concatenation_Mark, c), c >= 0xFFF9 && c <= 0xFFFB:
		return false
	}
	return unicode.In(c, unicode.Cf, unicode.Cc, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point)
}

// plainForm reads the forms of an apostrophe and of a hyphen as the plain one,
// and a character that shows nothing as nothing.
func plainForm(c rune) (string, bool) {
	switch c {
	case '\u2018', '\u2019', '\u201B', '\u2032', '\u02BC', '\u00B4':
		return "'", true
	case '\u2010', '\u2011', '\u2012', '\u2013', '\u2212':
		return "-", true
	}
	return "", invisible(c)
}

// inAnyCase returns r with one form for the upper and the lower case of each
// letter. The capitals of ß are SS.
func (r *reading) inAnyCase() *reading {
	lower := []byte(r.text)
	for i, c := range lower {
		if c >= 'A' && c <= 'Z' {
			lower[i] = c + 'a' - 'A'
		}
	}
	// Each byte stands for the one in its place.
	ascii := &reading{text: string(lower), from: r, parts: []part{{in: span{0, len(lower)}, same: true}}, escaped: r.escaped}
	return ascii.each(func(c rune) (string, bool) {
		if c == 'ß' || c == '\u1E9E' {
			return "ss", true
		}
		least := c
		for d := unicode.SimpleFold(c); d != c; d = unicode.SimpleFold(d) {
			least = min(least, d)
		}
		return string(least), least != c
	})
}

// normal returns r in the normalization form f.
func (r *reading) normal(f norm.Form) *reading {
	w := rewriter{from: r}
	for i := 0; ; {
		i += f.QuickSpanString(r.text[i:])
		if i == len(r.text) {
			return w.or(r)
		}
		n := f.NextBoundaryInString(r.text[i:], true)
		if s := r.text[i : i+n]; !f.IsNormalString(s) {
			w.put(f.String(s), i, i+n)
		}
		i += n
	}
}

// singleSpaced returns r with one space for each run of white space, and none
// where a line ends after the hyphen of a compound.
func (r *reading) singleSpaced() *reading {
	w := rewriter{from: r}
	for i := 0; i < len(r.text); {
		if c := r.text[i]; c > ' ' && c < utf8.RuneSelf && c != '\\' {
			i++
			continue
		}
		end := spaceEnd(r.text, i)
		if end == i {
			i++
			continue
		}
		switch run := r.text[i:end]; {
		case endsInHyphen(r.text[:i]) && strings.ContainsAny(run, "\r\n"):
			w.put("", i, end)
		case run != " ":
			w.put(" ", i, end)
		}
		i = end
	}
	return w.or(r)
}

// endsInHyphen reports whether s ends in a hyphen that joins a word to the next.
func endsInHyphen(s string) bool {
	word, ok := strings.CutSuffix(s, "-")
	last, _ := utf8.DecodeLastRuneInString(word)
	return ok && isWord(last)
}

// spaceEnd returns where the white space that begins at i ends, or i when none
// does. A line break counts with the marks that belong to it: a backslash or a
// plus sign before it, as Markdown and AsciiDoc write one, and the `>` of a block
// quote after it.
func spaceEnd(s string, i int) int {
	broke := false
	for at := i; ; {
		c, n := utf8.DecodeRuneInString(s[at:])
		switch {
		case n == 0:
			return at
		case unicode.IsSpace(c):
			broke = broke || c == '\n' || c == '\r'
		case broke && c == '>':
		case (c == '\\' || c == '+' && at > i) && at+1 < len(s) && (s[at+1] == '\n' || s[at+1] == '\r'):
		default:
			return at
		}
		at += n
	}
}

// A wording is a value a search looks for, as folded.forWords writes a text.
type wording struct {
	text string
	// anyCase finds the value in upper and lower case, for which text is written
	// as reading.inAnyCase writes it.
	anyCase bool
	// apart finds the value only where it is no part of a longer word.
	apart bool
}

// inAnyCase returns w as found in upper and lower case.
func (w wording) inAnyCase() wording {
	w.text, w.anyCase = (&reading{text: w.text}).inAnyCase().text, true
	return w
}

// wordingOf returns the wording of value. Its text is empty when value shows
// nothing.
func wordingOf(value string) wording {
	text := fold(&reading{text: value}).forWords().text
	if strings.TrimSpace(text) == "" {
		return wording{}
	}
	return wording{text: text}
}

// isWord reports whether r is part of a word. A script that writes no spaces
// between words has no word ends to look for, and a character that shows nothing
// can stand between two words.
func isWord(r rune) bool {
	if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar) {
		return false
	}
	return (unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)) && !invisible(r)
}
