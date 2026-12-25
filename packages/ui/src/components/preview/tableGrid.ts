// Which lines of a document are a table, and where each stands in it. It holds
// nothing of a browser, so the phone lays a table out with it too.

import type { BlankFill } from "@neokapi/contract-types";
import { groundOf } from "@neokapi/kapi-format";
import type { RenderLine, RenderTableSize } from "./renderDoc";

/** What a document draws in one piece: a line, a table, or cells with no place. */
export type DocPiece =
  | { kind: "line"; line: RenderLine; index: number }
  | { kind: "blank"; id: string; size: RenderTableSize }
  | { kind: "table" | "cells"; cells: RenderLine[] };

/**
 * Gathers the lines that follow one another in one table. A line belongs to a
 * table by its place in it, whatever its role: a list item inside a cell is
 * still a list item. Cells whose place is not known stay together as a list.
 */
export function groupCells(lines: readonly RenderLine[]): DocPiece[] {
  const out: DocPiece[] = [];
  const blanks = (line: RenderLine, side: "before" | "after") => {
    const sizes = side === "before" ? line.tablesBefore : line.tablesAfter;
    sizes?.forEach((size, i) => out.push({ kind: "blank", id: `${line.id}.${side}.${i}`, size }));
  };
  lines.forEach((line, index) => {
    blanks(line, "before");
    if (!line.cell && line.role !== "cell") {
      out.push({ kind: "line", line, index });
    } else {
      const kind = line.cell ? "table" : "cells";
      const last = out[out.length - 1];
      if (last && last.kind === kind && last.cells[0].cell?.table === line.cell?.table) {
        last.cells.push(line);
      } else {
        out.push({ kind, cells: [line] });
      }
    }
    blanks(line, "after");
  });
  return out;
}

/** One place in a table row: what is in the cell, or nothing in a blank one. */
export interface TablePlace {
  column: number;
  /** The lines in the cell. A cell can hold several, one under the other. */
  lines: RenderLine[];
  header: boolean;
  /** How many of the rows drawn the cell covers. */
  rowSpan: number;
  columnSpan: number;
  /** The colour of the cell in the document. */
  background?: { value: string };
}

/** The most columns and rows a cell can cover in HTML. */
export const MOST_COLUMNS = 1000;
const MOST_ROWS = 65534;

/** A position or a span as a document gives it, and 1 where it gives no such number. */
export function countOf(n: number | undefined, most = Number.MAX_SAFE_INTEGER): number {
  return n !== undefined && Number.isSafeInteger(n) && n >= 1 ? Math.min(n, most) : 1;
}

/** The colour of empty cells side by side in a row. */
interface Fill {
  column: number;
  /** The column where the colour no longer reaches. */
  end: number;
  background: { value: string };
}

/** The colours of the empty cells of a table, by row and from left to right. */
export function fillsByRow(
  places: readonly { blanks?: readonly BlankFill[] }[],
): Map<number, Fill[]> {
  const byRow = new Map<number, Fill[]>();
  for (const { blanks } of places) {
    for (const { row, column, columns, background } of blanks ?? []) {
      if (countOf(row) !== row || countOf(column) !== column || !groundOf(background)) continue;
      const fill = { column, end: column + countOf(columns, MOST_COLUMNS), background };
      const at = byRow.get(row);
      if (at) at.push(fill);
      else byRow.set(row, [fill]);
    }
  }
  for (const fills of byRow.values()) fills.sort((a, b) => a.column - b.column);
  return byRow;
}

/**
 * The colour of the empty cell in a column. The caller goes through the columns
 * from left to right, and the fills it has passed are taken off the list.
 */
export function fillAt(fills: Fill[], column: number): Fill | undefined {
  while (fills.length > 0 && fills[0].end <= column) fills.shift();
  return fills[0] !== undefined && fills[0].column <= column ? fills[0] : undefined;
}

/** A cell while its table is laid out. */
interface GridCell {
  column: number;
  /** The column and the row where the cell no longer reaches. */
  end: number;
  until: number;
  lines: RenderLine[];
  header: boolean;
  background?: { value: string };
  /** Where the cell is drawn, from its first row on. */
  place?: TablePlace;
}

/**
 * The rows of a table from the places its lines name, with a blank wherever a
 * row has no cell and no cell above or beside it reaches in.
 *
 * A table that states its columns gets every one of them, and the rows with no
 * text between the rows here, above the line it begins with, and below its last
 * one. `heldBack` says that the rows between two rows are not empty: the view
 * leaves them out. Any other table, such as a worksheet, has the columns where a
 * cell starts or ends, and the rows that hold a cell.
 *
 * The numbers come from a document, which can claim anything, so the work and
 * the size of the result follow the cells that exist. A cell reaches no further
 * than the next cell, so a false span never hides one, and into no more rows once
 * the table has far more covered places than cells.
 *
 * `layOut` in core/projection does the same for a document converted or opened
 * from a file. Both are tested on core/projection/testdata/table-layout.json.
 */
