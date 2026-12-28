// Decisions on the device outlive everything around them: an app opened days
// later, an update, a session the server ended, and an entry nobody can read.
import { ApiError, createBowrainClient, type DeckCard } from "@neokapi/bowrain-client";
import { onlineManager, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react-native";
import Storage from "expo-sqlite/kv-store";
import { Text } from "react-native";
import { SafeAreaProvider } from "react-native-safe-area-context";

import { QueryProvider } from "../components/QueryProvider";
import { DecisionNotices } from "../components/DecisionNotices";
import { UnreadableDecisions } from "../components/DecisionStorage";
import {
  holdDecision,
  readLog,
  readNotices,
  releaseDue,
  type DecisionVars,
} from "../lib/decisions";
import { readUnreadable, waitingForSignIn } from "../lib/decisionStore";

const HOUR = 60 * 60 * 1000;
const SERVER = "http://server";
const anna = { serverUrl: SERVER, accessToken: "t", userId: "u-anna", email: "anna@example.com" };
const bo = { serverUrl: SERVER, accessToken: "t", userId: "u-bo", email: "bo@example.com" };

let mockAuth: Record<string, unknown> = {};
const mockListeners = new Set<() => void>();
jest.mock("../lib/auth", () => ({
  useAuth: () =>
    jest.requireActual("react").useSyncExternalStore(
      (l: () => void) => {
        mockListeners.add(l);
        return () => mockListeners.delete(l);
      },
      () => mockAuth,
    ),
}));

/** Change the session while the app is open. */
async function setAuth(change: Record<string, unknown>) {
  await act(async () => {
    mockAuth = { ...mockAuth, ...change };
    for (const l of mockListeners) l();
  });
  await settle();
}

/** The next session of this run of the app, as a sign-in starts it. */
const signIn = (session: object) =>
  setAuth({ session, ended: null, run: Number(mockAuth.run) + 1 });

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

/** A server at the HTTP boundary: the blocks it was sent decisions for, and its answer. */
const sent: string[] = [];
/** The access token each decision was sent with. */
const sentAs: string[] = [];
let answer: () => { status: number; body: unknown };
const applied = () => ({
  status: 200,
  body: {
    schema: "kapi.change-result/v1",
    status: "applied",
    record: "rec",
    docs: [],
    ops: [{ i: 0, op: "decide", status: "applied", after: "r:1111111111111111" }],
  },
});
const stale = () => ({
  status: 409,
  body: {
    schema: "kapi.change-result/v1",
    status: "refused",
    record: null,
    docs: [],
    ops: [
      {
        i: 0,
        op: "decide",
        status: "refused",
        error: { code: "stale", field: "if_match", message: "the translation moved" },
        current: { rev: "r:2222222222222222", text: "Nytt mål" },
      },
    ],
  },
});
/** The answer to a decision whose original changed after the card was read. */
const originalMoved = (subcode?: string) => () => {
  const { status, body } = stale();
  const { rev, text } = { rev: "r:bbbbbbbbbbbbbbbb", text: "Source, changed" };
  const error = { code: "stale", field: "basis", message: "the original moved", subcode };
  return { status, body: { ...body, ops: [{ ...body.ops[0], error, current: { rev, text } }] } };
};
const client = createBowrainClient({
  baseUrl: SERVER,
  getAccessToken: () => (mockAuth.session as { userId?: string } | null)?.userId ?? "nobody",
  fetch: (async (_url: string, init: RequestInit) => {
    const set = JSON.parse(String(init.body)) as { ops: { at: { block: string } }[] };
    sent.push(set.ops[0].at.block);
    sentAs.push(new Headers(init.headers).get("authorization") ?? "");
    const { status, body } = answer();
    return new Response(JSON.stringify(body), { status });
  }) as typeof globalThis.fetch,
});

const card = (n: number): DeckCard => ({
  key: `b${n}:nb`,
  blockId: `b${n}`,
  item: "i18n/en.json",
  locale: "nb",
  collectionId: "",
  source: [{ text: `Source ${n}` }],
  target: [{ text: `Mål ${n}` }],
  targetRevision: `r:000000000000000${n}`,
  sourceRevision: "r:aaaaaaaaaaaaaaaa",
  group: "fast",
  notes: [],
  findingsCount: 0,
  failingFindingsCount: 0,
  ownWork: false,
});
const decision = (n: number): DecisionVars => ({
  id: `d${n}`,
  scope: { workspace: "ws", project: "p" },
  card: card(n),
  kind: "approve",
  madeAt: Date.now(),
});

const realNow = Date.now;
/** How far ahead the clock runs. It only goes forward, as a phone's does. */
let offset = 0;
let qc: QueryClient;
let guide: () => Promise<string>;

/** A screen that reads one thing from the server, and the report of unreadable decisions. */
function Probe() {
  qc = useQueryClient();
  const read = useQuery({ queryKey: ["guide"], queryFn: () => guide(), retry: false });
  return (
    <>
      <Text>{read.data ?? "nothing"}</Text>
      <UnreadableDecisions />
      <DecisionNotices
        scope={{ workspace: "ws", project: "p" }}
        locale="nb"
        loadStanding={() => Promise.reject(new Error("not read here"))}
        onSave={() => undefined}
      />
    </>
  );
}

function App() {
  return (
    <SafeAreaProvider
      initialMetrics={{
        frame: { x: 0, y: 0, width: 390, height: 844 },
        insets: { top: 0, left: 0, right: 0, bottom: 0 },
      }}
    >
      <QueryProvider>
        <Probe />
      </QueryProvider>
    </SafeAreaProvider>
  );
}

async function openApp() {
  const app = await render(<App />);
  await settle();
  return app;
}

const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 20))));

