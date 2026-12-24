// Package openxml — per-source-run rPr preservation (#592).
//
// The native openxml reader normalises a small set of run-property
// toggles (b, i, u, strike, vertAlign, vanish, fontName) into the
// model's PcOpen/PcClose codes. Every other rPr child element
// (rStyle, rFonts, color, sz, szCs, lang, highlight, bCs, iCs, …)
// would historically be silently dropped on write because the
// renderWMLBlock pipeline only knows how to re-emit the model's
// toggle codes.
//
// To match Okapi's behaviour (which preserves the full <w:rPr>
// verbatim per source run — see RunBuilder.java in
// okapi/filters/openxml), we capture each source run's rPr child
// elements during parsing (parseRunProps populates
// runProps.rPrChildren), compute the per-paragraph intersection
// (commonRPrChildren), stash the intersection's serialisation in a
// Block annotation (openxmlSourceRPrAnnotationKey), and re-emit it
// from the writer on every <w:r> for the block. Native is FAITHFUL:
// the rPr is preserved inline. Upstream Okapi additionally runs
// WordStyleOptimisation to lift common rPr into a synthesised
// paragraph style (StyleOptimisation.java lines 96-129); native does
// not — the equivalence is proved in the parity comparator instead.
//
// References:
//   - ECMA-376-1 §17.3.2.30  <w:rPr> Run Properties.
//   - okapi/filters/openxml/RunBuilder.java lines 73-188 — every
//     non-toggle rPr child becomes a tracked Property on the run.
//   - okapi/filters/openxml/RunMerger.java lines 156-229 — adjacent
//     runs are mergeable only when their RunProperties are equal,
//     so multi-run paragraphs surface heterogeneous rPr to the
//     writer rather than collapsing to a single rPr-less <w:r>.
//   - okapi/filters/openxml/StyleOptimisation.java lines 96-129,
//     204-237 — upstream Okapi lifts common rPr across runs into a
//     synthesised paragraph style. Native does NOT: it is faithful and
//     keeps the rPr inline. Equivalence with Okapi's synth-pStyle form
//     is proved in the parity comparator's effective-rPr normalizer
//     (okapi-bridge/parity/roundtrip/normalizers_openxml.go), not in the writer.

package openxml

import (
	"slices"
	"strings"
	"unicode"

	"github.com/neokapi/neokapi/core/model"
)

// openxmlSourceRPrAnnotationKey is the model.Block.Annotations map
// key under which the writer reads the per-paragraph common rPr
// XML serialisation. The annotation value is a model.GenericAnnotation
// with Fields["xml"] holding the raw rPr-children XML to prepend on
// every emitted <w:r>.
const openxmlSourceRPrAnnotationKey = "openxml-source-rpr"

// openxmlPerRunRPrAnnotationKey is the model.Block.Annotations map
// key under which the writer reads the per-text-run rPr fragments —
// one entry per text-bearing source run, in source order, mirroring
// the upstream Okapi RunBuilder/RunMerger contract that every source
// run keeps its FULL rPr verbatim
// (okapi/filters/openxml/RunBuilder.java lines 73-188 and
// RunMerger.java lines 156-229: heterogeneous-rPr paragraphs surface
// multiple <w:r> elements, each with its own rPr, rather than
// collapsing to a single rPr-less <w:r>).
//
// The annotation value is a model.GenericAnnotation with
// Fields["fragments"] holding a []string. Each entry is the
// children-only XML of one source run's <w:rPr> (no <w:rPr>
// wrapper), in the same order as the text-bearing entries of
// `runs []textRun` (i.e. excluding sentinels and line
// breaks — see `commonRPrChildren` for the exact filtering rule).
// An entry is the empty string when the corresponding run had no
// rPr children at all.
//
// This is the reader-side capture half of the per-run rPr sidecar
// described in PARITY_NOTES.md (1083-* per-run rPr cluster). The
// writer wire-up (Phase 2) will consume this annotation; until then
// it is stashed but not read, so behaviour is unchanged.
//
// References:
//   - ECMA-376-1 §17.3.2 — <w:rPr> on <w:r>.
//   - okapi/filters/openxml/RunBuilder.java lines 73-188 — every
//     source run carries its full rPr through the builder.
//   - okapi/filters/openxml/RunMerger.java lines 156-229 —
//     RunProperties.equals gates run fusion, so heterogeneous rPr
//     stays heterogeneous on the way to the writer.
const openxmlPerRunRPrAnnotationKey = "openxml-per-run-rpr"

// openxmlPerRunSrcRunStartAnnotationKey is the model.Block.Annotations
// map key under which the writer reads the per-text-run "starts a new
// source <w:r>" boolean sidecar — one entry per text-bearing source
// run, in source order, aligned with the perRunRPr fragments.
//
// The reader sets textRun.srcRunStart on the FIRST emission of each
// source <w:r>; perRunSrcRunStartFlags copies that signal into the
// sidecar so the writer can decide whether a text run should reuse
// the still-open <w:r> from a preceding standalone <w:br/> / <w:tab/>
// or open a fresh <w:r>. Mirrors upstream Okapi RunBuilder
// (okapi/filters/openxml/RunBuilder.java:73-188) which scopes
// <w:br/> / <w:tab/> markup chunks to their containing <w:r>;
// RunMerger does not fuse runs across source-run boundaries
// (RunMerger.java:156-229). Per ECMA-376-1 §17.3.2.1 (CT_R) the
// <w:r> envelope is meaningful even when the rPr is identical to
// a neighbouring run.
//
// The annotation value is a model.GenericAnnotation with
// Fields["flags"] holding a []bool. Length equals the perRunRPr
// fragments length; entry i is true iff the i-th text-bearing source
// run was the FIRST content of a fresh source <w:r> (i.e. preceded
// by nothing — no text, tab, or break — within that <w:r>).
const openxmlPerRunSrcRunStartAnnotationKey = "openxml-per-run-src-run-start"

