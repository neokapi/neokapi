// The pages of the review deck in a wide window: the list of pages in the
// column of the card, and the page beside it.
import { createBowrainClient, type BowrainClient } from "@neokapi/bowrain-client";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react-native";
import { router } from "expo-router";

import Deck from "../app/[ws]/[project]/[locale]";
import PageScreen from "../app/[ws]/[project]/page";
import { releaseDue, setDecisionClient } from "../lib/decisions";
import { startAt } from "./routerMock";
import { createDecisionTestClient, withTestProviders } from "./testProviders";
import { IPAD, IPAD_HALF, IPAD_TURNED, PHONE, resizeTo } from "./window";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

// The swipe runs on the native side.
jest.mock("../components/SwipeCard", () => {
  const React = require("react");
  const { View } = require("react-native");
  const SwipeCard = (p: { children: unknown }) =>
    React.createElement(View, { testID: "top-card" }, p.children);
  return { SwipeCard, StackedCard: () => null };
});

const mockAuth: Record<string, unknown> = { session: { serverUrl: "http://server" } };
jest.mock("../lib/auth", () => ({
  useAuth: () => mockAuth,
  useSignedInUserId: () => "u1",
}));

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });

/** Each document's sections, one waiting translation in each. */
const documents: Record<string, string[]> = {
  "docs/start.md": ["Hei", "Velkommen tilbake"],
  "docs/tides.md": ["Tidevann"],
};
/** The translations that wait, as document and section. */
let waiting: string[];

const at = (block: string) => {
  const [item, n] = block.split("#") as [string, string];
  return { item, n: Number(n) };
};

beforeEach(() => {
  waiting = Object.entries(documents).flatMap(([item, s]) => s.map((_, n) => `${item}#${n}`));
  const client = createBowrainClient({
    baseUrl: "http://server",
    getAccessToken: () => "t",
    fetch: (async (input: string) => {
      const { pathname } = new URL(input);
      if (pathname.endsWith("/collections")) return json(200, { locale: "nb", collections: [] });
      if (pathname.endsWith("/review-deck/main"))
        return json(200, {
          locale: "nb",
          cards: waiting.map((block) => ({
            block_id: block,
            key: block,
            item_name: at(block).item,
            locale: "nb",
            source_runs: [{ text: "Source" }],
            target_runs: [{ text: "Card" }],
            target_revision: `r:${block}`,
          })),
          counts: { fast: waiting.length, closer: 0, desk: 0, total: waiting.length },
        });
      if (pathname.endsWith("/review-deck/main/pages")) {
        const pages = Object.keys(documents).flatMap((item) => {
          const blocks = waiting.filter((b) => at(b).item === item);
          return blocks.length === 0
            ? []
            : [
                {
                  kind: "document",
                  title: item.slice("docs/".length),
                  item_name: item,
                  collection_id: "c1",
                  waiting: blocks.length,
                  findings: 0,
                  first_block_id: blocks[0],
                },
              ];
        });
        return json(200, { locale: "nb", pages, waiting: waiting.length, more: false });
      }
      if (pathname.endsWith("/fix-candidates"))
        return json(200, { candidates: [], dropped: [], notes: [] });
      const id = /\/([^/]+)\/container$/.exec(pathname)?.[1];
      if (!id) return json(404, { error: "not found" });
      const block = decodeURIComponent(id);
      const { item, n } = at(block);
      return json(200, {
        kind: "section",
        title: `Section ${n + 1}`,
        item_name: item,
        locale: "nb",
        focus: block,
        units: [
          {
            block_id: block,
            item_name: item,
            key: block,
            role: "paragraph",
            source_runs: [{ text: "Source" }],
            target_runs: [{ text: documents[item]![n] }],
            waiting: waiting.includes(block),
            source_revision: `s:${block}`,
            target_revision: `r:${block}`,
          },
        ],
        more_before: false,
        more_after: false,
        next_waiting: waiting.find((b) => at(b).item === item && at(b).n > n),
      });
    }) as typeof fetch,
  });
  mockAuth.client = client;
  setDecisionClient({
    applyChanges: async (_scope: unknown, set: { ops: { at: { block: string } }[] }) => {
      waiting = waiting.filter((b) => b !== set.ops[0]!.at.block);
      return {
        schema: "kapi.change-result/v1",
        status: "applied",
        record: "rec",
        docs: [],
        ops: [{ i: 0, op: "decide", status: "applied", after: "r:after" }],
      };
    },
  } as unknown as BowrainClient);
  jest.mocked(router.push).mockClear();
  startAt({ ws: "acme", project: "p1", locale: "nb" });
});
afterEach(async () => {
  setDecisionClient(null);
  await resizeTo(PHONE);
});

const page = () => within(screen.getByTestId("deck-document"));
const list = () => within(screen.getByTestId("deck-column"));
const row = (block: string) => list().getByTestId(`page-${block}`);
const marked = (block: string) => row(block).props.accessibilityState.selected;

/** The deck with its pages on view. */
async function openPages(size: { width: number; height: number }) {
  await resizeTo(size);
  const qc = createDecisionTestClient();
  await render(withTestProviders(<Deck />, qc));
  await fireEvent.press(await screen.findByTestId("deck-view-pages"));
  await screen.findByTestId("pages-list");
  return qc;
}

