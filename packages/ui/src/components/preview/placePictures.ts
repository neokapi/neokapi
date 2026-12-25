// placePictures: where the pictures of a document go in its projected tree.

import type { PassagePicture } from "@neokapi/contract-types";
import { parseCellRef } from "./renderDoc";
import type { RenderNode } from "./types";

/** The pictures a document holds, and where it shows them. */
export interface ShownPictures {
  /** The document, as `LoadPictureContext` is asked for a picture of it. */
  doc: string;
  /**
   * The pictures by the id of the block each stands at. The ones before the first
   * block are under an empty id.
   */
  at: Readonly<Record<string, readonly PassagePicture[]>>;
}

/** The pictures around the text of one node, and the ones in it. */
export interface NodePictures {
  above: PassagePicture[];
  /** Each stands for an inline code of the text (`code`). */
  inText: PassagePicture[];
  below: PassagePicture[];
}

export interface PlacedPictures {
  /** The ones before everything else. */
  first: readonly PassagePicture[];
  at: ReadonlyMap<RenderNode, NodePictures>;
}

/** The cells of a table, by the row and the column each begins in, from 1. */
interface Grid {
  table: RenderNode;
  at: ReadonlyMap<string, RenderNode>;
  rowOf: ReadonlyMap<RenderNode, number>;
  lastRow: number;
}

/** Where a cell of a worksheet is, which its text says. */
const sheetPlace = (cell: RenderNode) => parseCellRef(cell.props?.cell ?? "");

/**
 * The cells by their rows and columns in the document. The page leaves out the
 * rows of a worksheet that hold no text, and draws the empty columns of a very
 * scattered one together, so there the cells with a text say where they are.
 */
function gridOf(table: RenderNode): Grid {
  const at = new Map<string, RenderNode>();
  const rowOf = new Map<RenderNode, number>();
  // The places a cell of a row above reaches down to, which a row leaves out. A
  // cell reaches over the rows that are on the page.
  const taken = new Set<string>();
  let lastRow = 0;
  (table.children ?? []).forEach(({ children: cells = [] }, r) => {
    const said = cells.map(sheetPlace);
    const row = (said.find((place) => place)?.row ?? lastRow) + 1;
    let column = 1;
    const own: [number, RenderNode][] = [];
    let exact = true;
    cells.forEach((cell, i) => {
      while (taken.has(`${r}.${column}`)) column++;
      const real = said[i];
      if (real && real.col + 1 !== column) {
        exact = false;
        column = real.col + 1;
      }
      own.push([column, cell]);
      const across = Math.max(1, cell.colSpan ?? 1);
      for (let down = 1; down < (cell.rowSpan ?? 1); down++) {
        for (let c = 0; c < across; c++) taken.add(`${r + down}.${column + c}`);
      }
      column += across;
    });
    for (const [c, cell] of own) {
      rowOf.set(cell, row);
      if (exact || sheetPlace(cell)) at.set(`${row}.${c}`, cell);
    }
    lastRow = row;
  });
  return { table, at, rowOf, lastRow };
}

/** The ids of a node's inline codes. */
const codesOf = (node: RenderNode) => new Set(node.runs?.flatMap((r) => r.ph?.id ?? []));

/**
 * Finds the node each picture belongs at. One that begins in another cell of its
 * block's table goes to that cell. In a row that the page leaves out it goes to the
 * row above, and under the last row it goes below the table. One whose code the text
 * does not have goes below the text.
 */
export function placePictures(doc: RenderNode, pictures: ShownPictures): PlacedPictures {
  // A file names its blocks, so one can have the name of something every object has.
  const given = new Map(Object.entries(pictures.at));
  const placed = new Map<RenderNode, NodePictures>();
  const on = (node: RenderNode): NodePictures => {
    const have = placed.get(node) ?? { above: [], inText: [], below: [] };
    placed.set(node, have);
    return have;
  };
  const cellFor = ({ row, column }: PassagePicture, grid?: Grid, cell?: RenderNode) => {
    if (!row || !column || !grid || !cell) return cell;
    if (row > grid.lastRow) return grid.table;
    const { at, rowOf } = grid;
    return at.get(`${row}.${column}`) ?? at.get(`${rowOf.get(cell)}.${column}`) ?? cell;
  };
  const visit = (node: RenderNode, grid?: Grid, cell?: RenderNode) => {
    const own = namedOnce(node.blockId ? given.get(node.blockId) : undefined);
    const codes = own.length > 0 ? codesOf(node) : undefined;
    for (const picture of own) {
      if (picture.at === "above") on(node).above.push(picture);
      else if (picture.code && codes?.has(picture.code)) on(node).inText.push(picture);
      else {
        const begins = cellFor(picture, grid, cell);
        // Below its own text, where its cell holds more than that.
        on(!begins || begins === cell ? node : begins).below.push(picture);
      }
    }
    const inner = node.role === "table" ? gridOf(node) : undefined;
    for (const child of node.children ?? []) {
      if (inner) for (const c of child.children ?? []) visit(c, inner, c);
      else visit(child, grid, cell);
    }
  };
  visit(doc);
  return { first: namedOnce(given.get("")), at: placed };
}

/** The first picture of a slide without text names it for the others. */
function namedOnce(pictures: readonly PassagePicture[] = []): PassagePicture[] {
  return pictures.map(({ slide, ...picture }, i) =>
    slide === undefined || pictures[i - 1]?.slide === slide ? picture : { ...picture, slide },
  );
}
