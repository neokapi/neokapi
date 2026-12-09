import {
  decisionFromServer,
  explainFromServer,
  neighboursFromServer,
  type DecisionContextAnswer,
  type ExplainAnswer,
  type NeighboursAnswer,
} from "@neokapi/bowrain-client";
import { fireEvent, render, screen } from "@testing-library/react-native";

import i18n from "../lib/i18n";
import NodeScreen from "../app/(tabs)/explore/[ws]/[project]/node";
import WhySheet from "../app/[ws]/[project]/why";
import { whyRows } from "../components/explore/WhyRows";
import { withTestProviders } from "./testProviders";

const mockPush = jest.fn();
const mockDismiss = jest.fn();
let mockParams: Record<string, string> = {};
jest.mock("expo-router", () => ({
  router: {
    push: (...a: unknown[]) => mockPush(...a),
    dismiss: () => mockDismiss(),
    dismissTo: jest.fn(),
  },
  Stack: { Screen: () => null },
  useLocalSearchParams: () => mockParams,
}));

jest.mock("../lib/recentProject", () => ({
  useRecentProject: () => ({ ws: "ws", project: "p", name: "KapiMart" }),
}));

const mockExplain = jest.fn();
const mockNeighbours = jest.fn();
const mockDecision = jest.fn();
const mockRedraft = jest.fn();
jest.mock("../lib/auth", () => ({
  useAuth: () => {
    const client = {
      contextExplain: (...a: unknown[]) => mockExplain(...a),
      contextNeighbours: (...a: unknown[]) => mockNeighbours(...a),
      contextDecision: (...a: unknown[]) => mockDecision(...a),
      redraft: (...a: unknown[]) => mockRedraft(...a),
      with: () => client,
    };
    return { client };
  },
}));

const explain: ExplainAnswer = explainFromServer({
  subject: { ref: { kind: "block", id: "k1" } },
  resolves_through: "file",
  point: "kapimart/store",
  aspects: [
    {
      aspect: "voice",
      status: "resolved",
      binding: "kapimart",
      layers: [{ field: "collections[0].channel", point: "kapimart/store", state: "governs" }],
    },
    { aspect: "terms", status: "resolved", binding: "project terms" },
    {
      aspect: "constraints",
      status: "resolved",
      constraint: { max_chars: 40 },
      layers: [{ field: "constraints", point: "kapimart/store", state: "layered" }],
    },
    {
      aspect: "span_rules",
      status: "resolved",
      note: "Span rules are the keep_span constraints of the voice profile kapimart, if it holds any.",
    },
  ],
});

const block: NeighboursAnswer = neighboursFromServer({
  subject: { ref: { kind: "block", id: "k1", label: "u-1" }, text: "Shopping Cart" },
  shelves: [
    {
      relation: "uses_term",
      kind: "concept",
      total: 1,
      items: [{ ref: { kind: "concept", id: "km-001", label: "cart" } }],
    },
    {
      relation: "blessed_by",
      kind: "decision",
      total: 2,
      items: [
        {
          ref: { kind: "decision", id: "a.json|u-1|nb" },
          status: "approved",
          locale: "nb",
          at: "2026-11-01T10:00:00Z",
        },
        {
          ref: { kind: "decision", id: "a.json|u-1|de" },
          status: "approved",
          locale: "de",
          at: "2026-12-01T10:00:00Z",
        },
      ],
    },
  ],
  notes: [],
});

beforeEach(() => jest.clearAllMocks());

describe("the Why rows", () => {
  it("say what governs, each opening that thing, and leave out what the server cannot answer", () => {
    const rows = whyRows(explain, block, i18n.t, "en");
    expect(rows.map((r) => [r.key, r.value])).toEqual([
      ["voice", "kapimart"],
      ["term:km-001", "cart"],
      ["length", "Up to 40 characters"],
      ["last", "Approved · German"],
    ]);
    expect(rows[0].open).toEqual({ kind: "voice", id: "kapimart" });
    expect(rows[3].open).toEqual({ kind: "decision", id: "a.json|u-1|de" });
  });

  it("show the terms store when the block is known only by its file", () => {
    const rows = whyRows(explain, undefined, i18n.t, "en");
    expect(rows.map((r) => r.key)).toEqual(["voice", "terms", "length"]);
  });

  it("never use the word Connected", () => {
    const text = JSON.stringify(whyRows(explain, block, i18n.t, "en"));
    expect(text).not.toMatch(/connected/i);
  });
});

