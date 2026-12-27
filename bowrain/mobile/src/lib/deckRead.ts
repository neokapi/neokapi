// How a review deck is read: one definition for the deck screen and for the
// cards loaded ahead (loadAhead.ts), so both use the same place in the cache.
import type { BowrainClient, CoAuthored, ProjectScope } from "@neokapi/bowrain-client";
import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";

import { collectionsKey } from "./deckCollections";

/** The cards on one page of a deck. */
const PAGE = 50;

/** What narrows a deck. A deck of a whole language has none of it. */
export interface DeckFilter {
  /** A collection's id, or "" for the texts in no collection. */
  collection?: string;
  rule?: string;
  pinned?: string;
  coauthored?: CoAuthored;
}

export function deckRead(
  client: BowrainClient,
  scope: ProjectScope,
  locale: string,
  { collection, rule, pinned, coauthored }: DeckFilter = {},
) {
  return infiniteQueryOptions({
    queryKey: [
      "deck",
      scope.workspace,
      scope.project,
      locale,
      collection ?? null,
      rule ?? null,
      pinned ?? null,
      coauthored ?? null,
    ],
    queryFn: ({ pageParam, signal }) =>
      client.with({ signal }).deck(scope, locale, {
        limit: PAGE,
        cursor: pageParam,
        collection,
        rule,
        pinned,
        coauthored,
      }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.nextCursor,
  });
}

/** The deck by page, which the screen offers beside the cards. */
export function deckPagesRead(
  client: BowrainClient,
  scope: ProjectScope,
  locale: string,
  { collection, sample = false }: { collection?: string; sample?: boolean } = {},
) {
  return queryOptions({
    queryKey: ["deck-pages", scope.workspace, scope.project, locale, collection ?? null, sample],
    queryFn: ({ signal }) =>
      client.with({ signal }).deckPages(scope, locale, { collection, sample }),
  });
}

/** The collections of a language with their counts. */
export function collectionsRead(client: BowrainClient, scope: ProjectScope, locale: string) {
  return queryOptions({
    queryKey: collectionsKey(scope.workspace, scope.project, locale),
    queryFn: ({ signal }) => client.with({ signal }).deckCollections(scope, locale),
  });
}

/** The document around a text, in one language. */
export function reviewContainerKey(scope: ProjectScope, blockId: string, locale: string) {
  return ["review-container", scope.workspace, scope.project, blockId, locale] as const;
}

/** What a card's details show: where the text is used, its history, its terms. */
export function reviewContextKey(scope: ProjectScope, blockId: string, locale: string) {
  return ["review-context", scope.workspace, scope.project, blockId, locale] as const;
}
