import { useEffect, useState } from "react";
import { followEvents } from "@neokapi/bowrain-client";
import { useApi } from "../context/ApiContext";
import type { AutomationRun, AutomationStep } from "../types/api";

/**
 * One frame of an automation run's event stream. The server sends the same
 * shape for the opening snapshot, for each transition it pushes as the run
 * manager persists it (`run.started`, `step.started`, `step.progress`,
 * `step.finished`, `run.finished`), and for the snapshot it repeats every
 * few seconds as a safety net. Each carries the run and its steps as stored,
 * so a client replaces rather than merges.
 */
export interface AutomationRunFrame {
  type: string;
  run: AutomationRun;
  steps: AutomationStep[];
}

/** What a run's stream has said so far. */
export interface AutomationRunLive {
  /** The run as last streamed; null before the first frame. */
  run: AutomationRun | null;
  /** The steps as last streamed; null before the first frame. */
  steps: AutomationStep[] | null;
  /** The server closed the stream after the run settled. */
  done: boolean;
  /** A stream is open for the run. */
  connected: boolean;
}

const idle: AutomationRunLive = { run: null, steps: null, done: false, connected: false };

/**
 * Follow one automation run over its server-sent event stream
 * (GET /api/v1/:ws/:projectId/automations/runs/:runId/events).
 *
 * Every frame replaces the run and its steps, so a reconnect needs no replay:
 * the opening snapshot of the new connection is the current state. The stream
 * is followed with the session cookie until the server sends `done`, which it
 * does once a snapshot finds the run settled, or refuses it (followEvents).
 * Pass `enabled: false` where the stream cannot be opened (the desktop app
 * reaches the server without a cookie session).
 */
export function useAutomationRunEvents(
  workspaceSlug: string | undefined,
  projectId: string | undefined,
  runId: string | null | undefined,
  enabled = true,
): AutomationRunLive {
  const api = useApi();
  const [live, setLive] = useState<AutomationRunLive>(idle);

  useEffect(() => {
    // Every branch that opens no stream resets to idle, so a consumer never sees
    // a stale run.
    setLive(idle);
    if (!enabled || !workspaceSlug || !projectId || !runId) return;

    const close = followEvents({
      url: `/api/v1/${encodeURIComponent(workspaceSlug)}/${encodeURIComponent(
        projectId,
      )}/automations/runs/${encodeURIComponent(runId)}/events`,
      refresh: async () => (await api.refreshSession?.()) ?? false,
      onOpen: () => setLive((prev) => ({ ...prev, connected: true })),
      onLost: () => setLive((prev) => ({ ...prev, connected: false })),
      onRefused: () => setLive((prev) => ({ ...prev, connected: false })),
      onEvent: ({ event, data }) => {
        if (event === "done") {
          close();
          setLive((prev) => ({ ...prev, done: true, connected: false }));
          return;
        }
        if (event !== "message") return;
        let frame: AutomationRunFrame;
        try {
          frame = JSON.parse(data) as AutomationRunFrame;
        } catch {
          return; // a malformed frame is dropped; the next snapshot carries the state
        }
        if (!frame || typeof frame !== "object" || !frame.run) return;
        setLive((prev) => ({
          ...prev,
          run: frame.run,
          steps: Array.isArray(frame.steps) ? frame.steps : [],
          connected: true,
        }));
      },
    });
    return close;
  }, [enabled, workspaceSlug, projectId, runId, api]);

  return live;
}
