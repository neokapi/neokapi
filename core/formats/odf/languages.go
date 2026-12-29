package odf

import (
	"bytes"
	"encoding/xml"
	"strings"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/formats/internal/spanmarkup"
	"github.com/neokapi/neokapi/core/model"
)

// OpenDocument sets the language of text in a style, with fo:language and
// fo:country on its style:text-properties. A paragraph and a text:span have
// the name of their style, and a style inherits from its
// style:parent-style-name.

const nsFO = "urn:oasis:names:tc:opendocument:xmlns:xsl-fo-compatible:1.0"

// styleKey identifies a style in its part: styles of two families can share a
// name.
type styleKey struct{ family, name string }

// textLanguage is a language a style sets. When a style sets that its text has
// no language, set is true and tag is empty.
type textLanguage struct {
	tag string
	set bool
}

type textStyle struct {
	parent   string
	language textLanguage
}

// styleLanguages holds the language that each style of a document sets.
type styleLanguages struct {
	// named are the styles in the application's list (office:styles). They are in
	// styles.xml, and every part uses them.
	named map[styleKey]textStyle
	// automatic are the styles of direct formatting, by the part that holds
	// them. content.xml and styles.xml can use one name for two styles.
	automatic map[string]map[styleKey]textStyle
}

func newStyleLanguages() *styleLanguages {
	return &styleLanguages{named: map[styleKey]textStyle{}, automatic: map[string]map[styleKey]textStyle{}}
}

// read collects the styles of one part, up to the content that uses them. It
// keeps what it has when the XML is malformed.
func (l *styleLanguages) read(partPath string, data []byte) {
	d := xml.NewDecoder(bytes.NewReader(data))
	var into map[styleKey]textStyle
	var open styleKey
	for {
		tok, err := d.Token()
		if err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case t.Name.Space == nsOffice && t.Name.Local == "styles":
				into = l.named
			case t.Name.Space == nsOffice && t.Name.Local == "automatic-styles":
				into = map[styleKey]textStyle{}
				l.automatic[partPath] = into
			case t.Name.Space == nsOffice && (t.Name.Local == "body" || t.Name.Local == "master-styles"):
				return
			case into == nil:
			case t.Name.Space == nsStyle && t.Name.Local == "style":
				open = styleKey{family: attrOf(t, nsStyle, "family"), name: attrOf(t, nsStyle, "name")}
				if open.name != "" {
					into[open] = textStyle{parent: attrOf(t, nsStyle, "parent-style-name")}
				}
			case t.Name.Space == nsStyle && t.Name.Local == "text-properties" && open.name != "":
				s := into[open]
				s.language = languageOfProperties(t)
				into[open] = s
			}
		case xml.EndElement:
			switch {
			case t.Name.Space == nsOffice && (t.Name.Local == "styles" || t.Name.Local == "automatic-styles"):
				into = nil
			case t.Name.Space == nsStyle && t.Name.Local == "style":
				open = styleKey{}
			}
		}
	}
}

// languageOfProperties reads the language of a style:text-properties element.
// LibreOffice writes "none", and the standard "zxx", for text without a
// language.
func languageOfProperties(t xml.StartElement) textLanguage {
	language := attrOf(t, nsFO, "language")
	if language == "" {
		return textLanguage{}
	}
	if language == "none" || language == "zxx" {
		return textLanguage{set: true}
	}
	// style:rfc-language-tag holds a tag that the parts cannot express.
	tag := attrOf(t, nsStyle, "rfc-language-tag")
	if tag == "" {
		parts := []string{language}
		for _, part := range []string{attrOf(t, nsFO, "script"), attrOf(t, nsFO, "country")} {
			if part != "" && part != "none" {
				parts = append(parts, part)
			}
		}
		tag = strings.Join(parts, "-")
	}
	return textLanguage{tag: spanmarkup.Language(tag), set: true}
}

// attrOf is the value of t's attribute in a namespace, "" when it has none.
func attrOf(t xml.StartElement, space, local string) string {
	for _, a := range t.Attr {
		if a.Name.Space == space && a.Name.Local == local {
			return strings.TrimSpace(a.Value)
		}
	}
	return ""
}

// maxStyleDepth bounds the walk up a chain of parent styles, which a crafted
// file can close to a circle.
const maxStyleDepth = 32

// of is the language that the style of a paragraph or an inline element sets,
// its own or an inherited one.
func (l *styleLanguages) of(partPath string, t xml.StartElement) textLanguage {
	if t.Name.Space != nsText {
		return textLanguage{}
	}
	var family string
	switch t.Name.Local {
	case "p", "h":
		family = "paragraph"
	case "span", "a":
		family = "text"
	default:
		return textLanguage{}
	}
	key := styleKey{family: family, name: attrOf(t, nsText, "style-name")}
	style, ok := l.automatic[partPath][key]
	if !ok {
		style = l.named[key]
	}
	for range maxStyleDepth {
		if style.language.set || style.parent == "" {
			return style.language
		}
		// The parent of an automatic style is a named one.
		style = l.named[styleKey{family: family, name: style.parent}]
	}
	return textLanguage{}
}

// languageStretches is the language of each stretch of a paragraph's text:
// the paragraph's own, or that of the innermost inline code that sets one.
// codes holds the languages of the inline codes by id.
func languageStretches(runs []model.Run, paragraph textLanguage, codes map[string]textLanguage) []spanmarkup.Stretch {
	if paragraph.tag == "" && len(codes) == 0 {
		return nil
	}
	var stretches []spanmarkup.Stretch
	open := []string{paragraph.tag}
	at := 0
	for _, r := range runs {
		switch {
		case r.PcOpen != nil:
			tag := open[len(open)-1]
			if own, ok := codes[r.PcOpen.ID]; ok {
				tag = own.tag
			}
			open = append(open, tag)
		case r.PcClose != nil:
			if len(open) > 1 {
				open = open[:len(open)-1]
			}
		case r.Text != nil:
			end := at + utf8.RuneCountInString(r.Text.Text)
			stretches = append(stretches, spanmarkup.Stretch{Start: at, End: end, Language: open[len(open)-1]})
			at = end
		}
	}
	return stretches
}
