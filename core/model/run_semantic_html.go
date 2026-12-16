package model

import (
	"regexp"
	"strconv"
	"strings"
)

// semanticHTMLTagRe matches opening, closing, and self-closing HTML tags.
var semanticHTMLTagRe = regexp.MustCompile(`<(/?)(\w+)([^>]*?)(/?)>`)

// tagNameRe extracts a tag name from an HTML opening / placeholder snippet.
var tagNameRe = regexp.MustCompile(`<(\w+)`)

// isSelfClosingTag returns true for HTML void elements.
func isSelfClosingTag(tag string) bool {
	switch strings.ToLower(tag) {
	case "br", "hr", "img", "input", "meta", "link", "area", "base",
		"col", "embed", "source", "track", "wbr":
		return true
	default:
		return false
	}
}

// buildHTMLToTypeMap creates a reverse map from HTML tag names to
// semantic types using the vocabulary registry.
func buildHTMLToTypeMap(reg *VocabularyRegistry) map[string]string {
	if reg == nil {
		return make(map[string]string)
	}
	allTypes := reg.AllTypes()
	m := make(map[string]string, len(allTypes))
	for _, typeName := range allTypes {
		info := reg.Lookup(typeName)
		if info == nil {
			continue
		}
		if info.HTML.Open != "" {
			if tag := extractTagName(info.HTML.Open); tag != "" {
				m[tag] = typeName
			}
		}
		if info.HTML.Placeholder != "" {
			if tag := extractTagName(info.HTML.Placeholder); tag != "" {
				m[tag] = typeName
			}
		}
	}
	return m
}

func extractTagName(html string) string {
	m := tagNameRe.FindStringSubmatch(html)
	if len(m) > 1 {
		return m[1]
	}
	return ""
}

// wireTagRe reads the opening tag of a vocabulary HTML template: its element
// name and its attributes.
var wireTagRe = regexp.MustCompile(`^<(\w[\w-]*)((?:\s+[\w:-]+="[^"]*")*)\s*/?>`)

// wireAttrRe matches one attribute of an opening tag.
var wireAttrRe = regexp.MustCompile(`\s+[\w:-]+="[^"]*"`)

// wireElement is the element a vocabulary HTML template is sent to an MT
// provider as: its name and the attributes that hold no template field. A
// template is written for a preview, which fills in fields such as {equiv},
// {subType} and {id}. Those are left out rather than filled: a field can hold
// a value the block withholds, and an element name made of one ("<{subType}>")
// is no element at all. A template that names no element is a span.
func wireElement(template string) (name, attrs string) {
	m := wireTagRe.FindStringSubmatch(template)
	if m == nil {
		return "span", ""
	}
	var kept strings.Builder
	for _, a := range wireAttrRe.FindAllString(m[2], -1) {
		if !strings.Contains(a, "{") {
			kept.WriteString(a)
		}
	}
	return m[1], kept.String()
}

// wireOpenTag is the opening tag of a template's wire element, unmarked.
func wireOpenTag(template string) string {
	name, attrs := wireElement(template)
	return "<" + name + attrs + ">"
}

// wirePlaceholder is the element a placeholder is sent to an MT provider as,
// with mark among its attributes: an element with no content, so the
// provider has nothing in it to translate. A template with content, such as
// <span class="tab">\t</span> or a JSX variable's {equiv}, is sent without
// it. A void element such as <br/> closes itself; any other is an empty pair,
// <span class="tab"></span>, because an HTML parser reads <span/> as an
// opening tag and the provider would give back a span around the text after
// it.
func wirePlaceholder(template, mark string) string {
	name, attrs := wireElement(template)
	if isSelfClosingTag(name) {
		return "<" + name + attrs + mark + "/>"
	}
	return "<" + name + attrs + mark + "></" + name + ">"
}

