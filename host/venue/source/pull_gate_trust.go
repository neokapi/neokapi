package source

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"

	"github.com/neokapi/neokapi/core/model"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// What the pull gate trusts. A pull takes nothing from the server but the
// translated text and where it places each code. The source a translation is
// measured against is the one this checkout reads, and a translation the
// server made from another source is held. Each inline code the pull writes
// is the source's own, with the source's data, type and equivalent. Markup in
// the translation's text fails closed: a tag, comment or template action is
// written only when the source's text holds the same one.

// pullGateFor gates the translations of one item into one language as the
// pull writes them, against the blocks this checkout reads. It knows, for
// each translation's match key, the source the server made it from and the
// block the report names, and it collects what it holds back.
type pullGateFor struct {
	locale model.LocaleID
	served map[string][]model.Run
	blocks map[string]string
	// units names each block as the server does.
	units map[string]string
	// words finds a served block with no name by its words, for find.
	words map[string]string
	held  []refusedEdition
	// record returns why the server's record holds back the translation with
	// a match key, for the local block b, or nil (recordedHolds). It is nil
	// for a gate that has no record of its translations.
	record func(match string, b *model.Block) *gateHold
}

// newPullGateFor is the gate for the translations into locale of the blocks
// the server sent for one item.
func newPullGateFor(blocks []apiclient.SyncBlock, locale string) *pullGateFor {
	g := &pullGateFor{locale: model.LocaleID(locale), served: map[string][]model.Run{}, blocks: map[string]string{}, units: map[string]string{}, words: map[string]string{}}
	for _, sb := range blocks {
		match := syncMatchKey(sb)
		g.served[match] = apiclient.SyncBlockToBlock(sb).SourceRuns()
		g.blocks[match] = cmp.Or(sb.Name, sb.ID)
		g.units[match] = cmp.Or(sb.Unit, sb.ID)
		if sb.Name == "" {
			g.words[sb.SourceText] = match
		}
	}
	return g
}

// find returns the match key of the served block that the local block b is. A
// block with no name may be served with the same words and other codes only.
// Then own is false: the served block is b as the server knew it before its
// codes changed, or another text of the document, when that one finds it as
// its own.
func (g *pullGateFor) find(b *model.Block) (match string, own bool) {
	match = localMatchKey(b)
	if _, served := g.served[match]; !served && b.Name == "" {
		if near, ok := g.words[b.SourceText()]; ok {
			return near, false
		}
	}
	return match, true
}

// admit gates target, the translation of the local block b, whose match key
// is match. It returns the runs to write, each inline code the source's own,
// or nil and why it holds the translation back.
func (g *pullGateFor) admit(match string, b *model.Block, target []model.Run) ([]model.Run, *gateHold) {
	local := b.SourceRuns()
	if served, ok := g.served[match]; ok && runsKey(served) != runsKey(local) {
		return nil, &gateHold{Rule: gateSource, Detail: "the server made this translation from a source other than the one in this checkout"}
	}
	if g.record != nil {
		if hold := g.record(match, b); hold != nil {
			return nil, hold
		}
	}
	if hold := pullGate(local, target, g.locale); hold != nil {
		return nil, hold
	}
	return sourceCodes(local, target), nil
}

// hold records that the translation with match key match was held back, for a
// target a writer projects.
func (g *pullGateFor) hold(match string, hold *gateHold) {
	g.held = append(g.held, refusedEdition{match: match, block: cmp.Or(g.blocks[match], match), hold: hold})
}

// inFile ends the hold on the translation with match key match, whose words the
// file has already.
func (g *pullGateFor) inFile(match string) {
	g.held = slices.DeleteFunc(g.held, func(r refusedEdition) bool { return r.match == match && r.hold.lagsBehind() })
}

// runsKey is runs written out with every part that says what a source is:
// its text, each code's kind, ID, type and data, and each plural and select.
func runsKey(runs []model.Run) string {
	var b strings.Builder
	var walk func([]model.Run)
	field := func(parts ...string) {
		for _, p := range parts {
			b.WriteString(p)
			b.WriteByte(0)
		}
	}
	walk = func(runs []model.Run) {
		for _, r := range runs {
			switch {
			case r.Text != nil:
				field("t", r.Text.Text)
			case r.Plural != nil:
				field("P", r.Plural.Pivot)
				for _, f := range sortedForms(r.Plural.Forms) {
					field(string(f))
					walk(r.Plural.Forms[f])
				}
				b.WriteByte(1)
			case r.Select != nil:
				field("S", r.Select.Pivot)
				for _, c := range sortedKeys(r.Select.Cases) {
					field(c)
					walk(r.Select.Cases[c])
				}
				b.WriteByte(1)
			default:
				if k, ok := codeKey(r); ok {
					field(k, codeIdentity(r))
				}
			}
		}
	}
	walk(runs)
	return b.String()
}

