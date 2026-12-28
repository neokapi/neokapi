// What a screen shows for something it reads from the server. Every screen
// takes the answer from here, so each one behaves the same without a
// connection. Data on the phone comes first: it is shown while a refresh
// runs, after a refresh failed, and offline.
import { useIsRestoring, type UseQueryResult } from "@tanstack/react-query";

import { useOnline } from "./online";
import { isRefused } from "./refusal";
import { useNoteShown } from "./shownData";

/**
 * - ready: there is data to show, current or not.
 * - loading: the first answer is on its way.
 * - away: the data is not on this device, and there is no connection to load it.
 * - failed: the request failed, or the server refused it.
 */
export type ReadState = "ready" | "loading" | "away" | "failed";

/** The parts of a query a read state is made from. */
export type ReadQuery = Pick<UseQueryResult, "data" | "error"> &
  Partial<Pick<UseQueryResult, "isPlaceholderData" | "dataUpdatedAt">>;

export function readStateOf(query: ReadQuery, online: boolean, restoring = false): ReadState {
  if (isRefused(query.error)) return "failed";
  if (query.data !== undefined && !query.isPlaceholderData) return "ready";
  if (restoring) return "loading";
  if (!online) return "away";
  return query.error ? "failed" : "loading";
}

/**
 * The state of one query. Data that is ready is noted for the screen's
 * offline line, which gives the time it was loaded.
 */
export function useReadState(query: ReadQuery): ReadState {
  const state = readStateOf(query, useOnline(), useIsRestoring());
  useNoteShown(state === "ready" ? query.dataUpdatedAt : undefined);
  return state;
}

/**
 * One state for a screen that needs every query it lists: failed when one of
 * them failed, else away, else loading, and ready when all of them are.
 */
export function combineReads(...states: ReadState[]): ReadState {
  for (const s of ["failed", "away", "loading"] as const) if (states.includes(s)) return s;
  return "ready";
}
