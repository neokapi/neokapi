package openxml

// Semantic type constants for OpenXML inline formatting.
// These map OpenXML run properties to the vocabulary system.
const (
	TypeBold          = "fmt:bold"
	TypeItalic        = "fmt:italic"
	TypeUnderline     = "fmt:underline"
	TypeStrikethrough = "fmt:strikethrough"
	TypeSuperscript   = "fmt:superscript"
	TypeSubscript     = "fmt:subscript"
	TypeHyperlink     = "link:hyperlink"
	TypeSmartTag      = "struct:smarttag"
	TypeBreak         = "struct:break"
	TypeTab           = "struct:tab"
	TypeImage         = "media:image"
	TypeFootnoteRef   = "struct:footnote"
	TypeBookmark      = "struct:bookmark"
	// TypeCommentRange tags a <w:commentRangeStart/> or
	// <w:commentRangeEnd/> marker that delimits the run range a
	// comment annotates. ECMA-376 Part 1 §17.13.4.3 / §17.13.4.4
	// (CT_MarkupRangeStart / CT_MarkupRange). Upstream Okapi
	// wordConfiguration.ymlbal lines 59-63 classify both as INLINE
	// markup, so they survive the round-trip as inline placeholders
	// rather than translatable text.
	TypeCommentRange = "struct:commentRange"
	// TypeField is an opaque field-markup chunk: a <w:r> wrapping a
	// <w:fldChar> (begin/separate/end), a <w:r> wrapping <w:instrText>,
	// or a <w:fldSimple>...</w:fldSimple>. Per upstream Okapi
	// (RunParser.parseComplexField, lines 461-542 of
	// okapi/filters/openxml/src/main/java/net/sf/okapi/filters/openxml/
	// RunParser.java; BlockParser.parse for fldSimple, lines 242-250 of
	// BlockParser.java) the entire complex-field structure and every
	// fldSimple is preserved verbatim as markup chunks on the block —
	// only the cached display text inside an *extractable* field code
	// (HYPERLINK et al., per ConditionalParameters.tsComplexField
	// DefinitionsToExtract) is parsed for translation. ECMA-376 Part 1
	// §17.16.5 (fldChar), §17.16.18 (instrText), §17.16.6 (fldSimple).
	TypeField = "struct:field"
	// TypeRawRunMarkup is a verbatim run-child markup chunk that
	// neither carries text nor maps to a structured neokapi span. The
	// reader uses this for elements that ECMA-376 defines as empty
	// run children (CT_Empty descendants) but that don't fit the
	// existing <w:tab/>, <w:br/>, drawing/pict/object envelopes:
	// <w:noBreakHyphen/> (§17.3.3.18) and <w:softHyphen/> (§17.3.3.30).
	// Upstream Okapi RunParser (RunParser.java lines 752-766) routes
	// these to runBuilder.addToMarkup, preserving the element verbatim
	// in the run's body; we mirror that by stashing the literal XML
	// in the Ph's Data field. The writer wraps Data in a <w:r> with
	// the source rPr context, just like <w:tab/>.
	TypeRawRunMarkup = "struct:raw-run-markup"
	// TypeRevisionIns tags a paired-code wrapper for a strict-OOXML
	// `<w:ins>` (revision insertion) or `<w:moveTo>` (revision move-in)
	// element. Per ECMA-376 Part 1 / ISO/IEC 29500-1 §17.13.5.16
	// (CT_RunTrackChange) these wrap inserted runs in tracked-revision
	// content. Upstream Okapi's
	// SkippableElement.RevisionInline.RUN_INSERTED_CONTENT and
	// MOVED_CONTENT_TO bind to the transitional WordprocessingML QName
	// (Namespaces.WordProcessingML.getQName("ins") /
	// .getQName("moveTo") — see Namespaces.java:26 and
	// SkippableElement.java:209-212), so the unwrap-and-keep-children
	// behaviour fires only for the transitional namespace. Strict-OOXML
	// `<w:ins>` (xmlns="http://purl.oclc.org/ooxml/wordprocessingml/main")
	// does NOT match that QName and is preserved verbatim around its
	// inner runs. We model the strict-mode preservation as paired
	// codes — the writer re-emits the captured `<w:ins ...>` start
	// tag and matching `</w:ins>` end tag around the inner content.
	// 859.docx (Strict OOXML) is the canonical fixture: a
	// `<w:ins w:id="0" w:author="User" w:date="…">` wrapping a
	// translatable run survives the round-trip intact.
	TypeRevisionIns = "struct:revision-ins"
	// TypeSDT tags a paired-code wrapper for an inline `<w:sdt>`
	// (Structured Document Tag) element. Per ECMA-376 Part 1 / ISO/IEC
	// 29500-1 §17.5.2 the SDT envelope wraps `<w:sdtPr>`, optional
	// `<w:sdtEndPr>`, and `<w:sdtContent>` around the placeholder
	// content. Upstream Okapi RunContainer (RunContainer.java:97-176)
	// preserves the outer markup as paired startMarkup / endMarkup
	// events around the extracted inner content. We model the
	// preservation as paired codes — the OPEN payload carries
	// `<w:sdt><w:sdtPr>...</w:sdtPr><w:sdtEndPr/><w:sdtContent>` and
	// the CLOSE payload carries `</w:sdtContent></w:sdt>`. 1085.docx
	// is the canonical fixture: an empty-sdtContent SDT must round-
	// trip with all wrapper metadata intact.
	TypeSDT = "struct:sdt"
	// TypeOpaqueParaChild tags a captured opaque element that is a
	// direct child of `<w:p>` rather than `<w:r>` — currently
	// `<m:oMath>` / `<m:oMathPara>` (Office Math Markup, ECMA-376
	// Part 1 §22.1) and paragraph-level `<mc:AlternateContent>`
	// (ECMA-376 Part 3 §10). Upstream Okapi treats these as opaque
	// markup chunks: the entire OMML / AC subtree round-trips
	// byte-for-byte alongside the paragraph's translatable runs
	// (BlockParser routes the events through the gather-into-markup
	// path, BlockParser.java:240-260). The captured XML is stored
	// in Ph.Data; the writer dumps it raw with no `<w:r>` wrapper
	// because `<m:oMath>` and `<mc:AlternateContent>` are direct
	// paragraph-level children. Carrier sentinel: U+0015.
	// Canonical fixture: OpenXML_text_reference_v1_2.docx (an
	// `<m:oMath>` integral equation immediately follows a paragraph's
	// "Here is a math equation:  " text body inside the same `<w:p>`).
	TypeOpaqueParaChild = "struct:opaque-para-child"
	// TypeSMLRunProps tags a paired code carrying the run-property children of
	// a SpreadsheetML rich-text run that the model does not name: <color>,
	// <sz>, <rFont>, <family>, <charset>, <scheme> and whatever else a
	// producer writes (ECMA-376 Part 1 §18.4.7, CT_RPrElt). The named
	// formatting travels beside it as fmt:bold and its siblings, so a
	// translator sees where the colour and the typeface start and stop without
	// the reader having to model either. The open half's Data holds the
	// children's source bytes in source order and the writer replays them into
	// the <rPr> it rebuilds; the close half carries nothing.
	//
	// This is the SpreadsheetML answer to the sidecar the WordprocessingML
	// path uses (openxmlPerRunRPrAnnotationKey, source_rpr.go). A code rather
	// than an annotation, because a shared string's runs are the block's whole
	// content: the run boundary a colour creates IS the inline structure, and
	// an annotation cannot say where in the text it begins.
	TypeSMLRunProps = "fmt:sml-run-props"
	// TypeDMLRunProps tags a paired code carrying a DrawingML run's <a:rPr>
	// (ECMA-376 Part 1 §21.1.2.3.9, CT_TextCharacterProperties) as the source
	// wrote it. The element holds far more than the model names: the language,
	// the size, the spelling and smart-tag flags, a <a:solidFill> colour, a
	// <a:latin> typeface, a <a:hlinkClick>. The named formatting travels
	// beside it as fmt:bold and its siblings, so a translator sees where the
	// bold starts and stops without the reader having to model the rest.
	//
	// Where the SpreadsheetML code carries a list of children, this one
	// carries one element, because a DrawingML run states most of its
	// formatting in attributes on <a:rPr> itself. The writer replays those
	// bytes and reconciles only the named attributes against the codes that
	// are open, so a slide nobody translated goes back byte for byte and a
	// translator who turns bold off still gets b="1" removed.
	TypeDMLRunProps = "fmt:dml-run-props"
)