describe("the Why sheet", () => {
  it("closes before it opens a row's page in Explore", async () => {
    mockParams = { ws: "ws", project: "p", block: "k1" };
    mockExplain.mockResolvedValue(explain);
    mockNeighbours.mockResolvedValue(block);
    await render(withTestProviders(<WhySheet />));
    await fireEvent.press(await screen.findByTestId("why-row-term:km-001"));
    expect(mockDismiss).toHaveBeenCalled();
    expect(mockPush).toHaveBeenLastCalledWith({
      pathname: "/explore/[ws]/[project]/node",
      params: { ws: "ws", project: "p", ref: "concept:km-001", label: "cart" },
    });
    await fireEvent.press(screen.getByTestId("why-open-explore"));
    expect(mockPush).toHaveBeenLastCalledWith({
      pathname: "/explore/[ws]/[project]/node",
      params: { ws: "ws", project: "p", ref: "block:k1", label: "" },
    });
  });
});

describe("a decision's page", () => {
  const ref = "decision:a.json|u-1|nb";
  const decisionNode = neighboursFromServer({
    subject: { ref: { kind: "decision", id: "a.json|u-1|nb" }, document: "a.json", locale: "nb" },
    shelves: [],
    notes: [],
  });
  const ctx = (check: DecisionContextAnswer["check"]): DecisionContextAnswer =>
    decisionFromServer({
      subject: decisionNode.subject,
      decision: {
        document: "a.json",
        unit: "u-1",
        variant: "nb",
        status: "approved",
        actor: "ada",
        at: "2026-11-01T10:00:00Z",
      },
      then: {
        at: "2026-11-01T10:00:00Z",
        point: "kapimart/store",
        voice: { id: "kapimart", revision: 3 },
        terms: 12,
      },
      now: {
        at: "2026-12-06T10:00:00Z",
        point: "kapimart/store",
        voice: { id: "kapimart", revision: 4 },
        terms: 13,
      },
      check,
      changes: check === "differs" ? [{ aspect: "voice", from: "r3", to: "r4" }] : [],
      changes_total: check === "differs" ? 1 : 0,
      since: [],
      since_total: 0,
    } as DecisionContextAnswer);

  it("reads as stale when the context moved, and Send back opens the language's deck", async () => {
    mockParams = { ws: "ws", project: "p", ref };
    mockNeighbours.mockResolvedValue(decisionNode);
    mockDecision.mockResolvedValue(ctx("differs"));
    await render(withTestProviders(<NodeScreen />));
    expect(await screen.findByText("Approved under another context")).toBeTruthy();
    expect(screen.getByText("Voice: kapimart r3")).toBeTruthy();
    expect(screen.getByText("Voice: kapimart r4")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("decision-send-back"));
    expect(mockPush).toHaveBeenLastCalledWith({
      pathname: "/[ws]/[project]/[locale]",
      params: { ws: "ws", project: "p", locale: "nb" },
    });
  });

  it("queues a re-draft and says so", async () => {
    mockParams = { ws: "ws", project: "p", ref };
    mockNeighbours.mockResolvedValue(decisionNode);
    mockDecision.mockResolvedValue(ctx("differs"));
    mockRedraft.mockResolvedValue({
      job_id: "j1",
      status: "queued",
      document: "a.json",
      unit: "u-1",
      locale: "nb",
    });
    await render(withTestProviders(<NodeScreen />));
    await fireEvent.press(await screen.findByTestId("decision-redraft"));
    expect(await screen.findByTestId("decision-redraft-queued")).toBeTruthy();
    expect(mockRedraft).toHaveBeenCalledWith(
      { workspace: "ws", project: "p" },
      { decision: "a.json|u-1|nb" },
    );
    expect(screen.getByText("Re-draft queued")).toBeTruthy();
    expect(screen.getByTestId("decision-redraft")).toBeDisabled();
  });

  it("reads as standing when the context has not moved", async () => {
    mockParams = { ws: "ws", project: "p", ref };
    mockNeighbours.mockResolvedValue(decisionNode);
    mockDecision.mockResolvedValue(ctx("matches"));
    await render(withTestProviders(<NodeScreen />));
    await screen.findByTestId("decision-card");
    expect(screen.queryByText("Approved under another context")).toBeNull();
    expect(screen.getByTestId("decision-redraft")).toBeTruthy();
  });
});
