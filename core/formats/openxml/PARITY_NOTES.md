# OpenXML parity divergence — working notes

Snapshot of the native OpenXML reader/writer divergence against the
okapi reference engine in okapi-bridge `parity/roundtrip` (suite
`TestRoundTrip_Coverage/openxml`).

This file is a working note for the next iteration of OpenXML parity
work. It is **not** an architecture decision and **not** user-facing
docs.

> **Per-fixture annotations live in the okapi-bridge repository, at
> [`parity/annotations/openxml.yaml`](https://github.com/neokapi/okapi-bridge/blob/main/parity/annotations/openxml.yaml)**
> — that file is the single source of truth that feeds the parity
> harness (which consults it to skip okapi-incapable fixtures) and the
> fail-new gate
> (`TestParityFailNew`, which refuses unannotated divergences).
> Severity values: `bug` (real defect), `cosmetic` (renders
> identically per spec), `native-more-correct` (native beats Okapi per
> spec), `fixture-bug` (upstream fixture itself unusable).

## Spec vs Okapi vs neokapi — three-way framing

The parity tier (above) measures **byte-equality against upstream
Okapi after canonicalization**. It does NOT measure spec
compliance. There are three distinct "correctness" questions we
care about, and they don't always agree:

### 1. Is native a valid ECMA-376 / ISO/IEC 29500 OOXML producer?

For 184 of 185 fixtures: yes. Native produces well-formed WordprocessingML
that any OOXML consumer (Word, LibreOffice, Pages, custom parsers)
would render identically to the source. The one bug: `delTextAmp`
(see below).

### 2. Is native byte-equal to Okapi after canonicalization?

For 175 of 185 fixtures: yes. The remaining 10:

- **5 fixtures** differ on rPr placement choices — both forms are
  spec-compliant and render identically, only verbosity differs.
  Examples:
  - Okapi strips moot rFonts attributes per ECMA-376-1 §17.3.2.26
    (rFonts categories only apply to characters in their script
    range — `cs="Courier New"` on a run with no complex-script text
    is a no-op the consumer ignores). Native preserves source.
  - Okapi lifts paragraph-wide common rPr into a synthesized pStyle
    (e.g. `NF974E24F-Normal1`) and strips it from runs. Native
    sometimes does the same, sometimes doesn't, depending on which
    runs share what.
  - Both choices are explicitly permitted by ECMA-376; consumers
    must produce identical rendering.
- **3 fixtures** (`956`, `N_001_Auswertung_Part2`, `neverendingloop`)
  where **native is MORE spec-correct than Okapi**: Okapi drops
  translatable text and `<w:tab/>` markers that appear before
  `<w:fldChar>` in the same source `<w:r>`. Per ECMA-376-1
  §17.3.2.1 (CT_R) every run child applies to the run; silent
  data loss on extraction is a bug. The parity tier reports
  these as divergent because the byte comparison is against
  Okapi — but functionally these are wins.
- **1 fixture** (`delTextAmp`): real native bug — single-char
  `<w:t>t</w:t>` carrying `<w:spacing w:val="-2"/>` is fused with
  the next run on the wire, losing character-kerning per
  ECMA-376-1 §17.3.2.35. Source-of-fusion still under
  investigation (sidecar is aligned; merge happens elsewhere).
- **1 fixture** (`830-7`): the pre-fldChar body text in a
  field-OPENING run is now preserved AND emitted fused inside one
  `<w:r>` alongside the fldChar-begin (#598 reader fix —
  `preFieldBody` guard in `parseRunWithFieldState` /
  `dropTextRuns`; the writer's existing `emitRunEnvelopes`
  same-source join produces the single envelope once the text is
  not dropped, so no separate writer-side fuse is needed). Two
  independent gaps keep it byte-divergent: (1) text authored
  BETWEEN a `<w:fldChar end/>` and a following `<w:fldChar begin/>`
  in one source run is still captured opaquely (untranslated)
  because eager raw-capture engages on field-active run entry; and
  (2) native drops the run-level redundant `<w:color w:val=
  "000000"/>` (`rPrOmittedWithBlack`) while Okapi preserves it for
  this fixture (830-7's docDefaults declares no `<w:color>`, so the
  run's color is NOT a precombined duplicate). Both touch global
  reader/WSO machinery with the cascade risk documented below.

### 3. Does Okapi match the spec where it differs from native?

Mostly yes — Okapi's choices are typically spec-compliant
"compact" forms. Two known exceptions:

- **Pre-fldChar content drop** (`956`, `N_001_Auswertung_Part2`,
  `neverendingloop`): Okapi silently drops `<w:t>` or `<w:tab/>`
  content that appears in the same source `<w:r>` before a
  `<w:fldChar>` marker. Native preserves the content (see commit
  bfed80d3). This is an Okapi extraction bug; native is more
  spec-correct.
- **Font-subset resolution** (`br2`): Okapi rewrites a source
  `<w:rFonts w:cs="Courier New"/>` (which is moot on the run's
  text per §17.3.2.26) into `<w:rFonts w:ascii="ONGPN A+ Garamond"/>`
  by resolving the style-chain ASCII font and emitting its
  subset-renamed form from `fontTable.xml`. Both reference valid
  fonts; only Okapi's choice round-trips byte-equal because it
  uses the font Word actually rendered with. Native's verbatim-
  source form is also valid (consumers re-resolve from chain).

### Summary

| Question | Score | Notes |
|---|---:|---|
| ECMA-376 spec compliance | 184/185 | only `delTextAmp` has real bug |
| Byte-equal to Okapi (parity tier) | 175/185 | as above |
| More-correct than Okapi | 3 | `956`, `N_001`, `neverendingloop` |
| Cosmetic divergence (spec-compliant, both OK) | 5 | `847-3`, `851`, `multiple_tabs`, `br2`, `StartsWithLineSeparator` |
| Real bugs needing fix | 2 | `delTextAmp` (kerning), `830-7` (#598 pre-fldChar text + fusion DONE; residual = end+begin same-run opaque text + redundant color strip) |

The parity tier counter is **not** the right success metric for
the residual gap — it's the right metric for the bulk fixtures
where both engines should agree, but it conflates "we lost data"
with "we made a different valid choice". The two-bug count (or
the 184/185 spec-compliance metric) is the more meaningful one.

## Status (2026-05-22) — WSO subsystem DELETED (capstone)

The Word Style Optimisation (WSO) subsystem has been **removed**. The
writer is now unconditionally **faithful**: it preserves source `rPr`
inline — no synthesised paragraph styles, no attribute stripping, no
global synth-ID counter. There is no `OptimiseWordStyles` config knob
anymore.

This is the net-simplification capstone of the faithful-writer design
(see `docs/internals/research/openxml-faithful-writer-design.md` §5).
Once the faithful default shipped (`OptimiseWordStyles=false`), WSO was
dead code in production — never invoked. Deleting it changed **nothing**
in the output: the openxml native parity tier stayed byte-identical at
**0 byte / 149 canon / 36 div** (same divergent set, same first-divergent
fixture `1311.docx`), and all faithful-path + parity tests stayed green.

**Deleted:**

- `style_optimization.go` (the WML synth-style machinery — `optimizeWMLPart*`,
  `optimizeParagraph`, `optimizeNestedParagraphs`, `commonRFonts`,
  `commonProps`, `styleHashRoot`, the synth-style ID stream, the
  `current{RTLChainStyles,SourceParagraphStyles,DefaultCharacterStyleToggles}`
  globals + their extractors, etc.) and its test file.
- The `OptimiseWordStyles` config field (`config.go`) + the writer's WSO
  plumbing in `Write` (synth-ID counter, WSO pre-pass, `wsoOptimised`,
  `pendingStyles`/late-emit, `shouldOptimiseWMLPart`, `wsoPartOrder`).
- The reader's `OptimiseWordStyles`-gated `parseStyles` call (the reader
  no longer subtracts style-inherited formatting; runs travel through
  with their direct `rPr`). `parseStyles` + `formatRPrChildXML` (its
  sole helper) were removed from `styles.go` as now-dead.

**Kept (shared / faithful / comparator):**

- `source_rpr.go`'s `commonRPrChildren` / `perRunRPrFragments` + the
  per-run rPr sidecar — the FAITHFUL writer uses these via `effectiveRPr`.
  `rfontsAttr` + `parseRFontsAttrs` moved here (shared with `runprops.go`).
- `dml_style_optimization.go` (`optimiseDMLBlockProperties`) — NOT WSO; it
  runs unconditionally during the always-on post-skeleton flush
  (`postNonWSOForName` → `stripDMLRunPropertyAttrs`) for captured DrawingML.
- `extractDocDefaultsToggleExplicitOff` + the per-Write `docDefaultsToggles`
  it fills on the `Writer` — in `writer.go`; the faithful
  `stripToggleMirrorChildren` / `stripBCsBlockedByPairing` consume them.
- The `styleMap` resolution methods (`effectiveProps`, `resolveProps`,
  `effectiveRPrChild*`, `mergeProps`, `subtractProps`, …) — still used by
  `wml.go`/`runprops.go` when a styleMap is supplied, and by unit tests.
- okapi-bridge `parity/roundtrip/normalizers_openxml.go` (the effective-rPr parity
  normalizer) — the COMPARATOR, untouched. It proves equivalence with
  Okapi's synth-pStyle form on both sides.

Equivalence-with-Okapi is proved in the **comparator**, not the producer,
by a new parity-only effective-rPr normalizer
(okapi-bridge `parity/roundtrip/normalizers_openxml.go`, `OpenXMLEffectiveRPr`)
that resolves ECMA-376-1 §17.7 style indirection on BOTH sides:
docDefaults → pStyle chain (`basedOn`) → rStyle chain → direct `rPr`
(combined by Okapi's `combineDistinct` replace-by-name rule), inlining the
resolved effective rPr onto each run and dropping the now-redundant
`<w:pStyle>`/`<w:rStyle>` refs + the style defs in `styles.xml`. It also
folds two clean spec equivalences: `<w:color w:val="auto">`≡`000000`
(§17.3.2.6) and toggle off-form≡absent / on-form-normalised (§17.3.2.1
CT_OnOff).

| Engine | Total | byte | canon | sem | div |
|---|---:|---:|---:|---:|---:|
| bridge (okapi-bridge) | 185 | 185 | 0 | 0 | 0 |
| native — WSO ON (old default) | 185 | 0 | 175 | 0 | 10 |
| native — WSO OFF, no normalizer | 185 | 0 | 109 | 0 | 76 |
| native — WSO OFF + effective-rPr normalizer | 185 | 0 | **149** | 0 | **36** |

**Style indirection is fully resolved**: the normalizer recovered 40
fixtures (109→149 canon), and EVERY pure style-indirection fixture
(pStyle/rStyle/docDefaults → effective rPr) now reaches canon — verified
by confirming no divergent fixture retains a `<w:pStyle>`/`<w:rStyle>`
formatting reference. The previously "architectural blocker" 847-3 is now
CANON (no synth-ID counter to cascade).

**#597 (delTextAmp) is RESOLVED** by the faithful default: the source
`<w:spacing w:val="-2"/>` is preserved verbatim and no `commonRFonts`
docDefaults overlay injects `<w:rFonts w:cs="Helvetica"/>` (verified:
source spacing count 1 → output 1; source rFonts cs=Helvetica count 1 →
output 1). Reclassified bug→cosmetic in the openxml annotation file.

**The residual 36 are NOT style indirection.** They are Okapi's
§17.3.2.26 **content-category** clarification (dropping complex-script
`bCs`/`iCs`/`szCs`/`rFonts cs=` on runs whose text has no complex-script
characters, and the non-complex `b`/`i`/`sz` mirror), plus highlight=white
and theme-color clarifications, plus a few genuine semantic divergences
(`HiddenExcluded` hidden-text extraction; `859` Okapi auto-`noProof` on
drawings; the `956`/`N_001`/`neverendingloop` native-more-correct trio).
The content-category drop is a text-driven RunFonts decision Okapi applies
BEFORE building its synth styles; it cannot be reconstructed symmetrically
in the comparator without dropping properties Okapi keeps as genuine
overrides (every approximation tried — preCombined-gated and
effective-set-unconditional — proved net-regressive against the WSO-off
baseline). It is the documented "RunFonts content-category port" residual
class (multi-day work; see the design note). All 36 are annotated in
the openxml annotation file; the fail-new gate is green.

## Earlier status (2026-05-16, WSO ON — pre-keystone)

| Engine | Total | byte | canon | sem | div |
|---|---:|---:|---:|---:|---:|
| bridge (okapi-bridge) | 185 | 185 | 0 | 0 | 0 |
| native (this package) | 185 | 0 | 175 | 0 | 10 |

**Important framing**: the parity tier above compares against
upstream Okapi as the reference. It does NOT measure spec
compliance. Per ECMA-376 (ISO/IEC 29500) analysis:

- **Spec-correctness**: native is correct on **183 of 185**
  fixtures. Two real data-loss bugs remain — `delTextAmp` (drops
  `<w:spacing w:val="-2"/>` per ECMA-376-1 §17.3.2.35) and
  `830-7` (#598 fixed the field-OPENING run's pre-begin body text;
  the residual data loss is the body text authored between a
  `<w:fldChar end/>` and a following `<w:fldChar begin/>` in one
  source run, still captured opaquely/untranslated).
- **Byte-equality vs Okapi after canonicalization**: 175 of 185.
  The 5 cosmetic divergences (`847-3`, `851`,
  `StartsWithLineSeparator`, `br2`, `multiple_tabs`) preserve
  source rPr verbatim while Okapi aggressively strips
  attributes that are moot for the run's actual content per
  ECMA-376-1 §17.3.2.26 (rFonts categories only apply to
  characters in their script range). Both forms render
  identically; only Okapi's is more compact.
- **Native is strictly more spec-correct than Okapi on 3
  fixtures** (`956`, `N_001_Auswertung_Part2`, `neverendingloop`):
  Okapi drops translatable text/tabs that appear before
  `<w:fldChar>` markup in the same source `<w:r>`. Native (since
  the pre-fldChar text-preservation fix) preserves them. The
  parity tier reports these as divergent because the comparison
  is byte-against-Okapi — but functionally these are wins.

### Verification of "cosmetic" divergences (2026-05-16)

Translatable text span counts per fixture (native vs Okapi
reference, post-canonicalization, all `word/*.xml` parts combined):

| Fixture | native | ref | Verdict |
|---|---:|---:|---|
| `847-3.docx` | 6 | 6 | ✓ no data loss, rPr placement differs only |
| `851.docx` | 9 | 9 | ✓ no data loss, rFonts attribute placement differs |
| `multiple_tabs.docx` | 4 | 4 | ✓ no data loss, rFonts placement differs |
| `br2.docx` (doc) | 5 | 4 | native splits a run into 2 — more granular but same content |
| `StartsWithLineSeparator.docx` | 4 | 3 | native splits — same content |
| `830-7.docx` | 18 | 18 | ✓ post-fix — pre-fldChar text now preserved |
| `delTextAmp.docx` footer1 | 23 | 25 | **REAL BUG** — see investigation notes below. |

### delTextAmp investigation notes (2026-05-16)

The bug surfaces as: in footer1.xml's "In any event, the total
aggregate liability of H.B. Fuller…" paragraph, native emits the
"In any event," run with rPr `<w:rFonts w:cs="Helvetica"/>`
(NOT in source) while the reference emits `<w:spacing w:val="-2"/>`
(which IS in source). The single-char `t` and following `he total…`
runs are fused in native; reference keeps them separate.

Source for the `In any event,` run carries rPr `<w:color
w:val="5F5F5F"/><w:spacing w:val="-2"/><w:sz w:val="12"/><w:szCs
w:val="12"/>` — neighbouring runs carry `<w:rFonts w:cs="Helvetica"/>
<w:iCs/><w:color w:val="5F5F5F"/><w:sz w:val="12"/><w:szCs
w:val="12"/><w:u w:val="single"/>` etc. The synth pStyle
`NF974E24F-Normal4` correctly contains `<w:color/><w:sz/>` (common
across runs); spacing should remain on the single run that
authored it.

Attempts that did NOT resolve it:
1. **Tighten `canBeMergedWithTexts` to refuse rPr-child-count
   asymmetry beyond rFonts** — cascaded into 8 other fixtures.
2. **Force-close run on srcRunStart in writer slow-path** —
   broad version cascaded into 8 fixtures; narrow version (only
   when sidecar nilled) had zero effect on delTextAmp, meaning
   the sidecar IS aligned for this case (perRunRPr is populated
   correctly).
3. **Instrument `mergeRuns`** — zero merges fire for the `ţ` +
   `ĥē` runs. The fusion happens elsewhere.
4. **Never strip `<w:spacing>` from per-run rPr in WSO's run-
   rewrite loop** — didn't help delTextAmp (so spacing isn't
   stripped by this path either), and cascaded 2 other fixtures.

Remaining hypothesis: the `<w:rFonts w:cs="Helvetica"/>`
injection onto the bare-rFonts source run happens via
`commonRFonts` (style_optimization.go:2869) which applies a
docDefaults overlay onto runs lacking direct rFonts and computes
a per-content-category intersection. The "In any event," run's
text contains no complex-script characters, so the cs="Helvetica"
from neighbours can "win" the intersection per the per-category
relaxation. This same path also somehow collapses the spacing
distinction. The reader/writer interaction here is non-local;
narrowing the fix without cascade requires either:
  - Instrumenting `commonRFonts` end-to-end for this paragraph
    to find the exact decision that materialises the wrong
    rFonts, OR
  - Treating spacing as a "rendering-critical" property that
    bypasses the entire WSO merge/lift chain on a per-run basis,
    OR
  - Faithfully porting Okapi's `RunFonts.canContentCategoriesBeMerged`
    + `RunFonts.merge` end-to-end so the strict-equality model
    matches upstream.

None of these are a one-line change. Marked for follow-up;
documented here so the next iteration starts with the failed
attempts ruled out.

**Residual 7 divergent fixtures** — none of these can be cleared
by single-file local fixes because they touch shared WSO machinery
(synth ID counter, common-rPr computation, run-merging) that has
180+ pre-existing fixtures depending on the current behavior. Each
targeted fix attempted in 2026-05-16 cascaded into 2-3 regressions:

| Fixture | Δbytes | Root area | Cascade-safe fix needs |
|---|---:|---|---|
| `830-7.docx` | +882 | Pre-fldChar text DONE (#598); residual = (a) end+begin same-run body text captured opaquely, (b) redundant `<w:color w:val="000000"/>` strip | (a) split the field-active eager-capture so a run that closes one field and opens another extracts the body text in between; (b) make `rPrOmittedWithBlack` respect whether docDefaults actually declares a color (cascade-prone — affects 1335-doc-properties.docx) |
| `847-3.docx` | +1042 | Cross-paragraph field continuation | Cross-paragraph field-depth tracking in WSO (must not perturb synth ID counter for unrelated paragraphs) |
| `851.docx` | +900 | East-Asian segment rFonts inheritance | Faithful RunFonts.canContentCategoriesBeMerged port (RunFonts.java:211-230) |
| `StartsWithLineSeparator.docx` | +61 | Bare run rFonts strip + synth on hAnsi remainder | Same as #851 + docDefaults rFonts overlay into synth style |
| `delTextAmp.docx` | +3742 | Textbox footer rPr — `<w:spacing>` dropped | Investigation needed |
| `multiple_tabs.docx` | +4629 | Font-category fragmentation + tab fusion | Same as #851 |
| `br2.docx` | +4707 | Font-subset rename (`ONGPN A+` prefix) via style chain | Port Okapi's font-subset infrastructure |

**Architectural blocker**: native and reference both run WSO with a
shared, monotonic synth-style ID stream (`NF974E24F-Normal1`,
`-Normal2`, etc.). For canonical-equality, native must visit
paragraphs in the exact same order AND make the exact same
synthesise/skip decision for each one, so the IDs align. Any
per-paragraph fix that changes a synth decision shifts every
subsequent synth ID by one, cascading divergence through the
remaining 178 currently-passing fixtures.

Genuinely clearing the residual 7 requires a coordinated port:
1. Cross-paragraph state model (open fields, revisions) mirroring
   Okapi's `BlockParser` invariants.
2. RunFonts content-category detection (`ContentCategoriesDetection.java`).
3. RunMerger faithful port (`RunMerger.java:156-229` — strict
   `RunProperties.equals`, not the relaxed text-aware variant we
   currently use).
4. Synth ID stream alignment — match Okapi's `IdGenerator` visit
   order paragraph-by-paragraph.

This is multi-day work, not single-session work. Each piece touches
the others.

### Recent architectural fix (2026-05-16)

- **effectiveRPr absent-vs-empty conflation** (commit 254bbcc4) —
  the per-run rPr sidecar's empty string was conflated between
  "sidecar slot absent" and "source `<w:r>` had no rPr". Bare source
  runs were falling back to `sourceRPr` (the paragraph-wide common
  subset), injecting common rFonts into them and fusing them with
  neighbours. Per `RunBuilder.java:73-188` each source run keeps
  its rPr verbatim; bare runs must emit without rPr. The fix only
  affects paragraphs where the alignment guard at writer.go:3206
  hasn't dropped the sidecar — for the residual 7 fixtures the
  guard fires (relaxed `canBeMergedWithTexts` causes count
  mismatch), so the fix is defensive correctness with no fixture
  flip observed. It will become load-bearing once the RunMerger
  faithful port lands (item 3 above), at which point the alignment
  guard will stop firing and the sidecar will flow through.

## Earlier status

| Engine | Total | byte | canon | sem | div |
|---|---:|---:|---:|---:|---:|
| bridge (okapi-bridge) | 185 | 185 | 0 | 0 | 0 |
| native (this package) | 185 | 0 | 143 | 0 | 42 |

## Recently cleared

- highlights_block.docx — WSO findFirstChild was searching for
  `<w:rPr>` anywhere in the parent's bytes via bytes.Index, which
  matched a deeply-nested rPr inside an `<mc:AlternateContent>` /
  `<w:drawing>` / `<wps:txbx>` / `<w:txbxContent>` payload. A
  drawing-only run like `<w:r><mc:AlternateContent>…<w:p><w:rPr>…
  </w:rPr></w:p>…</mc:AlternateContent></w:r>` was being mis-
  classified as having a direct rPr — the inner txbxContent
  paragraph's rPr leaked to the outer drawing-only run, polluting
  WSO's common-rPr lift with phantom properties. Fixed by walking
  past the parent's start tag, skipping whitespace, and requiring
  the next bytes to be `<w:NAME` (per ECMA-376-1 §17.3.1.10 and
  §17.3.2.1 — pPr/rPr MUST be the first child if present).
- OkapiMarkers.docx — rPrChildrenMergeable now refuses run merge
  when the property counts differ. Mirrors RunMerger.java:192-194's
  `numberOfRunProperties != numberOfOtherRunProperties → return
  false` short-circuit. A run with `<w:rFonts hint="eastAsia"/>` (1
  property) was fusing with a following bare run (0 properties),
  producing a single `<w:r><w:t> Content</w:t></w:r>` and losing
  the source-run boundary.
- HiddenTablesApachePoi.docx vanish form — `<w:vanish>` now
  preserves the explicit-on form (e.g. `w:val="on"`) through the
  round-trip. Mirrors boldXML / italicXML which already capture the
  explicit-on forms of `<w:b>` / `<w:i>`. ECMA-376-1 §17.3.2.42
  (CT_OnOff <w:vanish>): bare element and val="1"/"true"/"on" are
  equivalent ON states; upstream Okapi preserves the source
  RunProperty's exact QName + attributes.
- 830-2.docx, 830-6.docx — empty placeholder run preservation
  inside active complex fields. parseRunWithFieldState now emits a
  SubTypeFieldChar sentinel carrying the verbatim
  `<w:r><w:rPr>...</w:rPr></w:r>` payload when a run with no body
  chunks but a non-trivial rPr is encountered AND the parser is
  inside an active field (cfs.active). Empty placeholders OUTSIDE
  field state continue to be dropped — 830-6.docx para 5 is the
  canonical case where Okapi collapses the paragraph to
  `<w:p><w:pPr/></w:p>` without the placeholder.
- 830-2.docx, 830-6.docx text-run rPr — explicit-off
  `<w:rtl w:val="0"/>` is preserved on per-run rPr when the same rPr
  carries other non-default-valued siblings. Empirical match against
  upstream's reference output for 830-2.docx text runs (whose rPr
  authors rFonts/b/color/sz/szCs/highlight/u alongside rtl). The
  reordered-zip.docx case (rtl as the SOLE rPr child) continues to
  strip — that fixture's reference output emits `<w:r><w:t>` with no
  rPr at all, so the strip is correct when post-strip rPr would
  collapse. The synthesised paragraph style still drops rtl=0
  unconditionally (stripToggleMirrorsFromCommon) per upstream's
  830-2 reference where the synth NF974E24F-a1 has no rtl child.
- 848-nested-tables-with-revisions.docx — dropDeletedRows and
  dropEmptyTables now recurse into the body of each retained row /
  table so deleted nested rows and post-deletion empty inner tables
  get pruned. Per ECMA-376-1 §17.4.78 (CT_Row), §17.4.16 (CT_Cell),
  and §17.13.5.13 (deleted table row), nested tables are legal cell
  content and the row-deletion revision applies independently at
  every depth.
- Mauris.docx — cleared as a side effect of the rtl-preservation +
  empty-placeholder fixes (was diverging on the same rPr-strip path).

- WSO synthesis cluster — vanish promotion + paired explicit-off
  bCs/iCs preservation in synth rPr (8 fixtures: 948-1, vertAlign,
  830-1/3/5, content_category_test, lang, PageBreak):
  - `bCs`/`iCs` were unconditionally stripped from the synthesised
    pStyle's rPr on LTR paragraphs. The strip now respects the
    paired explicit-off rule (when both `<w:b val="0"/>` AND
    `<w:bCs val="0"/>` appear in the common, the `bCs` clearing
    override is preserved — it's needed to clear an inherited
    `bCs` from the parent style chain). Mirrors writer.go's
    stripToggleMirrorChildren which already implemented the
    pairing rule on per-run sidecar rPr. References: ECMA-376-1
    §17.3.2.16/.17, RunParser.canBeSkipped at RunParser.java:240-250.
  - `<w:vanish/>` was excluded from WSO promotion pending paragraph
    -style→run inheritance support in the native reader. allHidden()
    now consults `styleMap.effectiveProps(paraStyleID).vanish` so a
    paragraph whose vanish was promoted into a synthesised pStyle
    stays hidden on re-read (the inherited vanish keeps the
    allHidden guard firing). Edge case: when the source has no
    word/styles.xml, the synth pStyle's val is empty (upstream's
    StyleDefinitions.Empty.placedId() returns null), so the
    inheritance path can't recover stripped vanish — the run-strip
    pass now skips vanish in that case to keep TestRoundtripFormatted
    green. References: ECMA-376-1 §17.3.2.42, StyleOptimisation.java
    :96-129, WordDocument.java:335-337 styleOptimisationsFor() (only
    rStyle is on the WPML exclusion list).
  - `<w:br/>` sentinel runs now carry the source `<w:r>`'s rPr
    (was being reset to `runProps{}` at parse time). Per ECMA-376-1
    §17.3.2.1 (CT_R) every rPr child applies to the run regardless
    of its payload — vanish-bearing page-break runs (PageBreak.docx
    `<w:r><w:rPr><w:vanish/></w:rPr><w:br w:type="page"/></w:r>`)
    must round-trip with the vanish so WSO can lift it.
  - extractTxbxParagraph now applies the same allHidden guard as
    the outer parseParagraph branch so vanish-bearing textbox runs
    (Hidden_Textbox.docx) get routed through the hidden-text
    skeleton path instead of being extracted as translatable.
- `<w:cr/>` (ECMA-376-1 §17.3.3.4 carriage return) is captured via
  the existing  raw-run-markup sentinel so it round-trips
  inside the same envelope as the source `<w:r>`'s rPr (mirrors
  noBreakHyphen / softHyphen). Was being silently dropped via
  default-branch skipElement; MissingPara.docx authors `<w:cr/>`
  runs that previously vanished entirely.
