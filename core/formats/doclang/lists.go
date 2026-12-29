package doclang

import (
	"strconv"
	"strings"
)

// openList is a list that is being read. number is the one of the item that was
// started last, until the first text of the item takes it.
type openList struct {
	ordered bool
	items   int
	number  string
}

// startList begins a list and returns the function that ends it.
func (r *Reader) startList(ordered bool) (end func()) {
	r.lists = append(r.lists, &openList{ordered: ordered})
	return func() { r.lists = r.lists[:len(r.lists)-1] }
}

// startItem begins an item of the innermost list. marker is what its <ldiv> says.
// An item of an ordered list without one has its position.
func (r *Reader) startItem(marker string) {
	if len(r.lists) == 0 {
		return
	}
	list := r.lists[len(r.lists)-1]
	if !list.ordered {
		return
	}
	list.items++
	if list.number = strings.TrimSpace(marker); list.number == "" {
		list.number = strconv.Itoa(list.items) + "."
	}
}

// takeNumber returns the number of the item that is being read, for its first text
// only.
func (r *Reader) takeNumber() string {
	if len(r.lists) == 0 {
		return ""
	}
	list := r.lists[len(r.lists)-1]
	number := list.number
	list.number = ""
	return number
}
