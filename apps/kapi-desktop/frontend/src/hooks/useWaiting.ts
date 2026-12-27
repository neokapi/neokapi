// What waits for a person in a project: the numbers Review shows for the same
// questions and the same texts, under the same Active Filter. The texts are
// counted without their findings, which Review reads with the list.

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import type { QueueCounts } from "@neokapi/project-screens";
import { useActiveFilter } from "../context/ActiveFilterContext";
import type { ReviewLanguage } from "../types/api";
import { CONTENT_EVENTS } from "../lib/passages";
import { useQuestionsRead } from "../lib/questions";
import { qk } from "../lib/queryKeys";
import { countsByLanguage } from "../lib/reviewQueue";
import { api } from "./useApi";
import { useInvalidateOnEvent } from "./useInvalidateOnEvent";

export interface WaitingRead {
  /** Undefined until both reads answered. */
  counts?: QueueCounts;
  /** The first look at the project runs, so the counts can still grow. */
  looking?: boolean;
  error: Error | null;
}

const NONE: ReviewLanguage[] = [];

/**
 * `languages` says whether the project declares a target language. `given` is an
 * answer already read, for Storybook and tests.
 */
export function useWaiting(tabID: string, languages: boolean, given?: QueueCounts): WaitingRead {
  const { active } = useActiveFilter();
  const { query } = useQuestionsRead(tabID, !given);
  const texts = useQuery({
    queryKey: qk.reviewCounts(tabID, active),
    queryFn: async () => (await api.reviewCounts(tabID, active ?? { id: "", name: "" })) ?? [],
    enabled: languages && !given,
    refetchOnMount: "always",
  });
  useInvalidateOnEvent(CONTENT_EVENTS, [qk.reviewQueue(tabID)]);

  const decisions = query.data?.decisions;
  const waiting = languages ? texts.data : NONE;
  const counts = useMemo(
    () => decisions && waiting && countsByLanguage(decisions, waiting),
    [decisions, waiting],
  );
  if (given) return { counts: given, error: null };
  return { counts, looking: query.data?.looking, error: query.error ?? texts.error };
}
