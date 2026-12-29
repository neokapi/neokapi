package html

import (
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html/atom"

	"github.com/neokapi/neokapi/core/model"
)

// pageLists follows the open lists of a page and counts their items (HTML §4.4.8,
// "The li element"). The numbers are the ones of the attributes. A page can change
// them in its styles, which are not read here.
type pageLists []pageList

type pageList struct {
	element atom.Atom
	numbers model.ListNumbering
	// next is the number of the next item. It is known for a numbered list only,
	// and not for a reversed one that sets no first number.
	next  int
	known bool
	step  int
	// item says that an item is open and no block of it was read yet, and marker
	// is its number.
	item   bool
	marker string
}

// numberings are the values of the type attribute of a list.
var numberings = map[string]model.ListNumbering{
	"a": model.NumberLowerAlpha, "A": model.NumberUpperAlpha,
	"i": model.NumberLowerRoman, "I": model.NumberUpperRoman,
}

// start takes the start tag of an element. attr is nil where only the tables of a
// page are counted.
func (l *pageLists) start(a atom.Atom, attr attrFunc) {
	if attr == nil {
		return
	}
	switch a {
	case atom.Ol:
		kind, _ := attr("type")
		list := pageList{element: a, numbers: numberings[kind], next: 1, known: true, step: 1}
		if _, reversed := attr("reversed"); reversed {
			list.step, list.known = -1, false
		}
		if n, ok := numberAttr(attr, "start"); ok {
			list.next, list.known = n, true
		}
		*l = append(*l, list)
	case atom.Ul, atom.Menu:
		*l = append(*l, pageList{element: a})
	case atom.Li:
		if len(*l) == 0 {
			return
		}
		list := &(*l)[len(*l)-1]
		list.item, list.marker = true, ""
		if list.element != atom.Ol {
			return
		}
		if n, ok := numberAttr(attr, "value"); ok {
			list.next, list.known = n, true
		}
		if list.known {
			list.marker = list.numbers.Number(list.next) + "."
			list.next += list.step
		}
	}
}

// end takes an end tag. It ends the lists inside of the one it ends as well.
func (l *pageLists) end(a atom.Atom) {
	switch a {
	case atom.Ol, atom.Ul, atom.Menu:
		for i := range slices.Backward(*l) {
			if (*l)[i].element == a {
				*l = (*l)[:i]
				return
			}
		}
	}
}

// text makes b, a text directly in a list item, that item when it is the first
// block of it. A list or a table follows it there.
func (l pageLists) text(b *model.Block) {
	if len(l) > 0 && l[len(l)-1].item {
		b.SetSemanticRole(model.RoleListItem, 0)
	}
}

// number records the number of the open item on b, when b is the first block of
// the item. The text of an attribute is no part of the item's text.
func (l pageLists) number(b *model.Block) {
	if len(l) == 0 || b.IsReferent {
		return
	}
	list := &l[len(l)-1]
	if list.item && list.marker != "" && b.SemanticRole() == model.RoleListItem {
		b.SetListMarker(list.marker)
	}
	list.item = false
}

// numberAttr reads a whole number, as the attributes of a list have it.
func numberAttr(attr attrFunc, name string) (int, bool) {
	v, ok := attr(name)
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 32)
	return int(n), err == nil
}
