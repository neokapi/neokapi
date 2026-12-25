/**
 * An edition as the editor edits it, read off its runs the way the change
 * service reads one: its text in placeholder form, each code under the token
 * that names it, each plural and select with the path that reaches it.
 */

import type { ChangeRef, CodeRead } from "@neokapi/contract-types";
import { projectRuns, referenceWord, type ModelRunSpec, type Run } from "@neokapi/kapi-format";

import { placeholderText } from "./content";
import type { EditionContent } from "./protocol";
import { structuresOf } from "./structures";

type Entry<T> = [string, T];

/** The type of a character reference (`&mdash;`), which some readers call by another. */
const REFERENCE_TYPE = "code:entity";

/**
 * A code as a change read lists it; a text equivalent equal to the data is not
 * one. A character reference is one in every format, labelled with the character
 * it stands for.
 */
function readCode(
  kind: string,
  c: {
    type?: string;
    data?: string;
    equiv?: string;
    disp?: string;
    attrs?: Record<string, string>;
  },
): CodeRead {
  const out: CodeRead = { kind };
  if (c.type) out.type = c.type;
  if (c.attrs) out.attrs = c.attrs;
  if (c.equiv && c.equiv !== c.data) out.equiv = c.equiv;
  const character = referenceWord(c.data);
  if (character !== undefined) {
    out.type = REFERENCE_TYPE;
    out.disp = character;
  } else if (c.disp && c.disp !== c.data) out.disp = c.disp;
  return out;
}

/** Each code of a run sequence, branches included, under its token, with the run that is it. */
export function codeEntries(runs: readonly Run[]): Entry<{ read: CodeRead; run: Run }>[] {
  return projectRuns(runs, CODES).flat();
}

const CODES: ModelRunSpec<Entry<{ read: CodeRead; run: Run }>[]> = {
  text: () => [],
  ph: (r) => [[`${r.ph.id}/`, { read: readCode("placeholder", r.ph), run: r }]],
  pcOpen: (r) => [[r.pcOpen.id, { read: readCode("paired", r.pcOpen), run: r }]],
  pcClose: (r) => [[`/${r.pcClose.id}`, { read: readCode("paired", r.pcClose), run: r }]],
  sub: (r) => [
    [`sub:${r.sub.id}`, { read: { kind: "subblock", attrs: { ref: r.sub.ref ?? "" } }, run: r }],
  ],
  plural: ({ plural }) => Object.values(plural.forms).flatMap((form) => codeEntries(form ?? [])),
  select: ({ select }) => Object.values(select.cases).flatMap((c) => codeEntries(c)),
  fallback: () => [],
};

/** The codes a read lists for runs: a closing code is listed under its opening half. */
export function readCodes(runs: readonly Run[]): Record<string, CodeRead> {
  const out: Record<string, CodeRead> = {};
  for (const [token, { read }] of codeEntries(runs)) {
    if (!token.startsWith("/") && !(token in out)) out[token] = read;
  }
  return out;
}

/**
 * The content of an edition a host holds as runs. `codes` are those of the text
 * it answers to, which a translation can take in.
 */
export function runsEdition(
  ref: ChangeRef,
  rev: string,
  runs: readonly Run[],
  codes: Readonly<Record<string, CodeRead>> = {},
): EditionContent {
  return {
    ref,
    rev,
    text: placeholderText(runs),
    codes: { ...codes, ...readCodes(runs) },
    structures: structuresOf(runs),
  };
}
