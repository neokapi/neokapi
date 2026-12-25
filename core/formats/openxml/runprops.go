package openxml

import (
	"encoding/xml"
	"slices"
	"strings"
)

// runProps holds normalized run properties extracted from <w:rPr>.
type runProps struct {
	// lang is the run's <w:lang w:val>, for the language span fact the
	// paragraph records. It takes no part in equal, isEmpty or merging, so
	// it never changes how runs are coalesced or written.
	lang string
	// look is what the run states of its colours and its size, for what the
	// paragraph records about how it looks. Nil where it states nothing. Like
	// lang it takes no part in equal, isEmpty or merging.
	look *runLook
	bold bool
	// boldXML preserves the source serialisation of an explicit-on
	// `<w:b ...>` toggle (e.g. `<w:b w:val="1"/>`). Empty means the
	// source authored the bare on-form `<w:b/>` (or the run has no
	// bold). Per ECMA-376-1 §17.3.2.1 (CT_OnOff <w:b>) the bare
	// element and val="1"/"true"/"on" are equivalent ON states, but
	// upstream Okapi preserves the source form across the
	// round-trip (RunProperties.minified() retains the captured
	// RunProperty's exact QName + attributes; RunProperties.java:
	// 497-540). 830-2.docx and 830-6.docx are the canonical
	// fixtures: hyperlink-display runs author `<w:b w:val="1"/>`,
	// reference output preserves it.
	boldXML string
	italic  bool
	// italicXML mirrors boldXML for <w:i> per ECMA-376-1 §17.3.2.13
	// (CT_OnOff <w:i>).
	italicXML string
	underline string // "single", "double", etc. — empty means none
	strike    bool
	vertAlign string // "superscript", "subscript", or ""
	vanish    bool   // hidden text
	// vanishXML mirrors boldXML/italicXML for `<w:vanish>` per
	// ECMA-376-1 §17.3.2.42 (CT_OnOff). When the source authored an
	// explicit-on form (e.g. `<w:vanish w:val="on"/>` /
	// `<w:vanish w:val="1"/>` / `<w:vanish w:val="true"/>`), this
	// preserves the source serialisation so the writer can re-emit
	// the original form. Empty means the source authored the bare
	// `<w:vanish/>` (or vanish=false). Per ECMA-376-1 §17.3.2.1
	// (CT_OnOff) the bare element and val="1"/"true"/"on" are
	// equivalent ON states, but upstream Okapi's RunProperties.
	// minified() preserves the source RunProperty's exact QName +
	// attributes (RunProperties.java:497-540). Fixture
	// HiddenTablesApachePoi.docx authors `<w:vanish w:val="on"/>`
	// on the hidden table runs; the WSO post-pass lifts vanish into
	// a synthesised pStyle and the bridge preserves the explicit-on
	// form there.
	vanishXML  string
	fontName   string // primary font name from <w:rFonts> (ascii or hAnsi)
	fontNameCS string // complex script font name
	fontNameEA string // East Asian font name
	otherXML   string // serialized non-formatting properties we preserve but don't compare
	// rPrChildren is the ordered list of <w:rPr> child element
	// serializations as they appeared on the source <w:r>, used to
	// preserve per-run rPr through the writer (#592).
	//
	// Each entry is a fully-formed XML fragment for one rPr child
	// (e.g. `<w:rStyle w:val="Emphasis"/>`,
	// `<w:color w:val="FF0000"/>`, `<w:sz w:val="24"/>`). The toggle
	// children that the writer reconstructs from PcOpen/PcClose runs
	// (b, i, u, strike, vertAlign, vanish) are EXCLUDED from this
	// list to avoid double-emission. Bowrain Issue #592 + ECMA-376-1
	// §17.3.2.30.
	rPrChildren []rPrChild
	// rPrOff holds the properties the run states at their default value: a
	// toggle that is off, no underline, black text. The run says so because
	// its style says otherwise, so a translation has to say it too. They take
	// no part in comparing or merging runs, nor in the codes of a block: two
	// texts that differ in nothing else are one text run.
	rPrOff []rPrChild
	// smlRPr is the ordered list of a SpreadsheetML rich-text run's <rPr>
	// children as the source wrote them, INCLUDING the toggles, which is what
	// separates it from rPrChildren.
	//
	// The two are not interchangeable. rPrChildren holds WordprocessingML,
	// spelled with the "w:" prefix and with the toggles removed because the
	// WML writer rebuilds those from the model's codes. SpreadsheetML has no
	// prefix on these elements (ECMA-376 Part 1 §18.4.7, CT_RPrElt), and its
	// writer replays each child's own bytes rather than synthesising them, so
	// the toggles have to be here for `<u val="double"/>` to survive.
	//
	// Populated only by parseSMLRunProps; nil on every WordprocessingML run.
	smlRPr []rPrChild
	// dmlRPr is a DrawingML run's <a:rPr> element as the source wrote it,
	// start tag, attributes, children and all (ECMA-376 Part 1 §21.1.2.3.9).
	//
	// DrawingML states most of a run's formatting in attributes on <a:rPr>
	// rather than in child elements, so there is no per-child list to keep the
	// way smlRPr does: the element travels whole and the writer rewrites only
	// the attributes the model names.
	//
	// Populated only by the DrawingML reader; empty on every other run.
	dmlRPr string
}

// rPrChild captures one <w:rPr> child element by its local name and
// raw XML serialization. Identity for "common rPr across runs"
// detection is by exact xml-string equality (matching upstream Okapi
// StyleOptimisation.commonRunPropertiesOf, which compares Property
// instances by Object.equals on serialized form — see
// StyleOptimisation.java lines 204-237 of the openxml-filter source).
//
// The xml field stores the element with WML's "w:" prefix (NOT the
// full namespace URI Go's encoding/xml hands back via Name.Space).
// This is required so the writer can re-emit the element directly into
// document.xml, which uses the "w:" prefix throughout.
type rPrChild struct {
	name string // local element name, e.g. "rStyle", "color", "sz"
	xml  string // raw XML serialization, e.g. `<w:color w:val="FF0000"/>`
}

// equal returns true if two runProps produce the same visual formatting
// at the level of toggle props + primary font name. Font names are
// compared when set (for font mapping merging).
//
// equal INTENTIONALLY ignores rPrChildren (rStyle, color, sz, lang,
// highlight, etc.) because its callers — the open/close PcOpen/PcClose
// emitter loops in wml.go (~line 2198), sml.go (~line 376), and
// dml.go (~line 276) — only emit toggle markers. Non-toggle rPr
// children are carried through the per-source-run rPr sidecar (#592),
// not through the toggle Spans.
//
// For the stricter "should two runs be coalesced into one merged run"
// check used by mergeRuns, see equalIncludingChildren below — that
// mirrors upstream Okapi RunMerger.canRunPropertiesBeMerged
// (RunMerger.java:156-229) which compares EVERY RunProperty, not just
// toggles.
func (rp runProps) equal(other runProps) bool {
	return rp.bold == other.bold &&
		rp.italic == other.italic &&
		rp.underline == other.underline &&
		rp.strike == other.strike &&
		rp.vertAlign == other.vertAlign &&
		rp.vanish == other.vanish &&
		rp.fontName == other.fontName
}

// equalIncludingChildren reports whether two runProps are equivalent
// across the FULL rPr — toggles AND non-toggle children (rStyle, color,
// sz, lang, highlight, …).
//
// Mirrors upstream Okapi RunMerger.canRunPropertiesBeMerged
// (RunMerger.java:156-229): if any RunProperty differs (toggle OR
// non-toggle), runs cannot be coalesced. Per ECMA-376-1 §17.3.2,
// heterogeneous rPr means heterogeneous runs.
//
// This is the gate used by mergeRuns to keep the per-source-run rPr
// sidecar's run-count aligned with the merged-run count: when source
// runs carried different rPrChildren, mergeRuns must NOT collapse them
// into one merged run, otherwise the sidecar count and the merged-run
// count drift apart and Phase 2's alignment guard nils the sidecar
// (regression-free fallback).
//
// rPrChildren is compared as an ordered list of (name, xml) pairs.
// Order matters because parseRunProps preserves the source rPr child
// order, and upstream RunBuilder also keeps RunProperty order — two
// runs whose children differ only by ordering are unusual in
// well-formed WPML but, when they occur, upstream's filteredBy/contains
// also implicitly respects the property identity so order-equality is
// a safe overconstraint.
func (rp runProps) equalIncludingChildren(other runProps) bool {
	if !rp.equal(other) {
		return false
	}
	if len(rp.rPrChildren) != len(other.rPrChildren) {
		return false
	}
	for i, c := range rp.rPrChildren {
		oc := other.rPrChildren[i]
		if c.name != oc.name || c.xml != oc.xml {
			return false
		}
	}
	return true
}

// canBeMergedWithTexts is the text-aware variant of canBeMergedWith.
// When either side's text is whitespace-only (or empty), per upstream
// Okapi RunFonts.canContentCategoriesBeMerged (RunFonts.java:211-230)
// the whitespace run has no detected content categories and its
// rFonts attributes are "irrelevant" for any script category — the
// shared-attribute byte-equality requirement relaxes per category.
// Concretely: if A's text is Latin-only and B's text is whitespace,
// B's `w:ascii` value can differ from A's `w:ascii` because B has no
// Latin chars that "use" the ascii font category. The merged result
// keeps A's value for the category (mergeRFontsXMLTextAware below).
//
// rText / otherText are the source text bodies of the two runs (the
// raw `<w:t>` payload, NOT the post-merge concatenation). Sentinels
// (tab, image, …) and line-breaks should be filtered out by the
// caller — they don't pass through the rFonts merge anyway because
// mergeRuns refuses to fuse them with text runs.
//
// Mirrors upstream Okapi RunFonts.canBeMerged + RunFonts.merge
// (RunFonts.java:190-315) where the per-category gate consults
// `containsDetected(category)` on each side; an "undetected" run
// on either side allows the merge for that category.
//
// Used by mergeRuns to fuse adjacent runs where one is a
// whitespace-only spacer between two text bodies sharing the same
// rPr otherwise (1200-1.docx canonical: a Times-ascii space run
// between two Georgia-ascii text runs both carrying b/bCs +
// matching color/sz/lang).
func (rp runProps) canBeMergedWithTexts(other runProps, rText, otherText string) bool {
	if !rp.equalTextAware(other, rText, otherText) {
		return false
	}
	// A SpreadsheetML rich-text run keeps every <rPr> child it was read with,
	// so two runs merge only when those match. Both sides are nil on a
	// WordprocessingML run, where the rPrChildren gate below decides.
	if !rp.smlRPrEqual(other) {
		return false
	}
	// The same rule for a DrawingML run, which keeps its whole <a:rPr>: two
	// runs that differ only in size or colour are different runs, and merging
	// them is how a slide lost both.
	if rp.dmlRPr != other.dmlRPr {
		return false
	}
	return rPrChildrenMergeableTexts(rp.rPrChildren, other.rPrChildren, rText, otherText)
}

// equalTextAware reports whether two runProps have equal toggle state
// AND compatible fontName (per the script-detection relaxation). Toggles
// (bold/italic/underline/strike/vertAlign/vanish) must match — they
// affect every character regardless of script. The fontName check
// follows the same whitespace-only relaxation as rFontsMergeableTexts:
// when one side's text is undetected (whitespace/empty), its fontName
// is "irrelevant" — upstream Okapi RunFonts.merge resolves to the
// detected side's value (RunFonts.java:267-315).
//
// Used by canBeMergedWithTexts to allow merging a text+space sequence
// where the space's rFonts ascii/hAnsi differs from the surrounding
// text (1200-1.docx canonical case).
func (rp runProps) equalTextAware(other runProps, rText, otherText string) bool {
	if rp.bold != other.bold ||
		rp.italic != other.italic ||
		rp.underline != other.underline ||
		rp.strike != other.strike ||
		rp.vertAlign != other.vertAlign ||
		rp.vanish != other.vanish {
		return false
	}
	if rp.fontName == other.fontName {
		return true
	}
	// fontName differs. Defer to the per-content-category rFonts gate
	// (rFontsMergeableTexts) — that's the authoritative compatibility
	// test and handles every case fontName covers and more: theme/direct
	// cross-equivalence, per-side script detection, and the
	// "moot attribute on a side that doesn't use that category"
	// relaxation. Returning true here lets canBeMergedWithTexts proceed
	// to rPrChildrenMergeableTexts which will either confirm or refuse
	// the merge.
	//
	// The previous gate refused the merge when fontName differed AND
	// neither side was whitespace-only, blocking 851.docx / br2.docx
	// where one side lacked rFonts entirely and the other side's
	// rFonts attributes referenced categories its own text didn't use
	// (e.g. R4 ascii=Far East on text "国" which is EAST_ASIAN, not
	// ASCII). Per upstream Okapi RunFonts.canContentCategoriesBeMerged
	// (RunFonts.java:211-230) such attributes are mergeable because
	// containsDetected(category)=false on the asserting side.
	//
	// FontThemeOverFont.docx canonical: R1 fontName="minorHAnsi" (from
	// direct ascii), R3 fontName="Times New Roman" (from direct ascii)
	// — R3 also carries asciiTheme="minorHAnsi" which dominates per
	// ECMA-376-1 §17.3.2.26, so the effective Latin font is the same
	// on both sides and the per-category gate confirms the merge.
	return true
}

