// The deck in an app that was closed and opened again: the cards kept on the
// device are shown, and the server is asked for the current ones.
import { createBowrainClient } from "@neokapi/bowrain-client";
import { dehydrate, hydrate, type QueryClient } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react-native";

import Deck from "../app/[ws]/[project]/[locale]";
import { startAt } from "./routerMock";
import { createDecisionTestClient, withTestProviders } from "./testProviders";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

// The swipe runs on the native side.
jest.mock("../components/SwipeCard", () => {
  const React = require("react");
  const { View } = require("react-native");
  const SwipeCard = (p: { children: unknown }) => React.createElement(View, null, p.children);
  return { SwipeCard, StackedCard: () => null };
});

const mockAuth: Record<string, unknown> = { session: { serverUrl: "http://server" } };
jest.mock("../lib/auth", () => ({
  useAuth: () => mockAuth,
  useSignedInUserId: () => "u1",
}));

/** The deck requests, and the text on the server's one card. */
let asked: URL[];
let text: string;
const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });

beforeEach(() => {
  asked = [];
  mockAuth.client = createBowrainClient({
    baseUrl: "http://server",
    getAccessToken: () => "t",
    fetch: (async (input: string) => {
      const url = new URL(input);
      if (url.pathname.endsWith("/collections"))
        return json(200, { locale: "nb", collections: [] });
      if (!url.pathname.endsWith("/review-deck/main")) return json(404, { error: "not found" });
      asked.push(url);
      // The server refuses a cursor it did not return.
      if (url.searchParams.has("cursor")) return json(400, { error: "not a cursor" });
      return json(200, {
        locale: "nb",
        cards: [
          {
            block_id: "b1",
            item_name: "docs/start.md",
            locale: "nb",
            source_runs: [{ text: "Hello" }],
            target_runs: [{ text }],
            target_revision: `r:${text}`,
          },
        ],
        counts: { fast: 1, closer: 0, desk: 0, total: 1 },
      });
    }) as typeof fetch,
  });
});

async function open(qc: QueryClient) {
  startAt({ ws: "acme", project: "p1", locale: "nb" });
  await render(withTestProviders(<Deck />, qc));
}

it("asks for the current cards from the first page after a restart", async () => {
  text = "Hei";
  const before = createDecisionTestClient();
  await open(before);
  expect(await screen.findByText("Hei")).toBeTruthy();
  const kept = JSON.stringify(dehydrate(before));
  await screen.unmount();
  before.clear();

  text = "Hallo";
  const after = createDecisionTestClient();
  hydrate(after, JSON.parse(kept));
  await open(after);
  await act(async () => void after.invalidateQueries({ queryKey: ["deck"] }));
  await waitFor(() => expect(screen.getByText("Hallo")).toBeTruthy());
  expect(asked.map((u) => u.search)).not.toContainEqual(expect.stringContaining("cursor"));
  after.clear();
});
