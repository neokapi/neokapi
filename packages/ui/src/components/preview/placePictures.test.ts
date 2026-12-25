import { describe, expect, it } from "vite-plus/test";
import type { PassagePicture } from "@neokapi/contract-types";
import { placePictures } from "./placePictures";
import type { RenderNode } from "./types";

const cell = (blockId: string, over: Partial<RenderNode> = {}): RenderNode => ({
  role: "table-cell",
  blockId,
  runs: [{ text: blockId }],
  ...over,
});
const blank = (): RenderNode => ({ role: "table-cell" });
const table = (...rows: RenderNode[][]): RenderNode => ({
  role: "table",
  blockId: "table",
  children: rows.map((children) => ({ role: "table-row", children })),
});
/** A cell of a worksheet, which has the address of its cell. */
const at = (address: string) => cell(address, { props: { cell: address } });
const picture = (id: string, over: Partial<PassagePicture> = {}): PassagePicture => ({
  id,
  at: "below",
  ...over,
});

/** Where each picture is, as `where: ids`, in reading order. */
function placed(children: RenderNode[], pictures: Record<string, PassagePicture[]>): string[] {
  const { first, at } = placePictures({ role: "document", children }, { doc: "a", at: pictures });
  const out = first.map((p) => `first: ${p.id}`);
  const visit = (node: RenderNode, path: string) => {
    const own = at.get(node);
    const name = node.blockId ?? path;
    for (const p of own?.above ?? []) out.push(`above ${name}: ${p.id}`);
    for (const p of own?.inText ?? []) out.push(`in ${name}: ${p.id}`);
    for (const p of own?.below ?? []) out.push(`below ${name}: ${p.id}`);
    node.children?.forEach((c, i) => visit(c, `${path}.${i + 1}`));
  };
  children.forEach((c, i) => visit(c, `${i + 1}`));
  return out;
}

describe("placePictures", () => {
  it("puts a picture above, in and below the text of its block", () => {
    const text: RenderNode = {
      role: "paragraph",
      blockId: "p",
      runs: [{ text: "See " }, { ph: { id: "1", type: "media:image" } }],
    };
    expect(
      placed([text], {
        "": [picture("cover")],
        p: [
          picture("inline", { at: "in_text", code: "1" }),
          picture("lost", { at: "in_text", code: "7" }),
          picture("over", { at: "above" }),
          picture("under"),
        ],
      }),
    ).toEqual(["first: cover", "above p: over", "in p: inline", "below p: lost", "below p: under"]);
  });

  it("puts a picture in the cell it begins in, past the merged cells", () => {
    const rows = table(
      [cell("a", { rowSpan: 2 }), cell("b", { colSpan: 2 }), cell("c")],
      [cell("d"), blank(), blank()],
    );
    expect(
      placed([rows], {
        c: [picture("one", { row: 1, column: 4 }), picture("two", { row: 2, column: 3 })],
      }),
    ).toEqual(["below c: one", "below 1.2.2: two"]);
  });

  it("counts the rows of a worksheet as the worksheet does", () => {
    const rows = table([at("A1"), blank()], [at("A9"), blank()], [at("A20"), blank()]);
    expect(
      placed([rows], {
        A1: [picture("no cell", { row: 1, column: 5 })],
        A9: [
          picture("beside", { row: 9, column: 2 }),
          picture("in a row left out", { row: 14, column: 2 }),
        ],
        A20: [picture("under the last row", { row: 24, column: 2 })],
      }),
    ).toEqual([
      "below table: under the last row",
      "below A1: no cell",
      "below 1.2.2: beside",
      "below 1.2.2: in a row left out",
    ]);
  });

  it("lets a merged cell reach over the rows on the page", () => {
    const rows = table(
      [cell("A1", { props: { cell: "A1" }, rowSpan: 2 }), at("B1"), blank()],
      [at("B9"), blank()],
    );
    expect(placed([rows], { B9: [picture("beside", { row: 9, column: 3 })] })).toEqual([
      "below 1.2.2: beside",
    ]);
  });

  it("trusts only the cells with a text where columns are drawn together", () => {
    const rows = table([at("A1"), blank(), at("ZZ1")]);
    expect(
      placed([rows], {
        ZZ1: [
          picture("in its own", { row: 1, column: 702 }),
          picture("in the first", { row: 1, column: 1 }),
          picture("in one drawn with others", { row: 1, column: 2 }),
        ],
      }),
    ).toEqual([
      "below A1: in the first",
      "below ZZ1: in its own",
      "below ZZ1: in one drawn with others",
    ]);
  });

  it("keeps a picture at its own text in a cell with several", () => {
    const rows = table([
      {
        role: "table-cell",
        children: [cell("a", { role: "paragraph" }), cell("b", { role: "paragraph" })],
      },
    ]);
    expect(placed([rows], { a: [picture("one", { row: 1, column: 1 })] })).toEqual([
      "below a: one",
    ]);
  });

  it("takes a block's name for nothing else", () => {
    expect(placed([cell("constructor"), cell("__proto__")], {})).toEqual([]);
  });

  it("names a slide without text once", () => {
    const { first } = placePictures(
      { role: "document" },
      {
        doc: "a",
        at: {
          "": [picture("a", { slide: 2 }), picture("b", { slide: 2 }), picture("c", { slide: 3 })],
        },
      },
    );
    expect(first.map((p) => p.slide)).toEqual([2, undefined, 3]);
  });
});
