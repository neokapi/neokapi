/**
 * Parity with the Go transform.
 *
 * core/pseudo/testdata/golden.json holds strings and what the Go package
 * `pseudo` makes of them in each pseudo locale. The runtime transform must
 * produce the same bytes, so a string drawn by the browser-console pseudo mode
 * matches the one the catalog build wrote. The editor preview runs the same
 * file (packages/editor/src/__tests__/pseudoTranslate.test.ts).
 */

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { describe, it, expect } from "vite-plus/test";

import { pseudoTransform, type PseudoStyle } from "../src/runtime/pseudo.ts";

interface GoldenCase {
  name: string;
  style: PseudoStyle;
  expansion?: number;
  input: string;
  want: string;
}

const golden = JSON.parse(
  readFileSync(
    fileURLToPath(new URL("../../../core/pseudo/testdata/golden.json", import.meta.url)),
    "utf8",
  ),
) as { cases: GoldenCase[] };

describe("pseudoTransform matches core/pseudo", () => {
  it("reads a non-empty golden file", () => {
    expect(golden.cases.length).toBeGreaterThan(20);
  });

  for (const c of golden.cases) {
    const label = `${c.style} ${c.name}${c.expansion === undefined ? "" : ` +${c.expansion}%`}: ${JSON.stringify(c.input)}`;
    it(label, () => {
      const config =
        c.expansion === undefined ? { style: c.style } : { style: c.style, expansion: c.expansion };
      expect(pseudoTransform(c.input, config)).toBe(c.want);
    });
  }

  it("draws qpa with marks below the letter only, at the length of the source", () => {
    const out = pseudoTransform("fix", { style: "qpa" });
    expect(out).toBe("f̣ịx̣");
  });
});
