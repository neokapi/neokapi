package openxml

import (
	"bytes"
	"encoding/xml"
	"regexp"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// paraRole is the semantic role a paragraph style (or numbering) implies,
// recorded as additive stand-off metadata on a Block (WS1/WS2). It is never
// serialized back into the .docx, so a byte-faithful round-trip is unaffected.
// It exists so semantic export (e.g. DOCX → clean Markdown) and the
// visual editor can read the document's structure.
type paraRole struct {
	role  string // model.Role* constant; "" when the style implies no role
	level int    // heading level (1-9); 0 otherwise
}

// styleRoleMap maps a paragraph styleId to the semantic role it implies. It is
// built from word/styles.xml by resolving each paragraph style's w:name,
// w:outlineLvl, w:numPr and basedOn chain against the well-known heading/title
// conventions and the list styles (only styles that resolve to a role are
// recorded). A nil/empty
// map is valid: roleForParaStyle then falls back to the language-independent
// built-in styleId heuristic, so headings still resolve when styles.xml is
// absent or was not loaded.
type styleRoleMap map[string]paraRole

// rawStyle is the subset of a <w:style> entry that role resolution needs.
type rawStyle struct {
	id         string
	typ        string // CT_Style@type; "" defaults to "paragraph" (ECMA-376-1 §17.7.4.17)
	name       string // <w:name w:val> (localized, e.g. "heading 1")
	basedOn    string // <w:basedOn w:val>
	outlineLvl int    // <w:pPr><w:outlineLvl w:val>; -1 when absent
	num        numRef // <w:pPr><w:numPr>: with a list, the style's paragraphs are list items
}

// headingNumRE matches both the language-independent built-in heading styleId
// "Heading1".."Heading9" (ECMA-376 fixed identifiers Word emits regardless of
// UI language) and the localized English style name "heading 1". The optional
// whitespace covers the name form; the captured digit is the level.
var headingNumRE = regexp.MustCompile(`(?i)^heading\s*([1-9])$`)

// readRawStyles streams a styles.xml part and collects each <w:style>'s id, type,
// name, basedOn, outlineLvl and numbering.
func readRawStyles(stylesXML []byte) map[string]*rawStyle {
	if len(stylesXML) == 0 {
		return nil
	}
	dec := xml.NewDecoder(bytes.NewReader(stylesXML))
	raws := make(map[string]*rawStyle)
	var cur *rawStyle
	inNumPr := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break // EOF or malformed tail: resolve whatever we collected
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "style":
				cur = &rawStyle{outlineLvl: -1, num: numRef{level: -1}}
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "type":
						cur.typ = a.Value
					case "styleId":
						cur.id = a.Value
					}
				}
			case "name":
				if cur != nil {
					cur.name = attrLocalVal(t, "val")
				}
			case "basedOn":
				if cur != nil {
					cur.basedOn = attrLocalVal(t, "val")
				}
			case "outlineLvl":
				if cur != nil {
					if n, err := strconv.Atoi(attrLocalVal(t, "val")); err == nil {
						cur.outlineLvl = n
					}
				}
			case "numPr":
				inNumPr = cur != nil
			case "numId":
				if inNumPr {
					cur.num.numID = attrLocalVal(t, "val")
				}
			case "ilvl":
				if inNumPr {
					cur.num.level = levelIndex(attrLocalVal(t, "val"))
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "numPr":
				inNumPr = false
			case "style":
				if cur != nil {
					if cur.id != "" {
						raws[cur.id] = cur
					}
					cur = nil
				}
			}
		}
	}
	return raws
}

