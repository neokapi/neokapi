// A phone on a Wi-Fi without internet: the platform reports a connection, and
// the server cannot be reached. The network here hangs, refuses, or answers
// with its own sign-in page.
import { isNetworkError, type DeckCard } from "@neokapi/bowrain-client";
import { onlineManager, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { act, render, screen } from "@testing-library/react-native";
import * as SecureStore from "expo-secure-store";
import Storage from "expo-sqlite/kv-store";
import { Text } from "react-native";

import { QueryState } from "../components/List";
import { QueryProvider } from "../components/QueryProvider";
import { AuthProvider, useAuth } from "../lib/auth";
import { holdDecision, readLog, readNotices, releaseDue } from "../lib/decisions";
import {
  CHECK_AGAIN_MS,
  CHECK_MS,
  createReachability,
  NO_ANSWER_MS,
  SLOW_MS,
} from "../lib/reachability";
import { useReadState } from "../lib/readState";

jest.mock("expo-web-browser", () => ({ maybeCompleteAuthSession: jest.fn() }));

const SERVER = "https://server";
const HEALTH = `${SERVER}/api/v1/health`;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json; charset=UTF-8" },
  });
const signInPage = (status = 200) =>
  new Response("<html><body>Welcome aboard. Sign in for Wi-Fi.</body></html>", {
    status,
    headers: { "content-type": "text/html; charset=utf-8" },
  });
/** No answer until the app ends the request: Expo's fetch sets no limit on iOS. */
const hang = (init?: RequestInit) =>
  new Promise<Response>((_resolve, reject) =>
    init?.signal?.addEventListener("abort", () => reject(new Error("Aborted"))),
  );
/** The longest wait until a check finds the server again. */
const FOUND_AGAIN_MS = CHECK_MS + CHECK_AGAIN_MS[CHECK_AGAIN_MS.length - 1];
const refuse = () => Promise.reject(new TypeError("Network request failed"));

type Network = (url: string, init?: RequestInit) => Promise<Response>;
const internet: Network = async (url) => json(200, url === HEALTH ? { status: "ok" } : { ok: 1 });

/** The networks where the platform reports a connection and no request gets through. */
const withoutInternet: [string, Network][] = [
  ["hangs", (_url, init) => hang(init)],
  ["refuses", refuse],
  ["answers with its sign-in page", async () => signInPage()],
  ["answers with a 511", async () => signInPage(511)],
];

let network: Network;
let asked: string[];
const request = ((url: string, init?: RequestInit) => {
  asked.push(String(url));
  return network(String(url), init);
}) as typeof fetch;
const checks = () => asked.filter((u) => u === HEALTH).length;

beforeEach(() => {
  jest.useFakeTimers();
  asked = [];
  network = internet;
});
afterEach(() => jest.useRealTimers());

const later = (ms: number) => act(async () => void (await jest.advanceTimersByTimeAsync(ms)));