// rPrChildrenMergeableTexts is the text-aware variant of
// rPrChildrenMergeable. Same contract for non-rFonts children, but
// the rFonts compatibility check passes the run texts so the
// per-attribute gate can allow undetected-category divergence per
// upstream Okapi RunFonts.canContentCategoriesBeMerged
// (RunFonts.java:211-230). See canBeMergedWithTexts for the
// rationale.
//
// Asymmetric rFonts relaxation: when one side has NO rPr children and
// the other side has ONLY an rFonts entry, the merge is allowed iff
// the empty-rPr side's text has no detected script categories
// (whitespace-only or empty). Per ECMA-376-1 §17.3.2.26 (CT_Fonts),
// rFonts categories (ASCII, hAnsi/HighAnsi, cs/ComplexScript,
// eastAsia/EastAsian) only apply to characters in their respective
// Unicode ranges. An undetected-text side has no character that
// "uses" any rFonts category — its inherited rFonts (whatever the
// style chain assigns) is moot for its actual glyph rendering. This
// mirrors upstream Okapi RunFonts.canContentCategoriesBeMerged
// (RunFonts.java:211-230) where `containsDetected(category)=false`
// on a whitespace run allows the asserting side's value to carry
// through.
//
// For runs with detected text and empty rPrChildren, native cannot
// know the inherited rFonts (it reads no properties from a style), so
// those cases continue to refuse the merge. Fixture
// 851.docx — runs with empty rPr inheriting Normal style's
// `<w:rFonts w:ascii="Courier New"/>` adjacent to runs with direct
// `<w:rFonts w:ascii="Far East"/>` over East-Asian text — is the
// canonical case that would benefit from full inherited-rFonts
// materialisation in mergeRuns. See PARITY_NOTES.md / openxml issue
// tracker for the broader fix.
func rPrChildrenMergeableTexts(a, b []rPrChild, aText, bText string) bool {
	if len(a) != len(b) {
		return rPrChildrenMergeableAsymRFonts(a, b, aText, bText)
	}
	aOther, aFonts := splitRFonts(a)
	bOther, bFonts := splitRFonts(b)
	if len(aOther) != len(bOther) {
		return false
	}
	for i, c := range aOther {
		oc := bOther[i]
		if c.name != oc.name || c.xml != oc.xml {
			return false
		}
	}
	if aFonts == nil || bFonts == nil {
		return true
	}
	return rFontsMergeableTexts(aFonts.xml, bFonts.xml, aText, bText)
}

// rPrChildrenMergeableAsymRFonts handles the narrow asymmetric case
// where one side has 0 rPr children and the other has exactly 1
// rFonts entry. The merge is allowed iff the empty-rPr side's text
// has no detected script categories — its inherited rFonts is moot
// for its actual content per ECMA-376-1 §17.3.2.26.
//
// Used as the slow-path fallback when the fast-path
// `len(a) != len(b)` check would otherwise reject. Returns false for
// every other asymmetry (rPr lists differing in any non-rFonts
// child) — those are real RunProperty disagreements per upstream
// Okapi RunMerger.canRunPropertiesBeMerged (RunMerger.java:156-229).
func rPrChildrenMergeableAsymRFonts(a, b []rPrChild, aText, bText string) bool {
	var rFontsSide []rPrChild
	var emptyText string
	switch {
	case len(a) == 0 && len(b) == 1:
		rFontsSide = b
		emptyText = aText
	case len(b) == 0 && len(a) == 1:
		rFontsSide = a
		emptyText = bText
	default:
		return false
	}
	if rFontsSide[0].name != "rFonts" {
		return false
	}
	// Per ECMA-376-1 §17.3.2.26, rFonts categories only apply to
	// characters in their respective Unicode ranges. An undetected
	// text side has no character that "uses" any rFonts category, so
	// its inherited (chain) rFonts is moot — the merge is safe under
	// the same script-relaxation principle that already governs the
	// equal-length path. Mirrors upstream Okapi
	// RunFonts.canContentCategoriesBeMerged (RunFonts.java:211-230)
	// where `containsDetected(category)=false` on a whitespace run
	// allows the asserting side's value to win.
	if detectScriptCategories(emptyText) != 0 {
		return false
	}
	return true
}

// rFontsMergeableTexts is the text-aware variant of rFontsMergeable.
// When a shared attribute has different values across the two runs,
// the merge is allowed iff at least one side has NO text in the
// content category the attribute addresses (per ECMA-376-1
// §17.3.2.26: ascii→Latin/Basic, hAnsi→High ANSI, cs→Complex Script,
// eastAsia→East Asian).
//
// Native lacks the full ContentCategoriesDetection state machine, so
// the approximation is: a run whose text is empty or whitespace-only
// has no detected content category for ANY script — the rFonts
// attributes from the other side carry through. Mirrors upstream
// Okapi RunFonts.canContentCategoriesBeMerged (RunFonts.java:211-230)
// where `containsDetected(category)` is false on a whitespace-only
// run (whitespace is not "in" any script range).
//
// For richer runs (mixed scripts), the per-attribute byte-equality
// path applies unchanged — over-conservative compared to upstream's
// full content-category detection but never invents a merge that
// upstream wouldn't.
func rFontsMergeableTexts(aXML, bXML, aText, bText string) bool {
	aAttrs, ok := parseRFontsAttrs(aXML)
	if !ok {
		return false
	}
	bAttrs, ok := parseRFontsAttrs(bXML)
	if !ok {
		return false
	}
	aMap := make(map[string]string, len(aAttrs))
	for _, a := range aAttrs {
		aMap[a.name] = a.value
	}
	bMap := make(map[string]string, len(bAttrs))
	for _, b := range bAttrs {
		bMap[b.name] = b.value
	}
	aCats := detectScriptCategories(aText)
	bCats := detectScriptCategories(bText)
	aAnyDetected := aCats != 0
	bAnyDetected := bCats != 0
	// Per-content-category mergeability — mirrors upstream Okapi
	// RunFonts.canContentCategoriesBeMerged (RunFonts.java:211-230).
	// For each content category C ∈ {ASCII, HIGH_ANSI, COMPLEX_SCRIPT,
	// EAST_ASIAN} the effective rFonts value is themeC when present,
	// else directC. Per Java's `containsDetected(C)` semantics, a side
	// "owns" category C iff its text contains characters that fall in
	// the C Unicode range. The four conditional branches at
	// RunFonts.java:217-228 then require equality of effective values
	// only when both sides own C; otherwise the gate falls through to
	// the default `return true`.
	//
	// Two runs can merge on category C when:
	//   - neither side has any attribute for C (no conflict), OR
	//   - both sides' effective values are equal, OR
	//   - at most one side detects C (the asserting side's value wins
	//     in mergeContentCategories — no contradiction).
	//
	// Native's per-character detectScriptCategories matches Okapi's
	// ContentCategoriesDetection.Default Unicode ranges, so we can
	// answer containsDetected(C) directly per side.
	//
	// The theme/direct cross-equivalence is required by FontThemeOverFont.docx:
	// run "Hello" has `ascii=minorHAnsi`; run "World" has
	// `ascii="Times New Roman", asciiTheme=minorHAnsi`. Per
	// ECMA-376-1 §17.3.2.26 (CT_Fonts) `asciiTheme` resolves to the
	// active theme's `minorHAnsi` font, taking precedence over the
	// direct `ascii` attribute. Effective ASCII values are equal
	// (both resolve to minorHAnsi) so upstream merges the runs.
	for _, pair := range rFontsThemePairs {
		aDirect, aHasDirect := aMap[pair.direct]
		aTheme, aHasTheme := aMap[pair.theme]
		bDirect, bHasDirect := bMap[pair.direct]
		bTheme, bHasTheme := bMap[pair.theme]
		// Effective value: theme dominates direct.
		var aEff, bEff string
		var aHas, bHas bool
		switch {
		case aHasTheme:
			aEff = aTheme
			aHas = true
		case aHasDirect:
			aEff = aDirect
			aHas = true
		}
		switch {
		case bHasTheme:
			bEff = bTheme
			bHas = true
		case bHasDirect:
			bEff = bDirect
			bHas = true
		}
		if !aHas || !bHas {
			continue
		}
		if aEff == bEff {
			continue
		}
		// Effective category values differ. Per upstream's
		// canContentCategoriesBeMerged, the merge is allowed unless
		// BOTH sides have detected the category.
		cat := scriptCategoryForRFontsAttr(pair.direct)
		aDetectsCat := aCats.has(cat)
		bDetectsCat := bCats.has(cat)
		if aDetectsCat && bDetectsCat {
			return false
		}
		// One or zero sides detect this category — the asserting side's
		// value wins in mergeContentCategories. Allow merge.
		_ = aAnyDetected
		_ = bAnyDetected
	}
	// Non-font rFonts attributes (everything except ascii/hAnsi/cs/
	// eastAsia and their theme siblings + hint, which is handled
	// below). These have no theme/direct equivalence; differing values
	// are blockers unless one side has no text at all (no script
	// detection possible).
	categoryAttrs := rFontsCategoryAttrSet()
	for name, aV := range aMap {
		if name == "w:hint" || name == "hint" {
			continue
		}
		if categoryAttrs[name] {
			continue
		}
		bV, has := bMap[name]
		if !has {
			continue
		}
		if aV == bV {
			continue
		}
		// No clear category mapping for non-category rFonts attributes —
		// fall back to the prior "any-side-undetected" relaxation.
		if !aAnyDetected || !bAnyDetected {
			continue
		}
		return false
	}
	// Hint compatibility: only relax the one-sided-hint blocker
	// when the SIDE THAT CARRIES THE HINT is undetected (so its
	// hint references no real script category in the run text).
	// Mirrors upstream Okapi RunFonts.canHintsBeMerged
	// (RunFonts.java:232-248): when one side has hint=X and the
	// other doesn't, the merge is allowed iff the hint-bearing
	// side does NOT contain text in the script category X. For
	// native, we approximate "doesn't contain text in any script"
	// as "whitespace-only or empty" — sufficient for the spacer-
	// run cases (1200-1.docx) without breaking Arabic-with-hint vs
	// space-no-hint adjacent fixtures (1385-whitespace-styles.docx)
	// where the hint-bearing side carries genuine CS text.
	aHasHint := hasHintAttr(aMap)
	bHasHint := hasHintAttr(bMap)
	if aHasHint != bHasHint {
		// Content-category-aware hint merging — mirrors upstream
		// Okapi RunFonts.canHintsBeMerged (RunFonts.java:232-248).
		// When one side has hint=X and the other doesn't, the merge
		// is allowed iff the hint-bearing side does NOT contain a
		// content category corresponding to X.
		// `contentCategoriesByHints` mapping (RunFonts.java:73-78):
		//   hint=eastAsia → check {EAST_ASIAN_THEME, EAST_ASIAN}
		//   hint=cs       → check {COMPLEX_SCRIPT_THEME, COMPLEX_SCRIPT}
		//   hint=default  → check {HIGH_ANSI_THEME, HIGH_ANSI}
		//
		// Two relaxations apply:
		//   - The hint-bearing side's text is undetected
		//     (whitespace/empty) — the hint references no script
		//     category in any of its text.
		//   - The hint-bearing side has NO font attribute in the
		//     hint's content-category slot (per
		//     containsContentCategoryFor at RunFonts.java:250-257).
		//     E.g. hint="eastAsia" + ascii=X but no eastAsia/
		//     eastAsiaTheme — the hint is moot because no
		//     East-Asian-category font is asserted.
		//
		// Fixture document-with-run-fonts-variations.docx: R0 has
		// `<w:rFonts ascii="Courier New" hint="eastAsia"/>` (no
		// eastAsia direct/theme attribute), R1 has
		// `<w:rFonts ascii="Courier New"/>`. The hint references
		// EAST_ASIAN but R0 has no East-Asian font slot — upstream
		// canHintsBeMerged returns true.
		hintSideMap := aMap
		hintSideAnyDetected := aAnyDetected
		hintSideCats := aCats
		if bHasHint {
			hintSideMap = bMap
			hintSideAnyDetected = bAnyDetected
			hintSideCats = bCats
		}
		if !hintSideAnyDetected {
			return true
		}
		if !hintSideHasContentCategorySlot(hintSideMap) {
			return true
		}
		// Per upstream Okapi RunFonts.canHintsBeMerged the hint-bearing
		// side is allowed when its text doesn't fall in the hint's
		// content category slot. Approximation: when the hint references
		// category C and the side's text doesn't detect C, the hint is
		// moot for the merge.
		if !hintSideTextDetectsHintCategory(hintSideMap, hintSideCats) {
			return true
		}
		return false
	}
	return true
}

