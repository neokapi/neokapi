import { describe, expect, it } from "vite-plus/test";

import type { Run } from "./block.ts";
import { markdownBlocks } from "./markdown-runs.ts";

const text = (t: string): Run => ({ text: t });
const ph: Run = { ph: { id: "1", type: "var", data: "{count}", equiv: "{count}" } };

describe("markdownBlocks", () => {
  it("reads inline code, strong, emphasis and links", () => {
    expect(
      markdownBlocks([text("Use `style.comments`, **not** *that*, see [docs](https://x.y).")]),
    ).toEqual([
      {
        t: "paragraph",
        inlines: [
          { t: "text", text: "Use " },
          { t: "code", children: [{ t: "text", text: "style.comments" }] },
          { t: "text", text: ", " },
          { t: "strong", children: [{ t: "text", text: "not" }] },
          { t: "text", text: " " },
          { t: "em", children: [{ t: "text", text: "that" }] },
          { t: "text", text: ", see " },
          { t: "link", href: "https://x.y", children: [{ t: "text", text: "docs" }] },
          { t: "text", text: "." },
        ],
      },
    ]);
  });

  it("joins hard-wrapped lines and splits paragraphs on a blank line", () => {
    const blocks = markdownBlocks([
      text("The check reads\nthe comments.\n\nA second\nparagraph.\n"),
    ]);
    expect(blocks).toEqual([
      { t: "paragraph", inlines: [{ t: "text", text: "The check reads the comments." }] },
      { t: "paragraph", inlines: [{ t: "text", text: "A second paragraph." }] },
    ]);
  });

  it("reads headings, lists with wrapped items, and fenced code", () => {
    const blocks = markdownBlocks([
      text("## Rules\n\n- `a`: one\n  wrapped\n- two\n\n1. first\n\n```\nx = 1\n  y\n```"),
    ]);
    expect(blocks?.map((b) => b.t)).toEqual(["heading", "list", "list", "code"]);
    expect(blocks?.[0]).toEqual({
      t: "heading",
      level: 2,
      inlines: [{ t: "text", text: "Rules" }],
    });
    expect(blocks?.[1]).toEqual({
      t: "list",
      ordered: false,
      items: [
        [
          { t: "code", children: [{ t: "text", text: "a" }] },
          { t: "text", text: ": one wrapped" },
        ],
        [{ t: "text", text: "two" }],
      ],
    });
    expect(blocks?.[2]).toMatchObject({ t: "list", ordered: true });
    expect(blocks?.[3]).toEqual({ t: "code", inlines: [{ t: "text", text: "x = 1\n  y" }] });
  });

  it("keeps every run that is not text where it stood, inside emphasis too", () => {
    const open: Run = { pcOpen: { id: "b", type: "fmt", subType: "b", data: "<b>" } };
    const close: Run = { pcClose: { id: "b", type: "fmt", subType: "b", data: "</b>" } };
    const plural: Run = {
      plural: { pivot: "n", forms: { one: [text("one")], other: [text("many")] } },
    };
    const blocks = markdownBlocks([
      text("You have **"),
      ph,
      text(" items** and "),
      open,
      text("bold"),
      close,
      text(" "),
      plural,
    ]);
    expect(blocks).toEqual([
      {
        t: "paragraph",
        inlines: [
          { t: "text", text: "You have " },
          {
            t: "strong",
            children: [
              { t: "run", kind: "ph", run: ph },
              { t: "text", text: " items" },
            ],
          },
          { t: "text", text: " and " },
          { t: "run", kind: "pcOpen", run: open },
          { t: "text", text: "bold" },
          { t: "run", kind: "pcClose", run: close },
          { t: "text", text: " " },
          { t: "run", kind: "plural", run: plural },
        ],
      },
    ]);
  });

  it("leaves snake_case words and lone asterisks as text", () => {
    expect(markdownBlocks([text("set max_line_length to 5 * 2")])).toEqual([
      { t: "paragraph", inlines: [{ t: "text", text: "set max_line_length to 5 * 2" }] },
    ]);
  });

  it("declines text that already holds Private Use Area characters", () => {
    expect(markdownBlocks([text("icon  here")])).toBeNull();
  });
});
