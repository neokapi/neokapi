package edit

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// words splits text into its comparable tokens: the words, NFC-normalised,
// case-folded, with intra-word hyphens and apostrophes removed, and the
// placeholders, each as itself.
func words(s string) []string {
	var out []string
	for _, t := range tokenize(s) {
		if t.word {
			out = append(out, t.key)
		}
	}
	return out
}

// token is one piece of a source: the text as written, and the form the
// comparison uses.
//
// Keeping both is what lets the verdict and the diff beside it come from one
// splitter. key is the comparable form: the normalised word, the placeholder,
// or sepKey for any run of separators. Punctuation then compares equal to
// punctuation, and a full stop that replaced a comma aligns instead of reading
// as a word going missing.
type token struct {
	raw  string
	key  string
	word bool // a word or a placeholder: compared, never folded into a separator
	// placeholder marks a variable written as text ({{name}}, %s, <b>). Its
	// key holds a character no word holds, so it never equals a word.
	placeholder bool
}

// sepKey is the key every separator run shares.
const sepKey = "\x00sep"

// piece kinds the scanner reports.
const (
	pieceWord = iota
	pieceIntra
	pieceSep
	piecePlaceholder
)

// scan walks the NFC form of s and reports each piece: a letter or digit, an
// intra-word rune, a separator rune, or a whole placeholder. tokenize and
// WordsKey both read it, so the two cannot disagree on where a word or a
// placeholder ends.
func scan(s string, emit func(kind int, raw, key string)) {
	s = norm.NFC.String(s)
	prev := rune(-1)
	for i := 0; i < len(s); {
		if n, key := placeholderAt(s, i, prev); n > 0 {
			emit(piecePlaceholder, s[i:i+n], key)
			prev, _ = utf8.DecodeLastRuneInString(s[i : i+n])
			i += n
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		raw := s[i : i+size]
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			emit(pieceWord, raw, string(unicode.ToLower(r)))
		case isIntraWord(r):
			emit(pieceIntra, raw, "")
		default:
			emit(pieceSep, raw, "")
		}
		prev = r
		i += size
	}
}

// tokenize splits text into word, placeholder and separator tokens.
//
// An intra-word rune continues whichever kind of token is open rather than
// switching: inside a word it joins ("set-up" is one word, keyed like "setup"),
// and outside one it is punctuation like any other. A placeholder is always a
// token of its own.
func tokenize(s string) []token {
	var out []token
	var raw, key strings.Builder
	inWord := false
	flush := func() {
		if raw.Len() == 0 {
			return
		}
		t := token{raw: raw.String(), word: inWord}
		if inWord {
			t.key = key.String()
		} else {
			t.key = sepKey
		}
		out = append(out, t)
		raw.Reset()
		key.Reset()
	}
	scan(s, func(kind int, r, k string) {
		switch kind {
		case piecePlaceholder:
			flush()
			inWord = false
			out = append(out, token{raw: r, key: k, word: true, placeholder: true})
		case pieceWord:
			if !inWord {
				flush()
				inWord = true
			}
			raw.WriteString(r)
			key.WriteString(k)
		case pieceIntra:
			// Written down, never compared: a hyphen appearing or disappearing
			// inside a word is a house-style change, not a different word.
			raw.WriteString(r)
		default:
			if inWord {
				flush()
				inWord = false
			}
			raw.WriteString(r)
		}
	})
	flush()
	return out
}

// WordsKey returns the comparable tokens of a text (its words and
// placeholders) joined by single spaces. Two texts have the same key exactly
// when Classify calls the change between them cosmetic or none, so a store can
// index the key and find every answer a cosmetic edit could reuse with one
// equality lookup. A text with no words and no placeholders has an empty key.
//
// It builds only the key, so it costs a fraction of collecting the tokens.
func WordsKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inWord := false
	scan(s, func(kind int, _, k string) {
		switch kind {
		case piecePlaceholder:
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(k)
			inWord = false
		case pieceWord:
			if !inWord && b.Len() > 0 {
				b.WriteByte(' ')
			}
			inWord = true
			b.WriteString(k)
		case pieceIntra:
			// Inside a word it joins; outside one it is a separator. Either
			// way it adds nothing to the key.
		default:
			inWord = false
		}
	})
	return b.String()
}

// Placeholders returns the placeholders written as text in s, in order, each
// in its comparable form: {{name}}, {0}, ${x}, $x, %s, %1$s, /:id and HTML
// tags. Spacing inside braces is not compared.
func Placeholders(s string) []string {
	var out []string
	scan(s, func(kind int, _, k string) {
		if kind == piecePlaceholder {
			out = append(out, k)
		}
	})
	return out
}

// isIntraWord reports whether a rune joins rather than separates: hyphens of
// every width, and apostrophes of either shape.
func isIntraWord(r rune) bool {
	switch r {
	case '-', '‐', '‑', '‒', '–', '—', '−',
		'\'', '’', 'ʼ':
		return true
	}
	return false
}

