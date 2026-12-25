// Following a job of the server until it has ended.

import { useCallback, useEffect, useRef } from "react";
import type { ApiAdapter } from "@neokapi/ui";

/** How a job is followed. */
export interface JobPolling {
  /** The wait before the second read of the job. */
  firstMs: number;
  /** The longest wait between reads: each wait doubles up to it. */
  maxMs: number;
  /** How long a job is followed. */
  limitMs: number;
}

const POLLING: JobPolling = { firstMs: 1000, maxMs: 5000, limitMs: 10 * 60 * 1000 };

/** A job that failed, with the reason the server gives a member. */
export class JobFailed extends Error {}

const wait = (ms: number, signal: AbortSignal) =>
  new Promise<void>((resolve) => {
    if (signal.aborted) return resolve();
    const done = () => {
      clearTimeout(timer);
      signal.removeEventListener("abort", done);
      resolve();
    };
    const timer = setTimeout(done, ms);
    signal.addEventListener("abort", done);
  });

/**
 * Reads a job until it has ended, and tells whether it has: false once `signal`
 * or the time limit ended the wait. Rejects with a JobFailed for one that failed.
 */
export async function followJob(
  api: Pick<ApiAdapter, "getJob">,
  ws: string,
  id: string,
  signal: AbortSignal,
  polling?: Partial<JobPolling>,
): Promise<boolean> {
  const { firstMs, maxMs, limitMs } = { ...POLLING, ...polling };
  const giveUpAt = Date.now() + limitMs;
  for (let delay = firstMs; !signal.aborted; delay = Math.min(delay * 2, maxMs)) {
    const job = await api.getJob(ws, id);
    if (job.status === "completed") return true;
    if (job.status === "failed") throw new JobFailed(job.error);
    const left = giveUpAt - Date.now();
    if (left <= 0) return false;
    await wait(Math.min(delay, left), signal);
  }
  return false;
}

/** The signal that ends what a page follows, once the page is gone. */
export function useFollowing(): () => AbortSignal {
  const following = useRef(new AbortController());
  useEffect(() => {
    // Another mount of the same page, as in React's StrictMode, follows again.
    if (following.current.signal.aborted) following.current = new AbortController();
    return () => following.current.abort();
  }, []);
  return useCallback(() => following.current.signal, []);
}
