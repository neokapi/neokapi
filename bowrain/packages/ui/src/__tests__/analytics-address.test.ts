import { describe, expect, it } from "vite-plus/test";
import { changeTexts, pagePatterns, pagesOnly, pathsOnly } from "../analytics/address";

describe("pathsOnly", () => {
  it.each([
    ["https://app.test/acme/find?q=the merger closes", "https://app.test/acme/find"],
    ["/acme/find?q=merger#words=merger", "/acme/find"],
    ["GET /api/v1/acme/find?q=merger failed", "GET /api/v1/acme/find failed"],
    ["https://app.test/claim/4f1c?from=mail", "https://app.test/claim/*"],
    ["/api/v1/join/4f1c", "/api/v1/join/*"],
    ["/join/4f1c/done", "/join/*/done"],
    ["/claim/$token", "/claim/$token"],
    ["/$workspace/p/$projectId/s/$stream", "/$workspace/p/$projectId/s/$stream"],
    ["Which file? None.", "Which file? None."],
  ])("cuts %s to %s", (text, path) => {
    expect(pathsOnly(text)).toBe(path);
  });
});

describe("pagesOnly", () => {
  it.each([
    [
      "https://app.test/acme/p/p1/s/main/at/docs/merger%20plan.md?block=b1",
      "https://app.test/acme/p/p1/s/main/at/*",
    ],
    ["/acme/p/p1/s/main/pre-process/a.md", "/acme/p/p1/s/main/pre-process/*"],
    ["/acme/p/p1/s/main/languages", "/acme/p/p1/s/main/languages"],
    ["/$workspace/p/$projectId/s/$stream/at/$", "/$workspace/p/$projectId/s/$stream/at/$"],
    ["/join/4f1c", "/join/*"],
  ])("cuts %s to %s", (text, page) => {
    expect(pagesOnly(text)).toBe(page);
  });
});

describe("pagePatterns", () => {
  it.each([
    ["/ada/content", "<page>"],
    ["https://app.test/ada/content", "https://app.test<page>"],
    ["https://app.test", "https://app.test"],
    ["https://github.com/lovelace/merger/pull/5", "https://github.com"],
    [
      "at https://app.test/ada, from https://mail.test/ada",
      "at https://app.test<page> from https://mail.test",
    ],
    ["$direct", "$direct"],
    ["Europe/Paris", "Europe/Paris"],
  ])("tells %s as %s", (text, page) => {
    expect(pagePatterns(text, "https://app.test", () => "<page>")).toBe(page);
  });
});

describe("changeTexts", () => {
  it("changes a text wherever it sits, and leaves the rest alone", () => {
    const at = new Date(0);
    const report = { a: "x", list: ["x", { b: "x" }], own: { c: "x" }, n: 1, none: null, at };
    expect(changeTexts(report, (text) => text.toUpperCase(), ["own"])).toEqual({
      a: "X",
      list: ["X", { b: "X" }],
      own: { c: "x" },
      n: 1,
      none: null,
      at,
    });
  });

  it("leaves a text out by the name of its property", () => {
    const change = (text: string, name: string) => (name === "query" ? undefined : text);
    expect(JSON.stringify(changeTexts({ query: "q=merger", path: "/find" }, change))).toBe(
      '{"path":"/find"}',
    );
  });
});
