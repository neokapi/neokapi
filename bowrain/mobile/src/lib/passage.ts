// A document read as passages (kapi.passage/v1), which is what Bowrain web
// reads: the text around a place, more of it on either side, and what is
// recorded about it. How the pages, the headings of a table and the marks come
// together is the web's too (@neokapi/ui-primitives, components/passage).
import { PASSAGE_MARK_KINDS, type Passage, type PassageAddress } from "@neokapi/contract-types";
import { refusalOf, type ProjectScope } from "@neokapi/bowrain-client";
import { growPassage, markPassage } from "@neokapi/ui-primitives/components/passage/grow.ts";
import {
  addTableHeads,
  tablesWithoutHeads,
} from "@neokapi/ui-primitives/components/passage/tables.ts";
import {
  useInfiniteQuery,
  useQueries,
  useQuery,
  useQueryClient,
  type UseInfiniteQueryResult,
} from "@tanstack/react-query";
import { useEffect, useMemo } from "react";

import { useAuth } from "./auth";
import type { ReadQuery } from "./readState";

/** How many texts to ask for to find the headings of a table. */
const HEAD_ROWS = 40;

const STALE_MS = 60_000;

/** The query key of one document in one reading, opened at one of its texts. */
export function documentKey(scope: ProjectScope, at: PassageAddress) {
  return [
    "document-passage",
    scope.workspace,
    scope.project,
    scope.stream ?? "",
    at.doc,
    at.edition ?? "",
    at.block ?? "",
  ] as const;
}

/** One answer of the server, and whether the text asked for was no longer there. */
interface Page {
  passage: Passage;
  gone?: true;
}

/** The pages of a document as one passage, with its place the one it was opened at. */
export function joinPages(pages: readonly Page[]): Passage | undefined {
  const [first, ...rest] = pages.map((p) => p.passage);
  if (!first) return undefined;
  const whole = rest.reduce((passage, page) => growPassage(passage, page, "after"), first);
  // Only the page the document was opened with names its place.
  const opened = pages.find(({ passage: { units, ref } }) =>
    units.some((u) => ref.block !== undefined && u.ref.block === ref.block),
  );
  return { ...whole, ref: opened?.passage.ref ?? { ...whole.ref, block: undefined } };
}

export interface DocumentRead {
  passage: Passage | undefined;
  /** The units each page begins with, by id. */
  starts: ReadonlySet<string>;
  /** The text asked for has gone, and this is its document from the start. */
  gone: boolean;
  /** The project has no such document, or the reader may not open it. */
  absent: boolean;
  /** Where the reading stands, for what is drawn while there is no passage. */
  pages: ReadQuery & Pick<UseInfiniteQueryResult, "refetch" | "hasNextPage" | "isFetchingNextPage">;
  /** Reads the texts before the first one, where there are any. */
  readBefore?: () => void;
  readAfter?: () => void;
  readingBefore: boolean;
  readingAfter: boolean;
  /** The texts on that side could not be read, so what is here is not all. */
  failedBefore: boolean;
  failedAfter: boolean;
}

/**
 * The document a place is in, read from the place outwards. The text comes
 * first, and what is recorded about it when it has been gathered.
 */
export function useDocument(scope: ProjectScope, at: PassageAddress): DocumentRead {
  const { client } = useAuth();
  const queries = useQueryClient();
  const { workspace, project, stream } = scope;
  const { doc, edition, block } = at;
  const key = useMemo(
    () => documentKey({ workspace, project, stream }, { doc, edition, block }),
    [workspace, project, stream, doc, edition, block],
  );
  const document: PassageAddress = { doc: at.doc, ...(at.edition ? { edition: at.edition } : {}) };

  const pages = useInfiniteQuery({
    queryKey: key,
    initialPageParam: "",
    queryFn: async ({ pageParam: cursor, signal }): Promise<Page> => {
      const c = client.with({ signal });
      if (cursor) return { passage: await c.readPassage(scope, { ref: document, cursor }) };
      try {
        const passage = await c.readPassage(scope, { ref: at, extent: "document", marks: [] });
        return { passage };
      } catch (error) {
        const refusal = refusalOf(error);
        if (!at.block || refusal?.code !== "not_found" || refusal.field !== "block") throw error;
        // Who follows a link to a text of a document wants the document too.
        const passage = await c.readPassage(scope, {
          ref: document,
          extent: "document",
          marks: [],
        });
        return { passage, gone: true };
      }
    },
    getPreviousPageParam: (first) => first.passage.before,
    getNextPageParam: (last) => last.passage.after,
    staleTime: STALE_MS,
  });

  // The text a page continues from has gone, so what is here is out of date.
  const stale = refusalOf(pages.error)?.code === "stale";
  useEffect(() => {
    if (stale) void queries.resetQueries({ queryKey: key, exact: true });
  }, [stale, queries, key]);

  const absent = !pages.data && refusalOf(pages.error)?.code === "not_found";
  const gone = pages.data?.pages.some((p) => p.gone) ?? false;
  const text = useMemo(() => joinPages(pages.data?.pages ?? []), [pages.data]);
  const starts = useMemo(
    () => new Set(pages.data?.pages.flatMap(({ passage: { units } }) => units[0]?.ref.block ?? [])),
    [pages.data],
  );

  // A cell from the middle of a long table means little without the heading of
  // its column.
  const headings = useQueries({
    queries: (text ? tablesWithoutHeads(text) : []).map((table) => ({
      queryKey: [...key, "headings", table.block],
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        client
          .with({ signal })
          .readPassage(scope, { ref: table, extent: "document" as const, limit: HEAD_ROWS }),
      staleTime: STALE_MS,
    })),
    combine: (found) => found.flatMap((q) => (q.data ? [q.data] : [])),
  });

  const marks = useQuery({
    queryKey: [...key, "marks"],
    queryFn: ({ signal }) =>
      client.with({ signal }).readPassage(scope, { ref: gone ? document : at, extent: "document" }),
    enabled: text !== undefined,
    staleTime: STALE_MS,
  });

  const passage = useMemo(() => {
    if (!text) return undefined;
    const headed = headings.reduce(addTableHeads, text);
    if (marks.data) return markPassage(headed, marks.data);
    if (!marks.isError) return headed;
    const unread = PASSAGE_MARK_KINDS.map((kind) => ({ kind, why: "failed" as const }));
    return { ...headed, unread };
  }, [text, headings, marks.data, marks.isError]);

  return {
    passage,
    starts,
    gone,
    absent,
    pages,
    ...(pages.hasPreviousPage && { readBefore: () => void pages.fetchPreviousPage() }),
    ...(pages.hasNextPage && { readAfter: () => void pages.fetchNextPage() }),
    readingBefore: pages.isFetchingPreviousPage,
    readingAfter: pages.isFetchingNextPage,
    failedBefore: pages.isFetchPreviousPageError,
    failedAfter: pages.isFetchNextPageError,
  };
}
