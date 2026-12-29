// @vitest-environment jsdom
import { describe, it, expect } from "vite-plus/test";
import { createElement } from "react";
import { createRoot } from "react-dom/client";
import { act } from "react";
import FormatPreview, { type FormatPreviewProps } from "../components/preview/FormatPreview";
import RenderedDocument, {
  type RenderedDocumentProps,
} from "../components/preview/RenderedDocument";
import type { ContentTree, RenderNode } from "../components/preview/types";

function render(node: RenderNode, props: Partial<RenderedDocumentProps> = {}): HTMLDivElement {
  const container = document.createElement("div");
  document.body.appendChild(container);
  act(() => {
    createRoot(container).render(createElement(RenderedDocument, { node, ...props }));
  });
  return container;
}

describe("RenderedDocument", () => {
  it("renders inline formatting as semantic markup", () => {
    const node: RenderNode = {
      role: "document",
      children: [
        {
          role: "paragraph",
          runs: [
            { text: "Some " },
            { pcOpen: { id: "1", type: "fmt:bold" } },
            { text: "bold" },
            { pcClose: { id: "1", type: "fmt:bold" } },
            { text: " and a " },
            { pcOpen: { id: "2", type: "link:hyperlink", attrs: { href: "https://x.com" } } },
            { text: "link" },
            { pcClose: { id: "2", type: "link:hyperlink" } },
          ],
        },
      ],
    };
    const c = render(node);
    const strong = c.querySelector("strong");
    expect(strong?.textContent).toBe("bold");
    const a = c.querySelector("a");
    expect(a?.getAttribute("href")).toBe("https://x.com");
    expect(a?.textContent).toBe("link");
  });

  const link = (href: string): RenderNode => ({
    role: "document",
    children: [
      {
        role: "paragraph",
        runs: [
          { pcOpen: { id: "1", type: "link:hyperlink", attrs: { href } } },
          { text: "the guide" },
          { pcClose: { id: "1", type: "link:hyperlink" } },
        ],
      },
    ],
  });

  it("follows a web or mail link in a new tab, and tells the site nothing of this page", () => {
    for (const href of [
      "https://example.com/guide",
      "HTTP://example.com",
      "mailto:a@example.com",
    ]) {
      const a = render(link(href)).querySelector("a");
      expect(a?.getAttribute("href")).toBe(href);
      expect(a?.getAttribute("target")).toBe("_blank");
      expect(a?.getAttribute("rel")).toBe("noopener noreferrer");
    }
  });

  it("keeps the words of any other link, and leads nowhere", () => {
    for (const href of [
      "guide.md",
      "/settings",
      "#terms",
      "//example.com/guide",
      "javascript:alert(1)",
      " JavaScript:alert(1)",
      "data:text/html,<p>x</p>",
      "file:///etc/hosts",
      "",
    ]) {
      const a = render(link(href)).querySelector("a");
      expect(a?.textContent).toBe("the guide");
      expect(a?.hasAttribute("href"), href).toBe(false);
    }
  });

  const picture = (src: string): RenderNode => ({
    role: "document",
    children: [
      {
        role: "paragraph",
        runs: [
          { ph: { id: "i", type: "media:image", equiv: "logo", attrs: { src, alt: "Logo" } } },
        ],
      },
    ],
  });
  const PIXEL = "data:image/gif;base64,R0lGODlhAQABAAAAACw=";

  it("draws a picture that holds its own bytes", () => {
    for (const src of [PIXEL, "blob:https://app.example.com/6f1c"]) {
      const img = render(picture(src)).querySelector("img");
      expect(img?.getAttribute("src")).toBe(src);
      expect(img?.getAttribute("alt")).toBe("Logo");
    }
  });

  it("shows the text of a picture at any other address, and asks for nothing", () => {
    for (const src of [
      "https://example.com/seen.png",
      "HTTP://example.com/seen.png",
      "//example.com/seen.png",
      " https://example.com/seen.png",
      "/example.com/seen.png",
      "example.com/seen.png",
    ]) {
      const c = render(picture(src));
      expect(c.querySelector("img")).toBeNull();
      expect(c.innerHTML).not.toContain("example.com");
      const shown = c.querySelector('[role="img"]');
      expect(shown?.getAttribute("aria-label")).toBe("Logo");
      expect(shown?.textContent).toBe("Logo");
    }
  });

  it("draws the picture its host resolves, and no other", () => {
    const resolveImage = (address: string) => (address === "logo.png" ? PIXEL : undefined);
    const img = render(picture("logo.png"), { resolveImage }).querySelector("img");
    expect(img?.getAttribute("src")).toBe(PIXEL);
    expect(render(picture("https://example.com/a.png"), { resolveImage }).innerHTML).not.toContain(
      "example.com",
    );
  });

  it("reconstructs a table with header cells and spans", () => {
    const cell = (text: string, header = false, extra: Partial<RenderNode> = {}): RenderNode => ({
      role: header ? "table-header" : "table-cell",
      runs: [{ text }],
      header,
      ...extra,
    });
    const node: RenderNode = {
      role: "document",
      children: [
        {
          role: "table",
          children: [
            { role: "table-row", children: [cell("A", true), cell("B", true)] },
            { role: "table-row", children: [cell("1"), cell("2", false, { colSpan: 2 })] },
          ],
        },
      ],
    };
    const c = render(node);
    expect(c.querySelector("table")).not.toBeNull();
    expect(c.querySelectorAll("th")).toHaveLength(2);
    expect(c.querySelector("th")?.textContent).toBe("A");
    const tds = c.querySelectorAll("td");
    expect(tds).toHaveLength(2);
    expect(tds[1].getAttribute("colspan")).toBe("2");
  });

  it("draws an empty cell where the document has one", () => {
    const row = (...cells: string[]): RenderNode => ({
      role: "table-row",
      children: cells.map((text) => ({
        role: "table-cell",
        ...(text ? { blockId: text, runs: [{ text }] } : {}),
      })),
    });
    const c = render({
      role: "document",
      children: [{ role: "table", children: [row("", "Name", "Phone"), row("Buyer", "", "")] }],
    });
    const rows = [...c.querySelectorAll("tr")].map((r) =>
      [...r.querySelectorAll("td")].map((cell) => cell.textContent),
    );
    expect(rows).toEqual([
      ["", "Name", "Phone"],
      ["Buyer", "", ""],
    ]);
  });

  it("draws every text and a table that stand in one cell", () => {
    const text = (id: string): RenderNode => ({
      role: "paragraph",
      blockId: id,
      runs: [{ text: id }],
    });
    const inner: RenderNode = {
      role: "table",
      children: [{ role: "table-row", children: [{ ...text("inner"), role: "table-cell" }] }],
    };
    const c = render({
      role: "document",
      children: [
        {
          role: "table",
          children: [
            {
              role: "table-row",
              children: [{ role: "table-cell", children: [text("one"), text("two"), inner] }],
            },
          ],
        },
      ],
    });
    const cell = c.querySelector("td")!;
    expect([...cell.querySelectorAll("p")].map((p) => p.textContent)).toEqual(["one", "two"]);
    expect(cell.querySelector("table td")?.textContent).toBe("inner");
  });

  it("renders headings and ordered lists", () => {
    const node: RenderNode = {
      role: "document",
      children: [
        { role: "heading", level: 2, runs: [{ text: "Title" }] },
        {
          role: "list",
          ordered: true,
          children: [{ role: "list-item", runs: [{ text: "first" }] }],
        },
      ],
    };
    const c = render(node);
    expect(c.querySelector("h2")?.textContent).toBe("Title");
    expect(c.querySelector("ol li")?.textContent).toBe("first");
  });

  it("draws list items that have no list around them as one list", () => {
    const item = (text: string): RenderNode => ({ role: "list-item", runs: [{ text }] });
    const c = render({
      role: "document",
      children: [item("one"), item("two"), { role: "paragraph", runs: [{ text: "end" }] }],
    });
    expect(c.querySelectorAll("ul")).toHaveLength(1);
    expect([...c.querySelectorAll("ul > li")].map((li) => li.textContent)).toEqual(["one", "two"]);
    expect(c.querySelector("p")?.textContent).toBe("end");
  });

  it("draws the number that the document has for an item", () => {
    const item = (text: string, marker?: string): RenderNode => ({
      role: "list-item",
      runs: [{ text }],
      marker,
    });
    const c = render({ role: "document", children: [item("one", "4."), item("two")] });
    const [numbered, bullet] = c.querySelectorAll<HTMLElement>("li");
    expect(numbered.style.listStyleType).toBe('"4.\u00a0"');
    expect(bullet.style.listStyleType).toBe("");
  });
});

