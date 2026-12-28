// What stays in the database of the device after a session. The key-value store
// is a real SQLite file here, a second connection locks it, and each start of
// the app has its modules and its memory anew. A run that was closed reaches
// neither the database nor the keychain again.
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";

import type { DecisionVars } from "../lib/decisions";

// Each start loads the modules of the app again, which takes seconds on a busy machine.
jest.setTimeout(30 * 1000);

const SERVER = "http://server";
const anna = {
  serverUrl: SERVER,
  accessToken: "old",
  refreshToken: "r1",
  userId: "u-anna",
  email: "anna@example.com",
};

/** The device: what is there whichever run of the app looks at it. */
const mockDevice = {
  file: "",
  /** The number of the run that is open. */
  run: 0,
  keychain: new Map<string, string>(),
  /** Holds a write to the database until it is resolved. */
  slow: undefined as Promise<void> | undefined,
  /** Holds a deletion in the keychain for good. */
  stuck: false,
  /** Fails the deletion of this entry in the keychain. */
  keeps: "",
  /** The errors the database gave. */
  errors: [] as string[],
};

/** Run a call of one run of the app, a moment later. It never returns once that run is closed. */
function mockCall<T>(run: number, call: () => T, wait?: Promise<void>): Promise<T> {
  return new Promise((resolve, reject) => {
    void Promise.resolve(wait).then(() =>
      setImmediate(() => {
        if (run !== mockDevice.run) return;
        try {
          resolve(call());
        } catch (e) {
          mockDevice.errors.push((e as Error).message);
          reject(e as Error);
        }
      }),
    );
  });
}

jest.mock("expo-sqlite/kv-store", () => {
  const { DatabaseSync: Database } = require("node:sqlite");
  const run = mockDevice.run;
  const db: DatabaseSync = new Database(mockDevice.file);
  const get = (k: string) =>
    (db.prepare("SELECT value FROM storage WHERE key = ?").get(k)?.value as string) ?? null;
  const set = (k: string, v: string) =>
    void db.prepare("INSERT OR REPLACE INTO storage (key, value) VALUES (?, ?)").run(k, v);
  const remove = (k: string) =>
    db.prepare("DELETE FROM storage WHERE key = ?").run(k).changes as number;
  return {
    __esModule: true,
    default: {
      getItem: (k: string) => mockCall(run, () => get(k)),
      setItem: (k: string, v: string) => mockCall(run, () => set(k, v), mockDevice.slow),
      removeItem: (k: string) => mockCall(run, () => void remove(k)),
      getItemSync: get,
      setItemSync: set,
      removeItemSync: (k: string) => remove(k) > 0,
      getAllKeysSync: () =>
        db
          .prepare("SELECT key FROM storage")
          .all()
          .map((r) => String(r.key)),
    },
  };
});

jest.mock("expo-secure-store", () => {
  const run = mockDevice.run;
  const { keychain } = mockDevice;
  return {
    getItem: (k: string) => keychain.get(k) ?? null,
    getItemAsync: (k: string) => mockCall(run, () => keychain.get(k) ?? null),
    setItemAsync: (k: string, v: string) => mockCall(run, () => void keychain.set(k, v)),
    deleteItemAsync: (k: string) =>
      mockCall(
        run,
        () => {
          if (k === mockDevice.keeps) throw new Error("keychain error");
          keychain.delete(k);
        },
        mockDevice.stuck ? new Promise(() => undefined) : undefined,
      ),
  };
});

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

const mockCallback = "bowrain://auth/callback";
jest.mock("expo-auth-session", () => ({ makeRedirectUri: () => mockCallback }));
jest.mock("expo-web-browser", () => ({
  maybeCompleteAuthSession: () => undefined,
  // The sign-in page returns to the app with a code for the state it was given.
  openAuthSessionAsync: async (url: string) => {
    const state = new URL(url).searchParams.get("state");
    return { type: "success", url: `${mockCallback}?code=c1&state=${state}` };
  },
}));
jest.mock("expo-crypto", () => ({
  randomUUID: () => "state-1",
  getRandomBytesAsync: async (n: number) => new Uint8Array(n).fill(7),
  getRandomBytes: (n: number) => new Uint8Array(n).fill(7),
  digestStringAsync: async () => "digest",
  CryptoDigestAlgorithm: { SHA256: "SHA-256" },
  CryptoEncoding: { BASE64: "base64" },
}));

