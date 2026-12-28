import { ApiError, type PinnedCollection } from "@neokapi/bowrain-client";
import { fireEvent, render, screen, waitFor } from "@testing-library/react-native";

import PinSheet from "../app/[ws]/[project]/pin";
import Touched from "../app/(tabs)/(home)/activity/[ws]/[project]/touched";
import PinnedCollectionScreen from "../app/(tabs)/(context)/pinned/[ws]/[project]/[cid]";
import Pinned from "../app/(tabs)/(context)/context";
import { collectionsHolding } from "../lib/pinned";
import { withTestProviders } from "./testProviders";

const mockPush = jest.fn();
let mockParams: Record<string, string> = {};
jest.mock("expo-router", () => ({
  router: { push: (...a: unknown[]) => mockPush(...a), back: jest.fn(), dismissTo: jest.fn() },
  Stack: { Screen: () => null },
  useLocalSearchParams: () => mockParams,
  useNavigation: () => mockNavigation,
  useRoute: () => ({ key: "the-screen" }),
}));
const mockNavigation = { setParams: jest.fn() };

jest.mock("../lib/recentProject", () => ({
  useRecentProject: () => ({ ws: "ws", project: "p", name: "KapiMart" }),
}));

const mockList = jest.fn();
const mockPin = jest.fn();
const mockUnpin = jest.fn();
const mockCreate = jest.fn();
const mockRename = jest.fn();
const mockNeighbours = jest.fn();
const mockTouched = jest.fn();
const mockPinnedReview = jest.fn();
jest.mock("../lib/auth", () => ({
  useAuth: () => {
    const client = {
      pinnedCollections: (...a: unknown[]) => mockList(...a),
      pin: (...a: unknown[]) => mockPin(...a),
      unpin: (...a: unknown[]) => mockUnpin(...a),
      createPinned: (...a: unknown[]) => mockCreate(...a),
      renamePinned: (...a: unknown[]) => mockRename(...a),
      deletePinned: jest.fn(),
      contextNeighbours: (...a: unknown[]) => mockNeighbours(...a),
      feedTouched: (...a: unknown[]) => mockTouched(...a),
      pinnedReview: (...a: unknown[]) => mockPinnedReview(...a),
      with: () => client,
    };
    return { client };
  },
}));

const release: PinnedCollection = {
  id: "c1",
  name: "Release check",
  created_by: "u1",
  created_at: "2026-12-06T10:00:00Z",
  updated_at: "2026-12-06T11:00:00Z",
  items: [
    { ref: { kind: "block", id: "k1" }, added_by: "u1", added_at: "2026-12-06T10:00:00Z" },
    { ref: { kind: "concept", id: "km-001" }, added_by: "u1", added_at: "2026-12-06T10:01:00Z" },
  ],
};

beforeEach(() => {
  jest.clearAllMocks();
  mockList.mockResolvedValue([release]);
  mockNeighbours.mockImplementation(async (_s: unknown, node: string) => ({
    subject:
      node === "block:k1"
        ? { ref: { kind: "block", id: "k1" }, text: "Shopping Cart" }
        : { ref: { kind: "concept", id: "km-001", label: "cart" } },
    shelves: [],
    notes: [],
  }));
});

describe("collectionsHolding", () => {
  it("names the collections a node is pinned in", () => {
    expect(collectionsHolding([release], { kind: "block", id: "k1" }).map((c) => c.id)).toEqual([
      "c1",
    ]);
    expect(collectionsHolding([release], { kind: "block", id: "k2" })).toEqual([]);
  });
});

describe("the Pinned part of the Context tab", () => {
  it("lists the team's collections and opens one", async () => {
    mockParams = { part: "pinned" };
    await render(withTestProviders(<Pinned />));
    await fireEvent.press(await screen.findByTestId("pinned-collection-c1"));
    expect(mockPush).toHaveBeenCalledWith({
      pathname: "/pinned/[ws]/[project]/[cid]",
      params: { ws: "ws", project: "p", cid: "c1" },
    });
  });
});

