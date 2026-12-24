import { useRef, useState, type Ref } from "react";
import {
  EditionEditor,
  sameEdits,
  type EditionContent,
  type EditionEdit,
  type EditionEditorHandle,
  type EditionEditorProps,
} from "@neokapi/editor";
import { t } from "@neokapi/i18n-react/runtime";
import { Button } from "@neokapi/ui-primitives";

export interface EditionFormProps {
  /** The edition the editor opens on. */
  content: EditionContent;
  /** What a translation answers to. Absent for a source text. */
  reference?: EditionEditorProps["reference"];
  /** The language the edition is written in. */
  locale: string;
  /** Takes the edits against `content`: none when nothing was changed. */
  onSave: (edits: EditionEdit[]) => void | Promise<void>;
  /** Escape, or the Cancel button. */
  onCancel: () => void;
  /** Called with the edits each time they change. */
  onChange?: (edits: EditionEdit[]) => void;
  /** Hide the tag palette and the preview, for in-cell editing. */
  compact?: boolean;
  /**
   * Receives the editor's handle while it is mounted; React nulls it on
   * unmount, so `ref.current` also says whether an editor is open.
   */
  handleRef?: Ref<EditionEditorHandle>;
}

/**
 * One edition in the shared editor, with Save and Cancel. It keeps what the
 * person wrote until it is given a new key.
 */
export function EditionForm({
  content,
  reference,
  locale,
  onSave,
  onCancel,
  onChange,
  compact,
  handleRef,
}: EditionFormProps) {
  const edits = useRef<EditionEdit[]>([]);
  const [saving, setSaving] = useState(false);
  const save = async () => {
    if (saving) return;
    setSaving(true);
    try {
      await onSave(edits.current);
    } finally {
      setSaving(false);
    }
  };
  return (
    <div className="space-y-3">
      <EditionEditor
        content={content}
        locale={locale}
        reference={reference}
        onChange={(next) => {
          if (sameEdits(next, edits.current)) return;
          edits.current = next;
          onChange?.(next);
        }}
        onSubmit={() => void save()}
        onCancel={onCancel}
        autoFocus
        compact={compact}
        handleRef={handleRef}
      />
      <div className="flex justify-end gap-2">
        <Button variant="outline" onClick={onCancel} disabled={saving}>
          Cancel
        </Button>
        <Button onClick={() => void save()} disabled={saving} data-testid="unified-save">
          {saving ? t("Saving…") : t("Save")}
        </Button>
      </div>
    </div>
  );
}
