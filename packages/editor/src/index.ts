// @neokapi/editor: the editing layer Kapi Desktop and the Bowrain web app
// both draw (Apache-2.0). It sits above the preview kit in
// @neokapi/ui-primitives and holds the editor's model types, the block views,
// the edition editor and the change loop that sends a change set and handles
// its refusals. A host supplies the data through a port; nothing here reads a
// backend of its own.

export type {
  BlockStatusBucket,
  EditorBlock,
  EditorEntity,
  EditorTermMatch,
  PreviewHost,
  TargetEntry,
  TargetInfo,
  TargetStatus,
} from "./model";
export { PREVIEW_KIND_STORYBOOK } from "./model";

export {
  blockStatusTone,
  captureTargetStatus,
  getBlockStatus,
  getTargetStatus,
  getTargetText,
  memoryScoreClass,
  rollbackTargetStatus,
  statusBorderClass,
  statusDotClass,
  statusRuleClass,
  termStatusClass,
  withTargetEntry,
  withTargetRevision,
  withTargetStatus,
} from "./blockStatus";
export type { BlockStatus, TargetStatusSnapshot } from "./blockStatus";

export {
  blockHasInlineCodes,
  hasInlineCodes,
  plainText,
  pluralForms,
  pluralOf,
  soloPlural,
  sourceRuns,
  targetRuns,
} from "./blockContent";
export type { PluralRun } from "./blockContent";

export { codeSpans, fromEditorText, toEditorText } from "./editorText";
export type { EditorText } from "./editorText";

export { entityLabel, entityMarks, entityTypeColors, markEntities } from "./entityMarks";
export type { EntityMark } from "./entityMarks";

export { pseudoAccent, pseudoTranslate, pseudoWrap } from "./pseudoTranslate";

export { canReadInContext, embedOrigin, storybookHost } from "./previewHost";

export {
  componentsOf,
  embeddedStoryURL,
  hasStoryFor,
  storiesForComponents,
  storyComponents,
  storyURL,
  translationsFor,
} from "./storyIndex";
export type { StoryEntry, StoryIndex } from "./storyIndex";

export * from "./changes";
export * from "./views";
export * from "./send";
export * from "./edit";
