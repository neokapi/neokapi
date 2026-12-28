package odf

import (
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// White space in a paragraph (OpenDocument 1.3 part 3, section 6.1). The
// paragraph's own character data keeps single spaces only: a program that
// opens the file reads a tab character, a line break or several spaces there
// as one space, and nothing at the start of the paragraph. A tab, a line break
// and each further space are elements: <text:tab/>, <text:line-break/> and
// <text:s/>. Text that is no paragraph content (an attribute, a metadata
// value, a field) takes no such element.

// lineBreakType is the type of the code the reader gives <text:line-break/>.
const lineBreakType = "lb"

// textLevel is how the character data of an open element counts.
type textLevel struct {
	// inline: the text is part of the paragraph around the element.
	inline bool
	// flow: the text is paragraph content, in which white space is markup.
	flow bool
	// afterSpace: a space here would follow another one, or the paragraph
	// starts here.
	afterSpace bool
	// filled: the element has content.
	filled bool
}

// paragraphText follows the elements open in a block while its text is read
// or written. Both ends use it, so the writer leaves as character data only
// the spaces the reader keeps.
type paragraphText struct {
	levels []textLevel
	// asWritten: the program that reads the file keeps the white space of the
	// character data as it is.
	asWritten bool
	// quotes are the quotation marks to write as they are, in place of their
	// character reference.
	quotes string
}

// newParagraphText starts at the content of a block's element, which is a
// paragraph or a heading when flow is set.
func newParagraphText(flow bool) *paragraphText {
	return &paragraphText{levels: []textLevel{{flow: flow, afterSpace: true}}}
}

func (p *paragraphText) top() *textLevel { return &p.levels[len(p.levels)-1] }

// open enters the inline element a paired code of type codeType stands for.
func (p *paragraphText) open(codeType string) {
	p.top().filled = true
	level := textLevel{afterSpace: p.top().afterSpace}
	switch codeType {
	case TypeBold, TypeHyperlink, "x-meta", "x-meta-field", "x-ruby-base":
		level.flow, level.inline = true, true
	case "x-p", "x-h":
		level.flow, level.afterSpace = true, true
	}
	p.levels = append(p.levels, level)
}

// close leaves the innermost inline element and returns its level.
func (p *paragraphText) close() textLevel {
	closed := *p.top()
	if len(p.levels) == 1 {
		return closed
	}
	p.levels = p.levels[:len(p.levels)-1]
	if closed.inline {
		p.top().afterSpace = closed.afterSpace
	}
	return closed
}

// visible notes content after which a space counts: a tab, a line break, a
// field.
func (p *paragraphText) visible() {
	p.top().filled = true
	p.top().afterSpace = false
}

// isXMLSpace reports whether c is white space the paragraph's character data
// does not keep as it is.
func isXMLSpace(c rune) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// read returns the text that the character data s stands for.
func (p *paragraphText) read(s string) string {
	top := p.top()
	if s != "" {
		top.filled = true
	}
	if !top.flow || p.asWritten {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	for _, c := range s {
		switch {
		case !isXMLSpace(c):
			top.afterSpace = false
			out.WriteRune(c)
		case !top.afterSpace:
			top.afterSpace = true
			out.WriteByte(' ')
		}
	}
	return out.String()
}

// write writes the text s as XML, with prefix before the name of each element
// it adds.
func (p *paragraphText) write(out *strings.Builder, prefix, s string) {
	top := p.top()
	if !top.flow {
		out.WriteString(odfEscapeText(s, p.quotes))
		return
	}
	for s != "" {
		n := strings.IndexFunc(s, isXMLSpace)
		if n < 0 {
			n = len(s)
		}
		if n > 0 {
			out.WriteString(odfEscapeText(s[:n], p.quotes))
			top.afterSpace = false
			s = s[n:]
			continue
		}
		switch s[0] {
		case ' ':
			rest := strings.TrimLeft(s, " ")
			spaces := len(s) - len(rest)
			s = rest
			if !top.afterSpace {
				out.WriteByte(' ')
				spaces--
			}
			writeSpaces(out, prefix, spaces)
			top.afterSpace = true
		case '\t':
			out.WriteString("<" + prefix + "tab/>")
			top.afterSpace = false
			s = s[1:]
		default:
			out.WriteString("<" + prefix + "line-break/>")
			top.afterSpace = false
			s = afterLineBreak(s)
		}
	}
}

// writeSpaces writes n spaces as one <text:s/> element.
func writeSpaces(out *strings.Builder, prefix string, n int) {
	if n == 0 {
		return
	}
	out.WriteString("<" + prefix + "s")
	if n > 1 {
		out.WriteString(` ` + prefix + `c="` + strconv.Itoa(n) + `"`)
	}
	out.WriteString("/>")
}

// afterLineBreak returns s, which starts with a line break, without it. A
// carriage return and the line feed after it are one line break.
func afterLineBreak(s string) string {
	if rest, ok := strings.CutPrefix(s, "\r\n"); ok {
		return rest
	}
	return s[1:]
}

// paragraphPrefix returns the namespace prefix of the paragraph or heading
// that the start tag tag opens, with its colon, and whether it opens one.
func paragraphPrefix(tag []byte) (prefix string, ok bool) {
	name := strings.TrimPrefix(string(tag), "<")
	if end := strings.IndexAny(name, " \t\r\n/>"); end >= 0 {
		name = name[:end]
	}
	local := name[strings.LastIndexByte(name, ':')+1:]
	return strings.TrimSuffix(name, local), isParagraph(local)
}

// isParagraph reports whether the element with the local name local is a
// paragraph or a heading.
func isParagraph(local string) bool { return local == "p" || local == "h" }

var _ format.ContentKeeper = (*Writer)(nil)

// KeptRuns implements format.ContentKeeper. A paragraph keeps a line break as
// an element, which the reader gives as a code. So a line break in the text
// comes back as that code, and the codes after it are numbered from there.
func (w *Writer) KeptRuns(b *model.Block, runs []model.Run) []model.Run {
	if b == nil || !isParagraph(b.Properties["element"]) || b.Properties["attribute"] != "" ||
		model.HasStructuredRuns(runs) {
		return runs
	}
	text := newParagraphText(true)
	var out []model.Run
	broken := false
	for _, r := range runs {
		switch {
		case r.PcOpen != nil:
			text.open(r.PcOpen.Type)
		case r.PcClose != nil:
			text.close()
		case r.Text != nil && text.top().flow && strings.ContainsAny(r.Text.Text, "\r\n"):
			broken = true
			out = append(out, breakLines(*r.Text)...)
			continue
		}
		out = append(out, r)
	}
	if !broken {
		return runs
	}
	return numberCodes(out)
}

// breakLines splits t at its line breaks, with a code for each.
func breakLines(t model.TextRun) []model.Run {
	var out []model.Run
	add := func(s string) {
		if s != "" {
			part := t
			part.Text = s
			out = append(out, model.Run{Text: &part})
		}
	}
	rest := t.Text
	for {
		at := strings.IndexAny(rest, "\r\n")
		if at < 0 {
			add(rest)
			return out
		}
		add(rest[:at])
		out = append(out, model.Run{Ph: &model.PlaceholderRun{Type: lineBreakType, Data: "<text:line-break/>"}})
		rest = afterLineBreak(rest[at:])
	}
}

// numberCodes gives the codes of runs the ids the reader gives them, in
// order. runs itself holds copies of the codes it changes.
func numberCodes(runs []model.Run) []model.Run {
	n := 0
	var open []string
	next := func() string { n++; return codeID(n) }
	for i, r := range runs {
		switch {
		case r.Ph != nil:
			ph := *r.Ph
			ph.ID = next()
			runs[i].Ph = &ph
		case r.PcOpen != nil:
			pc := *r.PcOpen
			pc.ID = next()
			open = append(open, pc.ID)
			runs[i].PcOpen = &pc
		case r.PcClose != nil && len(open) > 0:
			pc := *r.PcClose
			pc.ID = open[len(open)-1]
			open = slices.Delete(open, len(open)-1, len(open))
			runs[i].PcClose = &pc
		}
	}
	return runs
}

// codeID is the id of the n-th inline code of a block.
func codeID(n int) string { return "s" + strconv.Itoa(n) }
