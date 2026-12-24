import { useEffect } from "react";
import type { QueryClient } from "@tanstack/react-query";
import { useQueryClient } from "@tanstack/react-query";
import {
  changeOf,
  followEvents,
  isFeedSourceEvent,
  type WorkspaceChangeEvent,
} from "@neokapi/bowrain-client";
import { useApi } from "@neokapi/ui";

/**
 * The invalidations one change event should trigger, split by urgency.
 *
 * `immediate` keys refetch right away (cheap, targeted queries — a single
 * project's detail, task lists, member lists). `debounced` keys are the
 * heavier list/aggregate queries (the workspace projects list, the
 * translation dashboard) that a burst of events — e.g. per-block frames
 * during an active sync — must not refetch once per frame; they are coalesced
 * with a trailing debounce by createEventInvalidator.
 */
export interface InvalidationPlan {
  immediate: unknown[][];
  debounced: unknown[][];
}

/**
 * Translate a relayed change event into the query keys to invalidate.
 * Pure — exported for unit testing.
 *
 * Keys mirror those defined across the web routes + queries.ts. We invalidate
 * by prefix (partial key match, React Query's default). When the event carries
 * a projectId, project-scoped keys are narrowed to that project (["project",
 * ws, id] instead of ["project", ws]) so one project's sync does not refetch
 * every open project view.
 */
export function planInvalidations(ws: string, ev: WorkspaceChangeEvent): InvalidationPlan {
  const t = ev.type ?? "";
  const id = ev.projectId;
  // Project-scoped prefix: narrowed to one project when the event names it.
  const projectKey = id ? ["project", ws, id] : ["project", ws];
  const dashboardKey = id ? ["translationDashboard", ws, id] : ["translationDashboard", ws];
  const plan: InvalidationPlan = { immediate: [], debounced: [] };
  const immediate = (...keys: unknown[][]) => plan.immediate.push(...keys);
  const debounced = (...keys: unknown[][]) => plan.debounced.push(...keys);

  // Presence frames ("editor.presence.*") carry cursor/focus signals, not data
  // changes — the web app shows presence from its own socket, so there
  // is nothing to refetch. Ignore them (they are high-frequency; letting
  // them fall through to the generic branch would thrash every query).
  if (t.startsWith("editor.presence.")) {
    return plan;
  }

  // Any event can have told the caller something. The server writes the
  // notification after the event, so the read is debounced.
  debounced(["notifications", ws]);

  // What waits for a decision follows from the content, the context and the
  // decisions themselves.
  debounced(["review-queue", ws], ["review-counts", ws]);

  // An event the project feed is filed from → that project's feed. The
  // recorder files the entry just after the event, so the read is debounced.
  if (isFeedSourceEvent(t)) {
    debounced(id ? ["projectFeed", ws, id] : ["projectFeed", ws]);
  }

  // Block + per-block editor changes → the open project's blocks and the
  // translation dashboard counts. Per-block frames arrive in bursts during
  // syncs and runs, so the dashboard aggregate rides the debounce.
  if (t.startsWith("block.") || t.startsWith("editor.block.")) {
    immediate(projectKey);
    debounced(dashboardKey);
    return plan;
  }

  // A set of changes was applied: the only word of what a run wrote, such as
  // the new draft of a rejected translation. A run applies one set after
  // another, so the project is read again once they pause.
  if (t === "content.changed") {
    immediate(["activities", ws], ["auditlog", ws]);
    debounced(projectKey, dashboardKey);
    return plan;
  }

  // Project lifecycle, collection, extraction, quality gate, version, and any
  // other generic change → project list + the project itself.
  if (
    t.startsWith("project.") ||
    t.startsWith("collection.") ||
    t.startsWith("extraction.") ||
    t.startsWith("quality.gate.") ||
    t.startsWith("version.")
  ) {
    immediate(projectKey);
    debounced(["projects", ws], dashboardKey, ["archived-projects", ws]);
    return plan;
  }

  // Item add/remove → project (item list) + list aggregates + dashboard.
  if (t.startsWith("item.") && t !== "item.converged") {
    immediate(projectKey);
    debounced(["projects", ws], dashboardKey);
    return plan;
  }

  // Stream lifecycle → project (stream list lives on the project).
  if (t.startsWith("stream.")) {
    immediate(projectKey);
    debounced(dashboardKey);
    return plan;
  }

  // Tasks → task lists and the server-counted badges beside them.
  if (t.startsWith("task.")) {
    immediate(
      ["tasks", ws],
      ["myTasks", ws],
      ["taskCounts", ws],
      ["myTaskCounts", ws],
      ["activities", ws],
    );
    return plan;
  }

  // Membership → member lists (project + workspace).
  if (t.startsWith("member.")) {
    immediate(["members", ws], projectKey);
    return plan;
  }

  // Voice / profile → candidates, profiles, drift, scores.
  if (t.startsWith("voice.")) {
    immediate(
      ["voice-candidates", ws],
      ["voice-profiles", ws],
      ["voice-drift", ws],
      ["voice-summary", ws],
    );
    return plan;
  }

  // Connector pull/push/sync → connectors + project content + items.
  if (t.startsWith("connector.")) {
    immediate(["connectors", ws], projectKey, ["activities", ws]);
    debounced(["projects", ws], dashboardKey);
    return plan;
  }

  // A view of a stream opening or ending (convergence.stream.changed) is one
  // event per view, so the stream's state, its runs and the loop rollup are
  // read at once. Debounced, a view shorter than the debounce would never be
  // seen running: the read would come after it ended. A run that repeats a
  // rejected wording writes no text and hands the translation back to the
  // reviewers, so the project is read again too.
  if (t === "convergence.stream.changed") {
    immediate(id ? ["convergenceRuns", ws, id] : ["convergenceRuns", ws], ["loopRollup", ws]);
    debounced(projectKey, dashboardKey);
    return plan;
  }

  // The state events of a stream (work.*, item.converged, language.*,
  // convergence.activity.summarized) → the stream's state and runs, the
  // workspace loop rollup, and the dashboard aggregates the drafts moved. All
  // debounced: a burst must not refetch once per event.
  if (
    t.startsWith("convergence.") ||
    t.startsWith("work.") ||
    t.startsWith("language.") ||
    t === "item.converged"
  ) {
    immediate(["activities", ws]);
    debounced(
      id ? ["convergenceRuns", ws, id] : ["convergenceRuns", ws],
      ["loopRollup", ws],
      dashboardKey,
    );
    return plan;
  }

  // Flow / push-automations / source-review → flows + automation runs +
  // project (a flow typically mutates content).
  if (
    t.startsWith("flow.") ||
    t.startsWith("push.automations.") ||
    t.startsWith("source.review.")
  ) {
    immediate(["flows", ws], ["automation-runs", ws], projectKey);
    debounced(dashboardKey);
    return plan;
  }

  // Anything else still bumps the activity feed + audit log so they stay live.
  immediate(["activities", ws], ["auditlog", ws]);
  return plan;
}

