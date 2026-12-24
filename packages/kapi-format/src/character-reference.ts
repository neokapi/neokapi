import { decodeHTML } from "entities/decode";
import { shown } from "./shown.ts";

const REFERENCE = /^&(?:[A-Za-z][A-Za-z0-9]*|#[0-9]+|#[xX][0-9A-Fa-f]+);$/;

/**
 * What a reader sees for a code whose native data is one character reference:
 * the characters `&mdash;` stands for, as `shown` writes them, or the reference
 * as written when no table knows its name. Undefined for any other data.
 *
 * The HTML, Markdown and WebVTT readers keep a reference as a code, so that a
 * file nobody changed keeps its spelling. `PlaceholderWord` in
 * core/model/codedisplay.go does the same, and both read their cases from
 * core/model/testdata/character-references.json.
 */
export function referenceWord(data: string | undefined): string | undefined {
  return data && REFERENCE.test(data) ? shown(decodeHTML(data)) : undefined;
}