// maxPlaceholder bounds how far a placeholder may run, so a stray brace in
// prose does not swallow the sentence after it.
const maxPlaceholder = 80

// placeholderAt reports the length in bytes of the placeholder starting at
// s[i], and its comparable form, or 0 when none starts there. prev is the rune
// before s[i], or -1 at the start.
func placeholderAt(s string, i int, prev rune) (int, string) {
	rest := s[i:]
	switch rest[0] {
	case '{':
		if strings.HasPrefix(rest, "{{") {
			if n := closeAt(rest, 2, "}}"); n > 0 {
				return n, squeeze(rest[:n])
			}
		}
		if n := closeAt(rest, 1, "}"); n > 0 {
			return n, squeeze(rest[:n])
		}
	case '$':
		if strings.HasPrefix(rest, "${") {
			if n := closeAt(rest, 2, "}"); n > 0 {
				return n, squeeze(rest[:n])
			}
		}
		if n := identAt(rest, 1); n > 1 {
			return n, rest[:n]
		}
	case '%':
		if n := printfAt(rest); n > 0 {
			return n, rest[:n]
		}
	case ':':
		if prev == '/' {
			if n := identAt(rest, 1); n > 1 {
				return n, rest[:n]
			}
		}
	case '<':
		return tagAt(rest)
	}
	return 0, ""
}

// closeAt returns the length of rest up to and including the first closer
// after from, when what lies between is a variable name: an identifier, an
// index or a dotted path, with spacing only around it. Braces around words,
// such as an ICU plural branch ("{# berths}"), hold text to translate and are
// not a placeholder.
func closeAt(rest string, from int, closer string) int {
	for j := from; j < len(rest) && j < maxPlaceholder; j++ {
		if strings.HasPrefix(rest[j:], closer) {
			if !isVariableName(strings.TrimSpace(rest[from:j])) {
				return 0
			}
			return j + len(closer)
		}
		if rest[j] == '{' || rest[j] == '}' {
			return 0
		}
	}
	return 0
}

// isVariableName reports whether s is empty ("{}") or made of letters,
// digits, '_', '.' and '-' only.
func isVariableName(s string) bool {
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.' && r != '-' {
			return false
		}
	}
	return true
}

// identAt returns the end of an identifier ([A-Za-z_][A-Za-z0-9_]*) starting
// at from, or from when none starts there.
func identAt(rest string, from int) int {
	j := from
	for j < len(rest) {
		c := rest[j]
		letter := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !letter && (j == from || c < '0' || c > '9') {
			break
		}
		j++
	}
	return j
}

// printfAt matches a printf verb: %[n$][flags][width][.precision]verb, where
// the verb is followed by neither a letter nor a digit (so "20%off" is not
// "%o"). The space flag is not accepted, so "100% done" is not "% d".
func printfAt(rest string) int {
	j := 1
	digits := func() {
		for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
			j++
		}
	}
	start := j
	digits()
	if j > start && j < len(rest) && rest[j] == '$' {
		j++
	} else {
		j = start
	}
	for j < len(rest) && strings.IndexByte("-+#0", rest[j]) >= 0 {
		j++
	}
	digits()
	if j < len(rest) && rest[j] == '.' {
		j++
		digits()
	}
	if j >= len(rest) || strings.IndexByte("sdifuxXoeEgGc@", rest[j]) < 0 {
		return 0
	}
	j++
	if j < len(rest) {
		if r, _ := utf8.DecodeRuneInString(rest[j:]); unicode.IsLetter(r) || unicode.IsDigit(r) {
			return 0
		}
	}
	return j
}

// tagAt matches an HTML or XML tag (<b>, </b>, <br/>, <a href="…">) and keys
// it by its name, so attributes are not compared.
func tagAt(rest string) (int, string) {
	j := 1
	closing := j < len(rest) && rest[j] == '/'
	if closing {
		j++
	}
	nameStart := j
	for j < len(rest) {
		c := rest[j]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (j > nameStart && (c == '-' || (c >= '0' && c <= '9'))) {
			j++
			continue
		}
		break
	}
	if j == nameStart {
		return 0, ""
	}
	name := strings.ToLower(rest[nameStart:j])
	for k := j; k < len(rest) && k < maxPlaceholder; k++ {
		switch rest[k] {
		case '<':
			return 0, ""
		case '>':
			if k > j && rest[j] != ' ' && rest[j] != '/' && rest[j] != '\t' && rest[j] != '\n' {
				return 0, ""
			}
			key := "<" + name + ">"
			switch {
			case closing:
				key = "</" + name + ">"
			case rest[k-1] == '/':
				key = "<" + name + "/>"
			}
			return k + 1, key
		}
	}
	return 0, ""
}

// squeeze drops the spacing inside a placeholder: "{{ name }}" is "{{name}}".
func squeeze(s string) string {
	if !strings.ContainsAny(s, " \t\n\r") {
		return s
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}
