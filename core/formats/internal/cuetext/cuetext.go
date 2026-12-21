// Package cuetext reads the inline markup of subtitle cue text (WebVTT cue
// spans, SRT tags) into inline codes, and writes cue text back from runs.
package cuetext

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// Dialect names the markup a cue's text may hold.
type Dialect int

const (
	// WebVTT is the cue-span markup of WebVTT: <c>, <i>, <b>, <u>, <ruby>,
	// <rt>, <v>, <lang>, timestamp tags and character references. A tag of
	// another name is markup a WebVTT parser drops, and reads as a
	// placeholder.
	WebVTT Dialect = iota
	// SRT is the markup SubRip players read: <b>, <i>, <u>, <s>, <font> in
	// any case, the brace forms {b} {i} {u} {s}, and {\...} overrides. SRT
	// has no character references.
	SRT
)

func (d Dialect) prefix() string {
	if d == SRT {
		return "srt"
	}
	return "vtt"
}

// vttTags are the WebVTT cue-span elements.
var vttTags = map[string]bool{"c": true, "i": true, "b": true, "u": true, "ruby": true, "rt": true, "v": true, "lang": true}

// srtTags are the elements SubRip players read.
var srtTags = map[string]bool{"b": true, "i": true, "u": true, "s": true, "font": true}

// semanticTypes are the run types of the elements both dialects share.
var semanticTypes = map[string]string{
	"b": "fmt:bold",
	"i": "fmt:italic",
	"u": "fmt:underline",
	"s": "fmt:strikethrough",
}

var (
	vttTimestampRE = regexp.MustCompile(`^<(?:\d+:)?[0-5]\d:[0-5]\d\.\d{3}>$`)
	charRefRE      = regexp.MustCompile(`^&(?:#[0-9]+|#[xX][0-9a-fA-F]+|[A-Za-z][A-Za-z0-9]*);`)
	srtBraceRE     = regexp.MustCompile(`^\{(/?)([biusBIUS])\}$`)
)

type tokenKind int

const (
	tokText tokenKind = iota
	tokOpen
	tokClose
	tokStandalone
)

type token struct {
	kind tokenKind
	data string
	name string // element name, lower case, for an open or close
	typ  string // run type of a standalone token
	sub  string
	pair int // index of the matching token, or -1
}

// Parse reads cue text into runs: text, a paired code for each start tag
// that a matching end tag closes, and a placeholder for every other tag,
// timestamp or character reference. Each code's data is the bytes the text
// held, so rendering the runs with their data gives text back unchanged.
func Parse(text string, d Dialect) []model.Run {
	toks := tokenize(text, d)
	if len(toks) == 0 {
		// Empty cue text reads as one empty text run, as model.NewBlock gives.
		return []model.Run{model.TextR("")}
	}
	pairTokens(toks)
	runs := make([]model.Run, 0, len(toks))
	ids := map[int]string{}
	next := 0
	newID := func() string { next++; return strconv.Itoa(next) }
	for i, t := range toks {
		switch {
		case t.kind == tokText:
			if n := len(runs); n > 0 && runs[n-1].Text != nil {
				runs[n-1].Text.Text += t.data
				continue
			}
			runs = append(runs, model.TextR(t.data))
		case t.kind == tokOpen && t.pair >= 0:
			id := newID()
			ids[t.pair] = id
			runs = append(runs, model.Run{PcOpen: &model.PcOpenRun{ID: id, Type: elementType(t.name), SubType: d.prefix() + ":" + t.name, Data: t.data}})
		case t.kind == tokClose && t.pair >= 0:
			runs = append(runs, model.Run{PcClose: &model.PcCloseRun{ID: ids[i], Type: elementType(t.name), SubType: d.prefix() + ":" + t.name, Data: t.data}})
		default:
			typ, sub := t.typ, t.sub
			if t.kind != tokStandalone {
				typ, sub = elementType(t.name), d.prefix()+":"+t.name
			}
			runs = append(runs, model.Run{Ph: &model.PlaceholderRun{ID: newID(), Type: typ, SubType: sub, Data: t.data}})
		}
	}
	return runs
}

// HasMarkup reports whether s holds anything Parse reads as a code.
func HasMarkup(s string, d Dialect) bool {
	for _, t := range tokenize(s, d) {
		if t.kind != tokText {
			return true
		}
	}
	return false
}

func elementType(name string) string {
	if t, ok := semanticTypes[name]; ok {
		return t
	}
	return "code:markup"
}

func tokenize(text string, d Dialect) []token {
	var toks []token
	textStart := 0
	flush := func(end int) {
		if end > textStart {
			toks = append(toks, token{kind: tokText, data: text[textStart:end], pair: -1})
		}
	}
	for i := 0; i < len(text); {
		var t token
		var n int
		switch text[i] {
		case '<':
			t, n = readTag(text[i:], d)
		case '&':
			if d == WebVTT {
				if m := charRefRE.FindString(text[i:]); m != "" {
					t, n = token{kind: tokStandalone, data: m, typ: "code:entity", sub: "vtt:entity", pair: -1}, len(m)
				}
			}
		case '{':
			if d == SRT {
				t, n = readBrace(text[i:])
			}
		}
		if n == 0 {
			i++
			continue
		}
		flush(i)
		toks = append(toks, t)
		i += n
		textStart = i
	}
	flush(len(text))
	return toks
}

