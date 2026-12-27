// Whether the server can be reached. A phone reports a connection on a Wi-Fi
// without internet, on a plane or in a hotel, where requests hang, fail, or
// get the sign-in page of that Wi-Fi. So a request without an answer from the
// server makes the app check the server, and a server that cannot be reached
// counts as no connection: the screens and the decision queue behave as they
// do offline. The check repeats until the server answers. A 4xx or 5xx is an
// answer.
import { MODEL_READ_TIMEOUT_MS } from "@neokapi/bowrain-client";
import { onlineManager } from "@tanstack/react-query";

/** How long a request may stay without an answer before the server is checked. */
export const SLOW_MS = 3_000;

/** How long the check waits for its answer. */
export const CHECK_MS = 5_000;

/**
 * How long a request waits for its answer at most, also while the server can
 * be reached. Expo's fetch sets no limit on iOS, and a decision whose
 * connection was lost without a sign would hold every later one back. It is
 * the limit of the slowest read, one that waits for a model.
 */
export const NO_ANSWER_MS = MODEL_READ_TIMEOUT_MS;

/** The waits between checks while the server cannot be reached. The last one repeats. */
export const CHECK_AGAIN_MS = [5_000, 10_000, 20_000, 30_000] as const;

/** Answers without a sign-in and without reading the database. */
const HEALTH = "/api/v1/health";

/** "Network Authentication Required": the network answers in place of the server. */
const SIGN_IN_TO_NETWORK = 511;

/**
 * Whether an answer comes from the network rather than the server: the page
 * where a hotel or an airline asks for a sign-in. The server answers JSON, so
 * a page with a good status is not its answer.
 */
function isNetworkPage(res: Response): boolean {
  if (res.status === SIGN_IN_TO_NETWORK) return true;
  return res.ok && (res.headers.get("content-type") ?? "").includes("text/html");
}

export interface Reachability {
  /** `fetch` for the requests to the server. */
  fetch: typeof fetch;
  /** The address of the server, or undefined while signed out. */
  setServer: (url: string | undefined) => void;
  /** Whether the platform reports a connection. */
  setConnected: (connected: boolean) => void;
  /** Whether the app is in the foreground. In the background nothing repeats the check. */
  setActive: (active: boolean) => void;
}

export function createReachability(
  onChange: (online: boolean) => void,
  request: typeof fetch = (input, init) => fetch(input, init),
): Reachability {
  let server: string | undefined;
  let connected = true;
  let active = true;
  let reachable = true;
  let failures = 0;
  let again: ReturnType<typeof setTimeout> | undefined;
  let running: { abort: AbortController; done: Promise<void> } | undefined;
  /** Requests without an answer yet. */
  const waiting = new Set<AbortController>();

  const report = () => onChange(connected && reachable);

  /** What was found holds no longer: the server counts as reachable until a request fails. */
  const reset = () => {
    clearTimeout(again);
    running?.abort.abort();
    running = undefined;
    reachable = true;
    failures = 0;
  };

  /** Whether the server itself answers: with a failure, or with its state as JSON. */
  const answers = async (url: string, signal: AbortSignal): Promise<boolean> => {
    try {
      const res = await request(`${url}${HEALTH}`, { signal, cache: "no-store" });
      if (res.status === SIGN_IN_TO_NETWORK) return false;
      if (res.status >= 400) return true;
      const body = JSON.parse(await res.text()) as { status?: unknown } | null;
      return typeof body?.status === "string";
    } catch {
      return false;
    }
  };

  /** Checks the server, or joins the check that runs. */
  const check = (): Promise<void> => {
    if (running) return running.done;
    if (!server || !connected) return Promise.resolve();
    clearTimeout(again);
    const url = server;
    const abort = new AbortController();
    const limit = setTimeout(() => abort.abort(), CHECK_MS);
    const run = { abort, done: Promise.resolve() };
    running = run;
    run.done = answers(url, abort.signal).then((ok) => {
      clearTimeout(limit);
      // Another server, or a change of the connection, ended this check.
      if (running !== run) return;
      running = undefined;
      if (!ok && active) {
        const wait = CHECK_AGAIN_MS[Math.min(failures, CHECK_AGAIN_MS.length - 1)];
        again = setTimeout(() => void check(), wait);
      }
      failures = ok ? 0 : failures + 1;
      if (ok === reachable) return;
      reachable = ok;
      report();
      // A request that hangs now would hold its screen, or the decisions
      // behind it, also after the server is back.
      if (!ok) for (const r of waiting) r.abort();
    });
    return run.done;
  };

  return {
    // A failure reaches the caller after the check, so whether the caller
    // tries again now or waits follows from what the check found. A request
    // ended here fails like one whose connection was lost: the server may have
    // acted on it, which the decisions allow for when they are sent again.
    async fetch(input, init) {
      const caller = init?.signal;
      const own = new AbortController();
      const onCallerAbort = () => own.abort();
      if (caller?.aborted) onCallerAbort();
      else caller?.addEventListener("abort", onCallerAbort);
      waiting.add(own);
      const slow = setTimeout(() => void check(), SLOW_MS);
      const limit = setTimeout(() => own.abort(), NO_ANSWER_MS);
      try {
        const res = await request(input, { ...init, signal: own.signal });
        // Read as an answer, the page would take the place of what the phone
        // holds, and end the session when it answers a token refresh.
        if (isNetworkPage(res)) throw new TypeError("the network answered in place of the server");
        if (!reachable) void check();
        return res;
      } catch (err) {
        if (reachable && !caller?.aborted) await check();
        throw err;
      } finally {
        clearTimeout(slow);
        clearTimeout(limit);
        waiting.delete(own);
      }
    },
    setServer(url) {
      if (url === server) return;
      server = url;
      reset();
      report();
    },
    setConnected(now) {
      if (now !== connected) reset();
      connected = now;
      report();
    },
    setActive(now) {
      if (now === active) return;
      active = now;
      clearTimeout(again);
      failures = 0;
      if (now && !reachable) void check();
    },
  };
}

/** The server of the session. It gives the query client its online state. */
export const serverReach = createReachability((online) => onlineManager.setOnline(online));
