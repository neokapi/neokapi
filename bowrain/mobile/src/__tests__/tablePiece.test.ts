import { columnWidths, openAt } from "../components/passage/TablePiece";
import type { TablePiece } from "../lib/passageRows";

const column = (line: number, word = line) => ({ line, word });

/** A table of columns with a text in focus. */
function piece(widths: number, focus: number | undefined, rtl = false): TablePiece {
  const cells = Array.from({ length: widths }, (_, from) => ({
    from,
    to: from + 1,
    texts: [],
    header: false,
    covered: false,
    goesOn: false,
  }));
  const rows = [{ row: 1, heads: false, cells }];
  const columns = cells.map(() => column(1));
  const rest = { opens: true, ends: true, rtl, ...(focus === undefined ? {} : { focus }) };
  return { kind: "table", id: "t:1", table: "t", rows, columns, ...rest };
}

describe("the widths of a table's columns", () => {
  it("fill the screen in a small table, each by its text", () => {
    const [short, long] = columnWidths([column(3), column(12)], 400, 1);
    expect(short + long).toBeCloseTo(400);
    expect(long).toBeGreaterThan(short);
  });
  it("wrap a long text, and never a word", () => {
    const [prose, word] = columnWidths([column(80, 6), column(18), column(18), column(18)], 300, 1);
    expect(prose).toBe(220);
    expect(word).toBeGreaterThan(18 * 14);
  });
  it("grow with the size of the reader's text", () => {
    const at = (scale: number) => columnWidths(Array(6).fill(column(8)), 300, scale)[0];
    expect(at(2)).toBeGreaterThan(at(1) * 1.7);
  });
});

describe("where a table opens", () => {
  const widths = [80, 120, 120, 120, 120];
  it("shows the text in focus beside the column that stays", () => {
    expect(openAt(piece(5, 1), widths, 370)).toBe(0);
    const x = openAt(piece(5, 3), widths, 370);
    expect(x).toBeGreaterThan(0);
    // The cell is at 320, and ends before the screen does.
    expect(320 - x).toBeGreaterThanOrEqual(80);
    expect(440 - x).toBeLessThanOrEqual(370);
    expect(openAt(piece(5, 4), widths, 370)).toBe(560 - 370);
  });
  it("begins at the right in a language read from there", () => {
    expect(openAt(piece(5, undefined, true), widths, 370)).toBe(560 - 370);
    expect(openAt(piece(5, undefined), widths, 370)).toBe(0);
    // The second column is second from the right there, and the last one at the left.
    const x = openAt(piece(5, 1, true), widths, 370);
    expect(360 - x).toBeGreaterThanOrEqual(0);
    expect(480 - x).toBeLessThanOrEqual(370);
    expect(openAt(piece(5, 4, true), widths, 370)).toBe(0);
  });
  it("never opens with the text under the column that stays", () => {
    // The cell and the column that stays fill the screen between them.
    expect(openAt(piece(5, 2), [150, 200, 220, 120, 120], 370)).toBe(200);
  });
});
