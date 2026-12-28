// The session opened at a card that was tapped on the Review tab.
import {
  ApiError,
  type ContextCard,
  type ContextDeck,
  type ReadOnlyWorkspace,
} from "@neokapi/bowrain-client";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react-native";

import Suggestions from "../app/[ws]/[project]/context";
import { contextChangesKey } from "../components/review/ContextChanges";
import { inboxKey, useReviewHome } from "../lib/home";
import { startAt } from "./routerMock";
import { createTestQueryClient, withTestProviders } from "./testProviders";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);
jest.mock("expo-web-browser", () => ({ openBrowserAsync: jest.fn() }));

// The swipe runs on the native side; the buttons under the card decide too.
const mockRestore = jest.fn();
jest.mock("../components/SwipeCard", () => {
  const React = require("react");
  const { View } = require("react-native");
  return {
    SwipeCard: (p: {
      children: unknown;
      ref: unknown;
      onAction: (action: string) => void;
      canApprove: boolean;
      canReject: boolean;
    }) => {
      React.useImperativeHandle(p.ref, () => ({ swipe: p.onAction, restore: mockRestore }));
      return React.createElement(
        View,
        { testID: "swipe", canApprove: p.canApprove, canReject: p.canReject },
        p.children,
      );
    },
    StackedCard: () => null,
  };
});

const mockStart = jest.fn();
const mockEnd = jest.fn();
const mockDeck = jest.fn();
const mockHome = jest.fn();
const mockDecide = jest.fn();
jest.mock("../lib/auth", () => {
  const client = {
    with() {
      return client;
    },
    startContextSession: (...a: unknown[]) => mockStart(...a),
    endContextSession: async (...a: unknown[]) => mockEnd(...a) ?? {},
    contextDeck: async (...a: unknown[]) => mockDeck(...a),
    reviewHome: async () => mockHome(),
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
  mockEnd.mockReset();
  mockRestore.mockReset();
  mockDeck.mockReset().mockReturnValue({ cards: [first, second, last] });
  mockHome.mockReset().mockReturnValue({ readOnly: [] });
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
  const rejected = new ApiError(403, message, {
    error: message,
    code: "workspace_read_only",
    reason: "trial_ended",
  });
  const note = "Read-only: the trial has ended.";
  const closed: ReadOnlyWorkspace = {
    workspace: "acme",
    workspace_name: "Acme",
    reason: "trial_ended",
    message,
  };

  /** The inbox, which a tab reads while the session is over it. */
  const Inbox = () => (useReviewHome(), null);
  const openClosed = async (item?: string) => {
    const client = createTestQueryClient();
    client.setQueryData(inboxKey, { readOnly: [closed] });
    mockHome.mockReturnValue({ readOnly: [closed] });
    startAt({ ws: "acme", project: "p1", ...(item && { kind: "op", item }) });
    const page = (
      <>
        <Inbox />
        <Suggestions />
      </>
    );
    const view = await render(withTestProviders(page, client));
    return { client, view };
  };
  const decidesNothing = async () => {
    for (const id of ["action-approve", "action-reject"]) {
      expect(screen.getByTestId(id)).toBeDisabled();
      await fireEvent.press(screen.getByTestId(id));
    }
    expect(screen.getByTestId("swipe").props).toMatchObject({
      canApprove: false,
      canReject: false,
    });
    expect(mockDecide).not.toHaveBeenCalled();
  };

  it("opens the tapped card to read, without a session", async () => {
    const { view } = await openClosed("b");
    expect(await screen.findByText("The second note.")).toBeTruthy();
    expect(screen.getByText(note)).toBeTruthy();
    await decidesNothing();
    await view.unmount();
    expect(mockStart).not.toHaveBeenCalled();
    expect(mockEnd).not.toHaveBeenCalled();
  });

  it("shows every card of the deck, one after the other, and starts again after the last", async () => {
    await openClosed();
    const texts = ["The first note.", "The second note.", "A note far down the list."];
    for (const [at, text] of [...texts, texts[0]].entries()) {
      expect(await screen.findByText(text)).toBeTruthy();
      expect(screen.getByTestId("context-progress")).toHaveTextContent(`${(at % 3) + 1} of 3`);
      await fireEvent.press(screen.getByTestId("action-later"));
    }
    expect(mockEnd).not.toHaveBeenCalled();
    expect(mockRestore).not.toHaveBeenCalled();
  });

  it("brings the only card back after Later", async () => {
    mockDeck.mockReturnValue({ cards: [first] });
    await openClosed();
    await screen.findByText("The first note.");
    await fireEvent.press(screen.getByTestId("action-later"));
    expect(mockRestore).toHaveBeenCalledWith("up");
    expect(screen.getByText("The first note.")).toBeTruthy();
  });

  it("opens the card when only the rejected session shows the state", async () => {
    mockStart.mockRejectedValue(rejected);
    const { client } = await open("b");
    expect(await screen.findByText("The second note.")).toBeTruthy();
    expect(screen.getByText(note)).toBeTruthy();
    expect(screen.queryByText(/subscribe/)).toBeNull();
    await decidesNothing();
    expect(client.getQueryState(contextChangesKey("acme", "p1"))?.isInvalidated).toBe(false);
  });

  it("starts a session once the workspace accepts changes again", async () => {
    const { client } = await openClosed("b");
    await screen.findByText(note);
    mockHome.mockReturnValue({ readOnly: [] });
    await act(async () => void client.invalidateQueries({ queryKey: inboxKey }));
    await waitFor(() => expect(mockStart).toHaveBeenCalledTimes(1));
    expect(await screen.findByText("The second note.")).toBeTruthy();
    expect(screen.getByTestId("action-approve")).toBeEnabled();
    await waitFor(() => expect(screen.queryByTestId("read-only-note")).toBeNull());
  });

  it("shows why a decision was not saved, and takes no other one", async () => {
    mockDecide.mockRejectedValueOnce(rejected);
    await open("b");
    await screen.findByText("The second note.");
    await fireEvent.press(screen.getByTestId("action-approve"));
    const fact = "This workspace is read-only. You can read everything, but you can't change it.";
    expect(await screen.findByTestId("context-notice")).toHaveTextContent(new RegExp(fact));
    expect(screen.getByText(note)).toBeTruthy();
    mockDecide.mockClear();
    await decidesNothing();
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