/** Trailing debounce interval for the heavy list/aggregate invalidations. */
export const LIST_INVALIDATE_DEBOUNCE_MS = 2000;

/**
 * Stateful executor of InvalidationPlans: immediate keys invalidate at once;
 * debounced keys coalesce per query key with a trailing timer, so a burst of
 * events (an active sync emitting one frame per block) triggers a single
 * list/dashboard refetch ~2s after the burst instead of one per frame.
 * Exported for unit testing; `dispose` cancels pending timers on teardown.
 */
export function createEventInvalidator(
  qc: Pick<QueryClient, "invalidateQueries">,
  ws: string,
  debounceMs: number = LIST_INVALIDATE_DEBOUNCE_MS,
): { handle: (ev: WorkspaceChangeEvent) => void; dispose: () => void } {
  const timers = new Map<string, ReturnType<typeof setTimeout>>();
  let disposed = false;

  const invalidate = (queryKey: unknown[]) => void qc.invalidateQueries({ queryKey });

  const scheduleDebounced = (queryKey: unknown[]) => {
    const slot = JSON.stringify(queryKey);
    const pending = timers.get(slot);
    if (pending) clearTimeout(pending); // trailing: restart on every new event
    timers.set(
      slot,
      setTimeout(() => {
        timers.delete(slot);
        if (!disposed) invalidate(queryKey);
      }, debounceMs),
    );
  };

  return {
    handle: (ev) => {
      if (disposed) return;
      const plan = planInvalidations(ws, ev);
      for (const key of plan.immediate) invalidate(key);
      for (const key of plan.debounced) scheduleDebounced(key);
    },
    dispose: () => {
      disposed = true;
      for (const timer of timers.values()) clearTimeout(timer);
      timers.clear();
    },
  };
}

/**
 * Subscribe to the workspace's unified change-event stream and invalidate the
 * relevant React Query caches so no view shows stale state when content changes
 * from outside it (another user, a kapi push, a connector sync, an automation
 * or flow completion, a stream/member/brand/term change).
 *
 * Follows /api/v1/:ws/events (optionally scoped to one project) with the
 * session cookie until unmount or a change of workspace. followEvents says when
 * a stream that ended is opened again; one the server refuses ends without a
 * word, and the next request of the page says what is wrong. The presence
 * socket carries who has a document open (useCollaboration).
 */
export function useWorkspaceEvents(workspaceSlug: string | undefined, projectId?: string): void {
  const queryClient = useQueryClient();
  const api = useApi();

  useEffect(() => {
    if (!workspaceSlug) return;
    const invalidator = createEventInvalidator(queryClient, workspaceSlug);
    const events = `/api/v1/${encodeURIComponent(workspaceSlug)}/events`;
    const close = followEvents({
      url: projectId ? `${events}?project=${encodeURIComponent(projectId)}` : events,
      refresh: async () => (await api.refreshSession?.()) ?? false,
      onEvent: (event) => {
        const change = changeOf(event);
        if (change) invalidator.handle(change);
      },
    });
    return () => {
      close();
      invalidator.dispose();
    };
  }, [workspaceSlug, projectId, queryClient, api]);
}
