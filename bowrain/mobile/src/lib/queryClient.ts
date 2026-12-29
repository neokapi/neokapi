// The query client, the server responses it keeps on the device, and the
// signals that tell it when the phone is online and the app is in the
// foreground. Decisions are kept apart from the responses, in
// decisionStore.ts.
import { createAsyncStoragePersister } from "@tanstack/query-async-storage-persister";
import {
  focusManager,
  onlineManager,
  QueryCache,
  QueryClient,
  type DehydrateOptions,
  type Query,
} from "@tanstack/react-query";
import type { PersistedClient, Persister } from "@tanstack/react-query-persist-client";
import * as Network from "expo-network";
import { AppState, Platform } from "react-native";

import { isNetworkError } from "@neokapi/bowrain-client";

import {
  LOG_KEY,
  NOTICES_KEY,
  registerDecisionDefaults,
  releaseDue,
  shouldRetry,
} from "./decisions";
import { UNREADABLE_KEY, UNSAVED_KEY, type DecisionStore } from "./decisionStore";
import { answerShapes } from "./config";
import { serverReach } from "./reachability";
import { isRefused } from "./refusal";
import { RESPONSES_KEY, savedData } from "./savedData";

/** How long an answer of the server stays on the device: a reviewer may be offline for a week. */
export const CACHE_MAX_AGE = 7 * 24 * 60 * 60 * 1000;

/**
 * How much the answers on the device may take, in characters. All of them are
 * written on each change and read at each start, so without a limit both would
 * become slower with each document that is opened.
 */
export const CACHE_MAX_SIZE = 5_000_000;

export function createQueryClient(): QueryClient {
  const qc = new QueryClient({
    queryCache: new QueryCache({
      // The server refused this content, so it leaves the memory and, with the
      // next write, the device. A later failure of the connection does not
      // bring it back: only a new answer does.
      onError: (error, query) => {
        if (isRefused(error) && query.state.data !== undefined) {
          query.setState({ data: undefined, dataUpdatedAt: 0 });
        }
      },
    }),
    defaultOptions: {
      queries: {
        gcTime: CACHE_MAX_AGE,
        staleTime: 30 * 1000,
        retry: (count, err) => isNetworkError(err) && count < 2,
      },
      mutations: {
        gcTime: 10 * 60 * 1000,
        retry: shouldRetry,
      },
    },
  });
  registerDecisionDefaults(qc);
  return qc;
}

/** The version of the kept responses: a different value discards what a device holds. */
export const CACHE_BUSTER = "1";

/** A persisted client with the shapes of its answers (answerShapes). */
type StampedClient = PersistedClient & { shapes?: string };

/** Queries that hold the person's own work, which decisionStore.ts keeps. */
const OWN_WORK = new Set<unknown>([LOG_KEY[0], NOTICES_KEY[0], UNREADABLE_KEY[0], UNSAVED_KEY[0]]);

/**
 * What is written to the device with the responses. A response stays on the
 * device when a later refresh of it failed, so the app can close and open
 * again without a connection.
 */
export const dehydrateOptions: DehydrateOptions = {
  shouldDehydrateMutation: () => false,
  shouldDehydrateQuery: (query: Query) =>
    query.state.data !== undefined && !OWN_WORK.has(query.queryKey[0]),
};

/**
 * The record that is written to the device. When the answers together are over
 * `limit`, the ones that were read last are kept.
 */
export function recordOf(client: PersistedClient, shapes: string, limit = CACHE_MAX_SIZE): string {
  const { clientState, ...rest } = client;
  const newestFirst = [...clientState.queries].sort(
    (a, b) => b.state.dataUpdatedAt - a.state.dataUpdatedAt,
  );
  const queries: string[] = [];
  let size = 0;
  for (const query of newestFirst) {
    const text = JSON.stringify(query);
    if (size + text.length > limit) continue;
    size += text.length;
    queries.push(text);
  }
  const head = JSON.stringify({ ...rest, shapes }).slice(0, -1);
  return `${head},"clientState":{"mutations":[],"queries":[${queries.join(",")}]}}`;
}

/**
 * The kept answers that this version of the app can show. An answer with other
 * shapes than `shapes` may lack a field that the app reads, so after an update
 * that changes them, the first start has none. An answer older than
 * CACHE_MAX_AGE is left out. One that was kept after a failed refresh comes
 * back as the answer it is, without the failure.
 */