// codeKey identifies an inline code by its kind and ID.
func codeKey(r model.Run) (string, bool) {
	switch {
	case r.Ph != nil:
		return "ph " + r.Ph.ID, true
	case r.PcOpen != nil:
		return "open " + r.PcOpen.ID, true
	case r.PcClose != nil:
		return "close " + r.PcClose.ID, true
	case r.Sub != nil:
		return "sub " + r.Sub.ID, true
	}
	return "", false
}

// codeIdentity is what an inline code is: its type and data, or for a
// subflow the content it refers to.
func codeIdentity(r model.Run) string {
	switch {
	case r.Ph != nil:
		return r.Ph.Type + "\x00" + r.Ph.Data
	case r.PcOpen != nil:
		return r.PcOpen.Type + "\x00" + r.PcOpen.Data
	case r.PcClose != nil:
		return r.PcClose.Type + "\x00" + r.PcClose.Data
	case r.Sub != nil:
		return r.Sub.Ref
	}
	return ""
}

// sourceCodesOf maps each code of source, by codeKey, to the runs that carry
// it, one per distinct identity.
func sourceCodesOf(source []model.Run) map[string][]model.Run {
	out := map[string][]model.Run{}
	walkRuns(source, func(r model.Run) {
		k, ok := codeKey(r)
		if !ok {
			return
		}
		id := codeIdentity(r)
		if !slices.ContainsFunc(out[k], func(c model.Run) bool { return codeIdentity(c) == id }) {
			out[k] = append(out[k], r)
		}
	})
	return out
}

// codeIdentityDelta names each code of target that has the kind and ID of a
// source code and is not that code: another type or other data, such as a
// link whose href was swapped. "" when every such code is the source's.
func codeIdentityDelta(source, target []model.Run) string {
	src := sourceCodesOf(source)
	var changed []string
	walkRuns(target, func(r model.Run) {
		k, ok := codeKey(r)
		if !ok {
			return
		}
		cands, known := src[k]
		if !known {
			return // an invented code, which codeDelta names
		}
		id := codeIdentity(r)
		if !slices.ContainsFunc(cands, func(c model.Run) bool { return codeIdentity(c) == id }) {
			changed = append(changed, k)
		}
	})
	if len(changed) == 0 {
		return ""
	}
	slices.Sort(changed)
	return "the translation changes the type or data of " + strings.Join(slices.Compact(changed), ", ")
}

// sourceCodes is target with each inline code replaced by a copy of the
// source's own, so that everything but the translated text and where each
// code sits comes from the checkout. pullGate has established that each code
// of target is one of the source's.
func sourceCodes(source, target []model.Run) []model.Run {
	src := sourceCodesOf(source)
	var rewrite func([]model.Run) []model.Run
	rewrite = func(runs []model.Run) []model.Run {
		out := make([]model.Run, len(runs))
		for i, r := range runs {
			switch {
			case r.Plural != nil:
				forms := make(map[model.PluralForm][]model.Run, len(r.Plural.Forms))
				for f, fr := range r.Plural.Forms {
					forms[f] = rewrite(fr)
				}
				r = model.Run{Plural: &model.PluralRun{Pivot: r.Plural.Pivot, Forms: forms}}
			case r.Select != nil:
				cases := make(map[string][]model.Run, len(r.Select.Cases))
				for c, cr := range r.Select.Cases {
					cases[c] = rewrite(cr)
				}
				r = model.Run{Select: &model.SelectRun{Pivot: r.Select.Pivot, Cases: cases}}
			default:
				if k, ok := codeKey(r); ok {
					id := codeIdentity(r)
					if j := slices.IndexFunc(src[k], func(c model.Run) bool { return codeIdentity(c) == id }); j >= 0 {
						r = cloneCode(src[k][j])
					}
				}
			}
			out[i] = r
		}
		return out
	}
	return rewrite(target)
}

// cloneCode is a copy of the code r that shares nothing with it.
func cloneCode(r model.Run) model.Run {
	switch {
	case r.Ph != nil:
		c := *r.Ph
		c.Attrs = maps.Clone(c.Attrs)
		if c.Constraints != nil {
			k := *c.Constraints
			c.Constraints = &k
		}
		return model.Run{Ph: &c}
	case r.PcOpen != nil:
		c := *r.PcOpen
		c.Attrs = maps.Clone(c.Attrs)
		if c.Constraints != nil {
			k := *c.Constraints
			c.Constraints = &k
		}
		return model.Run{PcOpen: &c}
	case r.PcClose != nil:
		c := *r.PcClose
		return model.Run{PcClose: &c}
	case r.Sub != nil:
		c := *r.Sub
		return model.Run{Sub: &c}
	}
	return r
}

