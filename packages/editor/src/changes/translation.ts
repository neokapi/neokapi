/**
 * A translation saved as whole runs: the wire projection of a run sequence
 * (codes named by id and type, no native data) and the `set_content` that
 * carries it.
 */

import type { ChangeRun, SetContentOp } from "@neokapi/contract-types";
import { projectRuns, type ModelRunSpec, type Run } from "@neokapi/kapi-format";
import type { EditorBlock } from "../model";
import { renderedRevision, translationRef } from "./content";
import { readCodes } from "./edition";

/**
 * The runs a change set carries: the block's runs with every code named by its
 * id and type and none of its native data, which the format keeps and spells
 * again from the type when it writes the document.
 */
export function toChangeRuns(runs: readonly Run[]): ChangeRun[] {
  return projectRuns(runs, CHANGE_RUN_SPEC);
}

const CHANGE_RUN_SPEC: ModelRunSpec<ChangeRun> = {
  text: (r) => (r.noTranslate ? { text: r.text, noTranslate: true } : { text: r.text }),
  ph: ({ ph }) => ({
    ph: {
      id: ph.id,
      type: ph.type,
      subType: ph.subType,
      equiv: ph.equiv,
      disp: ph.disp,
      attrs: ph.attrs,
      constraints: ph.constraints,
    },
  }),
  pcOpen: ({ pcOpen }) => ({
    pcOpen: {
      id: pcOpen.id,
      type: pcOpen.type,
      subType: pcOpen.subType,
      equiv: pcOpen.equiv,
      disp: pcOpen.disp,
      attrs: pcOpen.attrs,
      constraints: pcOpen.constraints,
    },
  }),
  pcClose: ({ pcClose }) => ({
    pcClose: { id: pcClose.id, type: pcClose.type, subType: pcClose.subType, equiv: pcClose.equiv },
  }),
  sub: ({ sub }) => ({ sub: { id: sub.id, ref: sub.ref, equiv: sub.equiv } }),
  plural: ({ plural }) => ({
    plural: {
      pivot: plural.pivot,
      forms: Object.fromEntries(
        Object.entries(plural.forms).map(([form, runs]) => [form, toChangeRuns(runs ?? [])]),
      ),
    },
  }),
  select: ({ select }) => ({
    select: {
      pivot: select.pivot,
      cases: Object.fromEntries(
        Object.entries(select.cases).map(([key, runs]) => [key, toChangeRuns(runs)]),
      ),
    },
  }),
  fallback: unsendable,
};

/**
 * A run this build cannot name would leave the change set without it: the edit
 * is not sent rather than sent short.
 */
function unsendable(kind: string, why: string): never {
  throw new Error(`a "${kind}" run cannot be sent in a change: ${why}`);
}

/**
 * An earlier wording of an edition, to write over the one it has now. Each code
 * that `now` still holds, the edition or the text it answers to, is named by its
 * id and type alone, so what the code says today stays: a link that leads
 * elsewhere since is not taken back.
 */
export function earlierWording(runs: readonly Run[], now: readonly Run[]): Run[] {
  const held = readCodes(now);
  const named = ({ id, type }: { id: string; type: string }) => ({ id, type, data: "", equiv: "" });
  const again = (runs: readonly Run[]): Run[] => projectRuns(runs, spec);
  const spec: ModelRunSpec<Run> = {
    text: (r) => r,
    ph: (r) => (`${r.ph.id}/` in held ? { ph: named(r.ph) } : r),
    pcOpen: (r) => (r.pcOpen.id in held ? { pcOpen: named(r.pcOpen) } : r),
    pcClose: (r) => (r.pcClose.id in held ? { pcClose: named(r.pcClose) } : r),
    sub: (r) => r,
    plural: ({ plural }) => ({
      plural: {
        ...plural,
        forms: Object.fromEntries(
          Object.entries(plural.forms).map(([form, runs]) => [form, again(runs ?? [])]),
        ),
      },
    }),
    select: ({ select }) => ({
      select: {
        ...select,
        cases: Object.fromEntries(
          Object.entries(select.cases).map(([key, runs]) => [key, again(runs)]),
        ),
      },
    }),
    fallback: unsendable,
  };
  return again(runs);
}

/** What a save carries: the runs the editor produced, or plain text. */
export type TranslationContent = { runs: readonly Run[] } | { text: string };

/** Replace a translation's content, on the revision the surface rendered. */
export function setTranslation(
  item: string,
  block: EditorBlock,
  locale: string,
  content: TranslationContent,
  ifMatch: string = renderedRevision(block, locale),
): SetContentOp {
  const at = translationRef(item, block.id, locale);
  return "runs" in content
    ? { op: "set_content", at, if_match: ifMatch, runs: toChangeRuns(content.runs) }
    : { op: "set_content", at, if_match: ifMatch, text: content.text };
}
