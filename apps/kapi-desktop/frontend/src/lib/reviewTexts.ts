// The texts of a project that wait for a person: its original where the
// translations wait for it, and the translations nobody has approved.

import { useCallback, useMemo } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../hooks/useApi";
import type { CheckWarning, ProjectFilter, ReviewItem, ReviewLanguage } from "../types/api";
import { qk } from "./queryKeys";
import { orderTexts, textId } from "./reviewQueue";

export interface ReviewTextsAnswer {
  pending: ReviewItem[];
  /** The languages in the order the app lists them. */
  languages?: ReviewLanguage[];
  /** Declared files that could not be read. An empty list with any is not a finished one. */
  warnings?: CheckWarning[];
}

const NONE: ReviewItem[] = [];

/** When a text was decided here, by tab and text. */
const decidedAt = new Map<string, number>();

/** The answer without the texts decided while it was on its way. */
function withoutDecided(answer: ReviewTextsAnswer, tabID: string, asked: number) {
  const decided = (it: ReviewItem) => (decidedAt.get(`${tabID} ${textId(it)}`) ?? 0) > asked;
  return { ...answer, pending: answer.pending.filter((it) => !decided(it)) };
}

export interface ReviewTexts {
  /** In the order they wait. Undefined until they are read. */
  items?: ReviewItem[];
  languages: ReviewLanguage[];
  warnings: CheckWarning[];
  reading: boolean;
  error: Error | null;
  readAgain: () => Promise<void>;
  /** Takes a text out that was decided. */
  takeOut: (item: ReviewItem) => void;
  /** Says how a text reads now. */
  change: (item: ReviewItem, to: Partial<ReviewItem>) => void;
}

/**
 * Reads what waits, under the project's Active Filter, each time the page
 * opens, and shows the answer it holds meanwhile. `given` stands in for the
 * backend in stories and tests.
 */
export function useReviewTexts(
  tabID: string,
  filter: ProjectFilter | null,
  { enabled = true, given }: { enabled?: boolean; given?: ReviewTextsAnswer } = {},
): ReviewTexts {
  const qc = useQueryClient();
  const queryKey = useMemo(
    () => [...qk.reviewQueue(tabID), given ? "given" : JSON.stringify(filter)],
    [tabID, given, filter],
  );
  const query = useQuery({
    queryKey,
    queryFn: async (): Promise<ReviewTextsAnswer> => {
      const asked = performance.now();
      const answer = await api.reviewQueue(tabID, filter ?? { id: "", name: "" });
      return withoutDecided(
        {
          pending: answer?.pending ?? [],
          languages: answer?.languages ?? undefined,
          warnings: answer?.warnings ?? undefined,
        },
        tabID,
        asked,
      );
    },
    enabled: enabled && !given,
    initialData: given,
    refetchOnMount: "always",
  });

  const update = useCallback(
    (to: (pending: ReviewItem[]) => ReviewItem[]) =>
      qc.setQueryData<ReviewTextsAnswer>(
        queryKey,
        (held) => held && { ...held, pending: to(held.pending) },
      ),
    [qc, queryKey],
  );
  const takeOut = useCallback(
    (item: ReviewItem) => {
      const id = textId(item);
      if (!given) decidedAt.set(`${tabID} ${id}`, performance.now());
      update((pending) => pending.filter((it) => textId(it) !== id));
    },
    [update, tabID, given],
  );
  const change = useCallback(
    (item: ReviewItem, to: Partial<ReviewItem>) =>
      update((pending) =>
        pending.map((it) => (textId(it) === textId(item) ? { ...it, ...to } : it)),
      ),
    [update],
  );
  const readAgain = useCallback(
    () => (given ? Promise.resolve() : qc.invalidateQueries({ queryKey })),
    [qc, queryKey, given],
  );

  const { data } = query;
  const languages = useMemo(() => data?.languages ?? [], [data]);
  const items = useMemo(() => data && orderTexts(data.pending, languages), [data, languages]);
  return {
    items: enabled ? items : NONE,
    languages,
    warnings: data?.warnings ?? [],
    reading: query.isFetching,
    error: query.error,
    readAgain,
    takeOut,
    change,
  };
}
