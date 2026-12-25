import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { ApiAdapter, JobState } from "@neokapi/ui";
import { followJob } from "./follow-job";

/** An adapter whose job answers each status in turn, and then the last one again. */
function jobAdapter(statuses: JobState["status"][], error?: string) {
  const getJob = vi.fn(async (_ws: string, id: string) => ({
    id,
    status: statuses.length > 1 ? statuses.shift()! : statuses[0],
    progress: 0,
    ...(error && { error }),
  }));
  return { api: { getJob } as Pick<ApiAdapter, "getJob">, getJob };
}

describe("following a job", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  const signal = () => new AbortController().signal;

  it("waits longer between reads, up to 5 s, until the job completes", async () => {
    const { api, getJob } = jobAdapter([
      "queued",
      "processing",
      "processing",
      "processing",
      "processing",
      "completed",
    ]);
    const done = followJob(api, "acme", "job-1", signal());
    for (const ms of [1000, 2000, 4000, 5000, 5000]) {
      await vi.advanceTimersByTimeAsync(ms - 1);
      const before = getJob.mock.calls.length;
      await vi.advanceTimersByTimeAsync(1);
      expect(getJob.mock.calls.length).toBe(before + 1);
    }
    await expect(done).resolves.toBe(true);
    expect(getJob).toHaveBeenCalledTimes(6);
  });

  it("gives up after 10 minutes", async () => {
    const { api } = jobAdapter(["processing"]);
    const done = followJob(api, "acme", "job-1", signal());
    await vi.advanceTimersByTimeAsync(10 * 60 * 1000 + 5000);
    await expect(done).resolves.toBe(false);
  });

  it("reports a failed job with the job's own error", async () => {
    const { api } = jobAdapter(["failed"], "the stream holds no items");
    await expect(followJob(api, "acme", "job-1", signal())).rejects.toThrow(
      "the stream holds no items",
    );
  });

  it("stops reading the job once nobody waits for it", async () => {
    const { api, getJob } = jobAdapter(["processing"]);
    const nobody = new AbortController();
    const done = followJob(api, "acme", "job-1", nobody.signal);
    await vi.advanceTimersByTimeAsync(0);
    nobody.abort();
    await expect(done).resolves.toBe(false);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(getJob).toHaveBeenCalledTimes(1);
  });

  it("schedules no wait when the read in flight answers after that", async () => {
    let answer: (v: JobState) => void = () => {};
    const getJob = vi.fn(() => new Promise<JobState>((resolve) => (answer = resolve)));
    const nobody = new AbortController();
    const done = followJob(
      { getJob } as Pick<ApiAdapter, "getJob">,
      "acme",
      "job-1",
      nobody.signal,
    );
    await vi.advanceTimersByTimeAsync(0);
    nobody.abort();
    answer({ id: "job-1", status: "processing", progress: 0 } as JobState);
    await expect(done).resolves.toBe(false);
    expect(vi.getTimerCount()).toBe(0);
    expect(getJob).toHaveBeenCalledTimes(1);
  });
});
