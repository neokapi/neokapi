package edit

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
)

// WithCodesOf returns answer, the approved translation of original, with the
// inline codes of source, a text that has the same codes in number and type.
//
// The words of a translation can be used again. What its codes hold belongs to
// one text: the address of a link, an image, the number a Word file gives a
// footnote. So every code of the result is the code of source with the same id.
// One thing is taken from the translation: where source has the codes of
// original, an address the translation changed on purpose is kept, and so is a
// description it translated. The address is kept only if the code itself writes
// it, and only if every format writes it as it is (carried). A code
// that names something in its own file, as an Office link names its address by
// a number, is never carried to another.
//
// recoded reports that a code of source holds something else than in original,
// or that a changed address could not be kept.
//
// It returns false where the codes of source, original and answer do not pair
// up one to one with the same types, where a variable has another name, and
// where a description the translation changed would come back untranslated.
func WithCodesOf(source, original, answer []model.Run, target model.LocaleID) (runs []model.Run, recoded, ok bool) {
	own, okOwn := codesIn(source)
	was, okWas := codesIn(original)
	now, okNow := codesIn(answer)
	if !okOwn || !okWas || !okNow || !own.pairs(was) || !own.pairs(now) ||
		!model.DiffRunCodesIn(string(target), source, answer).Balanced() {
		return nil, false, false
	}
	if len(own.by) == 0 {
		return answer, false, true
	}
	differ := false
	for id, c := range own.by {
		differ = differ || !c.holdsSame(was.by[id])
	}
	recoded = differ
	write := make(map[string]inlineCode, len(own.by))
	for id, c := range own.by {
		code, kept, ok := c.translatedAs(was.by[id], now.by[id], differ)
		if !ok {
			return nil, false, false
		}
		write[id] = code
		recoded = recoded || !kept
	}
	return writeCodes(answer, write), recoded, true
}

// OwnCodes returns answer with the codes of source in place of its own, for a
// translation whose original is not known. It returns false unless both texts
// have the same codes and each holds the same in both: a link one address, an
// image one description. Only the way their files write them may differ, as
// two Word files number one link differently.
func OwnCodes(source, answer []model.Run) ([]model.Run, bool) {
	own, okOwn := codesIn(source)
	now, okNow := codesIn(answer)
	if !okOwn || !okNow || !own.pairs(now) {
		return nil, false
	}
	for id, c := range own.by {
		if !c.holdsSame(now.by[id]) {
			return nil, false
		}
	}
	return writeCodes(answer, own.by), true
}

// CodesOnly returns the codes of runs without its words, nil for a text that
// has none. A translation keeps the ones of its original this way, so that a
// later read of the original can be compared with them (WithCodesOf). An entity
// is a value and no code, and is left out.
func CodesOnly(runs []model.Run) []model.Run {
	var out []model.Run
	for _, r := range runs {
		if _, _, is := codeOf(r); is {
			out = append(out, model.CloneRuns([]model.Run{r})...)
			continue
		}
		switch {
		case r.Plural != nil:
			forms := make(map[model.PluralForm][]model.Run, len(r.Plural.Forms))
			for f, form := range r.Plural.Forms {
				forms[f] = CodesOnly(form)
			}
			out = append(out, model.Run{Plural: &model.PluralRun{Pivot: r.Plural.Pivot, Forms: forms}})
		case r.Select != nil:
			cases := make(map[string][]model.Run, len(r.Select.Cases))
			for c, form := range r.Select.Cases {
				cases[c] = CodesOnly(form)
			}
			out = append(out, model.Run{Select: &model.SelectRun{Pivot: r.Select.Pivot, Cases: cases}})
		}
	}
	return out
}

