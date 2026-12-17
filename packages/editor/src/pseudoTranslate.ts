/**
 * Client-side pseudo-translation for the visual editor preview.
 *
 * The accent tables, markers and expansion come from the shared transform in
 * `@neokapi/i18n-react/runtime/pseudo`, whose tables are generated from the Go
 * package core/pseudo. The "Pseudo" preview therefore draws the same glyphs
 * the catalog build writes, without a server round-trip.
 */

import {
  pseudoAccent as accent,
  pseudoTransform,
  pseudoWrap as wrap,
  type PseudoStyle,
} from "@neokapi/i18n-react/runtime/pseudo";

export type { PseudoStyle };

/** Accent the letters of one text run; the markers wrap the whole block. */
export function pseudoAccent(text: string, style: PseudoStyle = "qps"): string {
  return accent(text, style);
}

/** The markers a pseudo-translated block is wrapped in. */
export function pseudoWrap(text: string, style: PseudoStyle = "qps"): string {
  return wrap(text, style);
}

/** Pseudo-translate plain text: accents, the style's expansion, and markers. */
export function pseudoTranslate(text: string, style: PseudoStyle = "qps"): string {
  return pseudoTransform(text, { style });
}