export function usableAnswers(
  client: StampedClient | undefined,
  shapes: string,
  now: number,
): PersistedClient | undefined {
  if (!client) return client;
  const { shapes: written, ...rest } = client;
  const queries =
    shapes !== "" && written === shapes
      ? rest.clientState.queries
          .filter(
            (q) => !OWN_WORK.has(q.queryKey[0]) && now - q.state.dataUpdatedAt <= CACHE_MAX_AGE,
          )
          .map((q) =>
            q.state.status === "error"
              ? {
                  ...q,
                  state: {
                    ...q.state,
                    status: "success" as const,
                    error: null,
                    isInvalidated: true,
                  },
                }
              : q,
          )
      : [];
  return { ...rest, clientState: { queries, mutations: [] } };
}

/**
 * The decisions a version of the app before decisionStore.ts kept in the same
 * record as the responses, or undefined when the record holds none.
 */
export function decisionsIn(client: StampedClient | undefined) {
  const own = (key: readonly unknown[]): unknown[] => {
    const data = client?.clientState.queries.find((q) => q.queryKey[0] === key[0])?.state.data;
    return Array.isArray(data) ? data : [];
  };
  const queue = (client?.clientState.mutations ?? []).flatMap((m): unknown[] => {
    const v = m.state.variables as { id?: string } | undefined;
    if (!v) return [];
    if (m.mutationKey?.[0] === "decision") return [{ send: v.id }];
    if (m.mutationKey?.[0] === "withdraw") return [{ withdraw: v }];
    return [];
  });
  const found = { log: own(LOG_KEY), notices: own(NOTICES_KEY), queue };
  return found.log.length + found.notices.length + queue.length > 0 ? found : undefined;
}

const stored = createAsyncStoragePersister({
  storage: savedData,
  key: RESPONSES_KEY,
  throttleTime: 500,
  // The shapes are written inside the same record as the answers, so the two
  // can never disagree.
  serialize: (client) => recordOf(client, answerShapes),
  deserialize: (raw) => JSON.parse(raw) as StampedClient,
});

/** Keeps the server responses on the device, and hands decisions it finds to `decisions`. */
export function createPersister(decisions: DecisionStore): Persister {
  // The record read at launch holds decisions. It is not written over until
  // they are in a record of their own.
  let holdsDecisions = false;
  return {
    persistClient: async (client) => {
      if (holdsDecisions && !(await decisions.flush())) return;
      holdsDecisions = false;
      await stored.persistClient(client);
    },
    restoreClient: async () => {
      const client = (await stored.restoreClient()) as StampedClient | undefined;
      const kept = usableAnswers(client, answerShapes, Date.now());
      const found = decisionsIn(client);
      if (!kept || !found) return kept;
      holdsDecisions = true;
      decisions.adopt(found);
      // The query client removes a record past its age, and this one still
      // holds decisions, so its responses are dropped here instead.
      const expired = Date.now() - kept.timestamp > CACHE_MAX_AGE;
      return {
        ...kept,
        timestamp: Date.now(),
        clientState: expired ? { queries: [], mutations: [] } : kept.clientState,
      };
    },
    removeClient: async () => {
      holdsDecisions = false;
      // A removal that fails is tried again (savedData.ts), and the screens do
      // not wait for it.
      await Promise.resolve(stored.removeClient()).catch(() => undefined);
    },
  };
}

let wired = false;

/**
 * Feed connectivity and foreground state to TanStack Query. Safe to call more
 * than once. The app is online while the platform reports a connection and
 * the server can be reached (reachability.ts).
 */
export function wireAppSignals(): void {
  if (wired) return;
  wired = true;
  onlineManager.setEventListener(() => {
    const connected = (state: Network.NetworkState) =>
      serverReach.setConnected(state.isConnected === true && state.isInternetReachable !== false);
    const sub = Network.addNetworkStateListener(connected);
    void Network.getNetworkStateAsync().then(connected);
    return () => sub.remove();
  });
  focusManager.setEventListener((setFocused) => {
    const sub = AppState.addEventListener("change", (status) => {
      if (Platform.OS !== "web") setFocused(status === "active");
      serverReach.setActive(status !== "background");
    });
    return () => sub.remove();
  });
}

/**
 * Send held decisions as their grace runs out, and every held decision when
 * the app leaves the foreground, where nobody can undo one and timers stop.
 * Returns the function that stops it.
 */
export function startDecisionClock(qc: QueryClient): () => void {
  const timer = setInterval(() => releaseDue(qc, Date.now()), 1000);
  const sub = AppState.addEventListener("change", (status) => {
    if (status !== "active") releaseDue(qc, Date.now(), true);
  });
  return () => {
    clearInterval(timer);
    sub.remove();
  };
}