describe("the server check", () => {
  let online: boolean[];
  function reach() {
    online = [];
    const r = createReachability((v) => online.push(v), request);
    r.setServer(SERVER);
    return r;
  }
  const now = () => online[online.length - 1];
  /** A request whose failure the test reads later. */
  const ask = (r: ReturnType<typeof reach>, init?: RequestInit) => {
    const out: { res?: Response; err?: unknown } = {};
    void r.fetch(`${SERVER}/api/v1/auth/me`, init).then(
      (res) => (out.res = res),
      (err: unknown) => (out.err = err),
    );
    return out;
  };

  it.each(withoutInternet)(
    "is offline when the network %s, and online again by itself",
    async (_n, bad) => {
      const r = reach();
      network = bad;
      const out = ask(r);
      await later(SLOW_MS + CHECK_MS);
      expect(now()).toBe(false);
      expect(out.err).toBeDefined();
      network = internet;
      await later(FOUND_AGAIN_MS);
      expect(now()).toBe(true);
      // Nothing is checked while requests are answered.
      const before = checks();
      ask(r);
      await later(60_000);
      expect(checks()).toBe(before);
    },
  );

  it("waits longer between checks, up to half a minute", async () => {
    const r = reach();
    network = refuse;
    ask(r);
    await later(0);
    expect(checks()).toBe(1);
    for (const wait of [...CHECK_AGAIN_MS, 30_000, 30_000]) {
      const before = checks();
      await later(wait - 1);
      expect(checks()).toBe(before);
      await later(1);
      expect(checks()).toBe(before + 1);
    }
  });

  it.each([401, 404, 500, 502, 503])("takes a %i as an answer", async (status) => {
    const r = reach();
    network = async () =>
      new Response("<html></html>", { status, headers: { "content-type": "text/html" } });
    const out = ask(r);
    await later(60_000);
    expect(out.res?.status).toBe(status);
    // The check gets the same answer, and it is one too.
    network = async (url) => (url === HEALTH ? new Response("", { status }) : refuse());
    ask(r);
    await later(60_000);
    expect(now()).toBe(true);
  });

  it.each(["{}", "null", '"ok"'])(
    "takes the body %s for the answer of another server",
    async (body) => {
      const r = reach();
      network = async (url) => (url === HEALTH ? new Response(body, { status: 200 }) : refuse());
      ask(r);
      await later(0);
      expect(now()).toBe(false);
    },
  );

  it("stays online while the server answers and one request is slow or fails", async () => {
    const r = reach();
    network = (url, init) => (url === HEALTH ? internet(url) : hang(init));
    const slow = ask(r);
    await later(20_000);
    expect(now()).toBe(true);
    expect(slow).toEqual({});
    network = (url) => (url === HEALTH ? internet(url) : refuse());
    const failed = ask(r);
    await later(0);
    expect(failed.err).toBeInstanceOf(TypeError);
    expect(now()).toBe(true);
  });

  it("reports a failure after the check, so the caller waits for the server", async () => {
    const r = reach();
    network = (url, init) => (url === HEALTH ? hang(init) : refuse());
    const out = ask(r);
    await later(CHECK_MS - 1);
    expect(out.err).toBeUndefined();
    await later(1);
    expect(out.err).toBeDefined();
    expect(now()).toBe(false);
  });

  it("ends every request that hangs once the server cannot be reached", async () => {
    const r = reach();
    network = (_url, init) => hang(init);
    const read = ask(r);
    const write = ask(r, { method: "POST", body: "{}" });
    await later(SLOW_MS + CHECK_MS - 1);
    expect([read, write]).toEqual([{}, {}]);
    await later(1);
    expect(read.err).toBeDefined();
    expect(write.err).toBeDefined();
  });

  it("ends a request without an answer while the server can be reached", async () => {
    const r = reach();
    network = (url, init) => (url === HEALTH ? internet(url) : hang(init));
    const write = ask(r, { method: "POST", body: "{}" });
    await later(NO_ANSWER_MS - 1);
    expect(write).toEqual({});
    await later(1);
    expect(write.err).toBeDefined();
    expect(now()).toBe(true);
  });

  it("repeats no check in the background, and checks at once on the return", async () => {
    const r = reach();
    network = refuse;
    ask(r);
    await later(0);
    r.setActive(false);
    await later(10 * 60_000);
    expect(checks()).toBe(1);
    network = internet;
    r.setActive(true);
    await later(0);
    expect(now()).toBe(true);
  });

  it("checks once for a request that fails in the background", async () => {
    const r = reach();
    network = refuse;
    r.setActive(false);
    ask(r);
    await later(10 * 60_000);
    expect(checks()).toBe(1);
    expect(now()).toBe(false);
  });

  it("starts over when the connection changes", async () => {
    const r = reach();
    network = refuse;
    ask(r);
    await later(0);
    expect(now()).toBe(false);
    r.setConnected(false);
    const before = checks();
    await later(60_000);
    expect(checks()).toBe(before);
    expect(now()).toBe(false);
    r.setConnected(true);
    expect(now()).toBe(true);
  });
});