// CodesKey is what the codes of a text hold, as one value: where its links
// lead, its images with their descriptions, its variables. Two texts with the
// same words are one text where their keys agree, whatever bytes their own
// files write for a link. Formatting holds nothing. The key is empty for a
// text whose codes hold nothing, and for one without codes.
func CodesKey(runs []model.Run) string {
	codes, ok := codesIn(runs)
	if !ok {
		return string(model.CanonicalRunsJSON(CodesOnly(runs)))
	}
	var parts []string
	for _, id := range slices.Sorted(maps.Keys(codes.by)) {
		c := codes.by[id]
		_, held := c.address()
		if held == "" {
			if strings.HasPrefix(c.typ(), "fmt:") {
				continue
			}
			held = c.data()
		}
		words := c.words()
		parts = append(parts, id, held, words[0], words[1])
	}
	if len(parts) == 0 {
		return ""
	}
	return partjoin.NUL(parts...)
}

// inlineCodes are the codes of a text by kind and id, and the variables its
// plurals and selects turn on.
type inlineCodes struct {
	by     map[string]inlineCode
	pivots []string
}

// inlineCode is one code of a text: a placeholder, a pair or a reference to
// another block. close is empty for a pair that ends outside the text, and
// open for one that starts outside it.
type inlineCode struct {
	ph    *model.PlaceholderRun
	open  *model.PcOpenRun
	close *model.PcCloseRun
	sub   *model.SubRun
}

// codesIn collects the codes of runs, the ones inside plural and select forms
// included. An entity is a value and no code, and is left out.
// It returns false when one id stands for codes that differ.
func codesIn(runs []model.Run) (inlineCodes, bool) {
	c := inlineCodes{by: map[string]inlineCode{}}
	ok := c.collect(runs)
	slices.Sort(c.pivots)
	c.pivots = slices.Compact(c.pivots)
	return c, ok
}

func (c *inlineCodes) collect(runs []model.Run) bool {
	ok := true
	for _, r := range runs {
		if id, code, is := codeOf(r); is {
			ok = c.add(id, code) && ok
		}
		if r.Plural != nil {
			c.pivots = append(c.pivots, r.Plural.Pivot)
			for _, form := range r.Plural.Forms {
				ok = c.collect(form) && ok
			}
		}
		if r.Select != nil {
			c.pivots = append(c.pivots, r.Select.Pivot)
			for _, form := range r.Select.Cases {
				ok = c.collect(form) && ok
			}
		}
	}
	return ok
}

// add puts code under id, beside the other half of a pair, and reports false
// when id already stands for a code that differs.
func (c *inlineCodes) add(id string, code inlineCode) bool {
	have, held := c.by[id]
	if !held {
		c.by[id] = code
		return true
	}
	switch {
	case code.open != nil && have.open == nil:
		have.open = code.open
	case code.close != nil && have.close == nil:
		have.close = code.close
	case code.open != nil:
		return code.open.Data == have.open.Data && code.open.Type == have.open.Type && maps.Equal(code.open.Attrs, have.open.Attrs)
	case code.close != nil:
		return *code.close == *have.close
	case code.ph != nil:
		return code.ph.Data == have.ph.Data && code.ph.Equiv == have.ph.Equiv && maps.Equal(code.ph.Attrs, have.ph.Attrs)
	default:
		return *code.sub == *have.sub
	}
	c.by[id] = have
	return true
}

// codeOf is the code r is, and the key it is filed under. A pair files both
// halves under one key.
func codeOf(r model.Run) (string, inlineCode, bool) {
	switch {
	case r.Ph != nil && !strings.HasPrefix(r.Ph.Type, model.EntityPrefix):
		return "ph:" + r.Ph.ID, inlineCode{ph: r.Ph}, true
	case r.PcOpen != nil:
		return "pc:" + r.PcOpen.ID, inlineCode{open: r.PcOpen}, true
	case r.PcClose != nil:
		return "pc:" + r.PcClose.ID, inlineCode{close: r.PcClose}, true
	case r.Sub != nil:
		return "sub:" + r.Sub.ID, inlineCode{sub: r.Sub}, true
	}
	return "", inlineCode{}, false
}

