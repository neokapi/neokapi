// @vitest-environment jsdom
import { describe, it, expect } from "vite-plus/test";
import { createElement } from "react";
import { createRoot } from "react-dom/client";
import { act } from "react";
import RenderedDocument, {
  type RenderedDocumentProps,
} from "../components/preview/RenderedDocument";
import type { RenderNode } from "../components/preview/types";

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
});
