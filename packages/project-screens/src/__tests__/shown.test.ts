import { describe, expect, it } from "vite-plus/test";
import cases from "../../../../core/termtext/testdata/shown.json";
import { shown } from "../shown";

describe("shown", () => {
  // The same cases as termtext.Shown, so that a page and a terminal agree.
  it.each(cases)("$name", ({ in: text, want }) => {
    expect(shown(text)).toBe(want);
  });

  it("lays a line break and a tab out", () => {
    expect(shown("one\r\n\ttwo\u200b")).toBe("one\r\n\ttwo\\u200b");
  });

  it("writes half of a surrogate pair as its code", () => {
    expect(shown("a\ud800b")).toBe("a\\ud800b");
  });
});