describe("the app on a Wi-Fi without internet", () => {
  const realFetch = globalThis.fetch;
  let auth: ReturnType<typeof useAuth>;
  let qc: QueryClient;

  function Reads({ name }: { name: string }) {
    const { client } = useAuth();
    const query = useQuery({ queryKey: ["reads", name], queryFn: () => client.me(), staleTime: 0 });
    const read = useReadState(query);
    if (read !== "ready") return <QueryState query={query} shape="lines" size="inline" />;
    return <Text>{`shown: ${String(query.data?.name)}`}</Text>;
  }
  function Probe() {
    auth = useAuth();
    qc = useQueryClient();
    return <Reads name="me" />;
  }
  const open = async () => {
    await render(
      <AuthProvider>
        <QueryProvider>
          <Probe />
        </QueryProvider>
      </AuthProvider>,
    );
    await later(100);
  };

  const card = {
    key: "b1:nb",
    blockId: "b1",
    item: "docs/start.md",
    locale: "nb",
    sourceLocale: "en",
    source: [{ text: "Hello" }],
    target: [{ text: "Hei" }],
    targetRevision: "r1",
  } as unknown as DeckCard;
  const decide = (id = "d1") =>
    act(async () => {
      holdDecision(qc, {
        id,
        scope: { workspace: "acme", project: "p1" },
        card,
        kind: "approve",
        madeAt: Date.now(),
      });
      releaseDue(qc, Date.now(), true);
    });
  let sent: number;
  const works: Network = async (url, init) => {
    if (url === HEALTH) return json(200, { status: "ok" });
    if (url.endsWith("/auth/me")) return json(200, { id: "u1", name: "Anna", email: "a@e.com" });
    if (init?.method === "POST" && url.includes("/changes")) {
      sent += 1;
      return json(200, { status: "applied", ops: [{ status: "applied", after: "r2" }] });
    }
    return json(200, {});
  };

  beforeEach(async () => {
    sent = 0;
    network = works;
    for (const key of Storage.getAllKeysSync()) Storage.removeItemSync(key);
    await SecureStore.setItemAsync(
      "bowrain.session",
      JSON.stringify({ serverUrl: SERVER, accessToken: "a", refreshToken: "r1", userId: "u1" }),
    );
    globalThis.fetch = request;
  });
  afterEach(async () => {
    await screen.unmount();
    qc.clear();
    globalThis.fetch = realFetch;
    onlineManager.setOnline(true);
  });

  it.each(withoutInternet)(
    "shows that a screen is not on this device when the network %s, and loads it by itself",
    async (_n, bad) => {
      network = bad;
      await open();
      await later(SLOW_MS + CHECK_MS + 5_000);
      expect(onlineManager.isOnline()).toBe(false);
      expect(screen.getByText("Not on this device")).toBeTruthy();
      network = works;
      await later(FOUND_AGAIN_MS);
      expect(screen.getByText("shown: Anna")).toBeTruthy();
    },
  );

  it.each(withoutInternet)(
    "keeps what the screen shows and the session when the network %s",
    async (_n, bad) => {
      await open();
      expect(screen.getByText("shown: Anna")).toBeTruthy();
      network = bad;
      await act(async () => void qc.invalidateQueries({ queryKey: ["reads"] }));
      await later(60_000);
      expect(screen.getByText("shown: Anna")).toBeTruthy();
      expect(auth.session?.accessToken).toBe("a");
    },
  );

  it("keeps the session when the network's page answers the token refresh", async () => {
    await open();
    network = async (url) =>
      url.endsWith("/auth/me") ? json(401, { error: "expired" }) : signInPage();
    await act(async () => void qc.invalidateQueries({ queryKey: ["reads"] }));
    await later(60_000);
    expect(asked.some((u) => u.includes("/auth/refresh"))).toBe(true);
    expect(auth.session?.refreshToken).toBe("r1");
  });

  it.each(withoutInternet)(
    "keeps a decision until the server answers, however often the network %s",
    async (_n, bad) => {
      await open();
      network = bad;
      await decide();
      // The network comes and goes: the server answers one check, and the
      // decision fails again on its way.
      for (let i = 0; i < 8; i += 1) {
        let answered = false;
        network = (url, init) => {
          if (url !== HEALTH || answered) return bad(url, init);
          answered = true;
          return works(url);
        };
        await later(60_000);
        expect(answered).toBe(true);
      }
      expect(readLog(qc).map((e) => e.phase)).toEqual(["queued"]);
      expect(readNotices(qc)).toEqual([]);
      network = works;
      await later(120_000);
      expect(sent).toBe(1);
      expect(readLog(qc).map((e) => e.phase)).toEqual(["done"]);
    },
  );

  it("sends the decisions behind one whose connection was lost without a sign", async () => {
    await open();
    let first = true;
    network = (url, init) => {
      if (init?.method !== "POST" || !first) return works(url, init);
      first = false;
      return hang(init);
    };
    await decide("d1");
    await decide("d2");
    await later(NO_ANSWER_MS + 5_000);
    expect(readLog(qc).map((e) => e.phase)).toEqual(["done", "done"]);
    expect(sent).toBe(2);
  });

  it("raises the page of the network as a failure of the network", async () => {
    await open();
    network = async () => signInPage();
    const err = await act(async () => auth.client.me().catch((e: unknown) => e));
    expect(isNetworkError(err)).toBe(true);
  });
});
