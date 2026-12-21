package model

import (
	"strconv"
	"strings"
)

// ModelCodes maps the ids a model is shown for a run sequence's inline codes
// back to the codes. RunsPlaceholderText names a code by its own id, with a
// slash marking a placeholder ("1/") or a closing code ("/1"); an id ending in
// a slash reads as XML self-closing syntax, and a model that drops the slash
// turns a placeholder into an opening code. RunsModelText names each code
// with a plain id instead: a letter for its kind and a number, p1 for a
// placeholder, b2 and e2 for the two ends of a paired code, s3 for a
// sub-flow. A code's own id never reaches the model, whatever characters it
// holds.
//
// Text that holds the tag syntax as prose reaches the model escaped
// (EscapeLiteralTags), so the model reads it as text and ParseRuns reads it
// back as the same text, never as a code.
type ModelCodes struct {
	runs map[string]Run    // the model's id to the source's code
	sigs map[string]string // a code's RunCodeSignature to the model's id
	phs  map[string]string // a placeholder's source id to the model's id
}

// RunsModelText renders runs as RunsPlaceholderText does, with each inline
// code named by its plain model id (ModelCodes), and returns the mapping that
// reads a reply back. Like RunsPlaceholderText it draws one branch of a
// plural or select.
func RunsModelText(runs []Run) (string, ModelCodes) {
	m := modelNamer{codes: ModelCodes{runs: map[string]Run{}, sigs: map[string]string{}, phs: map[string]string{}}, ids: map[runLookupKey]string{}, pairs: map[string]int{}}
	var buf strings.Builder
	m.append(&buf, runs)
	m.flush(&buf)
	return buf.String(), m.codes
}

// ParseRuns reads a model's reply to text RunsModelText rendered, as
// ParseRunsPlaceholderText reads one: each tag becomes the source's code its
// model id names, with all of that code's metadata, and the text between
// becomes text runs, with each literal tag the text held unescaped
// (UnescapeLiteralTags). A tag naming an id the model was not shown matches no
// code of the source, so the reply's codes differ from the source's
// (DiffRunCodes).
func (m ModelCodes) ParseRuns(text string, sourceRuns []Run) []Run {
	var out []Run
	appendText := func(s string) {
		if s == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].Text != nil {
			out[n-1].Text.Text += s
			return
		}
		out = append(out, Run{Text: &TextRun{Text: s}})
	}
	last := 0
	for _, loc := range runPlaceholderTagRe.FindAllStringSubmatchIndex(text, -1) {
		appendText(UnescapeLiteralTags(text[last:loc[0]]))
		id := text[loc[2]:loc[3]]
		if r, ok := m.runs[id]; ok {
			out = append(out, r)
		} else {
			out = append(out, Run{PcOpen: &PcOpenRun{ID: unshownModelID + id}})
		}
		last = loc[1]
	}
	appendText(UnescapeLiteralTags(text[last:]))
	return carryNoTranslate(out, sourceRuns)
}

// Tag names a code by its RunCodeSignature as the model was shown it, for a
// message to the model about the codes of its reply (DiffRunCodes). A code
// the model was not shown is named by the id its reply gave.
func (m ModelCodes) Tag(sig string) string {
	if id, ok := m.sigs[sig]; ok {
		return `<x id="` + id + `"/>`
	}
	if _, rest, ok := strings.Cut(sig, unshownModelID); ok {
		return `<x id="` + rest + `"/>`
	}
	return sig
}

// PhTag returns the tag the model was shown for the placeholder whose source
// id is id, so a value elsewhere in the request (an instruction, a term rule)
// can be drawn as the same token. False when the text holds no such
// placeholder.
func (m ModelCodes) PhTag(id string) (string, bool) {
	name, ok := m.phs[id]
	if !ok {
		return "", false
	}
	return `<x id="` + name + `"/>`, true
}

// unshownModelID prefixes an id a reply names that the model was not shown,
// so it matches no code of the source.
const unshownModelID = "\x00unshown:"

type modelNamer struct {
	codes ModelCodes
	ids   map[runLookupKey]string
	pairs map[string]int // a paired code's id to its number
	next  int
	// text is the text since the last tag. It is escaped as a whole when the
	// next tag or the end is written, so a literal tag split across two text
	// runs, or across a plural's branch, is escaped too.
	text strings.Builder
}

// flush writes the text since the last tag to buf, escaped.
func (m *modelNamer) flush(buf *strings.Builder) {
	if m.text.Len() == 0 {
		return
	}
	buf.WriteString(EscapeLiteralTags(m.text.String()))
	m.text.Reset()
}

// name returns the model id of the code of kind with id, numbering it on its
// first appearance. The two ends of a paired code share a number.
func (m *modelNamer) name(r Run, kind RunKind, id string) string {
	key := runLookupKey{id, kind}
	if s, ok := m.ids[key]; ok {
		return s
	}
	var n int
	switch kind {
	case RunKindPcOpen, RunKindPcClose:
		var ok bool
		if n, ok = m.pairs[id]; !ok {
			m.next++
			n = m.next
			m.pairs[id] = n
		}
	case RunKindPh, RunKindSub, RunKindText, RunKindPlural, RunKindSelect:
		// A placeholder or sub-block is numbered alone. Text, plural and
		// select are not codes and are never named.
		m.next++
		n = m.next
	}
	prefix := map[RunKind]string{RunKindPh: "p", RunKindPcOpen: "b", RunKindPcClose: "e", RunKindSub: "s"}[kind]
	s := prefix + strconv.Itoa(n)
	m.ids[key] = s
	m.codes.runs[s] = r
	return s
}

func (m *modelNamer) tag(buf *strings.Builder, r Run, kind RunKind, id string) {
	name := m.name(r, kind, id)
	if sig, ok := RunCodeSignature(r); ok {
		if _, seen := m.codes.sigs[sig]; !seen {
			m.codes.sigs[sig] = name
		}
	}
	if kind == RunKindPh {
		if _, seen := m.codes.phs[id]; !seen {
			m.codes.phs[id] = name
		}
	}
	m.flush(buf)
	buf.WriteString(`<x id="`)
	buf.WriteString(name)
	buf.WriteString(`"/>`)
}

func (m *modelNamer) append(buf *strings.Builder, runs []Run) {
	for _, r := range runs {
		switch {
		case r.Text != nil:
			m.text.WriteString(r.Text.Text)
		case r.Ph != nil:
			m.tag(buf, r, RunKindPh, r.Ph.ID)
		case r.PcOpen != nil:
			m.tag(buf, r, RunKindPcOpen, r.PcOpen.ID)
		case r.PcClose != nil:
			m.tag(buf, r, RunKindPcClose, r.PcClose.ID)
		case r.Sub != nil:
			m.tag(buf, r, RunKindSub, r.Sub.ID)
		case r.Plural != nil:
			m.append(buf, pluralBranch(r.Plural))
		case r.Select != nil:
			m.append(buf, selectBranch(r.Select))
		}
	}
}
