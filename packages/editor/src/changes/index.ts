// The change protocol as the editor uses it: the port's protocol half, the
// operations a surface builds, and the readings of a change set's result.

export {
  applyOrThrow,
  ChangeRefused,
  changeSet,
  decideOp,
  docPath,
  editionContent,
  gateFindings,
  invalidatedEditions,
  originalMoved,
  readBlock,
  rebaseOps,
  refusalMessage,
  refusals,
  sameEdits,
  setContentOps,
  shownText,
  staleRefusal,
  wordsInPlainText,
} from "./protocol";
export type {
  ChangePort,
  ChangeSetOptions,
  EditionContent,
  EditionEdit,
  ShownText,
} from "./protocol";

export {
  ABSENT_REVISION,
  addNote,
  appendText,
  ChangeRefusedError,
  contentChangeSet,
  decideTranslation,
  decisionOutcome,
  ENTITY_ANNOTATION,
  isSelfReviewed,
  markEntity,
  NOTE_ANNOTATION,
  placeholderText,
  readOutcome,
  removeNote,
  renderedRevision,
  revisionAfter,
  sourceRef,
  textRangeAnchor,
  translationRef,
  translationRuns,
} from "./content";
export type { ChangeOutcome, ChangeResult, ContentChangeSet, MarkedEntity } from "./content";

export { codeEntries, runsEdition } from "./edition";

export { savedRuns, savedTranslation, statusAfterEdit, withSavedTranslation } from "./saved";
export type { SavedTranslation } from "./saved";

export { placeholderTextRuns, pluralEdit, selectEdit } from "./structure";
export { structuresOf } from "./structures";

export { earlierWording, setTranslation, toChangeRuns } from "./translation";
export type { TranslationContent } from "./translation";