- `<w:sym>` (CT_Sym, a character of a symbol font) goes through the same
  sentinel as a placeholder named "symbol". Its Ph.Data holds the source
  run's own `<w:rPr>`, and the writer gives it a `<w:r>` of its own.
  `testdata/symbols.docx`, written by LibreOffice, is the fixture.
- Source text containing private-use sentinel codepoints
  (U+E100..U+E10F) no longer gets misclassified as a synthetic
  `<w:tab/>` / `<w:drawing/>`. The buildBlock dispatch now uses
  EXACT match (`run.text == ""`) instead of `HasPrefix` for
  the single-char sentinels. Cleared OkapiMarkers.docx,
  1335-doc-properties.docx, 1440-default-formatting.docx — see
  commit "openxml: don't misclassify source text starting with
  private-use sentinel codepoints".
- `<w:br>` element attributes (`w:type="page"`, `w:type="column"`,
  `w:clear`) now survive round-trip in BOTH the canInline and the
  TypeBreak emit paths. Reader captures the full br element into
  `textRun.data`, buildBlock propagates as `Ph.Data`, writer
  prefers it over the literal `<w:br/>`. ECMA-376-1 §17.3.3.1.
- Cross-source-run br + text fusion: standalone `<w:br/>` source
  run followed by a separate text source-run with matching rPr
  now fuses into one `<w:r><w:br/><w:t>...</w:t></w:r>` per
  upstream RunMerger's rPr-only canMergeWith gate. The previous
  textSrcStart guard was over-conservative; removing it preserves
  the 1421-line-break.docx case (its third br is itself
  SubTypeBreakStandalone so step-3 closeRun fires regardless).
  Cleared OpenXmlRoundtripSoftLineBreaksDoNotTranslateTest
  CharacterStyle.docx.
