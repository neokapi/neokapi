package xcstrings

import (
	"io"
	"strings"

	"github.com/neokapi/neokapi/core/internal/jsonscan"
	"github.com/neokapi/neokapi/core/model"
)

// languageAdder writes a catalog through to out, and gives each entry the
// localization it lacks for the language being written. An entry holds every
// language of its string, so a translation into a language the entry already
// has goes to that language's leaf, and any other needs a localization of its
// own.
//
// It sees the document as bytes and holds one entry at a time, so the paths
// that write from a skeleton stay bounded and share it with the one that writes
// from the original.
type languageAdder struct {
	out  io.Writer
	lang model.LocaleID
	// state is the state of a value the adder writes (mark_translated_state).
	state   string
	entries map[string]*addedEntry

	// Where the bytes written so far leave off. last is the latest string
	// outside an entry, which names the object that follows it.
	depth     int
	inString  bool
	escaped   bool
	inStrings bool // in the top-level "strings" object
	last      []byte
	entry     []byte // the entry being read, nil outside one
	key       string
}

// addedEntry is what the blocks of one entry hold in the language written.
type addedEntry struct {
	// from is the language whose leaves are the pattern of the new
	// localization: the source language where the entry has it.
	from   string
	values map[refKey]string
}

func newLanguageAdder(out io.Writer, lang model.LocaleID, state string) *languageAdder {
	return &languageAdder{out: out, lang: lang, state: state, entries: map[string]*addedEntry{}}
}

// writes reports whether lang names the language written, in any spelling.
func (a *languageAdder) writes(lang model.LocaleID) bool {
	return model.NormalizeLocale(lang) == model.NormalizeLocale(a.lang)
}

// collect notes the translation a block of another language's leaf carries.
// Where two leaves carry one for the same place, the source language's counts.
func (a *languageAdder) collect(b *model.Block) {
	vr, ok := valueRefFromBlock(b)
	if !ok || a.writes(model.LocaleID(vr.Lang)) || a.writes(b.SourceLocale) || !b.HasTarget(a.lang) {
		return
	}
	source := model.LocaleID(vr.Lang) == b.SourceLocale
	e := a.entries[vr.Key]
	if e == nil {
		e = &addedEntry{from: vr.Lang, values: map[refKey]string{}}
		a.entries[vr.Key] = e
	}
	if source {
		e.from = vr.Lang
	}
	vr.Lang = string(a.lang)
	if _, held := e.values[keyOf(vr)]; !held || source {
		e.values[keyOf(vr)] = model.RenderRunsWithData(b.TargetRuns(a.lang))
	}
}

// addTo gives repl the translations no leaf of their own language holds, for a
// catalog built without an original.
func (a *languageAdder) addTo(repl *replacements) {
	for _, e := range a.entries {
		for k, v := range e.values {
			if _, held := repl.values[k]; !held {
				repl.values[k] = replValue{value: v, state: a.state, set: true}
			}
		}
	}
}

// Write implements io.Writer.
func (a *languageAdder) Write(p []byte) (int, error) {
	from := 0 // the first byte of p neither written nor held
	for i, c := range p {
		if a.inString {
			if a.entry == nil {
				a.last = append(a.last, c)
			}
			switch {
			case a.escaped:
				a.escaped = false
			case c == '\\':
				a.escaped = true
			case c == '"':
				a.inString = false
			}
			continue
		}
		switch c {
		case '"':
			a.inString = true
			if a.entry == nil {
				a.last = append(a.last[:0], c)
			}
		case '{', '[':
			a.depth++
			switch {
			case a.depth == 2:
				a.inStrings = c == '{' && decodedString(a.last) == "strings"
			case a.depth == 3 && a.inStrings && c == '{':
				if _, err := a.out.Write(p[from:i]); err != nil {
					return from, err
				}
				from, a.key, a.entry = i, decodedString(a.last), []byte{}
			}
		case '}', ']':
			a.depth--
			if a.depth == 2 && a.entry != nil {
				a.entry = append(a.entry, p[from:i+1]...)
				from = i + 1
				if _, err := a.out.Write(a.withLanguage(a.entry)); err != nil {
					return i, err
				}
				a.entry = nil
			}
		}
	}
	if a.entry != nil {
		a.entry = append(a.entry, p[from:]...)
		return len(p), nil
	}
	if _, err := a.out.Write(p[from:]); err != nil {
		return from, err
	}
	return len(p), nil
}

