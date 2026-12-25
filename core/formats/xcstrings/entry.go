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

	// whole is where the source language has its string for every case, or for
	// the rest (texts).
	whole place
	// What a write that adds texts looks up (language).
	languages map[model.LocaleID]*member
	pattern   *node
	arguments map[string]*node
}

// An entry holds no more than this. Every text of an entry is a block with its
// value in every language, and a real one has far fewer: Apple has six plural
// categories, about ten devices and a few hundred languages.
//
// A form the source language does not have is a block with the source's string.
// A long string is repeated for a few of them only.
const (
	maxLanguages = 1000
	maxForms     = 250

	maxRepeats     = 8
	maxRepeatBytes = 64 << 10
)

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
	if err == nil && all != nil && len(all.members) > maxLanguages {
		err = fmt.Errorf("it has %d languages, and kapi reads no more than %d in one string", len(all.members), maxLanguages)
	}
	if all != nil {
		for _, m := range all.members {
			// Xcode reads null as a language the string does not have.
			if err == nil && m.value.typ != jsonscan.Null {
				forms := 0
				err = checkLocalization(m.key, m.value, &forms)
			}
		}
	}
	if err != nil {
		return fmt.Errorf("xcstrings: the string %q: %w", e.key, err)
	}
	return nil
}

// checkTexts refuses more texts than an entry holds.
func (e *entry) checkTexts(texts []*text) error {
	repeats, size := 0, 0
	for _, t := range texts {
		if t.leaf == nil {
			repeats, size = repeats+1, size+len(t.source)
		}
	}
	switch {
	case len(texts) > maxForms:
		return fmt.Errorf("xcstrings: the string %q: %w", e.key, errForms)
	case repeats > maxRepeats && size > maxRepeatBytes:
		return fmt.Errorf("xcstrings: the string %q: it has %d forms that the source language does not have, too many for a text of this length", e.key, repeats)
	}
	return nil
}

var errForms = fmt.Errorf("it has more forms than the %d kapi reads in one string", maxForms)