// AttrSMLRPr is the run-attribute key under which a CT_Rst code carries the
// source bytes of the <rPr> child it stands for.
//
// The bytes travel here rather than in the code's Data because Data is what a
// writer replays when it does not recognise a code's type: the HTML export
// echoes any Data that starts with "<" (core/formats/html/semantic.go), which
// is right for a captured HTML tag and wrong for `<sz val="12"/>`. An
// attribute key no other format reads cannot leak, and the SpreadsheetML
// writer reads it by name.
const AttrSMLRPr = "openxml:rpr"

// AttrDMLRPr is the run-attribute key under which a DrawingML code carries the
// source bytes of the <a:rPr> it stands for. It travels on an attribute for the
// same reason AttrSMLRPr does: Data is what a writer replays for a code whose
// type it does not know, and `<a:rPr lang="en-US"/>` is not markup any other
// format should echo.
const AttrDMLRPr = "openxml:dml-rpr"

// SubType constants provide format-specific refinement.
const (
	SubTypeSMLRunProps = "openxml:rPr"
	SubTypeDMLRunProps = "openxml:a:rPr"
	// SubTypeDMLField tags a captured <a:fld>, the DrawingML text field that
	// holds a slide number or a date (ECMA-376 Part 1 §21.1.2.2.4). Its text is
	// generated by the presentation, so the element travels whole.
	SubTypeDMLField = "openxml:a:fld"
	// SubTypeDMLParaChild tags any other direct child of <a:p> the reader
	// captured rather than modelled, such as <a:m> (§21.1.2.2.7) or a
	// paragraph-level <mc:AlternateContent>.
	SubTypeDMLParaChild  = "openxml:a:p-child"
	SubTypeBold          = "openxml:b"
	SubTypeItalic        = "openxml:i"
	SubTypeUnderline     = "openxml:u"
	SubTypeStrikethrough = "openxml:strike"
	SubTypeSuperscript   = "openxml:superscript"
	SubTypeSubscript     = "openxml:subscript"
	SubTypeHyperlink     = "openxml:hyperlink"
	SubTypeSmartTag      = "openxml:smartTag"
	SubTypeBreak         = "openxml:br"
	SubTypeTab           = "openxml:tab"
	// SubTypeBreakStandalone tags a <w:br/> that began a fresh source
	// <w:r> (no preceding text/tab/break in the same <w:r>). The writer
	// must close any open run BEFORE emitting this break so the source
	// run boundary survives the round-trip. Mirrors upstream Okapi
	// RunBuilder (okapi/filters/openxml/RunBuilder.java:73-188) which
	// keeps each <w:br/> Markup chunk anchored to its own source
	// RunBuilder; RunMerger does not collapse break-bearing runs across
	// source <w:r> boundaries (RunMerger.java:156-229). Per ECMA-376-1
	// §17.3.3.1, <w:br/> is a run child whose containing <w:r> defines
	// its rPr context — moving it into the previous text's <w:r>
	// rewrites that envelope (1421-line-break.docx).
	SubTypeBreakStandalone = "openxml:br:standalone"
	// SubTypeTabStandalone is the analogue for <w:tab/>: a tab that
	// began a fresh source <w:r>. Defined for symmetry with
	// SubTypeBreakStandalone but currently never set — upstream
	// Okapi RunMerger fuses adjacent same-rPr runs across <w:tab/>
	// boundaries (Document-with-tabs.docx: `<r>Before</r>
	// <r><tab/>after</r>` merges to `<r><t>Before</t><tab/><t>after
	// </t></r>`), so the writer's inline-into-run path already
	// matches the reference output without a boundary marker.
	// ECMA-376-1 §17.3.3.31. Reserved for future use should a fixture
	// emerge that needs the same boundary semantics for tabs.
	SubTypeTabStandalone = "openxml:tab:standalone"
	SubTypeImage         = "openxml:drawing"
	// SubTypeImageInline tags a drawing/pict/object/AlternateContent/ruby
	// Ph that did NOT begin its source <w:r> — text or other content
	// preceded it inside the same <w:r>. The writer's TypeImage emit can
	// fuse such Ph chunks back into a still-open <w:r> from a preceding
	// text run when both sides have rPr-empty, mirroring upstream Okapi
	// RunMerger which keeps the original <w:r> envelope intact across the
	// embedded body chunks. Default SubTypeImage means the drawing began
	// a fresh source <w:r> and must emit its own envelope. Fixture
	// gettysburg_en.docx P3 source authors
	// `<w:r><w:rPr/><w:t>N</w:t><w:drawing>...</w:drawing></w:r>` — the
	// drawing carries SubTypeImageInline so the writer keeps it inside
	// the open <w:r> next to the "N" text.
	SubTypeImageInline       = "openxml:drawing:inline"
	SubTypeFootnoteRef       = "openxml:footnoteRef"
	SubTypeBookmarkStart     = "openxml:bookmarkStart"
	SubTypeBookmarkEnd       = "openxml:bookmarkEnd"
	SubTypeCommentRangeStart = "openxml:commentRangeStart"
	SubTypeCommentRangeEnd   = "openxml:commentRangeEnd"
	// SubTypeFieldChar tags a captured <w:r> that wraps a complex-field
	// fldChar marker (begin/separate/end) or an instrText element.
	// SubTypeFieldSimple tags a captured <w:fldSimple> element.
	SubTypeFieldChar   = "openxml:fldChar"
	SubTypeFieldSimple = "openxml:fldSimple"
	// SubTypeNoBreakHyphen / SubTypeSoftHyphen / SubTypeCR identify the
	// CT_Empty run-children covered by TypeRawRunMarkup (ECMA-376-1
	// §17.3.3.18, §17.3.3.30, and §17.3.3.4 respectively). Stored on
	// the Ph so future writers can branch on the specific element type
	// without re-parsing Ph.Data.
	SubTypeNoBreakHyphen = "openxml:noBreakHyphen"
	SubTypeSoftHyphen    = "openxml:softHyphen"
	SubTypeCR            = "openxml:cr"
	// SubTypeSymbol tags a `<w:sym>`, a character of a symbol font. Its Ph.Data
	// starts with the source run's own `<w:rPr>`, when that run has one, and the
	// writer gives it a `<w:r>` with nothing added.
	SubTypeSymbol = "openxml:sym"
	// SubTypeBidi tags a `<w:bidi>` element that appears as a DIRECT
	// child of `<w:r>` (rather than its schema-correct position inside
	// `<w:rPr>`). ECMA-376-1 §17.3.1.6 defines `<w:bidi>` as a CT_OnOff
	// child of CT_RPr (run properties); however real-world authored
	// .docx files (e.g. 899.docx) place it as a direct CT_R child
	// between the `<w:r>` start tag and `<w:rPr>`. Upstream Okapi
	// RunParser preserves it via the generic markup branch
	// (RunParser.java:815 — `runBuilder.addToMarkup(e)`) and emits it
	// alongside the run's text inside the same `<w:r>` envelope. We
	// piggy-back on TypeRawRunMarkup with this subtype so the writer
	// can leave the `<w:r>` open after emitting the bidi markup,
	// allowing a following same-source-run text to fuse via the
	// inRunNoText path. The element carries no children and has at
	// most a `w:val` attribute (CT_OnOff).
	SubTypeBidi = "openxml:bidi"
	// SubTypeRevisionIns / SubTypeRevisionMoveTo distinguish the two
	// element variants paired-coded by TypeRevisionIns. ECMA-376-1
	// §17.13.5.16 (<w:ins> CT_RunTrackChange) and §17.13.5.25
	// (<w:moveTo> CT_RunTrackChange) share the same content model.
	SubTypeRevisionIns    = "openxml:ins"
	SubTypeRevisionMoveTo = "openxml:moveTo"
	// SubTypeSDT tags the standard inline `<w:sdt>` paired-code wrapper
	// emitted by parseInlineSDT for SDTs whose source carried a
	// `<w:sdtContent>` element (open or self-closing).
	SubTypeSDT = "openxml:sdt"
	// SubTypeSDTNoContent tags an inline `<w:sdt>` whose source had
	// no `<w:sdtContent>` child at all. Per ECMA-376-1 §17.5.2 this is
	// schema-questionable but observed in the wild; the close payload
	// is a synthesised `</w:sdt>` rather than `</w:sdtContent></w:sdt>`.
	SubTypeSDTNoContent = "openxml:sdt-no-content"
	// SubTypeOMath tags an `<m:oMath>` or `<m:oMathPara>` payload
	// captured under TypeOpaqueParaChild. ECMA-376 Part 1 §22.1
	// (Office Math Markup Language).
	SubTypeOMath = "openxml:oMath"
	// SubTypeAlternateContentParaChild tags a paragraph-level
	// `<mc:AlternateContent>` payload captured under
	// TypeOpaqueParaChild. ECMA-376 Part 3 §10 (Markup Compatibility
	// & Extensibility) — the AC envelope sits as a direct `<w:p>`
	// child rather than under a `<w:r>`.
	SubTypeAlternateContentParaChild = "openxml:alternateContent:para-child"
)