// hintSideHasContentCategorySlot reports whether the rFonts attribute
// map carries a font attribute in the content-category slot that the
// `hint` attribute references. Mirrors upstream Okapi
// RunFonts.containsContentCategoryFor (RunFonts.java:250-257) + the
// contentCategoriesByHints mapping (RunFonts.java:73-78):
//
//	hint="eastAsia" → check eastAsia / eastAsiaTheme
//	hint="cs"       → check cs / cstheme
//	hint="default"  → check hAnsi / hAnsiTheme
//
// Returns false when the hint attribute is absent (the caller should
// have gated on hasHintAttr before reaching here).
func hintSideHasContentCategorySlot(m map[string]string) bool {
	hint := m["w:hint"]
	if hint == "" {
		hint = m["hint"]
	}
	if hint == "" {
		return false
	}
	switch hint {
	case "eastAsia":
		return mapHasAny(m, "w:eastAsia", "w:eastAsiaTheme", "eastAsia", "eastAsiaTheme")
	case "cs":
		return mapHasAny(m, "w:cs", "w:cstheme", "cs", "cstheme")
	case "default":
		return mapHasAny(m, "w:hAnsi", "w:hAnsiTheme", "hAnsi", "hAnsiTheme")
	}
	// Unknown hint value — conservative: assume it's relevant.
	return true
}

// mapHasAny reports whether m contains any of the listed keys with a
// non-empty value.
func mapHasAny(m map[string]string, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != "" {
			return true
		}
	}
	return false
}

// scriptCategoryForRFontsAttr maps an rFonts direct attribute name
// (ascii, hAnsi, cs, eastAsia — with or without "w:" prefix) to the
// scriptCategorySet bit it addresses per ECMA-376-1 §17.3.2.26
// (CT_Fonts). Theme attribute names (asciiTheme, hAnsiTheme, cstheme,
// eastAsiaTheme) are also accepted and resolve to the same category.
// Returns 0 for unknown / non-category attributes.
func scriptCategoryForRFontsAttr(name string) scriptCategorySet {
	switch name {
	case "w:ascii", "ascii", "w:asciiTheme", "asciiTheme":
		return scriptASCII
	case "w:hAnsi", "hAnsi", "w:hAnsiTheme", "hAnsiTheme":
		return scriptHighAnsi
	case "w:cs", "cs", "w:cstheme", "cstheme":
		return scriptComplex
	case "w:eastAsia", "eastAsia", "w:eastAsiaTheme", "eastAsiaTheme":
		return scriptEastAsian
	}
	return 0
}

// hintSideTextDetectsHintCategory reports whether the hint-bearing
// side's text falls in the content category referenced by its `hint`
// attribute. Mirrors the conjunction of upstream Okapi's
// `containsDetected(category)` check: a hint is mergeable when the
// asserting side has the slot AND has detected text in that category.
//
// `contentCategoriesByHints` mapping (RunFonts.java:73-78):
//
//	hint="eastAsia" → EAST_ASIAN
//	hint="cs"       → COMPLEX_SCRIPT
//	hint="default"  → HIGH_ANSI
//
// When the hint references a category the text doesn't trigger, the
// hint is moot and the merge can proceed. Used by rFontsMergeableTexts
// when one side authors a hint and the other doesn't.
func hintSideTextDetectsHintCategory(m map[string]string, cats scriptCategorySet) bool {
	hint := m["w:hint"]
	if hint == "" {
		hint = m["hint"]
	}
	switch hint {
	case "eastAsia":
		return cats.has(scriptEastAsian)
	case "cs":
		return cats.has(scriptComplex)
	case "default":
		return cats.has(scriptHighAnsi)
	}
	// Unknown hint — conservative: treat as detected so the gate stays
	// strict (the prior containsContentCategorySlot check is already
	// satisfied by the caller).
	return true
}

// scriptCategorySet is a bitset of the four CT_Fonts content
// categories used by rFonts: ASCII, HIGH_ANSI (LATIN), COMPLEX_SCRIPT,
// EAST_ASIAN. Mirrors the four detection branches in upstream Okapi
// ContentCategoriesDetection.Default.performFor
// (ContentCategoriesDetection.java:111-145). A category is in the
// set iff at least one character of the text falls in the
// corresponding Unicode range per ECMA-376-1 §17.3.2.26 (CT_Fonts)
// and Office Open XML Themes/Schemes/Fonts documentation.
type scriptCategorySet uint8

const (
	scriptASCII scriptCategorySet = 1 << iota
	scriptHighAnsi
	scriptComplex
	scriptEastAsian
)

func (s scriptCategorySet) has(c scriptCategorySet) bool {
	return s&c != 0
}

// detectScriptCategories returns the set of CT_Fonts content
// categories that the text triggers per upstream Okapi
// ContentCategoriesDetection.Default.performFor
// (ContentCategoriesDetection.java:111-145). Each character is
// classified per the Java regex character classes; a single
// character may contribute to multiple categories when its codepoint
// falls in overlapping ranges (e.g. U+202F is in both HIGH_ANSI's
// LATIN_CHARACTERS pattern and COMPLEX_SCRIPT's pattern). The result
// is the union over every character in the text.
//
// SHARED quotes (U+2018-U+201E) feed HIGH_ANSI in non-East-Asian
// locales and EAST_ASIAN otherwise (ContentCategoriesDetection.java:
// 118-128). Native lacks per-paragraph locale plumbing so we treat
// them as HIGH_ANSI by default — the conservative choice that
// matches the most common (en-*) document corpus.
//
// Per ECMA-376-1 §17.3.2.26 (CT_Fonts) the rFonts attributes
// (ascii, hAnsi/HIGH_ANSI, cs/COMPLEX_SCRIPT, eastAsia) are each
// authoritative for characters in their respective Unicode ranges.
// Callers consult the result to decide whether an rFonts attribute
// on either side of a run-merge is moot for that side's text.
func detectScriptCategories(s string) scriptCategorySet {
	var set scriptCategorySet
	if s == "" {
		return set
	}
	all := scriptASCII | scriptHighAnsi | scriptComplex | scriptEastAsian
	for _, r := range s {
		set |= classifyRune(r)
		if set == all {
			return set
		}
	}
	return set
}

// classifyRune returns the script categories a single character
// triggers per upstream Okapi ContentCategoriesDetection patterns.
// A character may contribute to multiple categories when its
// codepoint falls in overlapping ranges. The four patterns from
// ContentCategoriesDetection.java are evaluated independently;
// when none match, the character falls through to EAST_ASIAN per
// ContentCategoriesDetection.matchesOtherCharacters
// (ContentCategoriesDetection.java:147-154).
func classifyRune(r rune) scriptCategorySet {
	var set scriptCategorySet
	if r <= 0x007F {
		set |= scriptASCII
	}
	switch {
	case r >= 0x0080 && r <= 0x00A6,
		r >= 0x00A9 && r <= 0x00AF,
		r >= 0x00B2 && r <= 0x00B3,
		r >= 0x00B5 && r <= 0x00D6,
		r >= 0x00D8 && r <= 0x00F6,
		r >= 0x00F8 && r <= 0x058F,
		r >= 0x10A0 && r <= 0x10FF,
		r >= 0x1200 && r <= 0x137F,
		r >= 0x13A0 && r <= 0x177F,
		r >= 0x1D00 && r <= 0x1D7F,
		r >= 0x1E00 && r <= 0x1FFF,
		r >= 0x2000 && r <= 0x200B,
		r >= 0x2010 && r <= 0x2017,
		r >= 0x2018 && r <= 0x201E, // SHARED quotes — HIGH_ANSI in non-EA locales (default)
		r >= 0x201F && r <= 0x2029,
		r >= 0x2030 && r <= 0x2046,
		r >= 0x204A && r <= 0x245F,
		r >= 0x27C0 && r <= 0x2BFF,
		r == 0xD835,
		r >= 0xFB00 && r <= 0xFB17,
		r >= 0xFE50 && r <= 0xFE6F:
		set |= scriptHighAnsi
	}
	if r >= 0xF000 && r <= 0xF0FF {
		// SYMBOLS pattern (ContentCategoriesDetection.SYMBOLS) feeds
		// the HIGH_ANSI branch (ContentCategoriesDetection.java:129-133).
		set |= scriptHighAnsi
	}
	switch {
	case r >= 0x0590 && r <= 0x074F,
		r >= 0x0780 && r <= 0x07BF,
		r >= 0x0900 && r <= 0x109F,
		r >= 0x1780 && r <= 0x18AF,
		r >= 0x200C && r <= 0x200F,
		r >= 0x202A && r <= 0x202F,
		r >= 0x2670 && r <= 0x2671,
		r >= 0xFB1D && r <= 0xFB4F:
		set |= scriptComplex
	}
	if r >= 0x3099 && r <= 0x309A {
		set |= scriptEastAsian
	}
	if set == 0 {
		// "Other characters" fallback per
		// ContentCategoriesDetection.matchesOtherCharacters
		// (ContentCategoriesDetection.java:147-154): characters not
		// matching any of the explicit patterns are EAST_ASIAN.
		// Primary contributors: CJK ideographs (U+4E00-U+9FFF),
		// hiragana (U+3040-U+309F minus 3099-309A), katakana
		// (U+30A0-U+30FF), Hangul syllables (U+AC00-U+D7AF), etc.
		set |= scriptEastAsian
	}
	return set
}

// splitRFonts partitions rPrChildren into (non-rFonts entries, rFonts
// entry). The non-rFonts slice preserves source order. The rFonts
// pointer is nil when the slice carries no rFonts. When the slice
// carries multiple rFonts (malformed source), only the first is
// returned; the rest are kept in the non-rFonts slice so byte-equality
// at those slots still gates merging.
func splitRFonts(children []rPrChild) ([]rPrChild, *rPrChild) {
	var fonts *rPrChild
	out := make([]rPrChild, 0, len(children))
	for i := range children {
		if children[i].name == "rFonts" && fonts == nil {
			fonts = &children[i]
			continue
		}
		out = append(out, children[i])
	}
	return out, fonts
}

// rFontsThemePairs lists the (direct, theme) attribute pairs that
// address the same content category per ECMA-376-1 §17.3.2.26.
// Used by rFontsMergeable to detect mergeability conflicts across
// the direct/theme alternatives. Both prefixed and unprefixed forms
// are listed because the captured rFonts attribute strings use the
// "w:" prefix form when the source was in the WML namespace (the
// standard case) but downstream callers may also feed un-prefixed
// attribute names through the legacy otherXML capture path.
var rFontsThemePairs = []struct {
	direct, theme string
}{
	{"w:ascii", "w:asciiTheme"},
	{"w:hAnsi", "w:hAnsiTheme"},
	{"w:cs", "w:cstheme"},
	{"w:eastAsia", "w:eastAsiaTheme"},
	{"ascii", "asciiTheme"},
	{"hAnsi", "hAnsiTheme"},
	{"cs", "cstheme"},
	{"eastAsia", "eastAsiaTheme"},
}