const decision = (id: string, block: string): DecisionVars => ({
  id,
  scope: { workspace: "ws", project: "p" },
  card: {
    key: `${block}:nb`,
    blockId: block,
    item: "i18n/en.json",
    locale: "nb",
    collectionId: "",
    source: [{ text: "Confidential source" }],
    target: [{ text: "Fortrolig tekst" }],
    targetRevision: "r:0000000000000001",
    group: "fast",
    notes: [],
    findingsCount: 0,
    failingFindingsCount: 0,
    ownWork: false,
  },
  kind: "approve",
  madeAt: Date.now(),
});

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });
/** The blocks the server was sent decisions for. */
let sent: string[] = [];
let refuse = false;
const realFetch = globalThis.fetch;

/** The server at the HTTP boundary. */
const server = (async (url: string, init?: RequestInit) => {
  const path = String(url);
  if (path.includes("/auth/logout")) return json(200, {});
  if (path.includes("/auth/refresh")) return json(401, { error: "not valid" });
  if (path.includes("/auth/desktop/token")) {
    return json(200, { access_token: "new", refresh_token: "r2" });
  }
  if (path.includes("/auth/me")) {
    return refuse
      ? json(401, { error: "expired" })
      : json(200, { id: anna.userId, email: anna.email, name: "Anna" });
  }
  if (path.includes("/changes")) {
    const set = JSON.parse(String(init?.body)) as { ops: { at: { block: string } }[] };
    sent.push(set.ops[0].at.block);
  }
  return json(503, { error: "not now" });
}) as typeof globalThis.fetch;

/** One run of the app: its own modules, as a start from the home screen has. */
async function start() {
  mockDevice.run += 1;
  jest.resetModules();
  const { act, render } =
    require("@testing-library/react-native/pure") as typeof import("@testing-library/react-native");
  const query = require("@tanstack/react-query") as typeof import("@tanstack/react-query");
  const { AuthProvider, useAuth } = require("../lib/auth") as typeof import("../lib/auth");
  const { QueryProvider } =
    require("../components/QueryProvider") as typeof import("../components/QueryProvider");
  const decisions = require("../lib/decisions") as typeof import("../lib/decisions");
  const recent = require("../lib/recentProject") as typeof import("../lib/recentProject");
  const opened = require("../lib/lastOpened") as typeof import("../lib/lastOpened");
  const reading = require("../lib/reading") as typeof import("../lib/reading");
  const { waitingForSignIn } =
    require("../lib/decisionStore") as typeof import("../lib/decisionStore");
  // The timers of a closed run do not keep the test process alive.
  query.timeoutManager.setTimeoutProvider({
    setTimeout: (f, ms) => setTimeout(f, ms).unref(),
    clearTimeout: (t) => clearTimeout(t as unknown as NodeJS.Timeout),
    setInterval: (f, ms) => setInterval(f, ms).unref(),
    clearInterval: (t) => clearInterval(t as unknown as NodeJS.Timeout),
  });
  // Expo sets its own fetch when its modules load.
  globalThis.fetch = server;
  recent.loadRecentProject();
  opened.loadLastOpened();

  const app = {} as {
    auth: ReturnType<typeof useAuth>;
    qc: import("@tanstack/react-query").QueryClient;
    read: (next: "source") => void;
  };
  function Probe() {
    app.auth = useAuth();
    app.qc = query.useQueryClient();
    app.read = reading.useReading("both")[1];
    return null;
  }
  const view = await render(
    <AuthProvider>
      <QueryProvider>
        <Probe />
      </QueryProvider>
    </AuthProvider>,
  );
  const wait = (ms: number) => act(async () => void (await new Promise((r) => setTimeout(r, ms))));
  // React applies the changes of a step at its end: the session is read, then
  // the responses, then the screens are drawn.
  for (let step = 0; step < 4; step += 1) await wait(20);
  return {
    get auth() {
      return app.auth;
    },
    get qc() {
      return app.qc;
    },
    act,
    wait,
    recent,
    opened,
    waitingForSignIn,
    decide: (id: string, block: string) =>
      act(async () => {
        decisions.holdDecision(app.qc, decision(id, block));
        decisions.releaseDue(app.qc, Date.now(), true);
      }),
    log: () => decisions.readLog(app.qc).map((e) => e.vars.id),
    /** What the person does before the session ends: something of every kind that is kept. */
    async use() {
      await act(async () => {
        app.qc.setQueryData(["deck"], { text: "Confidential source", by: anna.email });
        recent.setRecentProject({ ws: "ws", project: "p", name: "Confidential project" });
        opened.rememberOpened("content", {
          ws: "ws",
          project: "p",
          item: "secret.md",
          locales: [],
        });
        app.read("source");
        decisions.holdDecision(app.qc, decision("d1", "b1"));
        decisions.releaseDue(app.qc, Date.now(), true);
      });
      await wait(600);
    },
    /** Close the app: nothing it still does reaches the device. */
    async close() {
      mockDevice.run += 1;
      await act(async () => void (await view.unmount()));
      app.qc.clear();
    },
  };
}
type Run = Awaited<ReturnType<typeof start>>;

