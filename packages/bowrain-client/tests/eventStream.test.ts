import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";

import {
  changeOf,
  createBowrainClient,
  createEventParser,
  followEvents,
  NetworkError,
  STREAM_FIRST_PAUSE_MS,
  STREAM_HEALTHY_MS,
  STREAM_LONGEST_PAUSE_MS,
  type EventStreamOptions,
  type ServerEvent,
} from "../src/index.ts";

type Init = { headers: Record<string, string>; signal: AbortSignal };

/** A stream the test writes to and ends. */
interface Answer {
  status: number;
  send: (text: string) => void;
  end: () => void;
  fail: () => void;
  response: { ok: boolean; status: number; body: ReadableStream<Uint8Array> };
}

function answer(status = 200): Answer {
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  const body = new ReadableStream<Uint8Array>({ start: (c) => void (controller = c) });
  return {
    status,
    send: (text) => controller.enqueue(new TextEncoder().encode(text)),
    end: () => controller.close(),
    fail: () => controller.error(new TypeError("connection lost")),
    response: { ok: status < 400, status, body },
  };
}

/** Follows a stream whose attempts are answered by `answers` in turn; the last one answers the rest. */
function follow(answers: (Answer | "unreachable")[], more: Partial<EventStreamOptions> = {}) {
  const requests: Init[] = [];
  const log: string[] = [];
  const close = followEvents({
    url: "/api/v1/acme/events",
    fetch: async (_url, init) => {
      const next = answers[Math.min(requests.length, answers.length - 1)];
      requests.push(init);
      if (next === "unreachable") throw new TypeError("Failed to fetch");
      return next.response;
    },
    onOpen: () => log.push("open"),
    onLost: () => log.push("lost"),
    onRefused: () => log.push("refused"),
    onEvent: (e) => log.push(`${e.event}:${e.data}`),
    ...more,
  });
  return { requests, log, close };
}

const settle = () => vi.advanceTimersByTimeAsync(0);
const pass = (ms: number) => vi.advanceTimersByTimeAsync(ms);

describe("followEvents", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    // The longest pause of each step: the tests name the exact moment.
    vi.spyOn(Math, "random").mockReturnValue(1);
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("reports the events of an open stream", async () => {
    const stream = answer();
    const { log, requests } = follow([stream], { headers: () => ({ Authorization: "Bearer t" }) });
    await settle();
    stream.send(': connected\n\nevent: change\ndata: {"type":"a"}\n\ndata: one\ndata: two\n\n');
    await settle();
    expect(log).toEqual(["open", 'change:{"type":"a"}', "message:one\ntwo"]);
    expect(requests[0].headers).toEqual({
      Accept: "text/event-stream",
      Authorization: "Bearer t",
    });
  });

  it.each([400, 403, 404, 410])("ends on a %i", async (status) => {
    const { log, requests } = follow([answer(status)]);
    await pass(10 * STREAM_LONGEST_PAUSE_MS);
    expect(requests).toHaveLength(1);
    expect(log).toEqual(["refused"]);
  });

  it("ends when the server says that the stream is closed for this caller", async () => {
    const stream = answer();
    const { log, requests } = follow([stream]);
    await settle();
    stream.send("event: closed\n\n");
    stream.end();
    await pass(10 * STREAM_LONGEST_PAUSE_MS);
    expect(requests).toHaveLength(1);
    expect(log).toEqual(["open", "refused"]);
  });

  it.each([500, 502, 503, 408, 429])("tries again after a %i", async (status) => {
    const { log, requests } = follow([answer(status), answer()]);
    await settle();
    expect(requests).toHaveLength(1);
    await pass(STREAM_FIRST_PAUSE_MS);
    expect(requests).toHaveLength(2);
    expect(log).toEqual(["lost", "open"]);
  });

  it("tries again after a lost connection, with a pause that grows to a limit", async () => {
    const { requests } = follow(["unreachable"]);
    await settle();
    const waited: number[] = [];
    for (let pause = STREAM_FIRST_PAUSE_MS, i = 0; i < 8; i++) {
      const before = requests.length;
      await pass(pause - 1);
      expect(requests).toHaveLength(before);
      await pass(1);
      expect(requests).toHaveLength(before + 1);
      waited.push(pause);
      pause = Math.min(pause * 2, STREAM_LONGEST_PAUSE_MS);
    }
    expect(Math.max(...waited)).toBe(STREAM_LONGEST_PAUSE_MS);
  });

  it("starts with the short pause again only after a stream that lasted", async () => {
    const [brief, long] = [answer(), answer()];
    const { requests } = follow(["unreachable", "unreachable", brief, long, answer()]);
    await pass(STREAM_FIRST_PAUSE_MS * 3); // two failures: 1 s, 2 s
    expect(requests).toHaveLength(3);
    brief.fail();
    await pass(STREAM_FIRST_PAUSE_MS * 4 - 1); // a stream that ended at once does not reset the pause
    expect(requests).toHaveLength(3);
    await pass(1);
    expect(requests).toHaveLength(4);
    await pass(STREAM_HEALTHY_MS);
    long.end();
    await pass(STREAM_FIRST_PAUSE_MS);
    expect(requests).toHaveLength(5);
  });

  it("resumes from the last event", async () => {
    const stream = answer();
    const { requests } = follow([stream, answer()]);
    await settle();
    stream.send("id: 7\ndata: a\n\ndata: without an id\n\n");
    await settle();
    stream.fail();
    await pass(STREAM_FIRST_PAUSE_MS);
    expect(requests[0].headers["Last-Event-ID"]).toBeUndefined();
    expect(requests[1].headers["Last-Event-ID"]).toBe("7");
  });

  it("renews the session once after a 401", async () => {
    const refresh = vi.fn().mockResolvedValue(true);
    const { log, requests } = follow([answer(401), answer()], { refresh });
    await settle();
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(requests).toHaveLength(2);
    expect(log).toEqual(["open"]);
  });

  it("ends when a renewed session is refused as well", async () => {
    const refresh = vi.fn().mockResolvedValue(true);
    const { log, requests } = follow([answer(401)], { refresh });
    await pass(10 * STREAM_LONGEST_PAUSE_MS);
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(requests).toHaveLength(2);
    expect(log).toEqual(["refused"]);
  });

  it("ends when the session is over, and when nothing can renew it", async () => {
    for (const refresh of [vi.fn().mockResolvedValue(false), undefined]) {
      const { log, requests } = follow([answer(401)], { refresh });
      await pass(10 * STREAM_LONGEST_PAUSE_MS);
      expect(requests).toHaveLength(1);
      expect(log).toEqual(["refused"]);
    }
  });

  it("tries again when the session could not be asked about", async () => {
    const refresh = vi
      .fn()
      .mockRejectedValueOnce(new TypeError("Failed to fetch"))
      .mockResolvedValue(true);
    const { log, requests } = follow([answer(401), answer(401), answer()], { refresh });
    await pass(STREAM_FIRST_PAUSE_MS);
    expect(refresh).toHaveBeenCalledTimes(2);
    expect(requests).toHaveLength(3);
    expect(log).toEqual(["lost", "open"]);
  });

  it("reports nothing after it was closed", async () => {
    const stream = answer();
    const { log, close, requests } = follow([stream]);
    await settle();
    close();
    expect(requests[0].signal.aborted).toBe(true);
    stream.send("data: late\n\n");
    stream.end();
    await pass(10 * STREAM_LONGEST_PAUSE_MS);
    expect(log).toEqual(["open"]);
    expect(requests).toHaveLength(1);
  });

  it("stops waiting when it is closed between two attempts", async () => {
    const { close, requests } = follow(["unreachable"]);
    await settle();
    close();
    await pass(10 * STREAM_LONGEST_PAUSE_MS);
    expect(requests).toHaveLength(1);
    expect(vi.getTimerCount()).toBe(0);
  });
});

