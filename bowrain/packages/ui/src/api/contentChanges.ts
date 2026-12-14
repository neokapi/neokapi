/**
 * The operations a save from the target editor sends. The change-set builders
 * it uses, `setTranslation` and `toChangeRuns` among them, are in
 * @neokapi/editor.
 */

import type { ChangeOp } from "@neokapi/contract-types";
import {
  renderedRevision,
  setContentOps,
  setTranslation,
  translationRef,
  type EditionEdit,
} from "@neokapi/editor";
import type { Run } from "@neokapi/kapi-format";
import type { BlockInfo } from "../types/api";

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
