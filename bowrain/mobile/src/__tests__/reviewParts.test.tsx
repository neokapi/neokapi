// The Review tab's two parts: the suggestions, as short cards decided in place,
// and the translations, by language.
import type {
  ContextCard,
  ContextDeck,
  ContextDecision,
  ContextRuleExamples,
  ContextUses,
  ImpactAnswer,
  ReviewHome,
  RuleConsequence,
} from "@neokapi/bowrain-client";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react-native";
import * as WebBrowser from "expo-web-browser";
import { Alert } from "react-native";

import ReviewInbox from "../app/(tabs)/review/index";
import { inboxKey } from "../lib/home";
import { expoRouter, startAt } from "./routerMock";
import { createTestQueryClient, withTestProviders } from "./testProviders";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

jest.mock("expo-web-browser", () => ({ openBrowserAsync: jest.fn() }));

const mockScale = { current: 1 };
jest.mock("react-native/Libraries/Utilities/useWindowDimensions", () => ({
  __esModule: true,
  default: () => ({ width: 390, height: 844, scale: 3, fontScale: mockScale.current }),
}));

const mockHome = jest.fn<Promise<ReviewHome>, unknown[]>();
const mockDeck = jest.fn<Promise<ContextDeck>, unknown[]>();
const mockDecide = jest.fn<
  Promise<{ outcome: string; proposed_by?: string[] }>,
  [string, string, ContextDecision]
>();
const mockImpact = jest.fn<Promise<ImpactAnswer>, unknown[]>();
const mockUses = jest.fn<Promise<ContextUses>, unknown[]>();
const mockExamples = jest.fn<Promise<ContextRuleExamples>, unknown[]>();
const mockConsequence = jest.fn<Promise<RuleConsequence>, unknown[]>();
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
      contextUses: (...a: unknown[]) => mockUses(...a),
      contextRuleExamples: (...a: unknown[]) => mockExamples(...a),
      ruleConsequence: (...a: unknown[]) => mockConsequence(...a),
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

