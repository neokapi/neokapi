/**
 * A space at the edge of an element is part of what the reader sees and no
 * part of the text to translate: `<b>{name}: </b>` keeps the space after its
 * colon, and the catalog holds `{name}:`. So each sample here is rendered as
 * React renders it by itself and as it renders it compiled, and both read the
 * same.
 */
import { sourceRuns } from "@neokapi/kapi-format";
import { transformSync } from "@swc/core";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it } from "vite-plus/test";

import { extractDocument } from "../src/extract/index.ts";
import { transform } from "../src/plugin/transform.ts";
import { __t, __tx, setTranslations } from "../src/runtime/index.ts";

/** What React renders for `const shown = <jsx>` in tsx. */
function render(tsx: string): string {
  const js = transformSync(tsx.replace(/^import .*$/gm, ""), {
    jsc: {
      parser: { syntax: "typescript", tsx: true },
      transform: { react: { runtime: "classic" } },
      target: "es2022",
    },
  }).code;
  const values = { name: "Ada", detail: "Definition", count: 2 };
  const run = new Function("React", "__t", "__tx", ...Object.keys(values), `${js}; return shown;`);
  return renderToStaticMarkup(run(React, __t, __tx, ...Object.values(values)));
}

function compiled(source: string, mode: "runtime" | "inline", locale = "en"): string {
  return transform(source, "Test.tsx", { mode, locale, strict: false })?.code ?? source;
}

const SAMPLES = {
  "a space after the text": "<b>{name}: </b>",
  "a space before the text": "<b> · {detail}</b>",
  "a space on both sides of a text without values": "<b> and </b>",
  "more than one space": "<b>and  </b>",
  "a space in a fragment": "<> and {name} </>",
  "a space written as an expression": '<b>{" "}and{" "}</b>',
  "a space beside a comment": "<b> {/* why */}and</b>",
  "a space beside an element": "<p>Dear <i>{name}</i> </p>",
  "a no-break space": "<b>and&nbsp;</b>",
  "a no-break space on a line of its own": "<b>\n  &nbsp;and\n</b>",
  "line breaks around the text": "<p>\n  Dear {name}\n</p>",
  "a line break and an explicit space": '<p>\n  {" "}\n  Dear {name}{" "}\n</p>',
  "no space": "<b>and</b>",
};

describe("the spaces at the edge of an element", () => {
  beforeEach(() => setTranslations("", {}));

  for (const [name, jsx] of Object.entries(SAMPLES)) {
    const source = `const shown = ${jsx};`;
    it(`are shown: ${name}`, () => {
      const expected = render(source);
      expect(render(compiled(source, "runtime"))).toBe(expected);
      expect(render(compiled(source, "inline"))).toBe(expected);
    });
  }

  it("stay beside a translation and out of the catalog", () => {
    const source = "const shown = <b> and </b>;";
    const [block] = extractDocument(source, { filename: "Test.tsx" })?.blocks ?? [];
    expect(sourceRuns(block)).toEqual([{ text: "and" }]);
    setTranslations("nb", { [block.hash]: "og" });
    expect(render(compiled(source, "runtime"))).toBe("<b> og </b>");
  });

  it("leave a text without values one string child", () => {
    const source = "const shown = <b> and </b>;";
    expect(compiled(source, "runtime")).toMatch(/<b>\{" " \+ __t\("\w+", "and"\) \+ " "\}<\/b>/);
  });
});
