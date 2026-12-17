import { describe, it, expect } from "vite-plus/test";
import { formatList } from "../lib/list";

// The expectations are ICU's own output rather than a table this repo keeps.
describe("formatList", () => {
  it("joins a list with the reader's own conjunction", () => {
    expect(formatList(["A", "B", "C"], { uiLocale: "en" })).toBe("A, B, and C");
    expect(formatList(["A", "B", "C"], { uiLocale: "nb" })).toBe("A, B og C");
  });

  it("joins measures and identifiers without a conjunction", () => {
    expect(formatList(["3 suggestions", "2 corrections"], { uiLocale: "en", type: "unit" })).toBe(
      "3 suggestions, 2 corrections",
    );
  });

  it("returns a single item, or nothing, as it is", () => {
    expect(formatList(["only"], { uiLocale: "en" })).toBe("only");
    expect(formatList([], { uiLocale: "en" })).toBe("");
    expect(formatList(["", "kept"], { uiLocale: "en" })).toBe("kept");
  });

  it("falls back to a language it can render for the pseudo locale", () => {
    expect(formatList(["A", "B"], { uiLocale: "qps" })).toMatch(/^A.+B$/);
  });
});
