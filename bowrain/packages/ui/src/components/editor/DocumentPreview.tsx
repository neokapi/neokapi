import { useState, useEffect, useLayoutEffect, useMemo, useRef, useCallback } from "react";
import { useQuery } from "@tanstack/react-query";
import { FormatPreview, extOf } from "@neokapi/ui-primitives/preview";
import type { BlockAttrs } from "@neokapi/ui-primitives/preview";
import { useEditorApi } from "../../hooks/useEditorApi";
import { useLocales } from "../../hooks/useLocales";
import { useStream } from "../../context/StreamContext";
import { useWorkspace } from "../../context/WorkspaceContext";
import type { BlockInfo } from "../../types/api";
import type { PreviewContentMode } from "./visual-editor-types";
import {
  CODE_KIND_WORDS,
  humanCodeName,
  otherBranch,
  pageTexts,
  placeholderWord,
  projectRuns,
  type ModelRunSpec,
  type PageTexts,
  type Run,
} from "@neokapi/kapi-format";
import {
  sourceRuns,
  targetRuns,
  getTargetText,
  pseudoAccent,
  pseudoTranslate,
  pseudoWrap,
} from "@neokapi/editor";
import { blocksToContentTree } from "../../preview/toContentTree";
import { cn } from "@neokapi/ui-primitives";
import { Languages } from "../icons";

/** How many blocks one page of the preview's document fetch carries. */
const PREVIEW_PAGE_SIZE = 500;

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