// perRunSrcRunStartFlags returns one bool per text-bearing source
// run, aligned with perRunRPrFragments. The boolean is true when
// the run was the FIRST textRun emitted from a fresh source <w:r>.
// Same filtering rule as perRunRPrFragments (skip sentinels and
// line breaks).
func perRunSrcRunStartFlags(runs []textRun) []bool {
	var out []bool
	for _, r := range runs {
		if isSentinel(r.text) {
			continue
		}
		if r.lineBreak {
			continue
		}
		out = append(out, r.srcRunStart)
	}
	return out
}

// openxmlPerRunInFieldDisplayAnnotationKey is the model.Block.Annotations
// map key under which the writer reads the per-text-run "is inside a
// complex field's extracted display text" boolean sidecar. The reader
// sets textRun.inFieldDisplay when extracting display text between a
// fldChar-separate and the matching fldChar-end of an extractable
// field; the writer uses this to keep the source's per-<w:r> envelopes
// distinct rather than fusing same-rPr neighbours into one <w:r>.
//
// Mirrors upstream Okapi parseComplexField (RunParser.java:461-542):
// extracted display text becomes RunText body chunks INSIDE the
// field's single RunBuilder, with Markup chunks preserving the
// source </w:r><w:r> boundaries — RunMerger never fuses these
// because they are not separate RunBuilders. Per ECMA-376-1 §17.16.5
// (Complex Fields) the field's display text retains the source's
// run grouping. Fixtures: 1083-empty-and-hyperlink-instructions.docx
// and the two hyperlink-and-* siblings.
//
// The annotation value is a model.GenericAnnotation with
// Fields["flags"] holding a []bool aligned with perRunRPr fragments.
const openxmlPerRunInFieldDisplayAnnotationKey = "openxml-per-run-in-field-display"

// perRunInFieldDisplayFlags returns one bool per text-bearing source
// run, aligned with perRunRPrFragments. Same filtering rule as
// perRunRPrFragments (skip sentinels and line breaks).
func perRunInFieldDisplayFlags(runs []textRun) []bool {
	var out []bool
	for _, r := range runs {
		if isSentinel(r.text) {
			continue
		}
		if r.lineBreak {
			continue
		}
		out = append(out, r.inFieldDisplay)
	}
	return out
}

// openxmlPerRunSourceHadRPrAnnotationKey is the model.Block.Annotations
// map key under which the writer reads the per-text-run "the source
// <w:r> declared a <w:rPr> child" boolean sidecar. Distinguishing
// "rPr was absent in source" from "rPr was present but stripped empty"
// matters when the run sits inside a cross-paragraph complex field's
// display region — upstream Okapi preserves the source rPr wrapper
// verbatim in that case (BlockTextUnitWriter.flush(Run.Markup) emits
// the raw `<w:rPr>` start/end events from the outer Run's body chunks),
// so the wire output carries `<w:rPr></w:rPr>` even when no rPr child
// survived stripping.
//
// The annotation value is a model.GenericAnnotation with
// Fields["flags"] holding a []bool aligned with perRunRPr fragments.
const openxmlPerRunSourceHadRPrAnnotationKey = "openxml-per-run-source-had-rpr"

// perRunSourceHadRPrFlags returns one bool per text-bearing source
// run, aligned with perRunRPrFragments. Same filtering rule as
// perRunRPrFragments (skip sentinels and line breaks).
func perRunSourceHadRPrFlags(runs []textRun) []bool {
	var out []bool
	for _, r := range runs {
		if isSentinel(r.text) {
			continue
		}
		if r.lineBreak {
			continue
		}
		out = append(out, r.sourceHadRPr)
	}
	return out
}

// perRunRPrFragments returns one rPr-children XML fragment per
// text-bearing source run in `runs`, in source order.
//
// The filtering rule mirrors `commonRPrChildren`: sentinel runs
// (tab/image/footnoteRef/hyperlink wrappers/paragraph-level
// opaque/field markup) and line breaks are skipped — they
// don't carry text the writer reuses a per-run rPr for. The result
// length therefore equals the number of text-bearing source runs.
//
// Each entry is the children-only XML serialisation (no <w:rPr>
// wrapper); a run whose rPr was empty (or absent entirely) yields
// the empty string at its slot.
//
// Per RunBuilder.java lines 73-188 the source run's full rPr — both
// the toggle children (b/i/u/strike/vertAlign/vanish) AND the
// non-toggle children (rStyle/color/sz/lang/highlight/...) — must
// be preserved. `runProps.rPrChildren` already excludes the toggles
// the native writer reconstructs from PcOpen/PcClose; per-run rPr
// emission must therefore COMBINE the per-run sidecar (non-toggle
// children) with the writer's toggle reconstruction at write time.
// Phase 1 only captures the sidecar; Phase 2 wires it into the
// writer.
func perRunRPrFragments(runs []textRun) []string {
	var out []string
	for _, r := range runs {
		if isSentinel(r.text) {
			continue
		}
		if r.lineBreak {
			continue
		}
		out = append(out, joinRPrChildren(r.props.rPrChildren))
	}
	return out
}

