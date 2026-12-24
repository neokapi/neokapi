// The server's event streams, read as server-sent events over a streaming
// fetch. One rule for every stream and every app says when a stream that ended
// is opened again: after a lost connection or a failure of the server, with a
// growing pause, and never after a refusal.

/** One event of a stream. */
export interface ServerEvent {
  /** The event's name, "message" where the server gives none. */
  event: string;
  data: string;
  /** The id a stream resumes from, or "" for an event that has none. */
  id: string;
}

/** A change the workspace's event stream (`GET /:ws/events`) relays, as its `change` events carry it. */
export interface WorkspaceChangeEvent {
  type: string;
  projectId?: string;
  stream?: string;
  itemName?: string;
  blockId?: string;
  changedBy?: string;
  changeType?: string;
  actor?: string;
  /** The request the change came on (`X-Request-ID`). A run's change has none. */
  requestId?: string;
  /** The state of the run a `convergence.stream.changed` is about. */
  runState?: string;
}

/** The change an event carries, or null for another event and for one that does not parse. */
export function changeOf(event: ServerEvent): WorkspaceChangeEvent | null {
  if (event.event !== "change") return null;
  try {
    const change = JSON.parse(event.data) as WorkspaceChangeEvent | null;
    return typeof change?.type === "string" ? change : null;
  } catch {
    return null;
  }
}

/** The part of `fetch` a stream needs. The mobile app passes `expo/fetch`, whose body can be read as it arrives. */
export type StreamFetch = (
  url: string,
  init: { headers: Record<string, string>; signal: AbortSignal },
) => Promise<{ ok: boolean; status: number; body: ReadableStream<Uint8Array> | null }>;

export interface EventStreamOptions {
  url: string;
  /** Headers for each attempt, such as the access token of the moment. */
  headers?: () => Record<string, string> | Promise<Record<string, string>>;
  fetch?: StreamFetch;
  /**
   * Renews the session after a 401. True opens the stream again at once, false
   * says that the session is over and ends it. A rejection says that the
   * session could not be asked about, and counts as a lost connection.
   */
  refresh?: () => Promise<boolean>;
  onEvent: (event: ServerEvent) => void;
  /** The stream is open: the first time, and after each lost connection. */
  onOpen?: () => void;
  /** The connection was lost and is tried again. */
  onLost?: () => void;
  /** The stream is over and is not tried again: the caller may not have it. */
  onRefused?: () => void;
}

/** The pause before the first new attempt. It doubles with each one after it. */
export const STREAM_FIRST_PAUSE_MS = 1000;
/** The longest pause between two attempts. */
export const STREAM_LONGEST_PAUSE_MS = 30_000;
/** How long a stream has to stay open for the pause to start small again. */
export const STREAM_HEALTHY_MS = 30_000;

/** The event the server ends a stream with when the caller may no longer have it. */
const CLOSED = "closed";

/**
 * Follows an event stream until it is refused or the returned function is
 * called. Nothing is reported after that call.
 *
 * - A lost connection, a stream that ends and an answer of 5xx (or 408 or 429,
 *   which ask for a later try) are tried again after a pause.
 * - A 401 renews the session once. A second one in a row ends the stream.
 * - Any other 4xx ends the stream, and so does the server's `closed` event.
 *
 * A new attempt sends the id of the last event as `Last-Event-ID`, so a stream
 * that can resume sends nothing twice.
 */
export function followEvents(options: EventStreamOptions): () => void {
  const controller = new AbortController();
  void follow(options, controller.signal);
  return () => controller.abort();
}

type Outcome = "lost" | "refused" | "signed-out";

async function follow(options: EventStreamOptions, signal: AbortSignal): Promise<void> {
  let pause = STREAM_FIRST_PAUSE_MS;
  let lastId = "";
  let renewed = false;

  const attempt = async (): Promise<Outcome> => {
    const own = options.headers ? await options.headers() : {};
    const res = await (options.fetch ?? fetch)(options.url, {
      headers: {
        Accept: "text/event-stream",
        ...(lastId ? { "Last-Event-ID": lastId } : {}),
        ...own,
      },
      signal,
    });
    if (signal.aborted) return "lost";
    if (!res.ok || !res.body) {
      void res.body?.cancel().catch(() => undefined);
      if (res.status === 401) return "signed-out";
      const later =
        res.status < 400 || res.status >= 500 || res.status === 408 || res.status === 429;
      return later ? "lost" : "refused";
    }
    options.onOpen?.();
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    const parse = createEventParser();
    for (;;) {
      const { done, value } = await reader.read();
      if (done || signal.aborted) return "lost";
      for (const event of parse(decoder.decode(value, { stream: true }))) {
        if (event.event === CLOSED) return "refused";
        if (event.id) lastId = event.id;
        options.onEvent(event);
        if (signal.aborted) return "lost";
      }
    }
  };

  while (!signal.aborted) {
    const since = Date.now();
    let outcome: Outcome;
    try {
      outcome = await attempt();
      if (outcome === "signed-out") {
        if (!renewed && (await options.refresh?.())) {
          renewed = true;
          continue;
        }
        outcome = "refused";
      }
    } catch {
      outcome = "lost";
    }
    renewed = false;
    if (signal.aborted) return;
    if (outcome === "refused") {
      options.onRefused?.();
      return;
    }
    options.onLost?.();
    if (Date.now() - since >= STREAM_HEALTHY_MS) pause = STREAM_FIRST_PAUSE_MS;
    await sleep(spread(pause), signal);
    pause = Math.min(pause * 2, STREAM_LONGEST_PAUSE_MS);
  }
}

/**
 * A point between half of the pause and all of it. The clients that lost the
 * same server at the same moment do not all come back at the same moment.
 */
function spread(pause: number): number {
  return pause / 2 + (Math.random() * pause) / 2;
}

/** Waits, or returns as soon as the signal aborts. */
function sleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const finish = () => {
      clearTimeout(timer);
      signal.removeEventListener("abort", finish);
      resolve();
    };
    const timer = setTimeout(finish, ms);
    signal.addEventListener("abort", finish);
  });
}

/**
 * Splits an event stream into its events. Feed it text as it arrives. It
 * returns the events that are complete and keeps the rest. A comment, such as
 * the server's heartbeat, is no event.
 */
export function createEventParser(): (chunk: string) => ServerEvent[] {
  let buffer = "";
  return (chunk) => {
    buffer = (buffer + chunk).replace(/\r\n/g, "\n");
    const out: ServerEvent[] = [];
    for (let end = buffer.indexOf("\n\n"); end >= 0; end = buffer.indexOf("\n\n")) {
      const lines = buffer.slice(0, end).split("\n");
      buffer = buffer.slice(end + 2);
      const event: ServerEvent = { event: "", data: "", id: "" };
      const data: string[] = [];
      for (const line of lines) {
        const colon = line.indexOf(":");
        if (colon <= 0) continue; // a comment
        const value = line.slice(colon + 1).replace(/^ /, "");
        const field = line.slice(0, colon);
        if (field === "event") event.event = value.trim();
        else if (field === "data") data.push(value);
        else if (field === "id") event.id = value.trim();
      }
      if (!event.event && data.length === 0) continue;
      event.event ||= "message";
      event.data = data.join("\n");
      out.push(event);
    }
    return out;
  };
}
