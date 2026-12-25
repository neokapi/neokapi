// The model behind PassageView: where a mark sits, what a long container
// opens with, how a table is laid out, and how a passage grows.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vite-plus/test";
import type { Passage } from "@neokapi/contract-types";
import { addTableHeads, growPassage, tablesWithoutHeads } from "../components/passage";
import {
  nearPlace,
  passageDoc,
  placePassage,
  runForms,
  textPieces,
} from "../components/passage/place";
import { headRows, headsApart } from "../components/passage/tables";
import { asksForSomething, wordingToShow } from "../components/passage/marks";
import { missingViews } from "../components/passage/words";
import { groupCells, tableGrid } from "../components/preview/tableGrid";
import type { RenderLine } from "../components/preview/renderDoc";
import type { Run } from "../components/preview/types";
import {
  absent,
  bold,
  catalog,
  component,
  documentPage,
  guide,
  longTable,
  mark,
  passage,
  stacked,
  tableStart,
  tableWindow,
  text,
  unit,
  variable,
  wordsAt,
} from "../stories/preview/passages";

const TWICE = "An alert is short. Send an alert now.";

describe("placePassage", () => {
  it("puts a mark on the occurrence its span names, not on the first one", () => {
    const [placed] = placePassage(
      passage({
        units: [unit("p1", "paragraph", TWICE)],
        marks: [mark("term", "p1", "alert", { span: wordsAt(TWICE, "alert", 2) })],
        words: { found: true, span: wordsAt(TWICE, "alert", 2), count: 2 },
      }),
    );
    const second = TWICE.lastIndexOf("alert");
    expect(placed.source.marks.map((m) => [m.start, m.end])).toEqual([[second, second + 5]]);
    expect(placed.source.words).toEqual({ start: second, end: second + 5 });
  });

  it("counts characters as the engine does, past an emoji and across codes", () => {
    const runs: Run[] = [{ text: "🔔 Send " }, ...bold("1", "an alert"), { text: " now" }];
    const [placed] = placePassage(
      passage({
        units: [unit("p1", "paragraph", runs)],
        marks: [mark("term", "p1", "alert", { span: wordsAt(runs, "alert now") })],
      }),
    );
    const { text: read, marks } = placed.source;
    expect(read.slice(marks[0].start, marks[0].end)).toBe("alert now");
  });

  it("puts a mark on an inline code, which has no text of its own", () => {
    const runs: Run[] = [{ text: "Alert " }, variable("7", "name")];
    const [placed] = placePassage(
      passage({
        units: [unit("p1", "paragraph", runs)],
        marks: [mark("finding", "p1", "Wrong name", { span: { kind: "run", runId: "7" } })],
      }),
    );
    expect(placed.source.marks).toMatchObject([{ code: "7", start: 6, end: 6 }]);
    expect(placed.source.whole).toEqual([]);
  });

  it("keeps a mark whose span the text does not hold, as one about the whole of it", () => {
    const [placed] = placePassage(
      passage({
        units: [unit("p1", "paragraph", "An alert.")],
        marks: [
          mark("finding", "p1", "Lost", { span: { kind: "run", runId: "gone" } }),
          mark("note", "p1", "About it all"),
        ],
      }),
    );
    expect(placed.source.marks).toEqual([]);
    expect(placed.source.whole.map((m) => m.title)).toEqual(["Lost", "About it all"]);
  });

  it("keeps an edition's marks apart from the original's", () => {
    const [placed] = placePassage(
      passage({
        ref: { doc: "docs/guide/alerts.md", block: "p1", edition: "nb" },
        units: [unit("p1", "paragraph", "An alert", { edition: text("Et varsel") })],
        marks: [
          mark("term", "p1", "in English", { span: wordsAt("An alert", "alert") }),
          mark("term", "p1", "in Norwegian", {
            edition: "nb",
            span: wordsAt("Et varsel", "varsel"),
          }),
        ],
      }),
    );
    expect(placed.source.marks.map((m) => m.mark.title)).toEqual(["in English"]);
    expect(placed.edition?.marks.map((m) => m.mark.title)).toEqual(["in Norwegian"]);
  });

  it("says a text is missing in an edition, unless it is the same in every language", () => {
    const placed = placePassage(
      passage({
        ref: { doc: "docs/guide/alerts.md", block: "p1", edition: "nb" },
        units: [
          unit("p1", "paragraph", "An alert", { edition: absent }),
          unit("c1", "code", "notify", { fixed: true }),
        ],
      }),
    );
    expect(placed.map((u) => [u.missing, u.edition])).toEqual([
      [true, undefined],
      [false, undefined],
    ]);
  });
});

