/**
 * A translation saved as whole runs: the wire projection of a run sequence
 * (codes named by id and type, no native data) and the `set_content` that
 * carries it. The other change-set builders and result readers are in
 * @neokapi/editor.
 */

import type { ChangeOp, ChangeRun, SetContentOp } from "@neokapi/contract-types";
import { renderedRevision, setContentOps, translationRef, type EditionEdit } from "@neokapi/editor";
import { projectRuns, type ModelRunSpec, type Run } from "@neokapi/kapi-format";
import type { BlockInfo } from "../types/api";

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
  fallback: (kind, why) => {
    // A run this build cannot name would leave the change set without it: the
    // edit is not sent rather than sent short.
    throw new Error(`a "${kind}" run cannot be sent in a change: ${why}`);
  },
};

/** What a save carries: the runs the editor produced, or plain text. */
export type TranslationContent = { runs: readonly Run[] } | { text: string };

/** Replace a translation's content, on the revision the surface rendered. */
export function setTranslation(
  item: string,
  block: BlockInfo,
  locale: string,
  content: TranslationContent,
  ifMatch: string = renderedRevision(block, locale),
): SetContentOp {
  const at = translationRef(item, block.id, locale);
  return "runs" in content
    ? { op: "set_content", at, if_match: ifMatch, runs: toChangeRuns(content.runs) }
    : { op: "set_content", at, if_match: ifMatch, text: content.text };
}

/**
 * The operations a save from the target editor sends: the editor's edits,
 * each on the revision the editor showed (a branch of a plural by its path, a
 * change of structure as the whole edition), or, for a translation built
 * outside the editor, its runs as the whole edition.
 */
export function translationOps(
  item: string,
  block: BlockInfo,
  locale: string,
  saved: { runs: readonly Run[]; edits?: EditionEdit[] },
): ChangeOp[] {
  const rev = renderedRevision(block, locale);
  if (saved.edits && saved.edits.length > 0) {
    return setContentOps({ ref: translationRef(item, block.id, locale), rev }, saved.edits);
  }
  return [setTranslation(item, block, locale, { runs: saved.runs }, rev)];
}
