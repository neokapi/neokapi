package html

import (
	"bytes"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/neokapi/neokapi/core/safeio"
)

// checkDepth returns an error when the elements of content are nested deeper
// than safeio.DefaultMaxDepth. name is the document, for the message.
//
// The rules of HTML decide what an open element holds: `<li>` ends the item
// before it, and many end tags may be left out. The parser knows these rules
// and refuses the same depth, so it gives the answer, and it is asked only when
// the tags alone leave a doubt.
func checkDepth(content []byte, name string) error {
	if !mayNestDeep(content) {
		return nil
	}
	if _, err := html.Parse(bytes.NewReader(content)); err != nil {
		return safeio.TooDeep(safeio.DefaultMaxDepth, name)
	}
	return nil
}

// mayNestDeep reports whether more than safeio.DefaultMaxDepth elements can be
// open at once. An end tag closes an element only when it is the last one
// opened, so the count is never too low.
func mayNestDeep(content []byte) bool {
	if bytes.Count(content, []byte("<")) <= safeio.DefaultMaxDepth {
		return false
	}
	type element struct {
		a    atom.Atom
		name string // for an element with no atom
	}
	var open []element
	z := html.NewTokenizer(bytes.NewReader(content))
	for len(open) <= safeio.DefaultMaxDepth {
		tt := z.Next()
		if tt == html.ErrorToken {
			return false
		}
		if tt != html.StartTagToken && tt != html.EndTagToken {
			continue
		}
		tag, _ := z.TagName()
		e := element{a: atom.Lookup(tag)}
		if e.a == 0 {
			e.name = string(tag)
		}
		switch last := len(open) - 1; {
		case tt == html.StartTagToken && !selfClosingElements[e.a]:
			open = append(open, e)
		case tt == html.EndTagToken && last >= 0 && open[last] == e:
			open = open[:last]
		}
	}
	return true
}
