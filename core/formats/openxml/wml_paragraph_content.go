// The content of a paragraph: the runs, links, controls, fields and markers
// inside a <w:p>. The body and a text box read it here, so both know the same
// elements.

package openxml

import "encoding/xml"

// paragraphContent collects the runs of one <w:p>, in document order.
type paragraphContent struct {
	p    *wmlParser
	cfs  *complexFieldState
	runs []textRun
	bms  bookmarkSkipState
}

func (c *paragraphContent) add(runs ...textRun) {
	c.runs = append(c.runs, runs...)
}

// hyperlink reads a <w:hyperlink> up to its end, and puts its runs between the
// codes that open and close it. A link without a run is dropped. The attributes
// other than r:id (tooltip, history, anchor, docLocation, tgtFrame: ECMA-376-1
// §17.16.22) are repeated verbatim.
func (c *paragraphContent) hyperlink(d *rawDecoder, start xml.StartElement) error {
	var attrs []xml.Attr
	for _, a := range start.Attr {
		// hyperlinkCodes writes r:id from the id.
		if a.Name.Local != "id" {
			attrs = append(attrs, a)
		}
	}
	opens, closes := c.p.hyperlinkCodes(attrVal(start, "id"), attrs)
	at := len(c.runs)
	c.add(opens)
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if err := c.child(d, t); err != nil {
				return err
			}
		case xml.EndElement:
			if t.Name.Local != "hyperlink" {
				continue
			}
			if len(c.runs) == at+1 {
				c.runs = c.runs[:at]
			} else {
				c.add(closes)
			}
			return nil
		}
	}
}

// nested reads a child element of a container of runs: a control, an insertion
// or a smart tag. What can hold text is read as in the paragraph itself, and a
// marker is dropped.
func (c *paragraphContent) nested(d *rawDecoder, t xml.StartElement) error {
	switch t.Name.Local {
	case "r", "hyperlink", "sdt", "smartTag", "ins", "moveTo", "fldSimple", "oMath", "oMathPara", "AlternateContent":
		return c.child(d, t)
	}
	return skipElement(d)
}

