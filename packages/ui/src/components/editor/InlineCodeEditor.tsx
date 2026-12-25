import { useState, useEffect, useCallback, useImperativeHandle, useRef } from "react";
import { LexicalComposer } from "@lexical/react/LexicalComposer";
import { useLexicalComposerContext } from "@lexical/react/LexicalComposerContext";
import { ContentEditable } from "@lexical/react/LexicalContentEditable";
import { LexicalErrorBoundary } from "@lexical/react/LexicalErrorBoundary";
import { HistoryPlugin } from "@lexical/react/LexicalHistoryPlugin";
import { RichTextPlugin } from "@lexical/react/LexicalRichTextPlugin";
import {
  $getRoot,
  $createParagraphNode,
  $createTextNode,
  $isElementNode,
  $isNodeSelection,
  COMMAND_PRIORITY_HIGH,
  COMMAND_PRIORITY_CRITICAL,
  KEY_ENTER_COMMAND,
  KEY_ESCAPE_COMMAND,
  KEY_BACKSPACE_COMMAND,
  KEY_DELETE_COMMAND,
  CUT_COMMAND,
  $getSelection,
  $isRangeSelection,
  type LexicalEditor,
} from "lexical";
import type { SpanInfo } from "../../types/span";
import { directionAttrs } from "../../lib/text-direction";
import { parseCodedSegments, segmentsToCodedText, type CodedSegment } from "./codedText";
import { TagChipNode, $createTagChipNode, $isTagChipNode } from "./TagChipNode";
import { isDeletable, isCloneable } from "./tagConstraints";
import { MissingCodes, type PlacedCodes } from "./MissingCodes";
import { $placeCodes } from "./placeCodes";
import { TagPalette } from "./TagPalette";
import { TagValidationBar } from "./TagValidationBar";
import { InlinePreview } from "./InlinePreview";
import { SelectionToolbarPlugin } from "./SelectionToolbarPlugin";
import { IntellisensePlugin } from "./IntellisensePlugin";
import { validateTags, type TagValidationResult } from "./tagSemantics";

/**
 * Narrow imperative surface over the live Lexical editor. Exposed via the
 * optional `handleRef` prop so wrappers (e.g. `EditionEditor`) can
 * insert text — a terminology suggestion, say — at the current selection
 * without owning the Lexical instance themselves.
 */
export interface InlineCodeEditorHandle {
  /**
   * Insert plain text at the current Lexical selection (replacing it when
   * non-collapsed). Falls back to the end of the content when the editor
   * holds no selection yet, then refocuses the editor.
   */
  insertText: (text: string) => void;
}

export interface InlineCodeEditorProps {
  initialCodedText: string;
  initialSpans: SpanInfo[];
  sourceSpans: SpanInfo[];
  /**
   * The codes to offer, where a person may write more than the content is held
   * to. `sourceSpans` when left out.
   */
  offeredSpans?: SpanInfo[];
  onSave: (codedText: string, spans: SpanInfo[]) => void;
  onCancel: () => void;
  /**
   * Optional change callback fired on every editor edit. Lets a parent
   * capture the live coded text + spans without committing through
   * `onSave` — e.g. when a wrapper needs to persist state across
   * remounts (a wrapper that opens one editor per plural form). Backward-
   * compatible: callers that don't pass it observe identical behaviour.
   */
  onChange?: (codedText: string, spans: SpanInfo[]) => void;
  /**
   * Editing in place: the codes that are missing from the text, instead of the
   * palette of all of them, and no preview.
   */
  compact?: boolean;
  /**
   * The target locale being typed, so the editable surface itself lays out
   * right-to-left for Arabic/Hebrew/… — without it the cursor and every
   * keystroke behave as if the translator were typing English.
   */
  locale?: string;
  /** Optional ref receiving the imperative `InlineCodeEditorHandle`. */
  handleRef?: React.Ref<InlineCodeEditorHandle>;
  /**
   * Focus the editor when it mounts. Defaults to true, for an editor opened to
   * type in; a surface that shows the editor beside keyboard navigation (a
   * review queue's j/k) passes false, so loading the next unit leaves focus
   * where the reader had it.
   */
  autoFocus?: boolean;
}

