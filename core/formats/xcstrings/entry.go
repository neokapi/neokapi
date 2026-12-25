package xcstrings

import (
	"errors"
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/core/internal/jsonscan"
	"github.com/neokapi/neokapi/core/model"
)

// A string catalog holds one entry for each string, under its key:
//
//	"<key>" : {
//	  "comment" : "developer note",
//	  "extractionState" : "manual",
//	  "shouldTranslate" : false,
//	  "localizations" : {
//	    "<language>" : { "stringUnit" : { "state" : "translated", "value" : "…" } }
//	  }
//	}
//
// A localization varies its string by plural category or by device with
// "variations" : { "plural" : { "<category>" : <localization> } }, and names the
// arguments that have variations of their own in "substitutions", beside its
// stringUnit. Every key but the language and the variation is optional, and a
// string whose key is its source text has no localization in that language.
// Xcode writes a string nobody has translated as an empty object.

// entry is one string of the catalog.
type entry struct {
	key    string
	node   *node
	layout layout // the document's
	repeat string // propRepeat
	// added are the localizations a write gave the entry.
	added []*node
}

func (e *entry) comment() string { s, _ := e.node.str("comment"); return s }

func (e *entry) extractionState() string { s, _ := e.node.str("extractionState"); return s }

// translatable reports whether the string is one to translate: Xcode marks one
// that is not with "shouldTranslate" : false.
func (e *entry) translatable() bool {
	v := e.node.get("shouldTranslate")
	return v == nil || v.typ != jsonscan.False
}

// check refuses an entry that holds something else where an object or a value
// belongs. Xcode does not open such a catalog.
func (e *entry) check() error {
	err := e.node.isObject("its entry")
	all := e.node.get("localizations")
	if err == nil && all != nil {
		err = all.isObject("localizations")
	}
	if all != nil {
		for _, m := range all.members {
			// Xcode reads null as a language the string does not have.
			if err == nil && m.value.typ != jsonscan.Null {
				err = checkLocalization(m.key, m.value)
			}
		}
	}
	if err != nil {
		return fmt.Errorf("xcstrings: the string %q: %w", e.key, err)
	}
	return nil
}

