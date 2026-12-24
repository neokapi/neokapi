import { describe, expect, it } from "vite-plus/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import type { ContentTree } from "@neokapi/ui-primitives/preview";
import { collectMarks } from "./marks";
import { SAMPLE_EXCERPT } from "./sample";
import { addWord, parseWord } from "./words";

describe("the sample's excerpt", () => {
  // The script that writes the sample document holds its text.
  const script = readFileSync(
    join(import.meta.dirname, "../../../../scripts/learn-gen/office.py"),
    "utf8",
  ).replace(/"\s*\n\s*"/g, "");

  it("quotes the document it opens", () => {
    expect(script).toContain(SAMPLE_EXCERPT.title);
    for (const line of SAMPLE_EXCERPT.lines) expect(script).toContain(line.text);
  });

  it("marks words of its own lines, in order", () => {
    for (const line of SAMPLE_EXCERPT.lines) {
      let at = 0;
      for (const mark of line.marks) {
        const from = line.text.indexOf(mark.text, at);
        expect(from, mark.text).toBeGreaterThanOrEqual(at);
        at = from + mark.text.length;
      }
    }
  });
});

describe("a word", () => {
  it("takes several forms on each side", () => {
    expect(parseWord("customer, customers", " client ,clients, ")).toEqual({
      use: ["customer", "customers"],
      avoid: ["client", "clients"],
    });
  });

  it("needs a form to use", () => {
    expect(parseWord(" , ", "client")).toBeNull();
  });

  it("replaces the earlier word for the same term", () => {
    const first = { use: ["Partner"], avoid: [] };
    const second = { use: ["partner"], avoid: ["seller"] };
    expect(addWord([first], second)).toEqual([second]);
  });
});

describe("the marks beside a document", () => {
  const range = {
    kind: "range" as const,
    start: { run: 0, offset: 0 },
    end: { run: 0, offset: 6 },
  };
  const block = (id: string, type: "term" | "qa", props: Record<string, string>) => ({
    kind: "block" as const,
    id,
    source: [{ text: "seller" }],
    overlays: [{ type, side: "source", spans: [{ range, text: "seller", props }] }],
  });
  const tree = (format: string) =>
    ({
      format,
      stats: { layers: 0, groups: 0, blocks: 3, data: 0, media: 0, runs: 3 },
      root: [
        block("body", "qa", { message: "Forbidden term" }),
        block("name", "term", { term: "partner" }),
        block("property", "term", { term: "partner" }),
      ],
      render: { role: "document", children: [{ blockId: "body" }, { blockId: "name" }] },
    }) as unknown as ContentTree;

  it("lists what the page draws and leaves out the file's properties", () => {
    const marks = collectMarks(tree("openxml"));
    expect(marks.findings.map((m) => m.block)).toEqual(["body"]);
    expect(marks.terms.get("partner")?.map((m) => m.block)).toEqual(["name"]);
  });

  it("lists every block of a keyed file, which is drawn whole", () => {
    expect(collectMarks(tree("json")).terms.get("partner")).toHaveLength(2);
  });
});
