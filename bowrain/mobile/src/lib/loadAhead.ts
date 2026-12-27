// Loads the next review cards, with the document around each, while there is
// a connection, so a session goes on without one. It follows the review inbox:
// each time the inbox is read, what comes next in the languages that wait is
// loaded in the background, a few requests at a time, and only what is not on
// the phone yet. The screens read it from the cache as they read anything else
// (deckRead.ts).
import type {
  BowrainClient,
  DeckCard,
  ProjectScope,
  ReviewHome,
  ReviewInboxLanguage,
} from "@neokapi/bowrain-client";
import {
  focusManager,
  onlineManager,
  useIsRestoring,
  useQueryClient,
  type InfiniteData,
  type QueryClient,
} from "@tanstack/react-query";
import * as Network from "expo-network";
import { useEffect } from "react";

import { useAuth } from "./auth";
import { hidesCard, readLog } from "./decisions";
import {
  collectionsRead,
  deckPagesRead,
  deckRead,
  reviewContainerKey,
  reviewContextKey,
} from "./deckRead";
import { mergePages } from "./deckView";
import { inboxKey } from "./home";
import { getRecentProject, type RecentProject } from "./recentProject";
import { isRefused } from "./refusal";

/** The cards the phone holds ahead of the one on the screen, with their documents. */
export const CARDS_AHEAD = 20;

export interface AheadLimits {
  /** Languages of projects, each with its deck of up to 50 cards. */
  languages: number;
  /** Collections of each language, because the Review tab opens a deck by collection. */
  collections: number;
  /** Cards of the first language whose documents are loaded, and of each other one. */
  first: number;
  others: number;
}

/**
 * A document takes tens of kilobytes, so all of it stays within a few
 * megabytes. On mobile data only the first language is loaded. Low Data Mode is
 * not reported to the app.
 */
export const WIFI: AheadLimits = {
  languages: 3,
  collections: 3,
  first: CARDS_AHEAD,
  others: CARDS_AHEAD / 2,
};
export const MOBILE_DATA: AheadLimits = {
  languages: 1,
  collections: 1,
  first: CARDS_AHEAD / 2,
  others: 0,
};

/** The requests at one time, so a screen the person opens is not held up. */
const AT_ONCE = 3;
/** The wait after the inbox was read, in which the open screen loads first. */
const START_MS = 3_000;
/** The least time between two runs. Each decision reads the inbox again. */
const GAP_MS = 2 * 60_000;
/** A deck read this recently is not read again. */
const DECK_FRESH_MS = 5 * 60_000;
/** A document on the phone for longer than this is loaded again. */
const DOCUMENT_FRESH_MS = 24 * 60 * 60_000;

/** The languages to load, the project the person opened last before the others. */
export function languagesAhead(
  home: ReviewHome | null | undefined,
  recent: RecentProject | null,
): ReviewInboxLanguage[] {
  const waiting = (home?.languages ?? []).filter((l) => l.waiting > 0);
  const isRecent = (l: ReviewInboxLanguage) =>
    l.workspace === recent?.ws && l.project === recent.project;
  return [...waiting.filter(isRecent), ...waiting.filter((l) => !isRecent(l))];
}

/** Runs each load, a few at a time, while `go` holds. */
async function each(loads: (() => Promise<unknown>)[], go: () => boolean): Promise<void> {
  const queue = [...loads];
  const next = async () => {
    for (let load = queue.shift(); load && go(); load = queue.shift()) await load();
  };
  await Promise.all(Array.from({ length: AT_ONCE }, next));
}

const blockOf = (scope: ProjectScope, blockId: string, locale: string) =>
  JSON.stringify([scope.workspace, scope.project, blockId, locale]);

/** The texts decided on this phone. */
function decidedBlocks(qc: QueryClient): Set<string> {
  return new Set(
    readLog(qc)
      .filter(hidesCard)
      .map((e) => blockOf(e.vars.scope, e.vars.card.blockId, e.vars.card.locale)),
  );
}

type DeckData = InfiniteData<{ cards: DeckCard[] }>;
const cardsOf = (deck: DeckData | undefined) =>
  mergePages((deck?.pages ?? []).map((page) => page.cards));

/** Loads one document, unless it is on the phone or the server refused it. */
async function loadDocument(
  qc: QueryClient,
  queryKey: readonly unknown[],
  load: (signal: AbortSignal) => Promise<unknown>,
): Promise<void> {
  if (isRefused(qc.getQueryState(queryKey)?.error)) return;
  await qc.prefetchQuery({
    queryKey,
    queryFn: ({ signal }) => load(signal),
    staleTime: DOCUMENT_FRESH_MS,
    meta: { ahead: true },
  });
}

