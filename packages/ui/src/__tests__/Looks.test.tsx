// @vitest-environment jsdom
// How a document's own colours, sizes and edges are drawn: on the words that
// have them, under what is recorded about them, and never as what a file says.
import type { Color, Passage, PassageUnit, TextLook } from "@neokapi/contract-types";
import { cleanup, render } from "@testing-library/react";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vite-plus/test";
import { PassageView } from "../components/passage";
import { passageDoc, placePassage, textPieces } from "../components/passage/place";
import { cutByLook, placeLooks, type PlacedLook } from "@neokapi/kapi-format";
import RenderedDocument from "../components/preview/RenderedDocument";
import type { RenderNode, Run } from "../components/preview/types";
import {
  bold,
  form,
  formTranslated,
  formWords,
  mark,
  passage,
  text,
  unit,
  variable,
  wordsAt,
} from "../stories/preview/passages";

afterEach(cleanup);

const RED: Color = { value: "#c00000" };
const YELLOW: Color = { value: "#ffff00" };

const look = (content: string | Run[], words: string, over: Partial<TextLook>, nth = 1) => ({
  span: wordsAt(content, words, nth),
  ...over,
});

const view = (p: Passage, props = {}) => render(<PassageView passage={p} {...props} />).container;

/** The words drawn with a look, and what draws them. */
const lookedAt = (root: Element) =>
  [...root.querySelectorAll<HTMLElement>("span[data-look]")].map((el) => ({
    words: el.textContent,
    ground: el.style.getPropertyValue("--look-ground"),
    ink: el.style.getPropertyValue("--look-ink"),
    size: el.style.fontSize,
  }));

const paragraph = (
  content: string | Run[],
  over: Partial<PassageUnit>,
  marks: Passage["marks"] = [],
) => passage({ units: [unit("p1", "paragraph", content, over)], marks });

describe("the look of single words", () => {
  const TWICE = "An alert is short. Send an alert now.";

  it("is on the words its span names, and not on the same words before them", () => {
    const [placed] = placePassage(
      paragraph(TWICE, { looks: [look(TWICE, "alert", { background: YELLOW }, 2)] }),
    );
    const pieces = textPieces(placed.source);
    expect(pieces.map((p) => [p.text, p.look !== undefined])).toEqual([
      ["An alert is short. Send an ", false],
      ["alert", true],
      [" now.", false],
    ]);
  });

  it("loses no text, no code and no mark", () => {
    const runs: Run[] = [
      { text: "Tell 🔔 " },
      variable("1", "name"),
      ...bold("2", " at once"),
      { text: "." },
    ];
    const root = view(
      paragraph(
        runs,
        {
          looks: [
            look(runs, "🔔  at", { color: RED }),
            look(runs, " once", { background: YELLOW, size: "large" }),
          ],
        },
        [mark("finding", "p1", "When?", { span: wordsAt(runs, "at once"), state: "fails" })],
      ),
    );
    const drawn = root.querySelector("[data-passage-side=source]")!;
    expect(drawn.textContent).toContain("Tell 🔔 ");
    expect(drawn.querySelectorAll("[data-inline-code]")).toHaveLength(1);
    expect(drawn.querySelector("strong")?.textContent).toContain(" at once");
    const marked = [...drawn.querySelectorAll("[data-passage-mark=finding]")];
    expect(marked.map((m) => m.textContent).join("")).toBe("at once");
    expect(lookedAt(root).map((l) => l.words)).toEqual(["🔔 ", " ", "at", " once"]);
  });

  it("goes around a mark, so that its line has an ink that can be read", () => {
    const root = view(form);
    const saw = [...root.querySelectorAll("[data-passage-mark=term]")].find(
      (el) => el.textContent === "fire door",
    )!;
    expect(saw.closest("[data-look]")).not.toBeNull();
    expect(saw.querySelector("[data-look]")).toBeNull();
  });

  it("is under the words somebody asked for", () => {
    const words = view(formWords).querySelector("[data-passage-words]")!;
    expect(words.textContent).toBe("before noon");
    expect(words.closest("[data-look=ground]")).not.toBeNull();
  });

  it("belongs to the original, and a translation has only the look of the whole", () => {
    const root = view({ ...formTranslated, ref: { ...formTranslated.ref, block: "p6" } });
    expect(lookedAt(root).map((l) => l.words)).not.toContain("før klokken tolv");
    const desk = [...root.querySelectorAll<HTMLElement>("p[data-look=ground]")].find((p) =>
      p.textContent?.includes("Lever skjemaet"),
    );
    expect(desk?.style.getPropertyValue("--look-ground")).toContain("#1f3864");
  });

  it("goes through a long text once", () => {
    let reads = 0;
    const many: PlacedLook[] = Array.from({ length: 5000 }, (_, i) => ({
      start: i * 2,
      end: i * 2 + 1,
      look: { size: "large" },
    }));
    const counted = new Proxy(many, {
      get: (of, key) => {
        if (typeof key === "string" && /^\d+$/.test(key)) reads++;
        return Reflect.get(of, key) as unknown;
      },
    });
    const next = { index: 0 };
    let cut = 0;
    for (let at = 0; at < 10_000; at += 100) {
      cut += cutByLook("x".repeat(100), at, counted, next).length;
    }
    expect(cut).toBe(10_000);
    expect(reads).toBeLessThan(60_000);
  });
});

