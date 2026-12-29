// The screens a person opens without a connection: what is on the phone is
// shown, what is not is named once, and nothing stays on a spinner.
import type { ContextCard, DeckCard } from "@neokapi/bowrain-client";
import { onlineManager } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react-native";
import { Text } from "react-native";

import Deck from "../app/[ws]/[project]/[locale]";
import Suggestions from "../app/[ws]/[project]/context";
import Workspaces from "../app/(tabs)/(home)/workspaces";
import ProjectHome from "../app/(tabs)/(home)/[ws]/[project]/index";
import Settings from "../app/(tabs)/settings/index";
import Name from "../app/(tabs)/settings/name";
import { ContextChangeCard } from "../components/review/ContextChangeCard";
import { FixSheet } from "../components/FixSheet";
import { OfflineFrame } from "../components/OfflineLine";
import { setRecentProject, useRecentProject } from "../lib/recentProject";
import { startAt } from "./routerMock";
import {
  createDecisionTestClient,
  createTestQueryClient,
  withTestProviders,
} from "./testProviders";
import { IPAD, PHONE, resizeTo } from "./window";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);
jest.mock("expo-web-browser", () => ({ openBrowserAsync: jest.fn() }));

// The swipe runs on the native side; the buttons under the card decide too.
jest.mock("../components/SwipeCard", () => {
  const React = require("react");
  const { View } = require("react-native");
  const SwipeCard = (p: { children: unknown; canApprove: boolean; canReject?: boolean }) =>
    React.createElement(
      View,
      { testID: `swipe-approve-${p.canApprove}-reject-${p.canReject}` },
      p.children,
    );
  return { SwipeCard, StackedCard: () => null };
});

const mockCalls: string[] = [];
const mockAnswers = new Map<string, () => Promise<unknown>>();
jest.mock("../lib/auth", () => {
  const client = new Proxy(
    {},
    {
      get: (_target, method: string, receiver: unknown) =>
        method === "with"
          ? () => receiver
          : () => {
              mockCalls.push(method);
              const answer = mockAnswers.get(method);
              return answer ? answer() : new Promise(() => undefined);
            },
    },
  );
  const auth = { client, session: { serverUrl: "https://server", name: "Ola", email: "o@e.com" } };
  return { useAuth: () => auth, useSignedInUserId: () => "u1" };
});

const setOnline = (online: boolean) => act(async () => onlineManager.setOnline(online));
const spinners = () => screen.queryAllByLabelText("Loading");

const project = {
  id: "p1",
  name: "Website",
  target_languages: ["nb"],
  default_source_language: "en",
};