- Cross-source-run br + raw markup fusion: a standalone br/tab
  followed by `<w:noBreakHyphen/>` or `<w:softHyphen/>` (Markup
  chunks emitted via flushMarkup, no break-induced run boundary)
  now fuses into one `<w:r>`. Mirrors upstream
  BlockTextUnitWriter.java:240-251 + 349-371. Cleared
  special-chars-and-linebreaks.docx.
- `<w:ruby>` (ECMA-376-1 §17.3.3.25) is now captured as opaque
  markup using the existing image-sentinel placeholder. Previously
  the dispatcher's default branch dropped the entire ruby subtree
  (translatable text inside `<w:rt>` and `<w:rubyBase>` was lost).
  Bridge keeps ruby content inline in its reference output, so
  verbatim capture matches the round-trip envelope. Cleared
  HelloWorld.docx, sample.docx, SampleRuby.docx.
- `<w:sdt>` envelopes around block-level paragraphs now survive
  round-trip. parseSDT writes `<w:sdt>` to the skeleton on entry,
  captures sdtPr / sdtEndPr raw and emits them inside the wrapper,
  recurses into nested `<w:sdt>` children, and emits
  `</w:sdtContent></w:sdt>` on close. Cleared watermark.docx.
- Inline drawing/pict/object/AlternateContent/ruby fused into
  preceding text-run envelope: a new SubTypeImageInline marks
  image Ph chunks that did NOT begin their source `<w:r>` (text
  preceded them inside the same `<w:r>`). The writer fuses such
  chunks into the still-open envelope when both sides have
  rPr-empty, mirroring `RunMerger`'s same-rPr fusion. Cleared
  gettysburg_en.docx (P3 source `<w:r><w:rPr/><w:t>N</w:t>
  <w:drawing>...</w:drawing></w:r>` + following text run).