// hasHintAttr returns true if the rFonts attribute map carries a
// `w:hint` (or bare `hint`) attribute.
func hasHintAttr(m map[string]string) bool {
	if _, ok := m["w:hint"]; ok {
		return true
	}
	_, ok := m["hint"]
	return ok
}

// rFontsCategoryAttrSet returns the set of rFonts attribute names that
// address a per-content-category font (ASCII / HIGH_ANSI / COMPLEX_SCRIPT
// / EAST_ASIAN) — covered by the theme/direct pair-aware effective-value
// comparison in rFontsMergeableTexts. Used to exclude these attributes
// from the generic per-attribute equality loop so the per-category
// comparison is the sole authority.
func rFontsCategoryAttrSet() map[string]bool {
	out := make(map[string]bool, 2*len(rFontsThemePairs))
	for _, p := range rFontsThemePairs {
		out[p.direct] = true
		out[p.theme] = true
	}
	return out
}

// mergeRPrChildrenTexts returns the merged rPrChildren of two
// mergeable runs (text-aware: when one side's text is undetected —
// empty or whitespace-only via isUndetectedRunText — shared rFonts
// attributes that differ in value resolve to the DETECTED side's
// value; mirrors upstream Okapi RunFonts.merge at RunFonts.java:267-
// 315 which prefers the detected content category's value).
//
// Non-rFonts children are taken from `a` (byte-equal to `b`'s per the
// rPrChildrenMergeableTexts contract). rFonts is the per-attribute
// intersection (or detected-side preference when one side is
// undetected). An empty rFonts intersection is dropped rather than
// emitted as a bare `<w:rFonts/>` — an attribute-less rFonts carries
// no formatting and only noises up the per-run rPr sidecar.
//
// Used by mergeRuns when canBeMergedWithTexts allowed the merge via
// the whitespace relaxation. The caller must have already gated on
// rPrChildrenMergeableTexts.
func mergeRPrChildrenTexts(a, b []rPrChild, aText, bText string) []rPrChild {
	_, aFonts := splitRFonts(a)
	_, bFonts := splitRFonts(b)
	aCats := detectScriptCategories(aText)
	bCats := detectScriptCategories(bText)
	merged := mergeRFontsXMLDetected(aFonts, bFonts, aCats, bCats)
	mergedHasAttrs := rFontsHasAttrs(merged.xml)
	out := make([]rPrChild, 0, len(a)+1)
	rFontsEmitted := false
	for _, p := range a {
		if p.name == "rFonts" {
			if !rFontsEmitted && mergedHasAttrs {
				out = append(out, merged)
				rFontsEmitted = true
			}
			continue
		}
		out = append(out, p)
	}
	if !rFontsEmitted && aFonts == nil && bFonts != nil && mergedHasAttrs {
		out = append(out, merged)
	}
	return out
}

// mergeRFontsXMLDetected merges two rFonts entries using per-script-
// category detection. Mirrors upstream Okapi RunFonts.merge +
// mergeContentCategories (RunFonts.java:267-315) where the merged
// value for each content category is determined by which side has
// `containsDetected(category)` true — the detected side's value wins.
//
// For each (direct, theme) pair P:
//   - If neither side asserts P: skip.
//   - If only one side asserts P: emit that side's attributes (the
//     "side without" has no opinion to contribute to the merge).
//   - If both sides assert P with equal effective value: emit every
//     attribute slot any side carried (preserves per-side detection
//     signal — see FontThemeOverFont.docx).
//   - If both sides assert P with different effective values: take
//     the detected side's value when only one side detects P;
//     otherwise drop the pair (canBeMerged would have rejected
//     this case if both detected with disagreement).
//
// Hint and non-category attributes follow the prior
// mergeRFontsXMLCategoryUnion behavior.
func mergeRFontsXMLDetected(a, b *rPrChild, aCats, bCats scriptCategorySet) rPrChild {
	if a == nil && b == nil {
		return rPrChild{name: "rFonts"}
	}
	if a == nil {
		return *b
	}
	if b == nil {
		return *a
	}
	aAttrs, _ := parseRFontsAttrs(a.xml)
	bAttrs, _ := parseRFontsAttrs(b.xml)
	aMap := make(map[string]string, len(aAttrs))
	for _, x := range aAttrs {
		aMap[x.name] = x.value
	}
	bMap := make(map[string]string, len(bAttrs))
	for _, x := range bAttrs {
		bMap[x.name] = x.value
	}
	emit := make(map[string]string, 8)
	for _, pair := range rFontsThemePairs {
		aDirect, aHasDirect := aMap[pair.direct]
		aTheme, aHasTheme := aMap[pair.theme]
		bDirect, bHasDirect := bMap[pair.direct]
		bTheme, bHasTheme := bMap[pair.theme]
		var aEff, bEff string
		aHas := aHasDirect || aHasTheme
		bHas := bHasDirect || bHasTheme
		switch {
		case aHasTheme:
			aEff = aTheme
		case aHasDirect:
			aEff = aDirect
		}
		switch {
		case bHasTheme:
			bEff = bTheme
		case bHasDirect:
			bEff = bDirect
		}
		if !aHas && !bHas {
			continue
		}
		cat := scriptCategoryForRFontsAttr(pair.direct)
		aDetectsCat := aCats.has(cat)
		bDetectsCat := bCats.has(cat)
		// Pick the merged value per
		// RunFonts.mergeContentCategories (RunFonts.java:299-315).
		var mergedEff string
		var mergedSide *rPrChild
		var mergedAMap, mergedBMap map[string]string
		var mergedHasA, mergedHasB bool
		switch {
		case aHas && bHas && aEff == bEff:
			// Equal effective values — keep both sides' attribute slots.
			mergedEff = aEff
			mergedSide = nil
			mergedAMap = aMap
			mergedBMap = bMap
			mergedHasA = true
			mergedHasB = true
		case aHas && bHas && aEff != bEff:
			// Disagreeing effective values. Detected side wins.
			switch {
			case aDetectsCat && !bDetectsCat:
				mergedEff = aEff
				mergedSide = a
				mergedAMap = aMap
				mergedHasA = true
			case bDetectsCat && !aDetectsCat:
				mergedEff = bEff
				mergedSide = b
				mergedBMap = bMap
				mergedHasB = true
			case aDetectsCat && bDetectsCat:
				// canBeMerged would have refused — defensive drop.
				continue
			default:
				// Neither detects — drop per upstream's "return null".
				continue
			}
		case aHas && !bHas:
			// Only A asserts. Per Java: equals(null, A.fonts[C]) = false;
			// containsDetected on A side: if A detects, keep A.fonts[C].
			// If A doesn't detect, fall to runFonts.containsDetected →
			// false (B has nothing to detect). Returns null. Native
			// behaviour was to drop (intersection), but upstream emits
			// when A detects. Implement detected-side wins:
			if aDetectsCat {
				mergedEff = aEff
				mergedSide = a
				mergedAMap = aMap
				mergedHasA = true
			} else {
				continue
			}
		case bHas && !aHas:
			if bDetectsCat {
				mergedEff = bEff
				mergedSide = b
				mergedBMap = bMap
				mergedHasB = true
			} else {
				continue
			}
		}
		_ = mergedEff
		_ = mergedSide
		// Emit the attribute slots that contributed to the merge.
		// Prefer "theme-less direct" for the direct slot so the
		// detected-direct value is preserved (mergeContentCategories
		// at RunFonts.java:299-315).
		anyDirect := false
		anyTheme := false
		if mergedHasA {
			if _, ok := mergedAMap[pair.direct]; ok {
				anyDirect = true
			}
			if _, ok := mergedAMap[pair.theme]; ok {
				anyTheme = true
			}
		}
		if mergedHasB {
			if _, ok := mergedBMap[pair.direct]; ok {
				anyDirect = true
			}
			if _, ok := mergedBMap[pair.theme]; ok {
				anyTheme = true
			}
		}
		if anyDirect {
			switch {
			case mergedHasA && aHasDirect && !aHasTheme:
				emit[pair.direct] = aDirect
			case mergedHasB && bHasDirect && !bHasTheme:
				emit[pair.direct] = bDirect
			case mergedHasA && aHasDirect:
				emit[pair.direct] = aDirect
			case mergedHasB && bHasDirect:
				emit[pair.direct] = bDirect
			}
		}
		if anyTheme {
			switch {
			case mergedHasA && aHasTheme:
				emit[pair.theme] = aTheme
			case mergedHasB && bHasTheme:
				emit[pair.theme] = bTheme
			}
		}
	}
	categoryAttrs := rFontsCategoryAttrSet()
	// Hint attribute: A wins (mirrors RunFonts.mergeContentCategories
	// HINT branch RunFonts.java:300-304).
	if v, ok := aMap["w:hint"]; ok {
		emit["w:hint"] = v
	} else if v, ok := bMap["w:hint"]; ok {
		emit["w:hint"] = v
	}
	if v, ok := aMap["hint"]; ok {
		emit["hint"] = v
	} else if v, ok := bMap["hint"]; ok {
		emit["hint"] = v
	}
	for _, x := range aAttrs {
		if categoryAttrs[x.name] {
			continue
		}
		if x.name == "w:hint" || x.name == "hint" {
			continue
		}
		if v, ok := bMap[x.name]; ok && v == x.value {
			emit[x.name] = x.value
		}
	}
	prefix := extractRFontsElemNameFromXML(a.xml)
	if prefix == "" {
		prefix = extractRFontsElemNameFromXML(b.xml)
	}
	if prefix == "" {
		prefix = "w:rFonts"
	}
	var b1 strings.Builder
	b1.WriteByte('<')
	b1.WriteString(prefix)
	seen := make(map[string]bool, len(emit))
	for _, x := range aAttrs {
		v, ok := emit[x.name]
		if !ok || seen[x.name] {
			continue
		}
		b1.WriteByte(' ')
		b1.WriteString(x.name)
		b1.WriteString(`="`)
		b1.WriteString(escapeAttrVal(v))
		b1.WriteByte('"')
		seen[x.name] = true
	}
	for _, x := range bAttrs {
		v, ok := emit[x.name]
		if !ok || seen[x.name] {
			continue
		}
		b1.WriteByte(' ')
		b1.WriteString(x.name)
		b1.WriteString(`="`)
		b1.WriteString(escapeAttrVal(v))
		b1.WriteByte('"')
		seen[x.name] = true
	}
	b1.WriteString("/>")
	return rPrChild{name: "rFonts", xml: b1.String()}
}

// rFontsHasAttrs reports whether a serialised `<w:rFonts .../>`
// fragment carries at least one attribute. Used to drop attribute-less
// rFonts from merged rPrChildren.
func rFontsHasAttrs(xmlStr string) bool {
	// Look for any name=" or name=' inside the start tag.
	end := strings.IndexAny(xmlStr, "/>")
	if end < 0 {
		return false
	}
	head := xmlStr[:end]
	return strings.ContainsAny(head, "=")
}

// extractRFontsElemNameFromXML extracts the prefixed element name from
// a single rFonts XML fragment, e.g. "<w:rFonts .../>" → "w:rFonts".
// Returns "" when the input is malformed.
func extractRFontsElemNameFromXML(xmlStr string) string {
	if len(xmlStr) < 2 || xmlStr[0] != '<' {
		return ""
	}
	end := strings.IndexAny(xmlStr[1:], " \t\n\r/>")
	if end < 0 {
		return ""
	}
	return xmlStr[1 : 1+end]
}

// isEmpty returns true if no formatting properties are set.
func (rp runProps) isEmpty() bool {
	return !rp.bold && !rp.italic && rp.underline == "" &&
		!rp.strike && rp.vertAlign == "" && !rp.vanish
}

// boldOnXML returns the rPr child serialisation to emit for an
// ON-state bold toggle: the source's preserved explicit-on form when
// captured (e.g. `<w:b w:val="1"/>`), otherwise the canonical bare
// `<w:b/>`. ECMA-376-1 §17.3.2.1 (CT_OnOff <w:b>) treats the bare
// element and val="1"/"true"/"on" as equivalent ON states.
func boldOnXML(rp runProps) string {
	if rp.boldXML != "" {
		return rp.boldXML
	}
	return "<w:b/>"
}