describe("a pinned collection", () => {
  it("names each item from its own answer and unpins one", async () => {
    mockParams = { ws: "ws", project: "p", cid: "c1" };
    mockUnpin.mockResolvedValue({ ...release, items: release.items.slice(1) });
    await render(withTestProviders(<PinnedCollectionScreen />));
    expect(await screen.findByText("Shopping Cart")).toBeTruthy();
    expect(await screen.findByText("cart")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("pinned-unpin-0"));
    await waitFor(() =>
      expect(mockUnpin).toHaveBeenCalledWith({ workspace: "ws", project: "p" }, "c1", ["block:k1"]),
    );
  });

  it("starts a review batch in a language the server counts", async () => {
    mockParams = { ws: "ws", project: "p", cid: "c1" };
    mockPinnedReview.mockResolvedValue({
      scope: {
        collection: "c1",
        name: "Release check",
        blocks: 4,
        pinned_blocks: 1,
        terms: 1,
        other: 0,
        term_cap: 100,
        block_cap: 1000,
        notes: [],
      },
      languages: [
        { locale: "nb", waiting: 3, fast: 1, closer: 1, desk: 1, unclassified: 0 },
        { locale: "de", waiting: 0, fast: 0, closer: 0, desk: 0, unclassified: 0 },
      ],
    });
    await render(withTestProviders(<PinnedCollectionScreen />));
    const batch = await screen.findByTestId("pinned-batch");
    expect(batch).not.toBeDisabled();
    await fireEvent.press(batch);
    expect(await screen.findByText("4 blocks in the batch")).toBeTruthy();
    expect(mockPinnedReview).toHaveBeenCalledWith({ workspace: "ws", project: "p" }, "c1");
    expect(screen.getByTestId("pinned-batch-de")).toBeDisabled();
    await fireEvent.press(screen.getByTestId("pinned-batch-nb"));
    expect(mockPush).toHaveBeenCalledWith({
      pathname: "/[ws]/[project]/[locale]",
      params: { ws: "ws", project: "p", locale: "nb", pinned: "c1", pinnedName: "Release check" },
    });
  });

  it("keeps the batch disabled when nothing pinned names a block", async () => {
    mockParams = { ws: "ws", project: "p", cid: "c1" };
    mockList.mockResolvedValue([
      {
        ...release,
        items: [
          {
            ref: { kind: "document", id: "a.json" },
            added_by: "u1",
            added_at: "2026-12-06T10:00:00Z",
          },
        ],
      },
    ]);
    await render(withTestProviders(<PinnedCollectionScreen />));
    expect(await screen.findByTestId("pinned-batch")).toBeDisabled();
  });

  it("says who may rename when the server refuses", async () => {
    mockParams = { ws: "ws", project: "p", cid: "c1" };
    mockRename.mockRejectedValue(new ApiError(403, "only the creator", {}));
    await render(withTestProviders(<PinnedCollectionScreen />));
    await fireEvent.press(await screen.findByTestId("pinned-rename"));
    await fireEvent.changeText(screen.getByTestId("pinned-rename-input"), "Launch");
    await fireEvent.press(screen.getByTestId("pinned-rename-save"));
    expect(await screen.findByTestId("pinned-refused")).toBeTruthy();
  });
});

describe("the pin sheet", () => {
  it("pins a node to a collection, and starts a new one with it", async () => {
    mockParams = { ws: "ws", project: "p", ref: "block:k9", label: "Checkout" };
    mockPin.mockResolvedValue(release);
    mockCreate.mockResolvedValue({ ...release, id: "c2", name: "Launch" });
    await render(withTestProviders(<PinSheet />));
    await fireEvent.press(await screen.findByTestId("pin-collection-c1"));
    await waitFor(() =>
      expect(mockPin).toHaveBeenCalledWith({ workspace: "ws", project: "p" }, "c1", [
        { ref: "block:k9" },
      ]),
    );
    await fireEvent.changeText(screen.getByTestId("pin-new-name"), "Launch");
    await fireEvent.press(screen.getByTestId("pin-new-create"));
    await waitFor(() =>
      expect(mockCreate).toHaveBeenCalledWith(
        { workspace: "ws", project: "p" },
        { name: "Launch", items: [{ ref: "block:k9" }] },
      ),
    );
  });
});

describe("what a feed entry touched", () => {
  it("shows each block's text from the page, with no read per row, and filters by kind", async () => {
    mockParams = { ws: "ws", project: "p", entry: "e1" };
    mockTouched.mockResolvedValue({
      entry: "e1",
      kind: "context_change",
      total: 2,
      text_cap: 120,
      items: [
        {
          ref: { kind: "block", id: "k1", label: "u-1" },
          document: "a.json",
          text: "Shopping Cart",
          targets: { nb: "Handlekurv" },
        },
        { ref: { kind: "collection", id: "Website" } },
      ],
      notes: [],
    });
    await render(withTestProviders(<Touched />));
    expect(await screen.findByText("Shopping Cart")).toBeTruthy();
    expect(screen.getByText("Handlekurv")).toBeTruthy();
    expect(mockNeighbours).not.toHaveBeenCalled();
    expect(screen.getByText("2 things")).toBeTruthy();
    // The block alone stands in a document.
    await fireEvent.press(screen.getByTestId("touched-document"));
    expect(mockPush).toHaveBeenLastCalledWith({
      pathname: "/[ws]/[project]/document",
      params: { ws: "ws", project: "p", item: "a.json", unit: "u-1", locales: "nb" },
    });
    await fireEvent.press(screen.getByTestId("touched-filter-collection"));
    expect(screen.queryByText("Shopping Cart")).toBeNull();
    expect(screen.getByText("Website")).toBeTruthy();
  });
});
