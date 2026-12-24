// The Review tab's two paths: context changes first, as cards decided in
// place with their point and impact, and content, the languages waiting.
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
import { withTestProviders } from "./testProviders";

jest.mock("expo-router", () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn() },
  Stack: { Screen: () => null },
  useLocalSearchParams: () => ({}),
  useFocusEffect: () => undefined,
}));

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
  mockHome.mockReset().mockResolvedValue(home);
  mockDeck.mockReset().mockResolvedValue(deck);
  mockDecide.mockReset().mockResolvedValue({ outcome: "kept" });
  mockImpact.mockReset().mockResolvedValue(impact);
});

describe("the Review tab's paths", () => {
  it("opens on context changes, each card saying what changes, where and its impact", async () => {
    await render(withTestProviders(<ReviewInbox />));
    const context = await screen.findByTestId("review-path-context");
    expect(context.props.accessibilityState.selected).toBe(true);
    expect(screen.getByTestId("review-path-content").props.accessibilityState.selected).toBe(false);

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
    // The languages wait on the other path.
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

  it("says when the reviewer's wording waits for a second person", async () => {
    mockDecide.mockResolvedValue({ outcome: "suggested" });
    await render(withTestProviders(<ReviewInbox />));
    await fireEvent.press((await screen.findAllByTestId("change-edit"))[0]);
    await fireEvent.changeText(screen.getByTestId("change-edit-field"), "Log in");
    await fireEvent.press(screen.getByTestId("change-edit-save"));
    expect(await screen.findByTestId("changes-notice")).toHaveTextContent(
      "Your wording is saved as a suggestion. This workspace asks a second person to keep it.",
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

  it("lists the languages waiting on the Content path", async () => {
    await render(withTestProviders(<ReviewInbox />));
    await act(async () => fireEvent.press(await screen.findByTestId("review-path-content")));
    expect(await screen.findByTestId("inbox-p1-nb")).toBeTruthy();
    expect(screen.queryByTestId("change-card")).toBeNull();
  });
});
