import { describe, it, expect } from "vite-plus/test";
import type { Run } from "@neokapi/kapi-format";
import { placeholderText } from "../changes/content";
import { placeholderTextRuns } from "../changes/structure";
import { setTranslation, toChangeRuns } from "../changes/translation";
import type { EditorBlock } from "../model";

const block: EditorBlock = {
  id: "b1",
  source: "Read the guide",
  source_runs: [
    { text: "Read the " },
    { pcOpen: { id: "1", type: "link:hyperlink", data: '<a href="/g">', equiv: "a" } },
    { text: "guide" },
    { pcClose: { id: "1", type: "link:hyperlink", data: "</a>", equiv: "a" } },
  ],
  targets: { fr: { text: "Lire le guide", status: "translated" } },
  translatable: true,
  properties: {},
  target_revisions: { fr: "r:00000000000000aa", de: "absent" },
};

describe("a translation saved as whole runs", () => {
  it("send runs without native code data", () => {
    const runs = block.source_runs as Run[];
    expect(toChangeRuns(runs)).toEqual([
      { text: "Read the " },
      { pcOpen: { id: "1", type: "link:hyperlink", equiv: "a" } },
      { text: "guide" },
      { pcClose: { id: "1", type: "link:hyperlink", equiv: "a" } },
    ]);
    const op = setTranslation("guide.md", block, "fr", { runs });
    expect(op).toMatchObject({
      op: "set_content",
      at: { doc: "guide.md", block: "b1", edition: "fr" },
      if_match: "r:00000000000000aa",
    });
    expect(JSON.stringify(op)).not.toContain('"data"');
    expect(placeholderText(runs)).toBe('Read the <x id="1"/>guide<x id="/1"/>');
  });

  it("write tag syntax held as text escaped, and read it back as text", () => {
    const runs: Run[] = [
      { text: "Write " },
      { pcOpen: { id: "1", type: "fmt:code", data: "`" } },
      { text: "<x " },
      { text: 'id="1"/>' },
      { pcClose: { id: "1", type: "fmt:code", data: "`" } },
      { text: "." },
    ];
    const text = placeholderText(runs);
    expect(text).toBe('Write <x id="1"/>&lt;x id="1"/><x id="/1"/>.');
    expect(placeholderTextRuns(text)).toEqual([
      { text: "Write " },
      { pcOpen: { id: "1" } },
      { text: '<x id="1"/>' },
      { pcClose: { id: "1" } },
      { text: "." },
    ]);
  });

  it("send plain text on the revision the surface rendered", () => {
    const op = setTranslation("guide.md", block, "de", { text: "Lies die Anleitung" });
    expect(op).toEqual({
      op: "set_content",
      at: { doc: "guide.md", block: "b1", edition: "de" },
      if_match: "absent",
      text: "Lies die Anleitung",
    });
  });
});