export function tableGrid(
  lines: readonly RenderLine[],
  heldBack?: (above: RenderLine[], below: RenderLine[]) => boolean,
): { row: number; places: TablePlace[] }[] {
  const byRow = new Map<number, Map<number, GridCell>>();
  let lastStart = 1;
  let stated = 0;
  let begins = false;
  let lastRow = 1;
  for (const line of lines) {
    if (!line.cell) continue;
    const row = countOf(line.cell.row);
    const column = countOf(line.cell.column);
    lastStart = Math.max(lastStart, column);
    lastRow = Math.max(lastRow, row, countOf(line.cell.rows));
    begins ||= line.cell.first ?? false;
    const columnCount = countOf(line.cell.columns);
    if (line.cell.columns !== undefined && columnCount <= MOST_COLUMNS) {
      stated = Math.max(stated, columnCount);
    }
    const at = byRow.get(row) ?? new Map<number, GridCell>();
    byRow.set(row, at);
    const cell = at.get(column);
    if (cell) {
      cell.lines.push(line);
      cell.background ??= line.cell.background;
    } else
      at.set(column, {
        column,
        end: column + countOf(line.cell.columnSpan, MOST_COLUMNS),
        until: row + countOf(line.cell.rowSpan, MOST_ROWS),
        lines: [line],
        header: line.cell.header ?? false,
        background: line.cell.background,
      });
  }
  const filled = [...byRow.entries()]
    .sort(([a], [b]) => a - b)
    .map(([row, at]) => ({ row, own: [...at.values()].sort((a, b) => a.column - b.column) }));

  // How many blanks a table may have beside its cells, and how many places of
  // the rows below its merged cells may cover.
  const most = 20 * lines.length + 1000;
  const rows: { row: number; own: GridCell[] }[] = [];
  let budget = most;
  const blankRows = (from: number, to: number) => {
    if (stated === 0 || to - from > budget) return;
    budget -= Math.max(to - from, 0);
    for (let row = from; row < to; row++) rows.push({ row, own: [] });
  };
  const linesOf = (own: readonly GridCell[]) => own.flatMap((cell) => cell.lines);
  for (const [i, at] of filled.entries()) {
    const above = filled[i - 1];
    if (above) {
      const apart = at.row - above.row > 1 && heldBack?.(linesOf(above.own), linesOf(at.own));
      if (!apart) blankRows(above.row + 1, at.row);
    } else if (begins) {
      blankRows(1, at.row);
    }
    rows.push(at);
  }
  blankRows((filled[filled.length - 1]?.row ?? lastRow) + 1, lastRow + 1);

  // A table that states its columns ends there, or where its last cell starts.
  const end = Math.max(stated, lastStart) + 1;
  const edges = new Set<number>(stated > 0 ? [1, end] : []);
  for (const { own } of filled) {
    for (const [i, cell] of own.entries()) {
      cell.end = Math.min(cell.end, own[i + 1]?.column ?? end);
      edges.add(cell.column).add(cell.end);
    }
  }
  // Cells scattered over a large grid leave far more blanks than there are
  // cells. The blanks beside one another are then drawn as one.
  const wide = stated > 0 && (end - 1) * rows.length > most;
  const fills = fillsByRow(lines.flatMap((line) => line.cell ?? []));
  if (stated > 0 && !wide) {
    for (let column = 1; column < end; column++) edges.add(column);
  } else {
    for (const { row } of rows) {
      for (const fill of fills.get(row) ?? []) {
        if (fill.column < end) edges.add(fill.column).add(Math.min(fill.end, end));
      }
    }
  }
  const columns = [...edges].sort((a, b) => a - b);
  const indexOf = new Map(columns.map((column, i) => [column, i]));
  const width = columns.length - 1;
  const sparse = wide || width * rows.length > most;

  let reaching: GridCell[] = [];
  let covered = 0;
  return rows.map(({ row, own }) => {
    const places: TablePlace[] = [];
    const colors = fills.get(row) ?? [];
    const blanks = (from: number, to: number) => {
      for (let i = from; i < to;) {
        const fill = fillAt(colors, columns[i]);
        // The blanks drawn as one end where the colour changes.
        const change = fill ? fill.end : (colors[0]?.column ?? end);
        const step = sparse ? Math.min(indexOf.get(Math.min(change, end)) ?? to, to) - i : 1;
        places.push({
          column: columns[i],
          lines: [],
          header: false,
          rowSpan: 1,
          columnSpan: step,
          ...(fill ? { background: fill.background } : {}),
        });
        i += step;
      }
    };

    // What reaches in from above, up to the first row with a cell in its way.
    let next = 0;
    const fromAbove = reaching.filter((cell) => {
      while (next < own.length && own[next].column < cell.column) next++;
      return cell.until > row && !(next < own.length && own[next].column < cell.end);
    });
    const across = [...fromAbove, ...own].sort((a, b) => a.column - b.column);

    let drawnTo = 0;
    for (const [i, cell] of across.entries()) {
      const start = indexOf.get(cell.column)!;
      blanks(drawnTo, start);
      if (cell.place) {
        cell.place.rowSpan++;
      } else {
        cell.end = Math.min(cell.end, across[i + 1]?.column ?? cell.end);
        cell.place = {
          column: cell.column,
          lines: cell.lines,
          header: cell.header,
          rowSpan: 1,
          columnSpan: indexOf.get(cell.end)! - start,
          ...(cell.background ? { background: cell.background } : {}),
        };
        places.push(cell.place);
      }
      drawnTo = indexOf.get(cell.end)!;
    }
    blanks(drawnTo, width);
    for (const cell of fromAbove) covered += cell.end - cell.column;
    reaching = covered > most ? [] : across;
    return { row, places };
  });
}
