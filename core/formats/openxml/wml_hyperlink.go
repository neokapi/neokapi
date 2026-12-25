// Hyperlinks: resolving a w:hyperlink's r:id through the part's relationships
// to the canonical run attributes, and wrapping the linked runs in the
// sentinel pair that carries the link through a block.

package openxml

import (
	"encoding/xml"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/xmlesc"
)

// hyperlinkAttrs resolves a parsed `<w:hyperlink>` start element to the
// canonical run attributes core/projection consumes: model.AttrHref for the
// destination, model.AttrTitle for w:tooltip.
//
// The destination is not in the element. `r:id` names a relationship in the
// part's .rels, and only that lookup turns it into a URL. hyperlinkCodes
// preserves the start tag verbatim and deliberately does not synthesise an
// `href` attribute onto it — upstream Okapi's reference output never carries
// one, and the skeleton write path replays those bytes. That left the
// *canonical* layer empty too, so every cross-format export produced `[text]()`
// with no destination. This fills the canonical layer without touching the
// markup.
//
// An internal jump carries no relationship: `w:anchor` names a bookmark in the
// same document, which becomes a `#fragment` destination.
func (p *wmlParser) hyperlinkAttrs(relID string, extraAttrs []xml.Attr) map[string]string {
	attrs := make(map[string]string, 2)
	if relID != "" {
		if rel, ok := p.rels[relID]; ok && rel.Target != "" {
			attrs[model.AttrHref] = rel.Target
		}
	}
	for _, a := range extraAttrs {
		switch a.Name.Local {
		case "anchor":
			if _, ok := attrs[model.AttrHref]; !ok && a.Value != "" {
				attrs[model.AttrHref] = "#" + a.Value
			}
		case "tooltip":
			if a.Value != "" {
				attrs[model.AttrTitle] = a.Value
			}
		}
	}
	if len(attrs) == 0 {
		return nil
	}
	return attrs
}

// hyperlinkCodes returns the sentinel runs that open and close a link around its runs.
//
// The start tag keeps every attribute of the source element, as upstream Okapi's
// startMarkup does (RunContainer.java:97-99, getEvents() lines 168-176): w:tooltip,
// w:history, w:anchor, w:docLocation and w:tgtFrame (ECMA-376-1 §17.16.22
// CT_Hyperlink) beside r:id.
func (p *wmlParser) hyperlinkCodes(relID string, extraAttrs []xml.Attr) (opens, closes textRun) {
	var b strings.Builder
	b.WriteString("<w:hyperlink")
	if relID != "" {
		b.WriteString(` r:id="`)
		b.WriteString(xmlesc.Attr(relID))
		b.WriteString(`"`)
	}
	for _, a := range extraAttrs {
		b.WriteString(" ")
		p.names().writeAttrName(&b, a.Name)
		b.WriteString(`="`)
		b.WriteString(xmlesc.Attr(a.Value))
		b.WriteString(`"`)
	}
	b.WriteString(">")
	data := b.String()

	return textRun{text: "\u0013:" + data, attrs: p.hyperlinkAttrs(relID, extraAttrs)}, textRun{text: "\u0014:" + data}
}
