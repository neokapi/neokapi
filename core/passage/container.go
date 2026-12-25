package passage

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

const (
	// Reach is how many blocks either side of a block its container is looked
	// for in, and so the most a container holds on each side.
	Reach = 80
	// Window is how many blocks either side a container with no edges (no
	// component, no headings) shows.
	Window = 12
)

// componentProperty is the block property a component extractor names the
// component in, fileProperty the file it came from, and messageProperty the
// key a running component looks the string up by.
const (
	componentProperty = "component"
	fileProperty      = "file"
	messageProperty   = "hash"
)

// containerOf picks the container of the block st was read around: the
// half-open range [from, to) of st's blocks, and what it is.
//
// A string from a component is read with the component's other strings, in the
// order it renders them; a block of a document with headings, in its section;
// anything else, with the blocks around it. A section of one block is read with
// the block after it, or with the one before at the end of the document: a block
// alone is not in its context.
func containerOf(st *Stretch) (c Container, from, to int) {
	at, blocks := st.At, st.Blocks

	if comp := blocks[at].Properties[componentProperty]; comp != "" {
		same := func(b Block) bool { return b.Properties[componentProperty] == comp }
		from, to = at, at+1
		for from > 0 && same(blocks[from-1]) {
			from--
		}
		for to < len(blocks) && same(blocks[to]) {
			to++
		}
		return Container{
			Kind: ContainerComponent, Title: comp,
			MoreBefore: from == 0 && st.MoreBefore, MoreAfter: to == len(blocks) && st.MoreAfter,
		}, from, to
	}

	// What is on no page of the document follows it, and is in no section of it.
	first, end := at, at+1
	for first > 0 && (Outside(blocks[first-1].Block) || !Outside(blocks[first].Block)) {
		first--
	}
	for end < len(blocks) && (Outside(blocks[end-1].Block) || !Outside(blocks[end].Block)) {
		end++
	}

	// The section runs from the heading at or above the block to the next
	// heading of the same or a higher level.
	for i, b := range slices.Backward(blocks[:at+1]) {
		if i < first {
			break
		}
		role, level := RoleOf(b.Block)
		if role != RoleHeading {
			continue
		}
		from, to = i, end
		for j := at + 1; j < end; j++ {
			if r, l := RoleOf(blocks[j].Block); r == RoleHeading && l <= level {
				to = j
				break
			}
		}
		c = Container{
			Kind: ContainerSection, Title: model.RunsDisplayText(b.SourceRuns()),
			MoreAfter: to == len(blocks) && st.MoreAfter,
		}
		if to-from == 1 {
			if to < end {
				to++
			} else if from > first {
				from--
			}
		}
		return c, from, to
	}

	from, to = max(first, at-Window), min(end, at+1+Window)
	return Container{
		Kind: ContainerWindow, Title: st.Document.Title,
		MoreBefore: from > 0 || st.MoreBefore, MoreAfter: to < len(blocks) || st.MoreAfter,
	}, from, to
}

// Outside reports whether b is on no page of its document, such as a property of
// the file. The notes of a slide stand with their slide.
func Outside(b *model.Block) bool {
	return b.LayoutLayer() == model.LayerMetadata && b.Visibility() != model.VisibilityScreenOnly
}

// RoleOf reads what a block is in its document from what its reader recorded:
// the structure annotation, the block's type (a Markdown heading is "heading"
// with a "level"), or the element and JSX path of a component's string. The
// level is a heading's, 1 to 6, and 0 for any other role. A block whose reader
// recorded nothing is a paragraph.
func RoleOf(b *model.Block) (Role, int) {
	if b == nil {
		return RoleText, 0
	}
	return RoleIn(b, false)
}

// RoleIn is RoleOf in a document whose format names its blocks by a key of the
// file when keyed is set. What such a block is beyond its key is then left open:
// its role is RoleText.
func RoleIn(b *model.Block, keyed bool) (Role, int) {
	fallback := RoleParagraph
	if keyed {
		fallback = RoleText
	}
	role, level := recordedRole(b)
	return cmp.Or(role, fallback), level
}

// recordedRole is RoleOf without its fallback: the role is empty where the
// reader recorded none.
func recordedRole(b *model.Block) (Role, int) {
	if st, ok := b.Structure(); ok && st != nil {
		switch st.Role {
		case model.RoleHeading, model.RoleTitle:
			return RoleHeading, clampLevel(st.Level)
		case model.RoleListItem:
			return RoleListItem, 0
		case model.RoleCaption:
			return RoleCaption, 0
		case model.RoleTableCell, model.RoleTableHeader:
			return RoleCell, 0
		case model.RoleCode:
			return RoleCode, 0
		case model.RoleParagraph:
			return RoleParagraph, 0
		}
	}
	if b.Properties["element"] == "drawing-name" {
		// "Picture 1": the name an application gave a picture or a shape, which the
		// document keeps and does not show. It stands with its picture.
		return RoleCaption, 0
	}
	if role, level := roleOfName(strings.ToLower(b.Type)); role != "" {
		if role == RoleHeading && level == 0 {
			n, _ := strconv.Atoi(b.Properties["level"])
			level = clampLevel(n)
		}
		return role, level
	}
	// A component's string: the element it renders in, then the last step of
	// its JSX path.
	for _, name := range []string{b.Properties["jsxPath"], b.Properties["element"]} {
		if i := strings.LastIndexAny(name, "/>. "); i >= 0 {
			name = name[i+1:]
		}
		if role, level := roleOfName(strings.ToLower(name)); role != "" {
			return role, level
		}
	}
	if el := strings.ToLower(b.Properties["element"]); el != "" {
		switch {
		case strings.Contains(el, "button"):
			return RoleButton, 0
		case strings.Contains(el, "title"), strings.Contains(el, "heading"):
			return RoleHeading, 2
		case strings.Contains(el, "label"):
			return RoleLabel, 0
		case strings.Contains(el, "link"):
			return RoleLink, 0
		}
	}
	return "", 0
}

// roleOfName maps a block type or an element name to a role, and to "" when it
// names none.
func roleOfName(name string) (Role, int) {
	switch name {
	case "property":
		return RoleParagraph, 0
	case "heading", "title":
		return RoleHeading, 0
	case "h1", "h2", "h3", "h4", "h5", "h6":
		return RoleHeading, int(name[1] - '0')
	case "p", "paragraph":
		return RoleParagraph, 0
	case "li", "list-item", "listitem":
		return RoleListItem, 0
	case "button":
		return RoleButton, 0
	case "label", "legend":
		return RoleLabel, 0
	case "a", "link":
		return RoleLink, 0
	case "caption", "figcaption":
		return RoleCaption, 0
	case "td", "th", "cell", "table-cell":
		return RoleCell, 0
	case "code", "code-block", "pre":
		return RoleCode, 0
	case "admonition-title", "docusaurus-admonition-title":
		return RoleHeading, 5
	}
	return "", 0
}

func clampLevel(n int) int {
	return min(max(n, 1), 6)
}
