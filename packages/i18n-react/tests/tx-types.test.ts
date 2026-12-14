/**
 * The types of `tx()`: a call whose parameters are all text is a `string`,
 * so it can label a control for a screen reader, and a call with a node
 * parameter is a `ReactNode`, which no string-typed label accepts. This file
 * is a `.ts` test, so `tsc -p packages/i18n-react` reads it.
 */
import { createElement, type ReactNode } from "react";
import { describe, expect, it } from "vite-plus/test";

import { tx } from "../src/runtime/index.ts";

const MSG = "{actor} kept {count, plural, one {# rule} other {# rules}}";

describe("the type of a tx() call", () => {
  it("is a string when every parameter is text", () => {
    const label: string = tx(MSG, { actor: "Ana", count: 2 });
    const withContext: string = tx(MSG, "feed", { actor: "Ana", count: 1 });
    expect([label, withContext]).toEqual(["Ana kept 2 rules", "Ana kept 1 rule"]);
  });

  it("is a node when a parameter is a node", () => {
    const actor = createElement("b", null, "Ana");
    const node: ReactNode = tx(MSG, { actor, count: 2 });
    // @ts-expect-error: a node parameter makes the result a ReactNode
    const label: string = tx(MSG, { actor, count: 2 });
    expect(typeof node).toBe("object");
    expect(typeof label).toBe("object");
  });
});
