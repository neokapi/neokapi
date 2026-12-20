package xliff

import (
	"encoding/xml"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// parseNativeContent walks the inner XML of a <source>/<target>/
// <seg-source> body and builds the xliff-native IR. Unknown elements
// are dropped (their text content is kept), as okapi's reader drops
// them. Each element keeps its tags as read and each text node
// its bytes as read (Spelling, Text.Raw), so an edited body keeps the
// spelling of what the edit did not change.
func parseNativeContent(innerXML string) *NativeContent {
	if innerXML == "" {
		return &NativeContent{}
	}
	wrapped := "<root>" + innerXML + "</root>"
	p := &nativeParser{dec: xml.NewDecoder(strings.NewReader(wrapped)), src: wrapped}
	p.dec.Strict = false

	// Skip the root start.
	for {
		tok, err := p.dec.Token()
		if err != nil {
			return &NativeContent{}
		}
		if _, ok := tok.(xml.StartElement); ok {
			break
		}
	}
	inls := p.parseInlines()
	return &NativeContent{Inlines: inls}
}

// nativeParser reads one body. src is the decoder's input, so the decoder's
// offsets slice the bytes of each token from it.
type nativeParser struct {
	dec *xml.Decoder
	src string
	// start is the offset of the last token read.
	start int
}

// token returns the next token and records where it starts.
func (p *nativeParser) token() (xml.Token, error) {
	p.start = int(p.dec.InputOffset())
	return p.dec.Token()
}

// read returns the bytes of the last token read.
func (p *nativeParser) read() string {
	end := int(p.dec.InputOffset())
	if p.start < 0 || end < p.start || end > len(p.src) {
		return ""
	}
	return p.src[p.start:end]
}

// parseInlines reads tokens until the end element of the element being
// read. It coalesces consecutive CharData into a single Text node, whose
// Raw is the bytes from its first character data to its last when they
// decode to its content.
func (p *nativeParser) parseInlines() []Inline {
	var out []Inline
	var buf strings.Builder
	rawStart, rawEnd := -1, -1
	spelled := true
	flush := func() {
		if buf.Len() > 0 {
			text := &Text{Content: buf.String()}
			if spelled && rawStart >= 0 {
				if raw := p.src[rawStart:rawEnd]; decodesTo(raw, text.Content) {
					text.Raw = raw
				}
			}
			out = append(out, Inline{Text: text})
			buf.Reset()
		}
		rawStart, rawEnd, spelled = -1, -1, true
	}
	for {
		tok, err := p.token()
		if err != nil {
			flush()
			return out
		}
		switch t := tok.(type) {
		case xml.CharData:
			if rawStart < 0 {
				rawStart = p.start
			}
			rawEnd = int(p.dec.InputOffset())
			buf.Write(t)
		case xml.StartElement:
			flush()
			if in, ok := p.startElementToInline(t); ok {
				out = append(out, in)
			} else {
				// Unknown element: drop the wrapper, keep the text. The
				// text keeps no spelling: its bytes hold the wrapper.
				inner := p.parseInlines()
				for _, child := range inner {
					if child.Text != nil {
						buf.WriteString(child.Text.Content)
					}
				}
				spelled = false
				flush()
			}
		case xml.EndElement:
			flush()
			return out
		}
	}
}

// startElementToInline converts a recognized xliff inline start tag to
// an Inline node. For container elements (g, bpt, ept, ph, it, mrk,
// sub), it recursively parses children. Returns false for unknown tags
// so the caller can decide how to handle them.
//
// Attrs are copied verbatim (preserving order and namespace prefix) so
// the writer round-trips every attribute, including custom-namespace
// ones like cms:translate that the well-known semantic fields don't
// surface.
func (p *nativeParser) startElementToInline(t xml.StartElement) (Inline, bool) {
	attrs := copyAttrs(t.Attr)
	open := p.read()
	switch t.Name.Local {
	case "g":
		g := &G{Attrs: attrs}
		g.Children = p.parseInlines()
		g.Tag = Spelling{Open: open, Close: p.read()}
		return Inline{G: g}, true

	case "x":
		// Self-closing or empty: drain any end token.
		return Inline{X: &X{Attrs: attrs, Tag: p.drainToEnd(open)}}, true

	case "bx":
		return Inline{Bx: &Bx{Attrs: attrs, Tag: p.drainToEnd(open)}}, true

	case "ex":
		return Inline{Ex: &Ex{Attrs: attrs, Tag: p.drainToEnd(open)}}, true

	case "bpt":
		bpt := &Bpt{Attrs: attrs}
		bpt.Inner = p.parseInlines()
		bpt.Tag = Spelling{Open: open, Close: p.read()}
		return Inline{Bpt: bpt}, true

	case "ept":
		ept := &Ept{Attrs: attrs}
		ept.Inner = p.parseInlines()
		ept.Tag = Spelling{Open: open, Close: p.read()}
		return Inline{Ept: ept}, true

	case "ph":
		ph := &Ph{Attrs: attrs}
		ph.Inner = p.parseInlines()
		ph.Tag = Spelling{Open: open, Close: p.read()}
		return Inline{Ph: ph}, true

	case "it":
		it := &It{Attrs: attrs}
		it.Inner = p.parseInlines()
		it.Tag = Spelling{Open: open, Close: p.read()}
		return Inline{It: it}, true

	case "mrk":
		mrk := &Mrk{Attrs: attrs}
		mrk.Children = p.parseInlines()
		mrk.Tag = Spelling{Open: open, Close: p.read()}
		return Inline{Mrk: mrk}, true

	case "sub":
		sub := &Sub{Attrs: attrs}
		sub.Children = p.parseInlines()
		sub.Tag = Spelling{Open: open, Close: p.read()}
		return Inline{Sub: sub}, true
	}
	return Inline{}, false
}

// drainToEnd consumes tokens until the EndElement that closes the
// just-opened element. encoding/xml emits an end token for self-closing
// elements too, so this handles both `<x/>` and `<x></x>` forms. It
// returns the element's tags as read when the element held nothing, and
// no spelling otherwise: the writer writes such an element empty.
func (p *nativeParser) drainToEnd(open string) Spelling {
	depth := 1
	empty := true
	for depth > 0 {
		tok, err := p.token()
		if err != nil {
			return Spelling{}
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
			empty = false
		case xml.EndElement:
			depth--
		default:
			empty = false
		}
	}
	if !empty {
		return Spelling{}
	}
	return Spelling{Open: open, Close: p.read()}
}

// copyAttrs converts encoding/xml's attribute slice into our
// namespace-aware Attr slice, preserving source order.
func copyAttrs(in []xml.Attr) []Attr {
	if len(in) == 0 {
		return nil
	}
	out := make([]Attr, len(in))
	for i, a := range in {
		out[i] = Attr{Space: a.Name.Space, Local: a.Name.Local, Value: a.Value}
	}
	return out
}

// nativeToRuns downconverts a native xliff inline tree to the generic
// model.Run sequence consumed by tools that don't speak xliff. It
// produces byte-identical output to parseInlineContent walking the same
// source XML. It reuses the already-parsed *NativeContent, so each
// <source>/<target>/<seg-source> body is decoded once and no second
// xml.Decoder runs per segment to build the generic Runs.
//
// The mapping is the same lossy one parseInlineContent applied. <g>/<mrk>
// become a PcOpen…PcClose pair. Paired bpt/ept and singleton ph/x/it map
// to a single inline-code run carrying the recovered native code Data and
// equiv-text. Translatable <sub> sub-flow text rides through as trailing
// Text runs (one per sub Text node, in tree order).
func nativeToRuns(nc *NativeContent) []model.Run {
	if nc == nil || len(nc.Inlines) == 0 {
		return nil
	}
	var runs []model.Run
	var textBuf strings.Builder
	flushText := func() {
		if textBuf.Len() == 0 {
			return
		}
		runs = append(runs, model.Run{Text: &model.TextRun{Text: textBuf.String()}})
		textBuf.Reset()
	}
	appendInlines(&runs, &textBuf, flushText, nc.Inlines)
	flushText()
	return runs
}

// appendInlines walks one level of the inline tree, emitting runs that
// mirror parseInlineContent. textBuf coalesces adjacent text exactly as
// the streaming parser did; flushText drains it at every element
// boundary.
func appendInlines(runs *[]model.Run, textBuf *strings.Builder, flushText func(), inls []Inline) {
	for i := range inls {
		in := &inls[i]
		switch {
		case in.Text != nil:
			textBuf.WriteString(in.Text.Content)

		case in.Bpt != nil:
			data, subs := codeDataAndSubs(in.Bpt.Inner)
			flushText()
			*runs = append(*runs, model.Run{PcOpen: &model.PcOpenRun{
				ID: AttrLookup(in.Bpt.Attrs, "id"), Type: ctypeToSpanType(AttrLookup(in.Bpt.Attrs, "ctype")),
				Data: data, Equiv: AttrLookup(in.Bpt.Attrs, "equiv-text"),
			}})
			appendSubTexts(runs, subs)

		case in.Ept != nil:
			data, subs := codeDataAndSubs(in.Ept.Inner)
			flushText()
			*runs = append(*runs, model.Run{PcClose: &model.PcCloseRun{
				ID: AttrLookup(in.Ept.Attrs, "id"), Type: ctypeToSpanType(AttrLookup(in.Ept.Attrs, "ctype")),
				Data: data, Equiv: AttrLookup(in.Ept.Attrs, "equiv-text"),
			}})
			appendSubTexts(runs, subs)

		case in.Ph != nil:
			data, subs := codeDataAndSubs(in.Ph.Inner)
			flushText()
			*runs = append(*runs, model.Run{Ph: &model.PlaceholderRun{
				ID: AttrLookup(in.Ph.Attrs, "id"), Type: ctypeToSpanType(AttrLookup(in.Ph.Attrs, "ctype")),
				Data: data, Equiv: AttrLookup(in.Ph.Attrs, "equiv-text"),
			}})
			appendSubTexts(runs, subs)

		case in.X != nil && AttrLookup(in.X.Attrs, "xid") != "":
			// An <x> with an xid references the unit holding a sub-flow.
			flushText()
			*runs = append(*runs, model.Run{Sub: &model.SubRun{
				ID: AttrLookup(in.X.Attrs, "id"), Ref: AttrLookup(in.X.Attrs, "xid"),
				Equiv: AttrLookup(in.X.Attrs, "equiv-text"),
			}})

		case in.X != nil:
			flushText()
			*runs = append(*runs, model.Run{Ph: &model.PlaceholderRun{
				ID: AttrLookup(in.X.Attrs, "id"), Type: ctypeToSpanType(AttrLookup(in.X.Attrs, "ctype")),
				Equiv: AttrLookup(in.X.Attrs, "equiv-text"),
			}})

		case in.Bx != nil:
			flushText()
			*runs = append(*runs, model.Run{PcOpen: &model.PcOpenRun{
				ID: AttrLookup(in.Bx.Attrs, "id"), Type: ctypeToSpanType(AttrLookup(in.Bx.Attrs, "ctype")),
				Equiv: AttrLookup(in.Bx.Attrs, "equiv-text"),
			}})

		case in.Ex != nil:
			flushText()
			*runs = append(*runs, model.Run{PcClose: &model.PcCloseRun{
				ID: AttrLookup(in.Ex.Attrs, "id"), Type: ctypeToSpanType(AttrLookup(in.Ex.Attrs, "ctype")),
				Equiv: AttrLookup(in.Ex.Attrs, "equiv-text"),
			}})

		case in.G != nil:
			id := AttrLookup(in.G.Attrs, "id")
			flushText()
			*runs = append(*runs, model.Run{PcOpen: &model.PcOpenRun{
				ID: id, Type: ctypeToSpanType(AttrLookup(in.G.Attrs, "ctype")),
				Equiv: AttrLookup(in.G.Attrs, "equiv-text"),
			}})
			appendInlines(runs, textBuf, flushText, in.G.Children)
			flushText()
			*runs = append(*runs, model.Run{PcClose: &model.PcCloseRun{ID: id}})

		case in.It != nil:
			data, subs := codeDataAndSubs(in.It.Inner)
			flushText()
			typ := ctypeToSpanType(AttrLookup(in.It.Attrs, "ctype"))
			equiv := AttrLookup(in.It.Attrs, "equiv-text")
			id := AttrLookup(in.It.Attrs, "id")
			switch AttrLookup(in.It.Attrs, "pos") {
			case "open":
				*runs = append(*runs, model.Run{PcOpen: &model.PcOpenRun{ID: id, Type: typ, Data: data, Equiv: equiv}})
			case "close":
				*runs = append(*runs, model.Run{PcClose: &model.PcCloseRun{ID: id, Type: typ, Data: data, Equiv: equiv}})
			default:
				*runs = append(*runs, model.Run{Ph: &model.PlaceholderRun{ID: id, Type: typ, Data: data, Equiv: equiv}})
			}
			appendSubTexts(runs, subs)

		case in.Mrk != nil:
			mid := AttrLookup(in.Mrk.Attrs, "mid")
			mtype := AttrLookup(in.Mrk.Attrs, "mtype")
			flushText()
			*runs = append(*runs, model.Run{PcOpen: &model.PcOpenRun{ID: mid, Type: "xliff:mrk:" + mtype}})
			appendInlines(runs, textBuf, flushText, in.Mrk.Children)
			flushText()
			*runs = append(*runs, model.Run{PcClose: &model.PcCloseRun{ID: mid, Type: "xliff:mrk"}})

		case in.Sub != nil:
			// A top-level <sub> contributes no run in parseInlineContent
			// (its content is consumed by readElementText and discarded);
			// nested <sub> text is surfaced through the parent code's
			// subTexts instead. Drop it here too.
		}
	}
}

// appendSubTexts emits one trailing Text run per recovered <sub> text
// fragment, mirroring parseInlineContent's per-sub-flow text emission.
func appendSubTexts(runs *[]model.Run, subs []string) {
	for _, s := range subs {
		*runs = append(*runs, model.Run{Text: &model.TextRun{Text: s}})
	}
}

// codeDataAndSubs recovers, from an inline code's Inner tree, the same
// (data, subTexts) pair readInlineCodeContent produced from the raw
// token stream:
//
//   - data is the concatenation of every text node anywhere inside the
//     code (tags dropped), the "native code" payload.
//   - subTexts is one entry per text node that sits directly inside a
//     <sub> sub-flow and not inside a further nested code element, in
//     tree order. Each such text node is a separate entry (the streaming
//     parser flushed at sub / nested-code boundaries; the IR already
//     coalesced adjacent CharData into one Text node, so one Text node
//     maps to one entry).
func codeDataAndSubs(inner []Inline) (string, []string) {
	var data strings.Builder
	var subs []string
	collectCodeData(&data, &subs, inner, false)
	return data.String(), subs
}

func collectCodeData(data *strings.Builder, subs *[]string, inls []Inline, inSub bool) {
	for i := range inls {
		in := &inls[i]
		switch {
		case in.Text != nil:
			data.WriteString(in.Text.Content)
			if inSub {
				*subs = append(*subs, in.Text.Content)
			}
		case in.G != nil:
			collectCodeData(data, subs, in.G.Children, inSub)
		case in.Mrk != nil:
			collectCodeData(data, subs, in.Mrk.Children, inSub)
		case in.Bpt != nil:
			collectCodeData(data, subs, in.Bpt.Inner, false)
		case in.Ept != nil:
			collectCodeData(data, subs, in.Ept.Inner, false)
		case in.Ph != nil:
			collectCodeData(data, subs, in.Ph.Inner, false)
		case in.It != nil:
			collectCodeData(data, subs, in.It.Inner, false)
		case in.Sub != nil:
			collectCodeData(data, subs, in.Sub.Children, true)
		}
	}
}