// openxmlOffRPrAnnotationKey is the model.Block annotation with the properties
// the texts of a paragraph switch off (runProps.rPrOff). Fields["fragments"] is
// a []string aligned with perRunRPrFragments, and Fields["common"] is what the
// paragraph as a whole switches off.
//
// They stand apart from the other two annotations because the codes of a block
// follow what those hold, and a property that is off is no code.
const openxmlOffRPrAnnotationKey = "openxml-off-rpr"

// offRPr is what the texts of a paragraph switch off.
type offRPr struct {
	common string
	perRun []string
}

// offCount is a property that is switched off in a number of the characters of
// a text. White space shows no property, so it is not counted.
type offCount struct {
	rPrChild
	chars int
}

// offCounts returns what the text of r switches off.
func (r textRun) offCounts() []offCount {
	if r.off != nil {
		return r.off
	}
	var out []offCount
	for _, c := range r.props.rPrOff {
		out = append(out, offCount{c, visibleChars(r.text)})
	}
	return out
}

// joinOff adds up two counts.
func joinOff(a, b []offCount) []offCount {
	for _, c := range b {
		if i := slices.IndexFunc(a, func(o offCount) bool { return o.name == c.name }); i >= 0 {
			a[i].chars += c.chars
		} else {
			a = append(a, c)
		}
	}
	return a
}