// checkLocalization checks a localization, or what a form of it holds, and
// counts the forms.
func checkLocalization(name string, n *node, forms *int) error {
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
				if *forms++; *forms > maxForms {
					return errForms
				}
				if err := checkLocalization(name+"/"+f.key, f.value, forms); err != nil {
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
	in   *node // the localization
	at   place
	unit *node // the stringUnit
}

func (l *leaf) text() string { s, _ := l.unit.str("value"); return s }

func (l *leaf) state() string { s, _ := l.unit.str("state"); return s }

// leaves lists the values of n, which stands at a place of the localization in.
func leaves(in, n *node, at place) []*leaf {
	var out []*leaf
	inside := func(f form, n *node) {
		out = append(out, leaves(in, n, at.step(f))...)
	}
	if n == nil {
		return nil
	}
	for _, m := range n.members {
		switch m.key {
		case "stringUnit":
			if _, ok := m.value.str("value"); ok {
				out = append(out, &leaf{in: in, at: at, unit: m.value})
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
	langs  []translation
}

type translation struct {
	lang model.LocaleID
	*leaf
}

// texts lists the texts of an entry: a text for each value of the source
// language, then one for each form only another language has. A string without a
// value in any language is one text, its key.
//
// Languages vary a string independently: English may have two plural forms
// where Japanese has one string. The string of such a language, or its form for
// the rest, is its translation of the source's string, or of the source's form
// for the rest.
func (e *entry) texts(srcLang model.LocaleID) []*text {
	srcLang = model.NormalizeLocale(srcLang)
	type localization struct {
		lang   model.LocaleID
		values []*leaf
	}
	var source []*leaf
	var others []localization
	if n := e.node.get("localizations"); n != nil {
		for _, m := range n.members {
			found := leaves(m.value, m.value, nil)
			if len(found) == 0 {
				continue
			}
			if lang := model.NormalizeLocale(model.LocaleID(m.key)); lang == srcLang {
				source = append(source, found...)
			} else {
				others = append(others, localization{lang, found})
			}
		}
	}

	var out []*text
	at := map[address]*text{}
	type value struct {
		of   *text
		lang model.LocaleID
	}
	has := map[value]bool{}
	add := func(t *text) *text {
		out, at[t.at.address()] = append(out, t), t
		return t
	}
	for _, l := range source {
		if at[l.at.address()] == nil {
			add(&text{at: l.at, source: l.text(), leaf: l})
		}
	}
	rest := e.key // the source text for every case, or for the rest
	e.whole = nil
	if l := generalOf(source); l != nil {
		e.whole, rest = l.at, l.text()
	}
	for _, o := range others {
		own := generalOf(o.values)
		if slices.ContainsFunc(o.values, func(l *leaf) bool { return slices.Equal(l.at, e.whole) }) {
			own = nil
		}
		for _, l := range o.values {
			p := l.at
			if l == own {
				p = e.whole
			}
			t := at[p.address()]
			if t == nil {
				// A variation inside a variation that the source does not have
				// stays as it is in the file.
				if p.nested() {
					continue
				}
				t = add(&text{at: p, source: rest})
				// The source's form for the rest in the same place comes first.
				if g := at[p.general().address()]; len(p) > 0 && g != nil && g.leaf != nil {
					t.source = g.source
				}
			}
			if v := (value{t, o.lang}); !has[v] {
				has[v] = true
				t.langs = append(t.langs, translation{o.lang, l})
			}
		}
	}
	if len(out) == 0 && e.key != "" {
		out = []*text{{source: e.key}}
	}
	return out
}

// general is the place of the form for the rest beside the one at p.
func (p place) general() place {
	if len(p) == 0 {
		return nil
	}
	p = slices.Clone(p)
	p[len(p)-1].name = general
	return p
}

// generalOf is the value a localization has for every case it names no form
// for: its own string, else the plural or device form "other".
func generalOf(found []*leaf) *leaf {
	for _, p := range generalPlaces {
		if i := slices.IndexFunc(found, func(l *leaf) bool { return slices.Equal(l.at, p) }); i >= 0 {
			return found[i]
		}
	}
	return nil
}

var generalPlaces = []place{nil, {{byPlural, general}}, {{byDevice, general}}}

// A string varies by plural or by device, and Xcode builds one of the two. A
// string that varies cannot refer to arguments with forms of their own.
var (
	errDevices   = errors.New("the string varies by device in this language, so it cannot vary by plural too; vary it by plural in Xcode first")
	errPlurals   = errors.New("the string varies by plural in this language, so it cannot vary by device too; vary it by device in Xcode first")
	errArguments = errors.New("the string has arguments with forms of their own in this language, so it cannot vary itself; take the arguments out in Xcode first")
)

// language is a language of an entry that a write adds texts to.
type language struct {
	*entry
	layout layout
	node   *node
	added  bool
	values map[address]*leaf // the values it has, by their place
}

// open is the language lang of the entry. One the entry lacks gets a
// localization laid out like the source language's.
func (e *entry) open(srcLang, lang model.LocaleID) (*language, error) {
	l := e.layout.of(e.node)
	all := e.node.get("localizations")
	if all == nil {
		all = e.node.put(l, "localizations", object())
	}
	l = l.of(all)
	if e.languages == nil {
		e.index(all, model.NormalizeLocale(srcLang))
	}
	key := model.NormalizeLocale(lang)
	m := e.languages[key]
	if m == nil {
		if len(all.members) >= maxLanguages {
			return nil, fmt.Errorf("the string has %d languages already", len(all.members))
		}
		all.put(l, string(lang), object())
		m = all.members[all.find(string(lang))]
		e.languages[key] = m
	}
	in := &language{entry: e, layout: l, values: map[address]*leaf{}}
	if len(m.value.members) == 0 {
		// Xcode reads null as a language the string does not have.
		if m.value.typ == jsonscan.Null {
			m.value = object()
			l.apply(m.value, m.prefix)
		}
		if e.pattern != nil && key != model.NormalizeLocale(srcLang) {
			m.value, in.added = blank(e.pattern), true
		}
	}
	in.node = m.value
	in.keep(nil, in.node)
	return in, nil
}

// index lists the languages of the entry, the first of each, and finds what a
// localization added to it is made of: the pattern of the source language, else
// of the first that has a text, and the definition of each argument.
func (e *entry) index(all *node, srcLang model.LocaleID) {
	e.languages, e.arguments = map[model.LocaleID]*member{}, map[string]*node{}
	fromSource := false
	for _, m := range all.members {
		lang := model.NormalizeLocale(model.LocaleID(m.key))
		if was := e.languages[lang]; was == nil || was.value.typ == jsonscan.Null {
			e.languages[lang] = m
		}
		if !fromSource && (e.pattern == nil || lang == srcLang) && len(leaves(m.value, m.value, nil)) > 0 {
			e.pattern, fromSource = m.value, lang == srcLang
		}
		if args := m.value.get(bySubstitution); args != nil {
			for _, a := range args.members {
				if e.arguments[a.key] == nil {
					e.arguments[a.key] = a.value
				}
			}
		}
	}
}

// keep lists the values of n, which stands at a place of the language.
func (in *language) keep(at place, n *node) {
	for _, l := range leaves(in.node, n, at) {
		if a := l.at.address(); in.values[a] == nil {
			in.values[a] = l
		}
	}
}

// value is what the language has for the text at a place. Its string, or its
// form for the rest, stands for the source's.
func (in *language) value(at place) *leaf {
	if l := in.values[at.address()]; l != nil || !slices.Equal(at, in.whole) {
		return l
	}
	for _, p := range generalPlaces {
		if l := in.values[p.address()]; l != nil {
			return l
		}
	}
	return nil
}

// add writes a text the language has no value for yet.
func (in *language) add(at place, value, state string) error {
	if have := in.value(at); have != nil {
		have.set(value, state)
		return nil
	}
	return in.insert(in.node, nil, at, value, state)
}

// finish takes the forms that got no text out of a localization a write added.
func (in *language) finish() {
	if in.added {
		prune(in.node, false)
	}
}

// remove takes translations into a language out of its localization, and the
// localization out of the file with the last one. The app then shows the form
// for the rest, or the source. The form for the rest stays, empty and in state
// "new", while the language has a text in another place.
func (e *entry) remove(lang model.LocaleID, gone []*leaf) {
	units := map[*node]bool{}
	for _, l := range gone {
		units[l.unit] = true
	}
	all := e.node.get("localizations")
	in := func(m *member) bool { return model.NormalizeLocale(model.LocaleID(m.key)) == lang }
	if !slices.ContainsFunc(all.members, func(m *member) bool {
		return in(m) && slices.ContainsFunc(leaves(m.value, m.value, nil), func(o *leaf) bool { return !units[o.unit] && o.text() != "" })
	}) {
		all.members = slices.DeleteFunc(all.members, in)
		return
	}
	for _, l := range gone {
		if len(l.at) == 0 || l.at[len(l.at)-1].name == general {
			l.unit.get("value").setText("")
			l.setState("new")
			continue
		}
		// The forms beside it, where each step but the last leads.
		n := l.in
		for i, f := range l.at {
			if f.by != bySubstitution {
				n = n.get("variations")
			}
			n = n.get(f.by)
			if i < len(l.at)-1 {
				n = n.get(f.name)
			}
		}
		n.members = slices.DeleteFunc(n.members, func(m *member) bool { return m.key == l.at[len(l.at)-1].name })
	}
}

// blank is a localization with every value the way Xcode writes one nobody has
// translated: empty, in state "new".
func blank(n *node) *node {
	n = n.clone()
	for _, l := range leaves(n, n, nil) {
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

// insert puts a value at a place of n that has none there. n stands at base.
func (in *language) insert(n *node, base, at place, value, state string) error {
	l := in.layout
	if len(at) == 0 {
		vars := n.get("variations")
		for _, by := range []string{byPlural, byDevice} {
			if vars.get(by) != nil {
				return in.insert(n, base, place{{by, general}}, value, state)
			}
		}
		if unit := n.get("stringUnit"); unit != nil {
			(&leaf{unit: unit}).set(value, state)
			return nil
		}
		unit := n.put(l, "stringUnit", object())
		unit.put(l, "state", stringNode(state))
		unit.put(l, "value", stringNode(value))
		in.values[base.address()] = &leaf{in: in.node, at: base, unit: unit}
		return nil
	}

	f := at[0]
	if f.by == bySubstitution {
		return in.insert(in.argument(n, f.name), base.step(f), at[1:], value, state)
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
			unit, to := n.members[i].value, base.step(form{f.by, general})
			rest := object(&member{raw: `"stringUnit"`, key: "stringUnit", value: unit})
			forms := object(&member{raw: `"` + general + `"`, key: general, value: rest})
			vars.members = []*member{{raw: `"` + f.by + `"`, key: f.by, value: forms}}
			n.members = slices.Delete(n.members, i, i+1)
			delete(in.values, base.address())
			in.values[to.address()] = &leaf{in: in.node, at: to, unit: unit}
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
	next := forms.get(f.name)
	if next == nil {
		next = forms.put(l, f.name, object())
	}
	return in.insert(next, base.step(f), at[1:], value, state)
}

// step is the place one form deeper.
func (p place) step(f form) place { return append(slices.Clone(p), f) }

// argument is a localization's definition of a named argument. One it lacks is
// that of another language, which says what the argument is, without its texts.
func (in *language) argument(n *node, name string) *node {
	l := in.layout
	args := n.get(bySubstitution)
	if args == nil {
		args = n.put(l, bySubstitution, object())
	}
	if arg := args.get(name); arg != nil {
		return arg
	}
	arg := object()
	if of := in.arguments[name]; of != nil {
		arg = blank(of)
	}
	args.put(l, name, arg)
	in.keep(place{{bySubstitution, name}}, arg)
	return arg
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