/** Close the app: what it holds is written, and the memory is gone. */
async function closeApp(app: { unmount: () => unknown }) {
  await act(async () => void (await new Promise((r) => setTimeout(r, 600))));
  await act(async () => void app.unmount());
  qc.clear();
}

const decide = (...ns: number[]) => decideOn(...ns.map(card));

async function decideOn(...cards: DeckCard[]) {
  await act(async () => {
    for (const c of cards) {
      holdDecision(qc, { ...decision(Number(c.blockId.slice(1))), card: c });
    }
    releaseDue(qc, Date.now(), true);
  });
  await settle();
}

const online = (on: boolean) => act(async () => onlineManager.setOnline(on));

beforeEach(async () => {
  Date.now = () => realNow() + offset;
  answer = applied;
  guide = async () => "the guide";
  sent.length = 0;
  sentAs.length = 0;
  mockAuth = {
    ready: true,
    session: anna,
    run: 0,
    ended: null,
    client,
  };
  for (const key of Storage.getAllKeysSync()) Storage.removeItemSync(key);
  onlineManager.setOnline(true);
});
afterEach(() => {
  qc.clear();
  onlineManager.setOnline(true);
});

describe("decisions made without a connection", () => {
  it.each([
    ["25 hours", 25 * HOUR],
    ["a week", 7 * 24 * HOUR],
    ["two months", 60 * 24 * HOUR],
  ])("are sent, in order, when the app is opened %s later", async (_name, later) => {
    await online(false);
    const first = await openApp();
    await decide(1, 2, 3);
    await closeApp(first);

    offset += later;
    await openApp();
    expect(readLog(qc).map((e) => [e.vars.id, e.phase])).toEqual([
      ["d1", "queued"],
      ["d2", "queued"],
      ["d3", "queued"],
    ]);
    expect(sent).toEqual([]);

    await online(true);
    await waitFor(() => expect(sent).toEqual(["b1", "b2", "b3"]));
    // Sent decisions stay in the Reviewed list, so each can still be undone.
    await waitFor(() => expect(readLog(qc).map((e) => e.phase)).toEqual(["done", "done", "done"]));
  });

  it("are reported when the server refuses one a week later", async () => {
    await online(false);
    const first = await openApp();
    await decide(1);
    await closeApp(first);

    offset += 7 * 24 * HOUR;
    answer = stale;
    await openApp();
    await online(true);
    await waitFor(() =>
      expect(readNotices(qc).map((n) => [n.kind, n.card.key])).toEqual([["stale", "b1:nb"]]),
    );
  });

  // A card names the original it shows, and one that an earlier server served
  // without its revision names none. The server rejects both approvals.
  it.each([
    ["the one it showed", "r:aaaaaaaaaaaaaaaa", undefined],
    ["none", undefined, "earlier_original"],
  ])(
    "stay with a notice when the original changed, for a card that names %s",
    async (_name, sourceRevision, subcode) => {
      await online(false);
      const first = await openApp();
      await decideOn({ ...card(1), sourceRevision });
      await closeApp(first);

      answer = originalMoved(subcode);
      const second = await openApp();
      await online(true);
      await waitFor(() => expect(readNotices(qc)).toHaveLength(1));
      expect(readLog(qc).map((e) => [e.vars.id, e.result?.outcome])).toEqual([["d1", "stale"]]);
      await closeApp(second);

      // The notice is there until the person dismisses it, also after a restart.
      await openApp();
      expect(sent).toEqual(["b1"]);
      expect(
        screen.getByText(
          "The original changed, so your decision was not recorded. The block is back in the deck.",
        ),
      ).toBeTruthy();
      await act(async () => void fireEvent.press(screen.getByText("Dismiss")));
      expect(readNotices(qc)).toEqual([]);
    },
  );

  it("are sent once, whatever number of times the app is opened", async () => {
    await online(false);
    const first = await openApp();
    await decide(1);
    await closeApp(first);
    const second = await openApp();
    await closeApp(second);
    const third = await openApp();
    await online(true);
    await waitFor(() => expect(sent).toEqual(["b1"]));
    await closeApp(third);
    await openApp();
    expect(sent).toEqual(["b1"]);
  });
});