// child reads one child element of the paragraph other than its <w:pPr>. The
// decoder is behind the start tag t.
func (c *paragraphContent) child(d *rawDecoder, t xml.StartElement) error {
	p, cfs := c.p, c.cfs
	switch t.Name.Local {
	case "r":
		// Text run — may contain fldChar/instrText for complex
		// fields. parseRunWithFieldState collapses such runs to
		// a single SubTypeFieldChar sentinel carrying the raw
		// <w:r>...</w:r>; surface them through the field-aware
		// keep/drop logic below.
		rawStart := p.names().startElementToRaw(t)
		run, err := p.parseRunWithFieldState(d, cfs, rawStart)
		if err != nil {
			return err
		}
		run = filterFieldRuns(run, cfs)
		// If we're inside a non-extractable complex field, drop
		// any plain text runs (the field-markup sentinel runs
		// have already been retained by filterFieldRuns); only
		// the cached display text from non-extractable fields is
		// suppressed per upstream Okapi
		// (RunParser.parseComplexField, lines 501-506).
		if cfs.active && !cfs.extractable {
			run = dropTextRuns(run)
		}
		// If we're inside an extractable field but before the
		// separator, drop translatable text but keep field
		// markup (begin / instrText / separate sentinels).
		if cfs.active && cfs.extractable && !cfs.atResult {
			run = dropTextRuns(run)
		}
		c.add(run...)

	case "hyperlink":
		// Inside a NON-extractable complex field's display area
		// (e.g. TOC \h \z \u — code "TOC" is not in
		// tsComplexFieldDefinitionsToExtract by default), every
		// event flows through runBuilder.addToMarkup verbatim per
		// upstream Okapi RunParser.parseComplexField (lines 501-
		// 506 of okapi/filters/openxml/src/main/java/net/sf/okapi/
		// filters/openxml/RunParser.java). The `<w:hyperlink>`
		// subtree — including the inner `<w:r><w:t>...</w:t></w:r>`
		// chain and any nested PAGEREF field markup — is preserved
		// as opaque markup; nothing inside it is extracted as
		// translatable text. ECMA-376-1 §17.16.22 (CT_Hyperlink)
		// places `<w:hyperlink>` as a direct `<w:p>` child, so we
		// reuse the U+0018 field-markup sentinel which the writer
		// emits verbatim with NO `<w:r>` wrapper.
		//
		// Without this branch, the standard hyperlink path routes
		// the inner runs through dropTextRuns (since the surrounding field is non-
		// extractable) — the inner `<w:t>Text of Heading 1</w:t>`
		// is dropped, and the U+0013/U+0014 paired-code sentinels
		// emitted by hyperlink hit the all-sentinel
		// `isEmptyRuns` branch where `runToXML` lacks an open/
		// close hyperlink case and falls through to the default
		// `<w:t>` text emit — exactly the apissue.docx /
		// docxsegtest.docx / docxtest.docx / table of contents -
		// automatic.docx divergence in the parity report
		// (offset-833 native `<pStyle>TOC1` vs ref `<hyperlink>`).
		if cfs.active && !cfs.extractable {
			raw, err := captureRawElement(d, t)
			if err != nil {
				return err
			}
			c.add(textRun{text: "\u0018:hyperlinkOpaque", data: raw})
			return nil
		}
		return c.hyperlink(d, t)

	case "bookmarkStart", "bookmarkEnd":
		// Bookmarks are direct children of <w:p> per ECMA-376
		// Part 1 §17.13.6 (Bookmarks). They are cross-structure
		// markers that delimit a named range; the markers can
		// span runs, paragraphs, tables, and even sections, so
		// they must be preserved verbatim at the position they
		// appear in the source.
		//
		// Mirrors upstream Okapi
		// SkippableElements.BookmarkCrossStructure
		// (SkippableElements.java lines 300-331) and
		// BlockSkippableElements.skip (BlockSkippableElements.java
		// lines 116-121): the `_GoBack` bookmark — Word's auto-
		// generated "return-to-last-edit" bookmark — is
		// silently skipped (start AND its matching end by id),
		// every other bookmark falls through to be added as
		// inline markup on the block.
		bookmark, captured, err := p.captureBookmark(d, t, &c.bms)
		if err != nil {
			return err
		}
		if captured {
			c.add(bookmark)
		}

	case "commentRangeStart", "commentRangeEnd":
		// Comment range markers are direct children of <w:p>
		// per ECMA-376 Part 1 §17.13.4.4 (CT_MarkupRange) and
		// §17.13.4.3 (CT_MarkupRangeStart). They delimit the
		// run-range that a comment annotates and must round-
		// trip verbatim so the commentReference run still has
		// a valid range to associate with. Upstream Okapi's
		// wordConfiguration.ymlbal classifies them as INLINE
		// rules (lines 59-63) — preserved as inline markup
		// chunks on the block, not as translatable text.
		//
		// We reuse the bookmark sentinel machinery: capture
		// the element verbatim, tag with a comment-range
		// sentinel char (\u001B / \u001C), and let the writer
		// re-emit the raw XML at the original position so the
		// commentRangeStart/end pair survives a round-trip
		// without being absorbed into a neighbouring <w:r>.
		marker, err := p.captureCommentRangeMarker(d, t)
		if err != nil {
			return err
		}
		c.add(marker)

	case "proofErr", "permStart", "permEnd":
		if err := skipElement(d); err != nil {
			return err
		}

	case "sdt":
		// Inline structured document tag — capture wrapper as
		// paired-code sentinels around inner runs so the
		// `<w:sdt>...</w:sdt>` envelope plus `<w:sdtPr>`,
		// `<w:sdtEndPr/>`, `<w:sdtContent>` round-trip on the
		// wire. ECMA-376-1 §17.5.2 (Structured Document Tags);
		// upstream Okapi RunContainer.java:97-176 preserves the
		// outer markup as paired startMarkup / endMarkup events
		// around the extracted inner content.
		rawStart := p.names().startElementToRaw(t)
		if err := c.inlineSDT(d, rawStart); err != nil {
			return err
		}

	case "smartTag":
		// <w:smartTag> is a transparent run-container per
		// ECMA-376 Part 1 §17.5.1.9 and upstream Okapi
		// RunContainer (RunContainer.java lines 29-43,
		// 187-191). Drain the wrapper, processing inner
		// runs as if they were direct children of <w:p>;
		// the start/end tags are preserved verbatim as
		// paired-code sentinels around the inner runs.
		rawStart := p.names().startElementToRaw(t)
		if err := c.smartTag(d, rawStart); err != nil {
			return err
		}

	case "ins", "moveTo":
		// Revision-tracking content wrapper: insertion / move-to.
		// Mirrors okapi's SkippableElements.RevisionInline.skip
		// (lines 209-212 of okapi/filters/openxml/src/main/java/
		// net/sf/okapi/filters/openxml/SkippableElements.java)
		// which returns early without skipping for INSERTED_CONTENT
		// and MOVED_CONTENT_TO — i.e. the wrapper is unwrapped and
		// its child runs are kept (the auto-accept-revisions
		// default semantics: insertions are accepted into the
		// final document).
		//
		// Process child <w:r> runs as if they were direct
		// children of <w:p> by handing them off to the run
		// parser inline.
		if err := c.revisionInsertion(d, t); err != nil {
			return err
		}

	case "del", "moveFrom":
		// Revision-tracking content wrapper: deletion / move-from.
		// Auto-accept-revisions drops the entire subtree (deleted
		// content is removed from the final document). Per
		// SkippableElements.RevisionInline at lines 213-214 of
		// SkippableElements.java this falls through to the default
		// skip path. The skipElement walker discards the subtree
		// entirely, including any nested <w:r><w:delText>...
		// </w:delText></w:r> runs.
		if err := skipElement(d); err != nil {
			return err
		}

	case "oMathPara", "oMath":
		// Math content (Office Math Markup Language, OMML —
		// ECMA-376 Part 1 §22.1). Word may emit <m:oMathPara>
		// or <m:oMath> as a direct child of <w:p>, not wrapped
		// in <w:r>. Okapi's MathSymbol / MathBlock parsers
		// preserve the entire OMML subtree opaquely — text
		// inside m:t is mathematical typography, not natural
		// language — so we capture the raw XML as a sentinel
		// run (TypeImage) so the writer round-trips the
		// equation byte-for-byte. equation.docx is the
		// canonical fixture.
		raw, err := captureRawElement(d, t)
		if err != nil {
			return err
		}
		c.add(textRun{text: "\u0015", data: raw})

	case "AlternateContent":
		// Paragraph-level mc:AlternateContent (rare but legal:
		// some authoring tools emit it as a <w:p> child rather
		// than a <w:r> child). Same MCE semantics as the
		// run-level handler — keep the wrapper + selected
		// Choice, drop Fallback. ECMA-376 Part 3 §10. See
		// captureAlternateContent for citations. Tagged with the
		// paragraph-level sentinel \u0015 so runToXML emits it
		// without wrapping in <w:r>.
		raw, err := captureAlternateContent(d, t)
		if err != nil {
			return err
		}
		c.add(textRun{text: "\u0015", data: raw})

	case "fldSimple":
		// Simple field — `<w:fldSimple w:instr="...">...</
		// w:fldSimple>` per ECMA-376 Part 1 §17.16.6. Per
		// upstream Okapi the entire fldSimple element is
		// gathered and flushed as a single opaque markup chunk
		// (BlockParser.parse lines 242-250 of okapi/filters/
		// openxml/src/main/java/net/sf/okapi/filters/openxml/
		// BlockParser.java); nothing inside is treated as
		// translatable. Mirror that here: capture the whole
		// element raw and hand it to the block as a
		// SubTypeFieldSimple sentinel so the writer emits it
		// verbatim with no modifications.
		raw, err := captureRawElement(d, t)
		if err != nil {
			return err
		}
		// Protect every nested <w:rPr> inside the captured
		// payload from the writer's stripWMLSkippableElements
		// pass: Okapi's BlockParser routes fldSimple through
		// the gather-events-into-markup path (lines 242-250 of
		// okapi/filters/openxml/src/main/java/net/sf/okapi/
		// filters/openxml/BlockParser.java) which preserves the
		// inner runs verbatim — no skippable-element stripping
		// applied. So inner rPrs that carry only `<w:noProof/>`
		// (e.g. AUTHOR cached-result run in Document-with-
		// formula-and-tabs.docx) need to round-trip with the
		// noProof intact, not stripped + empty-rPr-collapsed.
		raw = protectFieldPayloadFromStripping(raw)
		c.add(textRun{text: "\u0018:fldSimple", data: raw})

	default:
		if err := skipElement(d); err != nil {
			return err
		}
	}
	return nil
}