// readTag reads the tag at the start of s, returning its length, or 0 when
// s does not start with markup of the dialect.
func readTag(s string, d Dialect) (token, int) {
	end := strings.IndexAny(s[1:], "<>\n\r")
	if end < 0 || s[1+end] != '>' {
		return token{}, 0
	}
	raw := s[:end+2]
	if d == WebVTT && vttTimestampRE.MatchString(raw) {
		return token{kind: tokStandalone, data: raw, typ: "code:markup", sub: "vtt:timestamp", pair: -1}, len(raw)
	}
	body := raw[1 : len(raw)-1]
	kind := tokOpen
	if strings.HasPrefix(body, "/") {
		kind, body = tokClose, body[1:]
	}
	name := body
	if kind == tokOpen {
		// A WebVTT start tag carries classes after a '.' and an annotation
		// after white space; an SRT <font> carries attributes.
		if j := strings.IndexAny(name, ". \t\f"); j >= 0 {
			if d == SRT && name[j] == '.' {
				return token{}, 0
			}
			name = name[:j]
		}
	}
	if d == SRT {
		name = strings.ToLower(name)
		if !srtTags[name] {
			return token{}, 0
		}
		return token{kind: kind, data: raw, name: name, pair: -1}, len(raw)
	}
	if name == "" {
		return token{}, 0
	}
	if !vttTags[name] {
		// A WebVTT parser drops a tag it does not know rather than showing
		// it, so it is markup too: a placeholder.
		return token{kind: tokStandalone, data: raw, typ: "code:markup", sub: "vtt:tag", pair: -1}, len(raw)
	}
	return token{kind: kind, data: raw, name: name, pair: -1}, len(raw)
}

// readBrace reads an SRT brace tag ({b}, {/i}) or override ({\an8}).
func readBrace(s string) (token, int) {
	end := strings.IndexAny(s, "}\n\r")
	if end < 0 || s[end] != '}' {
		return token{}, 0
	}
	raw := s[:end+1]
	if strings.HasPrefix(raw, `{\`) {
		return token{kind: tokStandalone, data: raw, typ: "code:markup", sub: "srt:override", pair: -1}, len(raw)
	}
	m := srtBraceRE.FindStringSubmatch(raw)
	if m == nil {
		return token{}, 0
	}
	kind := tokOpen
	if m[1] == "/" {
		kind = tokClose
	}
	return token{kind: kind, data: raw, name: strings.ToLower(m[2]), pair: -1}, len(raw)
}

// pairTokens pairs each end tag with the start tag it closes: the innermost
// open element, when its name matches. An end tag that closes another
// element, and a start tag nothing closes, stay placeholders. The two
// spellings of an SRT element ({b} and <b>) pair only with their own kind.
func pairTokens(toks []token) {
	var stack []int
	key := func(t token) string {
		if strings.HasPrefix(t.data, "{") {
			return "{" + t.name
		}
		return t.name
	}
	for i := range toks {
		switch toks[i].kind {
		case tokOpen:
			stack = append(stack, i)
		case tokClose:
			if n := len(stack); n > 0 && key(toks[stack[n-1]]) == key(toks[i]) {
				toks[stack[n-1]].pair, toks[i].pair = i, stack[n-1]
				stack = stack[:n-1]
			}
		}
	}
}

// Render writes runs as cue text, each inline code with the bytes of the
// code of the same kind and id in source, the runs the reader read
// (format.RenderWithSourceCodes). Text that renders as source was read is
// written as it was read. In WebVTT, any other text has '&', '<' and '>'
// escaped. SRT has no escape, so text that a reader would read as markup is
// an error, since it would come back as a code the source does not hold.
//
// asRead reports whether the rendering is the text as read, unescaped.
func Render(runs, source []model.Run, d Dialect) (text string, asRead bool, err error) {
	plain, err := format.RenderWithSourceCodes(runs, source, nil)
	if err != nil {
		return "", false, err
	}
	if plain == model.RenderRunsWithData(source) {
		return plain, true, nil
	}
	if d == SRT {
		if s, ok := markupInText(runs, d); ok {
			return "", false, &MarkupInTextError{Text: s}
		}
		return plain, false, nil
	}
	escaped, err := format.RenderWithSourceCodes(runs, source, func(b *strings.Builder, s string) {
		_, _ = vttEscaper.WriteString(b, s)
	})
	return escaped, false, err
}

// Unescaped renders runs as Render does, with text unescaped. A writer checks
// the cue's shape (blank lines, a timing line) on it.
func Unescaped(runs, source []model.Run) (string, error) {
	return format.RenderWithSourceCodes(runs, source, nil)
}

var vttEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// MarkupInTextError is text in an SRT cue that a reader would read as markup.
type MarkupInTextError struct{ Text string }

func (e *MarkupInTextError) Error() string {
	return "the text " + strconv.Quote(e.Text) + " would read back as subtitle markup"
}

// markupInText returns the first text run, in any branch, that holds markup.
func markupInText(runs []model.Run, d Dialect) (string, bool) {
	for _, r := range runs {
		switch r.Kind() {
		case model.RunKindText:
			if HasMarkup(r.Text.Text, d) {
				return r.Text.Text, true
			}
		case model.RunKindPlural:
			for _, form := range r.Plural.Forms {
				if s, ok := markupInText(form, d); ok {
					return s, true
				}
			}
		case model.RunKindSelect:
			for _, c := range r.Select.Cases {
				if s, ok := markupInText(c, d); ok {
					return s, true
				}
			}
		case model.RunKindPh, model.RunKindPcOpen, model.RunKindPcClose, model.RunKindSub:
			// A code is markup by design: its bytes are written as read.
		}
	}
	return "", false
}
