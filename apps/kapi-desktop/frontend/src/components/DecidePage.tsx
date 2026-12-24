// Decide for a project tab, drawn by @neokapi/project-screens' DecideView.
// This page reads the questions through the desktop backend and records each
// answer through the call `kapi rules` makes.

import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  DecideView,
  answerArgs,
  type DecidePick,
  type ScreenTarget,
} from "@neokapi/project-screens";
import { api } from "../hooks/useApi";
import { qk } from "../lib/queryKeys";
import { useInvalidateOnEvent } from "../hooks/useInvalidateOnEvent";
import { useTabPassages } from "../lib/passages";
import { desktopView, type OpenReader } from "../lib/screenTargets";
import type { RuleAnswer, RuleDecision } from "../types/api";

export interface DecidePageProps {
  tabID: string;
  /** The Overview row to open on (`suggested:<id>`, `conflict:<id>`). */
  defaultSelected?: string;
  /**
   * Open a document in the Reader at a block, with the view its way back leads
   * to. Absent, documents are named without a link.
   */
  onOpenReader?: OpenReader;
  /** Open the project's Overview, from the empty state. */
  onOpenOverview?: () => void;
}

/** How long a typed form rests before what keeping it does is read. */
const OTHER_DEBOUNCE_MS = 250;

/** Decide for the project a tab holds. */
export function DecidePage({
  tabID,
  defaultSelected,
  onOpenReader,
  onOpenOverview,
}: DecidePageProps) {
  const qc = useQueryClient();
  const passage = useTabPassages(tabID);
  const query = useQuery({
    queryKey: qk.rulesDecide(tabID),
    queryFn: () => api.rulesDecideView(tabID),
    placeholderData: (previous) => previous,
  });
  // A decision recorded here or elsewhere, and a file written or read again,
  // change the questions or their counts. A decision made here arrives as
  // workspace:changed, so the answer itself refetches nothing.
  useInvalidateOnEvent(
    ["workspace:changed", "project-files-changed", "project:extracted"],
    [qk.rulesDecide(tabID)],
  );

  // The home's "since you last looked" marker moves once Decide shows what
  // waits. A project whose news is only a rule kept elsewhere shows nothing
  // here, and its marker moves in History, which lists it.
  const shows = (query.data?.decisions.length ?? 0) > 0;
  const marked = useRef(false);
  useEffect(() => {
    if (!shows || marked.current) return;
    marked.current = true;
    void api.markProjectContextDigestSeen(tabID).then(() => {
      void qc.invalidateQueries({ queryKey: qk.workspaceProjects() });
    });
  }, [shows, tabID, qc]);

  const decide = useMutation({
    mutationFn: async ({
      d,
      answer,
      pick,
    }: {
      d: RuleDecision;
      answer: RuleAnswer;
      pick: DecidePick;
    }) => {
      const { id, form, revision } = answerArgs(d, answer, pick);
      return api.decideRule(tabID, id, answer, form, revision);
    },
    // A refused answer records nothing, and the question it was given to can
    // say something else by now.
    onError: () => void qc.invalidateQueries({ queryKey: qk.rulesDecide(tabID) }),
    // Decide itself reads again on the workspace:changed the backend emits
    // for a recorded answer.
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ["context-digest", tabID] });
      void qc.invalidateQueries({ queryKey: ["context-feed"] });
      void qc.invalidateQueries({ queryKey: qk.overviewSummary(tabID) });
      void qc.invalidateQueries({ queryKey: qk.workspaceProjects() });
    },
  });

  // What keeping a typed form does, read once the person stops typing.
  const [typed, setTyped] = useState<{ id: string; form: string } | null>(null);
  const [settled, setSettled] = useState<{ id: string; form: string } | null>(null);
  useEffect(() => {
    const handle = window.setTimeout(() => setSettled(typed), OTHER_DEBOUNCE_MS);
    return () => window.clearTimeout(handle);
  }, [typed]);
  const consequence = useQuery({
    // Keyed on the view's read as well, so a typed form is counted again once
    // the view (and the backend's copy of its blocks) is.
    queryKey: [
      ...qk.rulesDecideConsequence(tabID, settled?.id ?? "", settled?.form ?? ""),
      query.dataUpdatedAt,
    ],
    queryFn: () => api.rulesDecideConsequence(tabID, settled!.id, settled!.form),
    enabled: !!settled?.id && !!settled.form.trim(),
  });

  return (
    <DecideView
      view={query.data ?? null}
      passage={passage}
      loading={query.isLoading}
      error={query.error}
      defaultSelected={defaultSelected}
      onAnswer={(d, answer, pick) => decide.mutateAsync({ d, answer, pick })}
      onOtherForm={(d, form) => setTyped({ id: d.id ?? "", form: form.trim() })}
      otherConsequence={(d, form) =>
        settled && settled.id === d.id && settled.form === form
          ? (consequence.data ?? undefined)
          : undefined
      }
      navigate={(target: ScreenTarget) => {
        if (target.kind === "overview") onOpenOverview?.();
        else if (target.kind === "reader") {
          onOpenReader?.(
            target.path,
            target.block,
            desktopView({ kind: "rules", ...(target.from ? { row: target.from } : {}) }),
          );
        }
      }}
      canNavigate={(target) =>
        target.kind === "overview"
          ? !!onOpenOverview
          : target.kind === "reader"
            ? !!onOpenReader
            : false
      }
    />
  );
}