// decodedString is the text of a JSON string as it stands in the file.
func decodedString(raw []byte) string {
	tokens, err := jsonscan.New(raw, scanPrefix).Scan()
	if err != nil || len(tokens) == 0 {
		return ""
	}
	return tokens[0].Value
}

// withLanguage returns the entry with a localization in the language written.
// It has the variations, the layout and the argument fields of the localization
// it was translated from, with each value replaced. A value nobody translated is
// written the way Xcode writes one, empty and in state "new". An entry that has
// the language, or that got no translation, stays as it is.
func (a *languageAdder) withLanguage(entry []byte) []byte {
	add := a.entries[a.key]
	if add == nil {
		return entry
	}
	delete(a.entries, a.key)
	tokens, err := jsonscan.New(entry, scanPrefix).Scan()
	if err != nil {
		return entry
	}
	var localizations []jsonMember
	for _, m := range jsonMembers(tokens, 0) {
		if tokens[m.key].Value == "localizations" {
			localizations = jsonMembers(tokens, m.value)
		}
	}
	var pattern *jsonMember
	before := -1 // the first language that sorts after the new one
	for i, m := range localizations {
		lang := tokens[m.key].Value
		switch {
		case a.writes(model.LocaleID(lang)):
			return entry
		case lang == add.from:
			pattern = &localizations[i]
		}
		if before < 0 && lang > string(a.lang) {
			before = i
		}
	}
	if pattern == nil {
		return entry
	}

	repl := newReplacements()
	repl.missing = &replValue{state: "new", set: true}
	for k, v := range add.values {
		repl.values[k] = replValue{value: v, state: a.state, set: true}
	}
	rw := &rewriter{tokens: tokens[pattern.key:pattern.end], repl: repl}
	rw.emitReplacedString(rw.cur(), string(a.lang))
	rw.pos++
	rw.emitColon()
	rw.walkLocalization(valueRef{Key: a.key, Lang: string(a.lang)})
	if rw.err != nil {
		return entry
	}

	at := localizations[len(localizations)-1].end
	added := "," + rw.out.String()
	if before >= 0 {
		at, added = localizations[before].key, rw.out.String()+","
	}
	var out strings.Builder
	for i, t := range tokens {
		if i == at {
			out.WriteString(added)
		}
		out.WriteString(t.Prefix)
		out.WriteString(t.Raw)
	}
	return []byte(out.String())
}

// jsonMember is one member of an object, as positions in its tokens: the key,
// the value's first token, and the token after the value.
type jsonMember struct{ key, value, end int }

// jsonMembers lists the members of the object that starts at tokens[at], and
// none where another value starts there.
func jsonMembers(tokens []jsonscan.Token, at int) []jsonMember {
	if at >= len(tokens) || tokens[at].Type != jsonscan.ObjectStart {
		return nil
	}
	var out []jsonMember
	for i := at + 1; i+2 < len(tokens) && tokens[i].Type != jsonscan.ObjectEnd; {
		if tokens[i].Type == jsonscan.Comma {
			i++
			continue
		}
		m := jsonMember{key: i, value: i + 2, end: i + 3}
		for depth := 0; m.end <= len(tokens); m.end++ {
			switch tokens[m.end-1].Type {
			case jsonscan.ObjectStart, jsonscan.ArrayStart:
				depth++
			case jsonscan.ObjectEnd, jsonscan.ArrayEnd:
				depth--
			}
			if depth == 0 {
				break
			}
		}
		if m.end > len(tokens) {
			return nil
		}
		out = append(out, m)
		i = m.end
	}
	return out
}