describe("decisions stored by the version before this one", () => {
  it("are taken over from the old record, whatever its age and update", async () => {
    const state = (data: unknown) => ({ data, status: "success", dataUpdatedAt: 1 });
    const kept = { ...decision(1), id: "old" };
    Storage.setItemSync(
      "bowrain.query-cache",
      JSON.stringify({
        timestamp: Date.now() - 30 * HOUR,
        buster: "1",
        updateId: "an-older-update",
        clientState: {
          queries: [
            {
              queryKey: ["decision-log"],
              queryHash: '["decision-log"]',
              state: state([{ vars: kept, phase: "queued" }]),
            },
            { queryKey: ["guide"], queryHash: '["guide"]', state: state("an old shape") },
          ],
          mutations: [
            {
              mutationKey: ["decision"],
              state: { status: "pending", isPaused: true, variables: kept },
            },
          ],
        },
      }),
    );
    await online(false);
    await openApp();
    expect(readLog(qc).map((e) => e.vars.id)).toEqual(["old"]);
    expect(screen.queryByText("an old shape")).toBeNull();
    await online(true);
    await waitFor(() => expect(sent).toEqual(["b1"]));
  });
});

describe("an entry that cannot be read", () => {
  /** Change one stored entry the way a different version of the app would have written it. */
  async function damage(change: (log: Record<string, unknown>[]) => void) {
    const key = Storage.getAllKeysSync().find((k) => k.startsWith("bowrain.decisions:"))!;
    const record = JSON.parse(Storage.getItemSync(key)!) as { log: Record<string, unknown>[] };
    change(record.log);
    Storage.setItemSync(key, JSON.stringify(record));
  }

  it("leaves the others, and is reported until the person dismisses it", async () => {
    await online(false);
    const first = await openApp();
    await decide(1, 2, 3);
    await closeApp(first);
    await damage((log) => {
      log[1] = { ...log[1], vars: { decided: "approve", text: "b2" } };
    });

    const second = await openApp();
    expect(readLog(qc).map((e) => e.vars.id)).toEqual(["d1", "d3"]);
    expect(screen.getByText("1 decision could not be read")).toBeTruthy();
    await online(true);
    await waitFor(() => expect(sent).toEqual(["b1", "b3"]));

    // It is still reported after a restart, until the person has seen it.
    await closeApp(second);
    const third = await openApp();
    expect(readUnreadable(qc)).toHaveLength(1);
    await fireEvent.press(screen.getByText("Dismiss"));
    await waitFor(() => expect(screen.queryByTestId("decisions-unreadable")).toBeNull());
    await closeApp(third);
    await openApp();
    expect(screen.queryByTestId("decisions-unreadable")).toBeNull();
  });

  it("is sent once an update can read it", async () => {
    await online(false);
    const first = await openApp();
    await decide(1);
    await closeApp(first);
    let good: unknown;
    await damage((log) => {
      good = log[0].vars;
      log[0] = { ...log[0], vars: "a later shape" };
    });
    await closeApp(await openApp());
    const key = Storage.getAllKeysSync().find((k) => k.startsWith("bowrain.decisions:"))!;
    const record = JSON.parse(Storage.getItemSync(key)!) as {
      unreadable: { raw: { vars: unknown } }[];
    };
    record.unreadable[0].raw.vars = good;
    Storage.setItemSync(key, JSON.stringify(record));

    await openApp();
    expect(screen.queryByTestId("decisions-unreadable")).toBeNull();
    await online(true);
    await waitFor(() => expect(sent).toEqual(["b1"]));
  });

  it("does not stop the app when the whole record is broken", async () => {
    Storage.setItemSync(`bowrain.decisions:${SERVER}|u-anna`, '{"log":[{"vars"');
    await openApp();
    expect(screen.getByTestId("decisions-unreadable")).toBeTruthy();
    expect(await screen.findByText("the guide")).toBeTruthy();
  });
});

