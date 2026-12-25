/**
 * What to draw for the look of a text in its document.
 *
 * A document says how its text looks: colours, a size against the body text,
 * and which edge it stands at. It was made for one page, and it is read here on
 * a light or a dark one, at any width. So a colour of the document is a request:
 * what is drawn keeps its hue and can always be read on what is really behind
 * it, in both themes.
 *
 * Nothing here comes out as it went in. A colour is a number from `#rrggbb`, and
 * what it gives is written from that number, so no text of a document reaches a
 * style.
 */

import { charSpansForRanges, type AnchorLike } from "./anchor.ts";
import type { RunLike as Run } from "./run-projection.ts";

/** A colour to draw with, in a light theme and in a dark one. */
export interface ThemedColor {
  light: string;
  dark: string;
}

/** The edge a text stands at. The names follow the direction of the text. */
export type LookAlign = "start" | "center" | "end" | "justify";

/** The size of a text against the body text of its document. */
export type LookSize = "x-small" | "small" | "large" | "x-large" | "xx-large";

/** The look of a text or a part of it, as a document records it. */
export interface DocumentLook {
  align?: string;
  color?: { value: string };
  background?: { value: string };
  size?: string;
}

/** What to draw. Whatever is left out is drawn as everything else is. */
export interface DrawnLook {
  align?: LookAlign;
  color?: ThemedColor;
  background?: ThemedColor;
  size?: LookSize;
}

const ALIGNS: readonly string[] = ["start", "center", "end", "justify"] satisfies LookAlign[];
const SIZES: readonly string[] = [
  "x-small",
  "small",
  "large",
  "x-large",
  "xx-large",
] satisfies LookSize[];

/** How much bigger than the text around it each size is drawn. */
export const LOOK_SCALE: Record<LookSize, number> = {
  "x-small": 0.8,
  small: 0.9,
  large: 1.2,
  "x-large": 1.5,
  "xx-large": 1.9,
};

/**
 * What stands behind a text with no background of its own: the darkest thing a
 * text is drawn on in a light theme, and the lightest in a dark one. A colour
 * that can be read here can be read on the page, on a card, in the heading row
 * of a table and on the tint of the place somebody opened.
 */
const PAGE: ThemedColor = { light: "#e4e9ed", dark: "#33373d" };

/** The least contrast between a text and what is behind it (WCAG 2, level AA). */
const LEAST_CONTRAST = 4.5;

/** The ink for a background, where the document names none. */
const INKS = ["#1b1f24", "#f1f3f5", "#000000", "#ffffff"];

/**
 * What to draw for a look. `behind` is the background drawn behind the text
 * already, such as the colour of its cell; without one it is the page.
 */
export function drawLook(look: DocumentLook | undefined, behind?: ThemedColor): DrawnLook {
  const out: DrawnLook = {};
  if (!look) return out;
  if (look.align !== undefined && ALIGNS.includes(look.align)) out.align = look.align as LookAlign;
  if (look.size !== undefined && SIZES.includes(look.size)) out.size = look.size as LookSize;

  const background = parse(look.background?.value);
  // White is what a page is, and a text pasted from elsewhere often says so.
  if (background && (behind || hex(background) !== "#ffffff")) {
    out.background = { light: hex(background), dark: hex(inDark(background)) };
  }

  const ground = out.background ?? behind;
  const color = parse(look.color?.value);
  if (ground) {
    // The ink around it was chosen for another background.
    if (out.background || color) out.color = themed((theme) => inkOn(color, ground[theme]));
  } else if (color && !isPlainInk(color)) {
    out.color = themed((theme) => inkOn(color, PAGE[theme]));
  }
  return out;
}

/** The background a colour of a document gives, or nothing. */
export function groundOf(color: { value: string } | undefined): ThemedColor | undefined {
  return color && drawLook({ background: color }).background;
}

/**
 * What to draw for a text. A heading is as large as its level says, so it takes
 * no size from the document.
 */
export function textLook(
  look: DocumentLook | undefined,
  heading: boolean,
  behind?: ThemedColor,
): DrawnLook {
  const { size, ...drawn } = drawLook(look, behind);
  return size && !heading ? { ...drawn, size } : drawn;
}

/** The look of a part of a text, as a document records it. */
export interface LookOfPart extends DocumentLook {
  /** Where the part is in the runs. */
  span: AnchorLike;
}

/** A part of a text that looks different, as a half-open span of the text. */
export interface PlacedLook {
  start: number;
  end: number;
  look: DrawnLook;
}

/** The parts of a text that look different, in order, none over another. */
export function placeLooks(
  runs: Run[] | undefined,
  looks: readonly LookOfPart[] | undefined,
  heading: boolean,
  behind?: ThemedColor,
): PlacedLook[] {
  if (!looks?.length) return [];
  const spans = charSpansForRanges(
    runs,
    looks.map((l) => l.span),
  );
  const out: PlacedLook[] = [];
  let from = 0;
  const placed = looks.flatMap((look, i) => (spans[i] ? [{ ...spans[i], look }] : []));
  for (const { start, end, look } of placed.sort((a, b) => a.start - b.start)) {
    const drawn = textLook(look, heading, behind);
    if (end <= Math.max(start, from) || Object.keys(drawn).length === 0) continue;
    out.push({ start: Math.max(start, from), end, look: drawn });
    from = end;
  }
  return out;
}

/**
 * Cuts a stretch of text that starts at `at` where its look changes. The looks
 * are in order, and `next` is the first that ends after `at`: a caller that goes
 * through a text from start to end keeps it.
 */
