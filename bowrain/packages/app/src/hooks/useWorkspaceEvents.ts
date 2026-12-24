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
import { isOwnChange } from "../own-requests";
import { TEXTS_KEY } from "../queries";

/**
 * The invalidations one change event should trigger, split by urgency.
 *
 * `immediate` keys are read again with the frames that arrive together
 * (cheap, targeted queries: a single project's detail, task lists, member
 * lists). `debounced` keys are the heavier list and aggregate queries (the
 * workspace projects list, how the translations of a project stand), which wait until a
 * burst of events, such as the per-block frames of a sync, has passed.
 */
export interface InvalidationPlan {
  immediate: unknown[][];
  debounced: unknown[][];
  /** The event changes no text, so a document on screen is not read again. */
  sameTexts?: boolean;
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
  // How the translations of a project stand: by language, and by document.
  const figureKeys = ["translationDashboard", "documents"].map((k) => (id ? [k, ws, id] : [k, ws]));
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
    // A draft that was asked for is not written yet.
    plan.sameTexts = t === "block.redraft_requested";
    immediate(projectKey);
    debounced(...figureKeys);
    return plan;
  }

  // A set of changes was applied. A member's comes with the frames of its
  // blocks. It is the only word of what a run wrote, such as the new draft of a
  // rejected translation, and a run applies one set after another, so the
  // project is read again once they pause.
  if (t === "content.changed") {
    immediate(["activities", ws], ["auditlog", ws]);
    if (ev.requestId) immediate(projectKey);
    else debounced(projectKey);
    debounced(...figureKeys);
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
    plan.sameTexts = t.startsWith("quality.gate.");
    immediate(projectKey);
    debounced(["projects", ws], ...figureKeys, ["archived-projects", ws]);
    return plan;
  }

  // Item add/remove → project (item list) + list aggregates + dashboard.
  if (t.startsWith("item.") && t !== "item.converged") {
    immediate(projectKey);
    debounced(["projects", ws], ...figureKeys);
    return plan;
  }

  // Stream lifecycle → project (stream list lives on the project).
  if (t.startsWith("stream.")) {
    immediate(projectKey);
    debounced(...figureKeys);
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
    debounced(["projects", ws], ...figureKeys);
    return plan;
  }

  // A view of a stream opening or ending (convergence.stream.changed) is one
  // event per view, so the stream's state, its runs and the loop rollup are
  // read at once. Debounced, a view shorter than the debounce would never be
  // seen running: the read would come after it ended. A run that repeats a
  // rejected wording writes no text and hands the translation back to the
  // reviewers, so its end has the project read again too.
  if (t === "convergence.stream.changed") {
    immediate(id ? ["convergenceRuns", ws, id] : ["convergenceRuns", ws], ["loopRollup", ws]);
    plan.sameTexts = ev.runState === "running";
    debounced(projectKey, ...figureKeys);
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
      ...figureKeys,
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
    debounced(...figureKeys);
    return plan;
  }

  // Anything else still bumps the activity feed + audit log so they stay live.
  immediate(["activities", ws], ["auditlog", ws]);
  return plan;
}

/** Trailing debounce interval for the heavy list/aggregate invalidations. */
export const LIST_INVALIDATE_DEBOUNCE_MS = 2000;
/** How long the frames of one change are gathered: the server relays several for each. */
export const GATHER_MS = 250;

const isTexts = ({ queryKey }: { queryKey: readonly unknown[] }) =>
  queryKey[queryKey.length - 1] === TEXTS_KEY;

/**
 * Carries out InvalidationPlans. The immediate keys of the frames that arrive
 * within GATHER_MS are invalidated once. A debounced key waits until no event
 * has named it for LIST_INVALIDATE_DEBOUNCE_MS, so a sync that sends a frame
 * for each block asks for one list and one dashboard at its end.
 *
 * A change this page sent for `me`, the signed-in user, and reads again itself
 * (ownRequest) leaves the project's own queries alone.
 * Exported for unit testing; `dispose` cancels pending timers on teardown.
 */
export function createEventInvalidator(
  qc: Pick<QueryClient, "invalidateQueries">,
  ws: string,
  me = "",
): { handle: (ev: WorkspaceChangeEvent) => void; dispose: () => void } {
  const timers = new Map<string, ReturnType<typeof setTimeout>>();

  const schedule = (queryKey: unknown[], sameTexts: boolean, debounced: boolean) => {
    const slot = JSON.stringify([queryKey, sameTexts, debounced]);
    const pending = timers.get(slot);
    if (pending && !debounced) return;
    clearTimeout(pending);
    const run = () => {
      timers.delete(slot);
      void qc.invalidateQueries({
        queryKey,
        ...(sameTexts && { predicate: (query) => !isTexts(query) }),
      });
    };
    timers.set(slot, setTimeout(run, debounced ? LIST_INVALIDATE_DEBOUNCE_MS : GATHER_MS));
  };

  return {
    handle: (ev) => {
      const plan = planInvalidations(ws, ev);
      const own = isOwnChange(ev, me);
      for (const how of ["immediate", "debounced"] as const) {
        for (const key of plan[how]) {
          if (own && key[0] === "project") continue;
          schedule(key, key[0] === "project" && plan.sameTexts === true, how === "debounced");
        }
      }
    },
    dispose: () => {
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
export function useWorkspaceEvents(
  workspaceSlug: string | undefined,
  projectId?: string,
  me?: string,
): void {
  const queryClient = useQueryClient();
  const api = useApi();

  useEffect(() => {
    if (!workspaceSlug) return;
    const invalidator = createEventInvalidator(queryClient, workspaceSlug, me);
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
  }, [workspaceSlug, projectId, me, queryClient, api]);
}
