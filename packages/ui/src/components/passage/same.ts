import type { PassageMark } from "@neokapi/contract-types";

/** Names a unit's text, whichever edition of it is shown. */
export const blockOf = (ref: { doc: string; block?: string }): string =>
  `${ref.doc}\u0000${ref.block ?? ""}`;

/** Names a mark, so that one two answers hold is shown once. */
export const markOf = (m: PassageMark): string =>
  [m.kind, m.id, blockOf(m.ref), m.ref.edition ?? "", JSON.stringify(m.span ?? null)].join(
    "\u0000",
  );
