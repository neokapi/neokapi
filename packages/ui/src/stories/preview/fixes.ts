// A document with words its rules avoid, for a reader who may put them right.
// Sending a fix rewrites the text here, as a server does with a change set, and
// the marks are what the rules find in the text as it then stands.

import type { PassageMark, PassageUnit, ReplaceTextOp } from "@neokapi/contract-types";
import { runsPlainText } from "@neokapi/kapi-format";
import * as React from "react";
import type { FixOutcome, PassageFixes, PassageRead } from "../../components/passage";
import type { Run } from "../../components/preview/types";
import { readerOf } from "./documents";
import { bold, DOC, mark, unit, wordsAt } from "./passages";

/** The words the rules avoid, and what they ask for. */
const RULES = [
  ["utilize", "use"],
  ["Login", "Sign in"],
] as const;

export const fixableUnits: PassageUnit[] = [
  unit("b1", "heading", "Invoices", { level: 1 }),
  unit("b2", "paragraph", [
    ...bold("1", "Login"),
    { text: " to see your invoices, then utilize the export to download them." },
  ]),
  unit("b3", "paragraph", "An invoice lists every seat, and what you paid for it."),
  unit("b4", "list_item", "Utilities can utilize the yearly export."),
  ...[
    ["Plan", "Who it is for"],
    ["Team", "Teams that utilize one invoice for all their seats"],
  ].flatMap((cells, r) =>
    cells.map((says, c) =>
      unit(`c${r}${c}`, "cell", says, {
        cell: { table: "c00", row: r + 1, column: c + 1, ...(r === 0 ? { header: true } : {}) },
      }),
    ),
  ),
];

function fixableMarks(units: readonly PassageUnit[]): PassageMark[] {
  return units.flatMap(({ ref, source }) => {
    const runs = source.runs as Run[];
    return RULES.flatMap(([avoid, use]) => {
      if (!runsPlainText(runs).includes(avoid)) return [];
      const span = wordsAt(runs, avoid);
      const fix = {
        op: "replace_text",
        at: { doc: DOC, block: ref.block! },
        if_match: source.rev,
        edits: [{ range: { start: span.start, end: span.end }, text: use }],
      } as ReplaceTextOp;
      return [
        mark("term", ref.block!, `${use}, not ${avoid}`, {
          id: `${ref.block}-${avoid}`,
          span,
          state: "avoid",
          fails: true,
          suggestion: use,
          fix,
        }),
      ];
    });
  });
}

/** The unit as a set of fixes leaves it: the words each asks for, in place of those it avoids. */
function rewritten(u: PassageUnit, fixes: readonly ReplaceTextOp[]): PassageUnit {
  const asked = fixes.filter((f) => f.at.block === u.ref.block).map((f) => f.edits[0]!.text);
  if (asked.length === 0) return u;
  const say = (words: string) =>
    RULES.reduce(
      (said, [avoid, use]) => (asked.includes(use) ? said.replace(avoid, use) : said),
      words,
    );
  const runs = (u.source.runs as Run[]).map((r) =>
    typeof r.text === "string" ? { ...r, text: say(r.text) } : r,
  );
  const [first, rest] = [u.source.rev.slice(2, 6), u.source.rev.slice(6)];
  const rev = `r:${(parseInt(first, 16) + 1).toString(16).padStart(4, "0")}${rest}`;
  return { ...u, source: { ...u.source, rev, runs: runs as PassageUnit["source"]["runs"] } };
}

export interface FixableOptions {
  /** What the reader may do with a fix. */
  how?: "write" | "propose";
  /** How long each answer takes. */
  wait?: number;
  /** Why the holder of the document turns a fix down. */
  refuse?: string;
  /** How many translations each fix leaves behind. */
  outdated?: number;
}

/** A page's reader and its fixes, over a document that takes them. */
export function useFixableDocument({ how, wait = 0, refuse, outdated }: FixableOptions = {}): {
  read: PassageRead;
  fixes: PassageFixes;
  sent: React.RefObject<ReplaceTextOp[][]>;
} {
  const [units, setUnits] = React.useState(fixableUnits);
  const [waiting, setWaiting] = React.useState<PassageMark[]>([]);
  const sent = React.useRef<ReplaceTextOp[][]>([]);
  const read = React.useMemo<PassageRead>(
    () => readerOf(units, { marks: [...fixableMarks(units), ...waiting], wait }).read,
    [units, waiting, wait],
  );
  const fixes = React.useMemo<PassageFixes>(
    () => ({
      how: () => how,
      send: async (marks): Promise<FixOutcome> => {
        const ops = marks.map((m) => m.fix!);
        sent.current.push(ops);
        await new Promise((r) => setTimeout(r, wait));
        if (refuse) return { status: "refused", reason: refuse };
        if (how === "propose") {
          const block = ops[0]!.at.block!;
          setWaiting((was) => [
            ...was,
            mark("proposal", block, "Say it in the words we use", { by: "ada", state: "open" }),
          ]);
          return { status: "proposed" };
        }
        setUnits((was) => was.map((u) => rewritten(u, ops)));
        return { status: "written", outdated };
      },
    }),
    [how, wait, refuse, outdated],
  );
  return { read, fixes, sent };
}