describe("textPieces", () => {
  it("loses no character and no mark where several marks overlap", () => {
    const placed = placePassage(stacked).find((u) => u.focus)!.source;
    const pieces = textPieces(placed);
    expect(pieces.map((p) => p.text).join("")).toBe(placed.text);
    const both = pieces.find((p) => p.text === "alert")!;
    expect(both.marks.map((m) => m.mark.kind).sort()).toEqual(["finding", "term"]);
    // Each has a line of its own, and keeps it for as long as it runs.
    expect(new Set(both.marks.map((m) => m.lane)).size).toBe(2);
    const lanes = pieces.flatMap((p) => p.marks.filter((m) => m.mark.kind === "finding"));
    expect(new Set(lanes.map((m) => m.lane)).size).toBe(1);
  });
});

describe("runForms", () => {
  it("gathers every form of a plural and of a select", () => {
    const forms = runForms([
      { text: "You have " },
      {
        plural: {
          pivot: "count",
          forms: { one: [{ text: "one alert" }], other: [{ text: "alerts" }] },
        },
      } as Run,
      {
        select: { pivot: "kind", cases: { a: [{ text: "A" }], other: [{ text: "B" }] } },
      } as Run,
    ]);
    expect(forms.map((f) => [f.pivot, f.forms.map((x) => x.form)])).toEqual([
      ["count", ["one", "other"]],
      ["kind", ["a", "other"]],
    ]);
  });
});

describe("nearPlace", () => {
  const lines = (n: number, at: number) =>
    placePassage(
      passage({
        ref: { doc: "docs/guide/alerts.md", block: `p${at}` },
        units: [
          unit("h", "heading", "Alerts"),
          ...Array.from({ length: n }, (_, i) => unit(`p${i + 1}`, "paragraph", `Line ${i + 1}`)),
        ],
      }),
    );
  const places = (near: { units: { id: string }[] }) => near.units.map((u) => u.id);

  it("opens a long section on its place, under its heading", () => {
    const near = nearPlace(lines(40, 20));
    expect(places(near)).toEqual(["h", ...Array.from({ length: 12 }, (_, i) => `p${17 + i}`)]);
    expect(near.gaps).toEqual([
      { id: "before:h", side: "before", after: "h", count: 16 },
      { id: "after:p28", side: "after", after: "p28", count: 12 },
    ]);
  });

  it("shows the lines of the gap that is asked for, and leaves the other", () => {
    const near = nearPlace(lines(40, 20), new Set(["before:h"]));
    expect(places(near).slice(0, 4)).toEqual(["h", "p1", "p2", "p3"]);
    expect(near.gaps.map((g) => g.id)).toEqual(["after:p28"]);
    expect(nearPlace(lines(40, 20), new Set(["before:h", "after:p28"])).units).toHaveLength(41);
  });

  it("leaves a short section alone, and never offers to show a line or two", () => {
    expect(nearPlace(lines(8, 4)).gaps).toEqual([]);
  });

  it("cuts a table below its headings, and counts a row as one line", () => {
    const near = nearPlace(placePassage(longTable));
    const rows = [...new Set(near.units.flatMap((u) => (u.unit.cell ? [u.unit.cell.row] : [])))];
    expect(rows).toEqual([1, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20]);
    const lastHeading = longTable.units.filter((u) => u.cell?.row === 1).pop()!.ref.block;
    expect(near.gaps[0]).toMatchObject({ side: "before", after: lastHeading, count: 7 });
  });

  it("does not keep a row for a heading cell that names only its own row", () => {
    const row = (n: number) => [
      unit(`r${n}`, "cell", `Row ${n}`, { cell: { table: "t", row: n, column: 1, header: true } }),
      unit(`c${n}`, "cell", "Value", { cell: { table: "t", row: n, column: 2 } }),
    ];
    const units = Array.from({ length: 20 }, (_, i) => row(i + 1)).flat();
    expect(headRows(units, "t").size).toBe(0);
    const near = nearPlace(
      placePassage(passage({ ref: { doc: "docs/guide/alerts.md", block: "c15" }, units })),
    );
    expect(near.gaps[0]).toEqual({ id: "before:", side: "before", count: 11 });
  });
});

