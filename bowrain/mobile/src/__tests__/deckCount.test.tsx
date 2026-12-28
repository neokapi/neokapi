// The count above the card in a deck that has more cards than one page.
import { createBowrainClient } from "@neokapi/bowrain-client";
import { act, render, screen } from "@testing-library/react-native";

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

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });

const PAGE = 2;
/** The groups of the cards the server has, in its order. */
const groups = ["fast", "fast", "fast", "closer", "closer", "desk"];

/** Lets the server answer the second page. */
let sendRest: () => void;

beforeEach(() => {
  const rest = new Promise<void>((resolve) => (sendRest = resolve));
  mockAuth.client = createBowrainClient({
    baseUrl: "http://server",
    getAccessToken: () => "t",
    fetch: (async (input: string) => {
      const { pathname, searchParams } = new URL(input);
      if (pathname.endsWith("/collections")) return json(200, { locale: "nb", collections: [] });
      if (!pathname.endsWith("/review-deck/main")) return json(404, { error: "not found" });
      const more = searchParams.has("cursor");
      if (more) await rest;
      const cards = groups.map((group, i) => ({
        block_id: `b${i}`,
        key: `b${i}`,
        item_name: "docs/start.md",
        locale: "nb",
        group,
        source_runs: [{ text: `Hello ${i}` }],
        target_runs: [{ text: `Hei ${i}` }],
        target_revision: `r${i}`,
      }));
      return json(200, {
        locale: "nb",
        cards: more ? cards.slice(PAGE) : cards.slice(0, PAGE),
        counts: { fast: 3, closer: 2, desk: 1, total: 6 },
        next_cursor: more ? "" : "2",
      });
    }) as typeof fetch,
  });
});

it("counts the cards of the pages that are still to come", async () => {
  startAt({ ws: "acme", project: "p1", locale: "nb" });
  await render(withTestProviders(<Deck />, createDecisionTestClient()));
  expect(await screen.findByText("Hei 0")).toBeTruthy();
  // Five to swipe: the sixth is reviewed on a desktop.
  expect(screen.getByText("1 of 5")).toBeTruthy();

  await act(async () => sendRest());
  expect(await screen.findByText("1 of 5")).toBeTruthy();
});
