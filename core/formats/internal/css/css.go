// Package css reads the little of CSS that says how a text looks: the rules of a
// style sheet and of a style attribute, colours and font sizes. It never writes
// CSS, and a value it does not know is no value.
//
// A rule can refer to nothing here. @import and var() are not followed, so no
// style sheet can lead back to itself. What crafted ones can cost is bounded by a
// Budget.
package css

import (
	"cmp"
	"slices"
	"strings"
)

// properties are the ones that are read. A rule with none of them is not kept.
var properties = map[string]bool{
	"color": true, "background": true, "background-color": true, "background-image": true,
	"font": true, "font-size": true, "text-align": true, "direction": true,
}

// Declaration is a property and what it is set to. The property is in lower case.
type Declaration struct {
	Property, Value string
	Important       bool
}

// Sheet is a style sheet. It does not change after Parse, so the pages of a book
// share one.
type Sheet struct {
	// byID, byClass and byTag hold each selector under the most telling name of
	// its last part, and others the ones that have none.
	byID, byClass, byTag map[string][]*selector
	others               []*selector
	// selectors is how many there are, and most how many there may be.
	selectors, most int
}

// selector is one selector of a rule.
type selector struct {
	// parts are its compounds, the last one first.
	parts []compound
	// weight is its specificity, and order its place in the sheet.
	weight, order int
	says          []Declaration
}

// compound is a part of a selector that one element matches.
type compound struct {
	tag, id string
	classes []string
	// child says that the element is a child of the one the next part matches, and
	// not only somewhere inside it.
	child bool
}

// Budget counts what the style sheets of a page have cost, or those of all the
// pages of a book together. Nothing was spent of the zero value. Where it runs
// out, the texts keep what their own elements state.
//
// The most that one of 449 real pages and books takes is 81 selectors in 19 kB of
// style sheets, and 12,151 steps.
type Budget struct {
	bytes, selectors, steps int
}

const (
	// mostBytes and mostSelectors are what the sheets of a page or a book may have
	// together. A sheet that goes beyond them is not read, because half of one
	// would give a text the wrong look.
	mostBytes, mostSelectors = 4 << 20, 20_000
	// mostSteps is how many comparisons and lookups finding the rules for the
	// elements may take. Past it no more rules hold.
	mostSteps = 10_000_000
	// hitSteps is what a rule that holds costs, because it is sorted in.
	hitSteps = 16
	// mostParts is how many parts of a selector are read.
	mostParts = 8
	// mostNested is how deep the groups of rules in a sheet are read.
	mostNested = 4
	// mostClasses is how many classes an element and a part of a selector have.
	mostClasses = 64
	// mostSaid is how many declarations of a rule are kept, the last ones.
	mostSaid = 64
	// longestValue is the longest value that is read. A longer one is a picture
	// written into the page, or nothing.
	longestValue = 512
	// longestStyle is the longest style attribute that is read, in bytes.
	longestStyle = 256 << 10
)

// Fits reports whether a sheet of that many bytes can still be read.
func (b *Budget) Fits(bytes uint64) bool {
	return bytes <= uint64(mostBytes-b.bytes) && b.selectors <= mostSelectors
}

// Parse reads a style sheet and takes what it costs off the budget. It passes
// over what it does not know.
func Parse(text string, b *Budget) *Sheet {
	if !b.Fits(uint64(len(text))) {
		return &Sheet{}
	}
	b.bytes += len(text)
	s := &Sheet{byID: map[string][]*selector{}, byClass: map[string][]*selector{}, byTag: map[string][]*selector{}}
	s.most = mostSelectors - b.selectors
	s.rules(clean(text), 0)
	b.selectors += s.selectors
	if s.selectors > s.most {
		return &Sheet{}
	}
	return s
}

// clean takes out the comments, and the marks of an HTML comment that old pages
// put around their styles.
func clean(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		rest := text[i:]
		switch {
		case strings.HasPrefix(rest, "/*"):
			end := strings.Index(rest[2:], "*/")
			if end < 0 {
				return out.String()
			}
			out.WriteByte(' ')
			i += 2 + end + 2
		case strings.HasPrefix(rest, "<!--"):
			i += len("<!--")
		case strings.HasPrefix(rest, "-->"):
			i += len("-->")
		case text[i] == '"' || text[i] == '\'':
			end := stringEnd(text, i)
			out.WriteString(text[i:end])
			i = end
		default:
			out.WriteByte(text[i])
			i++
		}
	}
	return out.String()
}

// stringEnd is where the string that starts at i ends. A line break ends one
// that is not closed.
func stringEnd(text string, i int) int {
	for j := i + 1; j < len(text); j++ {
		switch text[j] {
		case '\\':
			j++
		case text[i]:
			return j + 1
		case '\n':
			return j
		}
	}
	return len(text)
}

