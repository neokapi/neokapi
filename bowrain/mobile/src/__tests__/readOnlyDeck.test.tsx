// The review deck, a page of it and Reviewed in a workspace that accepts no
// changes: everything can be read, and no button decides.
import {
  createBowrainClient,
  type DeckCard,
  type ReadOnlyWorkspace,
} from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import type { QueryClient } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react-native";

import Deck from "../app/[ws]/[project]/[locale]";
import Page from "../app/[ws]/[project]/page";
import Reviewed from "../app/[ws]/[project]/reviewed";
import {
  LOG_KEY,
  readLog,
  type DecisionKind,
  type DecisionResult,
  type LoggedDecision,
} from "../lib/decisions";
import { inboxKey } from "../lib/home";
import { startAt } from "./routerMock";
import { createDecisionTestClient, withTestProviders } from "./testProviders";
import { IPAD_TURNED, PHONE, resizeTo } from "./window";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

// The swipe runs on the native side.
const mockRestore = jest.fn();
jest.mock("../components/SwipeCard", () => {
  const React = require("react");
  const { View } = require("react-native");
  const SwipeCard = (p: Record<string, unknown> & { onAction: (action: string) => void }) => {
    React.useImperativeHandle(p.ref, () => ({ swipe: p.onAction, restore: mockRestore }));
    const { canApprove, canReject, canFix } = p;
    return React.createElement(
      View,
      { testID: "top-card", canApprove, canReject, canFix },
      p.children,
    );
  };
  return { SwipeCard, StackedCard: () => null };
});

const mockAuth: Record<string, unknown> = { session: { serverUrl: "http://server" } };
jest.mock("../lib/auth", () => ({
  useAuth: () => mockAuth,
  useSignedInUserId: () => "u1",
}));

const closed: ReadOnlyWorkspace = {
  workspace: "acme",
  workspace_name: "Acme",
  reason: "subscription_ended",
  message: "",
};
const note = "Read-only: the plan has ended.";

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });
const unit = (id: string, source: string, target: string) => ({
  block_id: id,
  item_name: "docs/start.md",
  key: id,
  role: "paragraph",
  source_runs: [{ text: source }],
  target_runs: [{ text: target }],
  waiting: true,
  source_revision: `s:${id}`,
  target_revision: `r:${id}`,
});
const units = [unit("b1", "Hello", "Hei"), unit("b2", "Welcome back", "Velkommen tilbake")];
let dealt: typeof units;
let qc: QueryClient;

beforeEach(() => {
  dealt = units;
  mockRestore.mockReset();
  mockAuth.client = createBowrainClient({
    baseUrl: "http://server",
    getAccessToken: () => "t",
    fetch: (async (input: string) => {
      const { pathname } = new URL(input);
      if (pathname.endsWith("/collections")) return json(200, { locale: "nb", collections: [] });
      if (pathname.endsWith("/review-deck/main"))
        return json(200, {
          locale: "nb",
          cards: dealt.map((u) => ({ ...u, locale: "nb" })),
          counts: { fast: dealt.length, closer: 0, desk: 0, total: dealt.length },
        });
      const block = /\/([^/]+)\/container$/.exec(pathname)?.[1];
      if (!block) return json(404, { error: "not found" });
      return json(200, {
        kind: "section",
        title: "Start",
        item_name: "docs/start.md",
        locale: "nb",
        focus: block,
        units,
        more_before: false,
        more_after: false,
      });
    }) as typeof fetch,
  });
  qc = createDecisionTestClient();
  qc.setQueryData(inboxKey, { readOnly: [closed] });
});
afterEach(async () => {
  qc.clear();
  await resizeTo(PHONE);
});

/** Presses each button, which is shown and takes no press. */
async function pressAll(...ids: string[]) {
  for (const id of ids) {
    expect(screen.getByTestId(id)).toBeDisabled();
    await fireEvent.press(screen.getByTestId(id));
  }
  expect(readLog(qc)).toEqual([]);
}

