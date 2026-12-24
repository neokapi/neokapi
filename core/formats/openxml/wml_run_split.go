// Run splits for an edited WordprocessingML paragraph: the reader reads
// adjacent runs with the same properties as one text run, so the writer
// renders them as one <w:r>. When an edit changes the text of such a run, the
// source runs the edit leaves alone keep their bytes, and the edited text is
// written into the source run that held it.

package openxml

import (
	"encoding/xml"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/xmlesc"
)

// wmlTextRun is a run whose only content is its properties and one <w:t>.
// tStart and tEnd bound the <w:t> content, and openStart its start tag, in the
// run's bytes.
type wmlTextRun struct {
	text                    string
	openStart, tStart, tEnd int
}

// parseWMLTextRun reads run, the bytes of one <w:r>, as a wmlTextRun. It
// reports false for a run holding anything besides <w:rPr> and one non-empty
// <w:t> element, such as a break, a tab or a second <w:t>.
func parseWMLTextRun(run string) (wmlTextRun, bool) {
	d := newRawDecoderString(run)
	var out wmlTextRun
	var text strings.Builder
	depth, seen := 0, false
	for {
		tok, err := d.Token()
		if err != nil {
			if depth != 0 || !seen {
				return wmlTextRun{}, false
			}
			out.text = text.String()
			return out, true
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch {
			case depth == 1:
				if t.Name.Local != "r" {
					return wmlTextRun{}, false
				}
			case depth == 2 && t.Name.Local == "rPr":
				if err := skipElement(d); err != nil {
					return wmlTextRun{}, false
				}
				depth--
			case depth == 2 && t.Name.Local == "t" && !seen:
				raw := d.Raw()
				if len(raw) >= 2 && raw[len(raw)-2] == '/' {
					return wmlTextRun{}, false
				}
				seen = true
				out.openStart, out.tStart = int(d.Offset()), int(d.EndOffset())
			default:
				return wmlTextRun{}, false
			}
		case xml.CharData:
			if depth == 2 && seen && out.tEnd == 0 {
				text.Write(t)
			}
		case xml.EndElement:
			if depth == 2 && t.Name.Local == "t" {
				out.tEnd = int(d.Offset())
			}
			depth--
		}
	}
}

// replaySplitRuns is replayUnchangedChildren for a paragraph whose rendering
// joined source runs: rendered and sourceRendered align one to one, and each
// of their children stands for one or more consecutive children of span. A
// text run that stands for several source runs is matched to them by its
// text. Where it rendered as from the source, the source runs go back as
// written. Where only its text changed, the text that changed is written into
// the source run that held it, and the others go back as written, unless the
// source runs differ in what they switch off (switchOffAlike). It reports false
// when the children do not align.
func replaySplitRuns(rendered, sourceRendered string, span []byte, src []wmlChild) (string, bool) {
	const open, close = "<w:p>", "</w:p>"
	got, ok := wmlParagraphChildren([]byte(open + rendered + close))
	if !ok || len(got) == 0 {
		return "", false
	}
	want, ok := wmlParagraphChildren([]byte(open + sourceRendered + close))
	if !ok || len(want) != len(got) || len(src) <= len(want) {
		return "", false
	}
	child := func(s string, c wmlChild) string { return s[c.start-len(open) : c.end-len(open)] }

	var out strings.Builder
	prev, j := 0, 0
	for i := range got {
		if got[i].name != want[i].name || j >= len(src) {
			return "", false
		}
		gotChild, wantChild := child(rendered, got[i]), child(sourceRendered, want[i])
		group, runs, ok := sourceGroup(wantChild, want[i].name, span, src[j:])
		if !ok {
			return "", false
		}
		gs := got[i].start - len(open)
		if gs < prev {
			return "", false
		}
		out.WriteString(rendered[prev:gs])
		first, last := src[j], src[j+len(group)-1]
		switch {
		case gotChild == wantChild && src[j].name == want[i].name:
			out.Write(span[first.start:last.end])
		case len(group) > 1 && switchOffAlike(span, group):
			edited, ok := editSourceRuns(gotChild, wantChild, span, group, runs)
			if !ok {
				edited = gotChild
			}
			out.WriteString(edited)
		default:
			out.WriteString(gotChild)
		}
		prev = got[i].end - len(open)
		j += len(group)
	}
	if j != len(src) {
		return "", false
	}
	out.WriteString(rendered[prev:])
	return out.String(), true
}