// until finds the first of the bytes in stop that stands in no string and no
// parentheses, or the end of text.
func until(text string, i int, stop string) int {
	for depth := 0; i < len(text); {
		switch c := text[i]; {
		case c == '"' || c == '\'':
			i = stringEnd(text, i)
			continue
		case c == '\\':
			i++
		case c == '(' || c == '[':
			depth++
		case (c == ')' || c == ']') && depth > 0:
			depth--
		case depth == 0 && strings.IndexByte(stop, c) >= 0:
			return i
		case c == '{' || c == '}':
			// Braces end what parentheses left open.
			if strings.IndexByte(stop, c) >= 0 {
				return i
			}
		}
		i++
	}
	return len(text)
}

// blockEnd is the index of the brace that closes the block whose text starts at
// i, or the end of text.
func blockEnd(text string, i int) int {
	for depth := 1; ; i++ {
		i = until(text, i, "{}")
		if i == len(text) {
			return i
		}
		if text[i] == '{' {
			depth++
		} else if depth--; depth == 0 {
			return i
		}
	}
}

func (s *Sheet) rules(text string, nested int) {
	for i := 0; i < len(text) && s.selectors <= s.most; {
		at := until(text, i, "{};")
		prelude := strings.TrimSpace(text[i:at])
		if at == len(text) {
			return
		}
		i = at + 1
		if text[at] != '{' {
			continue // a statement such as @import, or a stray brace
		}
		end := blockEnd(text, i)
		body := text[i:end]
		i = end + 1
		if name, isAt := strings.CutPrefix(prelude, "@"); isAt {
			if media, ok := strings.CutPrefix(strings.ToLower(name), "media"); ok && nested < mostNested && Everywhere(media) {
				s.rules(body, nested+1)
			}
			continue
		}
		says := ParseDeclarations(body)
		if len(says) == 0 {
			continue
		}
		for prelude != "" && s.selectors <= s.most {
			end := until(prelude, 0, ",")
			s.add(prelude[:end], says)
			prelude = prelude[min(end+1, len(prelude)):]
		}
	}
}

// Everywhere reports whether a media query holds for every page on a screen.
func Everywhere(media string) bool {
	switch strings.ToLower(strings.TrimSpace(media)) {
	case "", "all", "screen", "only screen":
		return true
	}
	return false
}

// ParseDeclarations reads the declarations of a rule or of a style attribute that
// say how a text looks. A value may be one that nobody knows, so a property can
// be there more than once.
func ParseDeclarations(text string) []Declaration {
	var out []Declaration
	for i := 0; i < len(text); {
		end := until(text, i, ";{")
		if end < len(text) && text[end] == '{' {
			// A rule inside this one.
			i = blockEnd(text, end+1) + 1
			continue
		}
		name, value, ok := strings.Cut(text[i:end], ":")
		i = end + 1
		if !ok {
			continue
		}
		d := Declaration{Property: strings.ToLower(strings.TrimSpace(name)), Value: strings.TrimSpace(value)}
		if bang := strings.LastIndexByte(d.Value, '!'); bang >= 0 && strings.EqualFold(strings.TrimSpace(d.Value[bang+1:]), "important") {
			d.Value, d.Important = strings.TrimSpace(d.Value[:bang]), true
		}
		if d.Value == "" || !properties[d.Property] {
			continue
		}
		if len(d.Value) > longestValue {
			if !strings.HasPrefix(d.Property, "background") {
				continue
			}
			d.Value = "url()"
		}
		if len(out) == mostSaid {
			out = slices.Delete(out, 0, 1)
		}
		out = append(out, d)
	}
	return out
}

// add keeps a selector whose every part is made of tags, classes and ids.
func (s *Sheet) add(text string, says []Declaration) {
	parts, ok := parseSelector(text)
	if !ok {
		return
	}
	s.selectors++
	sel := &selector{parts: parts, order: s.selectors, says: says}
	const most = 1<<10 - 1
	var ids, classes, tags int
	for _, p := range parts {
		classes += len(p.classes)
		if p.id != "" {
			ids++
		}
		if p.tag != "" {
			tags++
		}
	}
	sel.weight = min(ids, most)<<20 | min(classes, most)<<10 | min(tags, most)
	switch last := parts[0]; {
	case last.id != "":
		s.byID[last.id] = append(s.byID[last.id], sel)
	case len(last.classes) > 0:
		s.byClass[last.classes[0]] = append(s.byClass[last.classes[0]], sel)
	case last.tag != "":
		s.byTag[last.tag] = append(s.byTag[last.tag], sel)
	default:
		s.others = append(s.others, sel)
	}
}

