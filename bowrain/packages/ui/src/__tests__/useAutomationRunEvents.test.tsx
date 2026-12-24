import { describe, it, expect, vi, beforeEach, afterEach } from "vite-plus/test";
import { STREAM_FIRST_PAUSE_MS, STREAM_LONGEST_PAUSE_MS } from "@neokapi/bowrain-client";
import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import type { ApiAdapter } from "../api/adapter";
import { ApiProvider } from "../context/ApiContext";
import { useAutomationRunEvents } from "../hooks/useAutomationRunEvents";
import type { AutomationRun, AutomationStep } from "../types/api";
import { fakeStreams, type FakeStream } from "./fakeStreams";

function run(overrides: Partial<AutomationRun> = {}): AutomationRun {
  return {
    id: "run-1",
    project_id: "p1",
    trigger_type: "connector.push.completed",
    trigger_id: "evt-1",
    trigger_data: {},
    status: "running",
    step_count: 1,
    done_count: 0,
    started_at: "2026-09-05T10:00:00Z",
    ...overrides,
  };
}

function step(overrides: Partial<AutomationStep> = {}): AutomationStep {
  return {
    id: "step-1",
    run_id: "run-1",
    rule_id: "aB3xY9zQ",
    rule_name: "draft",
    action_type: "run_flow",
    status: "running",
    total_jobs: 0,
    done_jobs: 0,
    started_at: "2026-09-05T10:00:00Z",
    ...overrides,
  };
}

const adapter = {} as ApiAdapter;
const wrapper = ({ children }: { children: ReactNode }) => (
  <ApiProvider adapter={adapter}>{children}</ApiProvider>
);

describe("useAutomationRunEvents", () => {
  let streams: FakeStream[];
  beforeEach(() => {
    streams = fakeStreams();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it("opens the run's stream and folds each frame", async () => {
    const { result } = renderHook(() => useAutomationRunEvents("acme", "p1", "run-1"), { wrapper });

    expect(streams).toHaveLength(1);
    const [stream] = streams;
    expect(stream.url).toBe("/api/v1/acme/p1/automations/runs/run-1/events");
    expect(result.current).toEqual({ run: null, steps: null, done: false, connected: false });

    await stream.open();
    expect(result.current.connected).toBe(true);

    await stream.emit("message", { type: "snapshot", run: run(), steps: [step()] });
    expect(result.current.run?.status).toBe("running");
    expect(result.current.steps).toHaveLength(1);

    await stream.emit("message", {
      type: "step.finished",
      run: run({ done_count: 1 }),
      steps: [step({ status: "completed" })],
    });
    expect(result.current.run?.done_count).toBe(1);
    expect(result.current.steps?.[0].status).toBe("completed");

    await stream.emit("message", {
      type: "run.finished",
      run: run({ status: "completed", done_count: 1 }),
      steps: [step({ status: "completed" })],
    });
    expect(result.current.run?.status).toBe("completed");
    expect(result.current.done).toBe(false);

    await stream.emit("done", "{}");
    expect(result.current.done).toBe(true);
    expect(result.current.connected).toBe(false);
    expect(stream.closed).toBe(true);

    // The server ends the connection after done; that opens no other.
    await stream.end();
    expect(streams).toHaveLength(1);
  });

  it("drops a malformed frame and a frame without a run", async () => {
    const { result } = renderHook(() => useAutomationRunEvents("acme", "p1", "run-1"), { wrapper });
    await streams[0].open();
    await streams[0].emit("message", "not json");
    await streams[0].emit("message", { type: "snapshot" });
    expect(result.current.run).toBeNull();
    expect(result.current.steps).toBeNull();
  });

  it("opens nothing when disabled or without a run, and closes when the run changes", async () => {
    const { result, rerender } = renderHook(
      ({ runId, enabled }: { runId: string | null; enabled: boolean }) =>
        useAutomationRunEvents("acme", "p1", runId, enabled),
      { initialProps: { runId: "run-1", enabled: false }, wrapper },
    );
    expect(streams).toHaveLength(0);
    expect(result.current.connected).toBe(false);

    rerender({ runId: null, enabled: true });
    expect(streams).toHaveLength(0);

    rerender({ runId: "run-1", enabled: true });
    expect(streams).toHaveLength(1);
    await streams[0].open();
    await streams[0].emit("message", { type: "snapshot", run: run(), steps: [step()] });
    expect(result.current.run?.id).toBe("run-1");

    rerender({ runId: "run-2", enabled: true });
    expect(streams[0].closed).toBe(true);
    expect(streams).toHaveLength(2);
    expect(streams[1].url).toBe("/api/v1/acme/p1/automations/runs/run-2/events");
    // The previous run's state does not bleed into the next run's stream.
    expect(result.current).toEqual({ run: null, steps: null, done: false, connected: false });
  });

  it("opens the stream again after a lost connection", async () => {
    vi.useFakeTimers();
    const { result } = renderHook(() => useAutomationRunEvents("acme", "p1", "run-1"), { wrapper });
    await streams[0].open();
    expect(result.current.connected).toBe(true);

    await streams[0].end();
    expect(result.current.connected).toBe(false);
    expect(streams).toHaveLength(1);

    await act(() => vi.advanceTimersByTimeAsync(STREAM_FIRST_PAUSE_MS));
    expect(streams).toHaveLength(2);
    await streams[1].open();
    expect(result.current.connected).toBe(true);
  });

  it("does not ask again for a stream the server ends for the viewer", async () => {
    vi.useFakeTimers();
    const { result } = renderHook(() => useAutomationRunEvents("acme", "p1", "run-1"), { wrapper });
    await streams[0].open();
    await streams[0].send("event: closed\n\n");
    expect(result.current.connected).toBe(false);
    expect(result.current.done).toBe(false);
    await act(() => vi.advanceTimersByTimeAsync(10 * STREAM_LONGEST_PAUSE_MS));
    expect(streams).toHaveLength(1);
  });

  it("closes the stream on unmount", () => {
    const { unmount } = renderHook(() => useAutomationRunEvents("acme", "p1", "run-1"), {
      wrapper,
    });
    unmount();
    expect(streams[0].closed).toBe(true);
  });
});
