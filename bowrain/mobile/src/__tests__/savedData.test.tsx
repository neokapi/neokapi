// The end of a session, and the starts and sessions after it. The key-value
// store is a real SQLite file here, and each start of the app has its modules
// and its memory anew. A run that is over reaches neither the database nor the
// keychain again.
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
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
const bo = { userId: "u-bo", email: "bo@example.com" };
/** The person who uses the phone, and signs in next. */
let person = { userId: anna.userId, email: anna.email };

/** The device: what is there whichever run of the app looks at it. */
const mockDevice = {
  file: "",
  /** The number of the run that is open. */
  run: 0,
  keychain: new Map<string, string>(),
  /** A write to the database waits for it. */
  slow: undefined as Promise<void> | undefined,
  /** A deletion in the keychain does not finish. */
  stuck: false,
  /** The deletion of this entry in the keychain gives an error. */
  keeps: "",
  /** This statement gives an error. */
  fails: "",
  /** The errors the database gave. */
  errors: [] as string[],
};

/** Run a call of one run of the app, a moment later. It never returns once that run is over. */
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

/** The one connection that a run of the app has to a database file. */
jest.mock("expo-sqlite", () => {
  const { DatabaseSync: Database } = require("node:sqlite");
  const run = mockDevice.run;
  const db: DatabaseSync = new Database(mockDevice.file);
  return {
    mockConnection: db,
    openDatabaseSync: (name: string) => {
      if (name !== "ExpoSQLiteStorage") throw new Error(`no database ${name}`);
      return {
        execSync: (sql: string) => db.exec(sql),
        execAsync: (sql: string) =>
          mockCall(run, () => {
            if (sql === mockDevice.fails) throw new Error("SQL statements in progress");
            db.exec(sql);
          }),
      };
    },
  };
});