/** Escape the characters that would otherwise be read as markup. */
function escapeHTML(text: string): string {
  return text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

/** Whether a code's native data is an HTML tag, which the preview can render as itself. */
function isTag(data: string): boolean {
  return /^<\/?[A-Za-z][^<>]*>$/.test(data.trim());
}

/** A placeholder the preview cannot render as markup: the text a page shows for it, else a named chip. */
function placeholderHTML(ph: Parameters<typeof placeholderWord>[0], texts: PageTexts): string {
  const page = texts(ph);
  if (page !== undefined) return escapeHTML(page);
  return `<span class="neokapi-var">${escapeHTML(placeholderWord(ph, texts))}</span>`;
}

/**
 * A run sequence as display HTML: text escaped, each inline code rendered as
 * the HTML tag it is, a subblock reference named, and a plural or select read
 * as its `other` branch. A code whose native form is not an HTML tag (a JSX
 * variable's `{serverURL}`, markdown's `**`) is never printed: a placeholder
 * shows as a named chip, and a pair's content reads as plain text. Every run
 * kind is answered, so a code is never closed over.
 */
const displayHTML = (texts: PageTexts): ModelRunSpec<string> => ({
  text: (r) => escapeHTML(r.text),
  ph: (r) => (isTag(r.ph.data) ? r.ph.data : placeholderHTML(r.ph, texts)),
  pcOpen: (r) => (isTag(r.pcOpen.data) ? r.pcOpen.data : ""),
  pcClose: (r) => (isTag(r.pcClose.data) ? r.pcClose.data : ""),
  sub: (r) => escapeHTML(humanCodeName(r.sub.equiv) ?? CODE_KIND_WORDS.content),
  plural: (r) => runsToHTML(otherBranch(r.plural.forms as Record<string, Run[]>)),
  select: (r) => runsToHTML(otherBranch(r.select.cases)),
  fallback: () => "",
});

/** The same reading with each text run pseudo-translated; the codes stay as they are. */
const pseudoHTML = (texts: PageTexts): ModelRunSpec<string> => ({
  ...displayHTML(texts),
  text: (r) => escapeHTML(pseudoAccent(r.text)),
  plural: (r) => runsToPseudoHTML(otherBranch(r.plural.forms as Record<string, Run[]>)),
  select: (r) => runsToPseudoHTML(otherBranch(r.select.cases)),
});

function runsToPseudoHTML(runs: readonly Run[]): string {
  return projectRuns(runs, pseudoHTML(pageTexts(runs))).join("");
}

function runsToHTML(runs: readonly Run[]): string {
  return projectRuns(runs, displayHTML(pageTexts(runs))).join("");
}

/** A block's source as pseudo-translated display HTML. */
function pseudoBlockToHTML(block: BlockInfo): string {
  return pseudoWrap(runsToPseudoHTML(sourceRuns(block)));
}

/** A block's source as display HTML. */
function sourceBlockToHTML(block: BlockInfo): string {
  return runsToHTML(sourceRuns(block));
}

/** A locale's target as display HTML; a block with no translation there is empty. */
function targetBlockToHTML(block: BlockInfo, locale: string): string {
  return runsToHTML(targetRuns(block, locale));
}

/**
 * The key a block is marked by inside the rendered document: its durable key.
 *
 * The store gives each block a row id and keeps its durable key
 * (`convergence.BlockKey`: the key an upload or a push resolved, else the
 * reader's name, else the reader's id) as `source_id`. The server renders the
 * document with each `<kat-block>` marked by that same key
 * (`core/editor.BuildPreview`). So every message to the document names a block
 * by `source_id`, and every message from it is read back to a row id.
 *
 * A mismatch is silent: `postMessage` has no delivery receipt, and a
 * `querySelector` that finds nothing raises no error. The document then keeps
 * its source while the surface shows the update as done.
 *
 * A block with no `source_id` is a row stored without an item, which no
 * document marks; it falls back to its row id.
 */
export function blockKeyOf(block: BlockInfo): string {
  return block.source_id || block.id;
}

/** Both directions of the row id ↔ document key translation, built once. */
export function idTranslation(blocks: BlockInfo[]) {
  const toDocument = new Map<string, string>();
  const toBlock = new Map<string, string>();
  for (const b of blocks) {
    const docId = blockKeyOf(b);
    toDocument.set(b.id, docId);
    toBlock.set(docId, b.id);
  }
  return { toDocument, toBlock };
}

/**
 * The item's blocks for the preview, in one paged fetch per (item, locale) and
 * cached for as long as the surface keeps asking. The iframe covers the whole
 * document, so this is the document — never a request per block.
 */
export function useDocumentBlocks(projectId: string, itemName: string, targetLocale: string) {
  const { getFileBlocks } = useEditorApi();
  const { activeStream } = useStream();
  const { activeWorkspace } = useWorkspace();
  return useQuery({
    queryKey: [
      "preview-blocks",
      activeWorkspace?.slug ?? "",
      projectId,
      activeStream,
      itemName,
      targetLocale,
    ],
    queryFn: async (): Promise<BlockInfo[]> => {
      const all: BlockInfo[] = [];
      for (let offset = 0; ; offset += PREVIEW_PAGE_SIZE) {
        const page = await getFileBlocks(projectId, itemName, {
          locale: targetLocale,
          limit: PREVIEW_PAGE_SIZE,
          offset,
        });
        all.push(...(page ?? []));
        if (!page || page.length < PREVIEW_PAGE_SIZE) break;
      }
      return all;
    },
    staleTime: 30_000,
  });
}

/**
 * The marker `core/editor`'s fallback preview builders put on their container:
 * the response is a plain listing of the item's blocks, not the format's own
 * rendering, because no reader supplied PreviewHTML for it. See
 * `genericPreviewOpen` in core/editor/preview_generic.go.
 */
const GENERIC_PREVIEW_MARKER = 'data-kat-preview="generic"';

/** The synthetic locale the pseudo-translated reading is projected under. */
const PSEUDO_LOCALE = "__pseudo";

/**
 * ContentPreview renders the item from the content model rather than from
 * server HTML — the reading used when the server has no format-aware preview to
 * give. The shared preview kit lays the blocks out by their structure and marks
 * their entities and findings inline, which a monospace listing of expanded
 * coded text cannot do.
 *
 * It keeps the iframe path's contract with the visual editor: clicking a block
 * selects it, and in inline mode the selected block opens a gap the editor card
 * drops into, with the gap's position and the document's height reported back.
 */
function ContentPreview({
  blocks,
  itemName,
  sourceLocale,
  targetLocale,
  side,
  selectedBlockId,
  revealBlockId,
  onBlockSelect,
  spacerHeight,
  onContentHeight,
  onSpacerPosition,
}: {
  blocks: BlockInfo[];
  itemName: string;
  sourceLocale?: string;
  targetLocale: string;
  side: "source" | "target" | "pseudo";
  selectedBlockId?: string;
  /** A block to scroll into view once it is on the page. */
  revealBlockId?: string;
  onBlockSelect: (blockId: string) => void;
  spacerHeight?: number;
  onContentHeight?: (h: number) => void;
  onSpacerPosition?: (y: number) => void;
}) {
  const rootRef = useRef<HTMLDivElement>(null);
  // The element currently holding the editor gap, so it can be released when
  // the selection moves.
  const spacedRef = useRef<HTMLElement | null>(null);

  // Pseudo-translation is generated here, so it travels as one more target
  // locale the kit can render — the projection stays the only place a block
  // becomes a content node.
  const projected = useMemo(() => {
    if (side !== "pseudo") return blocks;
    return blocks.map((block) => ({
      ...block,
      targets: { ...block.targets, [PSEUDO_LOCALE]: pseudoTranslate(block.source) },
    }));
  }, [blocks, side]);

  const tree = useMemo(
    () => blocksToContentTree(projected, { format: extOf(itemName), name: itemName, sourceLocale }),
    [projected, itemName, sourceLocale],
  );

  const blockAttrs = useCallback(
    (id: string): BlockAttrs => ({ "data-testid": `preview-block-${id}` }),
    [],
  );

  const report = useCallback(() => {
    const root = rootRef.current;
    if (!root) return;
    onContentHeight?.(root.scrollHeight);
  }, [onContentHeight]);

  useLayoutEffect(() => {
    const root = rootRef.current;
    if (!root) return;
    if (spacedRef.current) {
      spacedRef.current.style.marginBottom = "";
      spacedRef.current = null;
    }
    const el =
      selectedBlockId && spacerHeight
        ? root.querySelector<HTMLElement>(`[data-block-id="${CSS.escape(selectedBlockId)}"]`)
        : null;
    if (el && spacerHeight) {
      el.style.marginBottom = `${spacerHeight}px`;
      spacedRef.current = el;
      const top = el.getBoundingClientRect().bottom - root.getBoundingClientRect().top;
      onSpacerPosition?.(top + root.scrollTop);
    }
    report();
  }, [selectedBlockId, spacerHeight, onSpacerPosition, report, tree]);

  // Scroll a block the surface opened the document at into view, once its
  // element is on the page.
  useEffect(() => {
    const root = rootRef.current;
    if (!root || !revealBlockId) return;
    const el = root.querySelector<HTMLElement>(`[data-block-id="${CSS.escape(revealBlockId)}"]`);
    el?.scrollIntoView?.({ block: "center" });
  }, [revealBlockId, tree]);

  useEffect(() => {
    const root = rootRef.current;
    if (!root || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(report);
    observer.observe(root);
    return () => observer.disconnect();
  }, [report]);

  return (
    <div
      ref={rootRef}
      // The container is the document's own surface, so it takes the colour the
      // preview kit paints its page with. Left as the app's card, a document
      // shorter than the pane showed the card below the page — invisible in a
      // light theme, a hard edge in a dark one.
      className="relative h-full w-full overflow-auto rounded-lg border border-border bg-[var(--kapi-preview-bg,#fff)] px-6 py-5"
      data-testid="preview-content"
    >
      <FormatPreview
        tree={tree}
        side={side === "source" ? "source" : side === "pseudo" ? PSEUDO_LOCALE : targetLocale}
        onSelectBlock={onBlockSelect}
        selectedBlockId={selectedBlockId}
        blockAttrs={blockAttrs}
        reducedMotion
      />
    </div>
  );
}

interface DocumentPreviewProps {
  projectId: string;
  itemName: string;
  /** The project's source language, for the content-model fallback preview's direction. */
  sourceLocale?: string;
  targetLocale: string;
  selectedBlockId?: string;
  /**
   * A block to open the document at, by its document key (blockKeyOf). The
   * document scrolls to it and shows it selected, unless selectedBlockId
   * names another.
   */
  focusBlockKey?: string;
  onBlockSelect: (blockId: string) => void;
  /**
   * Blocks the surface already holds — its in-progress edits. They overlay the
   * document the preview fetches for itself, so a save shows immediately
   * without narrowing the preview to whatever the surface has loaded.
   */
  blocks?: BlockInfo[];
  previewContentMode?: PreviewContentMode;
  // Inline mode props
  spacerHeight?: number;
  onContentHeight?: (h: number) => void;
  onSpacerPosition?: (y: number) => void;
}

export function DocumentPreview({
  projectId,
  itemName,
  sourceLocale,
  targetLocale,
  selectedBlockId: selectedProp,
  focusBlockKey,
  onBlockSelect,
  blocks = [],
  previewContentMode,
  spacerHeight,
  onContentHeight,
  onSpacerPosition,
}: DocumentPreviewProps) {
  const [previewHTML, setPreviewHTML] = useState<string>("");
  const [loading, setLoading] = useState(true);
  const [iframeReady, setIframeReady] = useState(false);
  const [internalMode, setInternalMode] = useState<"source" | "target">("source");
  const [hovered, setHovered] = useState(false);
  const [iframeContentHeight, setIframeContentHeight] = useState<number>(0);
  const iframeRef = useRef<HTMLIFrameElement>(null);
  const { renderDocumentPreview } = useEditorApi();

  const { getDisplayName } = useLocales();

  // The document's blocks, plus the surface's edited copies on top.
  const { data: documentBlocks } = useDocumentBlocks(projectId, itemName, targetLocale);
  const contentBlocks = useMemo(() => {
    const byId = new Map((documentBlocks ?? []).map((b) => [b.id, b]));
    for (const b of blocks) byId.set(b.id, b);
    return [...byId.values()];
  }, [documentBlocks, blocks]);

  // The block ↔ document id translation for the blocks now on screen. Rebuilt
  // with them, because a document that changed is a document whose markers did.
  const blockIds = useMemo(() => idTranslation(contentBlocks), [contentBlocks]);
  // A block named by its document key is selected once the document's blocks
  // say which row it is.
  const focusedId = focusBlockKey ? blockIds.toBlock.get(focusBlockKey) : undefined;
  const selectedBlockId = selectedProp ?? focusedId;
  const blockIdsRef = useRef(blockIds);
  blockIdsRef.current = blockIds;

  // Inline mode: spacerHeight prop is provided
  const inlineMode = spacerHeight !== undefined;

  // Determine effective mode: controlled via prop, or internal toggle
  const isControlled = previewContentMode !== undefined;
  const showTarget = isControlled ? previewContentMode === "target" : internalMode === "target";
  const showPseudo = isControlled && previewContentMode === "pseudo";

  // How much of the document the chosen locale actually covers. Counted over
  // the translatable blocks only: a block with nothing to translate is not
  // outstanding work, and counting it would report a document that can never
  // reach the whole.
  const coverage = useMemo(() => {
    let total = 0;
    let translated = 0;
    for (const block of contentBlocks) {
      if (block.translatable === false) continue;
      total++;
      if (getTargetText(block, targetLocale).trim()) translated++;
    }
    return { total, translated };
  }, [contentBlocks, targetLocale]);
  const localeName = getDisplayName(targetLocale);

  // Use refs for callback props to avoid re-running effects when they change
  const onBlockSelectRef = useRef(onBlockSelect);
  onBlockSelectRef.current = onBlockSelect;
  const onContentHeightRef = useRef(onContentHeight);
  onContentHeightRef.current = onContentHeight;
  const onSpacerPositionRef = useRef(onSpacerPosition);
  onSpacerPositionRef.current = onSpacerPosition;

  // Load the document in its own language. The reading on screen, a
  // translation or the pseudo one, is filled in block by block below, so a
  // change of language needs no second document.
  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setIframeReady(false);
    renderDocumentPreview(projectId, itemName)
      .then((html) => {
        if (!cancelled) {
          setPreviewHTML(html);
          setLoading(false);
        }
      })
      .catch(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [renderDocumentPreview, projectId, itemName]);

  // Listen for block clicks, iframe ready signal, and content height / spacer position
  useEffect(() => {
    const handleMessage = (e: MessageEvent) => {
      if (e.data?.type === "kat-block-click" && e.data.blockId) {
        // The document names the block it was clicked on; the surface knows it
        // by the store's id. Read through a ref rather than a dependency: this
        // listener is mounted once on purpose, and re-registering it on every
        // block change would drop clicks in the gap.
        const clicked = e.data.blockId as string;
        onBlockSelectRef.current(blockIdsRef.current.toBlock.get(clicked) ?? clicked);
      }
      if (e.data?.type === "kat-iframe-ready") {
        setIframeReady(true);
      }
      if (e.data?.type === "kat-content-height" && typeof e.data.height === "number") {
        setIframeContentHeight(e.data.height);
        onContentHeightRef.current?.(e.data.height);
      }
      if (e.data?.type === "kat-spacer-position" && typeof e.data.y === "number") {
        onSpacerPositionRef.current?.(e.data.y);
        if (typeof e.data.contentHeight === "number") {
          setIframeContentHeight(e.data.contentHeight);
          onContentHeightRef.current?.(e.data.contentHeight);
        }
      }
    };
    window.addEventListener("message", handleMessage);
    return () => window.removeEventListener("message", handleMessage);
  }, []);

  // Fallback: mark ready on iframe load (for previews without kat-iframe-ready)
  const readyTimerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const handleIframeLoad = useCallback(() => {
    clearTimeout(readyTimerRef.current);
    readyTimerRef.current = setTimeout(() => setIframeReady(true), 50);
  }, []);
  // Without this the timer outlives an unmount and sets state on a dead tree.
  useEffect(() => () => clearTimeout(readyTimerRef.current), []);

  // Send selection to iframe when selectedBlockId changes
  useEffect(() => {
    if (!iframeRef.current?.contentWindow || !selectedBlockId || !iframeReady) return;
    iframeRef.current.contentWindow.postMessage(
      {
        type: "kat-select-block",
        blockId: blockIds.toDocument.get(selectedBlockId) ?? selectedBlockId,
        // The block the document was opened at scrolls into view.
        reveal: selectedBlockId === focusedId,
      },
      "*",
    );
  }, [selectedBlockId, iframeReady, blockIds, focusedId]);

  // Tell the document who scrolls. Inline mode grows the frame to the content
  // and scrolls the surrounding page, so the document must not scroll too;
  // every other host gives the frame a fixed height, and there the document is
  // the only thing that can scroll.
  useEffect(() => {
    const cw = iframeRef.current?.contentWindow;
    if (!cw || !iframeReady) return;
    cw.postMessage({ type: "kat-fit-height", fit: inlineMode }, "*");
  }, [iframeReady, inlineMode]);

  // Send spacer insert/remove messages in inline mode
  useEffect(() => {
    const cw = iframeRef.current?.contentWindow;
    if (!cw || !iframeReady) return;

    if (inlineMode && selectedBlockId && spacerHeight > 0) {
      cw.postMessage(
        {
          type: "kat-insert-spacer",
          blockId: blockIds.toDocument.get(selectedBlockId) ?? selectedBlockId,
          height: spacerHeight,
        },
        "*",
      );
    } else {
      cw.postMessage({ type: "kat-remove-spacer" }, "*");
    }
  }, [selectedBlockId, spacerHeight, iframeReady, inlineMode, blockIds]);

  // Push target/source/pseudo content into the iframe when the mode or the
  // blocks change. Every mode sends HTML with the block's inline codes expanded
  // through its spans, so markup like <code> renders in source, pseudo and
  // target alike; a locale with no target falls back to the source.
  useEffect(() => {
    const cw = iframeRef.current?.contentWindow;
    if (!cw || !iframeReady) return;

    for (const block of contentBlocks) {
      const html = showPseudo
        ? pseudoBlockToHTML(block)
        : showTarget && getTargetText(block, targetLocale)
          ? targetBlockToHTML(block, targetLocale)
          : sourceBlockToHTML(block);
      cw.postMessage({ type: "kat-update-block", blockId: blockKeyOf(block), html }, "*");
    }
  }, [showTarget, showPseudo, contentBlocks, targetLocale, iframeReady]);

  if (loading) {
    return (
      <div
        className="flex items-center justify-center h-full text-[var(--text-secondary)] text-sm"
        data-testid="preview-loading"
      >
        Loading preview...
      </div>
    );
  }

  if (!previewHTML) {
    return (
      <div
        className="flex items-center justify-center h-full text-[var(--text-secondary)] text-sm"
        data-testid="preview-empty"
      >
        No preview available
      </div>
    );
  }

  return (
    <div
      className="relative flex h-full w-full flex-col gap-2"
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
    >
      {/* Reading a locale the document has not been translated into shows the
          source — a document is still a document with its translation
          outstanding. What it must not do is show the source *silently*, under
          the locale's own name: that reads as a translation that happens to
          match, or as a switch that did nothing. */}
      {showTarget && coverage.total > 0 && coverage.translated < coverage.total && (
        <div
          className="flex items-center gap-2 rounded-md border border-border bg-muted/40 px-3 py-1.5 text-xs text-muted-foreground"
          data-testid="preview-coverage"
        >
          <Languages className="h-3.5 w-3.5 shrink-0" />
          {coverage.translated === 0
            ? `Nothing is translated into ${localeName} yet, so this is the source.`
            : `${coverage.translated} of ${coverage.total} blocks are translated into ${localeName}; the rest read as the source.`}
        </div>
      )}

      {/* The split: a reader-generated preview is the document as its own format
          renders it, and only an iframe can show that faithfully. The server's
          fallback is a listing of the blocks — the content model already says
          everything that listing does, so the kit renders it instead, in the
          app's own type, structure-aware and with the block annotations marked
          where they occur. */}
      {previewHTML.includes(GENERIC_PREVIEW_MARKER) ? (
        <ContentPreview
          blocks={contentBlocks}
          itemName={itemName}
          sourceLocale={sourceLocale}
          targetLocale={targetLocale}
          side={showPseudo ? "pseudo" : showTarget ? "target" : "source"}
          selectedBlockId={selectedBlockId}
          revealBlockId={focusedId}
          onBlockSelect={onBlockSelect}
          spacerHeight={spacerHeight}
          onContentHeight={onContentHeight}
          onSpacerPosition={onSpacerPosition}
        />
      ) : (
        <iframe
          ref={iframeRef}
          srcDoc={previewHTML}
          className="w-full h-full border border-[var(--border)] rounded-lg bg-white"
          style={
            inlineMode && iframeContentHeight > 0 ? { minHeight: iframeContentHeight } : undefined
          }
          sandbox="allow-scripts"
          title="Document Preview"
          data-testid="preview-iframe"
          onLoad={handleIframeLoad}
        />
      )}
      {!isControlled && (
        <div
          className={cn(
            "absolute top-2 right-2 flex gap-1 transition-opacity duration-200",
            hovered ? "opacity-100 pointer-events-auto" : "opacity-0 pointer-events-none",
          )}
          data-testid="preview-overlay"
        >
          <button
            onClick={() => setInternalMode(internalMode === "source" ? "target" : "source")}
            className="px-3 py-1 text-white border-none rounded text-xs font-semibold cursor-pointer shadow-[0_1px_4px_rgba(0,0,0,0.3)]"
            style={{
              backgroundColor: internalMode === "target" ? "var(--accent)" : "rgba(30,30,46,0.85)",
            }}
            data-testid="preview-target-toggle"
          >
            {internalMode === "target" ? "Target" : "Source"}
          </button>
        </div>
      )}
    </div>
  );
}