- DML run-property strippable attributes (`lang`, `altLang`,
  `dirty`, `smtClean`, `err`, `noProof`) are now scrubbed from
  `<a:rPr>`/`<a:endParaRPr>`/`<a:defRPr>` start tags inside
  `<a:p>` paragraph bodies of captured `<w:drawing>` payloads.
  The strip is scoped to paragraph blocks (matching upstream
  Okapi's `BlockParser` / `RunParser` /
  `ParagraphBlockProperties.refine` invocation contexts) so
  list-style and table-style `<a:defRPr>` defaults inside
  `<a:lstStyle><a:defPPr>` are preserved verbatim. Mirrors
  upstream Okapi's `StrippableAttributes.DrawingRunProperties`
  (StrippableAttributes.java lines 67-100). Implemented in
  `writer.go::stripDMLRunPropertyAttrs`, applied during the
  WML post-skeleton flush in `postNonWSOForName`. Reduced
  divergence on `DrawingML_Test.docx` and `Hidden_Textbox.docx`.
- `AltContentEscaping.docx` — bare `<w:t>` inside `<mc:Choice>`
  now extracted via the new TEXT marker in
  `extractDrawingTranslations` (commit `397836ca`). The previous
  state preserved the wrapper verbatim so the `<w:t>` text never
  reached the translation pipeline.
