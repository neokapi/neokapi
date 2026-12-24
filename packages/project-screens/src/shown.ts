// Text a person reads before they accept it has to look like what it says. A
// bidirectional override shows characters in another order, and some characters
// draw nothing. `termtext.Shown` does the same for a terminal, and both read
// their cases from core/termtext/testdata/shown.json.

/**
 * The characters a reader would not see: control, format, private and
 * unassigned characters, the two line separators, what Unicode calls ignorable,
 * and three that draw nothing though no property says so.
 */
const HIDDEN =
  /[\u{16fe4}\u{1d159}\u2800\p{Cc}\p{Cf}\p{Cn}\p{Co}\p{Cs}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}]/u;

/** A page lays a line break and a tab out. A line of a terminal cannot. */
const LAID_OUT = /[\n\r\t]/;

/** Letters a joiner shapes: scripts written joined up, and ones with conjuncts. */
const JOINED =
  /(?=\p{L})[\p{sc=Adlam}\p{sc=Arabic}\p{sc=Hanifi_Rohingya}\p{sc=Mandaic}\p{sc=Mongolian}\p{sc=Nko}\p{sc=Syriac}\p{sc=Balinese}\p{sc=Bengali}\p{sc=Devanagari}\p{sc=Gujarati}\p{sc=Gurmukhi}\p{sc=Javanese}\p{sc=Kannada}\p{sc=Khmer}\p{sc=Malayalam}\p{sc=Myanmar}\p{sc=Oriya}\p{sc=Sinhala}\p{sc=Tamil}\p{sc=Telugu}]/u;

const PICTURE = /[\p{Extended_Pictographic}\p{Emoji_Modifier}]/u;
const MARK = /\p{M}/u;

/**
 * The text with each character a reader would not see written as its code, such
 * as \u202e. A joiner or a variation selector stays where it acts on the
 * character before it, as in a Persian word or an emoji.
 */
export function shown(text: string): string {
  if (!HIDDEN.test(text)) return text;
  const chars = Array.from(text);
  let base = ""; // the last character that is no mark
  return chars
    .map((c, i) => {
      const seen =
        !HIDDEN.test(c) ||
        LAID_OUT.test(c) ||
        acts(c, chars[i - 1] ?? "", base, chars[i + 1] ?? "");
      if (!MARK.test(c)) base = c;
      return seen ? c : code(c);
    })
    .join("");
}

/** Whether c is a joiner or a variation selector with something to act on. */
function acts(c: string, before: string, base: string, after: string): boolean {
  if (c === "\u200c") return JOINED.test(base);
  if (c === "\u200d") return JOINED.test(base) || (PICTURE.test(base) && PICTURE.test(after));
  if (/[\ufe0e\ufe0f]/.test(c))
    return PICTURE.test(before) || (after === "\u20e3" && /[0-9#*]/.test(before));
  if (/[\u180b-\u180d\u180f]/.test(c)) return /(?=\p{L})\p{sc=Mongolian}/u.test(before);
  // Three selectors for the forms Unicode lists, and the ones a font registers.
  if (/[\ufe00-\ufe02\u{e0100}-\u{e01ef}]/u.test(c)) return /\p{Ideographic}/u.test(before);
  return false;
}

const NAMED: Record<string, string> = {
  "\u0007": "\\a",
  "\b": "\\b",
  "\f": "\\f",
  "\v": "\\v",
};

/** The code of a character, as Go writes it. */
function code(c: string): string {
  const n = c.codePointAt(0)!;
  const hex = (width: number) => n.toString(16).padStart(width, "0");
  if (n < 0x80) return NAMED[c] ?? `\\x${hex(2)}`;
  return n > 0xffff ? `\\U${hex(8)}` : `\\u${hex(4)}`;
}
