/**
 * Runtime pseudo-translation — accent + expand every string that
 * flows through the neokapi-i18n runtime, without touching a catalog.
 *
 * Unlike the CLI tool (`kapi pseudo-translate`) which builds a .kbf.json
 * ahead of time, this module hooks directly into the runtime and
 * transforms strings on the fly. No build step; toggle on/off from
 * the browser console; tune the algorithm (markers, expansion,
 * alphabet) without rebuilding.
 *
 * Usage:
 *   import { setPseudoMode } from "@neokapi/i18n-react/runtime/pseudo";
 *
 *   setPseudoMode({});                                 // on, defaults
 *   setPseudoMode({ expansion: 30 });                  // +30% length
 *   setPseudoMode({ alphabet: "wobbly" });             // different accent set
 *   setPseudoMode({ expansion: 50, expansionChar: "·" });
 *   setPseudoMode({ style: "qpa" });                   // the AI pseudo locale
 *   setPseudoMode(null);                               // off
 *
 * Stacks ON TOP of whatever the dict returns, so you can apply
 * pseudo to a real translation to see accent + expansion on the
 * actual target-language strings.
 */

import { setStringTransform, type StringTransformContext } from "./index.js";
import { protectionMask } from "./markers.js";
import {
  AUTO_EXPANSION,
  MARKUP_PATTERN,
  PAD_CHAR,
  PRINTF_PATTERN,
  PSEUDO_STYLES,
  type PseudoStyle,
} from "./pseudo-tables.gen.js";

export { PSEUDO_STYLES, type PseudoStyle } from "./pseudo-tables.gen.js";

export type AlphabetName = "accented" | "wobbly" | "none";

export interface PseudoConfig {
  /**
   * The pseudo locale to draw: `"qps"` (accents above the letter, `▒`
   * markers, no expansion) or `"qpa"` (accents below the letter, `⟦ ⟧`
   * markers, 30% expansion on short strings falling to 15% on long ones).
   * Default `"qps"`. The style sets the defaults of every other field.
   */
  style?: PseudoStyle;
  /** Characters prepended to every translated string. Default: the style's marker. */
  prefix?: string;
  /** Characters appended to every translated string. Default: the style's marker. */
  suffix?: string;
  /**
   * Extra expansion relative to the text length, 0..100. 0 = off. Default:
   * the style's own (0 for `qps`, the falling rule for `qpa`).
   *
   * Without `expansionChar`, the padding is a space and a run of `~` at the
   * end of the text, inside the markers, exactly as the catalog tool writes
   * it. With `expansionChar`, fillers are distributed between the words of
   * the source instead, which is a layout aid the catalog tool does not have.
   */
  expansion?: number;
  /** Character distributed between words for expansion. Unset: tail padding. */
  expansionChar?: string;
  /**
   * ASCII → replacement letter mapping. Named alphabets:
   *   - `"accented"` — the style's own table (default).
   *   - `"wobbly"` — varied mathematical letter forms, visually uneven.
   *   - `"none"` — pass letters through untouched (useful for
   *     padding-only / wrapping-only modes).
   * Or pass a custom `{ a: "ɐ", b: "q", ... }` map for full control.
   */
  alphabet?: AlphabetName | Record<string, string>;
}

/**
 * Well-known expansion characters consumers can surface in a picker
 * UI. Exported for reuse; the transform itself accepts any string.
 */
export const EXPANSION_CHAR_PRESETS: ReadonlyArray<{ value: string; label: string }> = [
  { value: "\u00b7", label: "Middle dot · (U+00B7)" },
  { value: "\u2022", label: "Bullet • (U+2022)" },
  { value: "\u2219", label: "Bullet operator ∙ (U+2219)" },
  { value: "\u2003", label: "Em space ␣ (U+2003)" },
  { value: "\u2009", label: "Thin space (U+2009)" },
  { value: "\u2500", label: "Box line ─ (U+2500)" },
  { value: "~", label: "Tilde ~" },
  { value: "-", label: "Hyphen -" },
  { value: "_", label: "Underscore _" },
];

// ── Alphabets ────────────────────────────────────────────────────

// The accent tables, markers and expansion rule come from the Go package
// core/pseudo through a generated module, so runtime-built pseudo matches
// catalog-built pseudo byte for byte. `qps` carries its marks above the
// letter, `qpa` below. tests/pseudo-parity.test.ts runs the Go golden strings
// through this module.
const ACCENTED: Record<string, string> = PSEUDO_STYLES.qps.table;

