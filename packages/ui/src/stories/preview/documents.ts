// One long document and a reader of it, for the DocumentView stories and tests.
// The reader answers a page at a time, by the rules of the passage contract: a
// page opens around its place, and a cursor continues from the end of another.

import type {
  Passage,
  PassageCounts,
  PassageMark,
  PassageRequest,
  PassageStanding,
  PassageText,
  PassageUnit,
} from "@neokapi/contract-types";
import { PassageRefused, type PassageRead } from "../../components/passage";
import { standsSo } from "../../components/passage/Narrow";
import { runsText } from "../../components/preview/renderDoc";
import type { Run } from "../../components/preview/types";
import { guideUnits, mark, passage, unit, wordsAt } from "./passages";

const step = (n: number): PassageUnit[] => [
  unit(`h-${n}`, "heading", `When export ${n} stops`, { level: 2 }),
  unit(
    `p-${n}`,
    "paragraph",
    `The person on duty reads the log of export ${n} and starts it again when the first error is one they know. They call the owner of the export when it is not.`,
  ),
  unit(`l-${n}a`, "list_item", "Read the log from the top."),
  unit(`l-${n}b`, "list_item", "Write down the first error."),
];

const ROWS = [
  ["Export", "Owner", "Runs"],
  ["Orders", "Ada", "Every night"],
  ["Prices", "Grace", "Every Monday"],
  ["Stock", "Edsger", "Every hour"],
];

const table = ROWS.flatMap((cells, r) =>
  cells.map((says, c) =>
    unit(`t-${r}-${c}`, "cell", says, {
      cell: { table: "t-0-0", row: r + 1, column: c + 1, ...(r === 0 ? { header: true } : {}) },
    }),
  ),
);

/** A document of some two hundred texts: a section, a table and forty more sections. */
export const longDocument: PassageUnit[] = [
  unit("title", "heading", "Alerts", { level: 1 }),
  ...guideUnits,
  unit("owners", "heading", "Who owns what", { level: 2 }),
  ...table,
  ...Array.from({ length: 40 }, (_, i) => step(i + 1)).flat(),
];

/** How the translations of the long document stand: some to write, some to decide, most approved. */
const STANDS: Partial<PassageText>[] = [
  { status: "established" },
  { status: "translated", waiting: true },
  { status: "established" },
  { status: "translated", rejected: true },
  { status: "untranslated" },
];

/** The long document with a Norwegian edition, which repeats the original for these stories. */
export const translatedDocument: PassageUnit[] = longDocument.map((u, i) => ({
  ...u,
  edition: { ...u.source, rev: "r:nb", ...STANDS[i % STANDS.length] },
}));

const SAID = "The person on duty reads the log of export 12";

/** What is recorded about the long document. */
export const longMarks: PassageMark[] = [
  mark("term", "p-12", "on call, not on duty", {
    span: wordsAt(SAID, "on duty"),
    state: "avoid",
    fails: true,
    suggestion: "on call",
  }),
  mark("finding", "l-12b", "Say where to write it down", { suggested: true }),
  mark("note", "p-14", "Ask Grace whether this is still true.", { by: "ada" }),
];

export interface SampleReader {
  read: PassageRead;
  asked: PassageRequest[];
}

/** How many of `units` that say the words of a request stand how, and which of them it keeps. */
function narrow(
  units: readonly PassageUnit[],
  { ref, only }: PassageRequest,
  marks: readonly PassageMark[],
): { kept: readonly PassageUnit[]; counts: PassageCounts } {
  const words = only?.text?.toLowerCase() ?? "";
  const says = units.filter((u) =>
    [u.source, u.edition].some((of) =>
      runsText((of?.runs ?? []) as Run[])
        .toLowerCase()
        .includes(words),
    ),
  );
  const of = (u: PassageUnit) => marks.filter((m) => m.ref.block === u.ref.block);
  const how = (standing: PassageStanding) =>
    ref.edition ? says.filter((u) => standsSo(u.edition, standing, of(u))) : [];
  const kept = new Set(only?.standing ? how(only.standing) : says);
  return {
    kept: units.filter((u) => kept.has(u) || u.ref.block === ref.block),
    counts: {
      all: says.length,
      untranslated: how("untranslated").length,
      waiting: how("waiting").length,
      rejected: how("rejected").length,
      failing: how("failing").length,
    },
  };
}

/** Reads `units` as a server does, `size` at a time. It keeps what it was asked. */
export function readerOf(
  all: readonly PassageUnit[],
  { size = 40, marks = longMarks, wait = 0 } = {},
): SampleReader {
  const asked: PassageRequest[] = [];
  const page = (
    units: readonly PassageUnit[],
    from: number,
    to: number,
    request: PassageRequest,
    counts?: PassageCounts,
  ): Passage => {
    const shown = units.slice(Math.max(0, from), to);
    const start = Math.max(0, from);
    const end = Math.min(units.length, to);
    const has = new Set(shown.map((u) => u.ref.block));
    const at = shown.find((u) => u.ref.block === request.ref.block);
    const { words, occurrence } = request.ref;
    let found: Passage["words"];
    if (words && at) {
      try {
        const span = wordsAt(at.source.runs as Run[], words, occurrence);
        found = { found: true, count: occurrence ?? 1, span };
      } catch {
        found = { found: false };
      }
    }
    return passage({
      ref: request.ref,
      ...(found ? { words: found } : {}),
      ...(request.only ? { only: request.only } : {}),
      ...(counts ? { counts } : {}),
      units: shown,
      marks: marks.filter((m) => has.has(m.ref.block ?? "")),
      container: {
        kind: "document",
        title: "Alerts",
        more_before: start > 0,
        more_after: end < units.length,
      },
      ...(start > 0 ? { before: `before:${start}` } : {}),
      ...(end < units.length ? { after: `after:${end}` } : {}),
    });
  };
  const answer = (request: PassageRequest): Passage => {
    const { kept: units, counts } = narrow(all, request, marks);
    const [side, at] = request.cursor?.split(":") ?? [];
    if (side === "before") return page(units, Number(at) - size, Number(at), request);
    if (side === "after") return page(units, Number(at), Number(at) + size, request);
    if (!request.ref.block) return page(units, 0, size, request, counts);
    const place = units.findIndex((u) => u.ref.block === request.ref.block);
    if (place < 0) {
      throw new PassageRefused({ code: "not_found", field: "block", message: "no such block" });
    }
    const before = Math.floor((size - 1) / 2);
    return page(units, place - before, place + size - before, request, counts);
  };
  return {
    asked,
    read: async (request) => {
      asked.push(request);
      if (wait) await new Promise((r) => setTimeout(r, wait));
      return answer(request);
    },
  };
}