/** The database as another program reads it. */
function rows(): Record<string, string> {
  const db = new DatabaseSync(mockDevice.file, { readOnly: true });
  const all = db.prepare("SELECT key, value FROM storage").all();
  db.close();
  return Object.fromEntries(
    all.filter((r) => !String(r.key).startsWith("bowrain.i18n")).map((r) => [r.key, r.value]),
  ) as Record<string, string>;
}

/** Lock the database, as another connection does while it writes. */
function lock() {
  const db = new DatabaseSync(mockDevice.file);
  db.exec("BEGIN EXCLUSIVE");
  return () => {
    db.exec("ROLLBACK");
    db.close();
  };
}

const EVERY_KIND = [
  "bowrain.decisions:http://server|u-anna",
  "bowrain.last-opened",
  "bowrain.query-cache",
  "bowrain.reading.u-anna",
  "bowrain.recent-project",
];

/** Sign out with the database locked, and check that the removal failed. */
async function signOutWhileLocked(app: Run) {
  expect(Object.keys(rows()).sort()).toEqual(EVERY_KIND);
  const release = lock();
  mockDevice.errors = [];
  await app.act(async () => app.auth.signOut());
  await app.wait(30);
  expect(mockDevice.errors).toContain("database is locked");
  return release;
}

let open: Run | undefined;
beforeEach(() => {
  const dir = mkdtempSync(join(tmpdir(), "saved-data-"));
  mockDevice.file = join(dir, "storage.db");
  const db = new DatabaseSync(mockDevice.file);
  db.exec("CREATE TABLE storage (key TEXT PRIMARY KEY NOT NULL, value TEXT)");
  db.close();
  mockDevice.keychain = new Map([["bowrain.session", JSON.stringify(anna)]]);
  mockDevice.slow = undefined;
  mockDevice.stuck = false;
  mockDevice.keeps = "";
  sent = [];
  refuse = false;
});
afterEach(async () => {
  try {
    await open?.close();
  } finally {
    open = undefined;
    rmSync(join(mockDevice.file, ".."), { recursive: true });
    globalThis.fetch = realFetch;
  }
});

