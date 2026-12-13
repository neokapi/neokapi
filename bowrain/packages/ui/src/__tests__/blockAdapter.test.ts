import { describe, it, expect } from "vite-plus/test";
import type { Run } from "@neokapi/kapi-format";

import { toKapiBlock } from "../components/blockAdapter";
import type { BlockInfo } from "../types/api";

const count: Run = { ph: { id: "0", type: "jsx:var", data: "{count}", equiv: "count" } };
const open: Run = { pcOpen: { id: "1", type: "fmt:bold", data: "<b>", equiv: "b" } };
const close: Run = { pcClose: { id: "1", type: "fmt:bold", data: "</b>", equiv: "b" } };
const plural: Run = {
  plural: {
    pivot: "count",
    forms: { one: [count, { text: " message" }], other: [count, { text: " messages" }] },
  },
};

function block(overrides: Partial<BlockInfo> = {}): BlockInfo {
  return {
    id: "b1",
    source: "You have {count} messages",
    targets: {},
    translatable: true,
    properties: {},
    ...overrides,
  };
}

describe("toKapiBlock — the placeholder table the plural editor reads", () => {
  it("names a variable once, an element by its opening half, and a plural's pivot", () => {
    const b = block({
      source_runs: [{ text: "a" }, open, count, close, count] as BlockInfo["source_runs"],
    });
    expect(toKapiBlock(b).placeholders).toEqual([
      { name: "b", kind: "element", sourceExpr: "<b>" },
      { name: "count", kind: "variable", sourceExpr: "{count}" },
    ]);
    const p = toKapiBlock(block({ source_runs: [plural] as BlockInfo["source_runs"] }));
    expect(p.placeholders[0]).toMatchObject({ name: "count", kind: "icu-pivot" });
    expect(p.placeholders).toHaveLength(1);
  });

  it("carries the source runs as the source edition", () => {
    expect(toKapiBlock(block()).editions[""].runs).toEqual([{ text: "You have {count} messages" }]);
  });
});
