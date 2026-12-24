/**
 * Passages as Kapi Desktop reaches them: the Passage binding, which takes a
 * request and answers with a place in its document or with why it was refused,
 * both as the contract's JSON.
 */

import { useCallback, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { ChangeError, Passage, PassageAddress } from "@neokapi/contract-types";
import { PassageRefused, type PassageRead } from "@neokapi/ui-primitives/passage";

import { api } from "../hooks/useApi";
import { useWailsEvents } from "../hooks/useWailsEvent";
import { qk } from "./queryKeys";

/** What the Passage binding answers: one of the two. */
interface PassageAnswer {
  passage?: Passage;
  error?: ChangeError;
}

/** The passage in an answer, or the refusal it holds as an error. */
export function passageOf(raw: string | null | undefined): Passage {
  // Outside the app (Storybook, a test with no bindings) nothing answers.
  const answer = raw ? (JSON.parse(raw) as PassageAnswer) : {};
  if (answer.error) throw new PassageRefused(answer.error);
  if (!answer.passage) throw new Error("no passage was returned");
  return answer.passage;
}

/** How long an answer is used again, when nothing says the content changed. */
export const FRESH_MS = 30_000;

/** The backend's events for what changes a passage: the project's files, its terms and voice, a run that wrote content. */
export const CONTENT_EVENTS = ["project-files-changed", "workspace:changed", "project:extracted"];

/** The passages of a tab, and a way to read them again. */
export interface TabPassages {
  /** It changes when the content does, which is how `PassageAt` knows to read its place again. */
  read: PassageRead;
  /** For a change the events of the backend do not tell of, such as a decision. */
  readAgain: () => void;
}

/** Reads passages of the project a tab has open, and reads them again when its content changes. */
export function usePassages(tabID: string): TabPassages {
  const qc = useQueryClient();
  const [version, setVersion] = useState(0);
  const readAgain = useCallback(() => {
    void qc.invalidateQueries({ queryKey: qk.passages(tabID) });
    setVersion((v) => v + 1);
  }, [qc, tabID]);
  useWailsEvents(CONTENT_EVENTS, readAgain);
  const read = useCallback<PassageRead>(
    async (request) => {
      const body = JSON.stringify(request);
      return passageOf(
        await qc.fetchQuery({
          queryKey: [...qk.passages(tabID), version, body],
          queryFn: () => api.passage(tabID, body),
          staleTime: FRESH_MS,
        }),
      );
    },
    [qc, tabID, version],
  );
  return useMemo(() => ({ read, readAgain }), [read, readAgain]);
}

/** Reads passages of a tab, for a screen that changes nothing. */
export const useTabPassages = (tabID: string): PassageRead => usePassages(tabID).read;

/** The address a backend field holds as JSON, and undefined for a field that holds none. */
export function parsePlace(place: string | undefined): PassageAddress | undefined {
  return place ? (JSON.parse(place) as PassageAddress) : undefined;
}