describe("a person signs out and the removal fails once", () => {
  it("leaves nothing of the person while the app stays open", async () => {
    open = await start();
    await open.use();
    const release = await signOutWhileLocked(open);
    release();
    await open.wait(500);
    expect(rows()).toEqual({});
    expect([...mockDevice.keychain.keys()]).toEqual([]);
  });

  it("leaves nothing of the person when the app is closed directly after the failure", async () => {
    const first = await start();
    await first.use();
    const release = await signOutWhileLocked(first);
    await first.close();
    release();
    expect(Object.keys(rows()).sort()).toEqual(EVERY_KIND);

    open = await start();
    // Nothing of it is read into the memory, where the next person would see it.
    expect(open.auth.session).toBeNull();
    expect(open.qc.getQueryData(["deck"])).toBeUndefined();
    expect(open.recent.getRecentProject()).toBeNull();
    expect(open.waitingForSignIn(SERVER)).toBeUndefined();
    await open.wait(600);
    expect(rows()).toEqual({});
    expect([...mockDevice.keychain.keys()]).toEqual([]);
  });

  it("leaves nothing when the database is still locked at the next start", async () => {
    const first = await start();
    await first.use();
    const release = await signOutWhileLocked(first);
    await first.close();
    open = await start();
    expect(open.auth.session).toBeNull();
    expect(open.waitingForSignIn(SERVER)).toBeUndefined();
    release();
    await open.wait(800);
    expect(rows()).toEqual({});
  });

  it("does not send the discarded decisions when the same person signs in again", async () => {
    open = await start();
    await open.use();
    // The server had no answer yet, so the app waits to send the decision again.
    expect(sent).toEqual(["b1"]);
    const release = await signOutWhileLocked(open);
    sent = [];
    await open.act(async () => void (await open!.auth.signIn(SERVER)));
    expect(open.auth.session?.userId).toBe("u-anna");
    expect(open.log()).toEqual([]);
    release();
    await open.decide("d2", "b2");
    // Longer than the wait before the decision would be sent again.
    await open.wait(2500);
    expect(new Set(sent)).toEqual(new Set(["b2"]));
    await open.close();

    // The new decision is kept, and only that one.
    open = await start();
    expect(open.log()).toEqual(["d2"]);
  });
});

it("ends the session at the next start when the app closed before it was deleted", async () => {
  const first = await start();
  await first.use();
  mockDevice.stuck = true;
  await first.act(async () => {
    void first.auth.signOut();
    await new Promise((r) => setTimeout(r, 40));
  });
  await first.close();
  expect([...mockDevice.keychain.keys()]).toContain("bowrain.session");
  mockDevice.stuck = false;

  open = await start();
  await open.wait(100);
  expect(open.auth.session).toBeNull();
  expect(rows()).toEqual({});
  expect([...mockDevice.keychain.keys()]).toEqual([]);
});

it("keeps a new session when the note about the last one was not deleted", async () => {
  const first = await start();
  mockDevice.keeps = "bowrain.unfinished-end";
  await first.act(async () => first.auth.signOut());
  expect([...mockDevice.keychain.keys()]).toEqual(["bowrain.unfinished-end"]);
  mockDevice.keeps = "";
  // The app closes as soon as the sign-in is complete.
  await first.act(async () => {
    await first.auth.signIn(SERVER);
    mockDevice.run += 1;
  });
  await first.close();

  open = await start();
  expect(open.auth.session?.userId).toBe("u-anna");
});

describe("the server ends the session while the app writes", () => {
  it("leaves only the decisions, for the same person's next sign-in", async () => {
    open = await start();
    await open.use();
    let finish!: () => void;
    mockDevice.slow = new Promise((r) => (finish = r));
    refuse = true;
    await open.act(async () => {
      open!.qc.setQueryData(["deck"], { text: "Confidential source, read later" });
      open!.recent.setRecentProject({ ws: "ws", project: "p2", name: "Confidential project 2" });
      await new Promise((r) => setTimeout(r, 550));
      await open!.auth.client.me().catch(() => undefined);
    });
    expect(open.auth.ended).toBe("refused");
    await open.wait(50);
    finish();
    await open.wait(700);
    expect(Object.keys(rows()).sort()).toEqual([
      "bowrain.decisions:http://server|u-anna",
      "bowrain.reading.u-anna",
    ]);
    expect(open.waitingForSignIn(SERVER)).toEqual({ count: 1, email: anna.email });
  });
});