/** Read the Lexical editor state and convert to coded text + spans. */
function editorStateToCodedText(root: ReturnType<typeof $getRoot>): {
  codedText: string;
  spans: SpanInfo[];
} {
  const segments: CodedSegment[] = [];
  const paragraphs = root.getChildren();

  paragraphs.forEach((paragraph, pIdx) => {
    if (pIdx > 0) {
      segments.push({ type: "text", value: "\n" });
    }
    if (!$isElementNode(paragraph)) return;
    const children = paragraph.getChildren();
    for (const child of children) {
      if ($isTagChipNode(child)) {
        segments.push({ type: "tag", spanInfo: child.getSpanInfo() });
      } else {
        const text = child.getTextContent();
        if (text) {
          segments.push({ type: "text", value: text });
        }
      }
    }
  });

  return segmentsToCodedText(segments);
}

/** Plugin that handles Enter/Escape keys and auto-focus. */
function KeyHandlerPlugin({
  onSave,
  onCancel,
  autoFocus,
}: {
  onSave: () => void;
  onCancel: () => void;
  autoFocus: boolean;
}) {
  const [editor] = useLexicalComposerContext();

  useEffect(() => {
    const unregEnter = editor.registerCommand(
      KEY_ENTER_COMMAND,
      (event: KeyboardEvent | null) => {
        if (event && !event.shiftKey) {
          event.preventDefault();
          // A held Enter saves once. What a save changed on the page has to be
          // read before the next.
          if (!event.repeat) onSave();
          return true;
        }
        return false;
      },
      COMMAND_PRIORITY_HIGH,
    );

    const unregEscape = editor.registerCommand(
      KEY_ESCAPE_COMMAND,
      () => {
        onCancel();
        return true;
      },
      COMMAND_PRIORITY_HIGH,
    );

    return () => {
      unregEnter();
      unregEscape();
    };
  }, [editor, onSave, onCancel]);

  // Auto-focus on mount
  useEffect(() => {
    if (autoFocus) editor.focus();
  }, [editor, autoFocus]);

  return null;
}

/** Plugin that prevents deletion of non-deletable tag chips. */
function TagConstraintPlugin() {
  const [editor] = useLexicalComposerContext();

  useEffect(() => {
    function selectionContainsNonDeletable(): boolean {
      const selection = $getSelection();
      if ($isNodeSelection(selection)) {
        for (const node of selection.getNodes()) {
          if ($isTagChipNode(node) && !isDeletable(node.getSpanInfo())) return true;
        }
      }
      if ($isRangeSelection(selection)) {
        for (const node of selection.getNodes()) {
          if ($isTagChipNode(node) && !isDeletable(node.getSpanInfo())) return true;
        }
      }
      return false;
    }

    const handler = () => selectionContainsNonDeletable();

    const unregBackspace = editor.registerCommand(
      KEY_BACKSPACE_COMMAND,
      handler,
      COMMAND_PRIORITY_CRITICAL,
    );
    const unregDelete = editor.registerCommand(
      KEY_DELETE_COMMAND,
      handler,
      COMMAND_PRIORITY_CRITICAL,
    );
    const unregCut = editor.registerCommand(CUT_COMMAND, handler, COMMAND_PRIORITY_CRITICAL);

    return () => {
      unregBackspace();
      unregDelete();
      unregCut();
    };
  }, [editor]);

  return null;
}

