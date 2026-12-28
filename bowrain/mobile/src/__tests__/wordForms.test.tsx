// A session's top card asks about the other forms of its words, and the keep
// sends the ones it showed.
import type { ContextCard, ContextDecision, RuleConsequence } from "@neokapi/bowrain-client";
import { fireEvent, render, screen, waitFor } from "@testing-library/react-native";

import Suggestions from "../app/[ws]/[project]/context";
import { inboxKey } from "../lib/home";
import { offersForms } from "../lib/wordForms";
import { startAt } from "./routerMock";
import { createTestQueryClient, withTestProviders } from "./testProviders";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

// The swipe runs on the native side; the buttons under the card decide too.
jest.mock("../components/SwipeCard", () => {
  const React = require("react");
  const { View } = require("react-native");
  const SwipeCard = (p: { children: unknown }) => React.createElement(View, null, p.children);
  return { SwipeCard, StackedCard: () => null };
});

const mockDecide = jest.fn<Promise<{ outcome: string }>, [string, string, ContextDecision]>();
const mockConsequence = jest.fn<Promise<RuleConsequence>, [string, string, string]>();
const mockCards = jest.fn<ContextCard[], []>();
jest.mock("../lib/auth", () => {
  const client = {
    with: () => client,
    startContextSession: async () => ({
      session: { id: "s1" },
      cards: mockCards().map((c) => ({ ...c, proposals: [], channels: [] })),
      bound: true,
      held_by_others: 0,
    }),
    endContextSession: () => new Promise(() => undefined),
    // A read-only workspace has no session, so the screen reads the deck.
    contextDeck: async () => ({ cards: mockCards() }),
    feed: async () => ({ entries: [] }),
    decideContext: (ws: string, p: string, d: ContextDecision) => mockDecide(ws, p, d),
    ruleConsequence: (ws: string, p: string, id: string) => mockConsequence(ws, p, id),
  };
  return { useAuth: () => ({ client }), useSignedInUserId: () => "u1" };
});

const suggestion = (id: string, term: string, replacement: string): ContextCard => ({
  item: { kind: "op", id },
  kind: "term_rule",
  revision: id,
  status: "suggested",
  term: { term, replacement },
  language: "en",
  where: { level: "project" },
  author: { kind: "agent", name: "codex", agent_authored: true },
  own_work: false,
  actions: ["keep", "edit", "reject", "later"],
});

const clients = { word: "client", form: "clients", replacement: "guests" };

beforeEach(() => {
  startAt({ ws: "acme", project: "p1" });
  mockCards.mockReset().mockReturnValue([suggestion("a1", "client", "guest")]);
  mockDecide.mockReset().mockResolvedValue({ outcome: "kept" });
  mockConsequence.mockReset().mockResolvedValue({
    consequence: "One block.",
    also: { forms: [clients], consequence: "Two blocks." },
  });
});

describe("a session's card", () => {
  it("keeps the forms it shows", async () => {
    await render(withTestProviders(<Suggestions />));
    expect(await screen.findByTestId("word-form")).toHaveTextContent("clients → guests");
    expect(mockConsequence).toHaveBeenCalledWith("acme", "p1", "a1");
    await fireEvent.press(screen.getByTestId("action-approve"));
    await waitFor(() => expect(mockDecide).toHaveBeenCalledTimes(1));
    expect(mockDecide.mock.calls[0][2]).toMatchObject({ action: "keep", word_forms: [clients] });
    expect(mockDecide.mock.calls[0][2]).not.toHaveProperty("exact");
  });

  it("leaves out a form the reviewer takes out, and puts it back", async () => {
    const portals = { word: "client portal", form: "client portals", replacement: "guest areas" };
    mockConsequence.mockResolvedValue({
      consequence: "One block.",
      also: { forms: [clients, portals], consequence: "Three blocks." },
    });
    await render(withTestProviders(<Suggestions />));
    await fireEvent.press(await screen.findByLabelText("Leave out clients"));
    expect(screen.getAllByTestId("word-form")).toHaveLength(1);
    await fireEvent.press(screen.getByTestId("word-forms-undo"));
    expect(screen.getAllByTestId("word-form")).toHaveLength(2);
    expect(screen.queryByTestId("word-forms-undo")).toBeNull();
    await fireEvent.press(screen.getByLabelText("Leave out clients"));
    await fireEvent.press(screen.getByTestId("action-approve"));
    await waitFor(() => expect(mockDecide).toHaveBeenCalledTimes(1));
    expect(mockDecide.mock.calls[0][2]).toMatchObject({ word_forms: [portals], exact: true });
  });

  it("takes out no form in a read-only workspace", async () => {
    const qc = createTestQueryClient();
    qc.setQueryData(inboxKey, { readOnly: [{ workspace: "acme", reason: "trial_ended" }] });
    await render(withTestProviders(<Suggestions />, qc));
    const remove = await screen.findByLabelText("Leave out clients");
    expect(remove).toBeDisabled();
    await fireEvent.press(remove);
    expect(screen.getByTestId("word-form")).toHaveTextContent("clients → guests");
  });

  it("asks about the next card's own forms", async () => {
    mockCards.mockReturnValue([
      suggestion("a1", "client", "guest"),
      suggestion("a2", "folder", "directory"),
    ]);
    mockConsequence.mockImplementation(async (_ws, _p, id) =>
      id === "a1"
        ? { consequence: "", also: { forms: [clients], consequence: "" } }
        : {
            consequence: "",
            also: {
              forms: [{ word: "folder", form: "folders", replacement: "directories" }],
              consequence: "",
            },
          },
    );
    await render(withTestProviders(<Suggestions />));
    await fireEvent.press(await screen.findByLabelText("Leave out clients"));
    expect(screen.queryByTestId("word-form")).toBeNull();
    await fireEvent.press(screen.getByTestId("action-approve"));
    expect(await screen.findByTestId("word-form")).toHaveTextContent("folders → directories");
    expect(screen.queryByTestId("word-forms-undo")).toBeNull();
    expect(mockDecide.mock.calls[0][2]).toMatchObject({ word_forms: [], exact: true });
  });

  it("keeps the word alone when the server cannot answer", async () => {
    mockConsequence.mockRejectedValue(new Error("not found"));
    await render(withTestProviders(<Suggestions />));
    await fireEvent.press(await screen.findByTestId("action-approve"));
    await waitFor(() => expect(mockDecide).toHaveBeenCalledTimes(1));
    expect(mockDecide.mock.calls[0][2]).not.toHaveProperty("word_forms");
  });
});

describe("offersForms", () => {
  const card = suggestion("a1", "client", "guest");
  it.each<[string, ContextCard | undefined, boolean]>([
    ["a suggestion that can be kept", card, true],
    ["an established rule", { ...card, status: "established" as const }, false],
    ["a rule with no word to avoid", { ...card, term: { term: "", replacement: "guest" } }, false],
    ["a card without a keep", { ...card, actions: ["later" as const] }, false],
    ["a note", { ...card, kind: "note" as const, term: undefined }, false],
    ["no card", undefined, false],
  ])("%s", (_name, c, want) => {
    expect(offersForms(c)).toBe(want);
  });
});
