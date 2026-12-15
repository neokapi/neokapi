/**
 * Changes to an edition's structure: a translation written as a plural, or a
 * plural translation written flat again. Placeholder text shows one branch of
 * a plural, so such a change travels as runs, built here from the placeholder
 * text of each form and the codes the read listed. A code is named by its id
 * and its type and carries no data: the change service takes the code of that
 * id from the content it replaces, or, for a new translation, from the source.
 */

import type { ChangeRun, CodeRead, InlineCode, PluralForm } from "@neokapi/contract-types";
import { unescapeLiteralTags } from "@neokapi/kapi-format";

import type { EditionEdit } from "./protocol";

/** One `<x id="…"/>` token of placeholder text. */
const TOKEN = /<x id="([^"]+)"\/>/g;

function named(id: string, read: CodeRead | undefined): InlineCode {
  return read?.type ? { id, type: read.type } : { id };
}

/** The run a token stands for. */
function tokenRun(token: string, codes: Readonly<Record<string, CodeRead>>): ChangeRun {
  if (token.startsWith("sub:")) return { sub: { id: token.slice(4) } };
  if (token.startsWith("/")) {
    const id = token.slice(1);
    return { pcClose: named(id, codes[id]) };
  }
  if (token.endsWith("/")) return { ph: named(token.slice(0, -1), codes[token]) };
  return { pcOpen: named(token, codes[token]) };
}

/**
 * Placeholder text as runs: its characters, with a literal tag unescaped
 * (unescapeLiteralTags), and a run for each code it names.
 */
export function placeholderTextRuns(
  text: string,
  codes: Readonly<Record<string, CodeRead>> = {},
): ChangeRun[] {
  const out: ChangeRun[] = [];
  let last = 0;
  for (const m of text.matchAll(TOKEN)) {
    const at = m.index ?? 0;
    if (at > last) out.push({ text: unescapeLiteralTags(text.slice(last, at)) });
    out.push(tokenRun(m[1], codes));
    last = at + m[0].length;
  }
  if (last < text.length) out.push({ text: unescapeLiteralTags(text.slice(last)) });
  return out;
}

/**
 * The whole edition as one plural on `pivot`, each form from its placeholder
 * text. A form left empty is left out, except `other`, which every plural
 * holds.
 */
export function pluralEdit(
  pivot: string,
  forms: Partial<Record<PluralForm, string>>,
  codes: Readonly<Record<string, CodeRead>> = {},
): EditionEdit {
  const out: Partial<Record<PluralForm, ChangeRun[]>> = {};
  for (const [form, text] of Object.entries(forms) as [PluralForm, string | undefined][]) {
    if (form === "other" || text) out[form] = placeholderTextRuns(text ?? "", codes);
  }
  if (!out.other) out.other = [];
  return { runs: [{ plural: { pivot, forms: out } }] };
}

/**
 * The whole edition as one select on `pivot`, each case from its placeholder
 * text. A case left empty is left out, except `other`, which every select
 * holds.
 */
export function selectEdit(
  pivot: string,
  cases: Record<string, string>,
  codes: Readonly<Record<string, CodeRead>> = {},
): EditionEdit {
  const out: Record<string, ChangeRun[]> = {};
  for (const [name, text] of Object.entries(cases)) {
    if (name === "other" || text) out[name] = placeholderTextRuns(text, codes);
  }
  if (!out.other) out.other = [];
  return { runs: [{ select: { pivot, cases: out } }] };
}