// writeCodes is runs with each code replaced by the one filed under its key.
func writeCodes(runs []model.Run, write map[string]inlineCode) []model.Run {
	return model.MapRuns(runs, func(r model.Run) model.Run {
		id, _, is := codeOf(r)
		if !is {
			return r
		}
		code := write[id]
		switch {
		case r.Ph != nil:
			return model.CloneRuns([]model.Run{{Ph: code.ph}})[0]
		case r.PcOpen != nil:
			return model.CloneRuns([]model.Run{{PcOpen: code.open}})[0]
		case r.PcClose != nil:
			return model.CloneRuns([]model.Run{{PcClose: code.close}})[0]
		default:
			return model.CloneRuns([]model.Run{{Sub: code.sub}})[0]
		}
	})
}

// pairs reports whether two texts hold the same codes by id, kind and type,
// and the same variables.
func (c inlineCodes) pairs(o inlineCodes) bool {
	if len(c.by) != len(o.by) || !slices.Equal(c.pivots, o.pivots) {
		return false
	}
	for id, a := range c.by {
		b, ok := o.by[id]
		if !ok || a.typ() != b.typ() || (a.open == nil) != (b.open == nil) || (a.close == nil) != (b.close == nil) ||
			!slices.Equal(a.variables(), b.variables()) {
			return false
		}
	}
	return true
}

func (c inlineCode) typ() string {
	switch {
	case c.ph != nil:
		return c.ph.Type
	case c.open != nil:
		return c.open.Type
	case c.close != nil:
		return c.close.Type
	}
	return ""
}

// variables are the variables a placeholder stands for: {{name}}, %s. The words
// around one depend on what it stands for, so a translation is not carried from
// one to another.
func (c inlineCode) variables() []string {
	if c.ph == nil {
		return nil
	}
	if t := c.ph.Type; t == "code" || t == "code:variable" || t == "code:placeholder" {
		return []string{c.ph.Data, c.ph.Equiv}
	}
	return slices.DeleteFunc(Placeholders(c.ph.Data+" "+c.ph.Equiv), func(p string) bool {
		return strings.HasPrefix(p, "<")
	})
}

// data is what the format writes for the code, both halves of a pair.
func (c inlineCode) data() string {
	switch {
	case c.ph != nil:
		return c.ph.Data
	case c.sub != nil:
		return c.sub.Ref
	}
	var b strings.Builder
	if c.open != nil {
		b.WriteString(c.open.Data)
	}
	b.WriteByte('\n')
	if c.close != nil {
		b.WriteString(c.close.Data)
	}
	return b.String()
}

func (c inlineCode) attrs() map[string]string {
	switch {
	case c.ph != nil:
		return c.ph.Attrs
	case c.open != nil:
		return c.open.Attrs
	}
	return nil
}

// webAddress finds the address in a code whose reader recorded no attributes,
// as the codes of an XLIFF file have none.
var webAddress = regexp.MustCompile(`https?://[^\s"'<>()&]+`)

// address is where a link leads or an image comes from, and the attribute that
// says so. The attribute is empty when only the code's own bytes do.
func (c inlineCode) address() (key, address string) {
	attrs := c.attrs()
	for _, k := range []string{model.AttrHref, model.AttrSrc} {
		if v := attrs[k]; v != "" {
			return k, v
		}
	}
	if len(attrs) > 0 {
		return "", ""
	}
	return "", webAddress.FindString(c.data())
}

// words are the texts a code holds: an image's description, a link's title.
func (c inlineCode) words() [2]string {
	attrs := c.attrs()
	return [2]string{attrs[model.AttrAlt], attrs[model.AttrTitle]}
}

// holdsSame reports whether two codes of one type hold the same. A link or an
// image is what it leads to, and formatting is its type. The rest of their
// bytes is how their own file writes them.
func (c inlineCode) holdsSame(o inlineCode) bool {
	_, address := c.address()
	_, other := o.address()
	if address != other || c.words() != o.words() {
		return false
	}
	return address != "" || strings.HasPrefix(c.typ(), "fmt:") || c.data() == o.data()
}