// italicOnXML mirrors boldOnXML for `<w:i>`. ECMA-376-1 §17.3.2.13.
func italicOnXML(rp runProps) string {
	if rp.italicXML != "" {
		return rp.italicXML
	}
	return "<w:i/>"
}

// vanishOnXML mirrors boldOnXML for `<w:vanish>`. ECMA-376-1 §17.3.2.42.
func vanishOnXML(rp runProps) string {
	if rp.vanishXML != "" {
		return rp.vanishXML
	}
	return "<w:vanish/>"
}

// fuseBareOnToggleMirrorPair moves a bare-on `<w:bCs/>` from rPrChildren
// into boldXML (and similarly a bare-on `<w:iCs/>` into italicXML) when
// the source rPr authored the bare-on toggle/mirror pair (`<w:b/>` +
// `<w:bCs/>` or `<w:i/>` + `<w:iCs/>`) AND ALSO carries an `<w:rStyle>`
// reference.
//
// Why: the per-run rPr sidecar path in writer.go runs the rPrChildren
// fragment through adjustRPrForRunText → stripToggleMirrorChildren,
// which removes `<w:bCs/>` / `<w:iCs/>` from a run whose text contains
// no complex-script characters unless the rPr also carries the
// explicit-off pair (`<w:b w:val="0"/>` + `<w:bCs w:val="0"/>`) or
// docDefaults authors the explicit-off mirror.
//
// The strip's bare-on pair-on-rPr case is empirically correct for runs
// WITHOUT an `<w:rStyle>` reference — upstream Okapi's
// RunProperties.minified() drops bCs against an empty inherited chain
// when the run carries no character style reference (BoldWorld.docx,
// HelloWorld.docx, sample.docx, docxsegtest.docx all author `<w:b/>` +
// `<w:bCs/>` on Latin text without an rStyle and bridge strips bCs
// from the output).
//
// The strip is INCORRECT for runs that DO carry `<w:rStyle>` —
// upstream preserves bCs because the run's bCs is asserted against
// the character style's inherited chain (which may declare bCs via
// the latent-style mechanism even when the style entry itself is
// absent from styles.xml). The canonical case is fixture
// 1341-textbox-with-a-hyperlink.docx where the hyperlink text run
// authors `<w:rStyle w:val="Hyperlink"/><w:b/><w:bCs/><w:sz/><w:szCs/>`
// and bridge keeps bCs in the round-trip output.
//
// The fix is to fuse the bare-on mirror INTO the bold/italic toggle's
// captured serialisation, gated on the presence of `<w:rStyle>` in
// rPrChildren. Specifically:
//
//	props.boldXML   = "<w:b/><w:bCs/>"    when source had <w:rStyle>+<w:b/>+<w:bCs/>
//	props.italicXML = "<w:i/><w:iCs/>"    when source had <w:rStyle>+<w:i/>+<w:iCs/>
//
// The bCs/iCs entry is removed from rPrChildren in the same pass to
// avoid double-emission. boldOnXML/italicOnXML now return the fused
// form, which:
//
//   - serializeFullRPrXML (wml.go:4413) emits `<w:b/><w:bCs/>` in the
//     bold slot, then iterates rPrChildren (no bCs) — single bCs in
//     output.
//   - writer.go's per-run rPr path (emitRPr) emits rPrChildren (no
//     bCs) as `base`, runs adjustRPrForRunText (no-op since bCs
//     absent), then appends runProps which carries the fused
//     `<w:b/><w:bCs/>` from PcOpen.Data (addWMLPropForm stashes the
//     form for the matching PcClose to strip atomically via
//     ReplaceAll). bCs survives the strip and appears in output.
//
// References:
//   - ECMA-376-1 §17.3.2.16 (CT_OnOff <w:bCs>) and §17.3.2.17 (CT_OnOff
//     <w:iCs>): the bare element and val="1"/"true"/"on" are equivalent
//     ON states; upstream preserves the source RunProperty's exact QName
//     when the strip can't fire.
//   - upstream Okapi RunProperties.minified() (RunProperties.java:497-540):
//     when preCombined (paragraph style ∪ run style ∪ docDefaults) contains
//     bCs (or, more precisely, doesn't agree on a strippable value), the
//     run's bCs survives.
//   - upstream Okapi RunParser.canBeSkipped (RunParser.java:240-250) —
//     same logic for the strip path under cleanupAggressively=true.
//   - Bowrain Issue #592 — per-run rPr preservation cluster.
func fuseBareOnToggleMirrorPair(props *runProps) {
	if props == nil {
		return
	}
	// The fusion is conservative: it only applies when the source rPr
	// also carries an `<w:rStyle>` reference. Without that signal the
	// run's resolved style chain is just paragraph style + docDefaults
	// and the bridge's minified() strip applies → keep matching the
	// current (correct) behaviour for the BoldWorld-style cluster.
	if !rPrChildrenContainName(props.rPrChildren, "rStyle") {
		return
	}
	// Bold + bCs pair. Only fuse when:
	//   - props.bold is true (the source carried a bare-on or explicit-on <w:b>),
	//   - props.boldXML is empty (the source authored bare-on `<w:b/>`, not
	//     an explicit-on form like `<w:b w:val="1"/>` — explicit-on forms
	//     are emitted verbatim and we don't want to append bCs after attrs),
	//   - rPrChildren contains a bare-on `<w:bCs/>` entry.
	if props.bold && props.boldXML == "" {
		if idx := indexOfBareOnRPrChild(props.rPrChildren, "bCs"); idx >= 0 {
			props.boldXML = "<w:b/><w:bCs/>"
			props.rPrChildren = removeRPrChildAt(props.rPrChildren, idx)
		}
	}
	// Italic + iCs pair — same rule as bold/bCs.
	if props.italic && props.italicXML == "" {
		if idx := indexOfBareOnRPrChild(props.rPrChildren, "iCs"); idx >= 0 {
			props.italicXML = "<w:i/><w:iCs/>"
			props.rPrChildren = removeRPrChildAt(props.rPrChildren, idx)
		}
	}
}

// rPrChildrenContainName reports whether the slice contains an entry
// whose local element name equals `name`.
func rPrChildrenContainName(children []rPrChild, name string) bool {
	for _, c := range children {
		if c.name == name {
			return true
		}
	}
	return false
}

// indexOfBareOnRPrChild returns the index of the first rPrChild whose
// name matches `name` AND whose xml is the BARE-ON form
// (`<w:NAME/>` exactly, no attributes). Returns -1 if no match.
//
// Explicit-off forms (`<w:bCs w:val="0"/>` etc.) and explicit-on forms
// with attrs are intentionally NOT matched — the bare-on fusion only
// applies when the source's mirror element has no `val` attribute, so
// the boldXML/italicXML fused string remains exactly equivalent in
// content to what the source rPr declared.
func indexOfBareOnRPrChild(children []rPrChild, name string) int {
	want := "<w:" + name + "/>"
	for i, c := range children {
		if c.name != name {
			continue
		}
		if c.xml == want {
			return i
		}
	}
	return -1
}

// removeRPrChildAt returns a new slice with the entry at index i
// elided, preserving the relative order of the remaining entries.
func removeRPrChildAt(children []rPrChild, i int) []rPrChild {
	if i < 0 || i >= len(children) {
		return children
	}
	out := make([]rPrChild, 0, len(children)-1)
	out = append(out, children[:i]...)
	out = append(out, children[i+1:]...)
	return out
}

// appendOpeningRuns emits PcOpen runs for this run's formatting.
func (rp runProps) appendOpeningRuns(b *runBuilder, ids *spanIDs) {
	emit := func(typ, subType, data string) {
		b.AddPcOpen(ids.openSpan(), typ, subType, data, "", "", true, true, true)
	}
	if rp.bold {
		// Use the captured explicit-on form (e.g.
		// `<w:b w:val="1"/>`) when the source authored one;
		// otherwise emit the canonical bare `<w:b/>`. ECMA-376-1
		// §17.3.2.1 (CT_OnOff <w:b>).
		emit(TypeBold, SubTypeBold, boldOnXML(rp))
	}
	if rp.italic {
		// Same treatment as bold per ECMA-376-1 §17.3.2.13.
		emit(TypeItalic, SubTypeItalic, italicOnXML(rp))
	}
	if rp.underline != "" {
		emit(TypeUnderline, SubTypeUnderline, "<w:u w:val=\""+rp.underline+"\"/>")
	}
	if rp.strike {
		emit(TypeStrikethrough, SubTypeStrikethrough, "<w:strike/>")
	}
	if rp.vertAlign == "superscript" {
		emit(TypeSuperscript, SubTypeSuperscript, "<w:vertAlign w:val=\"superscript\"/>")
	}
	if rp.vertAlign == "subscript" {
		emit(TypeSubscript, SubTypeSubscript, "<w:vertAlign w:val=\"subscript\"/>")
	}
}

// appendClosingRuns emits PcClose runs for this run's formatting in
// reverse order.
func (rp runProps) appendClosingRuns(b *runBuilder, ids *spanIDs) {
	emit := func(typ, subType, data string) {
		b.AddPcClose(ids.closeSpan(), typ, subType, data, "")
	}
	if rp.vertAlign == "subscript" {
		emit(TypeSubscript, SubTypeSubscript, "</w:vertAlign>")
	}
	if rp.vertAlign == "superscript" {
		emit(TypeSuperscript, SubTypeSuperscript, "</w:vertAlign>")
	}
	if rp.strike {
		emit(TypeStrikethrough, SubTypeStrikethrough, "</w:strike>")
	}
	if rp.underline != "" {
		emit(TypeUnderline, SubTypeUnderline, "</w:u>")
	}
	if rp.italic {
		emit(TypeItalic, SubTypeItalic, "</w:i>")
	}
	if rp.bold {
		emit(TypeBold, SubTypeBold, "</w:b>")
	}
}