// codeMarkAttr is the attribute that names, on the wire, the source code an
// element stands for: data-kid="o<id>" on a paired code's opening tag and
// data-kid="p<id>" on a placeholder. A provider gives attributes back as it
// was sent them, so each element of a reply reads back as its own code, even
// when the provider moves codes about, and even where a placeholder and an
// empty paired code are the same element. A code whose id cannot be written
// in an attribute is sent unmarked and read back by its position.
const codeMarkAttr = "data-kid"

// codeMarkIDRe is what an id must look like to be written in a mark.
var codeMarkIDRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`)

// codeMark is the attribute that marks the code of kind ('o' or 'p') with
// id, or "" when the id cannot be written in one.
func codeMark(kind byte, id string) string {
	if !codeMarkIDRe.MatchString(id) {
		return ""
	}
	return " " + codeMarkAttr + `="` + string(kind) + id + `"`
}

// codeMarkRe reads a mark from a tag.
var codeMarkRe = regexp.MustCompile(`\s` + codeMarkAttr + `="([op])([^"]*)"`)

// RunsSemanticHTML renders a Run sequence as semantic HTML using the
// vocabulary registry to map run types to HTML elements. This is the
// projection used for MT APIs that handle HTML natively.
//
// PcOpen runs become `<tag>` openers, PcClose runs become `</tag>`
// closers, and Ph runs become empty placeholder elements (wireElement,
// wirePlaceholder). Each opener and placeholder carries a mark naming its
// code (codeMarkAttr). Sub runs and plural/select runs render their flattened
// text fallback so the wire shape is always well-formed.
func RunsSemanticHTML(runs []Run, reg *VocabularyRegistry) string {
	if len(runs) == 0 {
		return ""
	}
	var buf strings.Builder
	appendRunsSemanticHTML(&buf, runs, reg)
	return buf.String()
}

func appendRunsSemanticHTML(buf *strings.Builder, runs []Run, reg *VocabularyRegistry) {
	for _, r := range runs {
		switch {
		case r.Text != nil:
			buf.WriteString(r.Text.Text)
		case r.PcOpen != nil:
			name, attrs := wireElement(reg.HTMLOpen(r.PcOpen.Type))
			buf.WriteString("<" + name + attrs + codeMark('o', r.PcOpen.ID) + ">")
		case r.PcClose != nil:
			name, _ := wireElement(reg.HTMLOpen(r.PcClose.Type))
			buf.WriteString("</" + name + ">")
		case r.Ph != nil:
			buf.WriteString(wirePlaceholder(reg.HTMLPlaceholder(r.Ph.Type), codeMark('p', r.Ph.ID)))
		case r.Sub != nil:
			buf.WriteString(r.Sub.Equiv)
		case r.Plural != nil:
			if form, ok := r.Plural.Forms[PluralOther]; ok {
				appendRunsSemanticHTML(buf, form, reg)
				continue
			}
			for _, form := range r.Plural.Forms {
				appendRunsSemanticHTML(buf, form, reg)
				break
			}
		case r.Select != nil:
			if form, ok := r.Select.Cases["other"]; ok {
				appendRunsSemanticHTML(buf, form, reg)
				continue
			}
			for _, form := range r.Select.Cases {
				appendRunsSemanticHTML(buf, form, reg)
				break
			}
		}
	}
}