describe("FormatPreview on a projected document", () => {
  const at = (run: number, start: number, end: number) => ({
    kind: "range" as const,
    start: { run, offset: start },
    end: { run, offset: end },
  });
  const runs = [
    { text: "Ask a " },
    { pcOpen: { id: "1", type: "fmt:bold" } },
    { text: "seller" },
    { pcClose: { id: "1", type: "fmt:bold" } },
    { text: " or " },
    { ph: { id: "2", type: "code:variable", equiv: "team" } },
  ];
  const tree = (type: string, range: unknown): ContentTree =>
    ({
      format: "openxml",
      stats: { layers: 0, groups: 0, blocks: 1, data: 0, media: 0, runs: 6 },
      root: [
        {
          kind: "block",
          id: "b1",
          source: runs,
          overlays: [{ type, side: "source", spans: [{ range, props: { message: "A rule" } }] }],
        },
      ],
      render: {
        role: "document",
        children: [{ role: "paragraph", blockId: "b1", runs }],
      },
    }) as unknown as ContentTree;

  function preview(props: FormatPreviewProps): HTMLDivElement {
    const container = document.createElement("div");
    document.body.appendChild(container);
    act(() => {
      createRoot(container).render(createElement(FormatPreview, props));
    });
    return container;
  }

  it("marks a block's words inside its own formatting", () => {
    const c = preview({ tree: tree("qa", at(2, 0, 6)), selectedBlockId: "b1" });
    const mark = c.querySelector('strong mark[data-overlay-type="qa"]');
    expect(mark?.textContent).toBe("seller");
    const block = c.querySelector('[data-block-id="b1"]');
    expect(block?.textContent).toBe("Ask a seller or team");
    expect(block?.className).toContain("selected");
  });

  it("marks each stretch of a span that crosses formatting", () => {
    const range = {
      kind: "range",
      start: { run: 0, offset: 4 },
      end: { run: 4, offset: 3 },
    };
    const marks = [...preview({ tree: tree("qa", range) }).querySelectorAll("mark")];
    expect(marks.map((m) => m.textContent)).toEqual(["a ", "seller", " or"]);
  });

  it("marks an inline code a span names", () => {
    const c = preview({ tree: tree("qa", { kind: "run", runId: "2" }) });
    expect(c.querySelector("mark")?.textContent).toBe("team");
  });

  it("marks a span of a type it does not know like any other", () => {
    const mark = preview({ tree: tree("house-note", at(2, 0, 6)) }).querySelector("mark");
    expect(mark?.textContent).toBe("seller");
    expect(mark?.className).toContain("overlay");
  });

  it("draws no marks for a host that turns them off", () => {
    const c = preview({ tree: tree("qa", at(2, 0, 6)), annotations: false });
    expect(c.querySelector("mark")).toBeNull();
  });
});
