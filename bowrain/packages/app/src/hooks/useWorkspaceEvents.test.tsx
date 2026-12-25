import { describe, it, expect, vi, beforeEach, afterEach } from "vite-plus/test";
import { STREAM_FIRST_PAUSE_MS, STREAM_LONGEST_PAUSE_MS } from "@neokapi/bowrain-client";
import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { ApiProvider, type ApiAdapter } from "@neokapi/ui";
import { fakeStreams, type FakeStream } from "@neokapi/ui/__tests__/fakeStreams";
import {
  planInvalidations,
  createEventInvalidator,
  useWorkspaceEvents,
  GATHER_MS,
  LIST_INVALIDATE_DEBOUNCE_MS,
} from "./useWorkspaceEvents";
import { ownRequest } from "../own-requests";
import { TEXTS_KEY } from "../queries";

describe("planInvalidations → query-key mapping", () => {
  const cases: Array<{ type: string; expectIncludes: string[] }> = [
    { type: "block.updated", expectIncludes: ["project", "translationDashboard", "documents"] },
    { type: "editor.block.updated", expectIncludes: ["project", "translationDashboard"] },
    { type: "project.updated", expectIncludes: ["projects", "project"] },
    { type: "collection.created", expectIncludes: ["projects", "project"] },
    { type: "extraction.completed", expectIncludes: ["projects", "project"] },
    { type: "item.created", expectIncludes: ["project", "projects"] },
    { type: "stream.merged", expectIncludes: ["project"] },
    { type: "task.assigned", expectIncludes: ["tasks", "myTasks"] },
    { type: "member.added", expectIncludes: ["members", "project"] },
    { type: "voice.profile.updated", expectIncludes: ["voice-candidates", "voice-profiles"] },
    { type: "voice.drift", expectIncludes: ["voice-drift"] },
    { type: "connector.sync.completed", expectIncludes: ["connectors", "project"] },
    { type: "flow.completed", expectIncludes: ["flows", "automation-runs"] },
    {
      type: "convergence.activity.summarized",
      expectIncludes: ["activities", "convergenceRuns", "stopped-drafting", "translationDashboard"],
    },
    { type: "push.automations.completed", expectIncludes: ["flows", "automation-runs"] },
    { type: "version.created", expectIncludes: ["projects", "project"] },
    { type: "something.unknown", expectIncludes: ["activities", "auditlog"] },
  ];

  for (const tc of cases) {
    it(`plans ${tc.expectIncludes.join("+")} for "${tc.type}"`, () => {
      const plan = planInvalidations("acme", { type: tc.type });
      const keys = [...plan.immediate, ...plan.debounced];
      const roots = keys.map((k) => k[0]);
      for (const expected of tc.expectIncludes) {
        expect(roots).toContain(expected);
      }
      // Every key is workspace-scoped.
      for (const k of keys) {
        expect(k[1]).toBe("acme");
      }
    });
  }

  it("reads the notifications again after any event, once a burst has passed", () => {
    for (const type of [
      "block.updated",
      "task.assigned",
      "quality.gate.fail",
      "something.unknown",
    ]) {
      const plan = planInvalidations("acme", { type });
      expect(plan.debounced).toContainEqual(["notifications", "acme"]);
      expect(plan.immediate).not.toContainEqual(["notifications", "acme"]);
    }
  });

  it("reads the project again once a run has written to it", () => {
    const plan = planInvalidations("acme", { type: "content.changed", projectId: "p1" });
    expect(plan.debounced).toContainEqual(["project", "acme", "p1"]);
    expect(plan.debounced).toContainEqual(["translationDashboard", "acme", "p1"]);
    expect(plan.immediate).not.toContainEqual(["project", "acme", "p1"]);
  });

  it("reads the project at once for a change set that came on a request", () => {
    const ev = { type: "content.changed", projectId: "p1", requestId: "r1" };
    const plan = planInvalidations("acme", ev);
    expect(plan.immediate).toContainEqual(["project", "acme", "p1"]);
    expect(plan.debounced).not.toContainEqual(["project", "acme", "p1"]);
  });

  it("ignores presence frames entirely", () => {
    const plan = planInvalidations("acme", { type: "editor.presence.focus" });
    expect(plan.immediate).toHaveLength(0);
    expect(plan.debounced).toHaveLength(0);
  });

  it("narrows project-scoped keys to the event's project id", () => {
    const plan = planInvalidations("acme", { type: "block.updated", projectId: "p1" });
    expect(plan.immediate).toContainEqual(["project", "acme", "p1"]);
    expect(plan.debounced).toContainEqual(["translationDashboard", "acme", "p1"]);
    // No workspace-wide project prefix — other projects' views stay untouched.
    expect(plan.immediate).not.toContainEqual(["project", "acme"]);
  });

  it("falls back to workspace-wide keys without a project id", () => {
    const plan = planInvalidations("acme", { type: "block.updated" });
    expect(plan.immediate).toContainEqual(["project", "acme"]);
    expect(plan.debounced).toContainEqual(["translationDashboard", "acme"]);
    expect(plan.debounced).toContainEqual(["documents", "acme"]);
  });

  it("routes convergence events to the run + rollup keys, debounced", () => {
    const plan = planInvalidations("acme", {
      type: "convergence.activity.summarized",
      projectId: "p1",
    });
    expect(plan.immediate).toContainEqual(["activities", "acme"]);
    expect(plan.debounced).toContainEqual(["convergenceRuns", "acme", "p1"]);
    expect(plan.debounced).toContainEqual(["stopped-drafting", "acme"]);
    expect(plan.debounced).toContainEqual(["translationDashboard", "acme", "p1"]);
  });

  it("reads the runs and rollup at once when a view opens or ends", () => {
    const plan = planInvalidations("acme", { type: "convergence.stream.changed", projectId: "p1" });
    expect(plan.immediate).toContainEqual(["convergenceRuns", "acme", "p1"]);
    expect(plan.immediate).toContainEqual(["stopped-drafting", "acme"]);
    expect(plan.debounced).not.toContainEqual(["convergenceRuns", "acme", "p1"]);
    expect(plan.debounced).toContainEqual(["project", "acme", "p1"]);
    expect(plan.debounced).toContainEqual(["translationDashboard", "acme", "p1"]);
  });

  it.each(["work.drafted", "work.held", "item.converged", "language.passed_check"])(
    "routes the stream state event %s to the run + rollup keys",
    (type) => {
      const plan = planInvalidations("acme", { type, projectId: "p1" });
      expect(plan.debounced).toContainEqual(["convergenceRuns", "acme", "p1"]);
      expect(plan.debounced).toContainEqual(["stopped-drafting", "acme"]);
    },
  );

  it("routes the projects list through the debounced bucket", () => {
    for (const type of ["project.updated", "item.created", "connector.sync.completed"]) {
      const plan = planInvalidations("acme", { type, projectId: "p1" });
      expect(plan.debounced).toContainEqual(["projects", "acme"]);
      expect(plan.immediate).not.toContainEqual(["projects", "acme"]);
    }
  });
});

