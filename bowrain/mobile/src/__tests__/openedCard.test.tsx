// The session opened at a card that was tapped on the Review tab.
import { ApiError, type ContextCard, type ContextDeck } from "@neokapi/bowrain-client";
import { fireEvent, render, screen, waitFor } from "@testing-library/react-native";

import Suggestions from "../app/[ws]/[project]/context";
import { contextChangesKey } from "../components/review/ContextChanges";
import { startAt } from "./routerMock";
import { createTestQueryClient, withTestProviders } from "./testProviders";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);
jest.mock("expo-web-browser", () => ({ openBrowserAsync: jest.fn() }));

// The swipe runs on the native side; the buttons under the card decide too.
jest.mock("../components/SwipeCard", () => {
  const React = require("react");
  const { View } = require("react-native");
  return {
    SwipeCard: (p: { children: unknown }) => React.createElement(View, null, p.children),
    StackedCard: () => null,
  };
});

const mockStart = jest.fn();
const mockDecide = jest.fn();
jest.mock("../lib/auth", () => {
  const client = {
    with() {
      return client;
    },
    startContextSession: (...a: unknown[]) => mockStart(...a),
    endContextSession: async () => ({}),
    decideContext: (...a: unknown[]) => mockDecide(...a),
  };
  const auth = { client, session: { serverUrl: "https://server" } };
  return { useAuth: () => auth, useSignedInUserId: () => "u1" };
});

const noteOf = (id: string, text: string): ContextCard => ({
  item: { kind: "op", id },
  kind: "note",
  revision: id,
  status: "suggested",
  text,
  where: { level: "project" },
  author: { kind: "person", name: "Kari", agent_authored: false },
  own_work: false,
  actions: ["keep", "reject", "later"],
});

const [first, second, last] = [
  noteOf("a", "The first note."),
  noteOf("b", "The second note."),
  noteOf("z", "A note far down the list."),
];

const open = async (item?: string) => {
  const client = createTestQueryClient();
  client.setQueryData(contextChangesKey("acme", "p1"), {
    cards: [first, second, last],
  } as unknown as ContextDeck);
  startAt({ ws: "acme", project: "p1", ...(item && { kind: "op", item }) });
  const view = await render(withTestProviders(<Suggestions />, client));
  return { client, view };
};

beforeEach(() => {
  mockDecide.mockReset().mockResolvedValue({ outcome: "kept" });
  mockStart.mockReset().mockResolvedValue({
    session: { id: "s1" },
    cards: [first, second].map((c) => ({ ...c, proposals: [], channels: [] })),
    since: { added: [], added_total: 3, grew: [], grew_total: 0, decided_by_others: 0 },
    bound: true,
    held_by_others: 0,
  });
});

it("opens with what changed since the last session when no card was tapped", async () => {
  await open();
  await waitFor(() => expect(mockStart).toHaveBeenCalled());
  await waitFor(() => expect(screen.queryByLabelText("Loading")).toBeNull());
  expect(screen.queryByTestId("context-card")).toBeNull();
});

it("opens at the tapped card, which the session dealt later", async () => {
  await open("b");
  expect(await screen.findByText("The second note.")).toBeTruthy();
  expect(screen.getByTestId("context-progress")).toHaveTextContent("1 of 2");
});

it("opens at the tapped card when the session did not deal it", async () => {
  await open("z");
  expect(await screen.findByText("A note far down the list.")).toBeTruthy();
  expect(screen.getByTestId("context-progress")).toHaveTextContent("1 of 3");
  await fireEvent.press(screen.getByTestId("action-approve"));
  await waitFor(() => expect(mockDecide).toHaveBeenCalledTimes(1));
  expect(mockDecide.mock.calls[0][2]).toMatchObject({ item: last.item, action: "keep" });
  // The others follow in the order the session dealt them.
  expect(await screen.findByText("The first note.")).toBeTruthy();
});

describe("in a read-only workspace", () => {
  const message = "The trial of this workspace has ended. The owner can subscribe under Settings.";
  const rejected = new ApiError(403, message, { error: message, code: "workspace_read_only" });
  const fact = "This workspace is read-only. You can read everything, but you can't change it.";

  it("shows why no session starts", async () => {
    mockStart.mockRejectedValue(rejected);
    await open("b");
    expect(await screen.findByText(fact)).toBeTruthy();
    expect(screen.queryByText(/subscribe/)).toBeNull();
  });

  it("shows why a decision was not saved", async () => {
    mockDecide.mockRejectedValue(rejected);
    await open("b");
    await screen.findByText("The second note.");
    await fireEvent.press(screen.getByTestId("action-approve"));
    expect(await screen.findByTestId("context-notice")).toHaveTextContent(new RegExp(fact));
  });
});

it("has the tab read its cards again after a decision, and only then", async () => {
  const stale = ({ client }: Awaited<ReturnType<typeof open>>) =>
    client.getQueryState(contextChangesKey("acme", "p1"))?.isInvalidated;

  const looked = await open("b");
  await screen.findByText("The second note.");
  await looked.view.unmount();
  expect(stale(looked)).toBe(false);

  const decided = await open("b");
  await screen.findByText("The second note.");
  await fireEvent.press(screen.getByTestId("action-approve"));
  await waitFor(() => expect(mockDecide).toHaveBeenCalled());
  await decided.view.unmount();
  await waitFor(() => expect(stale(decided)).toBe(true));
});
