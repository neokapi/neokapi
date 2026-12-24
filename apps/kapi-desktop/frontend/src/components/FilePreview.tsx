import { useMemo, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { PenLine } from "lucide-react";
import { Button } from "@neokapi/ui-primitives";
import { FilePreview as PreviewSheet, ownBytes } from "@neokapi/ui-primitives/preview";
import type { ContentTree, ContentNode, PreviewHighlights } from "@neokapi/ui-primitives/preview";
import { t } from "@neokapi/i18n-react/runtime";
import { api } from "../hooks/useApi";
import { type ChangePort, UnitEditSection } from "@neokapi/editor";
import { tabChanges } from "../lib/changes";
import { qk } from "../lib/queryKeys";

// collectMediaNodes walks the tree for media nodes that carry a resolvable URI
// (the image/audio/video readers emit the asset by URI). Each needs its bytes
// served to the frontend before the viewer can render it.
function collectMediaNodes(tree: ContentTree): ContentNode[] {
  const out: ContentNode[] = [];
  const walk = (n: ContentNode) => {
    if (n.kind === "media" && n.media?.uri) out.push(n);
    n.children?.forEach(walk);
  };
  tree.root.forEach(walk);
  return out;
}

// unitKeyForBlock maps a block's id onto the key the shared sheet addresses a
// unit by (convergence.BlockKey: the reader's name, else the id), which is the
// one index the sheet keeps over the tree. The review queue names a unit by that
// key; a check finding names its block by id, so the id is mapped here, once,
// rather than the sheet growing a second index.
function unitKeyForBlock(tree: ContentTree, blockID: string): string | undefined {
  let found: string | undefined;
  const walk = (n: ContentNode) => {
    if (found !== undefined) return;
    if (n.kind === "block" && n.id === blockID) {
      found = n.name || n.id;
      return;
    }
    n.children?.forEach(walk);
  };
  tree.root.forEach(walk);
  return found;
}

// targetLocales lists the target locales the tree's blocks carry, the
// editions the document view can show beside the source.
function targetLocales(tree: ContentTree): string[] {
  const out = new Set<string>();
  const walk = (n: ContentNode) => {
    if (n.kind === "block") for (const loc of Object.keys(n.targets ?? {})) out.add(loc);
    n.children?.forEach(walk);
  };
  tree.root.forEach(walk);
  return [...out].sort();
}

export interface FilePreviewProps {
  /** Tab ID of the open project (used for the inspect bindings). */
  tabID: string;
  /**
   * Absolute path of the file to preview. When null the sheet is closed.
   * Setting it (re)opens the sheet and triggers a fresh inspect.
   */
  filePath: string | null;
  /** Short label shown in the header (e.g. the relative path). */
  filename: string;
  /** Called when the user dismisses the sheet. */
  onClose: () => void;
  /**
   * When set, `filePath` is treated as an archive container and only this inner
   * entry is previewed (via InspectArchiveEntry) — the desktop equivalent of the
   * `archive.zip!entry` locator. Unset previews the whole file.
   */
  entryPath?: string | null;
  /**
   * Pre-loaded ContentTree for Storybook/tests, skipping the backend call.
   * When set, `filePath` only needs to be non-null to open the sheet.
   */
  tree?: ContentTree;
  /**
   * Open the document at one unit: the block with this key is marked, scrolled
   * into view, and named in the header. The key is the one a queue addresses a
   * unit by (`convergence.BlockKey`).
   */
  focusKey?: string | null;
  /**
   * Open the document at one block by the id the engine gave it, which is how
   * a check finding names its block. The block's unit key is read off the tree
   * once it has loaded; `focusKey` wins when both are given.
   */
  focusBlockID?: string | null;
  /**
   * Review state per unit key, drawn on each block as `data-review-state` and a
   * marker class. The reader sees where the decisions stand across the file
   * while reading it.
   */
  unitStates?: Record<string, string>;
  /**
   * Spans to mark on the document, by block id: a check finding's run anchor on
   * the side it addresses, in the finding's tone.
   */
  highlights?: PreviewHighlights;
  /** What is said about the focused unit beside its key: a finding's severity and message. */
  focusNote?: ReactNode;
  /** Label for the button that returns the reader where they came from. */
  backLabel?: string;
  /** Which side the document opens on: the source, or a target locale key. */
  side?: string;
  /**
   * The change service an edit made in the document is sent to
   * (Storybook/tests pass an in-memory one); defaults to the tab's.
   */
  changes?: ChangePort;
}

// FilePreview is the desktop's project-content preview surface. It binds the
// shared preview sheet (`@neokapi/ui-primitives/preview`) to the desktop's full
// native engine: InspectFileAnnotated supplies the tree, MediaDataURL serves the
// bytes behind each media node, and WrittenBackFile answers the keyed reading's
// File view. The sheet itself — header, states, focus row and the DocumentViewer
// body — is the same one the platform reads a file in.
//
// The tree carries the project's real terminology, voice-vocabulary and check
// overlays; the viewer's annotation highlighting draws them on the rendered
// document. Committed targets from the project (translated/merged sibling files)
// ride along, so the source↔target toggle works whenever a translation exists.
//
// A host that arrives here to look at one unit passes `focusKey`, and the sheet
// opens at that block with the review states of the file's other units drawn
// alongside it. Every decision stays on the surface the reader came from.
//
// The document can be edited a unit at a time: a click on a block in the
// Preview puts it in focus, and Edit opens the unit's source, or the
// translation in view, under the document. The edit is a change set sent with
// the revision it read (UnitEditSection), so the view only draws and the
// change service commits; the document is inspected again once it lands.
export function FilePreview({
  tabID,
  filePath,
  filename,
  onClose,
  entryPath,
  tree: presetTree,
  focusKey,
  focusBlockID,
  unitStates,
  highlights,
  focusNote,
  backLabel,
  side,
  changes,
}: FilePreviewProps) {
  const client = useMemo(() => changes ?? tabChanges(tabID), [changes, tabID]);
  const queryClient = useQueryClient();
  // Inspect the file (or one archive entry) and serve any media bytes in a single
  // query fn — the Wails bindings are the data source, react-query owns caching.
  const previewQuery = useQuery({
    queryKey: entryPath
      ? qk.inspectArchiveEntry(tabID, filePath ?? "", entryPath)
      : qk.inspectFile(tabID, filePath ?? "", true),
    enabled: !!filePath && !presetTree,
    queryFn: async () => {
      const json = entryPath
        ? await api.inspectArchiveEntry(tabID, filePath!, entryPath)
        : await api.inspectFileAnnotated(tabID, filePath!);
      if (!json) {
        return { tree: null as ContentTree | null, mediaUrls: {} as Record<string, string> };
      }
      const parsed = JSON.parse(json) as ContentTree;
      // Serve each media node's bytes so the viewer can render image/audio/video.
      const nodes = collectMediaNodes(parsed);
      let mediaUrls: Record<string, string> = {};
      if (nodes.length > 0) {
        const pairs = await Promise.all(
          nodes.map(async (n) => {
            const url = await api.mediaDataURL(n.media!.uri!);
            return url ? ([n.id, url] as const) : null;
          }),
        );
        mediaUrls = Object.fromEntries(pairs.filter((p): p is [string, string] => p !== null));
      }
      return { tree: parsed, mediaUrls };
    },
  });

  // The written-back file behind the preview's File view. Catalog formats read
  // as a key table, and a reader looking at keys can ask what the file itself
  // will look like. Fetched only when asked for: it re-reads the source and
  // applies the stored targets.
  const [codeWanted, setCodeWanted] = useState(false);
  const codeLocale = side && side !== "source" ? side : "";
  const codeQuery = useQuery({
    queryKey: qk.writtenBackFile(tabID, filePath ?? "", codeLocale),
    enabled: codeWanted && !!filePath && !entryPath,
    queryFn: () => api.writtenBackFile(tabID, filePath!, codeLocale),
  });

  const tree = presetTree ?? previewQuery.data?.tree ?? null;
  const mediaUrls = previewQuery.data?.mediaUrls ?? {};

  // The unit to open at, by the key the sheet addresses it with. A block named
  // by id reads as its id until the tree arrives, and stays its id when the
  // tree does not hold it, which the sheet then says.
  // A block the reader picks in the Preview takes the focus, for editing.
  const [picked, setPicked] = useState<string | null>(null);
  const [editing, setEditing] = useState(false);
  const focus = useMemo(() => {
    if (picked) return picked;
    if (focusKey) return focusKey;
    if (!focusBlockID) return focusKey;
    return (tree ? unitKeyForBlock(tree, focusBlockID) : undefined) ?? focusBlockID;
  }, [picked, focusKey, focusBlockID, tree]);
  // A language the project translates into is editable before the file holds
  // a translation in it, so its first translation is written here too.
  const projectQuery = useQuery({
    queryKey: qk.project(tabID),
    queryFn: () => api.getProject(tabID),
    enabled: !!tabID,
  });
  const declared = projectQuery.data?.defaults?.target_languages;
  const editSides = useMemo(
    () => [
      "source",
      ...new Set([...(tree ? targetLocales(tree) : []), ...(declared ?? [])].sort()),
    ],
    [tree, declared],
  );
  const canEdit = !!filePath && !entryPath && !!focus;
  const loading = !presetTree && !!filePath && previewQuery.isLoading;
  const error = previewQuery.error
    ? previewQuery.error instanceof Error
      ? previewQuery.error.message
      : String(previewQuery.error)
    : // A null inspect result (no Wails runtime) resolves successfully but empty.
      !presetTree && previewQuery.isSuccess && previewQuery.data.tree === null
      ? "Preview is unavailable in this environment."
      : null;

  return (
    <PreviewSheet
      open={!!filePath}
      onClose={onClose}
      filename={filename}
      description="Structure, vocabulary and check annotations, and source ↔ target."
      tree={tree}
      loading={loading}
      loadingLabel={t("Inspecting {filename}…", { filename })}
      error={error}
      focusKey={focus}
      unitStates={unitStates}
      highlights={highlights}
      focusNote={
        // The focus row draws only when there is something to say in it, so a
        // file opened whole keeps the sheet it had.
        canEdit && !editing ? (
          <>
            {focusNote}
            <Button
              variant="outline"
              size="xs"
              onClick={() => setEditing(true)}
              data-slot="file-preview-edit"
            >
              <PenLine size={12} />
              {t("Edit")}
            </Button>
          </>
        ) : (
          focusNote
        )
      }
      backLabel={backLabel}
      actions={
        canEdit && editing && filePath && focus ? (
          <UnitEditSection
            key={focus}
            client={client}
            doc={filePath}
            unitKey={focus}
            side={side ?? "source"}
            sides={editSides}
            onClose={() => setEditing(false)}
            onApplied={() =>
              queryClient.invalidateQueries({ queryKey: qk.inspectFile(tabID, filePath, true) })
            }
          />
        ) : undefined
      }
      viewer={{
        resolveMediaUrl: (node) => mediaUrls[node.id] ?? ownBytes(node.media?.uri),
        defaultSide: side,
        onSelectBlock: (id) => {
          if (tree) setPicked(unitKeyForBlock(tree, id) ?? id);
        },
        code: entryPath
          ? undefined
          : {
              ...(codeQuery.data != null ? { text: codeQuery.data } : {}),
              filename: codeLocale ? `${filename} (${codeLocale})` : filename,
              loading: codeQuery.isFetching,
              ...(codeQuery.error
                ? {
                    error:
                      codeQuery.error instanceof Error
                        ? codeQuery.error.message
                        : String(codeQuery.error),
                  }
                : {}),
              onRequest: () => setCodeWanted(true),
            },
      }}
    />
  );
}