// translatedAs is the code to write for c, a code of the text, where the
// original was translated with was as now. differ says that the text and the
// original hold different codes. kept is false when the translation changed
// what the code holds and the code to write does not say so. ok is false when
// a text inside the code would come back untranslated.
func (c inlineCode) translatedAs(was, now inlineCode, differ bool) (code inlineCode, kept, ok bool) {
	if now.data() == was.data() && maps.Equal(now.attrs(), was.attrs()) {
		return c, true, true
	}
	key, from := c.address()
	_, before := was.address()
	_, to := now.address()
	if now.words() != was.words() {
		// The code goes in as it was translated when nothing else in it differs.
		same := !differ && c.bare() == now.bare() && c.sameAttrs(now) && c.takesWords(now) &&
			(to == from || carried(to))
		return now, same, same
	}
	if to == before {
		return c, true, true
	}
	if differ || from == "" || !carried(to) || strings.Count(c.data(), from) != 1 || !strings.Contains(now.data(), to) {
		return c, false, true
	}
	return c.leadingTo(key, from, to), true, true
}

// carried reports whether an address goes from one code into another: every
// format writes it as it is, and an edit may write it (change.RunsCodeURL).
// Quotes, brackets, spaces, ampersands and backslashes end an address in some
// format, or are written with an escape there.
func carried(address string) bool {
	if address == "" || change.RunsCodeURL(address) {
		return false
	}
	return !strings.ContainsFunc(address, func(r rune) bool {
		if r > unicode.MaxASCII {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
		}
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-._~:/?#@!$*+,;=%", r)
	})
}

// sameAttrs reports whether two codes record the same but for their address
// and their words.
func (c inlineCode) sameAttrs(o inlineCode) bool {
	rest := func(attrs map[string]string) map[string]string {
		attrs = maps.Clone(attrs)
		for _, k := range []string{model.AttrHref, model.AttrSrc, model.AttrAlt, model.AttrTitle} {
			delete(attrs, k)
		}
		return attrs
	}
	return maps.Equal(rest(c.attrs()), rest(o.attrs()))
}

// takesWords reports whether each text of o that differs from the one of c can
// stand in its place in the bytes of c, which holds nothing that ends it there.
func (c inlineCode) takesWords(o inlineCode) bool {
	data := c.data()
	if _, address := c.address(); address != "" {
		data = strings.ReplaceAll(data, address, "")
	}
	mine, others := c.words(), o.words()
	for i, w := range mine {
		if w == others[i] {
			continue
		}
		_, after, found := strings.Cut(data, w)
		if w == "" || !found || after == "" || strings.Contains(after, w) ||
			strings.ContainsAny(others[i], "\"<>\\`"+after[:1]) || strings.ContainsFunc(others[i], unicode.IsControl) {
			return false
		}
	}
	return true
}

// bare is the code without its address and its words.
func (c inlineCode) bare() string {
	s := c.data()
	_, address := c.address()
	words := c.words()
	for _, part := range []string{address, words[0], words[1]} {
		if part != "" {
			s = strings.ReplaceAll(s, part, "")
		}
	}
	return s
}

// leadingTo is the code with the address from, which it writes once, replaced
// by to.
func (c inlineCode) leadingTo(key, from, to string) inlineCode {
	put := func(attrs map[string]string) map[string]string {
		if key == "" {
			return attrs
		}
		attrs = maps.Clone(attrs)
		attrs[key] = to
		return attrs
	}
	if c.ph != nil {
		ph := *c.ph
		ph.Data, ph.Attrs = strings.Replace(ph.Data, from, to, 1), put(ph.Attrs)
		return inlineCode{ph: &ph}
	}
	out := c
	if c.open != nil {
		open := *c.open
		open.Data, open.Attrs = strings.Replace(open.Data, from, to, 1), put(open.Attrs)
		out.open = &open
	}
	if c.close != nil {
		closing := *c.close
		closing.Data = strings.Replace(closing.Data, from, to, 1)
		out.close = &closing
	}
	return out
}