describe("createEventInvalidator (debounce)", () => {
  function capture() {
    const keys: unknown[][] = [];
    const qc: Pick<QueryClient, "invalidateQueries"> = {
      invalidateQueries: (filters) => {
        keys.push((filters?.queryKey ?? []) as unknown[]);
        return Promise.resolve();
      },
    };
    return { qc, keys };
  }

  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("invalidates targeted keys with the frames beside them, and lists after the debounce", () => {
    const { qc, keys } = capture();
    const inv = createEventInvalidator(qc, "acme");

    inv.handle({ type: "item.created", projectId: "p1" });
    vi.advanceTimersByTime(GATHER_MS);
    expect(keys).toContainEqual(["project", "acme", "p1"]);
    expect(keys).not.toContainEqual(["projects", "acme"]);

    vi.advanceTimersByTime(LIST_INVALIDATE_DEBOUNCE_MS);
    expect(keys).toContainEqual(["projects", "acme"]);
    expect(keys).toContainEqual(["translationDashboard", "acme", "p1"]);
    inv.dispose();
  });

  it("coalesces a burst of events into one trailing list invalidation", () => {
    const { qc, keys } = capture();
    const inv = createEventInvalidator(qc, "acme");

    // 50 per-block frames during a sync, 100ms apart.
    for (let i = 0; i < 50; i++) {
      inv.handle({ type: "block.updated", projectId: "p1" });
      vi.advanceTimersByTime(100);
    }
    const dashCountDuringBurst = keys.filter((k) => k[0] === "translationDashboard").length;
    expect(dashCountDuringBurst).toBe(0);

    // Trailing edge: exactly one dashboard invalidation after the burst quiets.
    vi.advanceTimersByTime(LIST_INVALIDATE_DEBOUNCE_MS);
    expect(keys.filter((k) => k[0] === "translationDashboard")).toHaveLength(1);
    // The project itself is kept up to date meanwhile, three frames at a time.
    expect(keys.filter((k) => k[0] === "project")).toHaveLength(17);
    inv.dispose();
  });

  it("reads the project once for the frames of one decision", () => {
    const { qc, keys } = capture();
    const inv = createEventInvalidator(qc, "acme");
    for (const type of ["block.updated", "editor.block.updated", "content.changed"]) {
      inv.handle({ type, projectId: "p1", requestId: "r1" });
      vi.advanceTimersByTime(20);
    }
    vi.advanceTimersByTime(LIST_INVALIDATE_DEBOUNCE_MS);
    expect(keys.filter((k) => k[0] === "project")).toHaveLength(1);
    inv.dispose();
  });

  it("leaves the project to the page whose own change an event is about", async () => {
    const { qc, keys } = capture();
    const inv = createEventInvalidator(qc, "acme", "me");
    let mine = { projectId: "p1", actor: "me", requestId: "" };
    const readAgain = vi.fn();
    await ownRequest(async (requestId) => {
      mine = { ...mine, requestId };
      inv.handle({ type: "block.updated", ...mine });
      expect(readAgain).not.toHaveBeenCalled();
    }, readAgain);
    expect(readAgain).toHaveBeenCalledOnce();
    inv.handle({ type: "content.changed", ...mine });
    vi.advanceTimersByTime(LIST_INVALIDATE_DEBOUNCE_MS);
    expect(keys.filter((k) => k[0] === "project")).toEqual([]);
    expect(keys).toContainEqual(["review-queue", "acme"]);
    expect(keys).toContainEqual(["translationDashboard", "acme", "p1"]);

    const read = () => keys.filter((k) => k[0] === "project").length;
    inv.handle({ type: "block.updated", ...mine, requestId: "a request of another page" });
    vi.advanceTimersByTime(GATHER_MS);
    expect(read()).toBe(1);
    // Every member is told the id, so another can send a change under it.
    inv.handle({ type: "block.updated", ...mine, actor: "another member" });
    vi.advanceTimersByTime(GATHER_MS);
    expect(read()).toBe(2);
    inv.dispose();
  });

  it.each([
    [{ type: "quality.gate.pass" }, false],
    [{ type: "block.redraft_requested" }, false],
    [{ type: "convergence.stream.changed", runState: "running" }, false],
    [{ type: "convergence.stream.changed", runState: "converged" }, true],
    [{ type: "block.updated" }, true],
  ])("reads the texts of a document again after %o: %s", async (ev, again) => {
    const client = new QueryClient();
    const [texts, detail] = [
      ["project", "acme", "p1", "main", TEXTS_KEY],
      ["project", "acme", "p1", "main", "summary"],
    ];
    for (const key of [texts, detail]) client.setQueryData(key, 1);
    const inv = createEventInvalidator(client, "acme");
    inv.handle({ ...ev, projectId: "p1" });
    vi.advanceTimersByTime(LIST_INVALIDATE_DEBOUNCE_MS);
    expect(client.getQueryState(texts)?.isInvalidated).toBe(again);
    expect(client.getQueryState(detail)?.isInvalidated).toBe(true);
    inv.dispose();
  });

  it("debounces distinct keys independently", () => {
    const { qc, keys } = capture();
    const inv = createEventInvalidator(qc, "acme");

    inv.handle({ type: "block.updated", projectId: "p1" });
    inv.handle({ type: "block.updated", projectId: "p2" });
    vi.advanceTimersByTime(LIST_INVALIDATE_DEBOUNCE_MS);

    expect(keys).toContainEqual(["translationDashboard", "acme", "p1"]);
    expect(keys).toContainEqual(["translationDashboard", "acme", "p2"]);
    inv.dispose();
  });

  it("dispose cancels pending debounced invalidations", () => {
    const { qc, keys } = capture();
    const inv = createEventInvalidator(qc, "acme");

    inv.handle({ type: "item.created", projectId: "p1" });
    inv.dispose();
    vi.advanceTimersByTime(LIST_INVALIDATE_DEBOUNCE_MS * 2);
    expect(keys).not.toContainEqual(["projects", "acme"]);
  });
});