jest.mock("expo-sqlite/kv-store", () => {
  const run = mockDevice.run;
  const db: DatabaseSync = jest.requireMock("expo-sqlite").mockConnection;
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
    source: [{ text: `Text of ${person.email}` }],
    target: [{ text: `Tekst fra ${person.email}` }],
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
      : json(200, { id: person.userId, email: person.email, name: "A person" });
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
  // The timers of a run that is over do not keep the test process alive.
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
    /** What a person does in a session: something of every kind that is kept. */
    async use() {
      await act(async () => {
        app.qc.setQueryData(["deck"], { text: `Text of ${person.email}` });
        recent.setRecentProject({ ws: "ws", project: "p", name: `Project of ${person.email}` });
        opened.rememberOpened("content", {
          ws: "ws",
          project: "p",
          item: `${person.userId}.md`,
          locales: [],
        });
        app.read("source");
        decisions.holdDecision(app.qc, decision("d1", "b1"));
        decisions.releaseDue(app.qc, Date.now(), true);
      });
      await wait(600);
    },
    /** End this run: nothing it still does reaches the device. */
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

/** Whether the database file has a text about the person. */
const fileNames = (who: { email: string }) => readFileSync(mockDevice.file).includes(who.email);

/** Keep the database busy. Returns what ends it. */
function keepBusy() {
  const db = new DatabaseSync(mockDevice.file);
  db.exec("BEGIN EXCLUSIVE");
  return () => {
    db.exec("ROLLBACK");
    db.close();
  };
}

const everyKind = (userId: string) => [
  `bowrain.decisions:${SERVER}|${userId}`,
  "bowrain.last-opened",
  "bowrain.query-cache",
  `bowrain.reading.${userId}`,
  "bowrain.recent-project",
];

/** Sign out while the database is busy. Returns what ends that. */
async function interruptedSignOut(app: Run) {
  expect(Object.keys(rows()).sort()).toEqual(everyKind(person.userId));
  const release = keepBusy();
  mockDevice.errors = [];
  await app.act(async () => app.auth.signOut());
  await app.wait(30);
  expect(mockDevice.errors).not.toEqual([]);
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
  mockDevice.fails = "";
  person = { userId: anna.userId, email: anna.email };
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

describe("a sign-out that was interrupted", () => {
  it("is finished in the same run", async () => {
    open = await start();
    await open.use();
    const release = await interruptedSignOut(open);
    expect(fileNames(anna)).toBe(true);
    release();
    await open.wait(500);
    expect(rows()).toEqual({});
    expect(fileNames(anna)).toBe(false);
    expect([...mockDevice.keychain.keys()]).toEqual([]);
  });

  it("is finished at the next start, which reads none of it", async () => {
    const first = await start();
    await first.use();
    const release = await interruptedSignOut(first);
    await first.close();
    release();
    expect(Object.keys(rows()).sort()).toEqual(everyKind(anna.userId));

    open = await start();
    expect(open.auth.session).toBeNull();
    expect(open.qc.getQueryData(["deck"])).toBeUndefined();
    expect(open.log()).toEqual([]);
    expect(open.recent.getRecentProject()).toBeNull();
    expect(open.opened.lastOpened("content", { ws: "ws", project: "p" })).toBeUndefined();
    expect(open.waitingForSignIn(SERVER)).toBeUndefined();
    await open.wait(600);
    expect(rows()).toEqual({});
    expect(fileNames(anna)).toBe(false);
    expect([...mockDevice.keychain.keys()]).toEqual([]);
  });

  it("is finished at the second start when the first one is interrupted too", async () => {
    const first = await start();
    await first.use();
    const release = await interruptedSignOut(first);
    await first.close();
    const second = await start();
    expect(second.auth.session).toBeNull();
    expect(second.waitingForSignIn(SERVER)).toBeUndefined();
    await second.close();
    release();
    expect(Object.keys(rows()).sort()).toEqual(everyKind(anna.userId));

    open = await start();
    expect(open.auth.session).toBeNull();
    expect(open.waitingForSignIn(SERVER)).toBeUndefined();
    await open.wait(800);
    expect(rows()).toEqual({});
    expect(fileNames(anna)).toBe(false);
  });

  it("is finished when the same person signs in again, with new decisions only", async () => {
    open = await start();
    await open.use();
    // The server had no answer yet, so the app waits to send the decision again.
    expect(sent).toEqual(["b1"]);
    const release = await interruptedSignOut(open);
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

  it("is finished when another person signs in, whose data is kept", async () => {
    const first = await start();
    await first.use();
    const release = await interruptedSignOut(first);
    await first.close();

    const second = await start();
    person = bo;
    sent = [];
    await second.act(async () => void (await second.auth.signIn(SERVER)));
    expect(second.auth.session?.userId).toBe(bo.userId);
    expect(second.qc.getQueryData(["deck"])).toBeUndefined();
    expect(second.log()).toEqual([]);
    release();
    await second.use();
    // Longer than the waits between the tries.
    await second.wait(1500);
    expect(Object.keys(rows()).sort()).toEqual(everyKind(bo.userId));
    expect(JSON.stringify(rows())).not.toContain("anna");
    expect(fileNames(anna)).toBe(false);
    await second.close();

    open = await start();
    expect(open.auth.session?.userId).toBe(bo.userId);
    expect(open.qc.getQueryData(["deck"])).toEqual({ text: `Text of ${bo.email}` });
    expect(open.log()).toEqual(["d1"]);
    expect(open.recent.getRecentProject()?.name).toBe(`Project of ${bo.email}`);
    await open.wait(600);
    expect(Object.keys(rows()).sort()).toEqual(everyKind(bo.userId));
  });
});

it("finishes the end of a session at the next start", async () => {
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

describe("the database file", () => {
  /** A file that an app without this module wrote: a value was saved and removed. */
  const earlier = () => {
    const db = new DatabaseSync(mockDevice.file);
    db.exec("PRAGMA secure_delete = OFF");
    const text = `Text of ${anna.email}. `.repeat(1000);
    db.prepare("INSERT INTO storage (key, value) VALUES ('bowrain.query-cache', ?)").run(text);
    db.exec("DELETE FROM storage");
    db.close();
    expect(fileNames(anna)).toBe(true);
  };

  it("is compacted at a start without a session", async () => {
    earlier();
    mockDevice.keychain.clear();
    open = await start();
    await open.wait(100);
    expect(fileNames(anna)).toBe(false);
  });

  it("is compacted at the next start when another person has signed in before", async () => {
    earlier();
    const first = await start();
    mockDevice.fails = "VACUUM";
    await first.act(async () => first.auth.signOut());
    await first.wait(50);
    expect(rows()).toEqual({});
    person = bo;
    await first.act(async () => void (await first.auth.signIn(SERVER)));
    await first.close();
    mockDevice.fails = "";
    expect(fileNames(anna)).toBe(true);

    open = await start();
    await open.wait(300);
    expect(fileNames(anna)).toBe(false);
    expect(open.auth.session?.userId).toBe(bo.userId);
    expect([...mockDevice.keychain.keys()]).toEqual(["bowrain.session"]);
  });

  it("has no text of a value that was replaced", async () => {
    open = await start();
    await open.use();
    await open.act(async () => open!.recent.setRecentProject({ ws: "w", project: "p", name: "N" }));
    await open.wait(50);
    expect(readFileSync(mockDevice.file).includes(`Project of ${anna.email}`)).toBe(false);
  });
});

it("keeps a new session after the end of the last one", async () => {
  const first = await start();
  mockDevice.keeps = "bowrain.unfinished-end";
  await first.act(async () => first.auth.signOut());
  expect([...mockDevice.keychain.keys()]).toEqual(["bowrain.unfinished-end"]);
  mockDevice.keeps = "";
  // The run is over as soon as the sign-in is complete.
  await first.act(async () => {
    await first.auth.signIn(SERVER);
    mockDevice.run += 1;
  });
  await first.close();

  open = await start();
  expect(open.auth.session?.userId).toBe("u-anna");
});

describe("a start while the database is busy", () => {
  it("adds the decisions on the phone to the new ones when they can be read", async () => {
    const first = await start();
    await first.decide("d1", "b1");
    await first.wait(50);
    await first.close();

    const release = keepBusy();
    open = await start();
    expect(open.auth.session?.userId).toBe(anna.userId);
    expect(open.log()).toEqual([]);
    await open.decide("d2", "b2");
    release();
    await open.wait(1500);
    expect(open.log()).toEqual(["d1", "d2"]);
    await open.close();

    open = await start();
    expect(open.log()).toEqual(["d1", "d2"]);
  });

  it("keeps the decisions on the phone when the server ends the session meanwhile", async () => {
    const first = await start();
    await first.decide("d1", "b1");
    await first.wait(50);
    await first.close();

    const release = keepBusy();
    open = await start();
    await open.decide("d2", "b2");
    // A write of this run would reach the database when it is free again.
    let finish!: () => void;
    mockDevice.slow = new Promise((r) => (finish = r));
    refuse = true;
    await open.act(async () => void (await open!.auth.client.me().catch(() => undefined)));
    expect(open.auth.ended).toBe("refused");
    release();
    finish();
    await open.wait(500);
    const record = JSON.parse(rows()[`bowrain.decisions:${SERVER}|${anna.userId}`]) as {
      log: { vars: DecisionVars }[];
    };
    expect(record.log.map((e) => e.vars.id)).toEqual(["d1"]);
    expect(open.waitingForSignIn(SERVER)).toEqual({ count: 1, email: anna.email });
  });
});

describe("a session that the server ends", () => {
  it("keeps the decisions for the same person's next sign-in", async () => {
    open = await start();
    await open.use();
    let finish!: () => void;
    mockDevice.slow = new Promise((r) => (finish = r));
    refuse = true;
    await open.act(async () => {
      open!.qc.setQueryData(["deck"], { text: "A later text" });
      open!.recent.setRecentProject({ ws: "ws", project: "p2", name: "A later project" });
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
