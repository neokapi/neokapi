// The Review tab's two parts: the suggestions, as cards decided in place with
// where they apply and their impact, and the translations, by language.
import type {
  ContextCard,
  ContextDeck,
  ContextDecision,
  ImpactAnswer,
  ReviewHome,
} from "@neokapi/bowrain-client";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react-native";
import { Alert } from "react-native";

import ReviewInbox from "../app/(tabs)/review/index";
import { inboxKey } from "../lib/home";
import { startAt } from "./routerMock";
import { createTestQueryClient, withTestProviders } from "./testProviders";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

jest.mock("expo-web-browser", () => ({ openBrowserAsync: jest.fn() }));

const mockHome = jest.fn<Promise<ReviewHome>, unknown[]>();
const mockDeck = jest.fn<Promise<ContextDeck>, unknown[]>();
const mockDecide = jest.fn<
  Promise<{ outcome: string; proposed_by?: string[] }>,
  [string, string, ContextDecision]
>();
const mockImpact = jest.fn<Promise<ImpactAnswer>, unknown[]>();
jest.mock("../lib/auth", () => ({
  useAuth: () => ({
    session: { serverUrl: "http://localhost:8080/" },
    client: {
      with() {
        return this;
      },
      reviewHome: (...a: unknown[]) => mockHome(...a),
      contextDeck: (...a: unknown[]) => mockDeck(...a),
      decideContext: (ws: string, p: string, d: ContextDecision) => mockDecide(ws, p, d),
      impactOfTermRule: (...a: unknown[]) => mockImpact(...a),
      feed: async () => ({ entries: [] }),
    },
  }),
  useSignedInUserId: () => "u1",
}));

const rule: ContextCard = {
  item: { kind: "op", id: "op-1" },
  kind: "term_rule",
  revision: "r1",
  status: "suggested",
  term: { term: "Sign In", replacement: "Sign in" },
  where: { level: "project", coordinates: { surface: "docs" } },
  author: { kind: "agent", name: "codex", agent_authored: true },
  own_work: false,
  actions: ["keep", "edit", "reject", "later"],
};

const note: ContextCard = {
  item: { kind: "op", id: "op-2" },
  kind: "note",
  revision: "r2",
  status: "established",
  text: "Docs speak to the reader as you.",
  where: { level: "workspace" },
  author: { kind: "person", name: "Bea", agent_authored: false },
  own_work: false,
  actions: ["keep", "reject", "later"],
};

const home: ReviewHome = {
  context: [
    {
      workspace: "acme",
      workspace_name: "Acme",
      project: "p1",
      project_name: "Docs",
      waiting: 2,
      by_kind: { term_rule: 1, note: 1 },
    },
  ],
  languages: [
    {
      workspace: "acme",
      workspace_name: "Acme",
      project: "p1",
      project_name: "Docs",
      stream: "main",
      locale: "nb",
      waiting: 12,
      fast: 10,
      closer: 2,
      desk: 0,
      unclassified: 0,
    },
  ],
  sources: [],
  projects: [],
};

const deck: ContextDeck = {
  mode: "pending",
  bound: true,
  counts: {
    total: 2,
    by_kind: { voice_rule: 0, concept: 0, term_translation: 0, term_rule: 1, note: 1 },
    proposed: 0,
    agent: 1,
    person: 1,
    mine: 0,
  },
  cards: [rule, note],
};

const impact: ImpactAnswer = {
  change: { kind: "term_rule", term: "Sign In", replacement: "Sign in" },
  evaluated: true,
  locales: ["nb"],
  scopes: [],
  totals: {
    collections: 1,
    blocks: 40,
    would_stale: 3,
    already_stale: 0,
    unstamped: 0,
    token_estimate: 0,
  },
  unavailable: [],
  notes: [],
};

