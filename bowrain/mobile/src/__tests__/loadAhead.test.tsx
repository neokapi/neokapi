// Cards and their documents are loaded while there is a connection, and a
// session goes on without one, in a deck the person never opened.
import { createBowrainClient } from "@neokapi/bowrain-client";
import {
  focusManager,
  onlineManager,
  useQueryClient,
  type QueryClient,
} from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react-native";
import * as Network from "expo-network";

import Deck from "../app/[ws]/[project]/[locale]";
import { QueryProvider } from "../components/QueryProvider";
import { holdDecision } from "../lib/decisions";
import { inboxKey } from "../lib/home";
import { CARDS_AHEAD, LoadAhead, MOBILE_DATA, WIFI } from "../lib/loadAhead";
import { setRecentProject } from "../lib/recentProject";
import { startAt } from "./routerMock";
import { createDecisionTestClient, withTestProviders } from "./testProviders";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

// The swipe runs on the native side.
jest.mock("../components/SwipeCard", () => {
  const React = require("react");
  const { View } = require("react-native");
  const SwipeCard = (p: { children: unknown }) => React.createElement(View, null, p.children);
  return { SwipeCard, StackedCard: () => null };
});

const mockAuth: Record<string, unknown> = { session: { serverUrl: "http://server" } };
jest.mock("../lib/auth", () => ({
  useAuth: () => mockAuth,
  useSignedInUserId: () => "u1",
}));

const MINUTE = 60_000;
const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });

const waiting = (project: string, locale: string, n = 60) => ({
  workspace: "acme",
  workspace_name: "Acme",
  project,
  project_name: project,
  stream: "main",
  locale,
  waiting: n,
  fast: n,
  closer: 0,
  desk: 0,
  unclassified: 0,
});
const inbox = (...languages: ReturnType<typeof waiting>[]) => ({
  languages,
  context: [],
  sources: [],
  projects: [],
});

/** The paths asked for, and the most requests at one time. */
let asked: string[];
let open: number;
let most: number;
/** What the server answers for the documents of a block. */
let documents: (path: string) => Response;
let qc: QueryClient;

/** A deck of 50 cards per page: b0 to b49 on the first one. */
function answer(url: URL): Response {
  const path = url.pathname.replace("/api/v1", "");
  const locale = url.searchParams.get("locale") ?? "nb";
  if (path.endsWith("/projects")) return json(200, []);
  if (path.endsWith("/collections"))
    return json(200, {
      locale,
      all: { waiting: 60 },
      collections: [
        { collection_id: "c1", name: "Docs", waiting: 0, decided: 3, translations: 3 },
        { collection_id: "c2", name: "App", waiting: 9, decided: 0, translations: 9 },
      ],
    });
  if (path.endsWith("/review-deck/main")) {
    const from = Number(url.searchParams.get("cursor") ?? 0);
    return json(200, {
      locale,
      cards: Array.from({ length: 50 }, (_, i) => ({
        block_id: `b${from + i}`,
        item_name: "docs/start.md",
        locale,
        source_runs: [{ text: `Source ${from + i}` }],
        target_runs: [{ text: `Target ${from + i}` }],
        target_revision: "r1",
      })),
      counts: { fast: 100, closer: 0, desk: 0, total: 100 },
      next_cursor: from === 0 ? "50" : "",
    });
  }
  if (path.includes("/blocks/")) return documents(path);
  return json(404, { error: "not found" });
}

const container = (path: string) =>
  json(200, {
    kind: "section",
    title: "Get started",
    item_name: "docs/start.md",
    locale: "nb",
    focus: path.split("/")[5],
    units: [
      {
        block_id: path.split("/")[5],
        item_name: "docs/start.md",
        role: "paragraph",
        source_runs: [{ text: "Source" }],
        target_runs: [{ text: "The paragraph in its document" }],
        waiting: true,
        source_revision: "s1",
        target_revision: "r1",
      },
    ],
  });