describe("useWorkspaceEvents", () => {
  let streams: FakeStream[];
  beforeEach(() => {
    streams = fakeStreams();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  function wrapper(qc: QueryClient, api: Partial<ApiAdapter> = {}) {
    return ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <ApiProvider adapter={api as ApiAdapter}>{children}</ApiProvider>
      </QueryClientProvider>
    );
  }

  it("opens a workspace-scoped stream and invalidates on a change event", async () => {
    const qc = new QueryClient();
    const spy = vi.spyOn(qc, "invalidateQueries");

    renderHook(() => useWorkspaceEvents("acme", "proj-1"), { wrapper: wrapper(qc) });

    expect(streams).toHaveLength(1);
    expect(streams[0].url).toBe("/api/v1/acme/events?project=proj-1");

    await streams[0].open();
    await streams[0].emit("other", { type: "block.updated", projectId: "proj-1" });
    await streams[0].emit("change", "not json");
    expect(spy).not.toHaveBeenCalled();

    vi.useFakeTimers();
    await streams[0].emit("change", { type: "block.updated", projectId: "proj-1" });
    vi.advanceTimersByTime(GATHER_MS);
    const invalidatedKeys = spy.mock.calls.map((c) => (c[0] as { queryKey: unknown[] }).queryKey);
    expect(invalidatedKeys).toContainEqual(["project", "acme", "proj-1"]);
  });

  it("uses the workspace-wide URL when no project is given", () => {
    renderHook(() => useWorkspaceEvents("acme"), { wrapper: wrapper(new QueryClient()) });
    expect(streams[0].url).toBe("/api/v1/acme/events");
  });

  it("closes the stream on unmount", () => {
    const { unmount } = renderHook(() => useWorkspaceEvents("acme"), {
      wrapper: wrapper(new QueryClient()),
    });
    expect(streams[0].closed).toBe(false);
    unmount();
    expect(streams[0].closed).toBe(true);
  });

  it("does nothing without a workspace slug", () => {
    renderHook(() => useWorkspaceEvents(undefined), { wrapper: wrapper(new QueryClient()) });
    expect(streams).toHaveLength(0);
  });

  it("renews an expired session and opens the stream again", async () => {
    const refreshSession = vi.fn().mockResolvedValue(true);
    renderHook(() => useWorkspaceEvents("acme"), {
      wrapper: wrapper(new QueryClient(), { refreshSession }),
    });
    await streams[0].answer(401);
    expect(refreshSession).toHaveBeenCalledTimes(1);
    expect(streams).toHaveLength(2);
  });

  it("opens the stream again after a lost connection, and not after a refusal", async () => {
    vi.useFakeTimers();
    renderHook(() => useWorkspaceEvents("acme"), { wrapper: wrapper(new QueryClient()) });
    await streams[0].unreachable();
    await act(() => vi.advanceTimersByTimeAsync(STREAM_FIRST_PAUSE_MS));
    expect(streams).toHaveLength(2);

    await streams[1].answer(403);
    await act(() => vi.advanceTimersByTimeAsync(10 * STREAM_LONGEST_PAUSE_MS));
    expect(streams).toHaveLength(2);
  });
});