// sourceGroup returns the children at the start of src that the rendered
// child wantChild stands for: one child, or, for a text run, the source text
// runs whose texts join to its text. runs holds each one's text run.
func sourceGroup(wantChild, name string, span []byte, src []wmlChild) ([]wmlChild, []wmlTextRun, bool) {
	whole, ok := parseWMLTextRun(wantChild)
	if name != "r" || !ok {
		return src[:1], nil, true
	}
	var runs []wmlTextRun
	var joined strings.Builder
	for k, c := range src {
		r, ok := parseWMLTextRun(string(span[c.start:c.end]))
		if c.name != "r" || !ok {
			if k == 0 {
				return src[:1], nil, true
			}
			return nil, nil, false
		}
		joined.WriteString(r.text)
		runs = append(runs, r)
		if !strings.HasPrefix(whole.text, joined.String()) {
			if k == 0 {
				return src[:1], nil, true
			}
			return nil, nil, false
		}
		if joined.Len() == len(whole.text) {
			return src[:k+1], runs, true
		}
	}
	return nil, nil, false
}

// switchOffAlike reports whether the source runs of one text switch off the same
// properties, such as the bold of a heading. When they do not, a letter that the
// source and its translation happen to share would look different from the rest
// of its word.
func switchOffAlike(span []byte, group []wmlChild) bool {
	var first []string
	for k, c := range group {
		var names []string
		run := string(span[c.start:c.end])
		if i, j := strings.Index(run, "<w:rPr>"), strings.Index(run, "</w:rPr>"); i >= 0 && j > i {
			props, err := parseRunPropsFromRaw(run[i:j+len("</w:rPr>")], true, false)
			if err != nil {
				return false
			}
			for _, p := range props.rPrOff {
				names = append(names, p.name)
			}
			slices.Sort(names)
		}
		if k > 0 && !slices.Equal(first, names) {
			return false
		}
		first = names
	}
	return true
}

// editSourceRuns writes the text edit that turned wantChild into gotChild into
// the source runs group. Each source run keeps its bytes unless the edit
// reaches its text. A run the edit leaves empty is left out. It reports false
// unless the two renderings differ only in their text.
func editSourceRuns(gotChild, wantChild string, span []byte, group []wmlChild, runs []wmlTextRun) (string, bool) {
	g, ok := parseWMLTextRun(gotChild)
	if !ok {
		return "", false
	}
	w, ok := parseWMLTextRun(wantChild)
	if !ok || gotChild[:g.openStart] != wantChild[:w.openStart] || gotChild[g.tEnd:] != wantChild[w.tEnd:] {
		return "", false
	}
	old, next := w.text, g.text
	p := 0
	for p < len(old) && p < len(next) && old[p] == next[p] {
		p++
	}
	for p > 0 && p < len(old) && !utf8.RuneStart(old[p]) {
		p--
	}
	s := 0
	for s < len(old)-p && s < len(next)-p && old[len(old)-1-s] == next[len(next)-1-s] {
		s++
	}
	for s > 0 && !utf8.RuneStart(old[len(old)-s]) {
		s--
	}
	cutStart, cutEnd, insert := p, len(old)-s, next[p:len(next)-s]

	// The inserted text goes into the run the cut starts in, or the last run
	// when the cut starts at the end of the text.
	owner, at := len(group)-1, 0
	for k, r := range runs {
		if cutStart < at+len(r.text) {
			owner = k
			break
		}
		at += len(r.text)
	}

	var out strings.Builder
	at = 0
	for k, c := range group {
		r := runs[k]
		from, to := at, at+len(r.text)
		at = to
		if k > 0 {
			out.Write(span[group[k-1].end:c.start])
		}
		text := old[from:clamp(cutStart, from, to)]
		if k == owner {
			text += insert
		}
		text += old[clamp(cutEnd, from, to):to]
		switch {
		case text == r.text:
			out.Write(span[c.start:c.end])
		case text != "":
			out.WriteString(withRunText(string(span[c.start:c.end]), r, text))
		}
	}
	return out.String(), true
}

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }

// withRunText returns run, a source text run, with its <w:t> content replaced
// by text, adding xml:space="preserve" when text needs it.
func withRunText(run string, r wmlTextRun, text string) string {
	openTag := run[r.openStart:r.tStart]
	if strings.ContainsAny(text[:1], xmlWhitespace) || strings.ContainsAny(text[len(text)-1:], xmlWhitespace) {
		if !strings.Contains(openTag, "xml:space") {
			name := strings.TrimPrefix(openTag, "<")
			if i := strings.IndexAny(name, " \t\r\n>"); i >= 0 {
				name = name[:i]
			}
			openTag = "<" + name + ` xml:space="preserve">`
		}
	}
	return run[:r.openStart] + openTag + xmlesc.Text(text) + run[r.tEnd:]
}
