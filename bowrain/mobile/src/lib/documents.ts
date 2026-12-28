// A project's files, page by page as the list scrolls, and the words that name
// one: its own name, and the folder it sits in below what every file shares.
import type {
  DeckCard,
  DocumentList,
  ProjectDocument,
  ProjectScope,
} from "@neokapi/bowrain-client";
import { useInfiniteQuery } from "@tanstack/react-query";
import { router } from "expo-router";

import { useAuth } from "./auth";
import { rememberOpened } from "./lastOpened";

/** The query key of a project's files, narrowed to a collection when one is given. */
export function documentsKey(scope: ProjectScope, collection?: string) {
  return ["documents", scope.workspace, scope.project, collection ?? null] as const;
}

/** A project's files, by name; asked for once `enabled`. */
export function useDocuments(scope: ProjectScope, collection: string | undefined, enabled = true) {
  const { client } = useAuth();
  return useInfiniteQuery({
    queryKey: documentsKey(scope, collection),
    initialPageParam: 0,
    queryFn: ({ pageParam, signal }): Promise<DocumentList> =>
      client.with({ signal }).documents(scope, { collection, offset: pageParam }),
    getNextPageParam: (last) => last.nextOffset,
    enabled,
  });
}

/**
 * The files of every page read so far, each once: a file added while the list
 * is read moves the ones after it into the next page.
 */
export function documentsOf(pages: DocumentList[] | undefined): ProjectDocument[] {
  const seen = new Set<string>();
  return (pages ?? []).flatMap((p) => p.documents).filter((d) => !seen.has(d.id) && seen.add(d.id));
}

/** A file's own name and the folder it sits in, below the folder every file shares. */
export function documentName(path: string, base: string): { name: string; folder: string } {
  const shown = base && path.startsWith(base) ? path.slice(base.length) : path;
  const cut = shown.lastIndexOf("/");
  return { name: shown.slice(cut + 1), folder: cut < 0 ? "" : shown.slice(0, cut) };
}

/** Opens the text of a card in its document, over the screen that shows the card. */
export function openText(
  scope: ProjectScope,
  card: Pick<DeckCard, "item" | "blockId"> & { locale?: string },
  locales = card.locale ? [card.locale] : [],
): void {
  router.push({
    pathname: "/[ws]/[project]/document",
    params: {
      ws: scope.workspace,
      project: scope.project,
      item: card.item,
      unit: card.blockId,
      locales: locales.join(","),
      locale: card.locale,
    },
  });
}

/** Opens a file in the Content tab, readable in the languages it is translated into. */
export function openDocument(ws: string, project: string, doc: ProjectDocument): void {
  rememberOpened("content", { ws, project, item: doc.item, locales: doc.locales });
  router.push({
    pathname: "/content/[ws]/[project]/document",
    params: { ws, project, item: doc.item, locales: doc.locales.join(",") },
  });
}