describe("the text of a page", () => {
  const element = (id: string, tag: string): [Run, Run] => [
    { pcOpen: { id, type: "code:markup", subType: `html:${tag}`, data: `<${tag} class="x">` } },
    { pcClose: { id, type: "code:markup", subType: `html:${tag}`, data: `</${tag}>` } },
  ];
  const read = (content: Run[]) =>
    view(paragraph(content, {})).querySelector("[data-passage-side=source]")!;

  it.each(["span", "font", "small", "big"])("is read without the <%s> around it", (tag) => {
    const [open, close] = element("1", tag);
    const [inner, end] = element("2", "span");
    const [strong, now, weak] = bold("3", "18:00");
    const text = read([
      open,
      { text: "Shut " },
      inner,
      { text: "at " },
      end,
      strong,
      now,
      weak,
      close,
    ]);
    expect(text.textContent).toBe("Shut at 18:00");
    expect(text.querySelectorAll("[data-inline-code]")).toHaveLength(0);
    expect(text.querySelector("strong")?.textContent).toBe("18:00");
  });

  it("still shows where an element stands that holds no text", () => {
    const [icon, end] = element("1", "span");
    const [open, close] = element("2", "span");
    const text = read([open, icon, end, { text: " Shut" }, close]);
    expect(text.querySelectorAll("[data-inline-code]")).toHaveLength(2);
    expect(text.textContent).toContain(" Shut");
  });
});

describe("the text of a slide", () => {
  const properties = (id: string): [Run, Run] => [
    {
      pcOpen: { id, type: "fmt:dml-run-props", data: "", attrs: { "openxml:dml-rpr": "<a:rPr/>" } },
    },
    { pcClose: { id, type: "fmt:dml-run-props", data: "" } },
  ];

  it("is read without the properties of its runs, and with every other code", () => {
    const [open, close] = properties("1");
    const [again, end] = properties("2");
    const [strong, now, weak] = bold("3", "18:00");
    const runs = [
      open,
      { text: "Shut at " },
      close,
      again,
      strong,
      now,
      weak,
      variable("4", "day"),
      end,
    ];
    const drawn = view(paragraph(runs, { looks: [look(runs, "18:00", { color: RED })] }));
    const text = drawn.querySelector("[data-passage-side=source]")!;
    expect(text.textContent).toBe("Shut at 18:00day");
    expect(text.querySelectorAll("[data-inline-code]")).toHaveLength(1);
    expect(text.querySelector("strong")?.textContent).toBe("18:00");
    expect(lookedAt(drawn).map((l) => l.words)).toEqual(["18:00"]);
  });
});

