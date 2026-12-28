// The session in a wide window: the texts of a suggestion on the left, its card
// and the buttons on the right, and the card alone in a narrow window.
import type { ContextCard } from "@neokapi/bowrain-client";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react-native";

import Suggestions from "../app/[ws]/[project]/context";
import { deckColumn, isWide } from "../lib/wide";
import { passageOf, unitOf } from "./passages";
import { startAt } from "./routerMock";
import { withTestProviders } from "./testProviders";
import { IPAD, IPAD_HALF, IPAD_TURNED, PHONE, resizeTo } from "./window";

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
const mockDocument = (ref: { doc: string }) =>
  passageOf([unitOf("b1", "First text."), unitOf("b2", "Second text.")], { ref });
jest.mock("../lib/auth", () => {
  const client = {
    with() {
      return client;
    },
    startContextSession: (...a: unknown[]) => mockStart(...a),
    endContextSession: async () => ({}),
    decideContext: async () => ({ outcome: "kept" }),
    // One text for each word, and a second one for "berth".
    contextUses: async (_ws: string, _p: string, words: string[]) => {
      const block = (id: string) => ({ doc: `${words[0]}.md`, block: id });
      const places = words.map((w, i) => block(`${w[0]}${i + 1}`));
      if (words[0] === "berth") places.push(block("b2"));
      return { blocks: places.length, places, complete: true };
    },
    ruleConsequence: async () => ({
      consequence: "",
      also: {
        forms: [{ word: "client", form: "clients", replacement: "guests" }],
        consequence: "",
      },
    }),
    readPassage: async (_scope: unknown, { ref }: { ref: { doc: string } }) => mockDocument(ref),
  };
  const auth = { client, session: { serverUrl: "https://server" } };
  return { useAuth: () => auth, useSignedInUserId: () => "u1" };
});

const translationOf = (term: string, proposed: string): ContextCard => ({
  item: { kind: "concept", id: term },
  kind: "term_translation",
  revision: term,
  translation: { term, locale: "de", proposed },
  where: { level: "project" },
  author: { kind: "agent", name: "term-proposal", agent_authored: true },
  own_work: false,
  actions: ["keep", "edit", "reject", "later"],
});
const session = {
  session: { id: "s1" },
  cards: [translationOf("berth", "Liegeplatz"), translationOf("alert", "Warnung")].map((c) => ({
    ...c,
    proposals: [],
    channels: [],
  })),
  bound: true,
  held_by_others: 0,
};

const column = () => screen.getByTestId("context-column").props.style;
const texts = () => within(screen.getByTestId("context-texts"));

beforeEach(async () => {
  mockStart.mockReset().mockResolvedValue(session);
  startAt({ ws: "acme", project: "p1" });
  await resizeTo(IPAD);
});
afterEach(() => resizeTo(PHONE));

it("has the texts of the card beside it, and those of the next card after a decision", async () => {
  await render(withTestProviders(<Suggestions />));
  expect(await screen.findByTestId("card-texts-at")).toHaveTextContent("1 of 2");
  expect(texts().getByText("berth.md")).toBeTruthy();
  expect(column()).toEqual({ width: deckColumn(IPAD.width) });
  // The number of texts is there already, so the card has no line for the one it lacks.
  expect(screen.queryByText("Not counted yet")).toBeNull();

  await fireEvent.press(screen.getByTestId("action-approve"));
  expect(await texts().findByText("alert.md")).toBeTruthy();
  expect(texts().queryByTestId("card-texts-at")).toBeNull();
});

it("has the texts of the forms that the reviewer leaves in", async () => {
  const term = { term: "client", replacement: "guest" };
  const card = {
    ...session.cards[0],
    item: { kind: "op", id: "a1" },
    kind: "term_rule",
    status: "suggested",
    translation: undefined,
    term,
  };
  mockStart.mockResolvedValue({ ...session, cards: [card] });
  await render(withTestProviders(<Suggestions />));
  expect(await screen.findByTestId("card-texts-at")).toHaveTextContent("1 of 2");
  await fireEvent.press(screen.getByLabelText("Leave out clients"));
  await waitFor(() => expect(screen.queryByTestId("card-texts-at")).toBeNull());
  await fireEvent.press(screen.getByTestId("word-forms-undo"));
  expect(await screen.findByTestId("card-texts-at")).toHaveTextContent("1 of 2");
});

it("starts in the columns of its first card", async () => {
  let give: (answer: unknown) => void = () => undefined;
  mockStart.mockReturnValue(new Promise((resolve) => (give = resolve)));
  await render(withTestProviders(<Suggestions />));
  expect(texts().getByTestId("loading-document")).toBeTruthy();
  const place = column();
  await act(async () => give(session));
  expect(await screen.findByTestId("card-texts")).toBeTruthy();
  expect(column()).toEqual(place);
});

it("is the card alone in a narrow window, and keeps an open edit while it is resized", async () => {
  await render(withTestProviders(<Suggestions />));
  await fireEvent.press(await screen.findByTestId("context-translation-edit"));
  const field = () => screen.getByTestId("context-translation-input");
  await fireEvent.changeText(field(), "Anlegeplatz");
  for (const size of [IPAD_TURNED, IPAD_HALF, PHONE, IPAD]) {
    await resizeTo(size);
    expect(field()).toHaveProp("value", "Anlegeplatz");
    expect(screen.queryByTestId("context-texts") !== null).toBe(isWide(size.width));
    expect(screen.queryByText("Not counted yet") !== null).toBe(!isWide(size.width));
  }
});