// checkLocalization checks a localization, or what a form of it holds.
func checkLocalization(name string, n *node) error {
	if err := n.isObject(name); err != nil {
		return err
	}
	for _, m := range n.members {
		var inside []*member // the objects that hold the forms
		switch m.key {
		case "stringUnit":
			if _, ok := m.value.str("value"); !ok {
				return fmt.Errorf("the stringUnit of %s has no value", name)
			}
		case "variations":
			if err := m.value.isObject(m.key); err != nil {
				return err
			}
			inside = m.value.members
		case bySubstitution:
			inside = []*member{m}
		}
		for _, by := range inside {
			if err := by.value.isObject(by.key); err != nil {
				return err
			}
			for _, f := range by.value.members {
				if err := checkLocalization(name+"/"+f.key, f.value); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// form is one step from a localization to a value inside it: a plural category,
// a device or a named argument.
type form struct{ by, name string }

const (
	byPlural       = "plural"
	byDevice       = "device"
	bySubstitution = "substitutions"
	general        = "other" // the plural category or device that stands for the rest
)

// place is where a value sits in a localization: nowhere deeper for the value
// of the string itself, else the forms that lead to it.
type place []form

// nested reports whether the place is a variation inside a variation, such as
// the plural of one device.
func (p place) nested() bool {
	return len(p) > 2 || len(p) == 2 && p[0].by != bySubstitution
}

// leaf is one value of the file.
type leaf struct {
	lang string
	at   place
	unit *node // the stringUnit
}

func (l *leaf) text() string { s, _ := l.unit.str("value"); return s }

func (l *leaf) state() string { s, _ := l.unit.str("state"); return s }

// leaves lists the values of a localization, or of what a form of it holds.
func leaves(lang string, n *node, at place) []*leaf {
	var out []*leaf
	inside := func(f form, n *node) {
		out = append(out, leaves(lang, n, append(slices.Clone(at), f))...)
	}
	if n == nil {
		return nil
	}
	for _, m := range n.members {
		switch m.key {
		case "stringUnit":
			if _, ok := m.value.str("value"); ok {
				out = append(out, &leaf{lang: lang, at: at, unit: m.value})
			}
		case "variations":
			for _, by := range m.value.members {
				if by.key != byPlural && by.key != byDevice {
					continue
				}
				for _, f := range by.value.members {
					inside(form{by.key, f.key}, f.value)
				}
			}
		case bySubstitution:
			for _, f := range m.value.members {
				inside(form{bySubstitution, f.key}, f.value)
			}
		}
	}
	return out
}

// text is one text to translate: the string of an entry, or one form of it,
// with the value each language has there.
type text struct {
	at     place
	source string
	leaf   *leaf // the source language's, nil where the file has none
	langs  []*leaf
}

// in is the value the text has in a language, nil where the file has none.
func (t *text) in(lang model.LocaleID) *leaf {
	for _, l := range t.langs {
		if sameLanguage(l.lang, lang) {
			return l
		}
	}
	return nil
}

func sameLanguage[A, B ~string](a A, b B) bool {
	return model.NormalizeLocale(model.LocaleID(a)) == model.NormalizeLocale(model.LocaleID(b))
}

// texts lists the texts of an entry: a text for each value of the source
// language, then one for each form only another language has. A string without a
// value in any language is one text, its key.
//
// Languages vary a string independently: English may have two plural forms
// where Japanese has one string. The string of such a language, or its form for
// the rest, is its translation of the source's string, or of the source's form
// for the rest.
func (e *entry) texts(srcLang string) []*text {
	var source []*leaf
	var others [][]*leaf
	if n := e.node.get("localizations"); n != nil {
		for _, m := range n.members {
			switch found := leaves(m.key, m.value, nil); {
			case len(found) == 0:
			case sameLanguage(m.key, srcLang):
				source = append(source, found...)
			default:
				others = append(others, found)
			}
		}
	}

	var out []*text
	at := func(p place) *text {
		i := slices.IndexFunc(out, func(t *text) bool { return slices.Equal(t.at, p) })
		if i < 0 {
			return nil
		}
		return out[i]
	}
	for _, l := range source {
		if at(l.at) == nil {
			out = append(out, &text{at: l.at, source: l.text(), leaf: l})
		}
	}
	var whole place // where the source has its string for every case, or for the rest
	if l := generalOf(source); l != nil {
		whole = l.at
	}
	for _, found := range others {
		own := generalOf(found)
		if slices.ContainsFunc(found, func(l *leaf) bool { return slices.Equal(l.at, whole) }) {
			own = nil
		}
		for _, l := range found {
			p := l.at
			if l == own {
				p = whole
			}
			t := at(p)
			if t == nil {
				// A variation inside a variation that the source does not have
				// stays as it is in the file.
				if p.nested() {
					continue
				}
				t = &text{at: p, source: e.sourceOf(p, source)}
				out = append(out, t)
			}
			if t.in(model.LocaleID(l.lang)) == nil {
				t.langs = append(t.langs, l)
			}
		}
	}
	if len(out) == 0 && e.key != "" {
		out = []*text{{source: e.key}}
	}
	return out
}

// generalOf is the value a localization has for every case it names no form
// for: its own string, else the plural or device form "other".
func generalOf(found []*leaf) *leaf {
	for _, p := range []place{nil, {{byPlural, general}}, {{byDevice, general}}} {
		if i := slices.IndexFunc(found, func(l *leaf) bool { return slices.Equal(l.at, p) }); i >= 0 {
			return found[i]
		}
	}
	return nil
}

// sourceOf is the source text of a form the source language does not have: its
// form "other" in the same place, else its string for the rest, else the key.
func (e *entry) sourceOf(p place, source []*leaf) string {
	if len(p) > 0 {
		rest := slices.Clone(p)
		rest[len(rest)-1].name = general
		if i := slices.IndexFunc(source, func(l *leaf) bool { return slices.Equal(l.at, rest) }); i >= 0 {
			return source[i].text()
		}
	}
	if l := generalOf(source); l != nil {
		return l.text()
	}
	return e.key
}

// A string varies by plural or by device, and Xcode builds one of the two. A
// string that varies cannot refer to arguments with forms of their own.
var (
	errDevices   = errors.New("the string varies by device in this language, so it cannot vary by plural too; vary it by plural in Xcode first")
	errPlurals   = errors.New("the string varies by plural in this language, so it cannot vary by device too; vary it by device in Xcode first")
	errArguments = errors.New("the string has arguments with forms of their own in this language, so it cannot vary itself; take the arguments out in Xcode first")
)

// add writes a text into a language that has no value for it yet. A language
// the entry lacks gets a localization laid out like the source language's.
func (e *entry) add(srcLang, lang string, at place, value, state string) error {
	l := e.layout.of(e.node)
	all := e.node.get("localizations")
	if all == nil {
		all = e.node.put(l, "localizations", object())
	}
	l = l.of(all)
	all.members = slices.DeleteFunc(all.members, func(m *member) bool { return sameLanguage(m.key, lang) && m.value.typ == jsonscan.Null })
	i := slices.IndexFunc(all.members, func(m *member) bool { return sameLanguage(m.key, lang) })
	if i < 0 || len(all.members[i].value.members) == 0 {
		var pattern *node
		if !sameLanguage(lang, srcLang) {
			pattern = e.pattern(all, srcLang)
		}
		if i < 0 {
			all.put(l, lang, object())
			i = all.find(lang)
		}
		if pattern != nil {
			all.members[i].value = pattern
			e.added = append(e.added, pattern)
		}
	}
	for _, t := range e.texts(srcLang) {
		if have := t.in(model.LocaleID(lang)); have != nil && slices.Equal(t.at, at) {
			have.set(value, state)
			return nil
		}
	}
	return e.insert(l, all.members[i].value, at, value, state)
}

// finish takes out of each added localization the forms that got no text.
func (e *entry) finish() {
	for _, n := range e.added {
		prune(n, false)
	}
	e.added = nil
}

// remove takes the translation at l out of its localization, and out of the
// file with the last one. The app then shows the form for the rest, or the
// source. The form for the rest stays, empty and in state "new", while the
// language has a text in another place.
func (e *entry) remove(l *leaf) {
	all := e.node.get("localizations")
	of := all.get(l.lang)
	if !slices.ContainsFunc(leaves(l.lang, of, nil), func(o *leaf) bool { return o.unit != l.unit && o.text() != "" }) {
		all.members = slices.DeleteFunc(all.members, func(m *member) bool { return m.key == l.lang })
		return
	}
	if len(l.at) == 0 || l.at[len(l.at)-1].name == general {
		l.unit.get("value").setText("")
		l.setState("new")
		return
	}
	// The forms beside it, where each step but the last leads.
	for i, f := range l.at {
		if f.by != bySubstitution {
			of = of.get("variations")
		}
		of = of.get(f.by)
		if i == len(l.at)-1 {
			of.members = slices.DeleteFunc(of.members, func(m *member) bool { return m.key == f.name })
			return
		}
		of = of.get(f.name)
	}
}

// pattern is a localization without its texts: the source language's, else the
// first. Nil where the entry has none.
func (e *entry) pattern(all *node, srcLang string) *node {
	var from *node
	for _, m := range all.members {
		if len(leaves(m.key, m.value, nil)) == 0 {
			continue
		}
		if sameLanguage(m.key, srcLang) {
			from = m.value
			break
		}
		if from == nil {
			from = m.value
		}
	}
	if from == nil {
		return nil
	}
	return blank(from)
}

// blank is a localization with every value the way Xcode writes one nobody has
// translated: empty, in state "new".
func blank(n *node) *node {
	n = n.clone()
	for _, l := range leaves("", n, nil) {
		l.unit.get("value").setText("")
		if s := l.unit.get("state"); s != nil {
			s.setText("new")
		}
	}
	return n
}

// prune takes out of a localization the forms that got no text, and reports
// whether any did. The app shows the form "other" for a missing one, and an
// empty string for an empty one. So "other" stays, empty and in state "new",
// while another plural form has a text, and in an argument, which needs it.
func prune(n *node, argument bool) (has bool) {
	s, _ := n.get("stringUnit").str("value")
	has = s != ""
	if args := n.get(bySubstitution); args != nil {
		for _, m := range args.members {
			prune(m.value, true)
		}
	}
	vars := n.get("variations")
	if vars == nil {
		return has
	}
	vars.members = slices.DeleteFunc(vars.members, func(by *member) bool {
		texts := map[string]bool{}
		for _, f := range by.value.members {
			if prune(f.value, false) {
				texts[f.key], has = true, true
			}
		}
		rest := by.key == byPlural && (argument || len(texts) > 0)
		by.value.members = slices.DeleteFunc(by.value.members, func(f *member) bool {
			return !texts[f.key] && (f.key != general || !rest)
		})
		return len(by.value.members) == 0
	})
	if len(vars.members) == 0 {
		n.members = slices.DeleteFunc(n.members, func(m *member) bool { return m.key == "variations" })
	}
	return has
}

// insert puts a value at a place of a localization that has none there.
func (e *entry) insert(l layout, n *node, at place, value, state string) error {
	if len(at) == 0 {
		vars := n.get("variations")
		for _, by := range []string{byPlural, byDevice} {
			if vars.get(by) != nil {
				return e.insert(l, n, place{{by, general}}, value, state)
			}
		}
		if unit := n.get("stringUnit"); unit != nil {
			(&leaf{unit: unit}).set(value, state)
			return nil
		}
		unit := n.put(l, "stringUnit", object())
		unit.put(l, "state", stringNode(state))
		unit.put(l, "value", stringNode(value))
		return nil
	}

	f := at[0]
	if f.by == bySubstitution {
		return e.insert(l, e.argument(l, n, f.name), at[1:], value, state)
	}
	vars := n.get("variations")
	if vars == nil {
		vars = object()
		i := n.find("stringUnit")
		if i >= 0 && n.get(bySubstitution) != nil {
			return errArguments
		}
		if i >= 0 {
			// The string the language had for every case is the one for the rest.
			rest := object(&member{raw: `"stringUnit"`, key: "stringUnit", value: n.members[i].value})
			forms := object(&member{raw: `"` + general + `"`, key: general, value: rest})
			vars.members = []*member{{raw: `"` + f.by + `"`, key: f.by, value: forms}}
			n.members = slices.Delete(n.members, i, i+1)
		}
		n.put(l, "variations", vars)
	}
	forms := vars.get(f.by)
	switch {
	case forms != nil:
	case vars.get(byDevice) != nil:
		return errDevices
	case vars.get(byPlural) != nil:
		return errPlurals
	default:
		forms = vars.put(l, f.by, object())
	}
	in := forms.get(f.name)
	if in == nil {
		in = forms.put(l, f.name, object())
	}
	return e.insert(l, in, at[1:], value, state)
}

// argument is a localization's definition of a named argument. One it lacks is
// that of another language, which says what the argument is, without its texts.
func (e *entry) argument(l layout, n *node, name string) *node {
	args := n.get(bySubstitution)
	if args == nil {
		args = n.put(l, bySubstitution, object())
	}
	if arg := args.get(name); arg != nil {
		return arg
	}
	arg := object()
	for _, m := range e.node.get("localizations").members {
		if of := m.value.get(bySubstitution).get(name); of != nil {
			arg = blank(of)
			break
		}
	}
	return args.put(l, name, arg)
}

// set makes the leaf's value another one. state is the state it gets where a
// value nobody had translated gets its first text.
func (l *leaf) set(value, state string) {
	first := l.text() == "" && value != ""
	l.unit.get("value").setText(value)
	if first {
		l.setState(state)
	}
}

func (l *leaf) setState(state string) {
	if s := l.unit.get("state"); s != nil {
		s.setText(state)
	}
}
