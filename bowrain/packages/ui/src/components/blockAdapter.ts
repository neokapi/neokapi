/**
 * Adapter from Bowrain's `BlockInfo` to the edition the shared editor edits
 * (`EditionContent` in @neokapi/editor), and from the editor's edits back to
 * the runs Bowrain shows until the block is read again.
 *
 * A block is served with its runs, so the edition is read off them the way the
 * change service reads one: its text in placeholder form, each code under the
 * token that names it, each plural and select with the path that reaches it.
 * The edits go to the server as set_content operations; the runs built here
 * are the translation as the server will hold it, each code with the data the
 * block already carries.
 */

import type {
  ChangeRun,
  CodeRead,
  PathStep,
  RunPath,
  StructureRead,
} from "@neokapi/contract-types";
import type { PluralForm, Run } from "@neokapi/kapi-format";
import { projectRuns, type ModelRunSpec } from "@neokapi/kapi-format";

import {
  placeholderText,
  renderedRevision,
  sourceRuns,
  translationRuns,
  type EditionContent,
  type EditionEdit,
  type EditionEditorProps,
} from "@neokapi/editor";
import type { BlockInfo } from "../types/api";

type Entry<T> = [string, T];

/** A code as a change read lists it; a text equivalent equal to the data is not one. */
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
  if (c.disp && c.disp !== c.data) out.disp = c.disp;
  return out;
}

/** Each code of a run sequence, branches included, under its token, with the run that is it. */
function codeEntries(runs: readonly Run[]): Entry<{ read: CodeRead; run: Run }>[] {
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
function readCodes(runs: readonly Run[]): Record<string, CodeRead> {
  const out: Record<string, CodeRead> = {};
  for (const [token, { read }] of codeEntries(runs)) {
    if (!token.startsWith("/") && !(token in out)) out[token] = read;
  }
  return out;
}

/** The plurals and selects of runs, each with its path; one inside a branch follows it. */
function structuresOf(runs: readonly Run[], prefix: RunPath = []): StructureRead[] {
  return projectRuns(runs, STRUCTURES).flatMap((at, i) => at([...prefix, i]));
}

type AtPath = (path: RunPath) => StructureRead[];
const none: AtPath = () => [];

const STRUCTURES: ModelRunSpec<AtPath> = {
  text: () => none,
  ph: () => none,
  pcOpen: () => none,
  pcClose: () => none,
  sub: () => none,
  plural:
    ({ plural }) =>
    (path) => {
      const forms = Object.entries(plural.forms) as [PluralForm, Run[] | undefined][];
      return [
        {
          path,
          kind: "plural",
          pivot: plural.pivot,
          branches: Object.fromEntries(forms.map(([f, rs]) => [f, placeholderText(rs ?? [])])),
        },
        ...forms.flatMap(([f, rs]) => structuresOf(rs ?? [], [...path, { plural: f }])),
      ];
    },
  select:
    ({ select }) =>
    (path) => {
      const cases = Object.entries(select.cases);
      return [
        {
          path,
          kind: "select",
          pivot: select.pivot,
          branches: Object.fromEntries(cases.map(([c, rs]) => [c, placeholderText(rs)])),
        },
        ...cases.flatMap(([c, rs]) => structuresOf(rs, [...path, { select: c }])),
      ];
    },
  fallback: () => none,
};

/** The revision a block's translation was served at, or none when it was served without one. */
function revisionOf(block: BlockInfo, locale: string): string {
  try {
    return renderedRevision(block, locale);
  } catch {
    return "";
  }
}

/**
 * A block's translation in one language as the shared editor edits it, and
 * its source as the reference the editor holds the translation to.
 */
export function blockEdition(
  block: BlockInfo,
  locale: string,
): { content: EditionContent; reference: NonNullable<EditionEditorProps["reference"]> } {
  const source = sourceRuns(block);
  const target = translationRuns(block, locale);
  const sourceCodes = readCodes(source);
  return {
    content: {
      ref: { doc: "", block: block.id, edition: locale },
      rev: revisionOf(block, locale),
      text: placeholderText(target),
      codes: { ...sourceCodes, ...readCodes(target) },
      structures: structuresOf(target),
    },
    reference: {
      text: placeholderText(source),
      codes: sourceCodes,
      structures: structuresOf(source),
    },
  };
}

/** One `<x id="…"/>` token of placeholder text. */
const TOKEN = /<x id="([^"]+)"\/>/g;