// ParseRunsSemanticHTML reconstructs a Run sequence from an HTML
// response, matching tags back to source runs. Source-run metadata (id,
// type, subType, data, equiv, disp, constraints) is copied from the matching
// source run so the target preserves the full Run structure.
//
// An element that carries its mark (codeMarkAttr) is the code the mark
// names, wherever the reply puts it. A closing tag closes the innermost open
// element: the closing code of the paired code it opened, or nothing for a
// placeholder the provider wrapped text in. An unmarked tag, from a provider
// that drops attributes, is paired by traversal order with the codes no mark
// claimed: opening tags with PcOpen runs, closing tags with PcClose runs,
// self-closing tags and empty pairs with Ph runs. When the target contains
// more codes of a kind than the source, the surplus runs receive synthetic
// ids assigned via assignSequentialRunIDs so the result is still well-formed.
func ParseRunsSemanticHTML(html string, sourceRuns []Run, reg *VocabularyRegistry) []Run {
	d := htmlDecoder{html: html, reg: reg, htmlToType: buildHTMLToTypeMap(reg)}
	d.idx.add(sourceRuns)
	d.openUsed = make([]bool, len(d.idx.pcOpens))
	d.closeUsed = make([]bool, len(d.idx.pcCloses))
	d.phUsed = make([]bool, len(d.idx.phs))

	tags := semanticHTMLTagRe.FindAllStringSubmatchIndex(html, -1)
	lastEnd := 0
	for i := 0; i < len(tags); i++ {
		loc := tags[i]
		if loc[0] > lastEnd {
			d.text(html[lastEnd:loc[0]])
		}
		lastEnd = loc[1]
		tag := html[loc[0]:loc[1]]
		name := html[loc[4]:loc[5]]
		if html[loc[2]:loc[3]] == "/" {
			d.close(tag, name)
			continue
		}
		// Group 3 holds the attributes and group 4 the slash of a tag that
		// closes itself, as <span data-type="…"/> does.
		selfClosing := (loc[8] < loc[9] && html[loc[8]:loc[9]] == "/") || isSelfClosingTag(name)
		emptyPair := i+1 < len(tags) && isEmptyPair(html, loc, tags[i+1])
		if read, pair := d.marked(tag, selfClosing, emptyPair); read {
			if pair {
				lastEnd = tags[i+1][1]
				i++
			}
			continue
		}
		if d.positional(tag, name, selfClosing, emptyPair, loc, tags, i) {
			lastEnd = tags[i+1][1]
			i++
		}
	}
	if lastEnd < len(html) {
		d.text(html[lastEnd:])
	}

	assignSequentialRunIDs(d.out)
	return d.out
}

// htmlDecoder is the state of one ParseRunsSemanticHTML.
type htmlDecoder struct {
	html       string
	reg        *VocabularyRegistry
	htmlToType map[string]string
	idx        htmlLookup
	// openUsed, closeUsed and phUsed record the source codes the reply has
	// read back, so no code is read twice.
	openUsed, closeUsed, phUsed []bool
	// stack holds the elements open at this point of the reply.
	stack []openElement
	out   []Run
}

// openElement is an element open in the reply: a source paired code (its
// index in pcOpens), a paired code the source does not hold (-1), or a
// placeholder the provider wrapped text in.
type openElement struct {
	open        int
	placeholder bool
}

func (d *htmlDecoder) text(s string) {
	if s == "" {
		return
	}
	if n := len(d.out); n > 0 && d.out[n-1].Text != nil {
		d.out[n-1].Text.Text += s
		return
	}
	d.out = append(d.out, Run{Text: &TextRun{Text: s}})
}

// marked reads an opening or self-closing tag that carries the mark of a
// source code the reply has not read yet, and reports whether it did. pair
// says it read the closing tag after it too, the end of an empty pair that is
// one placeholder.
func (d *htmlDecoder) marked(tag string, selfClosing, emptyPair bool) (read, pair bool) {
	m := codeMarkRe.FindStringSubmatch(tag)
	if m == nil {
		return false, false
	}
	switch m[1] {
	case "p":
		j := unusedWithID(d.idx.phs, d.phUsed, m[2])
		if j < 0 {
			return false, false
		}
		d.phUsed[j] = true
		d.out = append(d.out, d.idx.phs[j])
		if selfClosing || emptyPair {
			return true, emptyPair
		}
		// The provider put text in the placeholder's element. The text is
		// kept, and the element's closing tag stands for nothing.
		d.stack = append(d.stack, openElement{placeholder: true})
	case "o":
		j := unusedWithID(d.idx.pcOpens, d.openUsed, m[2])
		if j < 0 {
			return false, false
		}
		d.openUsed[j] = true
		d.out = append(d.out, d.idx.pcOpens[j])
		if selfClosing {
			// A provider that writes an empty pair as one element closing
			// itself.
			d.closeOf(j, "")
		} else {
			d.stack = append(d.stack, openElement{open: j})
		}
	}
	return true, false
}

