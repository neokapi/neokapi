import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { describe, it, expect } from "vite-plus/test";
import { pseudoAccent, pseudoTranslate, pseudoWrap, type PseudoStyle } from "../pseudoTranslate";

const OPEN = "▒ ";
const CLOSE = " ▒";

describe("pseudoTranslate", () => {
  it("wraps text in shade markers (with inner spaces) and accents ASCII letters", () => {
    expect(pseudoTranslate("Hello")).toBe(`${OPEN}Ĥéĺĺö${CLOSE}`);
  });

  it("wraps with shade markers for empty string", () => {
    expect(pseudoTranslate("")).toBe(`${OPEN}${CLOSE}`);
  });

  it("preserves non-ASCII characters", () => {
    expect(pseudoTranslate("café")).toBe(`${OPEN}ćàḟé${CLOSE}`);
  });

  it("accents both upper and lower case", () => {
    expect(pseudoTranslate("Az")).toBe(`${OPEN}Àž${CLOSE}`);
  });

  it("preserves digits, punctuation, and whitespace", () => {
    expect(pseudoTranslate("Hi 123!")).toBe(`${OPEN}Ĥî 123!${CLOSE}`);
  });

  it("draws qpa below the letter, wrapped in its own markers", () => {
    expect(pseudoTranslate("Hello", "qpa")).toBe("⟦ Ḥẹḷḷọ ~ ⟧");
  });
});

// The preview accents each text run on its own and wraps the block once, so
// the inline codes between the runs stay as they are.
describe("pseudoAccent / pseudoWrap", () => {
  it("accents letters without the shade markers", () => {
    expect(pseudoAccent("Hello")).toBe("Ĥéĺĺö");
    expect(pseudoAccent("")).toBe("");
  });

  it("wraps a block once, so pseudoTranslate is the two together", () => {
    expect(pseudoWrap("x")).toBe(`${OPEN}x${CLOSE}`);
    expect(pseudoWrap(pseudoAccent("Hello"))).toBe(pseudoTranslate("Hello"));
  });

  it("leaves the markup of a code untouched when the runs are joined", () => {
    const html = pseudoWrap(`${pseudoAccent("Click ")}<b>${pseudoAccent("here")}</b>`);
    expect(html).toBe(`${OPEN}Ćĺîćḱ <b>ĥéŕé</b>${CLOSE}`);
  });
});

// core/pseudo/testdata/golden.json holds what the Go transform makes of each
// string. The preview draws the same bytes for every case it can express: the
// default expansion of each style.
interface GoldenCase {
  name: string;
  style: PseudoStyle;
  expansion?: number;
  input: string;
  want: string;
}

const golden = JSON.parse(
  readFileSync(
    fileURLToPath(new URL("../../../../core/pseudo/testdata/golden.json", import.meta.url)),
    "utf8",
  ),
) as { cases: GoldenCase[] };

describe("pseudoTranslate matches core/pseudo", () => {
  const cases = golden.cases.filter((c) => c.expansion === undefined);
  it("reads a non-empty golden file", () => {
    expect(cases.length).toBeGreaterThan(20);
  });
  for (const c of cases) {
    it(`${c.style} ${c.name}: ${JSON.stringify(c.input)}`, () => {
      expect(pseudoTranslate(c.input, c.style)).toBe(c.want);
    });
  }
});
