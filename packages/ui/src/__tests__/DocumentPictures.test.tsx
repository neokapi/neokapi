// @vitest-environment jsdom
// The pictures of a whole document, drawn from its page tree.
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import {
  FormatPreview,
  LoadPictureContext,
  type ContentTree,
  type LoadPicture,
  type ShownPictures,
} from "../components/preview";

const OWN = "data:image/png;base64,iVBORw0KGgo=";

afterEach(cleanup);

const tree = {
  format: "openxml",
  root: [],
  stats: { layers: 0, groups: 0, blocks: 0, data: 0, media: 0 },
  render: {
    role: "document",
    children: [
      { role: "heading", level: 1, blockId: "h", runs: [{ text: "Harbour" }] },
      {
        role: "paragraph",
        blockId: "p",
        runs: [
          { text: "The pier " },
          { ph: { id: "1", type: "media:image", equiv: "A green square", disp: "A green square" } },
          { text: " opens." },
        ],
      },
      {
        role: "table",
        children: [
          {
            role: "table-row",
            children: [
              { role: "table-cell", blockId: "c", runs: [{ text: "North" }] },
              { role: "table-cell" },
            ],
          },
        ],
      },
    ],
  },
} as unknown as ContentTree;

const pictures: ShownPictures = {
  doc: "a.docx",
  at: {
    h: [{ id: "a.png", at: "below", text: "The pier", width: 640, height: 360 }],
    p: [{ id: "b.png", at: "in_text", code: "1", text: "A green square" }],
    c: [
      { id: "d.tiff", at: "below", row: 1, column: 2 },
      { at: "below", linked: true },
    ],
  },
};

async function draw(load?: LoadPicture, given: ShownPictures | null = pictures) {
  await act(async () => {
    render(
      <LoadPictureContext.Provider value={load}>
        <FormatPreview tree={tree} {...(given ? { pictures: given } : {})} />
      </LoadPictureContext.Provider>,
    );
  });
}

/** The page in reading order: its texts, and each picture by its words. */
const page = () => {
  const out: string[] = [];
  const visit = (e: Element) => {
    if (e.matches("[data-document-picture]")) {
      out.push(`[${e.querySelector("img")?.alt ?? e.textContent}]`);
      return;
    }
    for (const n of e.childNodes) {
      if (n.nodeType === Node.TEXT_NODE && n.textContent?.trim()) out.push(n.textContent.trim());
      else if (n instanceof Element) visit(n);
    }
  };
  visit(document.body);
  return out;
};

describe("FormatPreview: the pictures of a document", () => {
  it("draws each one where the document shows it", async () => {
    const load = vi.fn<LoadPicture>((_doc, id) =>
      Promise.resolve(id === "d.tiff" ? { withheld: "kind" } : { url: OWN }),
    );
    await draw(load);
    await waitFor(() => expect(screen.getAllByRole("img", { name: /pier|green/ })).toHaveLength(2));
    expect(page()).toEqual([
      "Harbour",
      "[The pier]",
      "The pier",
      "[A green square]",
      "opens.",
      "North",
      "[PictureLinked, not part of the file]",
      "[PictureThis kind of picture is not shown here]",
    ]);
    expect(
      document.querySelectorAll("td")[1].querySelector("[data-document-picture]"),
    ).toBeTruthy();
    expect(load.mock.calls).toEqual([
      ["a.docx", "a.png"],
      ["a.docx", "b.png"],
      ["a.docx", "d.tiff"],
    ]);
  });

  it("never loads an address that the page did not make", async () => {
    await draw(() => Promise.resolve({ url: "https://example.com/a.png" }));
    await waitFor(() =>
      expect(screen.getAllByText("The picture could not be read")).toHaveLength(3),
    );
    expect(document.querySelector("img")).toBeNull();
  });

  it("keeps the small sign of a picture where nobody says what it is", async () => {
    await draw(undefined, null);
    expect(document.querySelector("[data-document-picture]")).toBeNull();
    expect(document.querySelector("[data-block-id=p]")?.textContent).toContain("A green square");
  });
});
