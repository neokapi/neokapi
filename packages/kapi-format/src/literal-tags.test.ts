import { describe, expect, it } from "vite-plus/test";

import { escapeLiteralTags, joinTagged, unescapeLiteralTags } from "./literal-tags.ts";

/** The tag a reader takes for a code, as core/model matches it. */
const TAG = /<x\s+id="([^"]+)"\s*\/>/g;

// The same cases as core/model's TestEscapeLiteralTags, so both sides write
// one escape.
const CASES: [string, string][] = [
  ["plain text", "plain text"],
  ["<xliff> and <x>", "<xliff> and <x>"],
  ['<x id="1"/>', '&lt;x id="1"/>'],
  ['<x\tid="b2" />', '&lt;x\tid="b2" />'],
  ['&lt;x id="1"/>', '&amp;lt;x id="1"/>'],
  ['&amp;lt;x id="1"/>', '&amp;amp;lt;x id="1"/>'],
  ["&lt;xliff> &amp; &lt;x", "&lt;xliff> &amp; &lt;x"],
  ['<x id="<x id="/> foo "/>', '&lt;x id="&lt;x id="/> foo "/>'],
];

describe("literal tags", () => {
  it.each(CASES)("escapes %s reversibly, leaving no tag", (text, escaped) => {
    expect(escapeLiteralTags(text)).toBe(escaped);
    expect(unescapeLiteralTags(escaped)).toBe(text);
    expect([...escaped.matchAll(TAG)]).toEqual([]);
  });

  it("escapes a literal split across text pieces, and leaves tokens alone", () => {
    expect(
      joinTagged([{ text: "Use <x " }, { text: 'id="1"/> or ' }, { tag: '<x id="1/"/>' }]),
    ).toBe('Use &lt;x id="1"/> or <x id="1/"/>');
  });

  it("round-trips arbitrary text", () => {
    const alphabet = ["<", "x", " ", "\t", "&", "amp;", "lt;", "id=", '"', "/>", "a"];
    let seed = 7;
    for (let n = 0; n < 2000; n++) {
      let s = "";
      for (let i = 0; i < 12; i++) {
        seed = (seed * 1103515245 + 12345) % 2147483648;
        s += alphabet[seed % alphabet.length];
      }
      const esc = escapeLiteralTags(s);
      expect(unescapeLiteralTags(esc)).toBe(s);
      expect([...esc.matchAll(TAG)]).toEqual([]);
    }
  });
});