// textMarkupDelta reads the translation's text for markup and fails closed.
// A tag, comment, declaration or template action in tgt is written only when
// src holds the same one: the same bytes, or, for a span that parses whole as
// one HTML tag, the same tag with only its translatable attribute values
// changed. Anything else that opens like markup is held, however it is
// spelled: an unclosed tag, a tag inside a tag, an attribute that does not
// parse. "" when tgt holds no markup src does not.
func textMarkupDelta(src, tgt string) string {
	exact := map[string]int{}
	normal := map[string]int{}
	for _, tok := range markupOpenings(src) {
		exact[tok]++
		if n, ok := normalTag(tok); ok {
			normal[n]++
		}
	}
	var held []string
	for _, tok := range markupOpenings(tgt) {
		if exact[tok] > 0 {
			exact[tok]--
			continue
		}
		if n, ok := normalTag(tok); ok && normal[n] > 0 {
			normal[n]--
			continue
		}
		held = append(held, tok)
	}
	if len(held) == 0 {
		return ""
	}
	return "the translation's text contains markup its source's text does not: " + strings.Join(held, ", ")
}

// markupOpenings are the spans of text that open like markup: from each "<"
// followed by a letter, "/" or "!" to the next ">", and from each "{{" to the
// next "}}", or to the end of the text when nothing closes it. A span is taken
// from every opening, so an opening inside another is read twice.
//
// An ICU form that begins with an argument ("one {{count} file}" or
// "one {{count, number} file}") opens with two braces and is no template
// action, so a "{{" whose inner brace opens an argument that a single brace
// closes is passed over.
func markupOpenings(text string) []string {
	var out []string
	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == '<' && i+1 < len(text) && (isASCIILetter(text[i+1]) || text[i+1] == '/' || text[i+1] == '!'):
			end := strings.IndexByte(text[i+1:], '>')
			if end < 0 {
				out = append(out, text[i:])
				continue
			}
			out = append(out, text[i:i+1+end+1])
		case strings.HasPrefix(text[i:], "{{"):
			if m := icuFormArg.FindStringIndex(text[i+1:]); m != nil {
				if after := i + 1 + m[1]; after >= len(text) || text[after] != '}' {
					continue
				}
			}
			end := strings.Index(text[i+2:], "}}")
			if end < 0 {
				out = append(out, text[i:])
			} else {
				out = append(out, text[i:i+2+end+2])
			}
			i++ // a "{{{" opens once
		}
	}
	return out
}

// icuFormArg is an argument at the start of an ICU form: {count}, or one with
// a format, {count, number} or {when, date, short}. A style is a word or a
// skeleton ("::currency/EUR .00"), so it takes only the characters those use:
// no quote, pipe, dollar or parenthesis that a template engine would read. A
// plural or select holds braces of its own, so it never matches here.
var icuFormArg = regexp.MustCompile(`^\{[A-Za-z_][A-Za-z0-9_]*(?:\s*,\s*(?:number|date|time|spellout|ordinal|duration)(?:\s*,\s*[A-Za-z0-9_:/.#%+ -]*)?)?\}`)

func isASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// translatableAttrs are the attributes whose values a translation translates.
var translatableAttrs = map[string]bool{"alt": true, "title": true, "aria-label": true, "placeholder": true}

// normalTag reads tok as one HTML tag and gives its name, whether it opens or
// closes, and its attributes, each with its value unless a translation
// translates the value. It reports false unless tok is exactly one start, end
// or self-closing tag, with nothing before or after it.
func normalTag(tok string) (string, bool) {
	if strings.Count(tok, "<") != 1 || !strings.HasSuffix(tok, ">") {
		return "", false
	}
	z := html.NewTokenizer(strings.NewReader(tok))
	tt := z.Next()
	if tt != html.StartTagToken && tt != html.EndTagToken && tt != html.SelfClosingTagToken {
		return "", false
	}
	t := z.Token()
	if z.Next() != html.ErrorToken || !errors.Is(z.Err(), io.EOF) {
		return "", false
	}
	// The tag is spelled as JSON, so no attribute's value can be read as the
	// boundary between two attributes.
	type tagAttr struct {
		Namespace, Key, Val string
	}
	attrs := make([]tagAttr, 0, len(t.Attr))
	for _, a := range t.Attr {
		val := a.Val
		if a.Namespace == "" && translatableAttrs[a.Key] {
			val = ""
		}
		attrs = append(attrs, tagAttr{Namespace: a.Namespace, Key: a.Key, Val: val})
	}
	slices.SortFunc(attrs, func(x, y tagAttr) int {
		return cmp.Or(cmp.Compare(x.Namespace, y.Namespace), cmp.Compare(x.Key, y.Key), cmp.Compare(x.Val, y.Val))
	})
	key, err := json.Marshal(struct {
		End   bool
		Name  string
		Attrs []tagAttr
	}{End: tt == html.EndTagToken, Name: t.Data, Attrs: attrs})
	if err != nil {
		return "", false
	}
	return string(key), true
}