// positional reads an unmarked opening or self-closing tag by its position
// among the codes no mark claimed. It reports whether it read the tag after
// it too, as the closing half of an empty pair that is a placeholder.
func (d *htmlDecoder) positional(tag, name string, selfClosing, emptyPair bool, loc []int, tags [][]int, i int) bool {
	phIdx := nextUnused(d.phUsed)
	openIdx := nextUnused(d.openUsed)
	// A placeholder is sent as an empty pair, <span class="tab"></span>. A
	// pair that spells the placeholder the source holds next is that
	// placeholder. An empty paired code can spell the same, so when the paired
	// code the source holds next spells it too, the one that comes first in
	// the source is read.
	if phIdx >= 0 && emptyPair &&
		emptyPairSpells(d.html, loc, wireOpenTag(d.reg.HTMLPlaceholder(d.idx.phs[phIdx].Ph.Type))) &&
		(openIdx < 0 || d.idx.phOrder[phIdx] < d.idx.openOrder[openIdx] ||
			!emptyPairSpells(d.html, loc, wireOpenTag(d.reg.HTMLOpen(d.idx.pcOpens[openIdx].PcOpen.Type)))) {
		d.phUsed[phIdx] = true
		d.out = append(d.out, d.idx.phs[phIdx])
		return true
	}
	switch {
	case selfClosing:
		if phIdx >= 0 {
			d.phUsed[phIdx] = true
			d.out = append(d.out, d.idx.phs[phIdx])
		} else {
			d.out = append(d.out, Run{Ph: &PlaceholderRun{Type: d.htmlToType[name], Data: tag}})
		}
	case openIdx >= 0:
		d.openUsed[openIdx] = true
		d.out = append(d.out, d.idx.pcOpens[openIdx])
		d.stack = append(d.stack, openElement{open: openIdx})
	default:
		d.out = append(d.out, Run{PcOpen: &PcOpenRun{Type: d.htmlToType[name], Data: tag}})
		d.stack = append(d.stack, openElement{open: -1})
	}
	return false
}

// close reads a closing tag: it closes the innermost open element.
func (d *htmlDecoder) close(tag, name string) {
	if n := len(d.stack); n > 0 {
		top := d.stack[n-1]
		d.stack = d.stack[:n-1]
		switch {
		case top.placeholder:
			return
		case top.open >= 0:
			d.closeOf(top.open, tag)
			return
		}
	}
	if k := nextUnused(d.closeUsed); k >= 0 {
		d.closeUsed[k] = true
		d.out = append(d.out, d.idx.pcCloses[k])
		return
	}
	d.out = append(d.out, Run{PcClose: &PcCloseRun{Type: d.htmlToType[name], Data: tag}})
}

// closeOf writes the closing code of source paired code j: the source's
// closing code with its id, else the next one no tag has read, else one
// made from tag.
func (d *htmlDecoder) closeOf(j int, tag string) {
	open := d.idx.pcOpens[j].PcOpen
	k := -1
	if open.ID != "" {
		k = unusedWithID(d.idx.pcCloses, d.closeUsed, open.ID)
	}
	if k < 0 {
		k = nextUnused(d.closeUsed)
	}
	if k >= 0 {
		d.closeUsed[k] = true
		d.out = append(d.out, d.idx.pcCloses[k])
		return
	}
	if tag == "" {
		name, _ := wireElement(d.reg.HTMLOpen(open.Type))
		tag = "</" + name + ">"
	}
	d.out = append(d.out, Run{PcClose: &PcCloseRun{ID: open.ID, Type: open.Type, Data: tag}})
}

