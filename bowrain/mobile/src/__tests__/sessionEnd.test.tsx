// A person's sign-out and a session the server refuses can arrive in either
// order. Whatever the order, the sign-out takes the person's decisions off
// the phone, and a refusal alone leaves them for the same person.
import { onlineManager, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { act, render, waitFor } from "@testing-library/react-native";
import * as SecureStore from "expo-secure-store";
import Storage from "expo-sqlite/kv-store";

import { QueryProvider } from "../components/QueryProvider";
import { AuthProvider, useAuth } from "../lib/auth";
import { holdDecision, releaseDue, type DecisionVars } from "../lib/decisions";
import { startSavedData } from "../lib/savedData";

const SERVER = "http://server";

/** The browser session, which the person closes. */
let mockBrowser: jest.Mock;

jest.mock("expo-web-browser", () => ({
  maybeCompleteAuthSession: () => undefined,
  openAuthSessionAsync: (...args: unknown[]) => mockBrowser(...args),
  openBrowserAsync: async () => ({ type: "cancel" }),
}));

// The app's own client, without the day-long collection timers that would keep
// the test process alive.
jest.mock("../lib/queryClient", () => ({
  ...jest.requireActual("../lib/queryClient"),
  createQueryClient: () => {
    const c = jest.requireActual("../lib/queryClient").createQueryClient();
    const { queries, mutations } = c.getDefaultOptions();
    c.setDefaultOptions({
      queries: { ...queries, gcTime: Infinity },
      mutations: { ...mutations, gcTime: Infinity },
    });
    return c;
  },
}));

const decision: DecisionVars = {
  id: "d1",
  scope: { workspace: "ws", project: "p" },
  card: {
    key: "b1:nb",
    blockId: "b1",
    item: "i18n/en.json",
    locale: "nb",
    collectionId: "",
    source: [{ text: "Source" }],
    target: [{ text: "Mål" }],
    targetRevision: "r:0000000000000001",
    group: "fast",
    notes: [],
    findingsCount: 0,
    failingFindingsCount: 0,
    ownWork: false,
  },
  kind: "approve",
  madeAt: 0,
};

/** The routes under test, each answered when the test lets it. */
type Route = () => Promise<Response>;
let refresh: Route;
let logout: Route;
let me: Route;
const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });

const realFetch = globalThis.fetch;
let auth: ReturnType<typeof useAuth>;
let qc: QueryClient;
function Probe() {
  auth = useAuth();
  qc = useQueryClient();
  return null;
}

const records = () => Storage.getAllKeysSync().filter((k) => k.startsWith("bowrain.decisions:"));
const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 20))));

/** A promise the test settles by hand. */
function held<T>() {
  let release!: (v: T) => void;
  const promise = new Promise<T>((r) => (release = r));
  return { promise, release };
}

async function openWithDecision() {
  await render(
    <AuthProvider>
      <QueryProvider>
        <Probe />
      </QueryProvider>
    </AuthProvider>,
  );
  await waitFor(() => expect(auth.ready).toBe(true));
  await settle();
  onlineManager.setOnline(false);
  await act(async () => {
    holdDecision(qc, { ...decision, madeAt: Date.now() });
    releaseDue(qc, Date.now(), true);
  });
  await settle();
  expect(records()).toHaveLength(1);
}

beforeEach(async () => {
  // The session of the test before has ended. This one starts as after a sign-in.
  await startSavedData();
  for (const key of Storage.getAllKeysSync()) Storage.removeItemSync(key);
  await SecureStore.setItemAsync(
    "bowrain.session",
    JSON.stringify({
      serverUrl: SERVER,
      accessToken: "old",
      refreshToken: "r1",
      userId: "u-anna",
      email: "anna@example.com",
    }),
  );
  refresh = async () => json(401, { error: "the refresh token is not valid" });
  logout = async () => json(200, {});
  mockBrowser = jest.fn(async () => ({ type: "cancel" }));
  me = async () => json(401, { error: "expired" });
  globalThis.fetch = (async (url: string) => {
    const path = String(url);
    if (path.includes("/auth/refresh")) return refresh();
    if (path.includes("/auth/logout")) return logout();
    if (path.includes("/auth/me")) return me();
    return json(401, { error: "expired" });
  }) as typeof globalThis.fetch;
});
afterEach(() => {
  qc.clear();
  globalThis.fetch = realFetch;
  onlineManager.setOnline(true);
});

