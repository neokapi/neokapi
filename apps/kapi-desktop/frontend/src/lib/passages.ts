/**
 * Passages as Kapi Desktop reaches them: the Passage binding, which takes a
 * request and answers with a place in its document or with why it was refused,
 * both as the contract's JSON.
 */

import { useCallback, useState } from "react";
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
const FRESH_MS = 30_000;

/** What changes a passage: the project's files, its terms and voice, a run that wrote content. */
const CHANGES = ["project-files-changed", "workspace:changed", "project:extracted"];

/**
 * Reads passages of the project a tab has open. The function changes when the
 * content does, which is how `PassageAt` knows to read its place again.
 */
export function useTabPassages(tabID: string): PassageRead {
  const qc = useQueryClient();
  const [version, setVersion] = useState(0);
  useWailsEvents(CHANGES, () => {
    void qc.invalidateQueries({ queryKey: qk.passages(tabID) });
    setVersion((v) => v + 1);
  });
  return useCallback<PassageRead>(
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
}

/** The address a backend field holds as JSON, and undefined for a field that holds none. */
export function parsePlace(place: string | undefined): PassageAddress | undefined {
  return place ? (JSON.parse(place) as PassageAddress) : undefined;
}