describe("a browser that does not know light-dark()", () => {
  it("has none of the document's colours, rather than half of them", () => {
    const css = readFileSync(
      join(import.meta.dirname, "../components/preview/FormatPreview.module.css"),
      "utf8",
    );
    const [before, rules] = css.split("@supports (color: light-dark(#000, #fff)) {");
    expect(rules).toContain("color: var(--look-ink)");
    // The block goes on to the end of the file.
    expect(rules.trimEnd().split("\n").slice(0, -1).join("\n")).not.toMatch(/^\S/m);
    expect(before).not.toContain("--look-");

    // And no element states one of them itself.
    const root = view(form);
    for (const el of root.querySelectorAll<HTMLElement>("[data-look]")) {
      expect(el.style.color + el.style.background + el.style.backgroundColor).toBe("");
    }
  });
});

describe("the look of a whole text", () => {
  it("leaves a heading at the size of its level", () => {
    const heading = (role: "heading" | "paragraph") =>
      view(
        passage({
          units: [unit("p1", role, "Hours", { appearance: { size: "xx-large", align: "center" } })],
        }),
      );
    const drawn = (root: Element) => root.querySelector<HTMLElement>("[data-look]")!.style;
    expect(drawn(heading("heading")).fontSize).toBe("");
    expect(drawn(heading("heading")).textAlign).toBe("center");
    cleanup();
    expect(drawn(heading("paragraph")).fontSize).not.toBe("");
  });

  it("leaves a button and a code sample as they are", () => {
    for (const role of ["button", "code"] as const) {
      const root = view(
        passage({ units: [unit("p1", role, "Send", { appearance: { background: YELLOW } })] }),
      );
      expect(root.querySelector("[data-look]")).toBeNull();
      cleanup();
    }
  });
});

describe("the colour of a cell", () => {
  const cellOf = (root: Element, words: string) =>
    [...root.querySelectorAll<HTMLElement>("td, th")].find((c) => c.textContent?.includes(words))!;

  it("fills the cell, and the empty cells that have one", () => {
    const root = view(form);
    expect(cellOf(root, "West gate").dataset.look).toBe("ground");
    expect(cellOf(root, "open at closing time").dataset.look).toBeUndefined();
    const empty = [...root.querySelectorAll<HTMLElement>("td, th")].filter((c) => !c.textContent);
    expect(empty.map((c) => c.style.getPropertyValue("--look-ground"))).toEqual([
      "light-dark(#1f3864, #1f3864)",
      expect.stringContaining("light-dark(#d9e2f3, "),
    ]);
  });

  it("goes behind the text alone in the cell a person has opened", () => {
    // What a person can do there needs the colours of the app.
    const root = view(form, { linkOf: () => "https://example.com/link" });
    const cell = cellOf(root, "Who opened");
    expect(cell.dataset.look).toBeUndefined();
    const colored = cell.querySelector<HTMLElement>("p[data-look=ground]")!;
    expect(colored.style.getPropertyValue("--look-ground")).toContain("#d9e2f3");
    expect(cell.querySelectorAll("button").length).toBeGreaterThan(0);
    for (const button of cell.querySelectorAll("button")) {
      expect(button.closest("p[data-look=ground]")).toBeNull();
    }
  });

  it("is not drawn for rows that are left out", () => {
    const narrowed = passageDoc(
      { ...form, only: { standing: ["waiting"] } } as unknown as Passage,
      placePassage(form),
      "source",
    );
    expect(narrowed.paragraphs?.some((l) => l.cell?.blanks)).toBe(false);
  });
});