describe("the end of a session", () => {
  it("keeps waiting decisions for the same person when the server ended it", async () => {
    await online(false);
    const app = await openApp();
    await decide(1, 2);
    await setAuth({ session: null, ended: "refused" });
    expect(readLog(qc)).toEqual([]);
    expect(waitingForSignIn(SERVER)).toEqual({ count: 2, email: "anna@example.com" });

    await signIn(anna);
    await online(true);
    await waitFor(() => expect(sent).toEqual(["b1", "b2"]));
    expect(sentAs).toEqual(["Bearer u-anna", "Bearer u-anna"]);
  });

  it("neither shows nor sends them in another person's session", async () => {
    await online(false);
    await openApp();
    await decide(1);
    // Straight from one account to the other, with no signed-out moment between.
    await signIn(bo);
    expect(readLog(qc)).toEqual([]);
    await decide(2);
    await online(true);
    await waitFor(() => expect(sent).toEqual(["b2"]));
    expect(sentAs).toEqual(["Bearer u-bo"]);

    await setAuth({ session: null, ended: "refused" });
    await signIn(anna);
    await waitFor(() => expect(sent).toEqual(["b2", "b1"]));
    expect(sentAs[1]).toBe("Bearer u-anna");
  });

  it("stops a send that the server did not answer before the account changed", async () => {
    // The first attempt fails for want of a connection, and its retry would
    // come after the next person signed in.
    const app = await openApp();
    answer = () => {
      throw new TypeError("Network request failed");
    };
    await decide(1);
    expect(sentAs).toEqual(["Bearer u-anna"]);
    answer = applied;
    await signIn(bo);
    await act(async () => void (await new Promise((r) => setTimeout(r, 1500))));
    expect(sentAs).toEqual(["Bearer u-anna"]);
    expect(readNotices(qc)).toEqual([]);
  });

  it("removes them when the person signed out, also when the server had ended it first", async () => {
    const records = () =>
      Storage.getAllKeysSync().filter((k) => k.startsWith("bowrain.decisions:"));
    await online(false);
    const app = await openApp();
    await decide(1);
    await setAuth({ session: null, ended: "refused" });
    expect(records()).toHaveLength(1);
    await setAuth({ ended: "signed_out" });
    expect(records()).toEqual([]);
  });
});

