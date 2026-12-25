// A document as the rows of a list: its texts, its tables in pieces, and what
// is still to be read before them. Which texts are a table and where each stands
// in it is laid out as Bowrain web does (@neokapi/ui-primitives), on the rules
// that core/projection/testdata/table-layout.json tests.
import type { Passage } from "@neokapi/contract-types";
import type { Run } from "@neokapi/kapi-format";
import type {
  RenderLine,
  RenderTableSize,
} from "@neokapi/ui-primitives/components/preview/renderDoc.ts";
import {
  countOf,
  fillAt,
  fillsByRow,
  groupCells,
  tableGrid,
  type TablePlace,
} from "@neokapi/ui-primitives/components/preview/tableGrid.ts";
import {
  passageDoc,
  placePassage,
  signs,
  type PlacedText,
  type PlacedUnit,
} from "@neokapi/ui-primitives/components/passage/place.ts";
import { headsApart } from "@neokapi/ui-primitives/components/passage/tables.ts";
import { isRTLLocale } from "@neokapi/ui-primitives/lib/locale-direction.ts";

/** A text of the document, and what the list says of it. */
export interface UnitText {
  unit: PlacedUnit;
  /** Its key path, where the document reads as keys and their texts. */
  name?: string;
  /** The document hides the text, or all that it heads. */
  hidden: boolean;
  /** Line breaks and spaces in it are only where the file wraps and indents it. */
  flows: boolean;
}

/** One place in a row of a table, from column `from` up to column `to`. */
export interface Cell {
  from: number;
  to: number;
  texts: UnitText[];
  header: boolean;
  /** A merged cell of a row above reaches in here. */
  covered: boolean;
  /** The merged cell goes on in the row below. */
  goesOn: boolean;
  background?: { value: string };
}

/** The rows of a table that are drawn together. */
export interface TablePiece {
  kind: "table";
  id: string;
  /** Names the table: its pieces scroll sideways as one. */
  table: string;
  rows: { row: number; heads: boolean; cells: Cell[] }[];
  /** How long the longest line and the longest word of each column are, in ems. */
  columns: { line: number; word: number }[];
  /** The piece has the first row there is, or the last. */
  opens: boolean;
  ends: boolean;
  rtl: boolean;
  /** The column of the text in focus, where the piece has it. */
  focus?: number;
}

export type DocumentRow =
  | ({ kind: "text"; id: string; focus: boolean; others: boolean } & UnitText)
  | TablePiece
  /** The texts before the ones that follow are not read yet. */
  | { kind: "before"; id: string };

/** The most rows of a table drawn as one, so that a long table is drawn as it is read. */
const PIECE_ROWS = 25;
/** The most cells drawn of a table with no text. A larger one has one column. */
const MOST_BLANK = 1000;
/** The rows around the place whose texts say how wide the columns are. */
const MEASURED_ROWS = 200;

/** How wide the letters of a script written without spaces are, and where it can be broken. */
const IDEOGRAPH =
  /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}\u3000-\u303f\uff00-\uffef]/u;