// "Wobbly" = letters that still read as their English source but
// look visibly bent off the upright baseline. Unicode has no
// reverse-italic Latin block, so true left-slant is unavailable; the
// cycle instead mixes slant-right with no-slant and with ornate
// hand-drawn forms so adjacent letters sit at visibly different
// angles and weights (a uniform slant would read as plain italic,
// which the eye stops noticing).
//
// Cycle (letter index mod 3):
//   0 → Mathematical Italic      — uniform ~12° right slant
//   1 → Mathematical Sans-Serif  — fully upright, breaks the italic
//                                  cadence ("the straight one")
//   2 → Mathematical Script      — flowy hand-drawn forms whose
//                                  per-letter angle varies, often
//                                  apparently back-leaning on
//                                  ascenders like `𝒽` / `𝓁` / `ℯ`
//
// Reserved codepoints fall back to their Letterlike Symbols
// substitutes (U+210x–U+213x), noted per line.
//
// Each value is a string with a single codepoint — legal in JS
// source and iterated correctly by `for...of`.
const WOBBLY: Record<string, string> = {
  // Lowercase a–z, cycle italic → sans-serif → script.
  a: "\u{1D44E}",
  b: "\u{1D5BB}",
  c: "\u{1D4B8}",
  d: "\u{1D451}",
  e: "\u{1D5BE}",
  f: "\u{1D4BB}",
  g: "\u{1D454}",
  h: "\u{1D5C1}",
  i: "\u{1D4BE}",
  j: "\u{1D457}",
  k: "\u{1D5C4}",
  l: "\u{1D4C1}",
  m: "\u{1D45A}",
  n: "\u{1D5C7}",
  o: "\u{2134}", // script o reserved → ℴ
  p: "\u{1D45D}",
  q: "\u{1D5CA}",
  r: "\u{1D4C7}",
  s: "\u{1D460}",
  t: "\u{1D5CD}",
  u: "\u{1D4CA}",
  v: "\u{1D463}",
  w: "\u{1D5D0}",
  x: "\u{1D4CD}",
  y: "\u{1D466}",
  z: "\u{1D5D3}",
  // Uppercase A–Z, same cycle.
  A: "\u{1D434}",
  B: "\u{1D5A1}",
  C: "\u{1D49E}",
  D: "\u{1D437}",
  E: "\u{1D5A4}",
  F: "\u{2131}", // script F reserved → ℱ
  G: "\u{1D43A}",
  H: "\u{1D5A7}",
  I: "\u{2110}", // script I reserved → ℐ
  J: "\u{1D43D}",
  K: "\u{1D5AA}",
  L: "\u{2112}", // script L reserved → ℒ
  M: "\u{1D440}",
  N: "\u{1D5AD}",
  O: "\u{1D4AA}",
  P: "\u{1D443}",
  Q: "\u{1D5B0}",
  R: "\u{211B}", // script R reserved → ℛ
  S: "\u{1D446}",
  T: "\u{1D5B3}",
  U: "\u{1D4B0}",
  V: "\u{1D449}",
  W: "\u{1D5B6}",
  X: "\u{1D4B3}",
  Y: "\u{1D44C}",
  Z: "\u{1D5B9}",
};

/**
 * Built-in alphabet map registry. Exported so UIs can list the
 * available presets without hard-coding the names.
 */
export const BUILT_IN_ALPHABETS: Record<AlphabetName, Record<string, string>> = {
  accented: ACCENTED,
  wobbly: WOBBLY,
  none: {},
};

function resolveAlphabet(
  name: PseudoConfig["alphabet"],
  style: PseudoStyle,
): Readonly<Record<string, string>> {
  const own = PSEUDO_STYLES[style].table;
  if (!name || name === "accented") return own;
  if (typeof name === "string") return BUILT_IN_ALPHABETS[name] ?? own;
  return name;
}

// ── Shared transform ─────────────────────────────────────────────
//
// These functions mirror core/pseudo/transform.go. The golden strings in
// core/pseudo/testdata/golden.json hold both to the same output.

const PRINTF = new RegExp(`^${PRINTF_PATTERN}`);
const MARKUP = new RegExp(`^${MARKUP_PATTERN}`);
const NONSPACING_MARK = /\p{Mn}/u;

/** Index of the `}` closing the `{` at `open`, or -1 when braces do not balance. */
function closingBrace(text: string, open: number): number {
  let depth = 0;
  for (let i = open; i < text.length; i++) {
    const c = text[i];
    if (c === "{") depth++;
    else if (c === "}") {
      depth--;
      if (depth === 0) return i;
    }
  }
  return -1;
}

/**
 * One `{...}` argument. A plural, selectordinal or select argument keeps its
 * name, keyword and selectors and has each form's message accented; any other
 * argument comes back unchanged.
 */
