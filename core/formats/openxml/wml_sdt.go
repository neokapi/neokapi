// Structured document tags (content controls) inside a paragraph: their
// sdtPr/sdtEndPr markup is skeleton, and the text in their sdtContent is read.
// parsePart reads a control around blocks.

package openxml

import (
	"encoding/xml"
	"strings"
)

// sdtEndPrIsEmpty reports whether a captured `<w:sdtEndPr ...>` element
// has no child elements (either self-closing `<w:sdtEndPr/>` or empty
// body `<w:sdtEndPr></w:sdtEndPr>`). Per ECMA-376-1 \u00A717.5.2.38
// (CT_SdtEndPr) the element carries `<w:rPr>` children defining the
// post-content run properties; in practice most authoring tools emit
// an empty sdtEndPr that upstream Okapi drops on round-trip (the
// RunContainer SDT path filters the empty form out via the
// SDT_END_PROPERTIES skippable set).
//
// Used by inlineSDT to suppress the empty form when wrapping the
// SDT envelope into the paired-code OPEN sentinel \u2014 keeping the
// non-empty form for fidelity in the rare cases it carries children.
// 1085.docx is the canonical empty-form fixture.
func sdtEndPrIsEmpty(raw string) bool {
	// Self-closing form: `<w:sdtEndPr/>` or `<w:sdtEndPr ... />`.
	if strings.HasSuffix(strings.TrimRight(raw, " \t\r\n"), "/>") {
		return true
	}
	// Empty-body form: `<w:sdtEndPr ...></w:sdtEndPr>` with only whitespace
	// (or nothing) between the open and close tags.
	_, after, ok := strings.Cut(raw, ">")
	if !ok {
		return false
	}
	inner, _, ok := strings.CutLast(after, "</")
	if !ok {
		return false
	}
	return strings.TrimSpace(inner) == ""
}