describe("a client's streams", () => {
  it("carry the token of the moment and renew it like a request does", async () => {
    let token = "old";
    const seen: string[] = [];
    const client = createBowrainClient({
      baseUrl: "https://bowrain.example/",
      getAccessToken: () => token,
      onUnauthorized: async () => (token = "new"),
    });
    const opened = new Promise<void>((resolve) => {
      const close = client.follow("/acme/events?project=p1", {
        fetch: async (url, init) => {
          seen.push(`${url} ${init.headers.Authorization}`);
          return answer(token === "new" ? 200 : 401).response;
        },
        onEvent: () => undefined,
        onOpen: () => {
          close();
          resolve();
        },
      });
    });
    await opened;
    const url = "https://bowrain.example/api/v1/acme/events?project=p1";
    expect(seen).toEqual([`${url} Bearer old`, `${url} Bearer new`]);
  });

  it("fail a request with the reason the session could not be renewed", async () => {
    const client = createBowrainClient({
      baseUrl: "https://bowrain.example",
      getAccessToken: () => "old",
      onUnauthorized: () => Promise.reject(new NetworkError("offline")),
      fetch: async () => new Response("{}", { status: 401 }),
    });
    await expect(client.me()).rejects.toThrow("offline");
  });
});

describe("createEventParser", () => {
  const all = (chunks: string[]): ServerEvent[] => {
    const parse = createEventParser();
    return chunks.flatMap((chunk) => parse(chunk));
  };

  it("reads events across chunk boundaries and skips comments", () => {
    expect(
      all([
        ': connected\n\nevent: change\nid: 3\ndata: {"type":"rec',
        'ipe.changed"}\n\n: heartbeat\n\n',
      ]),
    ).toEqual([{ event: "change", data: '{"type":"recipe.changed"}', id: "3" }]);
  });

  it("reads line ends of either kind, also one split over two chunks", () => {
    expect(all(["data: a\r", "\n\r\ndata: b\r\n\r\n"]).map((e) => e.data)).toEqual(["a", "b"]);
  });

  it("keeps an event without data, and drops one without a name or data", () => {
    expect(all(["event: closed\n\nid: 1\n\n"])).toEqual([{ event: "closed", data: "", id: "" }]);
  });
});

describe("changeOf", () => {
  it("reads the change of a change event only", () => {
    const event = (name: string, data: string): ServerEvent => ({ event: name, data, id: "" });
    expect(changeOf(event("change", '{"type":"block.updated","blockId":"b1"}'))).toEqual({
      type: "block.updated",
      blockId: "b1",
    });
    expect(changeOf(event("message", '{"type":"block.updated"}'))).toBeNull();
    expect(changeOf(event("change", "not json"))).toBeNull();
    expect(changeOf(event("change", "null"))).toBeNull();
    expect(changeOf(event("change", '{"projectId":"p1"}'))).toBeNull();
  });
});
