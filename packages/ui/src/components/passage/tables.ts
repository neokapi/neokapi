import type { Passage, PassageAddress, PassageUnit } from "@neokapi/contract-types";

/** Units as lines: the cells of one table row share theirs, and any other unit has its own. */
export function linesOf<T>(items: readonly T[], unitOf: (item: T) => PassageUnit): T[][] {
  const lines: T[][] = [];
  let open = "";
  for (const item of items) {
    const { cell } = unitOf(item);
    const line = cell ? `${cell.table}\u0000${cell.row}` : "";
    if (line !== "" && line === open) lines[lines.length - 1].push(item);
    else lines.push([item]);
    open = line;
  }
  return lines;
}

/**
 * The rows that head a table: the ones it opens with whose every cell is a
 * heading. A heading cell further down names its own row and heads no column.
 */
export function headRows(units: readonly PassageUnit[], table: string | undefined): Set<number> {
  const heads = new Set<number>();
  if (table === undefined) return heads;
  const rows = linesOf(
    units.filter((u) => u.cell?.table === table),
    (u) => u,
  );
  for (const [i, row] of rows.entries()) {
    const at = row[0].cell?.row ?? 0;
    if (at !== i + 1 || !row.every((u) => u.cell?.header)) break;
    heads.add(at);
  }
  return heads;
}

/**
 * Where to ask for the headings of the tables a passage shows from the middle.
 * A page of the document at each address begins with the table's first row, and
 * `addTableHeads` takes the headings from it. The document may hold none.
 */
export function tablesWithoutHeads(passage: Passage): PassageAddress[] {
  const first = new Map<string, PassageUnit>();
  for (const u of passage.units) {
    if (u.cell && !first.has(u.cell.table)) first.set(u.cell.table, u);
  }
  return [...first.entries()]
    .filter(([, u]) => (u.cell?.row ?? 1) > 1)
    .map(([table, u]) => ({
      doc: u.ref.doc,
      block: table,
      ...(passage.ref.edition ? { edition: passage.ref.edition } : {}),
    }));
}

/**
 * Puts the headings of a table over the part of it a passage shows. The page is
 * the answer at the address `tablesWithoutHeads` gave, and only its heading
 * rows are taken: the rows between stay out, and the view says so.
 */
export function addTableHeads(passage: Passage, page: Passage): Passage {
  const have = new Set(passage.units.map((u) => u.ref.block));
  const units = [...passage.units];
  const added = new Set<string>();
  for (const table of new Set(page.units.flatMap((u) => (u.cell ? [u.cell.table] : [])))) {
    const at = units.findIndex((u) => u.cell?.table === table);
    if (at < 0) continue;
    const rows = headRows(page.units, table);
    const heads = page.units.filter(
      (u) => u.cell?.table === table && rows.has(u.cell.row) && !have.has(u.ref.block),
    );
    units.splice(at, 0, ...heads);
    for (const u of heads) if (u.ref.block) added.add(u.ref.block);
  }
  if (added.size === 0) return passage;
  const marks = page.marks.filter((m) => m.ref.block !== undefined && added.has(m.ref.block));
  return { ...passage, units, marks: [...marks, ...passage.marks] };
}

/**
 * The table whose headings stand alone at the top of a passage, with rows
 * between them and the first row shown that are still to be asked for.
 */
export function headsApart(units: readonly PassageUnit[]): string | undefined {
  const table = units[0]?.cell?.table;
  const heads = headRows(units, table);
  if (table === undefined || heads.size === 0) return undefined;
  const next = units.find((u) => u.cell?.table === table && !heads.has(u.cell.row));
  return next?.cell && next.cell.row > heads.size + 1 ? table : undefined;
}

/** Puts the rows of each table back in order after a page is added around its headings. */
export function inRowOrder(units: readonly PassageUnit[]): PassageUnit[] {
  const out: PassageUnit[] = [];
  for (let i = 0; i < units.length;) {
    const table = units[i].cell?.table;
    let end = i + 1;
    while (table !== undefined && units[end]?.cell?.table === table) end++;
    const run = units.slice(i, end);
    if (table !== undefined) run.sort((a, b) => (a.cell?.row ?? 0) - (b.cell?.row ?? 0));
    out.push(...run);
    i = end;
  }
  return out;
}
