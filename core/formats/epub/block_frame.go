package epub

import (
	"encoding/xml"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// blockFrame is a block element read without the HTML reader: the markup the
// skeleton writes on either side of the block's ref, and the block's runs.
type blockFrame struct {
	lead, trail string
	runs        []model.Run
}

// frameItem is one token of a block element's content.
type frameItem struct {
	tok  xml.Token
	data string // the token as skeleton XML
	text string // the text of a CharData token
	pair int    // the matching end or start element, or -1
	// empty marks a start element immediately closed, written as one
	// self-closing tag.
	empty bool
}

// splitBlockFrame reads the tokens of a block element, from its start tag to
// its end tag, into the markup that frames the block and the runs inside it.
// The frame takes the block element's own tags, every element that wraps all
// of the content, an element opened or closed outside the block, and the
// white space at either end. Inside the frame, text is a text run, an element
// closed within the block is a paired code, and any other tag a placeholder,
// each code holding the markup the skeleton would have written. The frame,
// the runs rendered with their text escaped, and the frame again give the
// tokens back in order.
func splitBlockFrame(tokens []xml.Token) blockFrame {
	items := frameItems(tokens)
	var lead, trail []string
	i, j := 0, len(items)-1
peel:
	for i <= j {
		first, last := items[i], items[j]
		switch {
		case isCharData(first.tok) && isSpace(first.text):
			lead = append(lead, first.data)
			i++
		case isCharData(last.tok) && isSpace(last.text):
			trail = append(trail, last.data)
			j--
		case isStart(first.tok) && !first.empty && first.pair < 0:
			lead = append(lead, first.data)
			i++
		case isEnd(last.tok) && last.pair < 0:
			trail = append(trail, last.data)
			j--
		case i < j && isStart(first.tok) && first.pair == j:
			lead, trail = append(lead, first.data), append(trail, last.data)
			i++
			j--
		default:
			break peel
		}
	}
	inner := slices.Clone(items[i:max(i, j+1)])
	if n := len(inner); n > 0 {
		// The white space at the ends of the text belongs to the frame.
		if f := &inner[0]; isCharData(f.tok) {
			t := strings.TrimLeft(f.text, xmlSpace)
			lead = append(lead, xmlEscape(f.text[:len(f.text)-len(t)]))
			f.text = t
		}
		if l := &inner[n-1]; isCharData(l.tok) {
			t := strings.TrimRight(l.text, xmlSpace)
			trail = append(trail, xmlEscape(l.text[len(t):]))
			l.text = t
		}
	}
	slices.Reverse(trail)
	return blockFrame{
		lead:  strings.Join(lead, ""),
		trail: strings.Join(trail, ""),
		runs:  frameRuns(inner),
	}
}

func isSpace(s string) bool { return strings.TrimLeft(s, xmlSpace) == "" }

// frameItems serializes each token, and pairs each end element with the start
// element it closes. A start element its end follows at once is one
// self-closing item.
func frameItems(tokens []xml.Token) []frameItem {
	items := make([]frameItem, 0, len(tokens))
	var open []int
	for _, tok := range tokens {
		it := frameItem{tok: tok, data: xmlTokenString(tok), pair: -1}
		switch t := tok.(type) {
		case xml.CharData:
			it.text = string(t)
		case xml.StartElement:
			open = append(open, len(items))
		case xml.EndElement:
			n := len(open)
			if n == 0 {
				break
			}
			s, _ := items[open[n-1]].tok.(xml.StartElement)
			if s.Name != t.Name {
				break
			}
			start := open[n-1]
			open = open[:n-1]
			if start == len(items)-1 {
				items[start].empty = true
				items[start].data = strings.TrimSuffix(items[start].data, ">") + "/>"
				continue
			}
			items[start].pair, it.pair = len(items), start
		}
		items = append(items, it)
	}
	return items
}

// frameRuns reads the items inside a block's frame as runs.
func frameRuns(items []frameItem) []model.Run {
	pair := make([]int, len(items))
	var open []int
	for k, it := range items {
		pair[k] = -1
		switch t := it.tok.(type) {
		case xml.StartElement:
			if !it.empty {
				open = append(open, k)
			}
		case xml.EndElement:
			if n := len(open); n > 0 && items[open[n-1]].tok.(xml.StartElement).Name == t.Name {
				pair[open[n-1]], pair[k] = k, open[n-1]
				open = open[:n-1]
			}
		}
	}
	var runs []model.Run
	ids := map[int]string{}
	next := 0
	newID := func() string { next++; return strconv.Itoa(next) }
	for k, it := range items {
		switch {
		case isCharData(it.tok):
			if it.text == "" {
				continue
			}
			if n := len(runs); n > 0 && runs[n-1].Text != nil {
				runs[n-1].Text.Text += it.text
				continue
			}
			runs = append(runs, model.TextR(it.text))
		case isStart(it.tok) && pair[k] >= 0:
			id := newID()
			ids[pair[k]] = id
			runs = append(runs, model.Run{PcOpen: &model.PcOpenRun{ID: id, Type: elementType(it.tok), Data: it.data}})
		case isEnd(it.tok) && pair[k] >= 0:
			runs = append(runs, model.Run{PcClose: &model.PcCloseRun{ID: ids[k], Type: elementType(it.tok), Data: it.data}})
		default:
			runs = append(runs, model.Run{Ph: &model.PlaceholderRun{ID: newID(), Type: elementType(it.tok), Data: it.data}})
		}
	}
	return runs
}

// inlineTypes are the run types of the inline elements both XHTML readers
// share.
var inlineTypes = map[string]string{
	"b": "fmt:bold", "strong": "fmt:bold",
	"i": "fmt:italic", "em": "fmt:italic",
	"u":    "fmt:underline",
	"a":    "link:hyperlink",
	"br":   "struct:break",
	"img":  "media:image",
	"code": "fmt:code",
	"sub":  "fmt:subscript", "sup": "fmt:superscript",
}

func elementType(tok xml.Token) string {
	var name string
	switch t := tok.(type) {
	case xml.StartElement:
		name = t.Name.Local
	case xml.EndElement:
		name = t.Name.Local
	}
	if typ, ok := inlineTypes[name]; ok {
		return typ
	}
	return "code:markup"
}

func isStart(tok xml.Token) bool    { _, ok := tok.(xml.StartElement); return ok }
func isEnd(tok xml.Token) bool      { _, ok := tok.(xml.EndElement); return ok }
func isCharData(tok xml.Token) bool { _, ok := tok.(xml.CharData); return ok }