/** The run a token stands for: the code the block holds under it, else the code by its id. */
function tokenRun(token: string, codes: ReadonlyMap<string, Run>): Run {
  const held = codes.get(token);
  if (held) return held;
  if (token.startsWith("sub:")) return { sub: { id: token.slice(4) } } as Run;
  if (token.startsWith("/")) return { pcClose: { id: token.slice(1) } } as Run;
  if (token.endsWith("/")) return { ph: { id: token.slice(0, -1), data: "" } } as Run;
  return { pcOpen: { id: token, data: "" } } as Run;
}

function textRuns(text: string, codes: ReadonlyMap<string, Run>): Run[] {
  const out: Run[] = [];
  let last = 0;
  for (const m of text.matchAll(TOKEN)) {
    const at = m.index ?? 0;
    if (at > last) out.push({ text: text.slice(last, at) });
    out.push(tokenRun(m[1], codes));
    last = at + m[0].length;
  }
  if (last < text.length) out.push({ text: text.slice(last) });
  return out;
}

/** Runs a change carries, each code the one the block holds under its id. */
function changeRuns(runs: readonly ChangeRun[], codes: ReadonlyMap<string, Run>): Run[] {
  // A change run is a model run without code data, which the codes supply.
  return projectRuns(runs as unknown as readonly Run[], fromChange(codes));
}

const fromChange = (codes: ReadonlyMap<string, Run>): ModelRunSpec<Run> => ({
  text: (r) => ({ text: r.text ?? "" }),
  ph: (r) => tokenRun(`${r.ph!.id}/`, codes),
  pcOpen: (r) => tokenRun(r.pcOpen!.id, codes),
  pcClose: (r) => tokenRun(`/${r.pcClose!.id}`, codes),
  sub: (r) => tokenRun(`sub:${r.sub!.id}`, codes),
  plural: (r) =>
    ({
      plural: {
        pivot: r.plural!.pivot,
        forms: Object.fromEntries(
          Object.entries(r.plural!.forms).map(([f, rs]) => [
            f,
            projectRuns(rs ?? [], fromChange(codes)),
          ]),
        ),
      },
    }) as Run,
  select: (r) =>
    ({
      select: {
        pivot: r.select!.pivot,
        cases: Object.fromEntries(
          Object.entries(r.select!.cases).map(([c, rs]) => [c, projectRuns(rs, fromChange(codes))]),
        ),
      },
    }) as Run,
  fallback: (kind, why) => {
    throw new Error(`a "${kind}" run cannot be read from a change: ${why}`);
  },
});

/** Runs with the branch at `path` replaced. */
function withBranch(runs: readonly Run[], path: RunPath, branch: Run[]): Run[] {
  const [at, step, ...rest] = path;
  if (typeof at !== "number" || !step || typeof step === "number") return [...runs];
  const s = step as Exclude<PathStep, number>;
  const replace = (inner: Run[]) => (rest.length > 0 ? withBranch(inner, rest, branch) : branch);
  const same = (r: Run) => r;
  const spec: ModelRunSpec<Run> = {
    text: same,
    ph: same,
    pcOpen: same,
    pcClose: same,
    sub: same,
    plural: (r) => {
      if (!s.plural) return r;
      const forms = r.plural.forms as Partial<Record<string, Run[]>>;
      return {
        plural: { ...r.plural, forms: { ...forms, [s.plural]: replace(forms[s.plural] ?? []) } },
      } as Run;
    },
    select: (r) =>
      s.select
        ? ({
            select: {
              ...r.select,
              cases: { ...r.select.cases, [s.select]: replace(r.select.cases[s.select] ?? []) },
            },
          } as Run)
        : r,
    fallback: (kind, why) => {
      throw new Error(`a "${kind}" run cannot take an edit: ${why}`);
    },
  };
  const edited = projectRuns(runs.slice(at, at + 1), spec);
  return [...runs.slice(0, at), ...edited, ...runs.slice(at + 1)];
}

/**
 * The block's translation after the editor's edits, as the server will hold
 * it: each code the one the block holds under the same id, data included.
 */
export function editedRuns(block: BlockInfo, locale: string, edits: EditionEdit[]): Run[] {
  const target = translationRuns(block, locale);
  const codes = new Map<string, Run>();
  for (const [token, { run }] of [...codeEntries(sourceRuns(block)), ...codeEntries(target)]) {
    codes.set(token, run);
  }
  let runs: Run[] = target;
  for (const e of edits) {
    if (e.runs) runs = changeRuns(e.runs, codes);
    else if (e.path) runs = withBranch(runs, e.path, textRuns(e.text, codes));
    else runs = textRuns(e.text, codes);
  }
  return runs;
}