// buildStyleRoleMap resolves every paragraph style to a role (built-in styleId
// convention → localized name → explicit outlineLvl → basedOn inheritance).
// Returns nil when no style resolves to a role.
func buildStyleRoleMap(raws map[string]*rawStyle) styleRoleMap {
	out := make(styleRoleMap)
	for id := range raws {
		if r := resolveStyleRole(id, raws); r.role != "" {
			out[id] = r
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// resolveStyleRole resolves the role a single styleId implies, walking the
// basedOn chain when the style itself carries no heading/title signal. The walk
// ends after maxStyleLinks styles, which ends a circle too.
func resolveStyleRole(id string, raws map[string]*rawStyle) paraRole {
	for range maxStyleLinks {
		if id == "" {
			break
		}
		r, ok := raws[id]
		if !ok {
			// Style referenced (e.g. via basedOn) but not defined here: fall
			// back to the built-in styleId convention.
			return builtinStyleRole(id)
		}
		// Only paragraph styles map to block roles. CT_Style@type defaults to
		// "paragraph" when omitted.
		if r.typ != "" && r.typ != "paragraph" {
			break
		}
		if br := builtinStyleRole(id); br.role != "" {
			return br
		}
		if nr := nameRole(r.name); nr.role != "" {
			return nr
		}
		if r.outlineLvl >= 0 {
			return paraRole{role: model.RoleHeading, level: min(r.outlineLvl+1, 9)}
		}
		// A list style (Word's "List Bullet", "List Number" and what is based on
		// them) carries the numbering in its own pPr, so its paragraphs declare
		// no numPr of their own. The style marks them as list items the way a
		// paragraph-level numPr does. Word's Subtitle style has a numPr with an
		// outline level and no numId, and numId 0 switches numbering off, so
		// neither is a list.
		if r.num.off() {
			break
		}
		if r.num.numID != "" {
			return paraRole{role: model.RoleListItem}
		}
		id = r.basedOn
	}
	return paraRole{}
}

// builtinStyleRole resolves the well-known, language-independent built-in
// paragraph styleIds (Heading1..Heading9, Title) to a role. Returns the zero
// paraRole for any other styleId.
func builtinStyleRole(styleID string) paraRole {
	if m := headingNumRE.FindStringSubmatch(styleID); m != nil {
		lvl, _ := strconv.Atoi(m[1])
		return paraRole{role: model.RoleHeading, level: lvl}
	}
	if strings.EqualFold(styleID, "Title") {
		return paraRole{role: model.RoleTitle}
	}
	return paraRole{}
}

// nameRole resolves a localized style name ("heading 1", "Title") to a role.
func nameRole(name string) paraRole {
	name = strings.TrimSpace(name)
	if name == "" {
		return paraRole{}
	}
	if m := headingNumRE.FindStringSubmatch(name); m != nil {
		lvl, _ := strconv.Atoi(m[1])
		return paraRole{role: model.RoleHeading, level: lvl}
	}
	if strings.EqualFold(name, "Title") {
		return paraRole{role: model.RoleTitle}
	}
	return paraRole{}
}

// roleForParaStyle returns the role a paragraph's styleId implies, consulting
// the resolved styleRoleMap first and falling back to the built-in styleId
// heuristic (so headings resolve even when styles.xml was not loaded).
func roleForParaStyle(styleID string, m styleRoleMap) paraRole {
	if styleID == "" {
		return paraRole{}
	}
	if m != nil {
		if r, ok := m[styleID]; ok {
			return r
		}
	}
	return builtinStyleRole(styleID)
}

// paraHasNumbering reports whether a captured <w:pPr> raw string has a <w:numPr>
// anywhere in it. paragraphNumbering reads the paragraph's own.
func paraHasNumbering(rawParaProps string) bool {
	return strings.Contains(rawParaProps, "<w:numPr") || strings.Contains(rawParaProps, "<numPr")
}

// attrLocalVal returns the value of the attribute whose local name matches
// local (namespace-prefix-agnostic), or "" when absent.
func attrLocalVal(start xml.StartElement, local string) string {
	for _, a := range start.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// applyParagraphRole records the semantic role a paragraph implies on its
// Block: a heading/title style wins (numbered headings keep their heading
// role), otherwise a list style or a numbering declaration marks the block as
// a list item, and
// failing both a note part (footnotes/endnotes) supplies a footnote role. A
// paragraph in a running header or footer takes page-header or page-footer
// whatever its style, unless it sits in a table cell. It also records the
// part's plane (header/footer → furniture, comments → metadata) and
// per-paragraph visibility (a fully hidden paragraph → hidden), the §8
// structure facets, and how the paragraph looks (markAppearance). All additive stand-off metadata; never serialized back,
// so byte-faithful round-trip is unaffected. number is what the list counter
// returned for the paragraph.
func (p *wmlParser) applyParagraphRole(block *model.Block, paraStyleID, rawParaProps, number string, hidden bool) {
	if block == nil {
		return
	}
	p.markAppearance(block, paraStyleID, rawParaProps)
	styled := roleForParaStyle(paraStyleID, p.roleStyles)
	own := paragraphNumbering(rawParaProps)
	if own.off() && styled.role == model.RoleListItem {
		styled = paraRole{}
	}
	runningPart := p.partRole == model.RolePageHeader || p.partRole == model.RolePageFooter
	if runningPart && p.cellDepth == 0 {
		block.SetSemanticRole(p.partRole, 0)
	} else if styled.role != "" {
		block.SetSemanticRole(styled.role, styled.level)
	} else if own.set && !own.off() {
		block.SetSemanticRole(model.RoleListItem, 0)
	} else if p.cellDepth > 0 {
		// A plain paragraph inside a w:tc is the table cell's content; tag it
		// so the table/table-row Groups + cells form the canonical shape
		// cross-format writers and projection reconstruct. A styled paragraph
		// (heading, list) inside a cell keeps its stronger role. A header
		// row's cells take the header role.
		role := model.RoleTableCell
		if p.rowHeader {
			role = model.RoleTableHeader
		}
		block.SetSemanticRole(role, 0)
	} else if p.partRole != "" && !runningPart {
		block.SetSemanticRole(p.partRole, 0)
	}
	if block.SemanticRole() == model.RoleListItem {
		block.SetListMarker(number)
	}
	if p.partPlane != "" {
		block.SetLayoutLayer(p.partPlane)
	}
	if hidden {
		block.SetVisibility(model.VisibilityHidden)
	}
}

// docxPartStructure gives the plane and the role a WordprocessingML part
// implies, from the relationship type that names the part. Running headers and footers are furniture with the
// page-header and page-footer roles. The footnotes and endnotes parts give
// their paragraphs a footnote role. Comments sit outside the rendered flow, so
// they are metadata; the role vocabulary has no entry for a reviewer comment,
// so they carry no role.
func docxPartStructure(relType string) (plane, role string) {
	switch relType {
	case relTypeHeader:
		return model.LayerFurniture, model.RolePageHeader
	case relTypeFooter:
		return model.LayerFurniture, model.RolePageFooter
	case relTypeFootnotes, relTypeEndnotes:
		return "", model.RoleFootnote
	case relTypeComments:
		return model.LayerMetadata, ""
	}
	return "", ""
}
