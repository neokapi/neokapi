/**
 * `<TargetEditor>`: a block's translation in one language, in the shared
 * edition editor (@neokapi/editor), with Save and Cancel.
 *
 * The editor edits the translation as the change service reads it: flat text
 * with each code a chip, each branch of a plural or select on its own, and a
 * change of structure (Make plural, Flatten back, the first translation of a
 * plural message) as the whole edition. Save hands the parent those edits and
 * the runs they make, which the parent sends as set_content operations.
 */

import type { ReactElement, Ref } from "react";
import { useMemo } from "react";

import type { Run } from "@neokapi/kapi-format";
import type { EditionEdit, EditionEditorHandle } from "@neokapi/editor";

import { blockEdition, editedRuns } from "./blockAdapter";
import { EditionForm } from "./EditionForm";
import type { BlockInfo } from "../types/api";

/**
 * What a save hands the parent: the translation as runs, each code kept, and
 * the edits that make it from what the block held. A translation built
 * outside the editor (a content-memory match a reviewer uses) carries runs
 * alone.
 */
export interface TargetSaveResult {
  runs: Run[];
  edits?: EditionEdit[];
}

export interface TargetEditorProps {
  /** The block being edited. */
  block: BlockInfo;
  /** Locale whose translation the editor opens on. */
  locale: string;
  /** Save handler: the parent sends the edits as a change. */
  onSave: (result: TargetSaveResult) => void | Promise<void>;
  /** Called with the translation as it stands in the editor, each time it changes. */
  onChange?: (result: TargetSaveResult) => void;
  /** Cancel handler: Escape or the Cancel button. */
  onCancel: () => void;
  /** Hide the tag palette and the preview, for in-cell editing. */
  compact?: boolean;
  /**
   * Receives the editor's handle while it is mounted; React nulls it on
   * unmount, so `ref.current` also says whether an editor is open.
   */
  handleRef?: Ref<EditionEditorHandle>;
}

export function TargetEditor({
  block,
  locale,
  onSave,
  onChange,
  onCancel,
  compact,
  handleRef,
}: TargetEditorProps): ReactElement {
  const { content, reference } = useMemo(() => blockEdition(block, locale), [block, locale]);
  const result = (edits: EditionEdit[]): TargetSaveResult => ({
    runs: editedRuns(block, locale, edits),
    ...(edits.length > 0 && { edits }),
  });
  return (
    <div data-testid="unified-target-editor">
      <EditionForm
        key={`${block.id}:${locale}:${content.rev}:${content.text}`}
        content={content}
        locale={locale}
        reference={reference}
        onSave={(edits) => onSave(result(edits))}
        onChange={onChange && ((edits) => onChange(result(edits)))}
        onCancel={onCancel}
        compact={compact}
        handleRef={handleRef}
      />
    </div>
  );
}

/** What a host may do to an open target editor: insert text at the cursor. */
export type TargetEditorHandle = EditionEditorHandle;