const card = (n: number): DeckCard => ({
  key: `b${n}:nb`,
  blockId: `b${n}`,
  item: "docs/start.md",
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

const suggestion: ContextCard = {
  item: { kind: "op", id: "0a1" },
  kind: "term_rule",
  revision: "0a1",
  status: "suggested",
  term: { term: "work space", replacement: "workspace" },
  language: "en",
  where: { level: "project" },
  author: { kind: "person", name: "Kari", agent_authored: false },
  own_work: false,
  actions: ["keep", "edit", "reject", "later"],
};

beforeEach(() => {
  onlineManager.setOnline(true);
  startAt();
  mockCalls.length = 0;
  mockAnswers.clear();
});
afterAll(() => onlineManager.setOnline(true));

describe("Home", () => {
  it("states once that it is not on the phone, and loads by itself", async () => {
    await setOnline(false);
    await render(withTestProviders(<Workspaces />));
    expect(await screen.findAllByText("Not on this device")).toHaveLength(1);
    expect(spinners()).toHaveLength(0);

    mockAnswers.set("workspaces", async () => [{ id: "w1", name: "Acme", slug: "acme" }]);
    mockAnswers.set("reviewHome", async () => ({ context: [], languages: [], projects: [] }));
    await setOnline(true);
    expect(await screen.findByText("Acme")).toBeTruthy();
    expect(screen.queryByText("Not on this device")).toBeNull();
  });

  it("shows the counts it has, without a warning about them", async () => {
    mockAnswers.set("workspaces", async () => [{ id: "w1", name: "Acme", slug: "acme" }]);
    mockAnswers.set("reviewHome", async () => ({ context: [], languages: [], projects: [] }));
    const client = createTestQueryClient();
    await render(withTestProviders(<Workspaces />, client));
    await screen.findByText("Nothing waiting for you");
    mockAnswers.set("reviewHome", () => Promise.reject(new TypeError("Network request failed")));
    await act(async () => void (await client.refetchQueries()));
    // Online, the failed refresh is marked. Offline, the offline line covers it.
    await screen.findByTestId("counts-stale");
    await setOnline(false);
    expect(screen.getByText("Nothing waiting for you")).toBeTruthy();
    expect(screen.queryByTestId("counts-stale")).toBeNull();
    expect(screen.queryByTestId("counts-failed")).toBeNull();
  });
});

function Recent() {
  return <Text testID="recent">{useRecentProject()?.name ?? "no name"}</Text>;
}

describe("a project", () => {
  it("marks each part that is not on the phone, and keeps the project's name", async () => {
    setRecentProject({ ws: "acme", project: "p1", name: "Website" });
    startAt({ ws: "acme", project: "p1" });
    await setOnline(false);
    await render(
      withTestProviders(
        <>
          <ProjectHome />
          <Recent />
        </>,
      ),
    );
    // The plan, the suggestions and the languages.
    expect(await screen.findAllByText("Not on this device")).toHaveLength(3);
    expect(screen.queryByText("Loading")).toBeNull();
    expect(screen.getByTestId("recent")).toHaveTextContent("Website");
    await act(async () => setRecentProject(null));
  });
});

describe("the review deck", () => {
  const page = (cards: DeckCard[], next?: string) => async () => ({
    cards,
    nextCursor: next,
    counts: { total: cards.length },
  });
  const open = async () => {
    startAt({ ws: "acme", project: "p1", locale: "nb" });
    // As app/_layout.tsx frames it.
    await render(
      withTestProviders(
        <OfflineFrame line={false}>
          <Deck />
        </OfflineFrame>,
        createDecisionTestClient(),
      ),
    );
  };

  it("states that the cards are not on the phone, not that all are reviewed", async () => {
    await setOnline(false);
    await open();
    expect(await screen.findByText("Not on this device")).toBeTruthy();
    expect(spinners()).toHaveLength(0);
    expect(screen.queryByTestId("deck-done")).toBeNull();
    expect(screen.getByTestId("deck-sync")).toHaveTextContent("Offline");

    mockAnswers.set("deck", page([card(1)]));
    await setOnline(true);
    expect(await screen.findByText("Mål 1")).toBeTruthy();
  });

  it("keeps its cards and its decisions without a connection", async () => {
    mockAnswers.set("deck", page([card(1), card(2)]));
    await open();
    await screen.findByText("Mål 1");
    await setOnline(false);
    expect(screen.getByText("Mål 1")).toBeTruthy();
    expect(screen.getByTestId("deck-sync")).toHaveTextContent(/^Offline · updated /);

    await fireEvent.press(screen.getByTestId("action-approve"));
    expect(await screen.findByText("Mål 2")).toBeTruthy();
    expect(screen.getByTestId("deck-sync")).toHaveTextContent(/ · 1 to send$/);
  });

  it("does not call the deck done while cards are left on the server", async () => {
    mockAnswers.set("deck", page([card(1)], "next"));
    await open();
    await screen.findByText("Mål 1");
    mockAnswers.set("deck", () => new Promise(() => undefined));
    await setOnline(false);
    await fireEvent.press(screen.getByTestId("action-approve"));
    expect(await screen.findByTestId("deck-more-away")).toBeTruthy();
    expect(screen.queryByTestId("deck-done")).toBeNull();
  });
});

describe("a suggestions session", () => {
  const session = async () => ({
    session: { id: "s1" },
    cards: [{ ...suggestion, proposals: [], channels: [] }],
    bound: true,
    held_by_others: 0,
  });
  const open = async () => {
    startAt({ ws: "acme", project: "p1" });
    await render(withTestProviders(<Suggestions />));
  };

  it("waits for a connection and then starts by itself", async () => {
    await setOnline(false);
    mockAnswers.set("startContextSession", session);
    await open();
    expect(await screen.findByText("Not on this device")).toBeTruthy();
    expect(mockCalls).not.toContain("startContextSession");

    await setOnline(true);
    expect(await screen.findByTestId("swipe-approve-true-reject-true")).toBeTruthy();
    expect(mockCalls.filter((m) => m === "startContextSession")).toHaveLength(1);
  });

  it("holds its decisions back when the connection is lost", async () => {
    mockAnswers.set("startContextSession", session);
    await open();
    expect(await screen.findByTestId("action-approve")).toBeTruthy();
    await setOnline(false);
    expect(screen.queryByTestId("action-approve")).toBeNull();
    expect(screen.getByTestId("swipe-approve-false-reject-false")).toBeTruthy();
    expect(screen.getByText("Needs a connection")).toBeTruthy();
  });
});

describe("a suggestion on the Review tab", () => {
  it("gives the reason in place of Drop, Edit and Keep", async () => {
    mockAnswers.set("impactOfTermRule", () => new Promise(() => undefined));
    await setOnline(false);
    await render(
      withTestProviders(
        <ContextChangeCard
          card={suggestion}
          scope={{ workspace: "acme", project: "p1" }}
          width={340}
          onKeep={() => undefined}
          onDrop={() => undefined}
          onOpen={() => undefined}
        />,
      ),
    );
    expect(screen.getByText("Needs a connection")).toBeTruthy();
    expect(screen.queryByTestId("change-keep")).toBeNull();
    // The server measures the impact, so nothing is being measured now.
    expect(screen.queryByText("Measuring the impact")).toBeNull();
    await setOnline(true);
    expect(screen.getByTestId("change-keep")).toBeTruthy();
  });
});

describe("Settings", () => {
  it("claims nothing about a name it has not loaded", async () => {
    await setOnline(false);
    await render(withTestProviders(<Settings />));
    expect(await screen.findByTestId("account-name")).toBeTruthy();
    expect(screen.queryByText("Not set")).toBeNull();
  });

  it("has the account beside the app in a wide window", async () => {
    await resizeTo(IPAD);
    await render(withTestProviders(<Settings />));
    const account = within(screen.getByTestId("settings-account"));
    const app = within(screen.getByTestId("settings-app"));
    expect(account.getByTestId("account-server")).toBeTruthy();
    expect(app.getByTestId("appearance-dark")).toBeTruthy();
    expect(account.getByTestId("sign-out")).toBeTruthy();
    expect(account.getByTestId("delete-account")).toBeTruthy();
    expect(screen.getByTestId("settings-app").props.className).toContain("flex-1");
    // On a phone signing out is the last row of the screen.
    await resizeTo(PHONE);
    expect(app.getByTestId("sign-out")).toBeTruthy();
    expect(screen.getAllByTestId("sign-out")).toHaveLength(1);
    expect(screen.getByTestId("settings-app").props.className).not.toContain("flex-1");
  });

  it("does not take a new name without a connection", async () => {
    await setOnline(false);
    await render(withTestProviders(<Name />));
    const input = await screen.findByTestId("account-name-input");
    await fireEvent(input, "submitEditing");
    expect(screen.queryByTestId("account-name-save")).toBeNull();
    expect(screen.getByText("Needs a connection")).toBeTruthy();
    expect(mockCalls).not.toContain("updateMe");
    await setOnline(true);
    await waitFor(() => expect(screen.getByTestId("account-name-save")).toBeTruthy());
  });
});

describe("the fix sheet", () => {
  it("offers what works without a connection", async () => {
    await setOnline(false);
    await render(
      withTestProviders(
        <FixSheet
          card={card(1)}
          loadFixes={() => new Promise(() => undefined)}
          onClose={() => undefined}
          onFix={() => undefined}
          onReject={() => undefined}
        />,
      ),
    );
    expect(await screen.findByTestId("fix-away")).toBeTruthy();
    expect(spinners()).toHaveLength(0);
  });
});