// parseRunProps extracts run properties from a <w:rPr> element.
// The decoder should be positioned just after reading the w:rPr start element.
//
// In addition to the normalised toggle/font fields, parseRunProps captures
// the FULL list of rPr child elements as they appeared in source order
// (props.rPrChildren). This is the materials needed by the writer to emit
// per-source-run rPr on output (Bowrain Issue #592 — ECMA-376-1 §17.3.2.30).
//
// rPrChildren EXCLUDES:
//   - the per-run rsid* attributes that aggressive cleanup strips
//   - the toggle elements (b, i, u, strike, vertAlign, vanish) — those are
//     reconstructed by the writer from PcOpen/PcClose Runs in the model.
//
// rPrChildren INCLUDES non-toggle children (rStyle, color, sz, szCs,
// rFonts, lang, highlight, bCs, iCs, …). Mirroring upstream Okapi
// RunBuilder.java (lines 73-188): every rPr child not classified as a
// toggle by RunSkippableElements becomes a tracked Property on the run.
func parseRunProps(d *rawDecoder, aggressive bool) (runProps, error) {
	var props runProps
	var otherParts []string

	for {
		tok, err := d.Token()
		if err != nil {
			return props, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			skip := false

			// Skip rsid and proof attributes in aggressive cleanup.
			// noProof's strip is gated on the transitional WPML
			// namespace for the same reason as the dedicated noProof
			// strip below: upstream Okapi's
			// SkippableElement.RUN_PROPERTY_NO_SPELLING_OR_GRAMMAR
			// QName binds to the transitional URI only
			// (SkippableElement.java:207). For Strict OOXML documents
			// `<w:noProof>` must be preserved on the run rPr —
			// 859.docx is the canonical fixture.
			if aggressive {
				if strings.HasPrefix(local, "rsid") ||
					local == "proofErr" ||
					local == "lastRenderedPageBreak" {
					skip = true
				}
				if local == "noProof" && t.Name.Space != wmlStrictNamespace {
					skip = true
				}
			}

			// Mirror upstream RunSkippableElements (RunSkippableElements.java
			// lines 50-62 of okapi/filters/openxml). The reader strips
			// these from <w:rPr> so they don't influence common-rPr
			// detection in WordStyleOptimisation and never leak into the
			// writer's per-run rPr output:
			//   - RUN_PROPERTY_LANGUAGE        (<w:lang>)
			//   - RUN_PROPERTY_NO_SPELLING_OR_GRAMMAR (<w:noProof>)
			//   - RUN_PROPERTIES_CHANGE        (<w:rPrChange>) — revision
			//
			// Without this skip, <w:lang/> would leak into the per-run
			// rPr the writer emits even though Okapi strips it (the lang
			// is removed by the writer's stripWMLSkippableElements). #592.
			//
			// The lang skip is GATED on the transitional WPML namespace.
			// Upstream's RUN_PROPERTY_LANGUAGE QName binds to
			// Namespaces.WordProcessingML — the transitional URI
			// "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
			// (Namespaces.java:26). For Strict OOXML documents using
			// "http://purl.oclc.org/ooxml/wordprocessingml/main" (e.g.
			// 858.docx — Word's "Save As → Strict Open XML Document"
			// output), the QName does NOT match upstream's skippable
			// set, so <w:lang> is preserved in run rPr. Keeping it in
			// rPrChildren lets the faithful writer re-emit it on each
			// <w:r><w:rPr>; upstream Okapi additionally promotes the
			// common run-rPr lang into a synthesised <w:style>, which the
			// parity comparator resolves. ECMA-376-1 / ISO/IEC 29500-1 §A.1.
			if local == "lang" && t.Name.Space != wmlStrictNamespace {
				skip = true
			}
			// The noProof skip is GATED on the transitional WPML namespace
			// for the same reason as <w:lang> above. Upstream's
			// SkippableElement.RunProperty.RUN_PROPERTY_NO_SPELLING_OR_GRAMMAR
			// (SkippableElement.java:207) binds to
			// Namespaces.WordProcessingML.getQName("noProof") — the
			// transitional URI. For Strict OOXML documents the QName
			// does NOT match upstream's skippable set, so <w:noProof>
			// is preserved in run rPr (RunSkippableElements does not
			// strip it on read). 859.docx is the canonical fixture: its
			// drawing-bearing run carries
			// `<w:rPr><w:noProof/><w:lang w:eastAsia="ru-RU"/></w:rPr>`
			// and both children must round-trip on the wire.
			//
			// rPrChange is a revision-tracking element (ECMA-376-1
			// §17.13.5.31 CT_RPrChange) — stripped under
			// auto-accept-revisions semantics regardless of namespace.
			if local == "noProof" && t.Name.Space != wmlStrictNamespace {
				skip = true
			}
			if local == "rPrChange" {
				skip = true
			}
			// The run's language (ECMA-376-1 §17.3.2.20, the val
			// attribute: the language of Latin-script text) is read
			// whether or not the element is skipped, for the span fact
			// the block records (wmlSpanLanguages). It never reaches the
			// written rPr through this field.
			if local == "lang" {
				for _, a := range t.Attr {
					if a.Name.Local == "val" {
						props.lang = strings.TrimSpace(a.Value)
					}
				}
			}

			switch local {
			case "rStyle", "highlight", "sz", "color", "shd":
				if props.look == nil {
					props.look = &runLook{}
				}
				props.look.read(local, attrsOf(t))
			}

			switch {
			case skip:
				if err := skipElement(d); err != nil {
					return props, err
				}
			case local == "b":
				// Toggle property per ECMA-376-1 §17.3.2.1 (<w:b>). A
				// bare element turns bold ON; an explicit `val="0"` /
				// `"false"` / `"off"` is the clearing form. The bare-on
				// path normalises into runProps.bold so the writer can
				// reconstruct it from the PcOpen/PcClose toggle codes.
				//
				// The clearing form is preserved verbatim in rPrChildren
				// so it survives into the per-run rPr sidecar (#592) —
				// upstream Okapi's RunProperties.minified() preserves a
				// clearing-value toggle when the inherited style chain
				// carries that property by name
				// (RunProperties.java:497-540, the
				// `!preCombined.contains(p.getName())` condition).
				// Native does not have the full preCombined view at
				// parse time, so the conservative choice — keep the
				// explicit-off so it round-trips on paragraphs whose
				// pStyle inherits bold (e.g. 1311.docx Heading2 with
				// `<w:b/>` + `<w:bCs/>` in the resolved chain). The
				// `bold=false` set keeps the toggle field semantics
				// consistent with the bare-off-equivalent state so the
				// writer's PcOpen/PcClose path correctly emits NO
				// `<w:b/>` for this run.
				if isExplicitOffBIToggle(t) {
					raw, err := serializeRPrChildElement(d, t)
					if err != nil {
						return props, err
					}
					props.rPrChildren = append(props.rPrChildren, rPrChild{name: local, xml: raw})
					props.bold = false
				} else {
					props.bold = !hasAttrVal(t, "val", "0") && !hasAttrVal(t, "val", "false")
					// Preserve the explicit-on form (e.g.
					// `<w:b w:val="1"/>`) so the writer can re-emit
					// the source authoring form. The bare `<w:b/>`
					// is the canonical default and stays in
					// boldXML="" so callers fall through to the
					// fixed `<w:b/>` literal. Only capture when the
					// element carried any attributes (rsid* etc are
					// already pre-stripped by stripFieldRPrSkippables
					// in the field-markup capture path; the
					// translatable rPr path here sees a bare element
					// without any rsids on a `<w:b/>` toggle in
					// well-formed WPML). Per ECMA-376-1 §17.3.2.1
					// (CT_OnOff <w:b>), val="1" / "true" / "on" are
					// equivalent ON states; upstream Okapi preserves
					// the source RunProperty's exact QName +
					// attributes (RunProperties.java:497-540).
					if props.bold && len(t.Attr) > 0 {
						raw, err := serializeRPrChildElement(d, t)
						if err != nil {
							return props, err
						}
						props.boldXML = raw
					} else if err := skipElement(d); err != nil {
						return props, err
					}
				}
			case local == "bCs":
				// Complex-script bold per ECMA-376-1 §17.3.2.16. The
				// model has no separate complex-script bold toggle; bCs
				// travels with the run's full rPr serialization through
				// rPrChildren (#592). Both the bare-on form and the
				// explicit-off form are preserved verbatim — the
				// downstream minifyRPrChildren rule EXEMPTS bCs from the
				// strip-on-explicit-false default-toggle path (see
				// wpmlToggleNames) so the clearing form survives for
				// paragraphs whose inherited style chain turns bCs ON
				// (1311.docx Heading2).
				raw, err := serializeRPrChildElement(d, t)
				if err != nil {
					return props, err
				}
				props.rPrChildren = append(props.rPrChildren, rPrChild{name: local, xml: raw})
			case local == "i":
				// Toggle property per ECMA-376-1 §17.3.2.13 (<w:i>).
				// Same handling as <w:b> above — the explicit-off form
				// is preserved verbatim in rPrChildren so it survives
				// for paragraphs whose inherited style chain turns
				// italic ON.
				if isExplicitOffBIToggle(t) {
					raw, err := serializeRPrChildElement(d, t)
					if err != nil {
						return props, err
					}
					props.rPrChildren = append(props.rPrChildren, rPrChild{name: local, xml: raw})
					props.italic = false
				} else {
					props.italic = !hasAttrVal(t, "val", "0") && !hasAttrVal(t, "val", "false")
					// Mirror the bold path: capture the explicit-on
					// form (e.g. `<w:i w:val="1"/>`) so the writer
					// can re-emit the source's exact serialisation.
					// ECMA-376-1 §17.3.2.13 (CT_OnOff <w:i>).
					if props.italic && len(t.Attr) > 0 {
						raw, err := serializeRPrChildElement(d, t)
						if err != nil {
							return props, err
						}
						props.italicXML = raw
					} else if err := skipElement(d); err != nil {
						return props, err
					}
				}
			case local == "iCs":
				// Complex-script italic per ECMA-376-1 §17.3.2.17. Same
				// preservation as bCs above.
				raw, err := serializeRPrChildElement(d, t)
				if err != nil {
					return props, err
				}
				props.rPrChildren = append(props.rPrChildren, rPrChild{name: local, xml: raw})
			case local == "u":
				val := attrVal(t, "val")
				if val != "" && val != "none" {
					props.underline = val
					if err := skipElement(d); err != nil {
						return props, err
					}
				} else {
					// Clearing form (`<w:u w:val="none"/>` or
					// `<w:u w:val="none" w:color="..."/>`) per ECMA-376-1
					// §17.3.2.40 (CT_Underline) — explicit no-underline,
					// the override that suppresses an inherited underline
					// from the resolved style chain. Preserve verbatim in
					// rPrChildren so it survives the per-run rPr sidecar.
					// Mirrors upstream Okapi RunProperties.minified()
					// preCombined.contains check (RunProperties.java
					// :497-540) which keeps the clearing form when the
					// style chain authors `<w:u>` by name. Fixture
					// 992.docx footer1.xml is the canonical case: every
					// hyperlink-wrapped text run carries
					// `<w:u w:val="none" w:color="808080"/>` to suppress
					// the inherited Hyperlink-style underline; without
					// preservation the round-trip emits the inherited
					// underline on those runs.
					raw, err := serializeRPrChildElement(d, t)
					if err != nil {
						return props, err
					}
					props.rPrChildren = append(props.rPrChildren, rPrChild{name: local, xml: raw})
				}
			case local == "strike":
				props.strike = !hasAttrVal(t, "val", "0") && !hasAttrVal(t, "val", "false")
				raw, err := serializeWithCapture(d, t)
				if err != nil {
					return props, err
				}
				if !props.strike {
					props.rPrOff = append(props.rPrOff, rPrChild{name: local, xml: raw.wmlPrefixed})
				}
			case local == "vertAlign":
				props.vertAlign = attrVal(t, "val")
				raw, err := serializeWithCapture(d, t)
				if err != nil {
					return props, err
				}
				if props.vertAlign == "baseline" {
					props.rPrOff = append(props.rPrOff, rPrChild{name: local, xml: raw.wmlPrefixed})
				}
			case local == "vanish":
				// Toggle property per ECMA-376-1 §17.3.2.42 (<w:vanish>).
				// A bare element turns hide-text ON; an explicit
				// `val="0"` / `"false"` / `"off"` is the clearing form.
				// The bare-on path normalises into runProps.vanish so
				// downstream consumers (allHidden, writer toggle emit)
				// can read it efficiently. The clearing form is preserved
				// verbatim in rPrChildren so it survives into the per-run
				// rPr sidecar — upstream Okapi's RunProperties.minified()
				// preserves a clearing-value toggle when the inherited
				// style chain carries that property by name
				// (RunProperties.java:497-540, the
				// `!preCombined.contains(p.getName())` condition).
				// Mirrors the local == "b" / local == "i" clearing-form
				// branches above. Without this, lang.docx's
				// `editform`-styled space run loses its
				// `<w:vanish w:val="0"/>` clearing override on round-trip
				// (the source uses it to suppress a `vanish` toggle that
				// would otherwise be inherited at the document layer; the
				// minifyRPrChildren default-strip path drops it because
				// the immediate Normal style chain has no vanish).
				off := hasAttrVal(t, "val", "0") || hasAttrVal(t, "val", "false") || hasAttrVal(t, "val", "off")
				props.vanish = !off
				if off {
					raw, err := serializeRPrChildElement(d, t)
					if err != nil {
						return props, err
					}
					props.rPrChildren = append(props.rPrChildren, rPrChild{name: local, xml: raw})
				} else {
					// Preserve the explicit-on form (e.g.
					// `<w:vanish w:val="on"/>` /
					// `<w:vanish w:val="1"/>`) so the writer can re-emit
					// the source authoring form. The bare `<w:vanish/>`
					// is the canonical default and stays in
					// vanishXML="" so callers fall through to the
					// fixed `<w:vanish/>` literal. Mirrors the bold/
					// italic explicit-on capture above. Per ECMA-376-1
					// §17.3.2.42 (CT_OnOff <w:vanish>), val="1" /
					// "true" / "on" are equivalent ON states; upstream
					// Okapi preserves the source RunProperty's exact
					// QName + attributes (RunProperties.java:497-540).
					// HiddenTablesApachePoi.docx is the canonical
					// fixture: hidden table runs author
					// `<w:vanish w:val="on"/>`; the WSO post-pass lifts
					// vanish into a synthesised pStyle and the bridge
					// preserves the explicit-on form there.
					if len(t.Attr) > 0 {
						raw, err := serializeRPrChildElement(d, t)
						if err != nil {
							return props, err
						}
						props.vanishXML = raw
					} else if err := skipElement(d); err != nil {
						return props, err
					}
				}
			case local == "rFonts":
				// Capture font names: ascii/hAnsi for Latin, cs for complex script, eastAsia for EA
				if v := attrVal(t, "ascii"); v != "" {
					props.fontName = v
				} else if v := attrVal(t, "hAnsi"); v != "" {
					props.fontName = v
				}
				props.fontNameCS = attrVal(t, "cs")
				props.fontNameEA = attrVal(t, "eastAsia")
				// Capture both forms: otherXML keeps the legacy
				// full-namespace serialisation (used only by the
				// internal otherXML field, which never reaches the
				// writer), and rPrChildren keeps the writer-friendly
				// "w:"-prefixed form (#592). Two separate calls are
				// needed because each consumes the element subtree.
				raw, err := serializeWithCapture(d, t)
				if err != nil {
					return props, err
				}
				otherParts = append(otherParts, raw.legacy)
				props.rPrChildren = append(props.rPrChildren, rPrChild{name: local, xml: raw.wmlPrefixed})
			default:
				// Preserve unknown properties as raw XML in both forms.
				raw, err := serializeWithCapture(d, t)
				if err != nil {
					return props, err
				}
				otherParts = append(otherParts, raw.legacy)
				props.rPrChildren = append(props.rPrChildren, rPrChild{name: local, xml: raw.wmlPrefixed})
			}

		case xml.EndElement:
			// End of rPr
			if len(otherParts) > 0 {
				slices.Sort(otherParts)
				props.otherXML = strings.Join(otherParts, "")
			}
			var off []rPrChild
			props.rPrChildren, off = splitDefaultRPr(props.rPrChildren)
			props.rPrOff = append(props.rPrOff, off...)
			fuseBareOnToggleMirrorPair(&props)
			return props, nil
		}
	}
}