// inlineSDT drains an inline `<w:sdt>` wrapper, processing its
// child runs as if they were direct paragraph children and emitting
// paired-code sentinels (\u001E open / \u001F close, shared with the
// strict-OOXML revision-insertion path) around them so the writer can
// re-emit the SDT envelope verbatim.
//
// The OPEN sentinel carries the captured raw `<w:sdt ...>` start tag
// followed by every child verbatim up to the matching `</w:sdtContent>`
// open boundary — i.e. the captured `<w:sdtPr>...</w:sdtPr>`, the
// optional `<w:sdtEndPr/>`, and the `<w:sdtContent>` start tag itself.
// The CLOSE sentinel emits the literal `</w:sdtContent></w:sdt>` close
// pair. Inner runs of `<w:sdtContent>` are parsed inline and live in
// the textRun slice between the OPEN and CLOSE sentinels.
//
// When `<w:sdtContent>` is self-closing (no inner runs at all — the
// 1085.docx fixture: `<w:sdt><w:sdtPr><w:tag/><w:id/></w:sdtPr>
// <w:sdtEndPr/><w:sdtContent/></w:sdt>`), the OPEN sentinel emits
// `<w:sdt><w:sdtPr>...</w:sdtPr><w:sdtEndPr/><w:sdtContent>` and the
// CLOSE emits `</w:sdtContent></w:sdt>`; the empty
// `<w:sdtContent></w:sdtContent>` is canonical-equivalent to the
// self-closing form (XML canonicalisation collapses an empty element
// to its self-closing variant).
//
// Mirrors upstream Okapi RunContainer (RunContainer.java:97-176),
// which preserves <w:sdt>, <w:sdtPr>, <w:sdtEndPr>, and <w:sdtContent>
// as outer/inner markup around the extracted inner content
// (RunContainer.RUN_CONTAINER_TYPES + the sdt-specific properties handler).
// Per ECMA-376 Part 1 / ISO/IEC 29500-1 §17.5.2 (Structured Document
// Tags), `<w:sdtPr>` and `<w:sdtEndPr>` carry SDT metadata (id, tag,
// alias, …) that must round-trip; `<w:sdtContent>` wraps the placeholder
// content.
//
// rawStart is the raw XML form of the `<w:sdt ...>` open tag (including
// any attributes) produced by the caller via startElementToRaw.
func (c *paragraphContent) inlineSDT(d *rawDecoder, rawStart string) error {
	p := c.p
	// Capture sdtPr (always present per CT_SdtRun) and the optional
	// sdtEndPr verbatim, then accumulate them onto rawStart so the
	// OPEN sentinel emits the full `<w:sdt><w:sdtPr>...</w:sdtPr>
	// <w:sdtEndPr/><w:sdtContent>` prefix.
	var wrapperOpen strings.Builder
	wrapperOpen.WriteString(rawStart)
	inSdtContent := false
	for !inSdtContent {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "sdtPr":
				raw, err := captureRawElement(d, t)
				if err != nil {
					return err
				}
				wrapperOpen.WriteString(raw)
			case "sdtEndPr":
				// Empty <w:sdtEndPr/> is dropped by upstream Okapi
				// (RunContainer.SDT_END_PROPERTIES filter — only the
				// non-trivial members survive). When sdtEndPr carries
				// child elements (rare), preserve verbatim.
				raw, err := captureRawElement(d, t)
				if err != nil {
					return err
				}
				// Self-closing or empty body: drop. Otherwise keep.
				if !sdtEndPrIsEmpty(raw) {
					wrapperOpen.WriteString(raw)
				}
			case "sdtContent":
				wrapperOpen.WriteString(p.names().startElementToRaw(t))
				inSdtContent = true
			default:
				// Unknown SDT child outside sdtContent — skip the
				// subtree to keep round-trip safe; future fixtures
				// can add handling here.
				if err := skipElement(d); err != nil {
					return err
				}
			}
		case xml.EndElement:
			// Premature `</w:sdt>` — the SDT had no sdtContent at all.
			// Emit a single-shot pair: the OPEN sentinel carries the
			// rawStart + captured sdtPr/sdtEndPr; the CLOSE sentinel
			// emits a synthesised empty `</w:sdt>` pair (no
			// sdtContent boundary because the source had none).
			if t.Name.Local == "sdt" {
				c.add(textRun{text: "\u001E:sdt-no-content:" + wrapperOpen.String(), props: runProps{}})
				c.add(textRun{text: "\u001F:sdt-no-content:</w:sdt>", props: runProps{}})
				return nil
			}
		}
	}
	// Emit the OPEN sentinel covering everything through the
	// `<w:sdtContent>` start tag.
	c.add(textRun{text: "\u001E:sdt:" + wrapperOpen.String(), props: runProps{}})
	// Drain `<w:sdtContent>` children, processing inner runs inline.
	// A field of the paragraph does not reach into the control.
	outer, cfs := c.cfs, complexFieldState{}
	c.cfs = &cfs
	defer func() { c.cfs = outer }()
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "r":
				rawRStart := p.names().startElementToRaw(t)
				r, err := p.parseRunWithFieldState(d, &cfs, rawRStart)
				if err != nil {
					return err
				}
				c.add(r...)
			default:
				// A nested control is the common case (834.docx
				// footnotes.xml: an outer SDT whose <w:sdtContent> has an
				// inner <w:sdt> and then a <w:r>). Its sentinels, and the
				// runs between them, go between our own, as upstream's
				// RunContainer (RunContainer.java:97-176) re-enters its
				// parser for a container in a container. Bookmarks and
				// permission markers are dropped.
				if err := c.nested(d, t); err != nil {
					return err
				}
			}
		case xml.EndElement:
			if t.Name.Local == "sdtContent" {
				// Now drain to the matching `</w:sdt>` (no children
				// expected after sdtContent per CT_SdtRun, but be
				// defensive).
				for {
					tok2, err := d.Token()
					if err != nil {
						return err
					}
					if et, ok := tok2.(xml.EndElement); ok && et.Name.Local == "sdt" {
						c.add(textRun{text: "\u001F:sdt:</w:sdtContent></w:sdt>", props: runProps{}})
						return nil
					}
				}
			}
		}
	}
}