function accentArgument(arg: string, table: Readonly<Record<string, string>>): string {
  const inner = arg.slice(1, -1);
  const c1 = inner.indexOf(",");
  if (c1 < 0) return arg;
  const name = inner.slice(0, c1);
  if (/[{}]/.test(name)) return arg;
  const rest = inner.slice(c1 + 1);
  const c2 = rest.indexOf(",");
  if (c2 < 0) return arg;
  const kind = rest.slice(0, c2);
  const k = kind.trim();
  if (k !== "plural" && k !== "selectordinal" && k !== "select") return arg;
  const forms = accentForms(rest.slice(c2 + 1), table);
  if (forms === null) return arg;
  return `{${name},${kind},${forms}}`;
}

/**
 * The `selector {message}` pairs of a plural or select argument, each message
 * accented; null when the text is not a sequence of such pairs.
 */
function accentForms(forms: string, table: Readonly<Record<string, string>>): string | null {
  let out = "";
  let sawForm = false;
  for (let i = 0; i < forms.length;) {
    const c = forms[i];
    if (c === " " || c === "\t" || c === "\n" || c === "\r") {
      out += c;
      i++;
    } else if (c === "{") {
      const end = closingBrace(forms, i);
      if (end < 0) return null;
      out += "{" + accentWith(forms.slice(i + 1, end), table) + "}";
      sawForm = true;
      i = end + 1;
    } else if (c === "}") {
      return null;
    } else {
      let j = i;
      while (j < forms.length && !" \t\n\r{}".includes(forms[j])) j++;
      out += forms.slice(i, j);
      i = j;
    }
  }
  return sawForm ? out : null;
}

/** A slice of output: one accented character, or a token kept as written. */
interface Piece {
  text: string;
  /** A character the distributed filler may follow. */
  letter: boolean;
  space: boolean;
  /** Inside a protected element: not counted toward expansion. */
  guarded: boolean;
}

function accentPieces(
  text: string,
  table: Readonly<Record<string, string>>,
  protectedAt: boolean[] | null,
): Piece[] {
  const out: Piece[] = [];
  const literal = (t: string, guarded = false) =>
    out.push({ text: t, letter: false, space: false, guarded });
  for (let i = 0; i < text.length;) {
    const ch = String.fromCodePoint(text.codePointAt(i) ?? 0);
    if (protectedAt !== null && protectedAt[i]) {
      literal(ch, true);
      i += ch.length;
      continue;
    }
    if (ch === "{") {
      const end = closingBrace(text, i);
      if (end < 0) {
        literal(text.slice(i));
        break;
      }
      literal(accentArgument(text.slice(i, end + 1), table));
      i = end + 1;
      continue;
    }
    if (ch === "%" || ch === "<") {
      const m = (ch === "%" ? PRINTF : MARKUP).exec(text.slice(i));
      if (m) {
        literal(m[0]);
        i += m[0].length;
        continue;
      }
    }
    const whitespace = ch === " " || ch === "\t" || ch === "\n";
    out.push({ text: table[ch] ?? ch, letter: !whitespace, space: whitespace, guarded: false });
    i += ch.length;
  }
  return out;
}

function accentWith(text: string, table: Readonly<Record<string, string>>): string {
  return accentPieces(text, table, null)
    .map((p) => p.text)
    .join("");
}

/**
 * Accent the letters of `text` in a style, passing `{…}` arguments (except
 * the forms of an ICU plural or select), printf conversions and markup tags
 * through unchanged. The same as `pseudo.Accent` in Go.
 */
export function pseudoAccent(text: string, style: PseudoStyle = "qps"): string {
  return accentWith(text, PSEUDO_STYLES[style].table);
}

/** Characters a reader sees: code points, less combining marks. */
export function visibleLength(text: string): number {
  let n = 0;
  for (const ch of text) if (!NONSPACING_MARK.test(ch)) n++;
  return n;
}

/** The falling expansion rule of `qpa`, as a percentage of `n` characters. */
export function autoExpansionPercent(n: number): number {
  const { short, long, shortRunes, longRunes } = AUTO_EXPANSION;
  if (n <= shortRunes) return short;
  if (n >= longRunes) return long;
  return short - Math.trunc(((short - long) * (n - shortRunes)) / (longRunes - shortRunes));
}

/** Tail padding for `n` visible characters: a space and the pad run, or "". */
export function pseudoPadding(n: number, percent: number | "auto"): string {
  const pct = percent === "auto" ? autoExpansionPercent(n) : percent;
  if (pct <= 0 || n <= 0) return "";
  const k = Math.trunc((n * pct) / 100);
  return k > 0 ? " " + PAD_CHAR.repeat(k) : "";
}

/** The markers a pseudo-translated block of a style is wrapped in. */
export function pseudoWrap(text: string, style: PseudoStyle = "qps"): string {
  const { prefix, suffix } = PSEUDO_STYLES[style];
  return prefix + text + suffix;
}