// splitDefaultRPr takes the entries out of children that state the value a
// property has without them (a toggle that is off, no underline, black text),
// the omitted-default tables of Okapi's RunProperties.minified()
// (RunProperties.java:370-402, 497-540), and returns them as off. Three of them
// stay among the children:
//
//   - <w:bCs> and <w:iCs> beside a switched-off <w:b> or <w:i>, the pair an
//     authoring tool writes where the style has both (1311.docx).
//   - <w:rtl> beside a property that stays. Okapi drops it only where the
//     whole <w:rPr> goes with it (830-2.docx beside reordered-zip.docx).
func splitDefaultRPr(children []rPrChild) (kept, off []rPrChild) {
	keepBCs := hasExplicitOffByName(children, "b")
	keepICs := hasExplicitOffByName(children, "i")
	keepRtl := slices.ContainsFunc(children, func(c rPrChild) bool {
		return c.name != "rtl" && !isDefaultValuedRPrChild(c)
	})
	kept = children[:0]
	for _, c := range children {
		switch {
		case !isDefaultValuedRPrChild(c),
			keepBCs && c.name == "bCs",
			keepICs && c.name == "iCs",
			keepRtl && c.name == "rtl":
			kept = append(kept, c)
		default:
			off = append(off, c)
		}
	}
	return kept, off
}

// hasExplicitOffByName reports whether children contain an rPr child
// element with the given local name whose `val` attribute equals "0",
// "false", or "off" — the WPML clearing-form signature per ECMA-376-1
// §17.3.2.
func hasExplicitOffByName(children []rPrChild, name string) bool {
	for _, c := range children {
		if c.name != name {
			continue
		}
		val, ok := parseRPrChildVal(c.xml)
		if !ok {
			continue
		}
		if val == "0" || val == "false" || val == "off" {
			return true
		}
	}
	return false
}

// wpmlToggleNames lists the WPML run-property toggle element local names
// that mirror upstream Okapi's RunPropertyFactory.WpmlTogglePropertyName
// enum (RunPropertyFactory.java:201-222). Each toggle defaults to "true"
// per ECMA-376-1 §17.3.2, so an explicit `w:val="0"` / `"false"` / `"off"`
// states the default.
//
// The members b, i, u (handled separately), strike, vertAlign, vanish are
// excluded from this set in native because parseRunProps maps them onto
// runProps struct fields rather than into rPrChildren.
var wpmlToggleNames = map[string]bool{
	"caps":       true,
	"smallCaps":  true,
	"dstrike":    true,
	"outline":    true,
	"shadow":     true,
	"emboss":     true,
	"imprint":    true,
	"webHidden":  true,
	"specVanish": true,
	"noProof":    true,
	"snapToGrid": true,
	"oMath":      true,
	"cs":         true,
	"rtl":        true,
	"bCs":        true,
	"iCs":        true,
}

// withoutSzCs returns children without <w:szCs>, the size of complex-script
// text (ECMA-376-1 §17.3.2.39), which says nothing about a run that has no such
// text. Mirrors the strip of Okapi's RunParser.java:226-228.
func withoutSzCs(children []rPrChild) []rPrChild {
	out := children[:0]
	for _, c := range children {
		if c.name == "szCs" {
			continue
		}
		out = append(out, c)
	}
	return out
}

// rPrOmittedWithNoneOrNil mirrors upstream
// RunProperties.OMITTED_WITH_NONE_OR_NIL (RunProperties.java:370-380):
// these properties are omitted when their `val` attribute is "none" or
// "nil". The upstream set is matched purely by `localPart`
// (RunProperties.java:512 calls `p.getName().getLocalPart()`), so the
// DML-flagged "cap" entry also drops a WPML `<w:cap w:val="none"/>` —
// see fixture 1440-default-formatting.docx whose translatable run carries
// `<w:cap w:val="none"/>` next to other clearing-value toggles.
var rPrOmittedWithNoneOrNil = map[string]bool{
	"brd":       true,
	"effect":    true,
	"em":        true,
	"highlight": true,
	"u":         true, // ALSO present in the toggle path, but value-defaulted
	"cap":       true, // DML by upstream comment, matched by local-name only
	"scheme":    true, // SML by upstream comment, matched by local-name only
}

// rPrOmittedWithZero mirrors upstream RunProperties.OMITTED_WITH_ZERO
// (RunProperties.java:382-390): these properties are omitted when their
// `val` attribute equals "0". Upstream matches by `localPart` only so
// DML members (`baseline`, `spc`) also fire on WPML elements that happen
// to share the local name.
var rPrOmittedWithZero = map[string]bool{
	"kern":     true,
	"position": true,
	"baseline": true, // DML by upstream comment, matched by local-name only
	"spc":      true, // DML by upstream comment, matched by local-name only
}

// rPrOmittedWithHundred mirrors upstream RunProperties.OMITTED_WITH_HUNDRED
// (RunProperties.java:391-394).
var rPrOmittedWithHundred = map[string]bool{
	"w": true,
}

// rPrOmittedWithBaseline mirrors upstream RunProperties.OMITTED_WITH_BASELINE
// (RunProperties.java:395-398).
var rPrOmittedWithBaseline = map[string]bool{
	"vertAlign": true,
}

// rPrOmittedWithNoStrike mirrors upstream RunProperties.OMITTED_WITH_NO_STRIKE
// (RunProperties.java:399-402). Upstream matches by `localPart` only; the
// DML `strike` element accepts a `noStrike` value to mean "no
// strikethrough". The native parser would otherwise have already lifted a
// `<w:strike>` into runProps.strike, but a DML/SML element sharing the
// local name "strike" lands in rPrChildren via the default branch.
var rPrOmittedWithNoStrike = map[string]bool{
	"strike": true,
}

// rPrOmittedWithBlack lists run-property elements whose val="000000" is the
// document default of Okapi's WordStyleDefinition.addExplicitDefaults()
// (WordStyleDefinition.java:164-228), such as <w:color> (ECMA-376-1 §17.3.2.6;
// 830-7.docx, 1335-doc-properties.docx).
var rPrOmittedWithBlack = map[string]bool{
	"color": true,
}

// rPrExplicitOffBINames lists the model toggles whose switched-off form reaches
// rPrChildren: parseRunProps reads the form that is on into runProps.bold and
// runProps.italic (ECMA-376-1 §17.3.2.1, §17.3.2.13).
var rPrExplicitOffBINames = map[string]bool{
	"b": true,
	"i": true,
}

// isDefaultValuedRPrChild returns true when c is a run-property element
// whose value matches its documented no-op default per upstream Okapi's
// RunProperties.minified() rules.
func isDefaultValuedRPrChild(c rPrChild) bool {
	val, hasVal := parseRPrChildVal(c.xml)
	// WPML toggles default to true: any explicit false-equivalent value
	// drops the entry.
	if wpmlToggleNames[c.name] {
		if !hasVal {
			return false // bare element ≡ val="true" → not a default no-op
		}
		switch val {
		case "0", "false", "off":
			return true
		}
		return false
	}
	if rPrExplicitOffBINames[c.name] && hasVal {
		switch val {
		case "0", "false", "off":
			return true
		}
	}
	if rPrOmittedWithNoneOrNil[c.name] && hasVal {
		if val == "none" || val == "nil" {
			return true
		}
	}
	if rPrOmittedWithZero[c.name] && hasVal && val == "0" {
		return true
	}
	if rPrOmittedWithHundred[c.name] && hasVal && val == "100" {
		return true
	}
	if rPrOmittedWithBaseline[c.name] && hasVal && val == "baseline" {
		return true
	}
	if rPrOmittedWithNoStrike[c.name] && hasVal && val == "noStrike" {
		return true
	}
	if rPrOmittedWithBlack[c.name] && hasVal && val == "000000" {
		return true
	}
	return false
}

// parseRPrChildVal extracts the `w:val` (or bare `val`) attribute value
// from a serialised single rPr child element XML fragment, e.g.
// `<w:rtl w:val="0"/>` → ("0", true). Returns ("", false) when no `val`
// attribute is present (a bare `<w:rtl/>` is "val=true" by default and
// should NOT be minified).
//
// The fragment is always one element with no nested children, produced by
// serializeRPrChildElement / serializeWithCapture in this same file, so a
// scoped string scan is sufficient — no need to wrap-and-decode through
// encoding/xml.
func parseRPrChildVal(elemXML string) (string, bool) {
	// Find the end of the start tag (`>` or `/>`); we only ever need
	// attributes from the opening tag.
	end := strings.IndexAny(elemXML, ">")
	if end < 0 {
		return "", false
	}
	head := elemXML[:end]
	for _, key := range []string{` w:val="`, ` val="`} {
		if _, after, ok := strings.Cut(head, key); ok {
			rest := after
			before, _, ok := strings.Cut(rest, "\"")
			if !ok {
				return "", false
			}
			return before, true
		}
	}
	return "", false
}

// parseRunPropsFromRaw re-parses an already-captured <w:rPr>...</w:rPr>
// blob (as produced by captureRawElement) for typed properties. Used by
// callers that need to keep the raw rPr around for opaque emission yet
// also need the strongly-typed runProps view (e.g. complex-field run
// capture, where the entire <w:r> is preserved verbatim AND the typed
// props feed downstream merging / style-optimisation passes).
//
// The captured blob uses the bare "w:" prefix (the writer's canonical
// prefix table — captureRawElement → writeElementName) but carries no
// xmlns binding, so encoding/xml would otherwise leave the prefix
// unbound and downstream serialisation via prefixForNamespace would
// drop the prefix entirely. Wrap the blob in a synthetic root element
// that declares the standard WML namespaces so the decoder hydrates
// the same Name.Space URIs the on-the-fly path produces (compare
// runprops.go:484 writeStartTag, which keys off prefixForNamespace).
//
// The strict parameter selects which WML namespace the "w" prefix is
// bound to: when true, the bare-"w:" elements re-hydrate into the
// Strict OOXML URI (Names.Space == wmlStrictNamespace), which the
// parseRunProps lang-skip gate uses to mirror upstream Okapi's
// namespace-keyed RUN_PROPERTY_LANGUAGE QName behaviour
// (Namespaces.java:26-27). Without this, raw-captured rPr from a
// Strict OOXML document would re-hydrate as transitional WPML and
// parseRunProps would incorrectly strip <w:lang> from rPrChildren.
func parseRunPropsFromRaw(rPrXML string, aggressive bool, strict bool) (runProps, error) {
	wNS := wmlNamespace
	if strict {
		wNS = wmlStrictNamespace
	}
	wrapped := `<root xmlns:w="` + wNS + `"` +
		` xmlns:w14="http://schemas.microsoft.com/office/word/2010/wordml"` +
		` xmlns:w15="http://schemas.microsoft.com/office/word/2012/wordml"` +
		` xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"` +
		` xmlns="` + wNS + `">` +
		rPrXML + `</root>`
	d := newRawDecoderString(wrapped)
	// Drain past <root> and the inner <w:rPr> start tag so
	// parseRunProps sees the rPr children, matching the original
	// on-the-fly call shape (which is invoked already positioned past
	// the <w:rPr> start element by the parent <w:r> loop).
	startsSeen := 0
	for {
		tok, err := d.Token()
		if err != nil {
			return runProps{}, err
		}
		if _, ok := tok.(xml.StartElement); ok {
			startsSeen++
			if startsSeen == 2 {
				break
			}
		}
	}
	return parseRunProps(d, aggressive)
}