describe("a session whose account the server has not confirmed", () => {
  const unknown = { serverUrl: SERVER, accessToken: "t" };
  const records = () => Storage.getAllKeysSync().filter((k) => k.startsWith("bowrain.decisions:"));

  it("stores nothing, reports it, and gives nothing to the next person", async () => {
    await online(false);
    await setAuth({ session: unknown });
    const app = await openApp();
    await decide(1);
    expect(records()).toEqual([]);
    expect(screen.getByText("1 decision not saved yet")).toBeTruthy();

    await signIn(unknown);
    expect(readLog(qc)).toEqual([]);
    await online(true);
    await settle();
    expect(sent).toEqual([]);
  });

  it("stores its decisions once the account is confirmed", async () => {
    await online(false);
    await setAuth({ session: unknown });
    const app = await openApp();
    await decide(1);
    await setAuth({ session: anna });
    expect(screen.queryByTestId("decisions-unsaved")).toBeNull();
    expect(readLog(qc).map((e) => e.vars.id)).toEqual(["d1"]);
    await closeApp(app);
    await openApp();
    await online(true);
    await waitFor(() => expect(sent).toEqual(["b1"]));
  });

  it("does not read a record without an owner or with another one", async () => {
    const log = [{ vars: decision(1), phase: "queued" }];
    const key = `bowrain.decisions:${SERVER}|u-anna`;
    for (const owner of [undefined, { serverUrl: SERVER, userId: "u-bo" }]) {
      Storage.setItemSync(
        key,
        JSON.stringify({ version: 1, owner, log, notices: [], queue: [], unreadable: [] }),
      );
      const app = await openApp();
      expect(readLog(qc)).toEqual([]);
      expect(sent).toEqual([]);
      expect(screen.getByTestId("decisions-unreadable")).toBeTruthy();
      await closeApp(app);
    }
  });
});

describe("a response on the device", () => {
  it("is there after a restart although its last refresh failed", async () => {
    const first = await openApp();
    expect(await screen.findByText("the guide")).toBeTruthy();
    guide = () => Promise.reject(new TypeError("Network request failed"));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["guide"] })));
    expect(qc.getQueryState(["guide"])?.status).toBe("error");
    await closeApp(first);

    await online(false);
    await openApp();
    expect(screen.getByText("the guide")).toBeTruthy();
    expect(qc.getQueryState(["guide"])?.status).toBe("success");
  });

  it("is gone after the server refused it, also when the connection fails next", async () => {
    const first = await openApp();
    expect(await screen.findByText("the guide")).toBeTruthy();
    guide = () => Promise.reject(new ApiError(403, "not a member", null));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["guide"] })));
    guide = () => Promise.reject(new TypeError("Network request failed"));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["guide"] })));
    await closeApp(first);

    await online(false);
    const second = await openApp();
    expect(screen.queryByText("the guide")).toBeNull();
    expect(Storage.getItemSync("bowrain.query-cache")).not.toContain("the guide");

    // A new answer brings it back, to the screen and to the device.
    guide = async () => "the guide, again";
    await online(true);
    expect(await screen.findByText("the guide, again")).toBeTruthy();
    await closeApp(second);
    await online(false);
    await openApp();
    expect(screen.getByText("the guide, again")).toBeTruthy();
  });
});
