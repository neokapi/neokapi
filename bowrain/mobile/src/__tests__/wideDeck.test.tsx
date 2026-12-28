// The review deck in a wide window: the card's text in its document beside the
// card, and an open decision that stays open while the window is resized.
import { createBowrainClient } from "@neokapi/bowrain-client";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react-native";

import Deck from "../app/[ws]/[project]/[locale]";
import { deckColumn, isWide, listColumn, WIDE } from "../lib/wide";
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

/** The blocks whose document was read, in order. */
let documents: string[];
/** How often the ready-made fixes were asked for. */
let fixReads: number;
/** The cards the server deals, and what the deck waits for before it answers. */
let dealt: typeof units;
let answer: Promise<void>;
/** The answer to the read of the deck's pages. */
let pages: Promise<Response>;

beforeEach(async () => {
  dealt = units;
  answer = Promise.resolve();
  pages = Promise.resolve(json(404, { error: "not found" }));
  documents = [];
  fixReads = 0;
  mockAuth.client = createBowrainClient({
    baseUrl: "http://server",
    getAccessToken: () => "t",
    fetch: (async (input: string) => {
      const { pathname } = new URL(input);
      if (pathname.endsWith("/collections")) return json(200, { locale: "nb", collections: [] });
      if (pathname.endsWith("/review-deck/main")) {
        await answer;
        return json(200, {
          locale: "nb",
          cards: dealt.map((u) => ({ ...u, locale: "nb" })),
          counts: { fast: dealt.length, closer: 0, desk: 0, total: dealt.length },
        });
      }
      if (pathname.endsWith("/review-deck/main/pages")) return pages;
      if (pathname.endsWith("/fix-candidates")) {
        fixReads++;
        return json(200, { candidates: [], dropped: [], notes: [] });
      }
      const block = /\/([^/]+)\/container$/.exec(pathname)?.[1];
      if (!block) return json(404, { error: "not found" });
      documents.push(block);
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
  startAt({ ws: "acme", project: "p1", locale: "nb" });
});
afterEach(() => resizeTo(PHONE));

it("has two columns from 700 points", () => {
  expect(
    [PHONE, IPAD_HALF, { width: WIDE - 1 }, { width: WIDE }, IPAD].map((w) => isWide(w.width)),
  ).toEqual([false, false, false, true, true]);
  // The column with the text to read is never the narrow one.
  for (const { width } of [{ width: WIDE }, IPAD, IPAD_TURNED, { width: 1376 }]) {
    expect(deckColumn(width)).toBeLessThanOrEqual(width - deckColumn(width) + 20);
    expect(listColumn(width)).toBeLessThan(width - listColumn(width));
  }
});

it("draws the document beside the card in a wide window, and the card alone in a narrow one", async () => {
  await render(withTestProviders(<Deck />, createDecisionTestClient()));
  expect(await screen.findByTestId("top-card")).toBeTruthy();
  expect(screen.queryByTestId("deck-document")).toBeNull();
  expect(documents).toEqual([]);

  await resizeTo(IPAD);
  const document = within(screen.getByTestId("deck-document"));
  expect(await document.findByText("Velkommen tilbake")).toBeTruthy();
  // The next card's document is read ahead.
  expect(documents).toEqual(["b1", "b2"]);

  await resizeTo(IPAD_HALF);
  expect(screen.queryByTestId("deck-document")).toBeNull();
  expect(screen.getByTestId("top-card")).toBeTruthy();
});

it("draws the first load in the columns of the content", async () => {
  let give = () => {};
  answer = new Promise((resolve) => (give = resolve));
  await resizeTo(IPAD);
  await render(withTestProviders(<Deck />, createDecisionTestClient()));
  const column = () => screen.getByTestId("deck-column");
  expect(within(screen.getByTestId("deck-document")).getByTestId("loading-document")).toBeTruthy();
  expect(within(column()).getByTestId("loading-review-card")).toBeTruthy();
  const place = column().props.style;
  expect(place).toEqual({ width: deckColumn(IPAD.width) });

  await resizeTo(PHONE);
  expect(screen.queryByTestId("deck-document")).toBeNull();
  expect(screen.getByTestId("loading-review-card")).toBeTruthy();
  await resizeTo(IPAD);

  await act(async () => give());
  expect(await screen.findByTestId("top-card")).toBeTruthy();
  expect(column().props.style).toEqual(place);
});

describe("the switch between cards and pages", () => {
  const place = () => screen.queryByTestId("deck-view", { includeHiddenElements: true });
  let give: (r: Response) => void;
  beforeEach(async () => {
    pages = new Promise((resolve) => (give = resolve));
    await resizeTo(IPAD);
    await render(withTestProviders(<Deck />, createDecisionTestClient()));
    await screen.findByTestId("top-card");
  });

  it("has its place kept free while the pages load", async () => {
    expect(place()?.props.pointerEvents).toBe("none");
    expect(screen.queryByTestId("deck-view")).toBeNull();
    const page = { item_name: "docs/start.md", kind: "document", waiting: 2 };
    await act(async () => give(json(200, { locale: "nb", pages: [page] })));
    expect(await screen.findByTestId("deck-view")).toBeTruthy();
    expect(place()?.props.pointerEvents).toBe("auto");
  });

  it("is gone when the language has no pages", async () => {
    await act(async () => give(json(200, { locale: "nb", pages: [] })));
    await waitFor(() => expect(place()).toBeNull());
  });
});

it("has one column when no card waits", async () => {
  dealt = [];
  await resizeTo(IPAD);
  await render(withTestProviders(<Deck />, createDecisionTestClient()));
  await waitFor(() => expect(screen.queryByTestId("loading-review-card")).toBeNull());
  expect(screen.queryByTestId("deck-document")).toBeNull();
});

it("moves to the next card's document when the card is approved in the document", async () => {
  await resizeTo(IPAD_TURNED);
  await render(withTestProviders(<Deck />, createDecisionTestClient()));
  const document = () => within(screen.getByTestId("deck-document"));
  await screen.findByTestId("deck-document");
  await fireEvent.press(await document().findByText("Approve"));
  expect(within(screen.getByTestId("top-card")).getByText("Velkommen tilbake")).toBeTruthy();
  expect(await document().findByText("Approve")).toBeTruthy();
});

it("opens the fix sheet over the card, beside the document, which only reads until it is closed", async () => {
  await resizeTo(IPAD_TURNED);
  await render(withTestProviders(<Deck />, createDecisionTestClient()));
  const document = () => within(screen.getByTestId("deck-document"));
  const column = () => within(screen.getByTestId("deck-column"));
  await screen.findByTestId("deck-document");
  await fireEvent.press(await document().findByTestId("context-fix"));
  expect(column().getByTestId("fix-column")).toBeTruthy();
  expect(document().getAllByText("Hei").length).toBeGreaterThan(0);
  for (const id of ["context-approve", "context-fix", "context-approve-all"])
    expect(document().getByTestId(id)).toBeDisabled();

  await fireEvent.changeText(screen.getByTestId("reject-note"), "Too short");
  await fireEvent.press(screen.getByTestId("fix-close"));
  expect(screen.queryByTestId("fix-column")).toBeNull();
  expect(document().getByTestId("context-approve")).toBeEnabled();
  // What was written goes with the sheet: the next one opens empty.
  await fireEvent.press(column().getByTestId("action-fix"));
  expect(screen.getByTestId("reject-note")).toHaveProp("value", "");
});

it("keeps an open correction and its reason while the window is resized", async () => {
  await resizeTo(IPAD_TURNED);
  const client = createDecisionTestClient();
  // An answer is old at once here, so a sheet that mounted again would ask again.
  client.setQueryDefaults(["fixes"], { staleTime: 0 });
  await render(withTestProviders(<Deck />, client));
  await screen.findByTestId("top-card");
  await fireEvent.press(screen.getByTestId("action-fix"));
  await fireEvent.press(screen.getByTestId("reason-tone"));
  await fireEvent.press(await screen.findByTestId("fix-start-edit"));
  await fireEvent.changeText(screen.getByTestId("editor-field-0"), "Hei på deg");
  const asked = fixReads;
  for (const size of [IPAD, IPAD_HALF, PHONE, IPAD_TURNED]) {
    await resizeTo(size);
    expect(screen.getByTestId("editor-field-0")).toHaveProp("value", "Hei på deg");
    expect(screen.getByTestId("reason-tone")).toHaveProp("accessibilityState", { selected: true });
    // Over the card's column in a wide window, over the screen in a narrow one.
    expect(screen.queryByTestId("fix-column") !== null).toBe(isWide(size.width));
  }
  expect(fixReads).toBe(asked);
});