const later = (ms: number) => act(async () => void (await jest.advanceTimersByTimeAsync(ms)));
/** The inbox is read again, as after each decision. */
const readInbox = (...languages: ReturnType<typeof waiting>[]) =>
  act(async () => void qc.setQueryData(inboxKey, inbox(...languages)));
const decks = () => asked.filter((p) => p.includes("/review-deck/main?"));
const blocks = (what: string) =>
  asked.filter((p) => p.includes("/blocks/") && p.includes(what)).map((p) => p.split("/")[5]);

beforeEach(() => {
  jest.useFakeTimers();
  asked = [];
  open = 0;
  most = 0;
  documents = (path) => (path.endsWith("/container") ? container(path) : json(200, {}));
  qc = createDecisionTestClient();
  mockAuth.client = createBowrainClient({
    baseUrl: "http://server",
    getAccessToken: () => "t",
    fetch: (async (input: string) => {
      const url = new URL(input);
      asked.push(url.pathname.replace("/api/v1", "") + url.search);
      open += 1;
      most = Math.max(most, open);
      await new Promise((r) => setTimeout(r, 50));
      open -= 1;
      return answer(url);
    }) as typeof fetch,
  });
});
afterEach(() => {
  qc.clear();
  onlineManager.setOnline(true);
  focusManager.setFocused(undefined);
  setRecentProject(null);
  jest.restoreAllMocks();
  jest.useRealTimers();
});

const start = () => render(withTestProviders(<LoadAhead />, qc));

it("loads the decks that wait and the documents of the next cards", async () => {
  await start();
  await readInbox(waiting("p1", "nb"), waiting("p2", "de"), waiting("p2", "fr", 0));
  await later(MINUTE);
  expect(decks()).toEqual([
    "/acme/p1/review-deck/main?locale=nb&limit=50",
    "/acme/p1/review-deck/main?locale=nb&limit=50&collection=c2",
    "/acme/p2/review-deck/main?locale=de&limit=50",
    "/acme/p2/review-deck/main?locale=de&limit=50&collection=c2",
  ]);
  const next = Array.from({ length: CARDS_AHEAD }, (_, i) => `b${i}`);
  expect(blocks("/p1/").filter((b) => b === "b0")).toHaveLength(2);
  expect(new Set(blocks("/p1/"))).toEqual(new Set(next));
  expect(new Set(blocks("/p2/"))).toEqual(new Set(next.slice(0, WIFI.others)));
  expect(most).toBeLessThanOrEqual(3);
});

it("loads less on mobile data, and the last opened project first", async () => {
  jest.spyOn(Network, "getNetworkStateAsync").mockResolvedValue({
    type: Network.NetworkStateType.CELLULAR,
    isConnected: true,
    isInternetReachable: true,
  });
  setRecentProject({ ws: "acme", project: "p2" });
  await start();
  await readInbox(waiting("p1", "nb"), waiting("p2", "de"));
  await later(MINUTE);
  expect(decks().every((p) => p.startsWith("/acme/p2/"))).toBe(true);
  expect(new Set(blocks("/p2/")).size).toBe(MOBILE_DATA.first);
});

it("loads only what is not on the phone yet, at most every two minutes", async () => {
  await start();
  await readInbox(waiting("p1", "nb"));
  await later(MINUTE);
  const before = asked.length;
  await readInbox(waiting("p1", "nb"));
  await later(MINUTE / 2);
  expect(asked).toHaveLength(before);
  // Three cards are decided, so three more come within reach.
  await act(async () => {
    const deck = qc.getQueryData<{ pages: { cards: never[] }[] }>([
      ...["deck", "acme", "p1", "nb", null, null, null, null],
    ]);
    for (const card of deck?.pages[0].cards.slice(0, 3) ?? [])
      holdDecision(qc, {
        id: (card as { key: string }).key,
        scope: { workspace: "acme", project: "p1" },
        card,
        kind: "approve",
        madeAt: Date.now(),
      });
  });
  await later(3 * MINUTE);
  expect(
    new Set(
      asked
        .slice(before)
        .filter((p) => p.includes("/blocks/"))
        .map((p) => p.split("/")[5]),
    ),
  ).toEqual(new Set(["b20", "b21", "b22"]));
  // The documents of the decided ones have left the phone.
  const kept = qc.getQueryCache().findAll({ queryKey: ["review-container"] });
  expect(kept).toHaveLength(CARDS_AHEAD);
  expect(kept.some((q) => q.queryKey[3] === "b0")).toBe(false);
});