const proposedTerm: ContextCard = {
  ...note,
  item: { kind: "concept", id: "c1" },
  kind: "concept",
  status: undefined,
  text: undefined,
  proposed: true,
  terms: [{ text: "alert", locale: "en", status: "proposed" }],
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

const uses: ContextUses = {
  blocks: 12,
  places: [{ doc: "docs/start.md", block: "b7", words: "Sign In" }],
  complete: true,
};

const voice: ContextCard = {
  item: { kind: "voice_rule", id: "v1", profile: "house" },
  kind: "voice_rule",
  revision: "r9",
  pattern: {
    list: "prohibited",
    regex: "\\b(easy|simple)\\b",
    description: "Say what the reader does.",
    words: ["easy", "simple"],
  },
  language: "en",
  where: { level: "project" },
  author: { kind: "person", agent_authored: false },
  own_work: false,
  actions: ["keep", "later"],
};

beforeEach(() => {
  startAt();
  mockHome.mockReset().mockResolvedValue(home);
  mockDeck.mockReset().mockResolvedValue(deck);
  mockDecide.mockReset().mockResolvedValue({ outcome: "kept" });
  mockImpact.mockReset().mockResolvedValue(impact);
  mockUses.mockReset().mockResolvedValue(uses);
  mockExamples.mockReset().mockResolvedValue({ examples: [], scanned: 40, complete: true });
  expoRouter.router.push.mockReset();
  mockConsequence.mockReset().mockResolvedValue({ consequence: "One block." });
});

describe("a workspace that accepts no changes", () => {
  const closed = { workspace: "acme", workspace_name: "Acme", message: "" };

  it.each([
    ["trial_offered", "because its trial has not started"],
    ["trial_ended", "because its trial has ended"],
    ["subscription_ended", "because its plan has ended"],
    ["payment_failed", "because its plan has ended"],
    ["no_subscription", "because it has no plan"],
    ["too_many_editors", "because it has too many editors"],
  ] as const)("is named above both parts, with the reason: %s", async (reason, why) => {
    mockHome.mockResolvedValue({ ...home, readOnly: [{ ...closed, reason }] });
    await render(withTestProviders(<ReviewInbox />));
    const line = `Acme is read-only, ${why}. You can still read everything.`;
    expect(await screen.findByText(line)).toBeTruthy();
    await fireEvent.press(screen.getByTestId("review-part-translations"));
    expect(await screen.findByTestId("inbox-content")).toBeTruthy();
    expect(screen.getByText(line)).toBeTruthy();
  });

  it("shows its suggestions, whose buttons take no press", async () => {
    mockHome.mockResolvedValue({ ...home, readOnly: [{ ...closed, reason: "trial_ended" }] });
    await render(withTestProviders(<ReviewInbox />));
    const [card] = await screen.findAllByTestId("change-card");
    for (const id of ["change-drop", "change-edit", "change-keep"]) {
      expect(within(card).getByTestId(id)).toBeDisabled();
      await fireEvent.press(within(card).getByTestId(id));
    }
    expect(within(card).queryByTestId("change-edit-field")).toBeNull();
    expect(mockDecide).not.toHaveBeenCalled();
    await fireEvent.press(within(card).getByTestId("change-open"));
    expect(expoRouter.router.push).toHaveBeenCalledTimes(1);
  });

  describe("at the largest text size", () => {
    beforeEach(() => (mockScale.current = 3.1));
    afterEach(() => (mockScale.current = 1));
    const short = "Read-only: the trial has ended.";
    const long = "Acme is read-only, because its trial has ended. You can still read everything.";
    const trial = { ...closed, reason: "trial_ended" as const };

    it("has a short line, and a tap opens the long one", async () => {
      mockHome.mockResolvedValue({ ...home, readOnly: [trial] });
      await render(withTestProviders(<ReviewInbox />));
      expect(await screen.findByText(short)).toBeTruthy();
      expect(screen.queryByText("Acme")).toBeNull();
      expect(screen.queryByText(long)).toBeNull();
      await fireEvent.press(screen.getByTestId("read-only-acme"));
      expect(await screen.findByText(long)).toBeTruthy();
      await waitFor(() => expect(screen.queryByText(short)).toBeNull());
    });

    it("has the workspace's name on the line where the list has several workspaces", async () => {
      const other = { ...trial, workspace: "nord", workspace_name: "Nord" };
      mockHome.mockResolvedValue({ ...home, readOnly: [other] });
      await render(withTestProviders(<ReviewInbox />));
      const line = await screen.findByTestId("read-only-nord");
      expect(within(line).getByText("Nord")).toBeTruthy();
      expect(within(line).getByText(short)).toBeTruthy();
    });
  });

  it("has no line for an inbox that an earlier version stored", async () => {
    await render(withTestProviders(<ReviewInbox />));
    expect(await screen.findByTestId("inbox-context")).toBeTruthy();
    expect(screen.queryByText(/read-only/)).toBeNull();
  });
});

describe("the Review tab's parts", () => {
  it("opens on suggestions while one waits, each card with its rule, its place and what a keep changes", async () => {
    await render(withTestProviders(<ReviewInbox />));
    const suggestions = await screen.findByTestId("review-part-suggestions");
    expect(suggestions.props.accessibilityState.selected).toBe(true);
    expect(suggestions.props.accessibilityLabel).toBe("Suggestions, 2 waiting");
    const translations = screen.getByTestId("review-part-translations");
    expect(translations.props.accessibilityState.selected).toBe(false);
    expect(translations.props.accessibilityLabel).toBe("Translations, 12 waiting");

    const cards = await screen.findAllByTestId("change-card");
    expect(cards).toHaveLength(2);
    const [first, second] = cards.map((c) => within(c));
    expect(first.getByTestId("context-use")).toHaveTextContent("Use “Sign in”");
    expect(first.getByTestId("context-avoid")).toHaveTextContent("Instead of: Sign In");
    expect(await first.findByText("3 approvals go back for review")).toBeTruthy();
    expect(first.getByTestId("change-where")).toHaveTextContent(
      "This project · surface: docs · 3 approvals go back for review",
    );
    // A note in force has no words to search for, and offers no edit.
    expect(second.getByText("Docs speak to the reader as you.")).toBeTruthy();
    expect(second.getByTestId("change-impact")).toHaveTextContent("Already in force");
    expect(second.queryByTestId("change-uses")).toBeNull();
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

  describe("the other forms of a rule's words", () => {
    const client: ContextCard = { ...rule, term: { term: "client", replacement: "guest" } };
    const clients = { word: "client", form: "clients", replacement: "guests" };
    const portals = {
      word: "client portal",
      form: "client portals",
      replacement: "guest areas",
    };

    beforeEach(() => {
      mockDeck.mockResolvedValue({ ...deck, cards: [client, note] });
      mockConsequence.mockResolvedValue({
        consequence: "One block.",
        also: { forms: [clients, portals], consequence: "Three blocks." },
      });
    });

    it("keeps the forms the card shows", async () => {
      await render(withTestProviders(<ReviewInbox />));
      const line = await screen.findByTestId("change-word-forms");
      expect(line).toHaveTextContent("Also: clients → guests, client portals → guest areas");
      // The person accepts what the line has, so it is never cut.
      expect(line.props.numberOfLines).toBeUndefined();
      expect(mockConsequence.mock.calls).toEqual([["acme", "p1", "op-1"]]);
      await fireEvent.press(screen.getAllByTestId("change-keep")[0]);
      await waitFor(() => expect(mockDecide).toHaveBeenCalledTimes(1));
      expect(mockDecide.mock.calls[0][2]).toEqual({
        item: client.item,
        revision: "r1",
        base_revision: undefined,
        action: "keep",
        word_forms: [clients, portals],
      });
    });

    it("counts the texts that have a word or one of its forms", async () => {
      await render(withTestProviders(<ReviewInbox />));
      await screen.findByTestId("change-word-forms");
      await screen.findByTestId("change-uses");
      expect(mockUses.mock.calls.map((c) => c[2])).toEqual([
        ["client", "clients", "client portals"],
      ]);
    });

    it("counts the texts of the word alone when the forms cannot be read", async () => {
      mockConsequence.mockRejectedValue(new Error("not found"));
      await render(withTestProviders(<ReviewInbox />));
      await screen.findByTestId("change-uses");
      expect(mockUses.mock.calls.map((c) => c[2])).toEqual([["client"]]);
    });

    it("sends no forms with a keep that comes before the card shows them", async () => {
      mockConsequence.mockReturnValue(new Promise(() => undefined));
      await render(withTestProviders(<ReviewInbox />));
      await fireEvent.press((await screen.findAllByTestId("change-keep"))[0]);
      await waitFor(() => expect(mockDecide).toHaveBeenCalledTimes(1));
      expect(mockDecide.mock.calls[0][2]).not.toHaveProperty("word_forms");
      expect(mockDecide.mock.calls[0][2]).not.toHaveProperty("exact");
    });

    it("sends no forms with the reviewer's own wording", async () => {
      await render(withTestProviders(<ReviewInbox />));
      await screen.findByTestId("change-word-forms");
      await fireEvent.press(screen.getAllByTestId("change-edit")[0]);
      expect(screen.queryByTestId("change-word-forms")).toBeNull();
      await fireEvent.changeText(screen.getByTestId("change-edit-field"), "visitor");
      await fireEvent.press(screen.getByTestId("change-edit-save"));
      await waitFor(() => expect(mockDecide).toHaveBeenCalledTimes(1));
      expect(mockDecide.mock.calls[0][2]).toMatchObject({ text: "visitor" });
      expect(mockDecide.mock.calls[0][2]).not.toHaveProperty("word_forms");
    });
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
      "Suggested: melding, meldinger (Mai Berg)",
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
    expect(screen.getByTestId("context-translation-source")).toHaveTextContent(
      "Source term: al\\u200bert",
    );
    expect(screen.getByTestId("context-translation-proposed")).toHaveTextContent("var\\u00adsel");
    expect(screen.getByTestId("context-translation-forms")).toHaveTextContent(
      "Forms: vars\\u200bler",
    );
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

describe("a short card", () => {
  afterEach(() => {
    mockScale.current = 1;
  });

  const only = async (card: ContextCard) => {
    mockDeck.mockResolvedValue({ ...deck, cards: [card] });
    await render(withTestProviders(<ReviewInbox />));
    return within(await screen.findByTestId("change-card"));
  };
  const long = "Say what the reader does and leave out how hard it is. ".repeat(20);

  // A test has no layout, so this one checks what the layout depends on: no
  // text above the buttons grows with the text of the rule. The flow
  // e2e/review-tab.yaml taps the button on a phone.
  it.each<[string, ContextCard, string]>([
    ["a voice rule", { ...voice, pattern: { ...voice.pattern!, description: long } }, long],
    ["a note", { ...note, text: long }, long],
    ["a term rule", { ...rule, text: long, term: { ...rule.term!, forms: [long] } }, long],
  ])(
    "cuts every text above the buttons at a number of lines, for %s",
    async (_kind, card, text) => {
      const shown = await only(card);
      // The chevron is a glyph of an icon font, which has no letters, and what a
      // keep changes is the end of the line with the place.
      const texts = within(shown.getByTestId("change-open"))
        .getAllByText(/\p{L}/u)
        .filter((node) => !node.props.testID?.startsWith("change-impact"));
      expect(texts.some((node) => JSON.stringify(node.children).includes(text.slice(0, 40)))).toBe(
        true,
      );
      const lines = texts.map((node) => node.props.numberOfLines);
      expect(lines).not.toContain(undefined);
      expect(Math.max(...lines)).toBeLessThanOrEqual(4);
      // One line for each thing: its label is in the line, not above it.
      for (const heading of ["What changes", "Where it applies", "Impact", "In your content"])
        expect(shown.queryByText(heading)).toBeNull();
    },
  );

  it("gives the text two lines when a notice is above the buttons", async () => {
    const shown = await only({
      ...voice,
      actions: ["later"],
      keep_refused: "own_work",
      pattern: { ...voice.pattern!, description: long },
    });
    const notice = within(shown.getByTestId("change-keep-refused"));
    expect(notice.getByText(/You wrote this/).props.numberOfLines).toBe(2);
    expect(shown.getByTestId("context-pattern-description").props.numberOfLines).toBe(2);
  });

  it("gives every text more lines at a large text size, where the list scrolls", async () => {
    mockScale.current = 2;
    const shown = await only({ ...voice, pattern: { ...voice.pattern!, description: long } });
    expect(shown.getByTestId("context-pattern-description").props.numberOfLines).toBe(12);
    expect(shown.getByTestId("context-pattern-words").props.numberOfLines).toBe(3);
  });

  it("opens the first text that has the words", async () => {
    const shown = await only(rule);
    const line = await shown.findByTestId("change-uses");
    expect(line).toHaveTextContent(/^Used in 12 blocks.*Read it in the text/);
    expect(mockUses).toHaveBeenCalledWith("acme", "p1", ["Sign In"]);
    await fireEvent.press(line);
    expect(expoRouter.router.push).toHaveBeenCalledWith({
      pathname: "/[ws]/[project]/document",
      params: expect.objectContaining({ item: "docs/start.md", unit: "b7", ws: "acme" }),
    });
  });

  it("states when nothing in the content matches, with nothing to open", async () => {
    mockUses.mockResolvedValue({ blocks: 0, places: [], complete: true });
    const shown = await only(proposedTerm);
    const line = await shown.findByTestId("change-uses");
    expect(line).toHaveTextContent("Nothing in your content matches");
    expect(line.props.accessibilityRole).toBeUndefined();
  });

  it("states that the source was searched for a term rule, whose word can be a translation's", async () => {
    mockUses.mockResolvedValue({ blocks: 0, places: [], complete: true });
    const shown = await only(rule);
    expect(await shown.findByText("No source block matches")).toBeTruthy();
  });

  it("gives the least number when the project was searched in part", async () => {
    mockUses.mockResolvedValue({ ...uses, complete: false });
    const shown = await only(rule);
    expect(await shown.findByText("Used in at least 12 blocks")).toBeTruthy();
  });

  it("shows what the scan counted when the search fails", async () => {
    mockUses.mockRejectedValue(new Error("down"));
    const shown = await only({ ...proposedTerm, reach: { blocks: 40, collections: [] } });
    expect(await shown.findByText("Used in 40 blocks")).toBeTruthy();
  });

  it("opens the session at the card on a tap", async () => {
    const shown = await only(voice);
    await fireEvent.press(shown.getByTestId("change-open"));
    expect(expoRouter.router.push).toHaveBeenCalledWith({
      pathname: "/[ws]/[project]/context",
      params: { ws: "acme", project: "p1", kind: "voice_rule", item: "v1", profile: "house" },
    });
  });

  it("shows a voice rule in force, which is removed on the web when the server has no drop", async () => {
    const shown = await only(voice);
    expect(shown.getByText("Never write")).toBeTruthy();
    expect(shown.getByTestId("context-pattern-words")).toHaveTextContent(
      "Words in this rule: easy, simple",
    );
    expect(shown.getByTestId("change-impact")).toHaveTextContent("Already in force");
    expect(await shown.findByText("Nothing in your content matches")).toBeTruthy();
    expect(shown.queryByTestId("change-drop")).toBeNull();
    await fireEvent.press(shown.getByTestId("change-remove-web"));
    expect(WebBrowser.openBrowserAsync).toHaveBeenCalledWith(
      "http://localhost:8080/acme/context/voice/house",
    );
  });

  it("drops a voice rule after a question that states how far the drop goes", async () => {
    const alert = jest.spyOn(Alert, "alert").mockImplementation(() => {});
    const shown = await only({ ...voice, actions: ["keep", "reject", "later"] });
    expect(shown.queryByTestId("change-remove-web")).toBeNull();
    expect(shown.queryByTestId("change-drop-refused")).toBeNull();
    await fireEvent.press(shown.getByTestId("change-drop"));
    expect(alert).toHaveBeenCalledWith(
      "Drop this rule?",
      "It is removed from the voice profile, in every project that uses it.",
      expect.any(Array),
    );
    expect(mockDecide).not.toHaveBeenCalled();
    alert.mockRestore();
  });

  it.each([
    ["starter_pack", /from a starter pack in kapi.yaml/, false],
    ["elsewhere", /used in a project where you can't change it/, false],
    ["override", /Remove it on the web/, true],
  ] as const)("shows why a voice rule has no Drop: %s", async (reason, text, onWeb) => {
    const shown = await only({ ...voice, drop_refused: reason });
    expect(shown.getByTestId("change-drop-refused")).toHaveTextContent(text);
    expect(shown.queryByTestId("change-drop")).toBeNull();
    expect(shown.queryByTestId("change-remove-web") !== null).toBe(onWeb);
    expect(shown.getByTestId("change-keep")).toBeTruthy();
  });

  it("shows one reason for a voice rule with neither Keep nor Drop", async () => {
    const shown = await only({
      ...voice,
      actions: ["later"],
      keep_refused: "unknown_author",
      drop_refused: "override",
    });
    const notice = shown.getByTestId("change-keep-refused");
    expect(notice).toHaveTextContent(/nobody can keep this/);
    expect(shown.queryByTestId("change-drop-refused")).toBeNull();
    expect(shown.getByTestId("change-remove-web")).toBeTruthy();
  });

  it("offers no way to remove a voice rule to a reader who may not keep it", async () => {
    const shown = await only({
      ...voice,
      actions: ["later"],
      keep_refused: "no_permission",
      drop_refused: "no_permission",
    });
    expect(shown.queryByTestId("change-drop-refused")).toBeNull();
    expect(shown.queryByTestId("change-remove-web")).toBeNull();
    expect(shown.queryByTestId("change-keep")).toBeNull();
  });

  it("searches for the words of the cards near the one shown", async () => {
    const words = ["one", "two", "three", "four"];
    mockDeck.mockResolvedValue({
      ...deck,
      cards: words.map((w) => ({ ...rule, item: { kind: "op", id: w }, term: { term: w } })),
    });
    await render(withTestProviders(<ReviewInbox />));
    await screen.findAllByTestId("change-uses");
    expect(mockUses.mock.calls.map((c) => (c[2] as string[])[0])).toEqual(["one", "two"]);
  });
});