- WSO recursion into `<w:txbxContent>` paragraphs
  (`optimizeNestedParagraphs`, commit `bfaf0b15`) brings several
  drawing-bearing fixtures (AlternateContent.docx,
  AlternateContentTest.docx) much closer to canon-equality —
  inner textbox paragraphs now synthesise their own pStyle and
  styleId numbering aligns with upstream's per-document
  IdGenerator stream.

## Outstanding clusters

### Heterogeneous per-run rPr (1083-* fixtures, plus a long tail)

**Fixtures**: `1083-date-and-hyperlink-instructions.docx`,
`1083-empty-and-hyperlink-instructions.docx`,
`1083-hyperlink-and-date-instructions.docx`,
`1083-hyperlink-and-empty-instructions.docx`. Likely a wider tail —
any paragraph whose source runs carry HETEROGENEOUS `<w:rPr>` (e.g.
some runs with `<w:rStyle>`, others without) hits this.

**Symptom**: A paragraph contains 2+ text-bearing source runs whose
`<w:rPr>` differ — typical case is a HYPERLINK complex field where
the displayed runs (after `<w:fldChar separate/>`) carry
`<w:rStyle val="Hyperlink"/>` and the surrounding runs do not. On
write, every run loses its distinctive `<w:rPr>` (the `rStyle`
disappears from the displayed runs).

