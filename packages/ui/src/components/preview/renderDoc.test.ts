import { describe, it, expect } from "vite-plus/test";
import type { ContentNode, ContentTree } from "./types";
import { colLabel, entryKey, lineSideText, parseCellRef, treeToRenderDoc } from "./renderDoc";
import { sheetGrid, type SheetGrid } from "./sheetGrid";

function cell(ref: string, text: string, siIndex?: string): ContentNode {
  return {
    kind: "block",
    id: `cell-sheet1-${ref}`,
    source: [{ text }],
    properties: {
      partPath: "xl/worksheets/sheet1.xml",
      cell: ref,
      ...(siIndex !== undefined ? { siIndex } : {}),
    },
  } as ContentNode;
}

/** A text of the workbook's table, sent at the first cell that shows it. */
function textAt(
  ref: string,
  siIndex: string,
  text: string,
  targets?: Record<string, string>,
): ContentNode {
  const at = parseCellRef(ref)!;
  return {
    kind: "block",
    id: `tu-si-${siIndex}`,
    translatable: true,
    source: [{ text }],
    properties: { partPath: "xl/sharedStrings.xml", siIndex },
    geometry: { page: 1, x: at.col, y: at.row, w: 1, h: 1, origin: "cell-grid" },
    structure: { role: "table-cell" },
    ...(targets
      ? { targets: Object.fromEntries(Object.entries(targets).map(([l, t]) => [l, [{ text: t }]])) }
      : {}),
  } as ContentNode;
}

function sheetTree(...sheets: ContentNode[][]): ContentTree {
  // The second tab is the first part of the package.
  const root = sheets.map((children, i) => ({
    kind: "layer",
    id: `L${i}`,
    name: `xl/worksheets/sheet${sheets.length - i}.xml`,
    children,
  }));
  return { format: "openxml", root } as ContentTree;
}

describe("renderDoc — xlsx grid from cell anchors", () => {
  it("reconstructs a worksheet grid from the references of its cells", () => {
    const doc = treeToRenderDoc(
      sheetTree([cell("A1", "ID"), cell("B1", "Artist"), cell("B2", "Nordlys")]),
    );
    expect(doc.kind).toBe("sheet");
    expect(doc.sheet).toBeDefined();
    const placed = doc.sheet!.cells.map((c) => `${c.ref}=${c.text}@${c.col},${c.row}`);
    expect(placed).toContain("A1=ID@0,0");
    expect(placed).toContain("B1=Artist@1,0");
    expect(placed).toContain("B2=Nordlys@1,1");
    // The grid spans the populated extent (cols A..B, rows 1..2).
    expect(doc.sheet!.cols).toBe(2);
    expect(doc.sheet!.rows).toBe(2);
  });

  it("draws a text at its cell, and in each cell that repeats it, translation included", () => {
    const heading = {
      kind: "block",
      id: "tab",
      source: [{ text: "Plan" }],
      structure: { role: "heading", level: 2 },
    } as ContentNode;
    const doc = treeToRenderDoc(
      sheetTree(
        [
          heading,
          textAt("B2", "0", "Hello", { "fr-FR": "Bonjour" }),
          cell("A3", "Hello", "0"),
          cell("B3", "7"),
        ],
        [cell("A1", "Hello", "0")],
      ),
    );
    expect(doc.kind).toBe("sheet");
    const [first, second] = doc.sheets!;
    expect(first.name).toBe("xl/worksheets/sheet2.xml");
    expect(first.title?.text).toBe("Plan");
    expect(first.cells.map((c) => [c.ref, c.id, c.text, c.targets?.["fr-FR"]])).toEqual([
      ["B2", "tu-si-0", "Hello", "Bonjour"],
      ["A3", "cell-sheet1-A3", "Hello", "Bonjour"],
      ["B3", "cell-sheet1-B3", "7", undefined],
    ]);
    expect([first.cols, first.rows]).toEqual([2, 3]);
    // A text shown on another sheet too has its translation there.
    expect(second.cells[0].targets?.["fr-FR"]).toBe("Bonjour");
  });

  it("shows a value cell through its formatted display, keeping the stored value out of the grid", () => {
    // A date is stored as a serial day count and a percentage as a fraction;
    // the reader renders each through the cell's number format and stamps the
    // result beside the stored value. The grid shows the display.
    const date = cell("A2", "44197");
    date.properties = { ...date.properties, "cell.display": "01-01-21", "cell.format": "mm-dd-yy" };
    const share = cell("B2", "0.125");
    share.properties = { ...share.properties, "cell.display": "12.5%", "cell.format": "0.0%" };
    const plain = cell("C2", "1992");

    const doc = treeToRenderDoc(
      sheetTree([cell("A1", "Date"), cell("B1", "Share"), cell("C1", "Year"), date, share, plain]),
    );
    expect(doc.kind).toBe("sheet");
    const text = (ref: string) => doc.sheet!.cells.find((c) => c.ref === ref)!.text;
    expect(text("A2")).toBe("01-01-21");
    expect(text("B2")).toBe("12.5%");
    expect(text("C2")).toBe("1992");
    expect(
      lineSideText(
        doc.sheet!.cells.find((c) => c.ref === "A2")!,
        "nb",
      ).text,
    ).toBe("01-01-21");
  });
});

