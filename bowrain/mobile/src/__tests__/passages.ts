// Passages for tests, in the shape the server sends them.
import type { Passage, PassageCell, PassageText, PassageUnit } from "@neokapi/contract-types";

export const say = (text: string): PassageText => ({ runs: [{ text }], rev: "r:1" });

/** One text of a document. A string stands for its source. */
export function unitOf(
  block: string,
  source: string | PassageText,
  over: Partial<PassageUnit> = {},
): PassageUnit {
  return {
    ref: { doc: "doc", block },
    role: "paragraph",
    source: typeof source === "string" ? say(source) : source,
    ...over,
  };
}

/** A text in a cell. */
export function cellOf(
  block: string,
  source: string | PassageText,
  cell: Partial<PassageCell> & Pick<PassageCell, "row" | "column">,
  over: Partial<PassageUnit> = {},
): PassageUnit {
  return unitOf(block, source, { role: "cell", cell: { table: "t", ...cell }, ...over });
}

export function passageOf(units: PassageUnit[], over: Partial<Passage> = {}): Passage {
  const doc = over.ref?.doc ?? "doc";
  return {
    schema: "kapi.passage/v1",
    ref: { doc },
    document: { doc, title: doc, language: "en" },
    container: { kind: "document", title: doc, more_before: false, more_after: false },
    units: units.map((u) => ({ ...u, ref: { ...u.ref, doc } })),
    rung: "laid_out",
    ladder: [],
    marks: [],
    ...over,
  };
}