it("has the first page beside the list, and the page of the row that is pressed", async () => {
  await openPages(IPAD);
  expect(await page().findByText("Hei")).toBeTruthy();
  expect([marked("docs/start.md#0"), marked("docs/tides.md#0")]).toEqual([true, false]);
  // The list is on view, so the page has no way back to it.
  expect(page().queryByTestId("page-done")).toBeNull();

  await fireEvent.press(row("docs/tides.md#0"));
  expect(await page().findByText("Tidevann")).toBeTruthy();
  expect(page().getByText("Nothing else waits in this document.")).toBeTruthy();
  expect([marked("docs/start.md#0"), marked("docs/tides.md#0")]).toEqual([false, true]);
  expect(router.push).not.toHaveBeenCalled();
});

it("moves through the sections of a document, and back to its start from the row", async () => {
  await openPages(IPAD_TURNED);
  await fireEvent.press(await page().findByTestId("page-next"));
  expect(await page().findByText("Velkommen tilbake")).toBeTruthy();
  expect(page().queryByTestId("page-next")).toBeNull();
  expect(marked("docs/start.md#0")).toBe(true);
  await fireEvent.press(row("docs/start.md#0"));
  expect(await page().findByText("Hei")).toBeTruthy();
});

it("opens a page over the list in a narrow window", async () => {
  await openPages(IPAD_HALF);
  expect(screen.queryByTestId("deck-document")).toBeNull();
  expect(marked("docs/start.md#0")).toBe(false);
  await fireEvent.press(row("docs/tides.md#0"));
  expect(router.push).toHaveBeenCalledWith({
    pathname: "/[ws]/[project]/page",
    params: {
      ws: "acme",
      project: "p1",
      locale: "nb",
      block: "docs/tides.md#0",
      kind: "document",
      title: "tides.md",
      collection: "c1",
    },
  });
});

it("changes between the page and the card's document with the view", async () => {
  await openPages(IPAD);
  await fireEvent.press(row("docs/tides.md#0"));
  await page().findByText("Tidevann");
  await fireEvent.press(screen.getByTestId("deck-view-cards"));
  expect(await page().findByText("Hei")).toBeTruthy();
  await fireEvent.press(screen.getByTestId("deck-view-pages"));
  expect(await page().findByText("Tidevann")).toBeTruthy();
});

it("keeps the page on view while its decisions change the list", async () => {
  const qc = await openPages(IPAD);
  await fireEvent.press(row("docs/tides.md#0"));
  await fireEvent.press(await page().findByTestId("context-approve"));
  expect(await page().findByText("Decided")).toBeTruthy();
  await act(async () => void releaseDue(qc, Date.now(), true));
  await waitFor(() => expect(list().queryByTestId("page-docs/tides.md#0")).toBeNull());
  expect(page().getByText("Tidevann")).toBeTruthy();
  expect(marked("docs/start.md#0")).toBe(false);

  // One of two in the other document: its row stays, with the new count.
  await fireEvent.press(row("docs/start.md#0"));
  await fireEvent.press(await page().findByTestId("context-approve"));
  await act(async () => void releaseDue(qc, Date.now(), true));
  expect(await list().findByText("1 waiting")).toBeTruthy();
  expect(page().getByText("Hei")).toBeTruthy();
  expect(marked("docs/start.md#1")).toBe(true);
});

it("opens the fix sheet over the list, beside the page, which only reads until it is closed", async () => {
  await openPages(IPAD);
  await fireEvent.press(await page().findByTestId("context-fix"));
  expect(list().getByTestId("fix-column")).toBeTruthy();
  expect(page().getByText("Hei")).toBeTruthy();
  expect(page().getByTestId("context-approve")).toBeDisabled();
  await fireEvent.press(screen.getByTestId("fix-close"));
  expect(page().getByTestId("context-approve")).toBeEnabled();
});

it("has a translation wait again when its approval is undone", async () => {
  await openPages(IPAD);
  await fireEvent.press(await page().findByTestId("context-approve"));
  await waitFor(() => expect(page().queryByTestId("context-approve")).toBeNull());
  await fireEvent.press(screen.getByTestId("undo-snackbar-undo"));
  expect(await page().findByTestId("context-approve")).toBeTruthy();
});

it("has a translation wait again after Undo on the page's own screen", async () => {
  startAt({
    ws: "acme",
    project: "p1",
    locale: "nb",
    block: "docs/tides.md#0",
    kind: "document",
    title: "tides.md",
  });
  await render(withTestProviders(<PageScreen />, createDecisionTestClient()));
  await fireEvent.press(await screen.findByTestId("context-approve"));
  await waitFor(() => expect(screen.queryByTestId("context-approve")).toBeNull());
  await fireEvent.press(screen.getByTestId("undo-snackbar-undo"));
  expect(await screen.findByTestId("context-approve")).toBeTruthy();
  await fireEvent.press(screen.getByTestId("page-done"));
  expect(router.back).toHaveBeenCalled();
});