// parseSelector reads a selector into its parts, the last one first. It gives
// false for one that asks for more than names, such as the state of an element or
// its place among its siblings.
func parseSelector(text string) ([]compound, bool) {
	var parts []compound
	var part compound
	open, child := false, false
	flush := func() {
		if open {
			parts = append(parts, part)
			part, open = compound{}, false
		}
	}
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			flush()
			i++
			continue
		case c == '>':
			flush()
			if child || len(parts) == 0 {
				return nil, false
			}
			child = true
			i++
			continue
		}
		if !open {
			if len(parts) == mostParts {
				return nil, false
			}
			open = true
			part.child, child = child, false
		}
		if c == '*' {
			i++
			continue
		}
		mark := c == '.' || c == '#'
		if mark {
			i++
		}
		if strings.HasPrefix(text[i:], ":root") && !mark {
			i++ // the element a page starts with
		}
		end := i
		for end < len(text) && nameByte(text[end]) {
			end++
		}
		name := text[i:end]
		switch {
		case name == "":
			return nil, false
		case c == '.':
			if len(part.classes) == mostClasses {
				return nil, false
			}
			part.classes = append(part.classes, name)
		case c == '#':
			part.id = name
		case c == ':':
			part.tag = "html"
		case part.tag != "" || len(part.classes) > 0 || part.id != "":
			return nil, false
		default:
			part.tag = strings.ToLower(name)
		}
		i = end
	}
	flush()
	if child || len(parts) == 0 {
		return nil, false
	}
	// A combinator was noted on the part to its right. With the last part first,
	// it says how that part stands to the next one.
	slices.Reverse(parts)
	return parts, true
}

func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c >= 0x80
}

// Element is what a selector can ask of an element.
type Element struct {
	Tag, ID string
	Classes []string // as NewElement reads them
	// Parent is the element around it, nil for the outermost.
	Parent *Element
}

// NewElement is an element with that name, id and class attribute.
func NewElement(tag, id, class string, parent *Element) Element {
	var classes []string
	for name := range strings.FieldsSeq(class) {
		if len(classes) == mostClasses {
			break
		}
		classes = append(classes, name)
	}
	return Element{Tag: tag, ID: id, Classes: classes, Parent: parent}
}

// Cascade is the style sheets of a page, in their order.
type Cascade struct {
	Sheets []*Sheet
	Budget *Budget
	hits   []hit
	found  []Declaration
}

type hit struct {
	*selector
	sheet int
}

// For returns what is declared for el, the strongest declaration last. inline is
// its style attribute. What it returns holds until the next call.
func (c *Cascade) For(el *Element, inline string) []Declaration {
	hits := c.hits[:0]
	spent := &c.Budget.steps
	for i, sheet := range c.Sheets {
		if *spent > mostSteps {
			break
		}
		*spent += len(el.Classes) + 3
		try := func(under []*selector) {
			for _, sel := range under {
				if *spent > mostSteps {
					return
				}
				if sel.matches(0, el, spent) {
					*spent += hitSteps + len(sel.says)
					hits = append(hits, hit{sel, i})
				}
			}
		}
		if el.ID != "" {
			try(sheet.byID[el.ID])
		}
		for _, class := range el.Classes {
			try(sheet.byClass[class])
		}
		try(sheet.byTag[el.Tag])
		try(sheet.others)
	}
	c.hits = hits
	if *spent > mostSteps {
		hits = nil
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.weight, b.weight), cmp.Compare(a.sheet, b.sheet), cmp.Compare(a.order, b.order))
	})
	if len(inline) > longestStyle {
		inline = ""
	}
	own := ParseDeclarations(inline)
	out := c.found[:0]
	for _, important := range []bool{false, true} {
		take := func(says []Declaration) {
			for _, d := range says {
				if d.Important == important {
					out = append(out, d)
				}
			}
		}
		for _, h := range hits {
			take(h.says)
		}
		take(own)
	}
	c.found = out
	return out
}

// matches reports whether el matches the selector from its part i on.
func (s *selector) matches(i int, el *Element, steps *int) bool {
	*steps += 1 + len(s.parts[i].classes)*len(el.Classes)
	if *steps > mostSteps || !s.parts[i].matches(el) {
		return false
	}
	if i+1 == len(s.parts) {
		return true
	}
	for up := el.Parent; up != nil; up = up.Parent {
		if s.matches(i+1, up, steps) {
			return true
		}
		if s.parts[i].child || *steps > mostSteps {
			return false
		}
	}
	return false
}

func (c *compound) matches(el *Element) bool {
	if c.tag != "" && c.tag != el.Tag || c.id != "" && c.id != el.ID {
		return false
	}
	for _, class := range c.classes {
		if !slices.Contains(el.Classes, class) {
			return false
		}
	}
	return true
}