func visibleChars(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

// offRPrOf returns what the texts in runs switch off, with the same filtering
// rule as perRunRPrFragments. Where the reader joined words into one text that
// only some of them switch off, the text has what most of its characters have:
// no code marks the place where such words end. The same holds for the
// paragraph as a whole, where a text that switches the property on takes no
// part.
func offRPrOf(runs []textRun) offRPr {
	if !slices.ContainsFunc(runs, func(r textRun) bool { return len(r.off)+len(r.props.rPrOff) > 0 }) {
		return offRPr{}
	}
	var off offRPr
	var whole []offCount
	total := 0
	on := map[string]int{} // the characters each toggle is on for
	for _, r := range runs {
		if isSentinel(r.text) || r.lineBreak {
			continue
		}
		counts, chars := r.offCounts(), visibleChars(r.text)
		off.perRun = append(off.perRun, joinMostlyOff(counts, func(string) int { return chars }))
		whole = joinOff(whole, slices.Clone(counts))
		total += chars
		for name, isOn := range map[string]bool{
			"b": r.props.bold, "i": r.props.italic, "u": r.props.underline != "",
			"strike": r.props.strike, "vertAlign": r.props.vertAlign != "" && r.props.vertAlign != "baseline",
		} {
			if isOn {
				on[name] += chars
			}
		}
	}
	off.common = joinMostlyOff(whole, func(name string) int { return total - on[name] })
	return off
}

// joinMostlyOff returns the properties of counts that are off in most of the
// characters of a text that has chars of them.
func joinMostlyOff(counts []offCount, chars func(name string) int) string {
	var b strings.Builder
	for _, c := range counts {
		if n := chars(c.name); 2*c.chars > n || n == 0 {
			b.WriteString(c.xml)
		}
	}
	return b.String()
}

// blockOffRPr returns what the reader recorded under openxmlOffRPrAnnotationKey.
func blockOffRPr(block *model.Block) offRPr {
	if block == nil {
		return offRPr{}
	}
	a, _ := block.Anno(openxmlOffRPrAnnotationKey)
	g, _ := a.(*model.GenericAnnotation)
	if g == nil {
		return offRPr{}
	}
	perRun, _ := g.Fields["fragments"].([]string)
	common, _ := g.Fields["common"].(string)
	return offRPr{common: common, perRun: perRun}
}

// commonRPrChildren returns the rPr child elements present and
// equal across every text-bearing source run in the paragraph.
// Mirrors upstream Okapi
// StyleOptimisation.Default.commonRunPropertiesOf
// (StyleOptimisation.java lines 204-237): a child is in the result
// only when EVERY run carries an equal entry. Order is preserved
// from the first contributing run.
//
// <w:rFonts> is special-cased: the common rFonts is the per-attribute
// intersection of every run's rFonts (an attribute is kept iff every
// run that has rFonts agrees on the value AND every run has rFonts).
// This mirrors upstream Okapi's effective behaviour: RunMerger fuses
// adjacent runs whose rFonts are mergeable (RunFonts.canBeMerged +
// RunFonts.merge — okapi/filters/openxml/RunFonts.java lines 190-247)
// BEFORE StyleOptimisation runs, so by the time WSO sees the runs all
// rFonts are already the merged consensus and exact equality holds.
// Native does not run RunMerger, so we approximate the merge here.
// Per ECMA-376-1 §17.3.2.26, rFonts attributes (ascii, hAnsi, cs,
// eastAsia, *Theme, hint) are independent and an rFonts may carry any
// subset, so the per-attribute intersection is itself a valid rFonts.
//
// Sentinel runs (tab, image, footnoteRef, hyperlink wrappers,
// paragraph-level opaque, line breaks) are skipped — those are
// modelled as Placeholder/PcOpen/PcClose runs at the block level
// and don't carry a rPr the writer can reuse for surrounding text.
//
// When fewer than 1 text-bearing run is present (an empty paragraph
// or a paragraph with only sentinels), the result is empty (the
// writer falls through to its toggle-only rPr path).
func commonRPrChildren(runs []textRun) []rPrChild {
	// Side-effect pass: minify drawing-bearing sentinel runs' rPr
	// against the inherited paragraph-mark rPr context. Mirrors upstream
	// Okapi RunProperties.minified() (RunProperties.java:497-540) for the
	// specific case of a run that wraps only a `<w:drawing>` /
	// `<w:pict>` / `<w:object>` payload. See
	// minifyDrawingRunToggles for the full rationale.
	minifyDrawingRunToggles(runs)

	var common []rPrChild
	seeded := false
	// Track text-bearing runs so the rFonts merger sees the same
	// population the per-element intersection sees.
	var textRuns []textRun
	for _, r := range runs {
		if isSentinel(r.text) {
			continue
		}
		if r.lineBreak {
			continue
		}
		// A text-bearing run with no rPr at all clears the common
		// set: Okapi treats "direct rPr empty" as breaking the
		// intersection (StyleOptimisation.java lines 224-228).
		if len(r.props.rPrChildren) == 0 {
			return nil
		}
		textRuns = append(textRuns, r)
		if !seeded {
			common = append(common, r.props.rPrChildren...)
			seeded = true
			continue
		}
		common = intersectRPrChildren(common, r.props.rPrChildren)
		if len(common) == 0 {
			return nil
		}
	}
	if !seeded {
		return nil
	}
	// Re-merge rFonts using per-attribute intersection. The naive
	// intersection above keeps the seed run's rFonts only if every
	// run carries the BYTE-EQUAL same rFonts; otherwise rFonts is
	// dropped from common (and from the synthesised paragraph style
	// via WSO). Replace any kept rFonts entry with the per-attribute
	// merged form.
	merged, mergedOK := mergeRFontsAcrossRuns(textRuns)
	out := make([]rPrChild, 0, len(common)+1)
	rFontsInjected := false
	for _, p := range common {
		if p.name == "rFonts" {
			if !rFontsInjected {
				rFontsInjected = true
				if mergedOK {
					out = append(out, rPrChild{name: "rFonts", xml: merged})
				}
			}
			continue
		}
		out = append(out, p)
	}
	// If the seed run had rFonts but other runs differed → naive
	// intersection dropped it from `common`, and the for-loop above
	// never re-emitted it. The per-attribute merge may still yield a
	// non-empty rFonts, so inject it at the seed run's original rFonts
	// position so the resulting rPr-children list still respects ECMA-
	// 376-1 §17.3.1.29 / CT_RPrBase strict child order (rFonts comes
	// after rStyle but BEFORE every later property such as sz/szCs/u/
	// color/highlight/lang/...). Without this, a paragraph whose
	// runs disagree on eastAsia (e.g. Practice2 footer3.xml — text
	// runs with Times-only rFonts interleaved with tab runs that
	// carry Times+eastAsia) would emit `<w:rPr><w:sz/><w:szCs/>
	// <w:rFonts/></w:rPr>` while every per-run rPr fragment emits
	// `<w:rPr><w:rFonts/><w:sz/><w:szCs/></w:rPr>` — the writer's
	// effectiveRPr-vs-sourceRPr equality checks (used by the
	// inline-tab/br fusion path and the cross-run text close gate)
	// would fail purely on child order, blocking the run merge that
	// upstream Okapi achieves via RunMerger.canMergeWith
	// (RunMerger.java:156-229) operating on already-canonical-order
	// RunFonts (RunFonts.java:299-315 mergeContentCategories +
	// 355-388 getAttributes which iterates ContentCategory enum
	// values in CT_Fonts attribute order).
	if !rFontsInjected && mergedOK {
		insertAt := min(
			// Bound insertAt by the size of `out` (some preceding common
			// entries may have been intersected away).
			seedRFontsPosition(textRuns), len(out))
		out = append(out, rPrChild{}) // grow
		copy(out[insertAt+1:], out[insertAt:])
		out[insertAt] = rPrChild{name: "rFonts", xml: merged}
	}
	return out
}

// seedRFontsPosition returns the index of <w:rFonts> in the FIRST
// text-bearing run's rPrChildren — used to re-inject merged rFonts
// at its source position when intersection dropped it. Falls back to
// 0 when the seed run has no rFonts (anomalous: mergeRFontsAcrossRuns
// would have returned mergedOK=false in that case, so this branch
// should be unreachable). Per ECMA-376-1 §17.3.1.29 (CT_RPrBase) the
// strict child order requires rFonts to precede all properties that
// follow it in the schema (sz, szCs, u, color, highlight, lang, …);
// the seed run's source already obeys that order so re-using its
// rFonts position keeps the merged common-rPr in canonical order.
func seedRFontsPosition(textRuns []textRun) int {
	if len(textRuns) == 0 {
		return 0
	}
	for i, c := range textRuns[0].props.rPrChildren {
		if c.name == "rFonts" {
			return i
		}
	}
	return 0
}

// intersectRPrChildren returns the rPrChildren of `a` that are also
// in `b` by exact xml-equality. Order is preserved from `a`.
func intersectRPrChildren(a, b []rPrChild) []rPrChild {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	out := make([]rPrChild, 0, len(a))
	for _, p := range a {
		for _, q := range b {
			if p.name == q.name && p.xml == q.xml {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

// mergeRFontsAcrossRuns computes the per-attribute intersection of
// every run's <w:rFonts>. Returns the synthesised rFonts XML and true
// iff every text-bearing run has an rFonts AND the intersection is
// non-empty.
//
// Mirrors upstream Okapi RunFonts.canBeMerged + RunFonts.merge
// (okapi/filters/openxml/RunFonts.java lines 190-315) at the granularity
// our post-write pass can observe (we don't have detection categories,
// so we use simple per-attribute consensus).
//
// Attribute order in the output matches the FIRST text-bearing run
// that has rFonts (mirroring upstream which preserves the surviving
// run's source order through the merge — RunFonts.getAttributes
// iterates ContentCategory enum values in declaration order, but
// retains source order for attributes that survive the merge).
func mergeRFontsAcrossRuns(runs []textRun) (string, bool) {
	if len(runs) == 0 {
		return "", false
	}
	var firstAttrs []rfontsAttr
	allAttrSets := make([]map[string]string, len(runs))
	allRunAttrs := make([][]rfontsAttr, len(runs))
	for i, r := range runs {
		var rfonts *rPrChild
		for k := range r.props.rPrChildren {
			c := &r.props.rPrChildren[k]
			if c.name == "rFonts" {
				if rfonts != nil {
					return "", false // duplicate rFonts in one rPr → bail
				}
				rfonts = c
			}
		}
		if rfonts == nil {
			return "", false // some run lacks rFonts → not common
		}
		attrs, ok := parseRFontsAttrs(rfonts.xml)
		if !ok {
			return "", false
		}
		if i == 0 {
			firstAttrs = attrs
		}
		allRunAttrs[i] = attrs
		m := make(map[string]string, len(attrs))
		for _, a := range attrs {
			m[a.name] = a.value
		}
		allAttrSets[i] = m
	}
	// Per-category emit decision with theme/direct cross-equivalence.
	// Mirrors upstream Okapi RunFonts.mergeContentCategories
	// (RunFonts.java:299-315) iterating EVERY ContentCategory: for
	// each (direct, theme) pair the merged value is the agreed
	// effective category value (theme dominates direct per run).
	// When every run carrying the category agrees on the effective
	// value, we emit every (direct, theme) attribute any run authored
	// — preserving the per-side content-category-detection signal.
	//
	// FontThemeOverFont.docx: runs carry
	//   R1: ascii=minorHAnsi
	//   R3: ascii=Times, asciiTheme=minorHAnsi
	// Effective ASCII value resolves to minorHAnsi on both sides; the
	// merge keeps ascii=minorHAnsi (from R1) AND asciiTheme=minorHAnsi
	// (from R3), matching upstream's style-optimisation lift into the
	// synthesised pStyle. Per ECMA-376-1 §17.3.2.26 (CT_Fonts), the
	// theme variant overrides the direct attribute when the active
	// theme resolves to a known font, so the cross-equivalence is
	// semantically lossless.
	categoryEmit := make(map[string]string, 8)
	categoryAttrs := rFontsCategoryAttrSet()
	for _, pair := range rFontsThemePairs {
		// Compute each run's effective value for this category.
		// A run is "asserting" the category iff it has the direct
		// OR the theme attribute.
		type sample struct {
			eff string
			val map[string]string // attr name → value (direct/theme)
		}
		samples := make([]sample, 0, len(allAttrSets))
		for _, m := range allAttrSets {
			direct, hasDirect := m[pair.direct]
			theme, hasTheme := m[pair.theme]
			if !hasDirect && !hasTheme {
				continue
			}
			s := sample{val: map[string]string{}}
			switch {
			case hasTheme:
				s.eff = theme
			case hasDirect:
				s.eff = direct
			}
			if hasDirect {
				s.val[pair.direct] = direct
			}
			if hasTheme {
				s.val[pair.theme] = theme
			}
			samples = append(samples, s)
		}
		if len(samples) == 0 {
			continue
		}
		if len(samples) < len(allAttrSets) {
			// Some run lacks both direct and theme for this category —
			// intersection drops the pair (matching upstream's
			// mergeContentCategories returning null when only one side
			// is "detected" but native lacks the detection signal).
			continue
		}
		// All runs assert. Effective values must agree.
		eff := samples[0].eff
		agree := true
		for _, s := range samples[1:] {
			if s.eff != eff {
				agree = false
				break
			}
		}
		if !agree {
			continue
		}
		// Prefer "theme-less direct" for the direct slot — mirrors
		// upstream's containsDetected semantics where a direct
		// attribute without an accompanying theme is the detected
		// category value (see mergeContentCategories at RunFonts.java:
		// 299-315: when A has direct and B has theme, the merged
		// `fonts.get(contentCategory)` is A's direct value because A
		// is the run whose detection actually used the direct slot).
		var preferredDirect, preferredTheme string
		var preferredDirectFromThemeless bool
		var anyDirect, anyTheme bool
		for _, s := range samples {
			if _, hasD := s.val[pair.direct]; hasD {
				anyDirect = true
			}
			if _, hasT := s.val[pair.theme]; hasT {
				anyTheme = true
			}
		}
		for _, s := range samples {
			directVal, hasD := s.val[pair.direct]
			_, hasT := s.val[pair.theme]
			if hasD {
				if !hasT {
					if !preferredDirectFromThemeless {
						preferredDirect = directVal
						preferredDirectFromThemeless = true
					}
				} else if preferredDirect == "" && !preferredDirectFromThemeless {
					preferredDirect = directVal
				}
			}
			if hasT && preferredTheme == "" {
				preferredTheme = s.val[pair.theme]
			}
		}
		if anyDirect {
			categoryEmit[pair.direct] = preferredDirect
		}
		if anyTheme {
			categoryEmit[pair.theme] = preferredTheme
		}
	}
	// Non-category attributes (including hint): byte-equal
	// intersection. The hint slot's per-run merge (RunFonts.
	// mergeContentCategories HINT branch at RunFonts.java:300-304)
	// applies during the parse-time RunMerger; the WSO common-rPr
	// lift in this function operates on the POST-MERGE run population
	// and treats every property uniformly as "common iff every run
	// asserts the same byte-equal value". Mirrors upstream
	// StyleOptimisation.commonRunPropertiesOf
	// (StyleOptimisation.java:204-237) which compares Property
	// instances by Object.equals.
	var kept []rfontsAttr
	for _, a := range firstAttrs {
		if categoryAttrs[a.name] {
			// Category attribute — already handled above. Skip the
			// generic intersection; we'll merge in the per-category
			// emit set at the end.
			continue
		}
		ok := true
		for j := 1; j < len(allAttrSets); j++ {
			v, present := allAttrSets[j][a.name]
			if !present || v != a.value {
				ok = false
				break
			}
		}
		if ok {
			kept = append(kept, a)
		}
	}
	_ = allRunAttrs // retained for the per-category emit pass below; not read here.
	// Inject per-category emit attributes, preserving the first run's
	// attribute order where possible, then appending later-run-only
	// attributes (e.g. asciiTheme from R3 when R1 had only ascii).
	prefix := extractRFontsElemName(runs[0].props.rPrChildren)
	if prefix == "" {
		prefix = "w:rFonts"
	}
	// Walk first run's attribute order; emit any category attr that
	// matches an emit entry, then non-category kept attrs in their
	// natural order; then append later-run category attrs in their
	// source order.
	seenCategory := make(map[string]bool, len(categoryEmit))
	var emitted []rfontsAttr
	for _, a := range firstAttrs {
		if categoryAttrs[a.name] {
			if v, ok := categoryEmit[a.name]; ok && !seenCategory[a.name] {
				emitted = append(emitted, rfontsAttr{name: a.name, value: v, quote: a.quote})
				seenCategory[a.name] = true
			}
		}
	}
	// Append any category attribute that the first run lacked but a
	// later run authored (e.g. asciiTheme from R3).
	for i := 1; i < len(runs); i++ {
		attrs, _ := parseRFontsAttrs(runFontsXMLOf(&runs[i]))
		for _, a := range attrs {
			if !categoryAttrs[a.name] {
				continue
			}
			if v, ok := categoryEmit[a.name]; ok && !seenCategory[a.name] {
				emitted = append(emitted, rfontsAttr{name: a.name, value: v, quote: a.quote})
				seenCategory[a.name] = true
			}
		}
	}
	// Append non-category kept attrs in their order.
	emitted = append(emitted, kept...)
	if len(emitted) == 0 {
		return "", false
	}
	var b strings.Builder
	b.WriteByte('<')
	b.WriteString(prefix)
	for _, a := range emitted {
		b.WriteByte(' ')
		b.WriteString(a.name)
		b.WriteByte('=')
		q := a.quote
		if q == 0 {
			q = '"'
		}
		b.WriteByte(q)
		b.WriteString(a.value)
		b.WriteByte(q)
	}
	b.WriteString("/>")
	return b.String(), true
}

// runFontsXMLOf returns the rFonts child XML on a textRun, or "".
func runFontsXMLOf(r *textRun) string {
	for k := range r.props.rPrChildren {
		c := &r.props.rPrChildren[k]
		if c.name == "rFonts" {
			return c.xml
		}
	}
	return ""
}

// extractRFontsElemName (rPrChild slice version) returns the prefixed
// element name of the first rFonts found in the children, e.g.
// "w:rFonts". Returns "" if not found or malformed.
func extractRFontsElemName(children []rPrChild) string {
	for _, c := range children {
		if c.name != "rFonts" {
			continue
		}
		if len(c.xml) < 2 || c.xml[0] != '<' {
			return ""
		}
		end := strings.IndexAny(c.xml[1:], " \t\n\r/>")
		if end < 0 {
			return ""
		}
		return c.xml[1 : 1+end]
	}
	return ""
}

// joinRPrChildren concatenates the children's raw XML in source
// order. Returns the empty string for an empty slice.
func joinRPrChildren(children []rPrChild) string {
	if len(children) == 0 {
		return ""
	}
	var b strings.Builder
	for _, c := range children {
		b.WriteString(c.xml)
	}
	return b.String()
}

// minifyDrawingRunToggles strips bare-on `<w:b/>` / `<w:bCs/>` /
// `<w:i/>` / `<w:iCs/>` from the rPr of every drawing-bearing sentinel
// run (`<w:drawing>` / `<w:pict>` / `<w:object>` payload) in the
// paragraph. Mirrors a narrow slice of upstream Okapi
// RunProperties.minified() (RunProperties.java:497-540) for the case
// where the run's resolved chain — paragraph-style + docDefaults +
// paragraph-mark rPr — declares the toggle's effective ON value via a
// preceding pPr/rPr context. The drawing-bearing run wraps only an
// opaque payload (no text body), so the toggle has no rendering effect:
// upstream's RunBuilder materialises the source RunProperty literally,
// then BlockTextUnitWriter.flush(...) feeds it through minified() against
// the combinedRunProperties chain (`paragraphStyle + runStyle +
// runProperties`, see RunProperties.combinedRunProperties usage in
// StyledTextPart line 642-644 / BlockTextUnitWriter.java:238-251).
// Bare-on toggles whose ON value is also declared in the inherited chain
// drop out of the run-level rPr.
//
// Why we can apply this unconditionally for drawing sentinels:
//
//   - A drawing run carries no character data, so the toggle has no
//     visible effect on rendering. ECMA-376-1 §17.3.2.1 (`<w:b>`) and
//     §17.3.2.13 (`<w:i>`) describe toggle properties as boolean
//     formatting on text content; a drawing's runProperties context
//     is used by upstream Okapi only to keep the source `<w:r>`'s
//     RunProperties materialised on output (RunBuilder.java:73-188),
//     not to influence the drawing payload. Stripping the toggle
//     leaves the drawing identical on the wire.
//   - The strip is gated on the BARE-ON form (`<w:b/>` without
//     attributes). Explicit-off (`<w:b w:val="0"/>`) and explicit-on
//     (`<w:b w:val="1"/>`) forms are NOT stripped — those carry
//     clearing/asserting semantics against the inherited chain and
//     would alter the effective formatting if removed. Per ECMA-376-1
//     §17.3.2.1 the bare element and `w:val="true"` / `w:val="1"` /
//     `w:val="on"` are equivalent ON states; the bare form is the only
//     authoring shape upstream's minified() drops at parse time.
//   - The mirror toggles `<w:bCs/>` / `<w:iCs/>` follow the same rule
//     (ECMA-376-1 §17.3.2.16 / §17.3.2.17): complex-script halves of
//     the bold/italic pair, also toggle properties with the same
//     minification behaviour.
//
// Fixture: graphicdata.docx — the `<w:txbxContent>` body's
// drawing-bearing run authors `<w:rPr><w:rFonts/><w:b/><w:bCs/>
// <w:noProof/><w:color/></w:rPr><w:drawing>...`, with `<w:b/>` /
// `<w:bCs/>` inherited from the paragraph-mark rPr's
// `<w:rFonts/><w:b/><w:bCs/><w:color/>`. Upstream emits
// `<w:rPr><w:rFonts/><w:color/></w:rPr>` on the drawing run; without
// this strip native carries the redundant `<w:b/>` / `<w:bCs/>`
// through `serializeFullRPrXML(run.props)`.
//
// Scope: the strip applies ONLY to drawing-bearing sentinel runs
// (image-marker text starting with the run-level drawing/pict/object
// sentinel). Text-bearing runs go through the existing
// `RunProperties.minified()`-equivalent path in
// `parseParagraph` (wml.go's per-run subtractProps +
// minifyRPrChildren loop), which already honours docDefaults +
// paragraph style chains; the paragraph-mark rPr's role in
// `combinedRunProperties` is not modelled there but text runs
// generally agree on their toggle inheritance with the paragraph mark
// (RunMerger fuses same-rPr runs upstream), so the gap doesn't
// surface in the text-run population. Drawing-bearing runs are
// excluded from that loop by the `isSentinel` guard
// (parseParagraph line ~2285), so they don't pick up the existing
// minification — this helper fills that gap for the bare-on toggle
// case.
//
// runs is mutated in-place: `runs[i].props.bold` /
// `runs[i].props.italic` are cleared and the matching `<w:bCs/>` /
// `<w:iCs/>` entries in `runs[i].props.rPrChildren` are removed.
// `commonRPrChildren` and `perRunRPrFragments` skip sentinels by
// `isSentinel(r.text)`, so the mutation does not affect the
// text-run intersection — only the drawing run's own
// `serializeFullRPrXML(run.props)` output downstream (wml.go line
// ~4692, which threads the drawing run's source rPr into the
// `<w:r><w:rPr>...</w:rPr><w:drawing>...</w:drawing></w:r>`
// envelope).
func minifyDrawingRunToggles(runs []textRun) {
	for i := range runs {
		if !isDrawingSentinelText(runs[i].text) {
			continue
		}
		// Strip bare-on bold + matching bCs mirror.
		if runs[i].props.bold && runs[i].props.boldXML == "" {
			runs[i].props.bold = false
			runs[i].props.rPrChildren = removeBareOnByName(
				runs[i].props.rPrChildren, "bCs")
		}
		// Strip bare-on italic + matching iCs mirror.
		if runs[i].props.italic && runs[i].props.italicXML == "" {
			runs[i].props.italic = false
			runs[i].props.rPrChildren = removeBareOnByName(
				runs[i].props.rPrChildren, "iCs")
		}
	}
}

// isDrawingSentinelText reports whether the run's text marker
// indicates an opaque drawing/pict/object payload. Mirrors
// wml.go's isDrawingSentinel (kept here to avoid widening the
// surface area touched by this change): per the WML sentinel
// allocation in `isSentinel` (wml.go:5506-5534), the run-level
// drawing payload uses the sentinel rune U+0011 and the
// paragraph-level opaque payload (math, paragraph-level
// AlternateContent) uses U+0015. Both are valid carriers of
// `<w:drawing>` / `<w:pict>` / `<w:object>` markup that the writer
// re-emits verbatim from `run.data`.
func isDrawingSentinelText(text string) bool {
	if text == "" {
		return false
	}
	r := []rune(text)
	if len(r) == 0 {
		return false
	}
	return r[0] == '\u0011' || r[0] == '\u0015'
}

// removeBareOnByName returns a copy of children with the FIRST
// entry whose name == `name` AND whose xml is the BARE-ON form
// (`<w:NAME/>` exactly, no attributes) elided. Other forms
// (explicit-off `<w:NAME w:val="0"/>`, explicit-on
// `<w:NAME w:val="1"/>`) are preserved — those carry semantic
// override intent (clearing or asserting against the inherited
// chain) that must round-trip. If no bare-on entry matches the
// slice is returned unchanged. Mirrors indexOfBareOnRPrChild +
// removeRPrChildAt in runprops.go.
func removeBareOnByName(children []rPrChild, name string) []rPrChild {
	if len(children) == 0 {
		return children
	}
	want := "<w:" + name + "/>"
	for i, c := range children {
		if c.name != name {
			continue
		}
		if c.xml != want {
			continue
		}
		out := make([]rPrChild, 0, len(children)-1)
		out = append(out, children[:i]...)
		out = append(out, children[i+1:]...)
		return out
	}
	return children
}

// rfontsAttr is one attribute of a `<w:rFonts ...>` element (a prefixed
// name, its unescaped value, and the quote byte that delimited it in
// source). Used by the per-run rPr sidecar's content-category rFonts
// intersection (see commonRunFontsXML) and by runprops.go's rFonts
// theme-pair resolution. Per ECMA-376-1 §17.3.2.26 an `<w:rFonts>`
// carries any subset of the {ascii, hAnsi, cs, eastAsia, *Theme, hint}
// attributes.
type rfontsAttr struct {
	name  string // prefixed name as in source, e.g. "w:ascii"
	value string // unescaped value (quotes stripped)
	quote byte
}

// parseRFontsAttrs parses attributes of a self-closing or open-form
// <w:rFonts ...> element. Returns the attribute list in source order.
// Returns false if the element is malformed.
func parseRFontsAttrs(xmlStr string) ([]rfontsAttr, bool) {
	if len(xmlStr) < 2 || xmlStr[0] != '<' {
		return nil, false
	}
	// Skip element name.
	nameEnd := strings.IndexAny(xmlStr[1:], " \t\n\r/>")
	if nameEnd < 0 {
		return nil, false
	}
	rest := xmlStr[1+nameEnd:]
	// Find end of start-tag.
	before, _, ok := strings.Cut(rest, ">")
	if !ok {
		return nil, false
	}
	body := before
	if len(body) > 0 && body[len(body)-1] == '/' {
		body = body[:len(body)-1]
	}
	var attrs []rfontsAttr
	i := 0
	for i < len(body) {
		// Skip whitespace.
		for i < len(body) && (body[i] == ' ' || body[i] == '\t' || body[i] == '\n' || body[i] == '\r') {
			i++
		}
		if i >= len(body) {
			break
		}
		// Read name up to '='.
		eq := strings.IndexByte(body[i:], '=')
		if eq < 0 {
			return nil, false
		}
		name := strings.TrimRight(body[i:i+eq], " \t\n\r")
		i += eq + 1
		// Skip whitespace.
		for i < len(body) && (body[i] == ' ' || body[i] == '\t' || body[i] == '\n' || body[i] == '\r') {
			i++
		}
		if i >= len(body) {
			return nil, false
		}
		q := body[i]
		if q != '"' && q != '\'' {
			return nil, false
		}
		i++
		end := strings.IndexByte(body[i:], q)
		if end < 0 {
			return nil, false
		}
		val := body[i : i+end]
		i += end + 1
		attrs = append(attrs, rfontsAttr{name: name, value: val, quote: q})
	}
	return attrs, true
}
