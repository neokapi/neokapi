import { describe, expect, it } from "vite-plus/test";

import type { Run } from "./block.ts";
import { codeKey } from "./code-key.ts";

const variable = (id: string, data: string): Run => ({
  ph: { id, type: "code:variable", data, equiv: data },
});
const open = (id: string, data: string): Run => ({
  pcOpen: { id, type: "link:hyperlink", data, equiv: "" },
});
const close = (id: string, data: string): Run => ({
  pcClose: { id, type: "link:hyperlink", data, equiv: "" },
});
const sub = (id: string, ref: string): Run => ({ sub: { id, ref, equiv: "note" } });

describe("codeKey", () => {
  it.each<[string, Run, Run]>([
    ["a variable", variable("1", "{name}"), variable("7", "{name}")],
    ["an opening", open("1", "<b>"), open("2", "<b>")],
    ["a reference", sub("1", "s-1"), sub("2", "s-1")],
  ])("is equal for %s under another id", (_, a, b) => {
    expect(codeKey(a)).toBe(codeKey(b));
  });

  it.each<[string, Run, Run]>([
    ["another variable", variable("1", "{name}"), variable("1", "{city}")],
    ["the two halves of a pair", open("1", ""), close("1", "")],
    ["codes without a native form", variable("1", ""), variable("2", "")],
    ["references to two blocks", sub("1", "s-1"), sub("1", "s-2")],
  ])("differs for %s", (_, a, b) => {
    expect(codeKey(a)).not.toBe(codeKey(b));
  });

  it("is nothing for text and for a structure", () => {
    expect(codeKey({ text: "Hi" })).toBeUndefined();
    expect(
      codeKey({ plural: { pivot: "n", forms: { other: [{ text: "files" }] } } }),
    ).toBeUndefined();
  });
});