describe("the headings of a table shown from the middle", () => {
  const rows = (p: Passage) => [...new Set(p.units.flatMap((u) => (u.cell ? [u.cell.row] : [])))];

  it("says where to ask for them, and nothing for a table shown from its start", () => {
    const table = tableWindow.units[0].cell!.table;
    expect(tablesWithoutHeads(tableWindow)).toEqual([
      { doc: tableWindow.document.doc, block: table },
    ]);
    expect(tablesWithoutHeads(longTable)).toEqual([]);
  });

  it("takes the heading row from the answer, and none of the rows beneath it", () => {
    const whole = addTableHeads(tableWindow, tableStart);
    expect(rows(whole)).toEqual([1, 9, 10, 11, 12, 13, 14]);
    expect(headsApart(whole.units)).toBe(tableWindow.units[0].cell!.table);
    expect(whole.before).toBe(tableWindow.before);
  });

  it("changes nothing when the table has no heading row", () => {
    const plain = { ...tableStart, units: tableStart.units.slice(5) };
    expect(addTableHeads(tableWindow, plain)).toBe(tableWindow);
  });

  it("puts the rows between in their order when the passage grows", () => {
    const whole = growPassage(addTableHeads(tableWindow, tableStart), longTable, "before");
    expect(rows(whole)).toEqual(Array.from({ length: 25 }, (_, i) => i + 1));
    expect(headsApart(whole.units)).toBeUndefined();
  });
});

describe("what a reader is told", () => {
  it("says a proposed wording once", () => {
    const say = (title: string, suggestion: string) =>
      wordingToShow(mark("finding", "p1", title, { suggestion }));
    expect(say("Say alert, not alarm", "alert")).toBeUndefined();
    expect(say("alert: varsel", "Varsel")).toBeUndefined();
    expect(say("Say alerting, not alarming", "alert")).toBe("alert");
    expect(say("One courtesy word is enough", "Please")).toBe("Please");
    expect(say("Use C++ here", "C++")).toBeUndefined();
  });

  it("asks for nothing where a term is used as its rule asks", () => {
    const term = (state: string, fails = false) =>
      asksForSomething(mark("term", "p1", "alert", { state, fails }));
    expect(["used", "missed", "wanted", "avoid"].map((s) => term(s))).toEqual([
      false,
      true,
      true,
      true,
    ]);
    expect(asksForSomething(mark("finding", "p1", "Too long"))).toBe(true);
  });

  it("names only the better views this kind of text has and the reader does not", () => {
    const missing = (p: Passage, shown: "laid_out" | "neighbours") =>
      missingViews(p, shown).map((m) => m.step.rung);
    // A guide is published as a page, and has no running component to miss.
    expect(missing(guide, "laid_out")).toEqual(["rendered"]);
    // A component's strings are read in the app. No page publishes them.
    expect(missing(component, "laid_out")).toEqual(["live"]);
    expect(missing(catalog, "neighbours")).toEqual(["live"]);
    const strings = catalog.ladder.map((s) =>
      s.rung === "live" ? { ...s, why: "no_component" as const } : s,
    );
    expect(missing({ ...catalog, ladder: strings }, "neighbours")).toEqual([]);
  });

  it("tells a page nobody kept from a format that publishes none", () => {
    const why = (code: "no_copy" | "no_table" | "no_rendering") =>
      missingViews(
        {
          ...guide,
          ladder: guide.ladder.map((s) => (s.rung === "rendered" ? { ...s, why: code } : s)),
        },
        "laid_out",
      ).map((m) => m.why);
    expect(why("no_copy")).toEqual(["There is no copy of the published page here."]);
    expect(why("no_table")).toEqual([
      "The copy of the published page here leaves out how the table is laid out.",
    ]);
    expect(why("no_rendering")).toEqual([]);
  });
});