beforeEach(() => {
  startAt();
  mockHome.mockReset().mockResolvedValue(home);
  mockDeck.mockReset().mockResolvedValue(deck);
  mockDecide.mockReset().mockResolvedValue({ outcome: "kept" });
  mockImpact.mockReset().mockResolvedValue(impact);
});

describe("the Review tab's parts", () => {
  it("opens on suggestions while one waits, each card saying what changes, where and its impact", async () => {
    await render(withTestProviders(<ReviewInbox />));
    const suggestions = await screen.findByTestId("review-part-suggestions");
    expect(suggestions.props.accessibilityState.selected).toBe(true);
    expect(suggestions.props.accessibilityLabel).toBe("Suggestions, 2 waiting");
    const translations = screen.getByTestId("review-part-translations");
    expect(translations.props.accessibilityState.selected).toBe(false);
    expect(translations.props.accessibilityLabel).toBe("Translations, 12 waiting");

    const cards = await screen.findAllByTestId("change-card");
    expect(cards).toHaveLength(2);
    expect(screen.getAllByText("What changes").length).toBeGreaterThan(0);
    expect(screen.getByText("surface: docs")).toBeTruthy();
    expect(await screen.findByText("Reaches 40 blocks")).toBeTruthy();
    expect(screen.getByText("3 approvals go back for review")).toBeTruthy();
    // A note changes no text by itself, and offers no edit.
    expect(screen.getByText("Changes no text by itself")).toBeTruthy();
    expect(screen.getAllByTestId("change-edit")).toHaveLength(1);
    expect(mockImpact).toHaveBeenCalledWith(
      { workspace: "acme", project: "p1" },
      { term: "Sign In", replacement: "Sign in", locale: undefined },
    );
    // The languages wait on the other part.
    expect(screen.queryByTestId("inbox-p1-nb")).toBeNull();
  });

  it("keeps a rule with the reviewer's own wording", async () => {
    await render(withTestProviders(<ReviewInbox />));
    await fireEvent.press((await screen.findAllByTestId("change-edit"))[0]);
    const field = screen.getByTestId("change-edit-field");
    expect(field.props.value).toBe("Sign in");
    await fireEvent.changeText(field, "Log in");
    await fireEvent.press(screen.getByTestId("change-edit-save"));
    await waitFor(() => expect(mockDecide).toHaveBeenCalledTimes(1));
    expect(mockDecide.mock.calls[0][2]).toEqual({
      item: rule.item,
      revision: "r1",
      base_revision: undefined,
      action: "keep",
      text: "Log in",
    });
    // The decided card leaves the pager.
    await waitFor(() => expect(screen.getAllByTestId("change-card")).toHaveLength(1));
  });

  it("suggests a term the reviewer may not decide, and offers no drop", async () => {
    const proposal: ContextCard = {
      ...note,
      item: { kind: "term_proposal", id: "c9/nb" },
      kind: "term_translation",
      translation: { term: "alert", proposed: "varsel", locale: "nb" },
      actions: ["keep", "edit", "later"],
      suggests: true,
    };
    mockDeck.mockResolvedValue({ ...deck, cards: [proposal] });
    await render(withTestProviders(<ReviewInbox />));
    expect(await screen.findByTestId("change-keep")).toHaveTextContent("Suggest");
    expect(screen.queryByTestId("change-drop")).toBeNull();
    await fireEvent.press(screen.getByTestId("change-edit"));
    expect(screen.getByTestId("change-edit-save")).toHaveTextContent("Suggest");
  });

  it("takes over what a member suggests for a proposed translation", async () => {
    const suggested = [{ by: "Mai Berg", text: "melding", forms: ["meldinger"], at: "" }];
    const proposal: ContextCard = {
      ...note,
      item: { kind: "term_proposal", id: "c9/nb" },
      kind: "term_translation",
      translation: { term: "alert", proposed: "varsel", locale: "nb", suggested },
      actions: ["keep", "edit", "reject"],
    };
    mockDeck.mockResolvedValue({ ...deck, cards: [proposal] });
    await render(withTestProviders(<ReviewInbox />));
    expect(await screen.findByTestId("context-suggested")).toHaveTextContent(
      /melding, meldinger.*Mai Berg/,
    );
    await fireEvent.press(screen.getByTestId("change-edit"));
    await fireEvent.press(screen.getByLabelText("Use “melding”"));
    expect(screen.getByTestId("change-edit-field").props.value).toBe("melding");
    await fireEvent.press(screen.getByTestId("change-edit-save"));
    await waitFor(() => expect(mockDecide).toHaveBeenCalledTimes(1));
    expect(mockDecide.mock.calls[0][2]).toMatchObject({ text: "melding", forms: ["meldinger"] });
  });

  it("writes the hidden characters of a wording as codes, on the card and by the fields", async () => {
    const proposal: ContextCard = {
      ...note,
      item: { kind: "term_proposal", id: "c9/nb" },
      kind: "term_translation",
      text: "A mes\u202esage.",
      translation: {
        term: "al\u200bert",
        proposed: "var\u00adsel",
        forms: ["vars\u200bler"],
        locale: "nb",
        suggested: [{ by: "Mai Berg", text: "mel\u202eding", forms: ["meld\u2060inger"], at: "" }],
      },
      actions: ["keep", "edit", "reject"],
    };
    mockDeck.mockResolvedValue({ ...deck, cards: [proposal] });
    await render(withTestProviders(<ReviewInbox />));
    expect(await screen.findByTestId("context-suggested")).toHaveTextContent(
      /mel\\u202eding, meld\\u2060inger/,
    );
    expect(screen.getByTestId("context-translation-source")).toHaveTextContent("al\\u200bert");
    expect(screen.getByTestId("context-translation-proposed")).toHaveTextContent("var\\u00adsel");
    expect(screen.getByTestId("context-translation-forms")).toHaveTextContent("vars\\u200bler");
    expect(screen.getByText("A mes\\u202esage.")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("change-edit"));
    await fireEvent.press(screen.getByLabelText("Use “mel\\u202eding”"));
    expect(screen.getByTestId("change-edit-field").props.value).toBe("mel\u202eding");
    const hidden = () => screen.queryAllByTestId("wording-hidden");
    expect(hidden()[0]).toHaveTextContent("With its hidden characters: mel\\u202eding");
    expect(hidden()[1]).toHaveTextContent("With its hidden characters: meld\\u2060inger");
    await fireEvent.changeText(screen.getByTestId("change-edit-field"), "melding");
    await fireEvent.changeText(screen.getByTestId("wording-form"), "meldinger");
    expect(hidden()).toHaveLength(0);
  });

  it("keeps a proposed translation with the forms the reviewer leaves", async () => {
    const proposal: ContextCard = {
      ...note,
      item: { kind: "term_proposal", id: "c9/nb" },
      kind: "term_translation",
      translation: {
        term: "alert",
        proposed: "varsel",
        forms: ["varsler", "varselet"],
        locale: "nb",
      },
      actions: ["keep", "edit", "reject"],
    };
    mockDeck.mockResolvedValue({ ...deck, cards: [proposal] });
    await render(withTestProviders(<ReviewInbox />));
    await fireEvent.press(await screen.findByTestId("change-edit"));
    const values = () => screen.queryAllByTestId("wording-form").map((f) => f.props.value);
    expect(values()).toEqual(["varsler", "varselet"]);
    // Forms of the proposed term are not forms of another.
    await fireEvent.changeText(screen.getByTestId("change-edit-field"), "melding");
    expect(values()).toEqual([]);
    await fireEvent.changeText(screen.getByTestId("change-edit-field"), "varsel");
    await fireEvent.press(screen.getAllByLabelText("Remove “varsler”")[0]);
    await fireEvent.press(screen.getByTestId("wording-form-add"));
    await fireEvent.changeText(screen.getAllByTestId("wording-form")[1], "varslene");
    await fireEvent.press(screen.getByTestId("change-edit-save"));
    await waitFor(() => expect(mockDecide).toHaveBeenCalledTimes(1));
    expect(mockDecide.mock.calls[0][2]).toEqual({
      item: proposal.item,
      revision: "r2",
      base_revision: undefined,
      action: "keep",
      forms: ["varselet", "varslene"],
    });
  });

  it("says when the reviewer's wording waits for a second person", async () => {
    mockDecide.mockResolvedValue({ outcome: "suggested" });
    await render(withTestProviders(<ReviewInbox />));
    await fireEvent.press((await screen.findAllByTestId("change-edit"))[0]);
    await fireEvent.changeText(screen.getByTestId("change-edit-field"), "Log in");
    await fireEvent.press(screen.getByTestId("change-edit-save"));
    expect(await screen.findByTestId("changes-notice")).toHaveTextContent(
      "Saved as your suggestion. Another member decides it.",
    );
  });

  it("drops a change after a confirmation", async () => {
    const alert = jest.spyOn(Alert, "alert").mockImplementation((_t, _m, buttons) => {
      buttons?.find((b) => b.style === "destructive")?.onPress?.();
    });
    await render(withTestProviders(<ReviewInbox />));
    await fireEvent.press((await screen.findAllByTestId("change-drop"))[1]);
    await waitFor(() => expect(mockDecide).toHaveBeenCalledTimes(1));
    expect(mockDecide.mock.calls[0][2]).toMatchObject({ item: note.item, action: "reject" });
    alert.mockRestore();
  });

  it("says whose change still waits when a drop is a suggestion", async () => {
    mockDecide.mockResolvedValue({ outcome: "waiting", proposed_by: ["Mira Holt"] });
    const alert = jest.spyOn(Alert, "alert").mockImplementation((_t, _m, buttons) => {
      buttons?.find((b) => b.style === "destructive")?.onPress?.();
    });
    await render(withTestProviders(<ReviewInbox />));
    await fireEvent.press((await screen.findAllByTestId("change-drop"))[1]);
    expect(await screen.findByTestId("changes-notice")).toHaveTextContent(
      "Saved as a suggestion. A reviewer decides the change proposed by Mira Holt.",
    );
    alert.mockRestore();
  });

  it("lists the languages with translations waiting", async () => {
    await render(withTestProviders(<ReviewInbox />));
    await act(async () => fireEvent.press(await screen.findByTestId("review-part-translations")));
    expect(await screen.findByTestId("inbox-p1-nb")).toBeTruthy();
    expect(screen.queryByTestId("change-card")).toBeNull();
  });

  it("opens on the translations when no suggestion waits, and stays there", async () => {
    const translationsOnly = { ...home, context: [] };
    mockHome.mockResolvedValue(translationsOnly);
    const qc = createTestQueryClient();
    await render(withTestProviders(<ReviewInbox />, qc));
    expect(await screen.findByTestId("inbox-p1-nb")).toBeTruthy();
    // A suggestion that arrives while the person reads moves nothing.
    await act(async () => qc.setQueryData(inboxKey, home));
    expect(await screen.findByLabelText("Suggestions, 2 waiting")).toBeTruthy();
    expect(screen.getByTestId("inbox-p1-nb")).toBeTruthy();
    expect(screen.queryByTestId("change-card")).toBeNull();
  });

  it("chooses the part when the person comes to the tab, not when the app starts", async () => {
    startAt({}, false);
    mockHome.mockResolvedValue({ ...home, context: [] });
    const qc = createTestQueryClient();
    await render(withTestProviders(<ReviewInbox />, qc));
    await waitFor(() => expect(qc.getQueryData(inboxKey)).toBeTruthy());
    await act(async () => qc.setQueryData(inboxKey, home));
    await act(async () => startAt({}));
    expect(await screen.findAllByTestId("change-card")).toHaveLength(2);
  });
});
