import type { Passage } from "@neokapi/contract-types";

import { joinPages } from "../lib/passage";
import {
  documentRows,
  focusRow,
  shownText,
  type DocumentRow,
  type TablePiece,
} from "../lib/passageRows";
import { cellOf, passageOf, say, unitOf } from "./passages";

const rowsOf = (passage: Passage, starts: string[] = []) => documentRows(passage, new Set(starts));
const pieces = (rows: DocumentRow[]) => rows.filter((r): r is TablePiece => r.kind === "table");

/** What a row reads, cell by cell: its columns, its words, and what reaches in. */
const read = ({ cells }: TablePiece["rows"][number]) =>
  cells.map((c) =>
    [
      c.to - c.from > 1 ? `${c.from}-${c.to - 1}` : `${c.from}`,
      c.covered ? "covered" : c.texts.map((x) => shownText(x.unit).text).join("/"),
    ].join(":"),
  );

describe("the rows of a document", () => {
  it("draws each text by its own role, so a first paragraph is no heading", () => {
    const rows = rowsOf(
      passageOf([unitOf("p", "Pay here."), unitOf("h", "Costs", { role: "heading", level: 2 })]),
    );
    expect(rows.map((r) => (r.kind === "text" ? r.unit.unit.role : r.kind))).toEqual([
      "paragraph",
      "heading",
    ]);
  });

  it("keeps a cell in its column when the row has blanks", () => {
    const [table] = pieces(
      rowsOf(
        passageOf([
          cellOf("a", "Day", { row: 1, column: 1, columns: 4, header: true }),
          cellOf("b", "Who", { row: 1, column: 3, columns: 4, header: true }),
          cellOf("c", "Rita", { row: 2, column: 3, columns: 4 }),
        ]),
      ),
    );
    expect(table.rows.map(read)).toEqual([
      ["0:Day", "1:", "2:Who", "3:"],
      ["0:", "1:", "2:Rita", "3:"],
    ]);
    expect(table.rows.map((r) => r.heads)).toEqual([true, false]);
  });

  it("shows where a merged cell reaches, across and down", () => {
    const [table] = pieces(
      rowsOf(
        passageOf([
          cellOf("a", "Week 1", { row: 1, column: 1, row_span: 3, columns: 3 }),
          cellOf("b", "Morning", { row: 1, column: 2, column_span: 2, columns: 3 }),
          cellOf("c", "Dana", { row: 2, column: 2, columns: 3 }),
          cellOf("d", "Olaf", { row: 3, column: 3, columns: 3 }),
        ]),
      ),
    );
    expect(table.rows.map(read)).toEqual([
      ["0:Week 1", "1-2:Morning"],
      ["0:covered", "1:Dana", "2:"],
      ["0:covered", "1:", "2:Olaf"],
    ]);
    expect(table.rows.map((r) => r.cells[0].goesOn)).toEqual([true, true, false]);
  });

  it("opens a long table at the row of the place, and keeps the pieces when more arrive", () => {
    const rowOf = (row: number) => [
      cellOf(`n${row}`, `Berth ${row}`, { row, column: 1, columns: 2 }),
      cellOf(`w${row}`, "free", { row, column: 2, columns: 2 }),
    ];
    const some = (from: number, to: number) =>
      Array.from({ length: to - from }, (_, i) => rowOf(from + i)).flat();
    const place = { ref: { doc: "doc", block: "w70" } };
    const firstPage = passageOf(some(60, 110), { ...place, before: "b", after: "a" });
    const first = rowsOf(firstPage, ["n60"]);
    expect(first[0]).toMatchObject({ kind: "before" });
    const at = first[focusRow(first)] as TablePiece;
    expect(at.rows[0].row).toBe(70);
    expect(at.focus).toBe(1);
    const spans = (rows: DocumentRow[]) => pieces(rows).map((p) => [p.id, p.rows.length]);
    expect(spans(first)).toEqual([
      ["t:60", 10],
      ["t:70", 25],
      ["t:95", 15],
    ]);

    const more = joinPages([
      { passage: passageOf(some(13, 60), { before: "b2" }) },
      { passage: firstPage },
    ])!;
    expect(more.ref.block).toBe("w70");
    expect(more.before).toBe("b2");
    const after = rowsOf(more, ["n13", "n60"]);
    expect(spans(after).slice(-3)).toEqual(spans(first));
    expect(spans(after)).toHaveLength(5);
  });

  it("asks for the rows between a table's headings and the first one that is read", () => {
    const rows = rowsOf(
      passageOf(
        [
          cellOf("h", "Berth", { row: 1, column: 1, columns: 1, header: true, first: true }),
          cellOf("x", "Berth 50", { row: 50, column: 1, columns: 1 }),
        ],
        { before: "b" },
      ),
    );
    expect(rows.map((r) => r.kind)).toEqual(["table", "before", "table"]);
  });

  it("draws a table with no text, and says a hidden row once", () => {
    const rows = rowsOf(
      passageOf([
        unitOf("p", "Before", { tables_after: [{ rows: 2, columns: 3 }] }),
        unitOf("q", "Hidden one", { hidden: true }),
        unitOf("r", "Hidden two", { hidden: true }),
      ]),
    );
    expect(pieces(rows)[0].rows.map(read)).toEqual([
      ["0:", "1:", "2:"],
      ["0:", "1:", "2:"],
    ]);
    expect(rows.flatMap((r) => (r.kind === "text" ? [r.hidden] : []))).toEqual([
      false,
      true,
      false,
    ]);
  });

  it("turns a table around in a language read from right to left", () => {
    const passage = (language: string) =>
      passageOf([cellOf("a", "x", { row: 1, column: 1 })], {
        document: { doc: "doc", title: "doc", language },
      });
    expect(pieces(rowsOf(passage("ar")))[0].rtl).toBe(true);
    expect(pieces(rowsOf(passage("nb")))[0].rtl).toBe(false);
  });

  it("measures a column by the text that is shown", () => {
    const [table] = pieces(
      rowsOf(
        passageOf(
          [cellOf("a", "Sea", { row: 1, column: 1 }, { edition: say("Havneforvaltning nå") })],
          { ref: { doc: "doc", edition: "nb" } },
        ),
      ),
    );
    const [{ line, word }] = table.columns;
    expect(line).toBeGreaterThan(word);
    expect(line).toBeLessThan(19);
    // A language written without spaces can be broken after any letter.
    const [han] = pieces(rowsOf(passageOf([cellOf("a", "海の天気", { row: 1, column: 1 })])));
    expect(han.columns).toEqual([{ line: 4, word: 1 }]);
  });

  it("leaves a cell over several columns out of the measure, and the sign of a hidden one in", () => {
    const [table] = pieces(
      rowsOf(
        passageOf([
          cellOf("t", "The rota of the whole harbour", { row: 1, column: 1, column_span: 2 }),
          cellOf("a", "海", { row: 2, column: 1 }),
          cellOf("b", "海", { row: 2, column: 2 }, { hidden: true }),
        ]),
      ),
    );
    const [open, hidden] = table.columns;
    expect(open.line).toBe(1);
    expect(hidden.line).toBeGreaterThan(open.line);
  });
});