describe("the table a passage's cells describe", () => {
  const cell = (id: string, row: number, column: number, over = {}): RenderLine =>
    ({ id, text: id, role: "cell", cell: { table: "t", row, column, ...over } }) as RenderLine;
  // A document can claim any number, and a reader who opens it must not wait.
  const size = (lines: RenderLine[]) => tableGrid(lines).reduce((n, r) => n + r.places.length, 0);

  // layOut in core/projection draws the same cases from the same file, so a
  // document looks the same wherever it is opened.
  interface LayoutCase {
    name: string;
    columns: number;
    rows: number;
    cells: { row: number; column: number; text: string; colSpan?: number; rowSpan?: number }[];
    blanks?: { row: number; column: number; columns?: number; background: string }[];
    drawn: (string | { text: string; colSpan?: number; rowSpan?: number; background?: string })[][];
  }
  const layouts: LayoutCase[] = JSON.parse(
    readFileSync(
      join(import.meta.dirname, "../../../../core/projection/testdata/table-layout.json"),
      "utf8",
    ),
  ).cases;

  it.each(layouts.filter((c) => c.cells.length > 0))("draws $name", (c) => {
    const lines = c.cells.map((at, i) =>
      cell(at.text, at.row, at.column, {
        ...(at.colSpan ? { columnSpan: at.colSpan } : {}),
        ...(at.rowSpan ? { rowSpan: at.rowSpan } : {}),
        ...(c.columns ? { columns: c.columns } : {}),
        ...(i === 0 ? { first: true } : {}),
        ...(i === c.cells.length - 1 && c.rows > at.row ? { rows: c.rows } : {}),
        // A reader records the colours of empty cells on several of the texts.
        blanks: c.blanks
          ?.filter((_, n) => n % c.cells.length === i)
          .map((b) => ({ ...b, background: { value: b.background } })),
      }),
    );
    const drawn = tableGrid(lines).map((r) =>
      r.places.map((p) => ({
        text: p.lines.map((l) => l.id).join("+"),
        colSpan: p.columnSpan,
        rowSpan: p.rowSpan,
        ...(p.background ? { background: p.background.value } : {}),
      })),
    );
    expect(drawn).toEqual(
      c.drawn.map((r) =>
        r.map((p) => ({ colSpan: 1, rowSpan: 1, ...(typeof p === "string" ? { text: p } : p) })),
      ),
    );
  });

  it("draws no empty rows where the rows are not in view", () => {
    const row = (n: number, over = {}) => cell(`r${n}`, n, 1, { columns: 2, ...over });
    // The view begins in the middle of the table, and holds rows back.
    const heldBack = (above: RenderLine[]) => above[0].id === "r9";
    const rows = tableGrid([row(5), row(7), row(9), row(20)], heldBack).map((r) => r.row);
    expect(rows).toEqual([5, 6, 7, 8, 9, 20]);
  });

  it("draws no more for the size a table claims than for its cells", () => {
    const claims = [
      { columns: 1e6 },
      { columns: 1000, rows: 1e6 },
      { columns: 1000, rows: 900 },
      { columns: 2, rows: 1e9 },
      { columns: -1, rows: -1 },
    ];
    for (const claim of claims) {
      expect(size([cell("a", 1, 1, { ...claim, first: true })])).toBeLessThan(2100);
      expect(size([cell("a", 1e6, 1, { ...claim, first: true })])).toBeLessThan(2100);
    }
  });

  const shape = (lines: RenderLine[]) =>
    tableGrid(lines).map((r) => r.places.map((p) => p.lines.map((l) => l.id).join("+")));

  it("leaves a blank where the document has an empty cell", () => {
    expect(shape([cell("a", 1, 1), cell("c", 1, 3), cell("e", 2, 2)])).toEqual([
      ["a", "", "c"],
      ["", "e", ""],
    ]);
  });

  it("lets a merged cell cover the places it reaches", () => {
    const grid = tableGrid([
      cell("a", 1, 1, { rowSpan: 2 }),
      cell("b", 1, 2, { columnSpan: 2 }),
      cell("c", 2, 2),
      cell("d", 2, 3),
    ]);
    expect(grid[0].places.map((p) => [p.column, p.rowSpan, p.columnSpan])).toEqual([
      [1, 2, 1],
      [2, 1, 2],
    ]);
    expect(grid[1].places.map((p) => p.column)).toEqual([2, 3]);
  });

  it("draws every other cell beside one that claims to cover everything", () => {
    const claims = { rowSpan: 1e9, columnSpan: 1e9 };
    const grid = [
      cell("a", 1, 1, claims),
      cell("b", 1, 2),
      cell("c", 1, 3),
      cell("d", 2, 1),
      cell("e", 2, 2, claims),
      cell("f", 3, 3),
    ];
    expect(shape(grid)).toEqual([
      ["a", "b", "c"],
      ["d", "e"],
      ["", "", "f"],
    ]);
    expect(tableGrid(grid)[1].places[1]).toMatchObject({ rowSpan: 1, columnSpan: 2 });
  });

  it("lets cells reach into no more rows than the table has cells for", () => {
    const rows = Array.from({ length: 2000 }, (_, i) =>
      cell(`c${i}`, i + 1, Math.max(500 - i, 1), { rowSpan: 1e9 }),
    );
    const places = tableGrid(rows).flatMap((row) => row.places);
    const covered = places.reduce((sum, p) => sum + p.rowSpan - 1, 0);
    expect(places.filter((p) => p.lines.length > 0)).toHaveLength(2000);
    expect(covered).toBeGreaterThan(20 * 2000);
    expect(covered).toBeLessThan(20 * 2000 + 1000 + 500);
  });

  it("follows the cells of a wide row above many empty ones", () => {
    const n = 5000;
    for (const rowSpan of [1, 1e9]) {
      const row = Array.from({ length: n }, (_, i) =>
        cell(`c${i}`, 1, i + 1, { columns: 500, rows: n, rowSpan }),
      );
      const places = tableGrid(row).flatMap((r) => r.places);
      const reached = places.reduce((sum, p) => sum + p.rowSpan, 0);
      expect(places.filter((p) => p.lines.length > 0)).toHaveLength(n);
      expect(reached).toBeLessThan(25 * 2 * n + 1000);
    }
  });

  it("draws a cell that starts inside another cell's span", () => {
    const rows = [cell("a", 1, 1, { rowSpan: 3, columnSpan: 2 }), cell("b", 1, 3), cell("c", 2, 2)];
    expect(shape(rows)).toEqual([
      ["a", "b"],
      ["", "c", ""],
    ]);
  });

  it("draws a column a billion columns away beside the others", () => {
    expect(shape([cell("a", 1, 1), cell("b", 1, 1e9), cell("c", 1e9, 1)])).toEqual([
      ["a", "", "b"],
      ["c", "", ""],
    ]);
  });

  it("reads a number that is no count as 1", () => {
    for (const no of [0, -3, 1.5, NaN, Infinity, undefined]) {
      const at = { rowSpan: no, columnSpan: no };
      const grid = tableGrid([cell("a", 1, 1, at), cell("b", 1, 2), cell("c", 2, 1)]);
      expect(grid[0].places[0]).toMatchObject({ rowSpan: 1, columnSpan: 1 });
      expect(shape([cell("a", no as number, no as number), cell("b", 1, 2)])).toEqual([["a", "b"]]);
    }
  });

  it("keeps the blanks in proportion to the cells", () => {
    const scattered = Array.from({ length: 2000 }, (_, i) => cell(`c${i}`, i + 1, i + 1));
    expect(size(scattered)).toBeLessThan(3 * scattered.length);
    const crossed = scattered.map((c) => ({ ...c, cell: { ...c.cell!, rowSpan: 1e9 } }));
    expect(size(crossed)).toBeLessThan(3 * crossed.length);
  });

  it("stacks two texts that share a cell", () => {
    expect(shape([cell("a", 1, 1), cell("b", 1, 1), cell("c", 1, 2)])).toEqual([["a+b", "c"]]);
  });

  it("makes up no headings for the middle of a table", () => {
    const grid = tableGrid([cell("a", 9, 1), cell("b", 9, 2)]);
    expect(grid.map((r) => r.row)).toEqual([9]);
    expect(grid[0].places.some((p) => p.header)).toBe(false);
  });

  it("keeps two tables that follow one another apart", () => {
    const pieces = groupCells([cell("a", 1, 1), cell("b", 1, 1, { table: "u" })]);
    expect(pieces.map((p) => p.kind)).toEqual(["table", "table"]);
  });

  it("keeps a table with no text where it stands", () => {
    const size = { rows: 2, columns: 3 };
    const pieces = groupCells([
      { id: "p", text: "p", role: "body", tablesBefore: [size], tablesAfter: [size, size] },
      { ...cell("a", 1, 1), tablesAfter: [size] },
      cell("b", 1, 1, { table: "u" }),
    ]);
    expect(pieces.map((p) => p.kind)).toEqual([
      ...["blank", "line", "blank", "blank"],
      ...["table", "blank", "table"],
    ]);
  });

  it("lists cells whose place is not known, in order", () => {
    const loose = ["a", "b"].map((id) => ({ id, text: id, role: "cell" }) as RenderLine);
    expect(groupCells(loose)).toMatchObject([{ kind: "cells", cells: [{ id: "a" }, { id: "b" }] }]);
  });
});