it("does not ask again for a document the server refused", async () => {
  documents = () => json(403, { error: "no" });
  await start();
  await readInbox(waiting("p1", "nb"));
  await later(MINUTE);
  const before = asked.length;
  await readInbox(waiting("p1", "nb"));
  await later(5 * MINUTE);
  expect(asked.slice(before).filter((p) => p.includes("/blocks/"))).toEqual([]);
});

it("loads nothing offline or in the background, and goes on afterwards", async () => {
  await start();
  await readInbox(waiting("p1", "nb"));
  await later(3_000 + 400);
  onlineManager.setOnline(false);
  await later(100);
  const before = asked.length;
  expect(before).toBeGreaterThan(0);
  expect(new Set(blocks("/p1/")).size).toBeLessThan(CARDS_AHEAD);
  await later(10_000);
  expect(asked).toHaveLength(before);
  focusManager.setFocused(false);
  onlineManager.setOnline(true);
  await later(10_000);
  expect(asked).toHaveLength(before);
  focusManager.setFocused(true);
  await later(MINUTE / 2);
  expect(new Set(blocks("/p1/")).size).toBe(CARDS_AHEAD);
});

it("reviews a deck that was never opened, with its document, without a connection", async () => {
  await start();
  await readInbox(waiting("p1", "nb"));
  await later(MINUTE);
  onlineManager.setOnline(false);
  asked = [];
  startAt({ ws: "acme", project: "p1", locale: "nb", collection: "c2", name: "App" });
  await screen.rerender(withTestProviders(<Deck />, qc));
  await later(100);
  expect(screen.getByText("Target 0")).toBeTruthy();
  await fireEvent.press(screen.getByTestId("card-details"));
  await later(100);
  expect(screen.getByText("The paragraph in its document")).toBeTruthy();
  expect(asked).toEqual([]);
});

it("runs in the app once the person is signed in", async () => {
  const session = mockAuth.session;
  Object.assign(mockAuth, { ready: true, session: null, run: 0, ended: null });
  function Probe() {
    qc = useQueryClient();
    return null;
  }
  const app = () => (
    <QueryProvider>
      <Probe />
    </QueryProvider>
  );
  await render(app());
  await later(100);
  await readInbox(waiting("p1", "nb"));
  await later(MINUTE);
  expect(asked).toEqual([]);
  mockAuth.session = session;
  await screen.rerender(app());
  await later(MINUTE);
  expect(new Set(blocks("/p1/")).size).toBe(CARDS_AHEAD);
});

it("reads the next page of an open deck while cards are left", async () => {
  startAt({ ws: "acme", project: "p1", locale: "nb" });
  await render(withTestProviders(<Deck />, qc));
  await later(1_000);
  expect(decks()).toHaveLength(1);
  const cards = qc.getQueryData<{ pages: { cards: never[] }[] }>([
    ...["deck", "acme", "p1", "nb", null, null, null, null],
  ])?.pages[0].cards;
  await act(async () => {
    for (const card of cards?.slice(0, 50 - CARDS_AHEAD + 1) ?? [])
      holdDecision(qc, {
        id: (card as { key: string }).key,
        scope: { workspace: "acme", project: "p1" },
        card,
        kind: "approve",
        madeAt: Date.now(),
      });
  });
  await later(1_000);
  expect(decks()[1]).toContain("cursor=50");
});
