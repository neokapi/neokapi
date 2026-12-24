import { useEffect, useState } from "react";
import { followEvents } from "@neokapi/bowrain-client";
import {
  applyEvent,
  emptyRunModel,
  useApi,
  type ConvergenceEvent,
  type ConvergenceRunModel,
} from "@neokapi/ui";

/**
 * Subscribe to one convergence run's server-side event stream and fold it into
 * a render model. The endpoint (GET /api/v1/:ws/:projectId/convergence/runs/
 * :runId/events) replays the run's persisted events, then follows live and
 * closes after the terminal `done` event.
 *
 * Each frame carries the event's sequence as its id. After a lost connection
 * the stream resumes from the last one (followEvents), and a frame whose
 * sequence is already applied is dropped, so a replay changes nothing. Only the
 * new event is folded into the model, rather than the whole list again.
 */
export function useConvergenceRunEvents(
  workspaceSlug: string | undefined,
  projectId: string | undefined,
  runId: string | null | undefined,
): { model: ConvergenceRunModel; connecting: boolean } {
  const api = useApi();
  const [model, setModel] = useState<ConvergenceRunModel>(emptyRunModel);
  const [connecting, setConnecting] = useState(false);

  useEffect(() => {
    const folded = emptyRunModel();
    let lastSeq = -1;
    setModel(emptyRunModel());
    setConnecting(false);
    if (!workspaceSlug || !projectId || !runId) return;

    setConnecting(true);
    const close = followEvents({
      url: `/api/v1/${encodeURIComponent(workspaceSlug)}/${encodeURIComponent(
        projectId,
      )}/convergence/runs/${encodeURIComponent(runId)}/events`,
      refresh: async () => (await api.refreshSession?.()) ?? false,
      onOpen: () => setConnecting(false),
      onLost: () => setConnecting(true),
      onRefused: () => setConnecting(false),
      onEvent: ({ data, id }) => {
        let event: ConvergenceEvent;
        try {
          event = JSON.parse(data) as ConvergenceEvent;
        } catch {
          return; // a malformed frame is dropped
        }
        const seq = Number(id);
        if (id && Number.isFinite(seq)) {
          if (seq <= lastSeq) return; // already applied
          lastSeq = seq;
        }
        applyEvent(folded, event);
        setModel(snapshot(folded));
        if (event.type === "done") {
          close();
          setConnecting(false);
        }
      },
    });
    return close;
  }, [workspaceSlug, projectId, runId, api]);

  return { model, connecting };
}

/**
 * snapshot returns a fresh model reference (new arrays + row objects) so React
 * re-renders. The folded model is mutated in place by applyEvent;
 * cloning here keeps the value handed to React from tearing under later folds.
 */
function snapshot(m: ConvergenceRunModel): ConvergenceRunModel {
  return {
    ...m,
    passes: m.passes.map((p) => ({ ...p, rows: p.rows.map((r) => ({ ...r })) })),
    // The shared model types logs as optional (a surface may not collect them);
    // the fold always initializes it, so this is a type-level guard, not a case
    // the stream reaches.
    logs: m.logs?.slice() ?? [],
  };
}