describe("a catalog of strings", () => {
  const keysOf = (p: Passage) => {
    const doc = passageDoc(p, placePassage(p), "source");
    return doc.kind === "list" ? doc.lines.map((l) => l.key) : doc.kind;
  };
  const strings = (...named: [string, string][]) =>
    passage({ units: named.map(([name, text], i) => unit(`s${i}`, "text", text, { name })) });

  it("shows each string under its key", () => {
    expect(keysOf(catalog)).toEqual(catalog.units.map((u) => u.name));
  });

  it("leaves out keys that all repeat the text", () => {
    expect(keysOf(strings(["Save", "Save"], ["Undo", "Undo"]))).toEqual([undefined, undefined]);
  });

  it("keeps every key when one says something else", () => {
    expect(keysOf(strings(["Save", "Save"], ["undo.last", "Undo"]))).toEqual(["Save", "undo.last"]);
  });
});

describe("growPassage", () => {
  const at = (p: Passage) => p.units.map((u) => u.ref.block);

  it("adds a page at either end and takes that end's cursor from it", () => {
    const start = documentPage(13, 18);
    const grown = growPassage(start, documentPage(8, 13), "before");
    expect(at(grown)).toEqual(at(documentPage(8, 18)));
    expect(grown.before).toBe(documentPage(8, 13).before);
    expect(grown.after).toBe(start.after);
    expect(grown.ref).toEqual(start.ref);
  });

  it("adds a unit it holds already only once, and its marks with it", () => {
    const start = passage({
      units: [unit("p1", "paragraph", "One"), unit("p2", "paragraph", "Two")],
      marks: [mark("note", "p2", "Seen")],
    });
    const page = passage({
      units: [unit("p2", "paragraph", "Two"), unit("p3", "paragraph", "Three")],
      marks: [mark("note", "p2", "Seen"), mark("note", "p3", "New")],
    });
    const grown = growPassage(start, page, "after");
    expect(at(grown)).toEqual(["p1", "p2", "p3"]);
    expect(grown.marks.map((m) => m.title)).toEqual(["Seen", "New"]);
  });

  it("says a kind was not checked when either part could not read it", () => {
    const start = passage({ units: [unit("p1", "paragraph", "One")] });
    const page = passage({
      units: [unit("p2", "paragraph", "Two")],
      unread: [{ kind: "note", why: "failed" }],
    });
    expect(growPassage(start, page, "after").unread).toEqual([{ kind: "note", why: "failed" }]);
  });

  it("drops the cursor when a page reaches the end of the document", () => {
    const start = passage({ units: [unit("p1", "paragraph", "One")], after: "c" });
    const grown = growPassage(start, passage({ units: [unit("p2", "paragraph", "Two")] }), "after");
    expect(grown.after).toBeUndefined();
  });
});