// parseRunPropsFromRawCached memoizes parseRunPropsFromRaw within the part
// (#608, O1). The returned runProps carries a freshly cloned rPrChildren
// slice so callers may mutate it in place (e.g. the minification passes in
// parseParagraph reuse the slice's backing array) without corrupting the
// cached entry — the result is byte-identical to the uncached path.
func (p *wmlParser) parseRunPropsFromRawCached(rPrXML string) (runProps, error) {
	if p.rawRPrCache != nil {
		if cached, ok := p.rawRPrCache[rPrXML]; ok {
			cached.rPrChildren = slices.Clone(cached.rPrChildren)
			cached.rPrOff = slices.Clone(cached.rPrOff)
			return cached, nil
		}
	}
	props, err := parseRunPropsFromRaw(rPrXML, p.cfg.AggressiveCleanup, p.strict)
	if err != nil {
		return runProps{}, err
	}
	if p.rawRPrCache == nil {
		p.rawRPrCache = map[string]runProps{}
	}
	// Store a copy whose rPrChildren is independent of the returned slice
	// so a later cache hit (which clones again) and the current caller's
	// mutations never alias the same backing array.
	stored := props
	stored.rPrChildren = slices.Clone(props.rPrChildren)
	stored.rPrOff = slices.Clone(props.rPrOff)
	p.rawRPrCache[rPrXML] = stored
	return props, nil
}

// skipElement skips past the current element and all its children.
func skipElement(d *rawDecoder) error {
	depth := 1
	for depth > 0 {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return nil
}

// serializedRPrChild bundles the two serialisations parseRunProps
// needs in lockstep: the legacy full-namespace-URI form (for
// otherXML, kept for backwards compatibility with code paths that
// never write it back) and the WML-prefixed form (for the writer's
// per-source-run rPr re-emission, #592). Built in a single subtree
// walk so the decoder is consumed exactly once per element.
type serializedRPrChild struct {
	legacy      string // "<http://schemas..../wordprocessingml/2006/main:rStyle ...>"
	wmlPrefixed string // "<w:rStyle ...>" — what the writer needs
}

// serializeWithCapture walks the start element's subtree and returns
// both serialisation forms.
func serializeWithCapture(d *rawDecoder, start xml.StartElement) (serializedRPrChild, error) {
	var legacy, wml strings.Builder
	writeStartTagLegacy(&legacy, start)
	writeStartTag(&wml, start)

	depth := 1
	var legacyInner, wmlInner strings.Builder
	for depth > 0 {
		tok, err := d.Token()
		if err != nil {
			return serializedRPrChild{}, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			writeStartTagLegacy(&legacyInner, t)
			legacyInner.WriteString(">")
			writeStartTag(&wmlInner, t)
			wmlInner.WriteString(">")
		case xml.EndElement:
			depth--
			if depth > 0 {
				legacyInner.WriteString("</")
				if t.Name.Space != "" {
					legacyInner.WriteString(t.Name.Space)
					legacyInner.WriteString(":")
				}
				legacyInner.WriteString(t.Name.Local)
				legacyInner.WriteString(">")
				wmlInner.WriteString("</")
				wmlInner.WriteString(prefixForNamespace(t.Name.Space))
				wmlInner.WriteString(t.Name.Local)
				wmlInner.WriteString(">")
			}
		case xml.CharData:
			legacyInner.Write(t)
			wmlInner.Write(t)
		}
	}

	if legacyInner.Len() == 0 {
		legacy.WriteString("/>")
	} else {
		legacy.WriteString(">")
		legacy.WriteString(legacyInner.String())
		legacy.WriteString("</")
		if start.Name.Space != "" {
			legacy.WriteString(start.Name.Space)
			legacy.WriteString(":")
		}
		legacy.WriteString(start.Name.Local)
		legacy.WriteString(">")
	}
	if wmlInner.Len() == 0 {
		wml.WriteString("/>")
	} else {
		wml.WriteString(">")
		wml.WriteString(wmlInner.String())
		wml.WriteString("</")
		wml.WriteString(prefixForNamespace(start.Name.Space))
		wml.WriteString(start.Name.Local)
		wml.WriteString(">")
	}
	return serializedRPrChild{legacy: legacy.String(), wmlPrefixed: wml.String()}, nil
}

// writeStartTagLegacy writes an opening tag using the full namespace
// URI as the prefix (encoding/xml's natural format). Mirrors the
// serializeElement loop pre-#592 for compatibility with the otherXML
// field that some tests assert against.
func writeStartTagLegacy(buf *strings.Builder, start xml.StartElement) {
	buf.WriteString("<")
	if start.Name.Space != "" {
		buf.WriteString(start.Name.Space)
		buf.WriteString(":")
	}
	buf.WriteString(start.Name.Local)
	for _, attr := range start.Attr {
		buf.WriteString(" ")
		if attr.Name.Space != "" {
			buf.WriteString(attr.Name.Space)
			buf.WriteString(":")
		}
		buf.WriteString(attr.Name.Local)
		buf.WriteString("=\"")
		buf.WriteString(attr.Value)
		buf.WriteString("\"")
	}
}

// serializeRPrChildElement captures an <w:rPr> child element and its
// content as a raw XML string, using WordprocessingML's "w:" element
// prefix and "w:" attribute prefix everywhere.
//
// Unlike the generic serializeElement (which writes Name.Space verbatim
// — Go's encoding/xml expands the prefix to the full namespace URI in
// Name.Space — the result of which is "<http://schemas..../wordprocessingml/2006/main:rStyle>"
// rather than "<w:rStyle>"), this writer is dedicated to rPr children
// where the natural target prefix is "w:" and any non-WML attribute
// (xml:space, w14:foo, …) keeps its original prefix as best we can
// reconstruct from the namespace URI.
//
// Used by parseRunProps to populate rPrChildren so the writer can re-emit
// each preserved child verbatim into document.xml. #592.
func serializeRPrChildElement(d *rawDecoder, start xml.StartElement) (string, error) {
	var buf strings.Builder
	writeStartTag(&buf, start)

	depth := 1
	var inner strings.Builder
	for depth > 0 {
		tok, err := d.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			writeStartTag(&inner, t)
			inner.WriteString(">")
		case xml.EndElement:
			depth--
			if depth > 0 {
				inner.WriteString("</")
				inner.WriteString(prefixForNamespace(t.Name.Space))
				inner.WriteString(t.Name.Local)
				inner.WriteString(">")
			}
		case xml.CharData:
			inner.Write(t)
		}
	}

	content := inner.String()
	if content == "" {
		buf.WriteString("/>")
	} else {
		buf.WriteString(">")
		buf.WriteString(content)
		buf.WriteString("</")
		buf.WriteString(prefixForNamespace(start.Name.Space))
		buf.WriteString(start.Name.Local)
		buf.WriteString(">")
	}
	return buf.String(), nil
}

// writeStartTag writes the opening "<prefix:name attr1=\"v1\" ...>" portion
// of an element (no terminator) using prefixForNamespace to map xml.Name
// namespaces back to their compact WML/MC/W14 prefix.
func writeStartTag(buf *strings.Builder, start xml.StartElement) {
	buf.WriteString("<")
	buf.WriteString(prefixForNamespace(start.Name.Space))
	buf.WriteString(start.Name.Local)
	for _, attr := range start.Attr {
		// xmlns declarations from the source are already implicit on
		// the document element of the writer's output; redundant
		// xmlns="..." or xmlns:foo="..." attributes here would muddy
		// canonical comparisons. Skip them.
		if attr.Name.Local == "xmlns" || attr.Name.Space == "xmlns" {
			continue
		}
		buf.WriteString(" ")
		buf.WriteString(prefixForNamespace(attr.Name.Space))
		buf.WriteString(attr.Name.Local)
		buf.WriteString("=\"")
		buf.WriteString(escapeAttrVal(attr.Value))
		buf.WriteString("\"")
	}
}

// prefixForNamespace maps the most common OOXML namespace URIs back to
// their compact prefix as used by document.xml. Returns "" (empty
// prefix, becomes a bare local-name attribute or element) for unknown
// namespaces — fixture corpus is dominated by the WML/MC/W14 set so a
// fixed table is sufficient. The trailing colon is included.
//
// Mirrors okapi/filters/openxml/Namespaces.java which keeps a similar
// fixed-prefix table on the writer side.
func prefixForNamespace(ns string) string {
	switch ns {
	case "":
		return ""
	case "http://schemas.openxmlformats.org/wordprocessingml/2006/main":
		return "w:"
	case "http://purl.oclc.org/ooxml/wordprocessingml/main":
		// Strict OOXML WPML namespace (ISO/IEC 29500-1 §A.1). Same
		// `w:` prefix as transitional WPML — the writer always emits
		// the `w:` prefix regardless of which URI the document binds
		// it to, mirroring upstream Okapi's prefix-preservation
		// policy on round-trip.
		return "w:"
	case "http://schemas.openxmlformats.org/markup-compatibility/2006":
		return "mc:"
	case "http://schemas.microsoft.com/office/word/2010/wordml":
		return "w14:"
	case "http://schemas.microsoft.com/office/word/2012/wordml":
		return "w15:"
	case "http://schemas.microsoft.com/office/word/2006/wordml":
		return "wne:"
	case "http://www.w3.org/XML/1998/namespace":
		return "xml:"
	case "http://schemas.openxmlformats.org/officeDocument/2006/relationships":
		return "r:"
	case "http://schemas.openxmlformats.org/drawingml/2006/main":
		return "a:"
	case "http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing":
		return "wp:"
	case "http://schemas.openxmlformats.org/drawingml/2006/picture":
		return "pic:"
	case "urn:schemas-microsoft-com:vml":
		return "v:"
	case "urn:schemas-microsoft-com:office:office":
		return "o:"
	}
	// Unknown — emit bare local-name (the canonical comparator
	// handles namespace-prefixed/un-prefixed equivalence at a higher
	// layer; rPr children rarely sit outside the WML namespace).
	return ""
}

// escapeAttrVal performs the minimal XML attribute-value escaping
// required to round-trip an attribute value through serialisation.
// Mirrors the canonical attribute-value escaping pattern
// (RFC 7049 — XML 1.0 §3.3.3 attribute-value normalisation).
func escapeAttrVal(s string) string {
	if !strings.ContainsAny(s, `<>&"`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		switch r {
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '&':
			b.WriteString("&amp;")
		case '"':
			b.WriteString("&quot;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// attrVal returns the value of a named attribute (local name match with w: namespace).
func attrVal(el xml.StartElement, localName string) string {
	for _, a := range el.Attr {
		if a.Name.Local == localName {
			return a.Value
		}
	}
	return ""
}

// hasAttrVal returns true if the element has an attribute with the given local name and value.
func hasAttrVal(el xml.StartElement, localName, value string) bool {
	return attrVal(el, localName) == value
}

// isExplicitOffBIToggle reports whether a WPML <w:b> / <w:bCs> / <w:i>
// / <w:iCs> element carries an explicit clearing `val` attribute. Per
// ECMA-376-1 §17.3.2 (toggle properties), a bare element (no attribute)
// defaults to "true" — bold/italic ON — and an explicit `val="0"`,
// `"false"`, or `"off"` clears the toggle. The explicit-off form is
// preserved by parseRunProps in rPrChildren so paragraphs whose
// inherited style turns the toggle ON round-trip with the clearing
// override intact (1311.docx Heading2 → `<w:b/>` + `<w:bCs/>`).
func isExplicitOffBIToggle(t xml.StartElement) bool {
	return hasAttrVal(t, "val", "0") ||
		hasAttrVal(t, "val", "false") ||
		hasAttrVal(t, "val", "off")
}