describe("the deck", () => {
  beforeEach(() => startAt({ ws: "acme", project: "p1", locale: "nb" }));

  it("shows its cards and why no button decides", async () => {
    await render(withTestProviders(<Deck />, qc));
    const card = await screen.findByTestId("top-card");
    expect(within(card).getByText("Hei")).toBeTruthy();
    expect(screen.getByText(note)).toBeTruthy();
    expect(card.props).toMatchObject({ canApprove: false, canReject: false, canFix: false });
    await pressAll("action-reject", "action-fix", "action-approve");
    expect(screen.queryByTestId("fix-sheet")).toBeNull();

    // Later changes nothing on the server.
    await fireEvent.press(screen.getByTestId("action-later"));
    expect(within(screen.getByTestId("top-card")).getByText("Velkommen tilbake")).toBeTruthy();
  });

  it("takes no decision in the document beside the card", async () => {
    await resizeTo(IPAD_TURNED);
    await render(withTestProviders(<Deck />, qc));
    await screen.findByTestId("context-approve");
    await pressAll("context-approve", "context-fix", "context-approve-all");
  });

  it("decides again once the workspace accepts changes", async () => {
    await render(withTestProviders(<Deck />, qc));
    await screen.findByText(note);
    await act(async () => void qc.setQueryData(inboxKey, { readOnly: [] }));
    await waitFor(() => expect(screen.queryByText(note)).toBeNull());
    await fireEvent.press(screen.getByTestId("action-approve"));
    expect(readLog(qc).map((e) => [e.vars.card.blockId, e.vars.kind])).toEqual([["b1", "approve"]]);
  });

  it("is not affected by another workspace", async () => {
    qc.setQueryData(inboxKey, { readOnly: [{ ...closed, workspace: "other" }] });
    await render(withTestProviders(<Deck />, qc));
    await screen.findByTestId("top-card");
    expect(screen.queryByTestId("read-only-note")).toBeNull();
    expect(screen.getByTestId("action-approve")).toBeEnabled();
  });

  it("brings the only card back after Later", async () => {
    dealt = [units[0]];
    await render(withTestProviders(<Deck />, qc));
    await screen.findByTestId("top-card");
    await fireEvent.press(screen.getByTestId("action-later"));
    expect(mockRestore).toHaveBeenCalledWith("up");
    expect(within(screen.getByTestId("top-card")).getByText("Hei")).toBeTruthy();
  });
});

it("takes no decision on a page", async () => {
  startAt({ ws: "acme", project: "p1", locale: "nb", block: "b1", kind: "document", title: "" });
  await render(withTestProviders(<Page />, qc));
  await screen.findByTestId("context-approve");
  expect(screen.getByText(note)).toBeTruthy();
  await pressAll("context-approve", "context-fix", "context-approve-all");
});

describe("Reviewed", () => {
  const card = (n: number): DeckCard => ({
    key: `b${n}:nb`,
    blockId: `b${n}`,
    item: "docs/start.md",
    locale: "nb",
    collectionId: "",
    source: [{ text: `Source ${n}` }],
    target: [{ text: `Mål ${n}` }],
    targetRevision: `r:${n}`,
    sourceRevision: `s:${n}`,
    group: "fast",
    notes: [],
    findingsCount: 0,
    failingFindingsCount: 0,
    ownWork: false,
  });
  const made = (n: number, kind: DecisionKind, outcome: DecisionResult["outcome"]) =>
    ({
      phase: "done",
      result: { id: `d${n}`, outcome, revision: `r:new${n}` },
      vars: {
        id: `d${n}`,
        scope: { workspace: "acme", project: "p1" },
        card: card(n),
        kind,
        madeAt: Date.now(),
      },
    }) as LoggedDecision;
  // An icon is a glyph of its font.
  const glyph = (name: keyof typeof Ionicons.glyphMap) =>
    String.fromCodePoint(Number(Ionicons.glyphMap[name]));

  beforeEach(() => {
    startAt({ ws: "acme", project: "p1", locale: "nb" });
    qc.setQueryData<LoggedDecision[]>(LOG_KEY, [
      made(1, "approve", "applied"),
      made(2, "approve", "refused"),
      made(3, "reject", "refused"),
      made(4, "approve", "stale"),
      made(5, "approve", "held"),
    ]);
  });

  it("has the mark of a decision only where the server recorded it", async () => {
    await render(withTestProviders(<Reviewed />, qc));
    expect(screen.getAllByText(/Not accepted/)).toHaveLength(2);
    const [done, open] = [glyph("checkmark-circle"), glyph("alert-circle-outline")];
    for (const [at, mark] of [done, open, open, open, done].entries()) {
      expect(screen.getByTestId(`reviewed-d${at + 1}-icon`)).toHaveTextContent(mark);
    }
  });

  it("offers Undo of a recorded decision only while the workspace accepts changes", async () => {
    await render(withTestProviders(<Reviewed />, qc));
    expect(screen.queryByTestId("reviewed-d1-undo")).toBeNull();
    await act(async () => void qc.setQueryData(inboxKey, { readOnly: [] }));
    expect(await screen.findByTestId("reviewed-d1-undo")).toBeTruthy();
    expect(screen.queryByTestId("reviewed-d2-undo")).toBeNull();
  });
});