// unusedWithID is the index of the first run of runs with id that used does
// not mark, or -1.
func unusedWithID(runs []Run, used []bool, id string) int {
	for i, r := range runs {
		if !used[i] && r.RunID() == id {
			return i
		}
	}
	return -1
}

// nextUnused is the index of the first false in used, or -1.
func nextUnused(used []bool) int {
	for i, u := range used {
		if !u {
			return i
		}
	}
	return -1
}

// isEmptyPair reports whether the opening tag at open, with the tag at next
// right after it, is an element with no content.
func isEmptyPair(html string, open, next []int) bool {
	opens := html[open[2]:open[3]] == "" && html[open[8]:open[9]] == ""
	return opens && next[0] == open[1] && html[next[2]:next[3]] == "/" &&
		html[next[4]:next[5]] == html[open[4]:open[5]]
}

// emptyPairSpells reports whether the opening tag at open, less any mark, is
// want.
func emptyPairSpells(html string, open []int, want string) bool {
	got := codeMarkRe.ReplaceAllString(html[open[0]:open[1]-1], "")
	return strings.TrimSuffix(want, ">") == strings.TrimRight(got, " ")
}

// htmlLookup holds a source's codes in the order the source has them: its
// opening codes, its closing codes and its placeholders, with the position of
// each placeholder and opening code among both.
type htmlLookup struct {
	pcOpens, pcCloses, phs []Run
	openOrder, phOrder     []int
}

func (l *htmlLookup) add(runs []Run) {
	for _, r := range runs {
		switch {
		case r.PcOpen != nil:
			l.openOrder = append(l.openOrder, len(l.pcOpens)+len(l.phs))
			l.pcOpens = append(l.pcOpens, r)
		case r.PcClose != nil:
			l.pcCloses = append(l.pcCloses, r)
		case r.Ph != nil:
			l.phOrder = append(l.phOrder, len(l.pcOpens)+len(l.phs))
			l.phs = append(l.phs, r)
		case r.Plural != nil:
			for _, form := range r.Plural.Forms {
				l.add(form)
			}
		case r.Select != nil:
			for _, form := range r.Select.Cases {
				l.add(form)
			}
		}
	}
}

// assignSequentialRunIDs walks a Run sequence and assigns sequential
// numeric IDs to runs that lack one. Opening / closing pairs share the
// id of the matching opener (LIFO). Used by ParseRunsSemanticHTML when
// the target HTML produced extra inline codes that have no source
// match. The synthetic ids keep the wire shape well-formed.
func assignSequentialRunIDs(runs []Run) {
	nextID := 1
	allHaveIDs := true
	for _, r := range runs {
		if r.RunID() == "" && (r.Ph != nil || r.PcOpen != nil || r.PcClose != nil) {
			allHaveIDs = false
			break
		}
	}
	if allHaveIDs {
		return
	}

	type stackEntry struct {
		idx int
		id  string
	}
	var stack []stackEntry

	for i := range runs {
		switch {
		case runs[i].PcOpen != nil:
			id := runs[i].PcOpen.ID
			if id == "" {
				id = strconv.Itoa(nextID)
				nextID++
				runs[i].PcOpen.ID = id
			}
			stack = append(stack, stackEntry{i, id})
		case runs[i].PcClose != nil:
			if runs[i].PcClose.ID != "" {
				continue
			}
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				runs[i].PcClose.ID = top.id
			} else {
				runs[i].PcClose.ID = strconv.Itoa(nextID)
				nextID++
			}
		case runs[i].Ph != nil:
			if runs[i].Ph.ID == "" {
				runs[i].Ph.ID = strconv.Itoa(nextID)
				nextID++
			}
		}
	}
}