describe("a worksheet whose cells lie far apart", () => {
  const drawn = (cells: ContentNode[]) => sheetGrid(treeToRenderDoc(sheetTree(cells)).sheet!);
  const shown = (grid: SheetGrid) =>
    grid.rows.map(({ places }) => places.map((p) => p.cell?.text ?? `blank ${p.span}`));

  it("draws the last cell of the sheet beside the first, with the stretch between as one", () => {
    const grid = drawn([cell("A1", "Plan"), cell("B1", "Price"), cell("XFD1048576", "Note")]);
    expect(grid.columns).toEqual([
      { from: 0, count: 1 },
      { from: 1, count: 1 },
      { from: 2, count: 16_381 },
      { from: 16_383, count: 1 },
    ]);
    expect(grid.rows.map((r) => r.band)).toEqual([
      { from: 0, count: 1 },
      { from: 1, count: 1_048_574 },
      { from: 1_048_575, count: 1 },
    ]);
    expect(shown(grid)).toEqual([["Plan", "Price", "blank 2"], ["blank 4"], ["blank 3", "Note"]]);
  });

  it("keeps the size of the grid near the number of cells, wherever they are", () => {
    const cells = Array.from({ length: 2000 }, (_, i) =>
      cell(colLabel(i * 8) + (i * 500 + 1), "x"),
    );
    const grid = drawn(cells);
    const places = grid.rows.reduce((n, r) => n + r.places.length, 0);
    expect(grid.rows.flatMap((r) => r.places).filter((p) => p.cell)).toHaveLength(2000);
    expect(places).toBeLessThan(10 * cells.length);
    // Every row covers every column, so the columns line up.
    for (const { places: row } of grid.rows) {
      expect(row.reduce((n, p) => n + p.span, 0)).toBe(grid.columns.length);
    }
  });

  it("draws a sheet in full when its cells lie close together", () => {
    const grid = drawn([cell("A1", "Plan"), cell("C1", "Price"), cell("A4", "Free")]);
    expect(shown(grid)).toEqual([
      ["Plan", "blank 1", "Price"],
      ["blank 1", "blank 1", "blank 1"],
      ["blank 1", "blank 1", "blank 1"],
      ["Free", "blank 1", "blank 1"],
    ]);
  });

  it("gives a cell without a place of its own the next free row", () => {
    const twice = { ...cell("A1", "Second"), id: "again" };
    const nowhere = [cell("ZZZZZZZZ1", "Too far right"), cell(`A${"9".repeat(400)}`, "Too low")];
    const grid = drawn([cell("A1", "First"), twice, ...nowhere]);
    expect(shown(grid)).toEqual([["First"], ["Second"], ["Too far right"], ["Too low"]]);
  });
});

describe("renderDoc — entryKey surfaces structured keys", () => {
  it("falls back to json.keypath and the block name for catalog formats", () => {
    expect(entryKey({ kind: "block", id: "1", properties: { key: "a.b" } } as ContentNode)).toBe(
      "a.b",
    );
    expect(
      entryKey({
        kind: "block",
        id: "2",
        properties: { "json.keypath": "cart.title" },
      } as ContentNode),
    ).toBe("cart.title");
    expect(entryKey({ kind: "block", id: "3", name: "checkout.button" } as ContentNode)).toBe(
      "checkout.button",
    );
    expect(entryKey({ kind: "block", id: "4" } as ContentNode)).toBeUndefined();
  });
});

describe("renderDoc: lineSideText pairs text, codes and locale", () => {
  const line = {
    text: "Add to cart",
    codes: [{ offset: 0, span: { id: "c1" } as never }],
    targets: { ar: "أضف إلى السلة" },
    targetCodes: { ar: [{ offset: 3, span: { id: "c1" } as never }] },
    sourceLocale: "en",
  };

  it("reads the target with the target's codes and locale", () => {
    const got = lineSideText(line, "ar");
    expect(got.fromTarget).toBe(true);
    expect(got.text).toBe("أضف إلى السلة");
    expect(got.locale).toBe("ar");
    expect(got.codes[0]?.offset).toBe(3);
  });

  it("falls back to the source in the source's locale, with the source's codes", () => {
    const got = lineSideText(line, "nb");
    expect(got.fromTarget).toBe(false);
    expect(got.text).toBe("Add to cart");
    expect(got.locale).toBe("en");
    expect(got.codes[0]?.offset).toBe(0);
  });

  it("uses the document's source locale for a line that names none", () => {
    const { sourceLocale: _omit, ...bare } = line;
    expect(lineSideText(bare, "ar").locale).toBe("ar");
    expect(lineSideText(bare, "nb", "en").locale).toBe("en");
    expect(lineSideText(bare, "source", "en").locale).toBe("en");
  });
});