/** Plugin that handles Ctrl+1..9 keyboard shortcuts for tag insertion. */
function TagShortcutPlugin({
  sourceSpans,
  usedSpans,
}: {
  sourceSpans: SpanInfo[];
  usedSpans?: SpanInfo[];
}) {
  const [editor] = useLexicalComposerContext();

  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (!e.ctrlKey && !e.metaKey) return;
      const num = parseInt(e.key, 10);
      if (isNaN(num) || num < 1 || num > sourceSpans.length) return;

      e.preventDefault();
      const span = sourceSpans[num - 1];

      // Block insertion of non-cloneable tags already present in target.
      if (!isCloneable(span) && usedSpans) {
        const key = `${span.type}:${span.span_type}`;
        const usedCount = usedSpans.filter((s) => `${s.type}:${s.span_type}` === key).length;
        const sourceCount = sourceSpans.filter((s) => `${s.type}:${s.span_type}` === key).length;
        if (usedCount >= sourceCount) return;
      }

      editor.update(() => $placeCodes([span]));
    };

    const root = editor.getRootElement();
    if (root) {
      root.addEventListener("keydown", handleKeyDown);
      return () => root.removeEventListener("keydown", handleKeyDown);
    }
  }, [editor, sourceSpans, usedSpans]);

  return null;
}

/** Captures the editor instance into a ref for external use. */
function EditorRefCapture({
  editorRef,
}: {
  editorRef: React.MutableRefObject<LexicalEditor | null>;
}) {
  const [editor] = useLexicalComposerContext();
  useEffect(() => {
    editorRef.current = editor;
  }, [editor, editorRef]);
  return null;
}

/** Plugin that observes editor state changes and extracts current spans/coded text. */
function EditorObserverPlugin({
  sourceSpans,
  onUpdate,
}: {
  sourceSpans: SpanInfo[];
  onUpdate: (codedText: string, spans: SpanInfo[], validation: TagValidationResult) => void;
}) {
  const [editor] = useLexicalComposerContext();

  useEffect(() => {
    return editor.registerUpdateListener(({ editorState }) => {
      // Lexical reports once more as the field leaves the page, which is no edit.
      if (!editor.getRootElement()) return;
      editorState.read(() => {
        const root = $getRoot();
        const { codedText, spans } = editorStateToCodedText(root);
        const validation = validateTags(sourceSpans, spans);
        onUpdate(codedText, spans, validation);
      });
    });
  }, [editor, sourceSpans, onUpdate]);

  return null;
}

/**
 * Rich text editor for translatable content with visual inline code chips.
 *
 * Renders inline formatting (bold, italic, links, placeholders) as visual
 * tag chips — non-technical users see styled indicators, not XML. Uses
 * Lexical under the hood for editing with undo/redo, constraint enforcement,
 * and keyboard shortcuts (Ctrl+1..9 for tag insertion).
 *
 * Enter saves, Escape cancels.
 */