/** Loads what comes next. It ends early when `go` no longer holds. */
export async function loadAhead(
  qc: QueryClient,
  client: BowrainClient,
  limits: AheadLimits,
  go: () => boolean,
): Promise<void> {
  const languages = languagesAhead(
    qc.getQueryData<ReviewHome | null>(inboxKey),
    getRecentProject(),
  ).slice(0, limits.languages);

  for (const [i, l] of languages.entries()) {
    const scope: ProjectScope = { workspace: l.workspace, project: l.project };
    const fresh = { staleTime: DECK_FRESH_MS };
    const deck = deckRead(client, scope, l.locale);
    const collections = collectionsRead(client, scope, l.locale);
    await each(
      [
        () => qc.prefetchInfiniteQuery({ ...deck, ...fresh }),
        () => qc.prefetchQuery({ ...collections, ...fresh }),
        () => qc.prefetchQuery({ ...deckPagesRead(client, scope, l.locale), ...fresh }),
        () =>
          qc.prefetchQuery({
            queryKey: ["projects", l.workspace],
            queryFn: ({ signal }) => client.with({ signal }).projects(l.workspace),
            ...fresh,
          }),
      ],
      go,
    );
    const byCollection = (qc.getQueryData(collections.queryKey)?.collections ?? [])
      .filter((c) => c.waiting > 0)
      .slice(0, limits.collections)
      .map((c) => deckRead(client, scope, l.locale, { collection: c.collection_id }));
    await each(
      byCollection.map((d) => () => qc.prefetchInfiniteQuery({ ...d, ...fresh })),
      go,
    );

    // The cards the person meets first: the first collection's, then the
    // language's.
    const decided = decidedBlocks(qc);
    const next = mergePages(
      [byCollection[0], deck].map((d) => (d ? cardsOf(qc.getQueryData(d.queryKey)) : [])),
    )
      .filter((c) => !decided.has(blockOf(scope, c.blockId, c.locale)))
      .slice(0, i === 0 ? limits.first : limits.others);
    const documents = next.flatMap((c) => [
      () =>
        loadDocument(qc, reviewContainerKey(scope, c.blockId, c.locale), (signal) =>
          client.with({ signal }).reviewContainer(scope, c.blockId, c.locale),
        ),
      () =>
        loadDocument(qc, reviewContextKey(scope, c.blockId, c.locale), (signal) =>
          client.with({ signal }).reviewContext(scope, c.blockId, c.locale),
        ),
    ]);
    await each(documents, go);
  }
  dropDecided(qc);
}

/**
 * Removes the documents loaded ahead for texts that are decided. One the
 * person opened stays like anything else they opened.
 */
function dropDecided(qc: QueryClient): void {
  const decided = decidedBlocks(qc);
  qc.removeQueries({
    type: "inactive",
    predicate: ({ queryKey, meta }) => {
      if (meta?.ahead !== true) return false;
      const [, workspace, project, blockId, locale] = queryKey as string[];
      return decided.has(blockOf({ workspace, project }, blockId, locale));
    },
  });
}

/** Keeps cards ahead until the returned function is called. */
export function keepAhead(qc: QueryClient, client: BowrainClient): () => void {
  let stopped = false;
  let running = false;
  let last = -Infinity;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const go = () => !stopped && onlineManager.isOnline() && focusManager.isFocused();

  const run = async () => {
    timer = undefined;
    if (!go()) return;
    running = true;
    try {
      const { type } = await Network.getNetworkStateAsync();
      const limits = type === Network.NetworkStateType.CELLULAR ? MOBILE_DATA : WIFI;
      await loadAhead(qc, client, limits, go);
      // A run that was cut short goes on as soon as it can.
      if (go()) last = Date.now();
    } finally {
      running = false;
    }
  };
  const plan = () => {
    if (running || timer !== undefined || stopped || !qc.getQueryData(inboxKey)) return;
    timer = setTimeout(() => void run(), Math.max(START_MS, last + GAP_MS - Date.now()));
  };

  plan();
  const stops = [
    qc.getQueryCache().subscribe((e) => {
      if (e.type !== "updated" || e.action.type !== "success") return;
      if (e.query.queryKey[0] === inboxKey[0]) plan();
    }),
    focusManager.subscribe((focused) => {
      if (focused) plan();
    }),
    onlineManager.subscribe((online) => {
      if (online) plan();
    }),
  ];
  return () => {
    stopped = true;
    clearTimeout(timer);
    for (const stop of stops) stop();
  };
}

/** Keeps cards ahead for the signed-in person. It draws nothing. */
export function LoadAhead(): null {
  const qc = useQueryClient();
  const { client } = useAuth();
  const restoring = useIsRestoring();
  useEffect(() => (restoring ? undefined : keepAhead(qc, client)), [qc, client, restoring]);
  return null;
}
