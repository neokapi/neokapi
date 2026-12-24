import type { Passage, PassageMark } from "@neokapi/contract-types";
import { inRowOrder } from "./tables";

/** The end of a passage a view grows at. */
export type PassageSide = "before" | "after";

const blockOf = (ref: { doc: string; block?: string }) => `${ref.doc}\u0000${ref.block ?? ""}`;

const markOf = (m: PassageMark) =>
  [m.kind, m.id, blockOf(m.ref), m.ref.edition ?? "", JSON.stringify(m.span ?? null)].join(
    "\u0000",
  );

/**
 * Adds a page of the document to one end of a passage: the answer to a request
 * with the passage's `before` or `after` cursor. The place, its words, the
 * container and the ladder stay the ones the view was opened with. The marks,
 * the kinds that could not be read and the cursor at that end come from both.
 *
 * A unit the passage holds already is not added again, so a page that reaches
 * into it is safe to add.
 */
export function growPassage(passage: Passage, page: Passage, side: PassageSide): Passage {
  const have = new Set(passage.units.map((u) => blockOf(u.ref)));
  const added = page.units.filter((u) => !have.has(blockOf(u.ref)));
  const marks = new Set(passage.marks.map(markOf));
  const newMarks = page.marks.filter((m) => !marks.has(markOf(m)));
  const unread = [...(passage.unread ?? [])];
  for (const u of page.unread ?? []) {
    if (!unread.some((have) => have.kind === u.kind)) unread.push(u);
  }

  const { before, after, ...rest } = passage;
  const start = side === "before" ? page.before : before;
  const end = side === "after" ? page.after : after;
  return {
    ...rest,
    ...(start ? { before: start } : {}),
    ...(end ? { after: end } : {}),
    container: {
      ...passage.container,
      ...(side === "before"
        ? { more_before: page.container.more_before }
        : { more_after: page.container.more_after }),
    },
    units: inRowOrder(
      side === "before" ? [...added, ...passage.units] : [...passage.units, ...added],
    ),
    marks: side === "before" ? [...newMarks, ...passage.marks] : [...passage.marks, ...newMarks],
    ...(unread.length > 0 ? { unread } : {}),
  };
}

/**
 * Puts the marks of a second reading of the same place on the text that is on
 * screen, which may have grown since. Where a text itself has changed between
 * the two, the second reading replaces what is shown: its marks sit on words of
 * its own.
 */
export function markPassage(shown: Passage, marked: Passage): Passage {
  const units = new Map(shown.units.map((u) => [blockOf(u.ref), u]));
  const same = marked.units.every((u) => {
    const have = units.get(blockOf(u.ref));
    return have?.source.rev === u.source.rev && have.edition?.rev === u.edition?.rev;
  });
  if (!same) return marked;
  const own = new Set(marked.marks.map(markOf));
  const { unread: _unread, ...rest } = shown;
  return {
    ...rest,
    marks: [...marked.marks, ...shown.marks.filter((m) => !own.has(markOf(m)))],
    ...(marked.unread ? { unread: marked.unread } : {}),
  };
}