/**
 * Transform a single string per the supplied config. Exported for
 * testing and for callers that want to apply the transform outside
 * the runtime hook.
 *
 * With the default config it produces what the catalog tool writes for the
 * same string (`pseudo.Text` in Go): `{…}` arguments, printf conversions and
 * markup tags pass through, the forms of an ICU plural or select are
 * accented, and the padding sits at the end inside the markers.
 *
 * The text between a pair of element markers is preserved too when
 * `context.markers` says that element answers `"no"`: a `<code>`, a
 * `<kbd>`, a `<samp>` or a `<var>` holds a command, a key the reader
 * presses, sample output or an identifier. Accenting `kapi check
 * --ship` leaves a reader with a command that does not run. Protected
 * characters are also left out of the expansion count and take no filler,
 * because they are not going to grow in a real translation.
 *
 * With `expansionChar` set, filler placement prioritises readability:
 *   - `expansion >= 100` → between every character (full interleave).
 *   - `expansion < 100` with spaces available → at word boundaries
 *     only, distributed evenly.
 *   - `expansion < 100` with no spaces → split between start and end.
 */
export function pseudoTransform(
  text: string,
  config: PseudoConfig = {},
  context?: StringTransformContext,
): string {
  const style = config.style ?? "qps";
  const defaults = PSEUDO_STYLES[style];
  const prefix = config.prefix ?? defaults.prefix;
  const suffix = config.suffix ?? defaults.suffix;
  const alphabet = resolveAlphabet(config.alphabet, style);
  const protectedAt = protectionMask(text, context?.markers);
  const pieces = accentPieces(text, alphabet, protectedAt);

  if (config.expansionChar === undefined || config.expansionChar === "") {
    const body = pieces.map((p) => p.text).join("");
    const counted = pieces.filter((p) => !p.guarded).reduce((n, p) => n + visibleLength(p.text), 0);
    const percent =
      config.expansion === undefined
        ? defaults.expansion
        : Math.max(0, Math.min(100, config.expansion));
    return prefix + body + pseudoPadding(counted, percent) + suffix;
  }
  return prefix + distributeFiller(pieces, config.expansion ?? 0, config.expansionChar) + suffix;
}

/** The distributed filler layout `expansionChar` asks for. */
function distributeFiller(pieces: Piece[], rawExpansion: number, fill: string): string {
  const expansion = Math.max(0, Math.min(100, rawExpansion));
  if (expansion === 0) return pieces.map((p) => p.text).join("");

  let body = "";
  if (expansion >= 100) {
    // Full interleave: between every letter, at the configured rate.
    const rate = expansion / 100;
    let accum = 0;
    for (const p of pieces) {
      body += p.text;
      if (!p.letter) continue;
      accum += rate;
      while (accum >= 1) {
        body += fill;
        accum -= 1;
      }
    }
    return body;
  }

  // Sub-100%: keep words intact. Place the target number of fillers at word
  // boundaries first; spill the remainder to start and end.
  const letterCount = pieces.reduce((n, p) => n + (p.letter ? 1 : 0), 0);
  const wanted = Math.round((letterCount * expansion) / 100);
  const spaceIndices: number[] = [];
  pieces.forEach((p, i) => {
    if (p.space) spaceIndices.push(i);
  });

  const insertAfter: number[] = Array.from({ length: pieces.length }, () => 0);
  let leading = 0;
  let trailing = 0;
  if (spaceIndices.length === 0) {
    leading = Math.ceil(wanted / 2);
    trailing = wanted - leading;
  } else if (wanted <= spaceIndices.length) {
    for (let k = 0; k < wanted; k++) {
      const idx = spaceIndices[Math.floor((k * spaceIndices.length) / wanted)];
      insertAfter[idx] += 1;
    }
  } else {
    for (const idx of spaceIndices) insertAfter[idx] += 1;
    const remaining = wanted - spaceIndices.length;
    leading = Math.ceil(remaining / 2);
    trailing = remaining - leading;
  }

  body += fill.repeat(leading);
  pieces.forEach((p, i) => {
    body += p.text;
    if (insertAfter[i] > 0) body += fill.repeat(insertAfter[i]);
  });
  body += fill.repeat(trailing);
  return body;
}

// ── Runtime hook wiring ──────────────────────────────────────────

let active: PseudoConfig | null = null;

/**
 * Install the pseudo transform into the runtime. Pass `null` to turn
 * it off. Pass `{}` to activate with default markers.
 *
 * Composes with real dicts: if a real translation is loaded, the
 * pseudo transform runs on THAT — handy for checking a specific locale
 * with accents + expansion without touching the catalog.
 */
export function setPseudoMode(config: PseudoConfig | null): void {
  active = config;
  if (config === null) {
    setStringTransform(null);
    return;
  }
  setStringTransform((text, context) => pseudoTransform(text, config, context));
}

/** Current config, or null when pseudo mode is off. */
export function getPseudoMode(): PseudoConfig | null {
  return active;
}