it("keeps the session when a filter in the network answers in place of the server", async () => {
  refresh = async () => new Response("<html>This address is blocked</html>", { status: 403 });
  await openWithDecision();
  const read = act(async () => {
    await expect(auth.client.me()).rejects.toBeInstanceOf(TypeError);
  });
  await read;
  await settle();
  expect(auth.session?.userId).toBe("u-anna");
  expect(auth.ended).toBeNull();
});

it("keeps the decisions when the server refuses the session", async () => {
  await openWithDecision();
  await act(async () => void (await auth.client.me().catch(() => undefined)));
  await settle();
  expect(auth.session).toBeNull();
  expect(auth.ended).toBe("refused");
  expect(records()).toHaveLength(1);
});

it("removes them when the refusal arrives while the person signs out", async () => {
  await openWithDecision();
  const slow = held<Response>();
  logout = () => slow.promise;
  let out!: Promise<void>;
  await act(async () => {
    out = auth.signOut();
    await auth.client.me().catch(() => undefined);
  });
  await settle();
  // The refusal has ended the session, and the sign-out has not finished.
  expect(auth.session).toBeNull();
  await act(async () => {
    slow.release(json(200, {}));
    await out;
  });
  await settle();
  expect(auth.ended).toBe("signed_out");
  expect(records()).toEqual([]);
});

it("removes them when the refusal arrives after the person signed out", async () => {
  await openWithDecision();
  const slow = held<Response>();
  refresh = () => slow.promise;
  let read!: Promise<unknown>;
  await act(async () => {
    read = auth.client.me().catch(() => undefined);
    await Promise.resolve();
    await auth.signOut();
  });
  await act(async () => {
    slow.release(json(401, { error: "the refresh token is not valid" }));
    await read;
  });
  await settle();
  expect(auth.ended).toBe("signed_out");
  expect(records()).toEqual([]);
});

it("does not start the session again when a refresh succeeds after the sign-out", async () => {
  await openWithDecision();
  const slow = held<Response>();
  refresh = () => slow.promise;
  let read!: Promise<unknown>;
  await act(async () => {
    read = auth.client.me().catch(() => undefined);
    await Promise.resolve();
    await auth.signOut();
  });
  await act(async () => {
    slow.release(json(200, { access_token: "new", refresh_token: "r2" }));
    await read;
  });
  await settle();
  expect(auth.session).toBeNull();
  expect(await SecureStore.getItemAsync("bowrain.session")).toBeNull();
});

describe("the page that deletes the account", () => {
  const deleted = async () => json(401, { error: "deleted", code: "account_deleted" });

  it("leaves nothing on the device after the account is deleted", async () => {
    await openWithDecision();
    me = deleted;
    await act(() => auth.deleteAccount());
    await settle();
    expect(mockBrowser.mock.calls[0]![0]).toBe(`${SERVER}/account/delete`);
    expect(auth.ended).toBe("signed_out");
    expect(records()).toEqual([]);
    expect(await SecureStore.getItemAsync("bowrain.session")).toBeNull();
  });

  it("does so when another request ended the session first", async () => {
    await openWithDecision();
    mockBrowser = jest.fn(async () => {
      await auth.client.me().catch(() => undefined);
      me = deleted;
      return { type: "cancel" };
    });
    await act(() => auth.deleteAccount());
    await settle();
    expect(auth.ended).toBe("signed_out");
    expect(records()).toEqual([]);
  });

  it.each([
    ["the person changed their mind", async () => json(200, { id: "u-anna" })],
    ["the access token has run out", async () => json(401, { error: "invalid token" })],
    ["there is no connection", () => Promise.reject(new TypeError("offline"))],
  ])("keeps the session when %s", async (_why, answer) => {
    await openWithDecision();
    me = answer;
    await act(() => auth.deleteAccount());
    await settle();
    expect(auth.session?.userId).toBe("u-anna");
    expect(records()).toHaveLength(1);
  });

  it("opens once for two taps", async () => {
    await openWithDecision();
    me = async () => json(200, { id: "u-anna" });
    const page = held<{ type: string }>();
    mockBrowser = jest.fn(() => page.promise);
    await act(async () => {
      const first = auth.deleteAccount();
      await auth.deleteAccount();
      page.release({ type: "cancel" });
      await first;
    });
    expect(mockBrowser).toHaveBeenCalledTimes(1);
  });
});
