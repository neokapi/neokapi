// The questions about what was suggested to a project, and the port the shared
// QuestionScreen reads and answers them through. The list of Review and the
// open question read one answer of the backend, held in the query cache.

import { useEffect, useMemo, useRef } from "react";
import { hashKey, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ProjectScreensPort, RuleDecision, RulesDecideView } from "@neokapi/project-screens";
import type { PassageRead } from "@neokapi/ui-primitives/passage";
import { api } from "../hooks/useApi";
import { useInvalidateOnEvent } from "../hooks/useInvalidateOnEvent";
import { CONTENT_EVENTS } from "./passages";
import { localPreviewPort, required } from "./previewPort";
import { qk } from "./queryKeys";

/** Whether an answer to `id` settles the question. */
const settles = (d: RuleDecision, id: string) => d.id === id || d.options.some((o) => o.id === id);

export interface Questions {
  /** Undefined until they are read. */
  decisions?: RuleDecision[];
  /** The first look at the project runs, so more can follow. */
  looking?: boolean;
  error: Error | null;
  /** Reads and answers them, and stays one object while the tab does. */
  port: ProjectScreensPort;
  readAgain: () => void;
}

/** Reads the questions, for Review and for the pages that count them. */
export function useQuestionsRead(tabID: string, enabled = true) {
  const queryKey = useMemo(() => qk.rulesDecide(tabID), [tabID]);
  const query = useQuery({
    queryKey,
    queryFn: () => required(api.rulesDecideView(tabID)),
    enabled,
  });
  // A decision recorded here or elsewhere, and a file written or read again,
  // change the questions or their counts.
  useInvalidateOnEvent(CONTENT_EVENTS, [queryKey]);
  return { query, queryKey };
}

/** `listed` says whether the page lists them now. */
export function useQuestions(tabID: string, passages: PassageRead, listed: boolean): Questions {
  const qc = useQueryClient();
  const { query, queryKey } = useQuestionsRead(tabID);

  const passage = useRef(passages);
  passage.current = passages;

  // The "since you last looked" marker moves once the list shows what waits. A
  // project whose news is only a rule kept elsewhere shows nothing here, and its
  // marker moves in Activity, which lists it.
  const shows = listed && (query.data?.decisions.length ?? 0) > 0;
  const marked = useRef(false);
  useEffect(() => {
    if (!shows || marked.current) return;
    marked.current = true;
    void api.markProjectContextDigestSeen(tabID);
  }, [shows, tabID]);

  const port = useMemo<ProjectScreensPort>(() => {
    const hash = hashKey(queryKey);
    return {
      ...localPreviewPort(tabID),
      passage: (request) => passage.current(request),
      decideView: () =>
        qc.fetchQuery({
          queryKey,
          queryFn: () => required(api.rulesDecideView(tabID)),
          staleTime: Infinity,
        }),
      decideConsequence: (asked) => required(api.rulesDecideConsequence(tabID, asked)),
      decide: async (id, answer, form = "", revision = "", forms) => {
        try {
          const result = await required(
            forms
              ? api.decideRule(tabID, id, answer, form, revision, forms)
              : api.decideRule(tabID, id, answer, form, revision),
          );
          qc.setQueryData<RulesDecideView>(
            queryKey,
            (view) => view && { ...view, decisions: view.decisions.filter((d) => !settles(d, id)) },
          );
          return result;
        } catch (error) {
          // A refused answer records nothing, and the question it was given to
          // can say something else by now.
          void qc.invalidateQueries({ queryKey });
          throw error;
        } finally {
          void qc.invalidateQueries({ queryKey: ["context-digest", tabID] });
          void qc.invalidateQueries({ queryKey: ["context-feed"] });
          void qc.invalidateQueries({ queryKey: qk.overviewSummary(tabID) });
          void qc.invalidateQueries({ queryKey: qk.workspaceProjects() });
        }
      },
      subscribe: (onChange) =>
        qc.getQueryCache().subscribe((event) => {
          if (
            event.type === "updated" &&
            event.action.type === "success" &&
            event.query.queryHash === hash
          ) {
            onChange("decide");
          }
        }),
    };
  }, [qc, queryKey, tabID]);

  return {
    decisions: query.data?.decisions,
    looking: query.data?.looking,
    error: query.error,
    port,
    readAgain: () => void qc.invalidateQueries({ queryKey }),
  };
}