describe("a value that is no colour", () => {
  const crafted = "red;background:url(https://example.com/x)";
  const bad = { value: crafted } as Color;

  it("reaches no style and no attribute", () => {
    const words = "Pay here";
    const appearance = { align: crafted, color: bad, background: bad, size: crafted };
    const cell = {
      table: "t",
      row: 1,
      column: 1,
      columns: 2,
      background: bad,
      blanks: [{ row: 1, column: 2, background: bad }],
    };
    const p = passage({
      units: [
        unit("p1", "paragraph", words, {
          appearance,
          looks: [look(words, "here", { color: bad, background: bad, size: crafted as never })],
          tables_after: [{ rows: 1, columns: 1, blanks: [{ row: 1, column: 1, background: bad }] }],
        } as unknown as Partial<PassageUnit>),
        unit("c1", "cell", "A", { cell, appearance } as unknown as Partial<PassageUnit>),
      ],
    });
    const node: RenderNode = {
      role: "document",
      children: [
        {
          role: "paragraph",
          runs: [{ text: words }],
          appearance: { ...appearance, cellBackground: bad },
          looks: p.units[0].looks,
        } as unknown as RenderNode,
      ],
    };
    for (const root of [view(p), render(<RenderedDocument node={node} />).container]) {
      expect(root.innerHTML).not.toContain("example.com");
      expect(root.innerHTML).not.toContain("url(");
      expect(root.querySelector("[data-look]")).toBeNull();
      expect(root.textContent).toContain(words);
    }
  });

  it("keeps the words where two looks claim them or a span fits no text", () => {
    const runs: Run[] = [{ text: "one two three" }];
    const placed = placeLooks(
      runs,
      [
        look(runs, "two three", { color: RED }),
        look(runs, "one two", { background: YELLOW }),
        { span: { kind: "range", start: { run: 9 }, end: { run: 9 } } as never, color: RED },
      ],
      false,
    );
    expect(placed.map((l) => [l.start, l.end])).toEqual([
      [0, 7],
      [7, 13],
    ]);
  });
});

describe("a document opened from its file", () => {
  const cell = (words: string, over: Partial<RenderNode> = {}): RenderNode => ({
    role: "table-cell",
    runs: words ? [{ text: words }] : [],
    ...over,
  });
  const NAVY: Color = { value: "#1f3864" };

  it("draws the colours of its cells and words", () => {
    const words = "Every message was read before noon";
    const root = render(
      <RenderedDocument
        node={{
          role: "document",
          children: [
            {
              role: "paragraph",
              runs: [{ text: words }],
              appearance: { align: "center" },
              looks: [look(words, "before noon", { background: YELLOW })],
            },
            {
              role: "table",
              children: [
                {
                  role: "table-row",
                  children: [
                    cell("", { appearance: { cellBackground: NAVY } }),
                    cell("What we saw", {
                      header: true,
                      appearance: { cellBackground: NAVY, color: { value: "#1f3864" } },
                    }),
                  ],
                },
              ],
            },
          ],
        }}
      />,
    ).container;
    expect(root.querySelector("p")!.style.textAlign).toBe("center");
    expect(lookedAt(root)).toMatchObject([{ words: "before noon", ground: expect.any(String) }]);
    const [blank, head] = root.querySelectorAll<HTMLElement>("td, th");
    expect(blank.dataset.look).toBe("ground");
    expect(head.dataset.look).toBe("ground");
    // Navy on navy cannot be read, so the ink is another.
    const ink = head
      .querySelector<HTMLElement>("[data-look]")!
      .style.getPropertyValue("--look-ink");
    expect(ink).not.toContain("#1f3864");
  });

  it("keeps a mark on words that look different", () => {
    const words = "Every message was read before noon";
    const span = wordsAt(words, "before");
    const root = render(
      <RenderedDocument
        node={{
          role: "paragraph",
          blockId: "b",
          runs: [{ text: words }],
          looks: [look(words, "read before noon", { background: YELLOW })],
        }}
        blocks={{
          propsFor: () => ({}),
          marksFor: () => [
            {
              start: 23,
              end: 29,
              type: "term",
              style: { className: "", label: "" },
              span: { range: span } as never,
              tooltip: "",
            },
          ],
          renderMark: (_m, children, key) => <mark key={key}>{children}</mark>,
        }}
      />,
    ).container;
    expect(root.querySelector("mark")?.textContent).toBe("before");
    expect(lookedAt(root).map((l) => l.words)).toEqual(["read ", "before", " noon"]);
    expect(root.textContent).toBe(words);
  });
});

it("draws a translation's text as it is written", () => {
  const p = passage({
    ref: { doc: "docs/guide/alerts.md", block: "p1", edition: "nb" },
    units: [
      unit("p1", "paragraph", "Quiet hours", {
        edition: text("Stille timer"),
        looks: [look("Quiet hours", "Quiet", { color: RED })],
      }),
    ],
  });
  const root = view(p, { reading: "edition" });
  const edition = root.querySelector("[data-passage-side=edition]")!;
  expect(edition.textContent).toBe("Stille timer");
  expect(edition.querySelector("[data-look]")).toBeNull();
});
