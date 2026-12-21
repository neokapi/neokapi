/**
 * The slot facts a React element states about its own text:
 * `data-i18n-kind` and `data-i18n-max-chars`. The extractor records them on
 * the element's block, where kapi reads them as the format's kind and hard
 * limit; the build removes them; and neither takes part in the hash.
 */

import { describe, expect, it } from "vite-plus/test";

import { extractDocument } from "../src/extract/index.ts";
import { createWarningCollector } from "../src/extract/warnings.ts";
import { transform } from "../src/plugin/transform.ts";

function block(code: string, warnings = createWarningCollector()) {
  const doc = extractDocument(code, { filename: "Test.tsx", warnings });
  expect(doc?.blocks).toHaveLength(1);
  return doc!.blocks[0];
}

describe("data-i18n-kind and data-i18n-max-chars", () => {
  it("records the kind and the limit on the element's block", () => {
    const b = block(`<span data-i18n-kind="label" data-i18n-max-chars="24">Usage</span>`);
    expect(b.properties.kind).toBe("label");
    expect(b.properties.maxChars).toBe(24);
  });

  it("reads a limit written as a number expression", () => {
    expect(block(`<h2 data-i18n-max-chars={40}>Billing</h2>`).properties.maxChars).toBe(40);
  });

  it("leaves the hash as it is without them", () => {
    const plain = block(`<span>Usage</span>`);
    const stated = block(`<span data-i18n-kind="label" data-i18n-max-chars="24">Usage</span>`);
    expect(stated.hash).toBe(plain.hash);
    expect(plain.properties.kind).toBeUndefined();
    expect(plain.properties.maxChars).toBeUndefined();
  });

  it("reports a value it cannot record, and records nothing for it", () => {
    const warnings = createWarningCollector();
    const b = block(
      `<span data-i18n-kind="Big Button" data-i18n-max-chars="-3">Usage</span>`,
      warnings,
    );
    expect(b.properties.kind).toBeUndefined();
    expect(b.properties.maxChars).toBeUndefined();
    expect(warnings.list().map((w) => [w.kind, w.tag])).toEqual([
      ["slot-fact-invalid", "data-i18n-kind"],
      ["slot-fact-invalid", "data-i18n-max-chars"],
    ]);
  });

  it("is removed from the built element", () => {
    const out = transform(
      `export const A = () => <span data-i18n-kind="label" data-i18n-max-chars="24">Usage</span>;`,
      "Test.tsx",
      { mode: "runtime", onWarning: () => {} },
    );
    expect(out?.code).toBeTruthy();
    expect(out!.code).not.toMatch(/data-i18n-/);
  });
});