**Cause**: The native pipeline collapses per-source-run rPr into a
**paragraph-wide common subset** at parse time
(`commonRPrChildren` in `source_rpr.go`, stashed under
`openxmlSourceRPrAnnotationKey`). The writer prepends this single
common rPr to every emitted `<w:r>`. When source runs have
heterogeneous rPr the intersection is empty (or strictly smaller than
any individual run's rPr), so distinctive children like `rStyle` are
lost on every output run.

Concretely for `1083-empty-and-hyperlink-instructions.docx`:

```
Source para 1:
  <w:r><w:rPr><w:lang/></w:rPr><w:t>A Text</w:t></w:r>
  <w:r ... fldChar begin/instrText/separate ... />            (field markup)
  <w:r><w:rPr><w:rStyle Hyperlink/><w:lang/></w:rPr><w:t> </w:t></w:r>
  <w:r><w:rPr><w:rStyle Hyperlink/><w:lang/></w:rPr><w:t>with</w:t></w:r>

commonRPrChildren = ∅ (run "A Text" lacks rStyle, lang is stripped)

Native output: every emitted <w:r> for translatable text has NO rPr,
so "with" loses its rStyle=Hyperlink.

Upstream Okapi output: each run keeps its own rPr verbatim.
```

**Upstream contract** (`okapi/filters/openxml/RunBuilder.java` 73-188,
`RunMerger.java` 156-229): every source run keeps its **full** rPr.
RunMerger only fuses adjacent runs whose `RunProperties.equals(...)`
(line 167). Heterogeneous-rPr paragraphs surface multiple `<w:r>`
elements, each with its own rPr. `WordStyleOptimisation`
(`StyleOptimisation.java` 96-237) lifts a paragraph's common rPr
**into a synthesised pStyle** rather than dropping it from the runs;
the per-run rPr stays put.

**Why current approach falls short**: `commonRPrChildren` is the
right input for **WSO**'s synthesised-pStyle path, but the writer
ALSO uses it as the per-run rPr — there's no separate
"per-run distinctive rPr" channel. Pseudo-translation preserves
1:1 source→target text-run correspondence
(`core/tools/pseudo.go` 327-359), so the model retains enough run
identity to support per-run rPr on write — what's missing is a
storage + emission channel.

**Fix sketch**: introduce a per-run rPr sidecar:

1.  Reader stashes a list of per-run rPr (rPrChildren XML strings),
    aligned with the text-bearing runs in source order, under a new
    annotation (e.g. `openxmlPerRunRPrAnnotationKey`). The list is
    ordered the same as `block.Source[0].Runs` text-bearing entries.
2.  Writer walks `preferredRuns(block)` and tracks a text-run index
    that increments on each `model.Run.Text` it emits. For each run,
    it consults the per-run rPr sidecar at that index and emits
    `<w:rPr>{per-run rPr}</w:rPr>` instead of (or in addition to,
    minus the common subset) the current paragraph-wide
    `sourceRPr`.
3.  When the per-run sidecar is **identical for every run** the
    writer can collapse to the existing `sourceRPr` path (and WSO
    can still lift it into a pStyle). When it differs, each
    distinct run gets its own rPr.
4.  WSO (`style_optimization.go`) already bypasses paragraphs whose
    runs carry exclusion properties (`rStyle`, `vanish`); the
    sidecar interacts cleanly because WSO operates on the writer's
    output, not on the model.

**Cost estimate**: medium. Reader changes are localised
(`buildBlock` populates the sidecar from `runs []textRun`). Writer
changes touch `renderWMLBlock` (and possibly the SML/DML fast
paths) to consume the sidecar. Pseudo-translation already preserves
per-run identity; AI/MT translation may not — needs verification on
real-translation flows.

**Why it isn't done in this commit**: out of scope for the time-box
(30-min investigation). The "opaque-chunk dragging" hypothesis from
de1848ab's note turned out to mis-characterise the problem — it's
not about cross-paragraph field state, it's about per-run rPr loss
that happens to be most visible on complex-field fixtures because
HYPERLINK display text always carries `rStyle`.

### 1145-colors* — writer slow-path collapses adjacent text runs

**Fixtures**: `1145-colors.docx`, `1145-colors-aggressive.docx`.

**Symptom (post-Phase-5)**: native still divergent despite the
per-run rPr trilogy. Native emits ONE `<w:r>` per paragraph carrying
the FIRST source run's rPr, losing colors from the remaining N-1
source runs. WSO then over-synthesises a `NF974E24F-Normal1`
paragraph style for the second paragraph (whose collapsed run has
non-empty rPr `<w:color w:val="A50021"/>`), since WSO sees a single
run with non-empty rPr and `commonProps([single])` = the rPr itself.

**Investigation summary**:

The Phase-5 agent's diagnostic ("WSO synthesises an extra paragraph
style — that's a follow-up in style_optimization.go") was incorrect.
Per-run rPrs are NOT actually preserved on the wire. WSO_DEBUG dump
of the WSO INPUT for `1145-colors.docx` shows:

```
<w:p><w:pPr><w:rPr><w:color w:val="C00000"/></w:rPr></w:pPr>
  <w:r><w:rPr><w:color w:val="A50021"/></w:rPr>
    <w:t xml:space="preserve">Ƥàŕàĝŕàƥĥ ŵĩţĥ ŕēď ćōĺōŕś.</w:t>
  </w:r>
</w:p>
```

Single `<w:r>` with all six source colors collapsed into the first
run's rPr (A50021). Bridge reference emits 6 distinct `<w:r>`
elements with their own per-run colors.

**Cause**: `renderWMLBlock`'s slow path
(`writer.go` ~line 1273-1300) keeps `inRun=true` across adjacent
`r.Text` runs — only `PcOpen`/`PcClose`/`Ph` runs call `closeRun()`.
Two adjacent text runs with different `effectiveRPr(idx)` values
fold into the same `<w:r>` because the second run's chars hit the
`if !inRun` skip and append directly without a new `<w:r>` wrapper
or fresh `emitRPr(idx)`. The per-run rPr sidecar slot 1+ is
effectively unreachable for adjacent text-text run pairs.

**Why a WSO-only fix won't help**: even bailing on style synthesis
in `style_optimization.go` only removes the synthesised `pStyle`
entry from `styles.xml`. The collapsed `<w:r>` in `document.xml`
still loses 5 of 6 source colors — `document.xml` stays divergent
on the colors alone.

**Real fix (writer.go, OUT OF SCOPE for this WSO-only iteration)**:
in the text-emission case at the top of the `for _, r := range
runs` loop, close the open `<w:r>` and reset state when transitioning
between two consecutive `r.Text` runs whose `effectiveRPr(textRunIdx)`
or `effectiveRPr(textRunIdx+1)` would differ. The closeRun()
helper already exists; the fix is conditioning it on rPr-slot
divergence between adjacent text runs (not just on toggle/code
boundaries). Mirrors upstream Okapi `RunMerger.canRunPropertiesBeMerged`
(`RunMerger.java:156-229`) — adjacent runs only fuse when
`RunProperties.equals()`; heterogeneous-rPr text runs MUST surface
as separate `<w:r>` elements.

Ground source for the writer fix:
- ECMA-376-1 §17.3.2.1 `<w:r>` Run — each `<w:r>` is a self-contained
  formatting unit; runs with different rPr must be separate runs.
- `okapi/filters/openxml/RunBuilder.java` lines 73-188 — every
  source run keeps its full rPr.
- `okapi/filters/openxml/RunMerger.java` lines 156-229 — adjacent
  runs only fuse when `RunProperties.equals()`.

### Other outstanding clusters

(Not investigated in this iteration — left as-is from the wider
divergence list. Look at the per-fixture parity report for current
status.)