export function cutByLook(
  text: string,
  at: number,
  looks: readonly PlacedLook[],
  next = { index: 0 },
): { text: string; look?: DrawnLook }[] {
  const out: { text: string; look?: DrawnLook }[] = [];
  const end = at + text.length;
  let from = at;
  while (from < end) {
    while (next.index < looks.length && looks[next.index].end <= from) next.index++;
    const look = looks[next.index];
    const inside = look !== undefined && look.start <= from;
    const to = Math.min(end, look === undefined ? end : inside ? look.end : look.start);
    out.push({ text: text.slice(from - at, to - at), ...(inside ? { look: look.look } : {}) });
    from = to;
  }
  return out;
}

const themed = (of: (theme: keyof ThemedColor) => string): ThemedColor => ({
  light: of("light"),
  dark: of("dark"),
});

/** The ink for a text on a background: the document's own, as far as it can be read. */
function inkOn(color: RGB | undefined, ground: string): string {
  const under = parse(ground)!;
  if (!color || isPlainInk(color)) {
    const own = color ? [hex(color), ...INKS] : INKS;
    return (
      own.find((ink) => contrast(parse(ink)!, under) >= LEAST_CONTRAST) ?? readable(BLACK, under)
    );
  }
  return readable(color, under);
}

/** The colour, made lighter or darker until it can be read on `under`. */
function readable(color: RGB, under: RGB): string {
  if (contrast(color, under) >= LEAST_CONTRAST) return hex(color);
  const lch = toLCH(color);
  const end = contrast(WHITE, under) >= contrast(BLACK, under) ? 1 : 0;
  // One of the two ends is always far enough from any background.
  let near = lch.l;
  let far = end;
  let found = end === 1 ? WHITE : BLACK;
  for (let i = 0; i < 12; i++) {
    const l = (near + far) / 2;
    const tried = fromLCH({ ...lch, l });
    if (contrast(tried, under) >= LEAST_CONTRAST) {
      far = l;
      found = tried;
    } else {
      near = l;
    }
  }
  return hex(found);
}

/**
 * A background on a dark page. A pale one becomes the same colour in the dark,
 * so that a table shaded in light grey is not the brightest thing on the
 * screen. A strong one, such as a highlighter's yellow, stays what it is.
 */
function inDark(color: RGB): RGB {
  const { l, c, h } = toLCH(color);
  if (l <= 0.6) return color;
  const pale = 1 - Math.min(Math.max((c - 0.09) / 0.07, 0), 1);
  return fromLCH({ l: l + (0.28 + (1 - l) * 0.8 - l) * pale, c, h });
}

/** Black, or so close to it that the document means its ordinary ink. */
function isPlainInk(color: RGB): boolean {
  const { l, c } = toLCH(color);
  return l < 0.35 && c < 0.03;
}

// ── Colours as numbers ───────────────────────────────────────────────────────

/** Red, green and blue, from 0 to 255. */
type RGB = readonly [number, number, number];

const WHITE: RGB = [255, 255, 255];
const BLACK: RGB = [0, 0, 0];

const HEX = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i;

/** The colour `#rrggbb` names. Nothing else is a colour. */
function parse(value: unknown): RGB | undefined {
  const m = typeof value === "string" && value.length === 7 ? HEX.exec(value) : null;
  return m ? [parseInt(m[1], 16), parseInt(m[2], 16), parseInt(m[3], 16)] : undefined;
}

const hex = (rgb: RGB): string => `#${rgb.map((n) => n.toString(16).padStart(2, "0")).join("")}`;

const toLinear = (n: number) => {
  const v = n / 255;
  return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
};
const fromLinear = (v: number) =>
  255 * (v <= 0.0031308 ? v * 12.92 : 1.055 * v ** (1 / 2.4) - 0.055);

/** The contrast between two colours, from 1 to 21 (WCAG 2). */
function contrast(a: RGB, b: RGB): number {
  const [x, y] = [luminance(a), luminance(b)];
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
}

const luminance = (rgb: RGB) => {
  const [r, g, b] = rgb.map(toLinear);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};

/** Lightness from 0 to 1, chroma and hue in OKLCH, where equal steps look equal. */
interface LCH {
  l: number;
  c: number;
  h: number;
}

function toLCH(rgb: RGB): LCH {
  const [r, g, b] = rgb.map(toLinear);
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
  const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
  const A = 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s;
  const B = 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s;
  return {
    l: 0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s,
    c: Math.hypot(A, B),
    h: Math.atan2(B, A),
  };
}

/** The colour a screen can show, with less chroma where it cannot show as much. */
function fromLCH({ l, c, h }: LCH): RGB {
  let shown = linearOf(l, 0, h);
  let [low, high] = [0, 1];
  for (let i = 0; i < 12; i++) {
    const part = i === 0 ? 1 : (low + high) / 2;
    const tried = linearOf(l, c * part, h);
    if (tried.every((v) => v > -1e-4 && v < 1.0001)) {
      shown = tried;
      if (part === 1) break;
      low = part;
    } else {
      high = part;
    }
  }
  const [r, g, b] = shown.map((v) => Math.round(fromLinear(Math.min(Math.max(v, 0), 1))));
  return [r, g, b];
}

function linearOf(L: number, c: number, h: number): RGB {
  const [A, B] = [c * Math.cos(h), c * Math.sin(h)];
  const l = (L + 0.3963377774 * A + 0.2158037573 * B) ** 3;
  const m = (L - 0.1055613458 * A - 0.0638541728 * B) ** 3;
  const s = (L - 0.0894841775 * A - 1.291485548 * B) ** 3;
  return [
    4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ];
}
