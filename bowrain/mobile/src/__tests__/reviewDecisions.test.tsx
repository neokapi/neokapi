import type { BowrainClient, DeckCard, FeedDecisions } from "@neokapi/bowrain-client";
import { QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react-native";
import { router } from "expo-router";

import { DeskList } from "../components/DeskList";
import { ReviewDecisions } from "../components/feed/ReviewDecisions";
import { setDecisionClient } from "../lib/decisions";
import { createDecisionTestClient } from "./testProviders";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

const mockFeedDecisions = jest.fn<Promise<FeedDecisions>, unknown[]>();
jest.mock("../lib/auth", () => ({
  useAuth: () => {
    const client = {
      feedDecisions: (...a: unknown[]) => mockFeedDecisions(...a),
      with: () => client,
    };
    return { client };
  },
}));

const card = (n: number): DeckCard => ({
  key: `b${n}:nb`,
  blockId: `b${n}`,
  item: "i18n/en.json",
  locale: "nb",
  collectionId: "",
  source: [{ text: `Source ${n}` }],
  target: [{ text: `Mål ${n}` }],
  targetRevision: `r:t${n}`,
  sourceRevision: "r:s",
  group: "fast",
  notes: [],
  findingsCount: 0,
  failingFindingsCount: 0,
  ownWork: false,
});

const opened = (n: number) => ({
  pathname: "/[ws]/[project]/document",
  params: {
    ws: "ws",
    project: "p",
    item: "i18n/en.json",
    unit: `b${n}`,
    locales: "nb",
    locale: "nb",
  },
});

describe("a card the phone leaves for a computer", () => {
  it("opens its text in the document", async () => {
    await render(
      <DeskList
        scope={{ workspace: "ws", project: "p" }}
        cards={[card(1), { ...card(2), reason: "A long text" }]}
      />,
    );
    expect(screen.getByText("A long text")).toBeTruthy();
    fireEvent.press(screen.getAllByTestId("desk-card")[1]!);
    expect(router.push).toHaveBeenLastCalledWith(opened(2));
  });
});

describe("a review entry's decisions", () => {
  afterEach(() => setDecisionClient(null));

  it("withdraws the reader's own decision on the revision the server listed", async () => {
    mockFeedDecisions.mockResolvedValue({
      locale: "nb",
      bulkApproved: 0,
      decisions: [
        {
          card: card(1),
          decision: "approved",
          at: new Date().toISOString(),
          current: true,
          canUndo: true,
        },
        {
          card: card(2),
          decision: "rejected",
          at: new Date().toISOString(),
          current: false,
          canUndo: false,
        },
      ],
    });
    const sent: unknown[] = [];
    setDecisionClient({
      applyChanges: async (_scope: unknown, set: unknown) => {
        sent.push(set);
        return {
          schema: "kapi.change-result/v1",
          status: "applied",
          record: "rec",
          docs: [],
          ops: [{ i: 0, op: "decide", status: "applied", after: "r:after" }],
        };
      },
    } as unknown as BowrainClient);
    const qc = createDecisionTestClient();
    const view = await render(
      <QueryClientProvider client={qc}>
        <ReviewDecisions ws="ws" project="p" entry="rvw_1" />
      </QueryClientProvider>,
    );

    expect(await screen.findByText("Mål 1")).toBeTruthy();
    expect(screen.queryByTestId("feed-decision-b2-undo")).toBeNull();
    expect(screen.getByText(/Changed since/)).toBeTruthy();

    fireEvent.press(screen.getByTestId("feed-decision-b2-open"));
    expect(router.push).toHaveBeenLastCalledWith(opened(2));

    fireEvent.press(screen.getByTestId("feed-decision-b1-undo"));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toMatchObject({
      ops: [{ op: "decide", outcome: "withdraw", if_match: "r:t1", at: { block: "b1" } }],
    });
    await view.unmount();
    qc.clear();
  });
});
