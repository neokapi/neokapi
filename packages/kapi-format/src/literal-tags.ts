/**
 * Literal tag syntax in edit text.
 *
 * Edit text writes each inline code as an `<x id="…"/>` token. Text can hold
 * that syntax as prose: documentation of the edit text writes `<x id="1"/>` in
 * a code span. Read back unchanged, such a literal would be taken for a code.
 * So the text between two tokens is escaped: each `<x` before white space is
 * written `&lt;x`, and each escape of one gains one `amp;`, which makes every
 * escaped form read back as exactly the text it came from. Text with neither
 * is left as it is.
 *
 * This is the same escape core/model writes (EscapeLiteralTags), so edit text
 * a client writes reads as the service reads it, and the reverse.
 */

const LITERAL = /(?:<|&(?:amp;)*lt;)x[\t\n\f\r ]/g;
const ESCAPED = /&(?:amp;)*lt;x[\t\n\f\r ]/g;

/** Text with each literal tag opening escaped. */
export function escapeLiteralTags(text: string): string {
  if (!text.includes("x") || !/[<&]/.test(text)) return text;
  return text.replace(LITERAL, (m) => (m[0] === "<" ? `&lt;${m.slice(1)}` : `&amp;${m.slice(1)}`));
}

/** The inverse of escapeLiteralTags. */
export function unescapeLiteralTags(text: string): string {
  if (!text.includes("&")) return text;
  return text.replace(ESCAPED, (m) =>
    m.startsWith("&lt;") ? `<${m.slice("&lt;".length)}` : `&${m.slice("&amp;".length)}`,
  );
}

/** One piece of edit text: characters, or an inline code's token. */
export type TaggedPiece = { text: string } | { tag: string };

/**
 * Pieces joined as edit text: the characters between two tokens escaped as a
 * whole, so a literal split across pieces is escaped too, and each token as
 * it is.
 */
export function joinTagged(pieces: Iterable<TaggedPiece>): string {
  let out = "";
  let text = "";
  for (const p of pieces) {
    if ("text" in p) {
      text += p.text;
      continue;
    }
    out += escapeLiteralTags(text) + p.tag;
    text = "";
  }
  return out + escapeLiteralTags(text);
}
