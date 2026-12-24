package editor

import (
	"errors"
	"io"
	"strings"

	"golang.org/x/net/html"
)

// blockTag is the element a preview marks each block with.
const blockTag = "kat-block"

// PreviewDrawsCell reports whether a preview draws the block marked key inside a
// table cell. A block the preview does not mark is in none.
func PreviewDrawsCell(preview, key string) bool {
	z := html.NewTokenizer(strings.NewReader(preview))
	cell := false
	for {
		t := z.Next()
		if t == html.ErrorToken {
			return false
		}
		if t != html.StartTagToken && t != html.EndTagToken {
			continue
		}
		tag, more := z.TagName()
		switch string(tag) {
		case "td", "th":
			cell = t == html.StartTagToken
		case "tr", "table":
			cell = false
		case blockTag:
			for more {
				var name, value []byte
				name, value, more = z.TagAttr()
				if string(name) == "id" && string(value) == key {
					return cell
				}
			}
		}
	}
}

// PreviewInEdition is a preview with the content of its blocks replaced: the
// document as it reads in another edition. content holds the inline HTML of
// that edition by the key each block is marked with. A block it does not name
// keeps the content it has, which is how a document reads where a translation
// is missing. Everything outside the markers is returned byte for byte.
func PreviewInEdition(preview string, content map[string]string) string {
	if len(content) == 0 {
		return preview
	}
	var out strings.Builder
	out.Grow(len(preview))
	z := html.NewTokenizer(strings.NewReader(preview))
	// depth counts the markers open inside a block being replaced, so the
	// marker that closes it is told from one inside its old content.
	depth := 0
	for {
		t := z.Next()
		if t == html.ErrorToken {
			if !errors.Is(z.Err(), io.EOF) {
				return preview
			}
			// A tag cut short at the end of the text is reported with the end.
			out.Write(z.Raw())
			return out.String()
		}
		raw := string(z.Raw())
		name := ""
		var id string
		if t == html.StartTagToken || t == html.EndTagToken {
			tag, more := z.TagName()
			name = string(tag)
			for more && name == blockTag {
				var key, value []byte
				key, value, more = z.TagAttr()
				if string(key) == "id" {
					id = string(value)
				}
			}
		}
		if depth > 0 {
			switch {
			case name != blockTag:
				continue
			case t == html.StartTagToken:
				depth++
				continue
			}
			if depth--; depth > 0 {
				continue
			}
			out.WriteString(raw)
			continue
		}
		out.WriteString(raw)
		if name == blockTag && t == html.StartTagToken {
			if inner, ok := content[id]; ok {
				out.WriteString(inner)
				depth = 1
			}
		}
	}
}