export function InlineCodeEditor({
  initialCodedText,
  initialSpans,
  sourceSpans,
  offeredSpans = sourceSpans,
  onSave,
  onCancel,
  onChange,
  compact,
  locale,
  handleRef,
  autoFocus = true,
}: InlineCodeEditorProps) {
  const editorRef = useRef<LexicalEditor | null>(null);
  const [validation, setValidation] = useState<TagValidationResult | null>(null);
  const [currentSpans, setCurrentSpans] = useState<SpanInfo[]>(initialSpans);
  const [currentCodedText, setCurrentCodedText] = useState(initialCodedText);

  useImperativeHandle(
    handleRef,
    () => ({
      insertText: (text: string) => {
        const editor = editorRef.current;
        if (!editor) return;
        editor.update(() => {
          const selection = $getSelection();
          if ($isRangeSelection(selection)) {
            selection.insertText(text);
          } else {
            // No live selection (editor never focused): insert at the end.
            $getRoot().selectEnd().insertText(text);
          }
        });
        // Hand focus back so the user keeps typing where the text landed.
        editor.focus();
      },
    }),
    [],
  );

  const handleSave = useCallback(() => {
    if (!editorRef.current) return;
    editorRef.current.update(() => {
      const root = $getRoot();
      const { codedText, spans } = editorStateToCodedText(root);
      onSave(codedText, spans);
    });
  }, [onSave]);

  const place = useCallback((codes: PlacedCodes) => {
    const editor = editorRef.current;
    if (!editor) return;
    editor.update(() => $placeCodes(codes));
    editor.focus();
  }, []);

  const handleEditorUpdate = useCallback(
    (codedText: string, spans: SpanInfo[], val: TagValidationResult) => {
      setCurrentCodedText(codedText);
      setCurrentSpans(spans);
      setValidation(val);
      onChange?.(codedText, spans);
    },
    [onChange],
  );

  // Lexical's own reconciler manages the contenteditable root's `dir`
  // *attribute* on every commit (per-node auto-direction detection — see
  // lexical's $getReconciledDirection), so a `dir` prop passed to
  // ContentEditable is silently overwritten on mount. The CSS `direction`
  // *property* is untouched by that reconciler, so it — not the attribute —
  // is what actually keeps this editable right-to-left. `lang` has no such
  // conflict and stays a plain attribute.
  const dirProps = directionAttrs(locale);

  const initialConfig = {
    namespace: "InlineCodeEditor",
    onError: (error: Error) => console.error("Lexical error:", error),
    nodes: [TagChipNode],
    editorState: () => {
      const root = $getRoot();
      const paragraph = $createParagraphNode();

      const segments = parseCodedSegments(initialCodedText, initialSpans);
      for (const seg of segments) {
        if (seg.type === "text") {
          paragraph.append($createTextNode(seg.value));
        } else {
          paragraph.append($createTagChipNode(seg.spanInfo));
        }
      }

      root.append(paragraph);
    },
  };

  return (
    <div style={containerStyle}>
      <LexicalComposer initialConfig={initialConfig}>
        <EditorRefCapture editorRef={editorRef} />
        <RichTextPlugin
          contentEditable={
            <ContentEditable
              style={{ ...editableStyle, direction: dirProps.dir }}
              lang={dirProps.lang}
            />
          }
          ErrorBoundary={LexicalErrorBoundary}
        />
        <HistoryPlugin />
        <KeyHandlerPlugin onSave={handleSave} onCancel={onCancel} autoFocus={autoFocus} />
        <TagConstraintPlugin />
        <TagShortcutPlugin sourceSpans={offeredSpans} usedSpans={currentSpans} />
        <SelectionToolbarPlugin sourceSpans={offeredSpans} usedSpans={currentSpans} />
        <IntellisensePlugin sourceSpans={offeredSpans} usedSpans={currentSpans} />
        <EditorObserverPlugin sourceSpans={sourceSpans} onUpdate={handleEditorUpdate} />
      </LexicalComposer>
      {compact ? (
        <MissingCodes wanted={sourceSpans} held={currentSpans} onPlace={place} />
      ) : (
        <TagPalette
          sourceSpans={offeredSpans}
          onInsert={(span) => place([span])}
          usedSpans={currentSpans}
        />
      )}
      <TagValidationBar validation={compact ? besidesMissing(validation) : validation} />
      {!compact && (
        <InlinePreview codedText={currentCodedText} spans={currentSpans} locale={locale} />
      )}
    </div>
  );
}

/** What is wrong with the codes, without the ones that are missing: a row of their own shows those. */
function besidesMissing(validation: TagValidationResult | null): TagValidationResult | null {
  return (
    validation && {
      ...validation,
      errors: validation.errors.filter(
        (e) => e.type !== "missing_tag" && e.type !== "deleted_non_deletable",
      ),
    }
  );
}

const containerStyle: React.CSSProperties = {
  display: "flex",
  flexDirection: "column",
  width: "100%",
};

const editableStyle: React.CSSProperties = {
  width: "100%",
  minHeight: 44,
  padding: "6px 8px",
  backgroundColor: "var(--bg-tertiary)",
  border: "1px solid var(--accent)",
  borderRadius: 4,
  color: "var(--text-primary)",
  fontSize: 14,
  lineHeight: 1.5,
  outline: "none",
  fontFamily: "inherit",
  boxSizing: "border-box",
};
