import type { RenderCell, RenderSheet } from "./renderDoc";

/**
 * One row or one column as it is drawn: a single one, or several blank ones
 * drawn as one.
 */
export interface SheetBand {
  /** The zero-based index of the first row or column in it. */
  from: number;
  count: number;
}

/** What is at one place in a row: a cell, or `span` blank columns. */
export interface SheetPlace {
  span: number;
  cell?: RenderCell;
}

export interface SheetGrid {
  columns: SheetBand[];
  rows: { band: SheetBand; places: SheetPlace[] }[];
}

/** The most columns one cell can cover in HTML. */
const MOST_COLUMNS = 1000;

/** The rows or the columns up to the last used one, with blank stretches folded if asked. */
function bands(used: Iterable<number>, fold: boolean): SheetBand[] {
  const out: SheetBand[] = [];
  let next = 0;
  for (const at of [...new Set(used)].sort((a, b) => a - b)) {
    if (fold && at > next) out.push({ from: next, count: at - next });
    else for (; next < at; next++) out.push({ from: next, count: 1 });
    out.push({ from: at, count: 1 });
    next = at + 1;
  }
  return out;
}

function blanks(span: number): SheetPlace[] {
  const out: SheetPlace[] = [];
  for (let left = span; left > 0; left -= MOST_COLUMNS) {
    out.push({ span: Math.min(left, MOST_COLUMNS) });
  }
  return out;
}

/**
 * The rows and columns a sheet is drawn with.
 *
 * A cell can be at any place, and one at XFD1048576 makes a grid of 17 billion.
 * So the work and the size of the result follow the cells that exist. A sheet
 * whose cells lie close together is drawn in full. In any other, each blank
 * stretch of rows or columns is drawn as one, and says how long it is.
 */
export function sheetGrid(sheet: RenderSheet): SheetGrid {
  const fold = sheet.rows * sheet.cols > 20 * sheet.cells.length + 1000;
  const byRow = new Map<number, RenderCell[]>();
  for (const cell of sheet.cells) {
    const own = byRow.get(cell.row);
    if (own) own.push(cell);
    else byRow.set(cell.row, [cell]);
  }
  const columns = bands(
    sheet.cells.map((c) => c.col),
    fold,
  );
  const indexOf = new Map(columns.map((band, i) => [band.from, i]));

  const rows = bands(byRow.keys(), fold).map((band) => {
    const places: SheetPlace[] = [];
    let drawnTo = 0;
    const blankTo = (end: number) => {
      if (fold) places.push(...blanks(end - drawnTo));
      else for (let i = drawnTo; i < end; i++) places.push({ span: 1 });
    };
    for (const cell of (byRow.get(band.from) ?? []).sort((a, b) => a.col - b.col)) {
      const at = indexOf.get(cell.col)!;
      blankTo(at);
      places.push({ span: 1, cell });
      drawnTo = at + 1;
    }
    blankTo(columns.length);
    return { band, places };
  });
  return { columns, rows };
}