/** About how wide a letter is drawn, in ems. A list cannot measure what it has not drawn. */
function em(letter: string): number {
  if (IDEOGRAPH.test(letter) || /\p{Extended_Pictographic}/u.test(letter)) return 1;
  if (/\p{M}/u.test(letter)) return 0;
  if (/[mwMW@%]/.test(letter)) return 0.92;
  if (/[iljtfrI .,:;!|'()[\]]/.test(letter)) return 0.36;
  return /[\p{Lu}\p{N}]/u.test(letter) ? 0.7 : 0.59;
}

const longest = (texts: string[]) =>
  Math.max(0, ...texts.map((s) => Array.from(s, em).reduce((sum, width) => sum + width, 0)));

/** The parts of a text that a line does not break. */
const words = (text: string) => text.split(new RegExp(`\\s+|(?=${IDEOGRAPH.source})`, "u"));

/**
 * The cells of each row by column, with the places a merged cell covers in the
 * rows below it. A list draws one row at a time, so no cell is higher than its
 * row.
 */
function cellsOf(
  rows: readonly { row: number; places: TablePlace[] }[],
  textOf: (line: RenderLine) => UnitText,
): TablePiece["rows"] {
  const reaching = new Map<number, { left: number; cell: Cell }>();
  const width = rows[0]?.places.reduce((n, p) => n + p.columnSpan, 0) ?? 0;
  return rows.map(({ row, places }) => {
    const cells: Cell[] = [];
    let next = 0;
    for (let at = 0; at < width;) {
      const above = reaching.get(at);
      if (above) {
        if (--above.left === 0) reaching.delete(at);
        cells.push({ ...above.cell, texts: [], covered: true, goesOn: above.left > 0 });
        at = above.cell.to;
        continue;
      }
      const place = places[next++];
      if (!place) break;
      const texts = place.lines.map(textOf);
      const cell: Cell = {
        from: at,
        to: at + place.columnSpan,
        texts,
        header: place.header,
        covered: false,
        goesOn: place.rowSpan > 1,
        background: place.background ?? texts[0]?.unit.unit.cell?.background,
      };
      if (place.rowSpan > 1) reaching.set(at, { left: place.rowSpan - 1, cell });
      cells.push(cell);
      at = cell.to;
    }
    const named = places.some((p) => p.header);
    return { row, heads: named && places.every((p) => p.header || p.lines.length === 0), cells };
  });
}

function blankRows(size: RenderTableSize): TablePiece["rows"] {
  const height = countOf(size.rows, MOST_BLANK);
  const across = countOf(size.columns, MOST_BLANK);
  const width = height * across > MOST_BLANK ? 1 : across;
  const fills = fillsByRow([{ blanks: size.blanks }]);
  return Array.from({ length: height }, (_, i) => {
    const colors = [...(fills.get(i + 1) ?? [])];
    const cells = Array.from({ length: width }, (_, from) => {
      const background = fillAt(colors, from + 1)?.background;
      const rest = { texts: [], header: false, covered: false, goesOn: false };
      return { from, to: from + 1, ...rest, ...(background ? { background } : {}) };
    });
    return { row: i + 1, heads: false, cells };
  });
}

/** What each column has to be wide enough for. A cell over several columns says nothing. */
function columnsOf(rows: TablePiece["rows"], textIn: (u: PlacedUnit) => string) {
  const width = rows[0]?.cells.at(-1)?.to ?? 0;
  const columns = Array.from({ length: width }, () => ({ line: 0, word: 0 }));
  for (const { cells } of rows) {
    for (const { from, to, texts } of cells) {
      if (to - from > 1) continue;
      for (const { unit, hidden } of texts) {
        const text = textIn(unit);
        // The sign of a hidden text stands before it.
        const sign = hidden ? 1.3 : 0;
        columns[from].line = Math.max(columns[from].line, sign + longest(text.split("\n")));
        columns[from].word = Math.max(columns[from].word, sign + longest(words(text)));
      }
    }
  }
  return columns;
}

/** Which text of a unit the reader has asked for, where it is written. */
export function shownText(u: PlacedUnit) {
  return u.edition ?? u.source;
}

/**
 * The runs of a text as the app draws them. The preview's Run is looser about
 * what may be absent than the format's, and both name the same runs.
 */
export function runsOf(text: PlacedText): readonly Run[] {
  return text.runs as readonly Run[];
}

/**
 * The rows of a list that shows the document. `starts` names the units each
 * page read begins with. A piece of a table begins there too, so the pieces on
 * the screen stay as they are when the page above them arrives.
 */
export function documentRows(passage: Passage, starts: ReadonlySet<string>): DocumentRow[] {
  const units = placePassage(passage);
  const byId = new Map(units.map((u) => [u.id, u]));
  const { paragraphs, lines } = passageDoc(passage, units, "edition");
  const { hidden, others } = signs(units, passage);
  const textOf = ({ id, key, preserveWhitespace }: RenderLine): UnitText => {
    const unit = byId.get(id)!;
    return {
      unit,
      ...(key ? { name: key } : {}),
      hidden: hidden.has(id),
      // The line breaks of a string in a catalog are part of it.
      flows: !preserveWhitespace && unit.unit.role !== "text",
    };
  };

  const rows: DocumentRow[] = [];
  const before = { kind: "before", id: "before" } as const;
  // A table that begins further up has its headings here, and the rows between
  // them and the first row here are what is still to be read.
  const apart = headsApart(passage.units);
  if (passage.before && apart === undefined) rows.push(before);

  const pushTable = (id: string, all: TablePiece["rows"], rtl: boolean) => {
    const inFocus = (cell: Cell) => cell.texts.some((text) => text.unit.focus);
    const at = all.findIndex((r) => r.cells.some(inFocus));
    const first = Math.max(0, at - MEASURED_ROWS / 2);
    const columns = columnsOf(all.slice(first, first + MEASURED_ROWS), (u) => shownText(u).text);
    let between = id === apart && passage.before !== undefined;
    for (let from = 0; from < all.length;) {
      let to = from + 1;
      const broken = (i: number) =>
        i - from >= PIECE_ROWS ||
        // The list opens at a row, so the text in focus is in the first of a piece.
        all[i].cells.some((c) => inFocus(c) || c.texts.some((text) => starts.has(text.unit.id))) ||
        (between && all[i - 1].heads && !all[i].heads);
      while (to < all.length && !broken(to)) to++;
      const piece = all.slice(from, to);
      const focus = piece[0].cells.find(inFocus)?.from;
      rows.push({
        kind: "table",
        id: `${id}:${piece[0].row}`,
        table: id,
        rows: piece,
        columns,
        opens: from === 0 || rows.at(-1) === before,
        ends: to === all.length,
        rtl,
        ...(focus === undefined ? {} : { focus }),
      });
      if (between && piece.at(-1)?.heads) {
        rows.push(before);
        between = false;
      }
      from = to;
    }
  };

  const text = (line: RenderLine) => {
    const said = textOf(line);
    rows.push({
      kind: "text",
      id: line.id,
      focus: said.unit.focus,
      others: others === line.id,
      ...said,
    });
  };
  for (const piece of groupCells(paragraphs ?? lines ?? [])) {
    switch (piece.kind) {
      case "line":
        text(piece.line);
        break;
      case "cells":
        piece.cells.forEach(text);
        break;
      case "blank":
        pushTable(piece.id, blankRows(piece.size), false);
        break;
      case "table": {
        const [first] = piece.cells;
        // The rows between the headings of a table and a row further down are
        // not empty: they are still to be read.
        const grid = tableGrid(piece.cells, () => first.cell?.table === apart);
        const rtl = isRTLLocale(first.sourceLocale);
        pushTable(first.cell?.table ?? first.id, cellsOf(grid, textOf), rtl);
      }
    }
  }
  return rows;
}

/** The row a list opens at: the text in focus, or the piece of its table. */
export function focusRow(rows: readonly DocumentRow[]): number {
  return rows.findIndex((r) =>
    r.kind === "text" ? r.focus : r.kind === "table" && r.focus !== undefined,
  );
}
